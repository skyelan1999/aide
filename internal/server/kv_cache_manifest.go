package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ===== 清单持久化、配额淘汰与回收（自 kv_cache.go 拆出，内容与顺序不变）=====

func (m *kvCacheManager) slotLocked(key string) (*kvCacheSlot, error) {
	if slot := m.slots[key]; slot != nil {
		return slot, nil
	}
	if len(m.slots) >= kvCacheMaxEntries {
		return nil, errors.New("KV Cache 槽位数量已达到固定上限")
	}
	slot := newKVCacheSlot()
	m.slots[key] = slot
	return slot, nil
}

func (m *kvCacheManager) manifestPath() string {
	return filepath.Join(m.cfg.DiskPath, kvCacheManifestName)
}

func (m *kvCacheManager) loadManifest() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.entries = map[string]*kvCacheEntry{}
	b, err := os.ReadFile(m.manifestPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("读取 KV Cache 清单失败: %w", err)
	}
	if len(b) > int(kvCacheMaxEntries*kvCacheMetadataEntryBytes) {
		return errors.New("KV Cache 清单超过固定元数据上限")
	}
	var manifest kvCacheManifest
	if err := json.Unmarshal(b, &manifest); err != nil {
		return fmt.Errorf("解析 KV Cache 清单失败: %w", err)
	}
	if manifest.Version != 1 || len(manifest.Entries) > kvCacheMaxEntries {
		return errors.New("KV Cache 清单版本或条目数无效")
	}
	for _, item := range manifest.Entries {
		entry := item
		if entry.Key == "" || entry.Slot < 0 || len(entry.Chain) == 0 || len(entry.Chain) > kvCacheMaxChainMessages || entry.Size < 0 || !validKVCacheFilename(entry.File) {
			continue
		}
		path := filepath.Join(kvCacheLlamaDir(m.cfg), entry.File)
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		entry.Size = info.Size()
		m.entries[entry.Key] = &entry
		if _, err := m.slotLocked(entry.Key); err != nil {
			return err
		}
	}
	m.generation = manifest.Generation + 1
	m.stats.Generation = m.generation
	m.evictOverflowLocked(nil)
	return m.saveManifestLocked()
}

func (m *kvCacheManager) saveManifestLocked() error {
	if m.cfg.Backend != "disk" {
		return nil
	}
	manifest := kvCacheManifest{Version: 1, Generation: m.generation, Entries: make([]kvCacheEntry, 0, len(m.entries))}
	for _, entry := range m.entries {
		manifest.Entries = append(manifest.Entries, *entry)
	}
	sort.Slice(manifest.Entries, func(i, j int) bool { return manifest.Entries[i].Key < manifest.Entries[j].Key })
	b, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if len(b) > int(kvCacheMaxEntries*kvCacheMetadataEntryBytes) {
		return errors.New("KV Cache 清单超过固定元数据上限")
	}
	tmp, err := os.CreateTemp(m.cfg.DiskPath, ".aide-kv-manifest-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, m.manifestPath())
}

func validKVCacheFilename(name string) bool {
	return len(name) == 73 && strings.HasPrefix(name, "aide-") && strings.HasSuffix(name, ".bin") && filepath.Base(name) == name
}

func prepareKVCacheDiskPath(path string) error {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return errors.New("KV Cache 磁盘路径不能是符号链接")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return fmt.Errorf("创建固定 KV Cache 目录失败: %w", err)
	}
	return os.Chmod(path, 0o700)
}

func (m *kvCacheManager) evictOverflowLocked(protect map[string]bool) {
	for used := m.managedBytesLocked(); used > m.llamaBudgetBytes() && len(m.entries) > 0; used = m.managedBytesLocked() {
		var oldest *kvCacheEntry
		for _, entry := range m.entries {
			if protect != nil && protect[entry.Key] {
				continue
			}
			if oldest == nil || entry.UpdatedAt.Before(oldest.UpdatedAt) {
				oldest = entry
			}
		}
		if oldest == nil {
			return
		}
		m.removeEntryLocked(oldest.Key)
		m.stats.Evictions++
	}
}

func (m *kvCacheManager) removeEntryLocked(key string) {
	entry := m.entries[key]
	if entry == nil {
		return
	}
	if entry.File != "" && m.cfg.DiskPath != "" && validKVCacheFilename(entry.File) {
		_ = os.Remove(filepath.Join(kvCacheLlamaDir(m.cfg), entry.File))
	}
	delete(m.entries, key)
}

func (m *kvCacheManager) reclaimLoop() {
	defer m.wg.Done()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-ticker.C:
			ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
			_ = m.Reclaim(ctx)
			cancel()
		}
	}
}
