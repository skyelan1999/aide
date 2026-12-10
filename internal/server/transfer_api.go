package server

import (
	"errors"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
)

// ===== 传输任务接口与摘要（自 transfer_jobs.go 拆出，内容与顺序不变）=====

func (a *App) transferJobsAPI(w http.ResponseWriter, r *http.Request) {
	m := a.transfers()
	id := r.PathValue("id")
	if id == "" {
		if r.Method == "GET" {
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			if offset < 0 {
				offset = 0
			}
			m.mu.Lock()
			all := make([]*transferJob, 0, len(m.jobs))
			for _, j := range m.jobs {
				all = append(all, j)
			}
			m.mu.Unlock()
			sort.Slice(all, func(i, k int) bool { return all[i].Created > all[k].Created })
			out := make([]map[string]any, 0, 100)
			matched := 0
			for _, j := range all {
				j.mu.Lock()
				if m.check(j) == nil {
					if matched >= offset && len(out) < 100 {
						out = append(out, transferSummary(j, false))
					}
					matched++
				}
				j.mu.Unlock()
			}
			jsonOut(w, 200, out)
			return
		}
		var in transferCreate
		if e := decode(w, r, &in); e != nil {
			fail(w, 400, e)
			return
		}
		j, e := m.create(r.Context(), in)
		if e != nil {
			code := 400
			if errors.Is(e, os.ErrExist) || strings.Contains(e.Error(), "已存在") {
				code = 409
			}
			fail(w, code, e)
			return
		}
		if in.Operation != "upload" {
			if e = m.start(j); e != nil {
				fail(w, 409, e)
				return
			}
		}
		j.mu.Lock()
		defer j.mu.Unlock()
		jsonOut(w, 201, transferSummary(j, false))
		return
	}
	m.mu.Lock()
	j := m.jobs[id]
	m.mu.Unlock()
	if j == nil {
		fail(w, 404, errors.New("传输任务不存在"))
		return
	}
	j.mu.Lock()
	e := m.check(j)
	j.mu.Unlock()
	if e != nil {
		fail(w, 409, e)
		return
	}
	if r.Method == "DELETE" {
		j.mu.Lock()
		if j.cancel != nil || len(j.uploading) > 0 {
			j.mu.Unlock()
			fail(w, 409, errors.New("请先暂停任务再移除记录"))
			return
		}
		j.Status = "cancelled"
		_ = m.save(j)
		j.mu.Unlock()
		if e = m.cleanup(j); e != nil {
			fail(w, 500, e)
			return
		}
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			fail(w, 503, errors.New("传输服务已关闭"))
			return
		}
		delete(m.jobs, id)
		m.mu.Unlock()
		if e = os.RemoveAll(m.jobDir(j)); e != nil {
			fail(w, 500, e)
			return
		}
		jsonOut(w, 200, map[string]bool{"ok": true})
		return
	}
	if r.Method == "PUT" {
		m.uploadChunk(w, r, j)
		return
	}
	if r.Method == "GET" {
		j.mu.Lock()
		defer j.mu.Unlock()
		jsonOut(w, 200, transferSummary(j, true))
		return
	}
	action := r.PathValue("action")
	if action == "resume" || action == "commit" {
		var opts struct {
			Concurrency int `json:"concurrency"`
		}
		if r.ContentLength != 0 {
			if e = decode(w, r, &opts); e != nil {
				fail(w, 400, e)
				return
			}
		}
		j.mu.Lock()
		terminal := j.Status == "cancelled" || j.Status == "complete"
		if opts.Concurrency != 0 && j.cancel == nil {
			j.Concurrency = transferWorkers(opts.Concurrency)
		}
		j.mu.Unlock()
		if terminal {
			fail(w, 409, errors.New("任务已结束"))
			return
		}
	}
	if action == "resume" || action == "commit" {
		j.mu.Lock()
		upload := j.Operation == "upload" && !j.UploadCommitted
		if upload && action == "resume" {
			j.Status = "uploading"
			j.Error = ""
			e = m.save(j)
		}
		j.mu.Unlock()
		if !upload || action == "commit" {
			e = m.start(j)
		}
		if e != nil {
			fail(w, 409, e)
			return
		}
	} else if action == "pause" || action == "cancel" {
		j.mu.Lock()
		if j.Status != "complete" && j.Status != "cancelled" {
			j.Status = "paused"
			for _, cancel := range j.uploading {
				cancel()
			}
			if j.cancel != nil {
				j.Status = "pausing"
				if action == "cancel" {
					j.Status = "cancelling"
				}
				j.cancel()
			} else if action == "cancel" {
				j.Status = "cancelled"
			}
			e = m.save(j)
		}
		j.mu.Unlock()
		if e != nil {
			fail(w, 500, e)
			return
		}
	} else {
		fail(w, 400, errors.New("无效传输动作"))
		return
	}
	if action == "cancel" {
		j.uploadWG.Wait()
		j.mu.Lock()
		idle := j.cancel == nil
		j.mu.Unlock()
		if idle {
			if cleanupErr := m.cleanup(j); cleanupErr != nil {
				j.mu.Lock()
				j.Error = "暂存清理未完成：" + cleanupErr.Error()
				_ = m.save(j)
				j.mu.Unlock()
			}
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	jsonOut(w, 200, transferSummary(j, true))
}

func transferDigestAt(f io.ReaderAt, offset, size int64) (string, error) {
	if size < 0 || size > transferChunkSize {
		return "", errors.New("校验分块超出范围")
	}
	// One bounded ReadAt lets SFTP pipeline its packets. Hashing through 32KiB
	// CopyN reads would turn verification into one round trip per packet.
	b := make([]byte, int(size))
	if _, e := io.ReadFull(io.NewSectionReader(f, offset, size), b); e != nil {
		return "", e
	}
	return hash(b), nil
}
