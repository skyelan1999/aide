package server

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"strings"

	"aide/internal/workspacefs"
)

// ===== 工作区配置接口与远端文件读写（自 workspace_config.go 拆出，内容与顺序不变）=====

func (a *App) updateWorkspaceConfig(w http.ResponseWriter, r *http.Request) {
	a.workspaceConfigMu.Lock()
	defer a.workspaceConfigMu.Unlock()
	var in struct {
		Workspace struct {
			Mode     string `json:"mode"`
			Path     string `json:"path"`
			Host     string `json:"host"`
			Port     int    `json:"port"`
			Username string `json:"username"`
			Auth     string `json:"auth"`
		} `json:"workspace"`
		Docs struct {
			Path     string `json:"path"`
			Location string `json:"location"`
		} `json:"docs"`
		Cache struct {
			Path     string `json:"path"`
			Location string `json:"location"`
		} `json:"cache"`
		Password        string `json:"password"`      // SSH 登录密码
		Key             string `json:"key"`           // 粘贴的私钥正文
		Passphrase      string `json:"passphrase"`    // 私钥口令
		KeyMode         string `json:"keyMode"`       // paste | ref | copy
		KeyRefPath      string `json:"keyRefPath"`    // ref/copy 的容器路径（/workspace|/context|/local 内）
		VaultPassword   string `json:"vaultPassword"` // 账户密码（vault 锁定时解锁用）
		ClearPassword   bool   `json:"clearPassword"`
		ClearKey        bool   `json:"clearKey"`
		ClearPassphrase bool   `json:"clearPassphrase"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	if _, ro, ok, _ := a.mountHostPath(in.Workspace.Path); ok && ro {
		fail(w, 400, errors.New("只读目录可作为引用，不能作为需要写入的工作区"))
		return
	}
	if in.Workspace.Mode == "" {
		in.Workspace.Mode = a.wsConfig.Workspace.Mode
	}
	if in.Workspace.Mode != "local" && in.Workspace.Mode != "ssh" {
		fail(w, 400, errors.New("连接方式只支持 local 或 ssh"))
		return
	}
	if in.Workspace.Mode == "ssh" {
		if err := validateWorkspaceRemotePath(in.Workspace.Path); err != nil {
			fail(w, 400, err)
			return
		}
	}
	if in.Workspace.Port == 0 {
		in.Workspace.Port = 22
	}
	if in.Workspace.Port < 1 || in.Workspace.Port > 65535 {
		fail(w, 400, errors.New("端口须在 1–65535"))
		return
	}
	if in.Workspace.Auth == "" {
		in.Workspace.Auth = a.wsConfig.Workspace.Auth
	}
	if in.Workspace.Auth != "password" && in.Workspace.Auth != "key" && in.Workspace.Auth != "none" {
		fail(w, 400, errors.New("认证方式只支持 password / key / none"))
		return
	}
	if in.Docs.Location == "" {
		in.Docs.Location = "local"
	}
	if in.Cache.Location == "" {
		in.Cache.Location = "local"
	}
	if in.Docs.Location != "local" && in.Docs.Location != "workspace" || in.Cache.Location != "local" && in.Cache.Location != "workspace" {
		fail(w, 400, errors.New("目录位置只支持 local 或 workspace"))
		return
	}
	if (in.Docs.Location == "workspace" || in.Cache.Location == "workspace") && in.Workspace.Mode != "ssh" {
		fail(w, 400, errors.New("工作空间 SFTP 目录仅可用于 SSH/SFTP 工作空间"))
		return
	}
	// 路径安全由 resolveHostPath 统一约束：
	// 宿主机绝对路径仅允许落在 AIDE_LOCAL_ROOT（默认 $HOME）之下；
	// 容器路径仅允许 /workspace | /context | /local 前缀；相对路径落在 /workspace 下。
	if in.Workspace.Mode != "ssh" && strings.TrimSpace(in.Workspace.Path) != "" {
		if _, _, err := a.resolveHostPath(in.Workspace.Path); err != nil {
			fail(w, 400, err)
			return
		}
	}
	// R03 原子性预检：docs/cache 若已存在必须是目录；workspace 路径必须能实际打开。
	// 失败时配置、根、recent 均不变。
	if in.Docs.Location == "workspace" {
		if err := validateWorkspaceRemotePath(strings.TrimSpace(in.Docs.Path)); err != nil {
			fail(w, 400, err)
			return
		}
	} else if strings.TrimSpace(in.Docs.Path) != "" {
		dp, _, err := a.resolveHostPath(in.Docs.Path)
		if err != nil {
			fail(w, 400, err)
			return
		}
		if info, err := os.Stat(dp); err == nil && !info.IsDir() {
			fail(w, 400, errors.New("系统文档路径不是目录"))
			return
		}
	}
	if in.Cache.Location == "workspace" {
		if err := validateWorkspaceRemotePath(strings.TrimSpace(in.Cache.Path)); err != nil {
			fail(w, 400, err)
			return
		}
	} else if strings.TrimSpace(in.Cache.Path) != "" {
		cp, _, err := a.resolveHostPath(in.Cache.Path)
		if err != nil {
			fail(w, 400, err)
			return
		}
		if _, _, _, mounted := a.localMountPath(cp); mounted {
			fail(w, 400, errors.New("新增挂载目录目前仅支持工作区或资料目录，缓存请使用 Aide 内部或原有路径"))
			return
		}
		if info, err := os.Stat(cp); err == nil && !info.IsDir() {
			fail(w, 400, errors.New("缓存路径不是目录"))
			return
		}
	}
	if in.Workspace.Mode != "ssh" && strings.TrimSpace(in.Workspace.Path) != "" {
		cp, _, err := a.resolveHostPath(in.Workspace.Path)
		if err != nil {
			fail(w, 400, err)
			return
		}
		probe, err := a.openHostRoot(cp)
		if err != nil {
			fail(w, 400, fmt.Errorf("工作空间路径不可用: %w", err))
			return
		}
		probe.Close()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg := a.wsConfig
	cfg.Workspace.Mode = in.Workspace.Mode
	cfg.Workspace.Path = strings.TrimSpace(in.Workspace.Path)
	cfg.Workspace.Host = strings.TrimSpace(in.Workspace.Host)
	cfg.Workspace.Port = in.Workspace.Port
	cfg.Workspace.Username = strings.TrimSpace(in.Workspace.Username)
	cfg.Workspace.Auth = in.Workspace.Auth
	cfg.Docs.Path = strings.TrimSpace(in.Docs.Path)
	cfg.Docs.Location = in.Docs.Location
	cfg.Cache.Path = strings.TrimSpace(in.Cache.Path)
	cfg.Cache.Location = in.Cache.Location

	// ── 凭证处理（#38：统一加密 vault，拒绝明文落盘）──
	// needUnlock = 写入新凭证（密码/私钥/口令/选择文件）；清除操作无需解锁。
	needUnlock := in.Password != "" || in.Key != "" || in.Passphrase != "" ||
		strings.TrimSpace(in.KeyMode) == "ref" || strings.TrimSpace(in.KeyMode) == "copy"
	if needUnlock {
		if a.vault == nil {
			fail(w, 500, errors.New("凭证保险库未初始化"))
			return
		}
		if !a.vault.Unlocked() {
			switch {
			case in.VaultPassword != "":
				ok, _, verifyErr := a.verifyMasterPassword(in.VaultPassword, a.settings.UserPasswordHash)
				if writeMasterPasswordCooldown(w, verifyErr) {
					return
				}
				if !ok {
					// 账户密码只用于本地 vault 解锁，不是本机 access-token。
					// 不能返回 401：前端会把它误判为工作台登录过期并弹出登录框。
					fail(w, http.StatusLocked, errors.New("账户密码错误，无法解锁凭证保险库"))
					return
				}
				a.unlockVault(in.VaultPassword)
			case a.personaKey != "":
				a.unlockVault(a.personaKey)
			default:
				// 新版保险库由已验证的本机访问令牌解锁；仅旧版密码密钥才可能落到这里。
				fail(w, http.StatusLocked, errors.New("凭证保险库仍为旧版密码加密，请输入账户密码完成迁移"))
				return
			}
		}
	}
	if a.vault != nil {
		// 登录密码
		if in.ClearPassword {
			a.vault.Delete(VaultIDWSPassword)
		}
		if in.Password != "" {
			if err := a.vault.Put(VaultIDWSPassword, VaultTypeSSHPassword, "SSH 登录密码", []byte(in.Password), ""); err != nil {
				fail(w, 500, err)
				return
			}
		}
		// 私钥：粘贴 / 引用路径 / 导入副本 三选一；未提供则保留现有。
		newKeyMode := strings.TrimSpace(in.KeyMode)
		newKeyRefPath := ""
		newFingerprint := cfg.Workspace.KeyFingerprint
		switch {
		case in.Key != "":
			fp, err := sshKeyFingerprint([]byte(in.Key), in.Passphrase)
			if err != nil {
				fail(w, 400, err)
				return
			}
			if err := a.vault.Put(VaultIDWSKey, VaultTypeSSHKey, "SSH 私钥", []byte(in.Key), fp); err != nil {
				fail(w, 500, err)
				return
			}
			newKeyMode, newKeyRefPath, newFingerprint = "paste", "", fp
		case newKeyMode == "ref" && strings.TrimSpace(in.KeyRefPath) != "":
			rp := strings.TrimSpace(in.KeyRefPath)
			realPath, _, err := a.resolveHostPath(rp)
			if err != nil {
				fail(w, 400, err)
				return
			}
			if _, err := os.Stat(realPath); err != nil {
				fail(w, 400, fmt.Errorf("私钥文件不可访问: %w", err))
				return
			}
			fp, err := sshKeygenFingerprintFile(realPath, in.Passphrase)
			if err != nil {
				fail(w, 400, err)
				return
			}
			a.vault.Delete(VaultIDWSKey) // 引用模式不存副本，运行时直接读路径
			newKeyRefPath, newFingerprint = rp, fp
		case newKeyMode == "copy" && strings.TrimSpace(in.KeyRefPath) != "":
			rp := strings.TrimSpace(in.KeyRefPath)
			material, err := a.readKeyFileInRoots(rp)
			if err != nil {
				fail(w, 400, err)
				return
			}
			fp, err := sshKeyFingerprint(material, in.Passphrase)
			if err != nil {
				fail(w, 400, err)
				return
			}
			if err := a.vault.Put(VaultIDWSKey, VaultTypeSSHKey, "SSH 私钥（导入副本）", material, fp); err != nil {
				fail(w, 500, err)
				return
			}
			newKeyRefPath, newFingerprint = "", fp
		}
		if in.ClearKey {
			a.vault.Delete(VaultIDWSKey)
			newKeyMode, newKeyRefPath, newFingerprint = "", "", ""
		}
		// 私钥口令
		if in.ClearPassphrase {
			a.vault.Delete(VaultIDWSPassphrase)
		}
		if in.Passphrase != "" {
			if err := a.vault.Put(VaultIDWSPassphrase, VaultTypeSSHPassphrase, "私钥口令", []byte(in.Passphrase), ""); err != nil {
				fail(w, 500, err)
				return
			}
		}
		if err := a.vault.Save(); err != nil {
			fail(w, 500, err)
			return
		}
		a.vaultAudit("workspace-secret-saved")
		cfg.Workspace.KeyMode = newKeyMode
		cfg.Workspace.KeyRefPath = newKeyRefPath
		cfg.Workspace.KeyFingerprint = newFingerprint
	}
	oldID := a.wsID()
	oldRoot := a.workspace
	a.wsConfig = cfg
	if err := a.applyWorkspaceConfig(); err != nil {
		fail(w, 400, err)
		return
	}
	// R02：旧工作区身份的根继续可用，供运行中任务的工具调用解析
	a.wsRoots[oldID] = oldRoot
	a.wsRoots[a.wsID()] = a.workspace
	// 最近路径：只记录「生效路径」非空的
	if cfg.Workspace.Path != "" {
		a.wsConfig.Recent.Workspace = pushRecent(a.wsConfig.Recent.Workspace, cfg.Workspace.Path)
	}
	if cfg.Docs.Path != "" {
		a.wsConfig.Recent.Docs = pushRecent(a.wsConfig.Recent.Docs, cfg.Docs.Path)
	}
	if cfg.Cache.Path != "" {
		a.wsConfig.Recent.Cache = pushRecent(a.wsConfig.Recent.Cache, cfg.Cache.Path)
	}
	if err := a.saveWorkspaceConfig(); err != nil {
		fail(w, 500, err)
		return
	}
	_ = a.upsertSystemDocs() // 自动系统文档挂载为读写来源（FR-82）
	jsonOut(w, 200, a.workspaceConfigOut())
}

// ── 本地/远程分发的文件操作（FR-78 / FR-79） ──

func (a *App) workspaceMode() string { return a.wsConfig.Workspace.Mode }
func (a *App) workspaceRemotePath(p string) string {
	base := a.wsConfig.Workspace.Path
	if strings.TrimSpace(base) == "" {
		base = "." // An omitted SSH workspace directory means the remote login home.
	}
	if p == "." {
		return base
	}
	return pathJoinRemote(base, p)
}

// Configured directories may be absolute on the workspace server. File paths
// remain relative and are checked by safePath before reaching this resolver.
// Do not change workspaceRemotePath to accept absolute file paths: that would
// let a file request escape its selected root.
func (a *App) workspaceRemoteConfiguredDir(p string) string {
	if path.IsAbs(p) {
		return path.Clean(p)
	}
	if p == "" {
		p = "."
	}
	return a.workspaceRemotePath(p)
}

func (a *App) workspaceRemoteSourcePath(base, p string) string {
	return pathJoinRemote(a.workspaceRemoteConfiguredDir(base), p)
}

// workspaceRemoteCachePath 返回远端命令使用的缓存目录。应用自身的状态缓存仍在容器本地，
// 只有用户在 SSH 工作空间明确选择“工作空间 (SFTP)”时才把 AIDE_CACHE/GOCACHE 指到远端。
func (a *App) workspaceRemoteCachePath() string {
	if a.wsConfig.Workspace.Mode != "ssh" || a.wsConfig.Cache.Location != "workspace" {
		return ""
	}
	p := strings.TrimSpace(a.wsConfig.Cache.Path)
	if p == "" {
		p = ".cache"
	}
	return a.workspaceRemoteConfiguredDir(p)
}
func pathJoinRemote(base, p string) string {
	if strings.TrimSpace(base) == "" {
		base = "."
	}
	return strings.TrimRight(base, "/") + "/" + strings.TrimLeft(p, "/")
}

func (a *App) listWorkspaceDir(p string) ([]map[string]any, error) {
	if a.workspaceMode() == "ssh" {
		return a.sftpList(p)
	}
	return a.listLocalDir(a.workspace, p)
}
func (a *App) readWorkspaceText(p string) ([]byte, error) {
	if a.workspaceMode() == "ssh" {
		// R03：路径校验必须先于任何 SFTP 传输；内容策略与本地读取一致
		if err := safePath(p); err != nil {
			return nil, err
		}
		b, err := a.sftpRead(a.workspaceRemotePath(p))
		if err != nil {
			return nil, err
		}
		return validateTextFileContent(p, b)
	}
	return readText(a.workspace, p)
}
func (a *App) writeWorkspaceTextRaw(p string, b []byte) error {
	if a.workspaceMode() == "ssh" {
		return a.sftpWrite(a.workspaceRemotePath(p), b)
	}
	return putText(a.workspace, p, b)
}
func (a *App) workspaceStatExists(p string) bool {
	a.mu.Lock()
	mode := a.workspaceMode()
	root := a.workspace
	remoteBase := a.wsConfig.Workspace.Path
	a.mu.Unlock()
	if mode == "ssh" {
		return a.sftpExists(pathJoinRemote(remoteBase, p))
	}
	// 本地分支不加词法校验：越界由根句柄在系统调用层拒绝，与等待落值语义一致。
	return workspacefs.Exists(root, p)
}

func (a *App) writeWorkspaceText(p string, b []byte) error {
	return a.withMarkdownHistory("workspace:"+a.wsID(), p, b, func(p string) ([]byte, error) { return a.downloadRaw(p, Source{}, false) }, func() error { return a.writeWorkspaceTextRaw(p, b) })
}
