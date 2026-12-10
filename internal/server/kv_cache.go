package server

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	kvCacheDefaultCapacityMiB int64 = 1024
	kvCacheMinCapacityMiB     int64 = 16
	kvCacheMaxCapacityMiB     int64 = 1024 * 1024
	kvCacheDefaultTTLMinutes        = 24 * 60
	kvCacheMaxTTLMinutes            = 30 * 24 * 60
	kvCacheMaxEntries               = 64
	kvCacheMaxChainMessages         = 256
	kvCacheMetadataEntryBytes int64 = 32 << 10
	kvCacheManifestName             = "aide-kv-manifest.json"
)

// KVCacheSettings is an experimental, fixed-budget control plane. Cloud prefix
// caching never stores prompts or answers locally. Real KV tensors remain in the
// selected inference engine and its explicitly configured local cache backend.
type KVCacheSettings struct {
	Enabled     bool   `json:"enabled"`
	Backend     string `json:"backend"` // memory | disk
	CapacityMiB int64  `json:"capacityMiB"`
	DiskPath    string `json:"diskPath,omitempty"`
	TTLMinutes  int    `json:"ttlMinutes"`
	CloudPrefix bool   `json:"cloudPrefix"`
	LlamaCpp    bool   `json:"llamaCpp"`
	VLLM        bool   `json:"vllm"`
}

func defaultKVCacheSettings() KVCacheSettings {
	return KVCacheSettings{
		Backend: "memory", CapacityMiB: kvCacheDefaultCapacityMiB,
		TTLMinutes: kvCacheDefaultTTLMinutes, CloudPrefix: true, LlamaCpp: true, VLLM: true,
	}
}

// Real-KV engines share one fixed total budget rather than each allocating the
// full amount. Cloud prefix caching stores no tensors and takes no local share.
func kvCacheEngineBudgetMiB(cfg KVCacheSettings, engine string) int64 {
	parts := int64(0)
	if cfg.LlamaCpp {
		parts++
	}
	if cfg.VLLM {
		parts++
	}
	if parts == 0 || engine != "llamacpp" && engine != "vllm" {
		return cfg.CapacityMiB
	}
	return cfg.CapacityMiB / parts
}

func kvCacheLlamaDir(cfg KVCacheSettings) string { return filepath.Join(cfg.DiskPath, "llamacpp") }
func kvCacheVLLMDir(cfg KVCacheSettings) string  { return filepath.Join(cfg.DiskPath, "vllm") }

func (m *kvCacheManager) llamaBudgetBytes() int64 {
	return kvCacheEngineBudgetMiB(m.cfg, "llamacpp") << 20
}

