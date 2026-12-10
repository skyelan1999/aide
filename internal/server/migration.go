package server

// ── 一次性平铺 → 分层迁移 ──────────────────────────────────────────────────────
// 权威方案：proposals/data-integrity/data-layering-and-self-healing.html（④ 自动恢复与迁移）
//
// 流程（严格 复制 → 校验 → 再动原文件，全程可重入、可回滚）：
//   1. DetectLayout：当前是 flat（旧平铺）/ layered（已分层）/ empty（空卷）。
//   2. 完整备份 /data 下将被迁移的文件到 .integrity/migration-backup-<ts>/。
//   3. EnsureDirs() 建立分层骨架。
//   4. 按归属把平铺文件【复制】到新位置（不删原文件）。
//   5. 校验：逐文件 SHA-256 一致；会话文件可逐条 JSON 解析。
//   6. 校验通过：把原平铺文件【移入】.quarantine/migrated-<ts>/（保留一个版本周期，不直接删）。
//   7. 校验不一致：平铺源与已存在分层目标内容不一致 → 保留目标（用户配置优先），
//      备份后删除平铺源，不中止、不报错；其余异常（复制后哈希不符等）→ 中止并清理本次
//      复制出的分层副本（原平铺文件未动，备份仍在）。
//
// 幂等：已分层直接跳过；部分迁移（上次中断）从断点续作——分层目标已存在且哈希一致则视为已复制。
// 写 .integrity/migration-state.json 记录结果。

import (
	"errors"
	"os"
	"path/filepath"
)

// LayoutKind 数据目录布局形态。
type LayoutKind string

const (
	LayoutFlat    LayoutKind = "flat"    // 旧平铺：关键文件直接散落在 /data 根
	LayoutLayered LayoutKind = "layered" // 新分层：已有 auth/ config/ sessions/ 等
	LayoutEmpty   LayoutKind = "empty"   // 空卷或空目录，无既有数据
)

// flatFileMap 平铺根文件名 → 分层目标解析函数。
// 仅收录“当前版本确实在 /data 根下产生”的文件；sources.json 在 work 缓存目录，不在此列。
func flatFileMap(data string) map[string]string {
	return map[string]string{
		AccessTokenFileName:  AccessTokenPath(data),
		KdfSaltFileName:      KdfSaltPath(data),
		WebAuthnCredsFile:    WebAuthnCredsPath(data),
		SettingsFileName:     SettingsPath(data),
		VoiceHistoryFileName: VoiceHistoryPath(data),
		VoiceMemoryFileName:  VoiceMemoryPath(data),
		DebugAuditFileName:   DebugAuditPath(data),
		TokenStatsFileName:   TokenStatsPath(data),
		TokenPricingFileName: TokenPricingPath(data),
		SourcesSecretsFile:   SourcesSecretsPath(data),
		WorkspaceSecretsFile: WorkspaceSecretsPath(data),
	}
}

// DetectLayout 判断 /data 当前布局。
// 判定依据：根下是否存在任一已知平铺文件名 → flat；否则若已出现分层目录 → layered；否则 empty。
// 隐藏目录（.integrity/ .quarantine/）与备份产物不影响判定。
func DetectLayout(data string) (LayoutKind, error) {
	entries, err := os.ReadDir(data)
	if errors.Is(err, os.ErrNotExist) {
		return LayoutEmpty, nil
	}
	if err != nil {
		return "", err
	}
	// 根下是否有已知平铺文件
	known := map[string]bool{}
	for name := range flatFileMap(data) {
		known[name] = true
	}
	hasFlat := false
	hasLayeredDir := false
	hasAny := false
	for _, e := range entries {
		name := e.Name()
		if name == "" || name[0] == '.' { // 忽略隐藏目录（.integrity/.quarantine/...）
			continue
		}
		hasAny = true
		if e.IsDir() {
			switch name {
			case authDirName, configDirName, sessionsDirName, assistantDirName,
				memoryDirName, statsDirName, auditDirName, secretsDirName, certsDirName:
				hasLayeredDir = true
			}
			continue
		}
		if known[name] {
			hasFlat = true
		}
		if matched, _ := filepath.Match("session-*.json", name); matched {
			hasFlat = true
		}
	}
	if hasFlat {
		return LayoutFlat, nil
	}
	if hasLayeredDir || hasAny {
		// 没有平铺文件、但有分层目录或其他内容 → 视为分层（新安装已建骨架）
		return LayoutLayered, nil
	}
	return LayoutEmpty, nil
}
