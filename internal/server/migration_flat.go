package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ===== 平铺布局迁移与回滚（自 migration.go 拆出，内容与顺序不变）=====

// migrationState 迁移结果标记。
type migrationState struct {
	Stage         string   `json:"stage"` // done | rolled-back
	MigratedAt    string   `json:"migratedAt,omitempty"`
	Version       string   `json:"version,omitempty"`
	Files         []string `json:"files,omitempty"`
	BackupDir     string   `json:"backupDir,omitempty"`
	QuarantineDir string   `json:"quarantineDir,omitempty"`
}

// MigrateFlatToLayered 把平铺 /data 一次性迁移到分层布局。幂等、可重入、可回滚。
func MigrateFlatToLayered(data string) (returnErr error) {
	if err := recoverMigrationUndo(data, "flat-migration"); err != nil {
		return err
	}
	layout, err := DetectLayout(data)
	if err != nil {
		return err
	}
	if layout != LayoutFlat {
		return nil // 已分层 / 空卷：跳过
	}
	if err := EnsureDirs(data); err != nil {
		return fmt.Errorf("迁移：建立分层目录失败: %w", err)
	}
	paths := []string{migrationStatePath(data)}
	for name, dest := range flatFileMap(data) {
		src := filepath.Join(data, name)
		if _, err := os.Lstat(src); os.IsNotExist(err) {
			continue
		}
		paths = append(paths, src, dest)
	}
	legacySessions, err := filepath.Glob(filepath.Join(data, "session-*.json"))
	if err != nil {
		return err
	}
	for _, src := range legacySessions {
		paths = append(paths, src, SessionPath(data, sessionIDFromName(filepath.Base(src)), "active"))
	}
	undo, err := beginMigrationUndo(data, "flat-migration", paths)
	if err != nil {
		return err
	}
	defer func() {
		if returnErr != nil {
			returnErr = errors.Join(returnErr, undo.rollback())
		}
	}()

	ts := time.Now().UTC().Format("20060102T150405")
	backupDir := filepath.Join(IntegrityDir(data), "migration-backup-"+ts)
	quarantineMigrated := filepath.Join(QuarantineDir(data), "migrated-"+ts)
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return err
	}

	var plan []copied

	// ── 阶段 A：普通文件复制 + 逐文件校验 ──
	for name, dest := range flatFileMap(data) {
		src := filepath.Join(data, name)
		if _, err := os.Stat(src); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue // 该文件不存在，无需迁移
			}
			return err
		}
		ok, err := copyVerified(src, dest, backupDir, name)
		if err != nil {
			rollbackCopies(plan)
			return fmt.Errorf("迁移 %s: %w", name, err)
		}
		if ok {
			plan = append(plan, copied{src, dest})
		}
	}

	// ── 阶段 B：会话文件复制 + 可逐条解析校验 ──
	sessionEntries, err := filepath.Glob(filepath.Join(data, "session-*.json"))
	if err != nil {
		rollbackCopies(plan)
		return err
	}
	for _, src := range sessionEntries {
		name := filepath.Base(src)
		dest := SessionPath(data, sessionIDFromName(name), "active")
		// 会话额外校验：先确认可逐条 JSON 解析，再复制。损坏会话不强行迁入分层区，
		// 留在原平铺位置（下次启动仍按坏文件跳过/隔离处理），不丢数据。
		if b, err := os.ReadFile(src); err == nil {
			var s Session
			if json.Unmarshal(b, &s) != nil {
				log.Printf("迁移：会话 %s 已损坏，保留在平铺根待隔离，未移入分层区", name)
				continue
			}
		}
		ok, err := copyVerified(src, dest, backupDir, name)
		if err != nil {
			rollbackCopies(plan)
			return fmt.Errorf("迁移会话 %s: %w", name, err)
		}
		if ok {
			plan = append(plan, copied{src, dest})
		}
	}

	// ── 阶段 C：全部校验通过 → 原文件移入隔离区（不直接删）──
	if err := os.MkdirAll(quarantineMigrated, 0700); err != nil {
		rollbackCopies(plan)
		return err
	}
	moved := []string{}
	for _, c := range plan {
		if err := moveToQuarantine(c.src, filepath.Join(quarantineMigrated, filepath.Base(c.src))); err != nil {
			rollbackCopies(plan)
			return fmt.Errorf("迁移：隔离原文件 %s 失败: %w", filepath.Base(c.src), err)
		}
		moved = append(moved, filepath.Base(c.src))
	}
	sort.Strings(moved)

	st := migrationState{
		Stage:         "done",
		MigratedAt:    time.Now().UTC().Format(time.RFC3339),
		Version:       buildVersion,
		Files:         moved,
		BackupDir:     backupDir,
		QuarantineDir: quarantineMigrated,
	}
	if err := atomicMigrationState(data, migrationStatePath(data), st); err != nil {
		return fmt.Errorf("保存迁移状态失败: %w", err)
	}
	if err := undo.commit(); err != nil {
		return err
	}
	log.Printf("数据分层迁移完成：%d 个文件已归位（原件移入 %s，备份 %s）", len(moved), quarantineMigrated, backupDir)
	return nil
}