func kvCacheObservedDiskUsage(path string) (int64, error) {
	var total int64
	err := filepath.WalkDir(path, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return errors.New("KV Cache 目录禁止符号链接")
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		if info.Size() > int64(^uint64(0)>>1)-total {
			return errors.New("KV Cache 用量统计溢出")
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func normalizeKVCacheDefaults(cfg *KVCacheSettings) {
	legacyZero := *cfg == (KVCacheSettings{})
	if cfg.Backend == "" {
		cfg.Backend = "memory"
	}
	if cfg.CapacityMiB == 0 {
		cfg.CapacityMiB = kvCacheDefaultCapacityMiB
	}
	if cfg.TTLMinutes == 0 {
		cfg.TTLMinutes = kvCacheDefaultTTLMinutes
	}
	// A completely absent legacy object must retain the opt-in feature defaults.
	// Explicit false values are preserved once any cache field is present.
	if legacyZero {
		defaults := defaultKVCacheSettings()
		cfg.CloudPrefix, cfg.LlamaCpp, cfg.VLLM = defaults.CloudPrefix, defaults.LlamaCpp, defaults.VLLM
	}
}

func normalizeKVCacheSettings(data string, in KVCacheSettings) (KVCacheSettings, error) {
	normalizeKVCacheDefaults(&in)
	if in.Backend != "memory" && in.Backend != "disk" {
		return KVCacheSettings{}, errors.New("KV Cache 存储类型仅支持 memory 或 disk")
	}
	if in.CapacityMiB < kvCacheMinCapacityMiB || in.CapacityMiB > kvCacheMaxCapacityMiB {
		return KVCacheSettings{}, fmt.Errorf("KV Cache 固定容量须在 %d–%d MiB 之间", kvCacheMinCapacityMiB, kvCacheMaxCapacityMiB)
	}
	if in.TTLMinutes < 1 || in.TTLMinutes > kvCacheMaxTTLMinutes {
		return KVCacheSettings{}, fmt.Errorf("KV Cache 生命周期须在 1–%d 分钟之间", kvCacheMaxTTLMinutes)
	}
	if in.Backend == "disk" {
		if strings.TrimSpace(in.DiskPath) == "" {
			in.DiskPath = filepath.Join(data, "kv-cache")
		}
		if !filepath.IsAbs(in.DiskPath) {
			return KVCacheSettings{}, errors.New("KV Cache 磁盘路径必须是固定的绝对路径")
		}
		in.DiskPath = filepath.Clean(in.DiskPath)
		volume := filepath.VolumeName(in.DiskPath) + string(os.PathSeparator)
		if in.DiskPath == string(os.PathSeparator) || (filepath.VolumeName(in.DiskPath) != "" && in.DiskPath == volume) {
			return KVCacheSettings{}, errors.New("KV Cache 不能直接使用文件系统根目录")
		}
	} else {
		in.DiskPath = ""
	}
	return in, nil
}

type kvCacheEntry struct {
	Key       string    `json:"key"`
	Provider  string    `json:"provider"`
	Model     string    `json:"model"`
	Slot      int       `json:"slot"`
	File      string    `json:"file,omitempty"`
	Size      int64     `json:"size"`
	Chain     []string  `json:"chain"`
	UpdatedAt time.Time `json:"updatedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type kvCacheManifest struct {
	Version    int            `json:"version"`
	Generation uint64         `json:"generation"`
	Entries    []kvCacheEntry `json:"entries"`
}

type kvCacheStats struct {
	CapacityBytes     int64  `json:"capacityBytes"`
	UsedBytes         int64  `json:"usedBytes"`
	ManagedBytes      int64  `json:"managedBytes"`
	EntryCount        int    `json:"entryCount"`
	ActiveLeases      int    `json:"activeLeases"`
	PrefixRequests    uint64 `json:"prefixRequests"`
	Restores          uint64 `json:"restores"`
	RestoredTokens    uint64 `json:"restoredTokens"`
	Saves             uint64 `json:"saves"`
	SavedTokens       uint64 `json:"savedTokens"`
	Evictions         uint64 `json:"evictions"`
	Expirations       uint64 `json:"expirations"`
	OverflowRollbacks uint64 `json:"overflowRollbacks"`
	CachedTokens      uint64 `json:"cachedTokens"`
	Generation        uint64 `json:"generation"`
	LastError         string `json:"lastError,omitempty"`
}

type kvCacheSlot struct {
	token chan struct{}
}

func newKVCacheSlot() *kvCacheSlot {
	s := &kvCacheSlot{token: make(chan struct{}, 1)}
	s.token <- struct{}{}
	return s
}

func (s *kvCacheSlot) acquire(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.token:
		if err := ctx.Err(); err != nil {
			s.release()
			return err
		}
		return nil
	}
}

func (s *kvCacheSlot) release() { s.token <- struct{}{} }

type kvCacheManager struct {
	mu         sync.Mutex
	dataPath   string
	cfg        KVCacheSettings
	entries    map[string]*kvCacheEntry
	slots      map[string]*kvCacheSlot
	stats      kvCacheStats
	generation uint64
	closed     bool
	ctx        context.Context
	cancel     context.CancelFunc
	wg         sync.WaitGroup
	leaseWG    sync.WaitGroup
	now        func() time.Time
}

func newKVCacheManager(data string, cfg KVCacheSettings) *kvCacheManager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &kvCacheManager{
		dataPath: data, cfg: cfg, entries: map[string]*kvCacheEntry{}, slots: map[string]*kvCacheSlot{},
		generation: 1, ctx: ctx, cancel: cancel, now: time.Now,
	}
	m.stats.Generation = 1
	return m
}

func (m *kvCacheManager) Start() error {
	cfg, err := normalizeKVCacheSettings(m.dataPath, m.cfg)
	if err != nil {
		return err
	}
	m.cfg = cfg
	if cfg.Enabled && cfg.Backend == "disk" {
		if err := prepareKVCacheDiskPath(cfg.DiskPath); err != nil {
			return err
		}
		if cfg.LlamaCpp {
			if err := prepareKVCacheDiskPath(kvCacheLlamaDir(cfg)); err != nil {
				return err
			}
		}
		if cfg.VLLM {
			if err := prepareKVCacheDiskPath(kvCacheVLLMDir(cfg)); err != nil {
				return err
			}
		}
		if err := m.loadManifest(); err != nil {
			return err
		}
	}
	if err := writeLMCacheConfig(m.dataPath, cfg); err != nil {
		return err
	}
	if cfg.Enabled {
		m.wg.Add(1)
		go m.reclaimLoop()
	}
	return nil
}

func (m *kvCacheManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.generation++
	m.stats.Generation = m.generation
	m.mu.Unlock()
	m.cancel()
	m.leaseWG.Wait()
	m.wg.Wait()
}

func (m *kvCacheManager) capacityBytes() int64 { return m.cfg.CapacityMiB << 20 }

func (m *kvCacheManager) managedBytesLocked() int64 {
	used := int64(0)
	for _, entry := range m.entries {
		used += entry.Size + kvCacheMetadataEntryBytes
	}
	return used
}

func (m *kvCacheManager) setErrorLocked(err error) {
	if err != nil {
		m.stats.LastError = err.Error()
	}
}
