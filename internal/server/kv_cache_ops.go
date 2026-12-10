package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ===== 配置、统计与引擎适配（自 kv_cache.go 拆出，内容与顺序不变）=====

// Reclaim expires idle entries. The next request also erases a stale llama.cpp
// slot before reuse, so an offline engine never leaves ambiguous restore state.
func (m *kvCacheManager) Reclaim(ctx context.Context) error {
	m.mu.Lock()
	keys := make([]string, 0, len(m.slots))
	for key := range m.slots {
		keys = append(keys, key)
	}
	m.mu.Unlock()
	sort.Strings(keys)
	for _, key := range keys {
		m.mu.Lock()
		slot := m.slots[key]
		m.mu.Unlock()
		if slot == nil {
			continue
		}
		if err := slot.acquire(ctx); err != nil {
			return err
		}
		m.mu.Lock()
		entry := m.entries[key]
		if entry != nil && !m.now().Before(entry.ExpiresAt) {
			m.removeEntryLocked(key)
			m.stats.Expirations++
			if err := m.saveManifestLocked(); err != nil {
				m.setErrorLocked(err)
			}
		}
		m.mu.Unlock()
		slot.release()
	}
	return nil
}

func ensureVLLMStopped(ctx context.Context, engines []Settings) error {
	for _, cfg := range engines {
		if kvCacheEngineForConfig(cfg) != "vllm" {
			continue
		}
		u, err := url.Parse(cfg.BaseURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return errors.New("vLLM Base URL 无效，无法确认引擎是否已停止")
		}
		u.Path = strings.TrimRight(u.Path, "/") + "/models"
		u.RawPath, u.RawQuery, u.Fragment = "", "", ""
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return err
		}
		if cfg.APIKey != "" {
			req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		}
		client := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// A configured engine that no longer accepts TCP connections has no
			// live process whose in-memory or disk cache we could disrupt.
			continue
		}
		resp.Body.Close()
		return errors.New("vLLM 仍在运行；请先停止引擎，再清空或更改其 KV Cache")
	}
	return nil
}

// Clear waits for active slot leases, best-effort erases configured engine
// slots, then removes only Aide-owned manifest and slot files.
func (m *kvCacheManager) Clear(ctx context.Context, engines []Settings) error {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	if cfg.Enabled && cfg.VLLM {
		if err := ensureVLLMStopped(ctx, engines); err != nil {
			return err
		}
	}
	m.mu.Lock()
	keys := make([]string, 0, len(m.slots))
	for key := range m.slots {
		keys = append(keys, key)
	}
	m.mu.Unlock()
	sort.Strings(keys)
	for _, key := range keys {
		m.mu.Lock()
		slot := m.slots[key]
		m.mu.Unlock()
		if slot == nil {
			continue
		}
		if err := slot.acquire(ctx); err != nil {
			return err
		}
		defer slot.release()
	}
	var actionErrors []error
	if cfg.Enabled && cfg.LlamaCpp {
		for _, engineCfg := range engines {
			if kvCacheEngineForConfig(engineCfg) != "llamacpp" {
				continue
			}
			if _, err := llamaSlotAction(ctx, engineCfg, 0, "erase", ""); err != nil {
				actionErrors = append(actionErrors, err)
			}
		}
	}
	m.mu.Lock()
	if len(actionErrors) > 0 {
		m.setErrorLocked(fmt.Errorf("引擎槽位清理未全部确认；下次使用仍会先擦除: %w", errors.Join(actionErrors...)))
	}
	for key := range m.entries {
		m.removeEntryLocked(key)
	}
	m.generation++
	m.stats.Generation = m.generation
	err := m.saveManifestLocked()
	if cfg.Enabled && cfg.Backend == "disk" && cfg.VLLM {
		if removeErr := os.RemoveAll(kvCacheVLLMDir(cfg)); removeErr != nil {
			err = errors.Join(err, removeErr)
		} else if prepareErr := prepareKVCacheDiskPath(kvCacheVLLMDir(cfg)); prepareErr != nil {
			err = errors.Join(err, prepareErr)
		}
	}
	m.setErrorLocked(err)
	m.mu.Unlock()
	return err
}

