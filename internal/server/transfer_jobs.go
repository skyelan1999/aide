package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const transferChunkSize int64 = 4 << 20

type transferPart struct {
	Source  string           `json:"source"`
	Target  string           `json:"target"`
	Size    int64            `json:"size"`
	Mod     int64            `json:"mod"`
	Dir     bool             `json:"dir"`
	Chunks  map[int64]string `json:"-"`
	Deleted bool             `json:"deleted,omitempty"`
}
type transferTop struct {
	Source     string `json:"source"`
	Target     string `json:"target"`
	Stage      string `json:"stage"`
	Dir        bool   `json:"dir"`
	Published  bool   `json:"published"`
	Publishing bool   `json:"publishing,omitempty"`
}
type transferJob struct {
	ID                  string           `json:"id"`
	Operation           string           `json:"operation"`
	Workspace           string           `json:"workspace"`
	Source              string           `json:"source"`
	Destination         string           `json:"destination"`
	SourceIdentity      string           `json:"sourceIdentity"`
	DestinationIdentity string           `json:"destinationIdentity"`
	Status              string           `json:"status"`
	Error               string           `json:"error,omitempty"`
	Created             int64            `json:"created"`
	Updated             int64            `json:"updated"`
	Size                int64            `json:"size"`
	Completed           int64            `json:"completed"`
	Concurrency         int              `json:"concurrency"`
	ChunkSize           int64            `json:"chunkSize"`
	Parts               []*transferPart  `json:"parts"`
	Tops                []*transferTop   `json:"tops"`
	UploadName          string           `json:"uploadName,omitempty"`
	UploadChunks        map[int64]string `json:"-"`
	UploadCommitted     bool             `json:"uploadCommitted,omitempty"`
	RawDownload         bool             `json:"rawDownload,omitempty"`
	DownloadVersion     string           `json:"downloadVersion,omitempty"`
	uploading           map[int64]context.CancelFunc
	uploadWG            sync.WaitGroup
	checkpointAt        time.Time
	mu                  sync.Mutex
	cancel              context.CancelFunc
}
type transferManager struct {
	app      *App
	dir      string
	mu       sync.Mutex
	jobs     map[string]*transferJob
	wg       sync.WaitGroup
	closed   bool
	slots    chan struct{}
	runners  chan struct{}
	builders chan struct{}
}
type transferCreate struct {
	Workspace       string   `json:"workspaceId"`
	Operation       string   `json:"operation"`
	Source          string   `json:"source"`
	Paths           []string `json:"paths"`
	Destination     string   `json:"destination"`
	DestinationPath string   `json:"destinationPath"`
	Name            string   `json:"name"`
	Size            int64    `json:"size"`
	Concurrency     int      `json:"concurrency"`
	RawDownload     bool     `json:"rawDownload"`
}