// copyVerified 把 src 复制到 dest，并：
//  1. 先备份到 backupDir/<name>；
//  2. 逐字节 SHA-256 校验 src 与 dest 一致；
//
// 返回 (didCopy, error)：didCopy=false 表示 dest 已存在且哈希一致（断点续作，无需再动）。
// dest 的父目录由 EnsureDirs 保证存在。
func copyVerified(src, dest, backupDir, name string) (bool, error) {
	srcHash, err := sha256File(src)
	if err != nil {
		return false, err
	}
	// 备份（若尚未备份）
	backupPath := filepath.Join(backupDir, name)
	if _, err := os.Stat(backupPath); errors.Is(err, os.ErrNotExist) {
		if err := copyFile(src, backupPath, 0600); err != nil {
			return false, err
		}
	}
	// dest 已存在：哈希一致 → 跳过（幂等）；不一致 → 保留目标（用户配置优先），删除源文件
	if b, err := os.ReadFile(dest); err == nil {
		destHash := sha256.Sum256(b)
		if hex.EncodeToString(destHash[:]) == srcHash {
			return false, nil
		}
		// 内容不一致：保留目标文件（用户已修改），删除旧源文件，不报错
		_ = os.Remove(src)
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	if err := copyFile(src, dest, 0600); err != nil {
		return false, err
	}
	b, err := os.ReadFile(dest)
	if err != nil {
		return false, err
	}
	destHash := sha256.Sum256(b)
	if hex.EncodeToString(destHash[:]) != srcHash {
		return false, fmt.Errorf("复制后哈希不一致 %s", dest)
	}
	return true, nil
}

// copied 记录一次已校验的分层复制，供中止时回滚。包级类型（迁移函数与 rollbackCopies 共用）。
type copied struct{ src, dest string }

// rollbackCopies 中止时清理本次复制出的分层副本（best-effort）。原平铺文件从未被移动，故无需恢复。
func rollbackCopies(plan []copied) {
	for _, c := range plan {
		_ = os.Remove(c.dest)
	}
}

// moveToQuarantine 把已校验通过的原平铺文件移入隔离区（同卷 rename；失败回退复制+删除）。
func moveToQuarantine(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, b, 0600); err != nil {
		return err
	}
	return os.Remove(src)
}

// sessionIDFromName 从 "session-<id>.json" 提取 <id>。
func sessionIDFromName(name string) string {
	base := name
	base = strings.TrimPrefix(base, "session-")
	base = strings.TrimSuffix(base, ".json")
	return base
}

