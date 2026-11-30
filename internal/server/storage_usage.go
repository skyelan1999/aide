package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type StorageUsage struct {
	ID           string         `json:"id"`
	LogicalBytes int64          `json:"logicalBytes"`
	Files        int64          `json:"files"`
	Directories  int64          `json:"directories"`
	Errors       int64          `json:"errors"`
	Children     []StorageUsage `json:"children,omitempty"`
}

type StorageDiskUsage struct {
	ID             string `json:"id"`
	LogicalBytes   int64  `json:"logicalBytes"`
	Files          int64  `json:"files"`
	Errors         int64  `json:"errors"`
	AvailableBytes int64  `json:"availableBytes"`
}

// scanStorageUsage measures logical file sizes and never follows symbolic
// links. Data children are grouped by their top-level directory; root-level
// files are aggregated so the API does not expose arbitrary file names.
func scanStorageUsage(ctx context.Context, root string, includeChildren bool, excludedTopLevel ...string) (StorageUsage, error) {
	return scanStorageUsageWithProgress(ctx, root, includeChildren, nil, excludedTopLevel...)
}

func scanStorageUsageWithProgress(ctx context.Context, root string, includeChildren bool, progress func(StorageUsage), excludedTopLevel ...string) (StorageUsage, error) {
	result := StorageUsage{}
	lastProgress := time.Now()
	groups := map[string]*StorageUsage{}
	excluded := map[string]bool{}
	for _, name := range excludedTopLevel {
		excluded[name] = true
	}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			if path == root {
				return walkErr
			}
			result.Errors++
			if entry != nil && entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if path == root {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			result.Errors++
			return nil
		}
		if excluded[rel] && entry.IsDir() {
			return filepath.SkipDir
		}
		group := "_root"
		if strings.ContainsRune(rel, filepath.Separator) {
			group = strings.Split(rel, string(filepath.Separator))[0]
		}
		if includeChildren && groups[group] == nil {
			groups[group] = &StorageUsage{ID: group}
		}
		if entry.IsDir() {
			result.Directories++
			if includeChildren {
				groups[group].Directories++
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			result.Errors++
			return nil
		}
		result.Files++
		result.LogicalBytes += info.Size()
		if progress != nil && result.Files%128 == 0 && time.Since(lastProgress) >= 500*time.Millisecond {
			lastProgress = time.Now()
			progress(result)
		}
		if includeChildren {
			groups[group].Files++
			groups[group].LogicalBytes += info.Size()
		}
		return nil
	})
	if err != nil {
		return result, err
	}
	if includeChildren {
		for _, group := range groups {
			result.Children = append(result.Children, *group)
		}
		sort.Slice(result.Children, func(i, j int) bool {
			if result.Children[i].LogicalBytes != result.Children[j].LogicalBytes {
				return result.Children[i].LogicalBytes > result.Children[j].LogicalBytes
			}
			return result.Children[i].ID < result.Children[j].ID
		})
	}
	return result, nil
}

func storageAvailableBytes(path string) int64 {
	root, err := os.OpenRoot(path)
	if err != nil {
		return -1
	}
	defer root.Close()
	available, err := transferAvailableBytes(root)
	if err != nil {
		return -1
	}
	return available
}

const storageSnapshotsDir = "storage-usage-snapshots"
const maxStorageSnapshot = 8 << 20

type storageScanScope struct {
	key, dataPath, workPath string
	remote                  bool
}

type storageSnapshot struct {
	Version             int                `json:"version"`
	GeneratedAt         time.Time          `json:"generatedAt"`
	Measurement         string             `json:"measurement"`
	Data                StorageUsage       `json:"data"`
	Workspace           StorageUsage       `json:"workspace"`
	WorkspaceExclusions []string           `json:"workspaceExclusions"`
	WorkspaceAudit      map[string]any     `json:"workspaceAudit"`
	Disks               []StorageDiskUsage `json:"disks"`
	Capacity            map[string]int64   `json:"capacity"`
}

type storagePhaseTotal struct {
	Categories   []StorageUsage `json:"categories,omitempty"`
	Files        int64          `json:"files"`
	LogicalBytes int64          `json:"logicalBytes"`
}

type storageScanProgress struct {
	CompletedData *storagePhaseTotal `json:"completedData,omitempty"`
	State         string             `json:"state"`
	Phase         string             `json:"phase,omitempty"`
	Files         int64              `json:"files"`
	LogicalBytes  int64              `json:"logicalBytes"`
}

type storageScanManager struct {
	mu       sync.Mutex
	active   bool
	key      string
	progress storageScanProgress
}

func (a *App) storageScanScope() storageScanScope {
	a.mu.Lock()
	defer a.mu.Unlock()
	wc := a.wsConfig.Workspace
	work := a.workPath
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if !strings.EqualFold(wc.Mode, "ssh") && a.containerAbs != "" {
		work = a.containerAbs
	}
	remote := strings.EqualFold(wc.Mode, "ssh")
	// Hash the scope locally without exposing host names, usernames or paths.
	b, _ := json.Marshal([]any{a.dataPath, work, wc.Mode, wc.Path, wc.Host, wc.Port, wc.Username})
	sum := sha256.Sum256(b)
	return storageScanScope{hex.EncodeToString(sum[:]), a.dataPath, work, remote}
}

func (s storageScanScope) snapshotPath() string {
	return filepath.Join(s.dataPath, storageSnapshotsDir, s.key+".json")
}

