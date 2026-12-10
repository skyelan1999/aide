package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
)

// ===== 上传分块与写入（自 transfer_jobs.go 拆出，内容与顺序不变）=====

func (m *transferManager) start(j *transferJob) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("传输服务正在关闭")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cancel != nil {
		return nil
	}
	if j.Status == "complete" || j.Status == "cancelled" {
		return errors.New("任务已经结束")
	}
	if e := m.check(j); e != nil {
		return e
	}
	if j.Operation == "upload" && !j.UploadCommitted {
		for n := int64(0); n < j.Size; n += transferChunkSize {
			if j.UploadChunks[n/transferChunkSize] == "" {
				return errors.New("上传分块尚未完成")
			}
		}
		j.UploadCommitted = true
		j.Parts[0].Chunks = make(map[int64]string, len(j.UploadChunks))
		for n, h := range j.UploadChunks {
			j.Parts[0].Chunks[n] = h
		}

	}
	ctx, cancel := context.WithCancel(context.Background())
	j.cancel = cancel
	j.Status = "queued"
	j.Error = ""
	if e := m.save(j); e != nil {
		cancel()
		j.cancel = nil
		return e
	}
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		var err error
		select {
		case m.runners <- struct{}{}:
			j.mu.Lock()
			if ctx.Err() == nil {
				j.Status = "running"
				_ = m.save(j)
			}
			j.mu.Unlock()
			if ctx.Err() != nil {
				err = ctx.Err()
			} else {
				err = m.run(ctx, j)
			}
			<-m.runners
		case <-ctx.Done():
			err = ctx.Err()
		}
		j.mu.Lock()
		cancelled := j.Status == "cancelling"
		j.mu.Unlock()
		var cleanupErr error
		if cancelled {
			cleanupErr = m.cleanup(j)
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		j.cancel = nil
		cancel()
		if err == nil {
			j.Status = "complete"
			j.Completed = j.Size
			j.Parts = nil
			j.UploadChunks = nil
		} else if j.Status == "cancelling" {
			j.Status = "cancelled"
			j.Error = ""
			if cleanupErr != nil {
				j.Error = "暂存清理未完成：" + cleanupErr.Error()
			}
		} else if errors.Is(err, context.Canceled) {
			j.Status = "paused"
		} else {
			j.Status = "failed"
			j.Error = err.Error()
		}
		_ = m.save(j)
	}()
	return nil
}
func (m *transferManager) uploadChunk(w http.ResponseWriter, r *http.Request, j *transferJob) {
	j.mu.Lock()
	totalSize := j.Size
	j.mu.Unlock()
	index, e := strconv.ParseInt(r.PathValue("chunk"), 10, 64)
	if e != nil || index < 0 || index > totalSize/transferChunkSize {
		fail(w, 400, errors.New("无效分块"))
		return
	}
	offset := index * transferChunkSize
	size := min(transferChunkSize, totalSize-offset)
	if size <= 0 {
		fail(w, 400, errors.New("无效分块"))
		return
	}
	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	case <-r.Context().Done():
		return
	}
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, size+1))
	if e != nil || int64(len(b)) != size {
		fail(w, 400, errors.New("分块长度不匹配"))
		return
	}
	digest := hash(b)
	if r.Header.Get("X-Chunk-SHA256") != digest {
		fail(w, 400, errors.New("分块校验失败"))
		return
	}
	if e = m.writeUploadChunk(r.Context(), j, index, b, digest); e != nil {
		fail(w, 409, e)
		return
	}
	jsonOut(w, 200, map[string]any{"sha256": digest})
}
func (m *transferManager) writeUploadChunk(parent context.Context, j *transferJob, index int64, b []byte, digest string) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("传输服务正在关闭")
	}
	j.mu.Lock()
	// The lifecycle gate and job lock order matches close(). Register an upload
	// before close can begin waiting, never Add concurrently with a zero Wait.
	m.mu.Unlock()
	if e := m.check(j); e != nil {
		j.mu.Unlock()
		return e
	}
	if j.Operation != "upload" || j.UploadCommitted || j.Status != "uploading" {
		j.mu.Unlock()
		return errors.New("任务未处于上传状态")
	}
	if previous := j.UploadChunks[index]; previous != "" {
		j.mu.Unlock()
		if previous != digest {
			return errors.New("已确认分块内容不同")
		}
		return nil
	}
	if j.uploading == nil {
		j.uploading = map[int64]context.CancelFunc{}
	}
	if j.uploading[index] != nil {
		j.mu.Unlock()
		return errors.New("分块正在写入，请重试")
	}
	ctx, cancel := context.WithCancel(parent)
	j.uploading[index] = cancel
	j.uploadWG.Add(1)
	j.mu.Unlock()
	defer func() { cancel(); j.mu.Lock(); delete(j.uploading, index); j.mu.Unlock(); j.uploadWG.Done() }()
	fs, e := m.app.streamTransferFS(ctx, j.Destination, true)
	if e != nil {
		return e
	}
	defer fs.Close()
	if e = fs.CheckSpace(int64(len(b))); e != nil {
		return e
	}
	f, e := fs.Open(j.Parts[0].Target, os.O_RDWR)
	if e != nil {
		return e
	}
	defer f.Close()
	offset := index * transferChunkSize
	if _, e = f.WriteAt(b, offset); e != nil {
		return e
	}
	if e = syncTransferFile(f); e != nil {
		return e
	}

	j.mu.Lock()
	defer j.mu.Unlock()
	if e = ctx.Err(); e != nil {
		return e
	}
	if j.Status != "uploading" {
		return errors.New("任务已经暂停")
	}
	if e = m.check(j); e != nil {
		return e
	}
	if e = m.acknowledge(j, 0, index, digest, true); e != nil {
		return e
	}
	j.UploadChunks[index] = digest
	j.Parts[0].Chunks[index] = digest
	j.Completed += int64(len(b))
	return m.checkpoint(j)
}