// sha256File 返回文件内容的 SHA-256 十六进制摘要。
func sha256File(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// copyFile 复制文件内容并设置权限。
func copyFile(src, dst string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// migrateLegacyTLSDir 把旧 #29/B 写入 data/tls/ 的 TLS 证书迁到 #31 规范的 data/certs/。
// 保持同一张证书（避免浏览器重新告警）；certs/ 已有证书则跳过不覆盖。
// 迁完删除空的旧 tls/。幂等：无旧目录、目标已就绪或文件不完整均为 no-op。
func migrateLegacyTLSDir(data string) error {
	legacy := filepath.Join(data, "tls")
	dstCert := TLSCertPath(data)
	dstKey := TLSKeyPath(data)

	// 目标已就绪（两文件都在）→ 不覆盖
	if _, err := os.Stat(dstCert); err == nil {
		if _, err := os.Stat(dstKey); err == nil {
			return nil
		}
	}
	srcCert := filepath.Join(legacy, CertFileName)
	srcKey := filepath.Join(legacy, KeyFileName)
	// 旧证书缺失 → 无迁移对象；任一半缺失 → 不动，交给 ensureTLSCert 重新生成
	if _, err := os.Stat(srcCert); err != nil {
		return nil
	}
	if _, err := os.Stat(srcKey); err != nil {
		return nil
	}
	if err := os.MkdirAll(CertsDir(data), 0700); err != nil {
		return err
	}
	// 复制并逐字节 SHA-256 校验，再按目标权限落盘（cert 0644 / key 0600）。
	certHash, err := sha256File(srcCert)
	if err != nil {
		return err
	}
	if err := copyFile(srcCert, dstCert, 0644); err != nil {
		return err
	}
	if h, err := sha256File(dstCert); err != nil || h != certHash {
		return fmt.Errorf("迁移证书 %s 校验失败", CertFileName)
	}
	keyHash, err := sha256File(srcKey)
	if err != nil {
		return err
	}
	if err := copyFile(srcKey, dstKey, 0600); err != nil {
		return err
	}
	if h, err := sha256File(dstKey); err != nil || h != keyHash {
		return fmt.Errorf("迁移私钥 %s 校验失败", KeyFileName)
	}
	// 校验通过 → 删除旧文件；目录变空则一并删除（best-effort）。
	_ = os.Remove(srcCert)
	_ = os.Remove(srcKey)
	_ = os.Remove(legacy) // 仅当为空才成功
	log.Printf("TLS 证书已从旧 %s/ 迁移到 %s/（保留同一张证书）", legacy, CertsDir(data))
	return nil
}

// ── 会话桶归位（sessions/active|archived|assistant 收敛）──────────────────────
// 背景：旧 save() 无条件写 sessions/active/，导致归档会话与小秘系统会话也堆在 active/，
// sessions/archived 与 sessions/assistant 长期为空（死目录）。本迁移在启动时把每个会话文件
// 按其内容（Kind/Archived，见 sessionBucketFor）归位到唯一正确的桶：
//
//	流程（复制→校验→隔离，全程可重入、可回滚，遵循 MigrateFlatToLayered 的安全边界）：
//	 1. 扫描三个桶 + 平铺根下所有 session-*.json，按 id 分组。
//	 2. 损坏会话（无法 JSON 解析）原地保留，绝不搬动/隔离（与 flat 迁移一致）。
//	 3. 每组取 Updated 最新者为 winner；其内容决定目标桶 cb=sessionBucketFor(winner)。
//	 4. 先把该组所有候选文件备份到 .integrity/session-bucket-backup-<ts>/<data 相对路径>/。
//	 5. 把 winner 字节写入 cb（已存在且哈希一致则跳过；不一致则覆盖，旧字节已备份）。
//	 6. 把所有“不在 cb”的候选文件移入 .quarantine/session-bucket-<ts>/<data 相对路径>/（不删除）。
//	 7. 写 .integrity/session-bucket-migration.json 记录备份/隔离/新增/覆盖清单，供回滚。
//
// 幂等：所有会话已在正确桶、无重复、无根残留时直接 no-op（不建备份目录）。
// 回滚：RollbackSessionBucketMigration 按记录把隔离文件移回原位、删除新增、还原被覆盖内容。