func (s storageScanScope) readSnapshot() (*storageSnapshot, error) {
	root, err := os.OpenRoot(s.dataPath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	name := filepath.Join(storageSnapshotsDir, s.key+".json")
	info, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxStorageSnapshot {
		return nil, errors.New("invalid storage snapshot file")
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxStorageSnapshot+1))
	if err != nil {
		return nil, err
	}
	var snapshot storageSnapshot
	if len(raw) > maxStorageSnapshot || json.Unmarshal(raw, &snapshot) != nil ||
		snapshot.Version != 2 || snapshot.GeneratedAt.IsZero() || snapshot.Measurement != "logical-file-bytes" {
		return nil, errors.New("invalid storage snapshot")
	}
	return &snapshot, nil
}

func (a *App) storageUsageHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	scope := a.storageScanScope()
	manager := &a.storageScan
	if r.Method == http.MethodPost {
		manager.mu.Lock()
		if manager.active {
			same := manager.key == scope.key
			manager.mu.Unlock()
			if !same {
				fail(w, http.StatusConflict, errors.New("已有存储扫描在运行，请稍后重试"))
				return
			}
			jsonOut(w, http.StatusAccepted, map[string]bool{"accepted": true})
			return
		}
		manager.active, manager.key = true, scope.key
		manager.progress = storageScanProgress{State: "running", Phase: "aide-data"}
		manager.mu.Unlock()
		a.background(func() { manager.scan(a.bgCtx, scope) })
		jsonOut(w, http.StatusAccepted, map[string]bool{"accepted": true})
		return
	}
	manager.mu.Lock()
	scan := storageScanProgress{State: "idle"}
	if manager.key == scope.key {
		scan = manager.progress
	}
	manager.mu.Unlock()
	snapshot, err := scope.readSnapshot()
	if err != nil {
		// Do not prevent a user-initiated rescan from repairing this cache.
		log.Printf("存储扫描快照不可读: %v", err)
	}
	jsonOut(w, http.StatusOK, map[string]any{
		"snapshot":            snapshot,
		"scan":                scan,
		"snapshotUnavailable": err != nil,
	})
}

func (m *storageScanManager) scan(parent context.Context, s storageScanScope) {
	ctx, cancel := context.WithTimeout(parent, 20*time.Minute)
	defer cancel()
	progress := func(phase string, partial StorageUsage) {
		m.mu.Lock()
		if phase == "aide-data-complete" {
			categories := partial.Children[:min(len(partial.Children), 8)]
			m.progress.CompletedData = &storagePhaseTotal{Files: partial.Files, LogicalBytes: partial.LogicalBytes, Categories: categories}
		} else {
			m.progress.State, m.progress.Phase = "running", phase
			m.progress.Files, m.progress.LogicalBytes = partial.Files, partial.LogicalBytes
		}
		m.mu.Unlock()
	}
	snapshot, err := buildStorageSnapshot(ctx, s, progress)
	if err == nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else {
			var b []byte
			b, err = json.Marshal(snapshot)
			if err == nil && len(b) > maxStorageSnapshot {
				err = errors.New("storage snapshot exceeds size limit")
			}
			if err == nil {
				dir := filepath.Dir(s.snapshotPath())
				err = os.MkdirAll(dir, 0700)
				if err == nil {
					var info os.FileInfo
					info, err = os.Lstat(dir)
					if err == nil && !info.IsDir() {
						err = errors.New("storage snapshot directory is not a real directory")
					}
				}
			}
			if err == nil {
				err = atomicJSONBytes(s.snapshotPath(), b)
			}
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.active = false
	m.progress = storageScanProgress{State: "idle"}
	if err != nil {
		log.Printf("存储扫描失败: %v", err)
		m.progress.State = "failed"
	}
}

func buildStorageSnapshot(ctx context.Context, scope storageScanScope, progress func(string, StorageUsage)) (storageSnapshot, error) {
	data, err := scanStorageUsageWithProgress(ctx, scope.dataPath, true, func(s StorageUsage) {
		progress("aide-data", s)
	}, storageSnapshotsDir)
	if err != nil {
		return storageSnapshot{}, err
	}
	progress("aide-data-complete", data)
	data.ID = "aide-data"
	dataAvailable := storageAvailableBytes(scope.dataPath)
	disks := []StorageDiskUsage{{
		ID: data.ID, LogicalBytes: data.LogicalBytes, Files: data.Files, Errors: data.Errors, AvailableBytes: dataAvailable,
	}}
	workspace := StorageUsage{ID: "current-workspace"}
	workspaceAvailable := int64(-1)
	workspaceAudit := map[string]any{"included": true, "reason": ""}
	if scope.remote {
		workspaceAudit = map[string]any{"included": false, "reason": "ssh-source"}
	} else {
		progress("current-workspace", StorageUsage{})
		workspace, err = scanStorageUsageWithProgress(ctx, scope.workPath, false, func(s StorageUsage) {
			progress("current-workspace", s)
		}, ".aide-data")
		if err != nil {
			return storageSnapshot{}, err
		}
		workspace.ID = "current-workspace"
		workspaceAvailable = storageAvailableBytes(scope.workPath)
		disks = append(disks, StorageDiskUsage{
			ID: workspace.ID, LogicalBytes: workspace.LogicalBytes, Files: workspace.Files, Errors: workspace.Errors, AvailableBytes: workspaceAvailable,
		})
	}
	return storageSnapshot{
		Version: 2, GeneratedAt: time.Now().UTC(), Measurement: "logical-file-bytes",
		Data: data, Workspace: workspace, WorkspaceExclusions: []string{".aide-data"}, WorkspaceAudit: workspaceAudit,
		Disks: disks, Capacity: map[string]int64{"dataAvailableBytes": dataAvailable, "workspaceAvailableBytes": workspaceAvailable},
	}, nil
}