func (m *kvCacheManager) Configure(ctx context.Context, cfg KVCacheSettings, engines []Settings) error {
	next, err := normalizeKVCacheSettings(m.dataPath, cfg)
	if err != nil {
		return err
	}
	m.mu.Lock()
	previous := m.cfg
	m.mu.Unlock()
	rollback := func(cause error) error {
		m.mu.Lock()
		m.cfg = previous
		m.entries = map[string]*kvCacheEntry{}
		m.generation++
		m.stats.Generation = m.generation
		m.mu.Unlock()
		errs := []error{cause}
		if previous.Enabled && previous.Backend == "disk" {
			paths := []string{previous.DiskPath}
			if previous.LlamaCpp {
				paths = append(paths, kvCacheLlamaDir(previous))
			}
			if previous.VLLM {
				paths = append(paths, kvCacheVLLMDir(previous))
			}
			for _, path := range paths {
				if err := prepareKVCacheDiskPath(path); err != nil {
					errs = append(errs, err)
				}
			}
			if err := m.loadManifest(); err != nil {
				errs = append(errs, err)
			}
		}
		if err := writeLMCacheConfig(m.dataPath, previous); err != nil {
			errs = append(errs, err)
		}
		err := errors.Join(errs...)
		m.mu.Lock()
		m.setErrorLocked(err)
		m.mu.Unlock()
		return err
	}
	if next.Enabled && next.Backend == "disk" {
		if err := prepareKVCacheDiskPath(next.DiskPath); err != nil {
			return err
		}
		if next.LlamaCpp {
			if err := prepareKVCacheDiskPath(kvCacheLlamaDir(next)); err != nil {
				return err
			}
		}
		if next.VLLM {
			if err := prepareKVCacheDiskPath(kvCacheVLLMDir(next)); err != nil {
				return err
			}
		}
	}
	if err := m.Clear(ctx, engines); err != nil {
		return fmt.Errorf("清理上一代 KV Cache 未完成: %w", err)
	}
	m.mu.Lock()
	m.cfg = next
	m.generation++
	m.stats.Generation = m.generation
	m.stats.LastError = ""
	m.entries = map[string]*kvCacheEntry{}
	m.mu.Unlock()
	if next.Enabled && next.Backend == "disk" {
		if err := m.loadManifest(); err != nil {
			return rollback(err)
		}
	}
	if err := writeLMCacheConfig(m.dataPath, next); err != nil {
		return rollback(err)
	}
	return nil
}

func (m *kvCacheManager) ObserveUsage(usage TokenUsage) {
	if usage.CacheHit <= 0 {
		return
	}
	m.mu.Lock()
	if m.cfg.Enabled {
		m.stats.CachedTokens += uint64(usage.CacheHit)
	}
	m.mu.Unlock()
}

func (m *kvCacheManager) Stats() kvCacheStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	stats := m.stats
	stats.CapacityBytes = m.capacityBytes()
	stats.ManagedBytes = m.managedBytesLocked()
	stats.UsedBytes = stats.ManagedBytes
	if m.cfg.Enabled && m.cfg.Backend == "disk" {
		observed, err := kvCacheObservedDiskUsage(m.cfg.DiskPath)
		if err != nil {
			m.setErrorLocked(err)
			stats.LastError = err.Error()
		} else {
			stats.UsedBytes = observed
		}
	}
	stats.EntryCount = len(m.entries)
	stats.Generation = m.generation
	return stats
}

func writeLMCacheConfig(data string, cfg KVCacheSettings) error {
	if err := os.MkdirAll(ConfigDir(data), 0o700); err != nil {
		return err
	}
	path := filepath.Join(ConfigDir(data), "lmcache.yaml")
	var b strings.Builder
	b.WriteString("# Generated by Aide experimental KV Cache. Fixed budget; do not edit while engines are running.\n")
	b.WriteString("chunk_size: 256\ncache_policy: LRU\nsave_decode_cache: false\nenable_lazy_memory_allocator: false\nrun_script_api_enabled: false\ninternal_api_server_enabled: false\n")
	if !cfg.Enabled || !cfg.VLLM {
		b.WriteString("local_cpu: false\nlocal_disk: null\n")
		return atomicJSONBytes(path, []byte(b.String()))
	}
	budgetMiB := kvCacheEngineBudgetMiB(cfg, "vllm")
	if cfg.Backend == "memory" {
		b.WriteString("local_cpu: true\nlocal_disk: null\nmax_local_cpu_size: ")
		b.WriteString(strconv.FormatFloat(float64(budgetMiB)/1024, 'f', 6, 64))
		b.WriteString("\nreserve_local_cpu_size: 0.0\n")
	} else {
		b.WriteString("local_cpu: false\nlocal_disk: ")
		quoted, _ := json.Marshal(kvCacheVLLMDir(cfg))
		b.Write(quoted)
		b.WriteString("\nmax_local_disk_size: ")
		b.WriteString(strconv.FormatFloat(float64(budgetMiB)/1024, 'f', 6, 64))
		b.WriteString("\n")
	}
	return atomicJSONBytes(path, []byte(b.String()))
}

