package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// ===== 缓存目录、远端路径校验与连通性（自 workspace_config.go 拆出，内容与顺序不变）=====

// The local cache picker selects a parent folder. Keep explicit .cache paths
// compatible with older configurations and avoid nesting .cache/.cache.
func localCacheDirectory(selected string) string {
	selected = filepath.Clean(selected)
	if filepath.Base(selected) == ".cache" {
		return selected
	}
	return filepath.Join(selected, ".cache")
}

// applyWorkspaceConfig 按配置切换工作空间/文档/缓存根，并清理旧 SSH 会话（FR-79 / FR-80）。
// 每次成功切换递增 wsRevision：旧提案/命令的身份校验依赖该版本（R02）。
func (a *App) applyWorkspaceConfig() error {
	if a.wsConfig.Cache.Location != "workspace" {
		if _, _, _, mounted := a.localMountPath(a.wsConfig.Cache.Path); mounted {
			return errors.New("新增挂载目录目前仅支持工作区或资料目录，缓存请使用 Aide 内部或原有路径")
		}
	}
	a.wsRevision++
	display := "/workspace"
	if a.wsConfig.Workspace.Mode == "ssh" {
		target := a.wsConfig.Workspace.Host
		if a.wsConfig.Workspace.Username != "" {
			target = a.wsConfig.Workspace.Username + "@" + target
		}
		display = target + ":" + a.wsConfig.Workspace.Path
	} else {
		cp, disp, err := a.resolveHostPath(a.wsConfig.Workspace.Path)
		if err != nil {
			return err
		}
		if disp != "" {
			display = disp
		}
		if cp == "" {
			cp = a.workPath // 空路径恢复默认根（R02）
		}
		w, err := a.openHostRoot(cp)
		if err != nil {
			return fmt.Errorf("工作空间路径不可用: %w", err)
		}
		old := a.workspace
		a.workspace = w
		if old != nil {
			// 运行中的任务可能仍持有旧句柄快照：延后到 Close 统一释放（R02 运行中切换）
			a.retiredRoots = append(a.retiredRoots, old)
		}
	}
	// R02：登记当前工作区身份 → 根，运行中任务的工具据此解析原工作区根
	a.wsRoots[a.wsID()] = a.workspace
	a.workspaceDisplay = display
	// #61：记录容器内绝对路径（给模型/run_shell 当真实 CWD）。ssh 模式无容器路径，留空。
	a.containerAbs = ""
	if a.wsConfig.Workspace.Mode != "ssh" && a.workspace != nil {
		if resolved, err := filepath.EvalSymlinks(a.workspace.Name()); err == nil {
			a.containerAbs = resolved
		} else {
			a.containerAbs = a.workspace.Name()
		}
	}
	// /context 内置参考根常驻（#53 根因修复）：
	// a.reference 自 New() 起恒指向 AIDE_CONTEXT，任何工作区/Docs.Path 切换都不得替换或 Close 它，
	// 否则内置辅助资料（Harness 挂载目录）会被关闭、列表变空。
	// Docs.Path 不再“替换”参考根，而是作为 system-docs 读写来源叠加进来源注册表：
	// 空路径 → localSourceRoot 回落 a.reference（/context）；非空路径 → 独立打开该目录（可显示“目录为空”）。
	_ = a.reference
	// 项目缓存。来源注册表独立存入 data/config；远程项目仅在 data 下保留工作副本。
	cacheContainer := filepath.Join(a.workPath, ".cache")
	if a.wsConfig.Cache.Location == "workspace" {
		// 建档与项目记忆通过 SFTP 同步到配置目录，本地副本按项目和缓存路径隔离。
		cacheContainer = filepath.Join(a.dataPath, "cache", "remote-projects", hash([]byte(a.wsID()+"|"+a.workspaceRemoteCachePath())))
	} else if cp, _, err := a.resolveHostPath(a.wsConfig.Cache.Path); err == nil && cp != "" {
		cacheContainer = localCacheDirectory(cp)
	} else if _, _, _, mounted := a.localMountPath(a.wsConfig.Workspace.Path); mounted {
		cacheContainer = filepath.Join(a.dataPath, "cache", "projects", hash([]byte(a.wsID())))
	} else if a.containerAbs != "" && a.containerAbs != a.workPath {
		cacheContainer = filepath.Join(a.containerAbs, ".cache")
	} else if a.wsConfig.Workspace.Mode == "ssh" {
		cacheContainer = filepath.Join(a.dataPath, "cache", "projects", hash([]byte(a.wsID())))
	}
	if _, _, _, mounted := a.localMountPath(cacheContainer); mounted {
		if err := a.mkdirHostPath(cacheContainer, 0755); err != nil {
			return fmt.Errorf("缓存路径不可用: %w", err)
		}
	} else {
		_ = os.MkdirAll(cacheContainer, 0755)
	}
	a.cacheContainer = cacheContainer
	if _, _, _, mounted := a.localMountPath(a.projectCacheDir()); mounted {
		if err := a.mkdirHostPath(a.projectCacheDir(), 0700); err != nil {
			return fmt.Errorf("项目缓存路径不可用: %w", err)
		}
	} else {
		_ = os.MkdirAll(a.projectCacheDir(), 0700)
	}
	if a.voiceAgent != nil {
		a.voiceAgent.setAideMemoryPath(a.memoryPath())
	}
	a.migrateLegacyAideMemory()
	a.killSSHSession()
	return nil
}