func (a *App) transfers() *transferManager {
	a.transferMu.Lock()
	defer a.transferMu.Unlock()
	if a.transferManager != nil {
		return a.transferManager
	}
	m := &transferManager{app: a, dir: filepath.Join(a.dataPath, "file-transfers"), jobs: map[string]*transferJob{}, slots: make(chan struct{}, 8), runners: make(chan struct{}, 2), builders: make(chan struct{}, 2)}
	_ = os.MkdirAll(m.dir, 0700)
	entries, _ := os.ReadDir(m.dir)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(m.dir, e.Name(), "job.json"))
		if err != nil {
			continue
		}
		var j transferJob
		if json.Unmarshal(b, &j) != nil || j.ID != e.Name() {
			continue
		}
		if j.Status != "complete" && j.Status != "cancelled" && j.Status != "failed" {
			j.Status = "paused"
		}
		if err = m.recoverChunks(&j); err != nil {
			j.Status = "failed"
			j.Error = err.Error()
		}
		m.jobs[j.ID] = &j
	}
	a.transferManager = m
	return m
}
func (m *transferManager) jobDir(j *transferJob) string { return filepath.Join(m.dir, j.ID) }
func (m *transferManager) save(j *transferJob) error {
	j.Updated = time.Now().UnixMilli()
	return atomicJSON(filepath.Join(m.jobDir(j), "job.json"), j)
}
func (m *transferManager) close() {
	m.mu.Lock()
	m.closed = true
	for _, j := range m.jobs {
		j.mu.Lock()
		if j.cancel != nil {
			j.cancel()
		}
		for _, cancel := range j.uploading {
			cancel()
		}
		j.mu.Unlock()
	}
	m.mu.Unlock()
	m.wg.Wait()
	for _, j := range m.jobs {
		j.uploadWG.Wait()
	}
}
func (a *App) transferBinding(id string, write bool) (string, error) {
	loc, e := a.transferLocation(id, write)
	if e != nil {
		return "", e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if loc.hasSource {
		if loc.source.Type == "relay" {
			digest, err := a.relayCredentialDigestLocked(loc.source.ID)
			if err != nil {
				return "", err
			}
			return hash([]byte(markdownSourceIdentity(loc.source) + digest)), nil
		}
		return markdownSourceIdentity(loc.source), nil
	}
	b, _ := json.Marshal(a.wsConfig.Workspace)
	return hash([]byte(a.wsID() + a.workspace.Name() + string(b))), nil
}
func (m *transferManager) check(j *transferJob) error {
	a := m.app
	a.mu.Lock()
	ws := a.wsID()
	a.mu.Unlock()
	if ws != j.Workspace {
		return errors.New("工作区已切换，传输已暂停")
	}
	if j.Operation != "upload" {
		v, e := a.transferBinding(j.Source, j.Operation == "move")
		if e != nil {
			return e
		}
		if v != j.SourceIdentity {
			return errors.New("来源配置已变化，请重新创建传输")
		}
	}
	if j.Operation != "download" {
		v, e := a.transferBinding(j.Destination, true)
		if e != nil {
			return e
		}
		if v != j.DestinationIdentity {
			return errors.New("目标配置或写权限已变化")
		}
	}
	return nil
}
func transferWorkers(n int) int {
	if n < 1 {
		return 4
	}
	if n > 8 {
		return 8
	}
	return n
}
func (m *transferManager) create(ctx context.Context, in transferCreate) (*transferJob, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case m.builders <- struct{}{}:
		defer func() { <-m.builders }()
	default:
		return nil, errors.New("传输清单创建繁忙，请稍后重试")
	}
	if in.Operation != "upload" && in.Operation != "copy" && in.Operation != "move" && in.Operation != "download" {
		return nil, errors.New("无效传输操作")
	}
	if in.RawDownload && (in.Operation != "download" || len(in.Paths) != 1) {
		return nil, errors.New("原文件快照下载需要选择一个普通文件")
	}
	if in.Destination == "" {
		in.Destination = "workspace"
	}
	if in.Source == "" {
		in.Source = "workspace"
	}
	if in.DestinationPath == "" {
		in.DestinationPath = "."
	}
	if in.DestinationPath != "." {
		if e := validTransferPath(in.DestinationPath); e != nil {
			return nil, e
		}
	}
	j := &transferJob{ID: newID(), Operation: in.Operation, Source: in.Source, Destination: in.Destination, Status: "paused", Created: time.Now().UnixMilli(), Concurrency: transferWorkers(in.Concurrency), ChunkSize: transferChunkSize}
	j.RawDownload = in.RawDownload
	m.app.mu.Lock()
	j.Workspace = m.app.wsID()
	m.app.mu.Unlock()
	if in.Workspace != "" && in.Workspace != j.Workspace {
		return nil, errors.New("工作区已切换")
	}
	var err error
	if in.Operation != "upload" {
		j.SourceIdentity, err = m.app.transferBinding(j.Source, in.Operation == "move")
		if err != nil {
			return nil, err
		}
	}
	var dst *transferFS
	if in.Operation != "download" {
		j.DestinationIdentity, err = m.app.transferBinding(j.Destination, true)
		if err != nil {
			return nil, err
		}
		dst, err = m.app.streamTransferFS(ctx, j.Destination, true)
		if err != nil {
			return nil, err
		}
		defer dst.Close()
		if err = dst.MkdirAll(in.DestinationPath); err != nil {
			return nil, err
		}
	}
	budget := transferManifestBudget{bytes: 4096 + len(j.SourceIdentity) + len(j.DestinationIdentity)}
	if in.Operation == "upload" {
		if in.Size < 0 || validTransferPath(in.Name) != nil {
			return nil, errors.New("无效文件路径或大小")
		}
		target := path.Join(in.DestinationPath, in.Name)
		if _, e := dst.Stat(target); e == nil {
			return nil, fmt.Errorf("目标已存在：%s", target)
		} else if !os.IsNotExist(e) {
			return nil, e
		}
		j.Size = in.Size
		j.UploadName = in.Name
		j.UploadChunks = map[int64]string{}
		j.Status = "uploading"
		stage := path.Join(path.Dir(target), ".aide-transfer-"+j.ID)
		j.Tops = []*transferTop{{Target: target, Stage: stage}}
		j.Parts = []*transferPart{{Source: "upload.data", Target: stage, Size: in.Size, Chunks: map[int64]string{}}}
	} else {
		if len(in.Paths) == 0 || len(in.Paths) > 1000 {
			return nil, errors.New("请选择1–1000个顶层文件或目录")
		}
		src, e := m.app.streamTransferFS(ctx, j.Source, false)
		if e != nil {
			return nil, e
		}
		defer src.Close()
		seen := map[string]bool{}
		for i, p := range in.Paths {
			if err := budget.discover(); err != nil {
				return nil, err
			}
			if validTransferPath(p) != nil || seen[p] {
				return nil, errors.New("源路径无效或重复")
			}
			for q := range seen {
				if strings.HasPrefix(p, q+"/") || strings.HasPrefix(q, p+"/") {
					return nil, errors.New("不能同时选择目录与其子项")
				}
			}
			seen[p] = true
			info, e := src.Stat(p)
			if e != nil {
				return nil, e
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return nil, errors.New("仅支持普通文件与目录")
			}
			if in.RawDownload && info.IsDir() {
				return nil, errors.New("原文件快照下载不支持目录，请使用打包下载")
			}
			target := path.Join(in.DestinationPath, path.Base(p))
			stage := path.Join(in.DestinationPath, fmt.Sprintf(".aide-transfer-%s-%d", j.ID, i))
			if in.Operation != "download" {
				if _, e = dst.Stat(target); e == nil {
					return nil, fmt.Errorf("目标已存在：%s", target)
				} else if !os.IsNotExist(e) {
					return nil, e
				}
				sl, _ := m.app.transferLocation(j.Source, false)
				dl, _ := m.app.transferLocation(j.Destination, true)
				si, e := m.app.transferIdentity(sl, p)
				if e != nil {
					return nil, e
				}
				di, e := m.app.transferIdentity(dl, target)
				if e != nil {
					return nil, e
				}
				if si == di || info.IsDir() && strings.HasPrefix(di, si+"/") {
					return nil, errors.New("不能传输到自身或子目录")
				}
			}
			top := &transferTop{Source: p, Target: target, Stage: stage, Dir: info.IsDir()}
			if err := budget.add(top); err != nil {
				return nil, err
			}
			j.Tops = append(j.Tops, top)
			var walk func(string, string, os.FileInfo, int) error
			walk = func(p, to string, info os.FileInfo, depth int) error {
				if e := ctx.Err(); e != nil {
					return e
				}
				if depth > 128 {
					return errors.New("目录层级过深")
				}
				if info.Mode()&os.ModeSymlink != 0 {
					return errors.New("传输不跟随符号链接")
				}
				if !info.IsDir() && !info.Mode().IsRegular() {
					return errors.New("不支持设备文件或管道")
				}
				part := &transferPart{Source: p, Target: to, Size: info.Size(), Mod: info.ModTime().UnixNano(), Dir: info.IsDir(), Chunks: map[int64]string{}}
				if err := budget.add(part); err != nil {
					return err
				}
				j.Parts = append(j.Parts, part)
				if !info.IsDir() {
					if info.Size() < 0 || j.Size > int64(^uint64(0)>>1)-info.Size() {
						return errors.New("文件大小超出64位范围")
					}
					j.Size += info.Size()
					return nil
				}
				return src.readDirEach(ctx, p, func(c os.FileInfo) error {
					if err := budget.discover(); err != nil {
						return err
					}
					if validTransferPath(path.Join(p, c.Name())) != nil {
						return nil
					}
					return walk(path.Join(p, c.Name()), path.Join(to, c.Name()), c, depth+1)
				})
			}
			if e = walk(p, stage, info, 0); e != nil {
				return nil, e
			}
		}
	}
	if err = m.check(j); err != nil {
		return nil, err
	}
	j.Updated = time.Now().UnixMilli()
	if err = validateTransferManifestSize(j); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(m.jobDir(j), 0700); err != nil {
		return nil, err
	}
	registered, staged := false, false
	defer func() {
		if !registered {
			if staged {
				_ = dst.Remove(j.Parts[0].Target, false)
			}
			_ = os.RemoveAll(m.jobDir(j))
		}
	}()
	if j.Operation == "upload" {
		if err = dst.CheckSpace(j.Size); err != nil {
			return nil, err
		}
		if err = dst.MkdirAll(path.Dir(j.Parts[0].Target)); err != nil {
			return nil, err
		}
		f, e := dst.Open(j.Parts[0].Target, os.O_CREATE|os.O_EXCL|os.O_RDWR)
		if e != nil {
			return nil, e
		}
		staged = true
		err = f.Truncate(j.Size)
		if err == nil {
			err = syncTransferFile(f)
		}
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	if err = m.save(j); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("传输服务正在关闭")
	}
	m.jobs[j.ID] = j
	registered = true
	return j, nil
}