func llamaLaunchArgs(cfg KVCacheSettings) []string {
	if cfg.Backend == "memory" {
		return []string{"--cache-ram", strconv.FormatInt(kvCacheEngineBudgetMiB(cfg, "llamacpp"), 10)}
	}
	return []string{"--slot-save-path", kvCacheLlamaDir(cfg)}
}

func (a *App) kvCacheStatusLocked() map[string]any {
	cfg := a.settings.KVCache
	status := map[string]any{
		"config": cfg, "stats": a.kvCache.Stats(), "experimental": true,
		"fixedCapacity": true, "engineRestartRequired": cfg.Enabled && (cfg.LlamaCpp || cfg.VLLM),
		"llamaLaunchArgs":    llamaLaunchArgs(cfg),
		"lmcacheConfigPath":  filepath.Join(ConfigDir(a.dataPath), "lmcache.yaml"),
		"lmcacheEnvironment": map[string]string{"LMCACHE_CONFIG_FILE": filepath.Join(ConfigDir(a.dataPath), "lmcache.yaml")},
		"notes": []string{
			"云端前缀缓存只保存哈希键，不保存提示词或答案；节省量以提供商 cached_tokens 为准。",
			"固定总预算在同时启用的真实 KV 引擎间均分；llama.cpp 与 LMCache 使用独立子目录，磁盘统计包含二者文件。",
			"llama.cpp 磁盘模式要求 Aide 与引擎共享同一固定目录；内存模式需在引擎启动参数中设置同等固定 --cache-ram。",
			"TTL 仅管理 Aide 的 llama.cpp 条目；LMCache 内部 LRU 由引擎执行，清理或变更 vLLM 缓存前必须停止引擎。",
			"vLLM 需以生成的 LMCACHE_CONFIG_FILE 和 LMCacheConnectorV1 重启；Aide 不把配置写入成功计作 KV 命中。",
		},
	}
	return status
}

func (a *App) kvCacheAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.mu.Lock()
		status := a.kvCacheStatusLocked()
		a.mu.Unlock()
		jsonOut(w, 200, status)
	case http.MethodPut:
		var cfg KVCacheSettings
		if err := decode(w, r, &cfg); err != nil {
			fail(w, 400, err)
			return
		}
		a.mu.Lock()
		engines := a.kvCacheEngineConfigsLocked()
		a.mu.Unlock()
		normalized, err := normalizeKVCacheSettings(a.dataPath, cfg)
		if err != nil {
			fail(w, 400, err)
			return
		}
		if err := a.kvCache.Configure(r.Context(), normalized, engines); err != nil {
			fail(w, 400, err)
			return
		}
		a.mu.Lock()
		previous := a.settings.KVCache
		a.settings.KVCache = normalized
		if err := atomicJSON(SettingsPath(a.dataPath), a.settings); err != nil {
			a.settings.KVCache = previous
			a.mu.Unlock()
			rollbackCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			rollbackErr := a.kvCache.Configure(rollbackCtx, previous, engines)
			cancel()
			if rollbackErr != nil {
				err = fmt.Errorf("%w；运行时缓存配置回滚失败: %v", err, rollbackErr)
			}
			fail(w, 500, err)
			return
		}
		status := a.kvCacheStatusLocked()
		a.mu.Unlock()
		jsonOut(w, 200, status)
	case http.MethodDelete:
		a.mu.Lock()
		engines := a.kvCacheEngineConfigsLocked()
		a.mu.Unlock()
		if err := a.kvCache.Clear(r.Context(), engines); err != nil {
			fail(w, 409, err)
			return
		}
		a.mu.Lock()
		status := a.kvCacheStatusLocked()
		a.mu.Unlock()
		jsonOut(w, 200, status)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func kvCacheAdapterSignature(providers []ModelProvider) string {
	parts := make([]string, 0, len(providers))
	for _, provider := range providers {
		parts = append(parts, provider.ID+"\x00"+provider.KVCacheEngine)
	}
	sort.Strings(parts)
	return strings.Join(parts, "\x01")
}

func (a *App) kvCacheEngineConfigsForSettingsLocked(settings Settings) []Settings {
	out := make([]Settings, 0, len(settings.ModelProviders))
	for _, provider := range settings.ModelProviders {
		if provider.KVCacheEngine != "llamacpp" && provider.KVCacheEngine != "vllm" {
			continue
		}
		cfg := settings
		cfg.BaseURL = provider.BaseURL
		cfg.APIKey, _ = a.vaultKeyByIDLocked(modelProviderVaultID(provider.ID, provider.ActiveKeyID))
		out = append(out, cfg)
	}
	return out
}

func (a *App) kvCacheEngineConfigsLocked() []Settings {
	return a.kvCacheEngineConfigsForSettingsLocked(a.settings)
}