func (a *App) workspaceConfigOut() map[string]any {
	configured := a.wsConfig
	if a.wsStartupConfig != nil {
		configured = *a.wsStartupConfig
	}
	out := map[string]any{
		"startupWarning": a.wsStartupWarning,
		"workspace": map[string]any{
			"mode": configured.Workspace.Mode, "path": configured.Workspace.Path,
			"host": configured.Workspace.Host, "port": configured.Workspace.Port,
			"username": configured.Workspace.Username, "auth": configured.Workspace.Auth,
			"keyMode":        configured.Workspace.KeyMode,
			"keyRefPath":     configured.Workspace.KeyRefPath,
			"keyFingerprint": configured.Workspace.KeyFingerprint,
		},
		"docs":   map[string]any{"path": configured.Docs.Path, "location": configured.Docs.Location},
		"cache":  map[string]any{"path": configured.Cache.Path, "location": configured.Cache.Location},
		"recent": configured.Recent,
	}
	// vault 元数据（绝不返回明文/密文）
	hasPassword, hasKey := false, false
	fp := configured.Workspace.KeyFingerprint
	vaultLocked := a.vault == nil || !a.vault.Unlocked()
	if a.vault != nil {
		hasPassword = a.vault.Has(VaultIDWSPassword)
		hasKey = a.vault.Has(VaultIDWSKey) || configured.Workspace.KeyMode == "ref"
	}
	out["hasPassword"] = hasPassword
	out["hasKey"] = hasKey
	out["keyFingerprint"] = fp
	out["vaultLocked"] = vaultLocked
	out["hasAccountPassword"] = a.settings.UserPasswordHash != ""
	return out
}

func (a *App) getWorkspaceConfig(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	jsonOut(w, 200, a.workspaceConfigOut())
}

// testWorkspaceConnection 只验证已保存的 SSH/SFTP 工作区能建立认证连接并列出根目录，
// 不写入远端也不改变配置。凭据仍只从受保护的运行时 vault 读取。
func (a *App) testWorkspaceConnection(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	mode := a.wsConfig.Workspace.Mode
	remotePath := a.wsConfig.Workspace.Path
	a.mu.Unlock()
	if mode != "ssh" {
		fail(w, 400, errors.New("请先切换到 SSH/SFTP 工作空间并保存配置"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), sshTimeout)
	defer cancel()
	if err := a.ensureSSHSession(ctx); err != nil {
		fail(w, 400, err)
		return
	}
	if _, err := a.sftpList("."); err != nil {
		fail(w, 400, err)
		return
	}
	if remotePath == "" {
		remotePath = "~"
	}
	jsonOut(w, 200, map[string]any{"ok": true, "path": remotePath})
}

// validateWorkspaceRemotePath 约束由当前 SSH 工作区使用的目录字段；目录可为相对路径
// （相对工作区）或远程绝对路径，但不能含控制字符以免影响 SFTP batch/远程 shell。
func validateWorkspaceRemotePath(p string) error {
	if strings.ContainsAny(p, "\x00\r\n") {
		return errors.New("远程目录不能包含换行或空字符")
	}
	return nil
}
