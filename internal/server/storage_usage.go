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

type StorageWorktreeUsage struct {
	Name         string `json:"name"`
	State        string `json:"state"`
	LogicalBytes int64  `json:"logicalBytes"`
	Files        int64  `json:"files"`
	Errors       int64  `json:"errors"`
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
	key, legacyKey, dataPath, displayPath string
}

type storageSnapshot struct {
	Version             int                    `json:"version"`
	GeneratedAt         time.Time              `json:"generatedAt"`
	Measurement         string                 `json:"measurement"`
	Data                StorageUsage           `json:"data"`
	ChatStorage         StorageUsage           `json:"chatStorage"`
	Worktrees           StorageUsage           `json:"worktrees"`
	WorktreeItems       []StorageWorktreeUsage `json:"worktreeItems,omitempty"`
	Visualizations      StorageUsage           `json:"visualizations"`
	Workspace           StorageUsage           `json:"workspace"`
	WorkspaceExclusions []string               `json:"workspaceExclusions"`
	WorkspaceAudit      map[string]any         `json:"workspaceAudit"`
	Disks               []StorageDiskUsage     `json:"disks"`
	Capacity            map[string]int64       `json:"capacity"`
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
	// This page measures Aide's local data and registered managed worktrees.
	// The currently selected workspace is deliberately outside this scope.
	b, _ := json.Marshal([]string{a.dataPath})
	sum := sha256.Sum256(b)
	key := hex.EncodeToString(sum[:])
	// Read the previous workspace-scoped cache once so users keep seeing their
	// last Aide-data measurement until the new device-scoped scan completes.
	wc := a.wsConfig.Workspace
	work := a.workPath
	if a.workspace != nil {
		work = a.workspace.Name()
	}
	if !strings.EqualFold(wc.Mode, "ssh") && a.containerAbs != "" {
		work = a.containerAbs
	}
	legacy, _ := json.Marshal([]any{a.dataPath, work, wc.Mode, wc.Path, wc.Host, wc.Port, wc.Username})
	legacySum := sha256.Sum256(legacy)
	return storageScanScope{
		key: key, legacyKey: hex.EncodeToString(legacySum[:]),
		dataPath: a.dataPath, displayPath: storageDataDisplayPath(a.dataPath),
	}
}

func storageDataDisplayPath(dataPath string) string {
	if hostPath := strings.TrimSpace(os.Getenv("AIDE_DATA_DISPLAY_PATH")); filepath.IsAbs(hostPath) {
		return filepath.Clean(hostPath)
	}
	// /data is the private container mount, not a useful device path. Other
	// data roots are already native paths and remain visible as-is.
	if filepath.Clean(dataPath) == "/data" {
		return ""
	}
	return dataPath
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
		if s.legacyKey == "" || s.legacyKey == s.key {
			return nil, nil
		}
		name = filepath.Join(storageSnapshotsDir, s.legacyKey+".json")
		info, err = root.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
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
		(snapshot.Version != 2 && snapshot.Version != 3) || snapshot.GeneratedAt.IsZero() || snapshot.Measurement != "logical-file-bytes" {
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
		"dataDirectory":       scope.displayPath,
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
	chatStorage, worktreeUsage, worktreeItems, visualizations := storageDeviceBreakdown(ctx, scope.dataPath, data, progress)
	if err := ctx.Err(); err != nil {
		return storageSnapshot{}, err
	}
	dataAvailable := storageAvailableBytes(scope.dataPath)
	disks := []StorageDiskUsage{{
		ID: data.ID, LogicalBytes: data.LogicalBytes, Files: data.Files, Errors: data.Errors, AvailableBytes: dataAvailable,
	}}
	return storageSnapshot{
		Version: 3, GeneratedAt: time.Now().UTC(), Measurement: "logical-file-bytes",
		Data: data, Workspace: StorageUsage{ID: "current-workspace"},
		WorkspaceAudit: map[string]any{"included": false, "reason": "not-included"},
		ChatStorage:    chatStorage, Worktrees: worktreeUsage, WorktreeItems: worktreeItems, Visualizations: visualizations,
		Disks: disks, Capacity: map[string]int64{"dataAvailableBytes": dataAvailable},
	}, nil
}

func storageDeviceBreakdown(ctx context.Context, dataPath string, data StorageUsage, progress func(string, StorageUsage)) (StorageUsage, StorageUsage, []StorageWorktreeUsage, StorageUsage) {
	chat := StorageUsage{ID: "chat-storage"}
	if measured, err := scanStorageUsageWithProgress(ctx, filepath.Join(dataPath, sessionsDirName), true, nil); err == nil {
		chat = measured
		chat.ID = "chat-storage"
	} else if !errors.Is(err, os.ErrNotExist) {
		chat.Errors++
	}

	visualizations := StorageUsage{ID: "visualizations"}
	for _, item := range data.Children {
		if item.ID == "visualizations" || item.ID == "visualization" {
			visualizations.Files += item.Files
			visualizations.Directories += item.Directories
			visualizations.Errors += item.Errors
			visualizations.LogicalBytes += item.LogicalBytes
		}
	}

	worktrees := StorageUsage{ID: "worktrees"}
	entries, err := loadManagedWorktreesFile(filepath.Join(dataPath, "config", "worktrees.json"))
	items := make([]StorageWorktreeUsage, 0, len(entries))
	if err != nil {
		worktrees.Errors++
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.State != "ready" && entry.State != "archived" {
			continue
		}
		root, ok := managedWorktreeStorageRoot(entry)
		if !ok || seen[root] {
			continue
		}
		seen[root] = true
		if progress != nil {
			progress("worktrees", worktrees)
		}
		usage, scanErr := scanStorageUsageWithProgress(ctx, root, false, func(partial StorageUsage) {
			if progress != nil {
				progress("worktrees", StorageUsage{
					ID: "worktrees", Files: worktrees.Files + partial.Files,
					LogicalBytes: worktrees.LogicalBytes + partial.LogicalBytes,
					Errors:       worktrees.Errors + partial.Errors,
				})
			}
		}, ".aide-data", filepath.Join(".cache", "aide", "worktrees"))
		item := StorageWorktreeUsage{Name: entry.Name, State: entry.State}
		if scanErr != nil {
			item.Errors++
			worktrees.Errors++
		} else {
			item.Files, item.Errors, item.LogicalBytes = usage.Files, usage.Errors, usage.LogicalBytes
			worktrees.Files += usage.Files
			worktrees.Errors += usage.Errors
			worktrees.LogicalBytes += usage.LogicalBytes
			worktrees.Directories += usage.Directories
		}
		items = append(items, item)
	}
	if progress != nil {
		progress("worktrees", worktrees)
	}
	return chat, worktrees, items, visualizations
}

func managedWorktreeStorageRoot(entry ManagedWorktree) (string, bool) {
	if entry.ID == "" || entry.BasePath == "" || entry.Path == "" || !filepath.IsAbs(entry.BasePath) || !filepath.IsAbs(entry.Path) ||
		filepath.Base(entry.ID) != entry.ID || entry.ID == "." || entry.ID == ".." {
		return "", false
	}
	base := filepath.Clean(entry.BasePath)
	root := filepath.Join(base, ".cache", "aide", "worktrees", entry.ID)
	if filepath.Clean(entry.Path) != root {
		return "", false
	}
	current := base
	for _, part := range []string{"", ".cache", "aide", "worktrees", entry.ID} {
		if part != "" {
			current = filepath.Join(current, part)
		}
		info, err := os.Lstat(current)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", false
		}
	}
	return root, true
}
