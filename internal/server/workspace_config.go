package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	wsConfigFile  = "workspace-config.json"
	wsSecretsFile = "workspace-secrets.json"
	wsRecentMax   = 3
)

type WorkspaceConfig struct {
	Version   int `json:"version"`
	Workspace struct {
		Mode     string `json:"mode"` // local | ssh
		Path     string `json:"path"` // local: /workspace 下相对路径；remote: 远程目录（默认 home）
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Auth     string `json:"auth"` // password | key | none
		// 私钥存储模式（#38）：
		//   "" / "paste" = 粘贴私钥，密文存 vault（ws:ssh-key）
		//   "ref"        = 仅引用宿主机/容器内路径，运行时直接读取，私钥不入库
		//   "copy"       = 导入副本：把文件内容加密存入 vault
		KeyMode        string `json:"keyMode,omitempty"`
		KeyRefPath     string `json:"keyRefPath,omitempty"`     // ref/copy 时的容器路径（/workspace|/context|/local 内）
		KeyFingerprint string `json:"keyFingerprint,omitempty"` // 公钥 SHA256 指纹（元数据，界面展示，不回显私钥）
	} `json:"workspace"`
	Docs struct {
		Path     string `json:"path"`               // local: 宿主路径；workspace: SFTP 工作区内相对/绝对路径
		Location string `json:"location,omitempty"` // local | workspace
	} `json:"docs"`
	Cache struct {
		Path     string `json:"path"`               // local: 宿主路径；workspace: SFTP 工作区内相对/绝对路径
		Location string `json:"location,omitempty"` // local | workspace
	} `json:"cache"`
	Recent struct {
		Workspace []string `json:"workspace"`
		Docs      []string `json:"docs"`
		Cache     []string `json:"cache"`
	} `json:"recent"`
}

type workspaceSecrets struct {
	Password string `json:"password,omitempty"`
	Key      string `json:"key,omitempty"`
}

func defaultWorkspaceConfig() WorkspaceConfig {
	c := WorkspaceConfig{Version: 1}
	c.Workspace.Mode = "local"
	c.Workspace.Port = 22
	c.Workspace.Auth = "password"
	c.Docs.Location = "local"
	c.Cache.Location = "local"
	c.Recent.Workspace = []string{}
	c.Recent.Docs = []string{}
	c.Recent.Cache = []string{}
	return c
}

func pushRecent(list []string, value string) []string {
	out := []string{}
	for _, v := range list {
		if v != value {
			out = append(out, v)
		}
	}
	out = append([]string{value}, out...)
	if len(out) > wsRecentMax {
		out = out[:wsRecentMax]
	}
	return out
}

func (a *App) loadWorkspaceConfig() error {
	a.wsConfigPath = filepath.Join(a.workPath, wsConfigFile)
	a.wsSecretsPath = WorkspaceSecretsPath(a.dataPath)
	a.wsConfig = defaultWorkspaceConfig()
	if b, err := os.ReadFile(a.wsConfigPath); err == nil {
		if err := json.Unmarshal(b, &a.wsConfig); err != nil {
			return fmt.Errorf("解析 %s: %w", wsConfigFile, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if a.wsConfig.Docs.Location != "workspace" {
		a.wsConfig.Docs.Location = "local"
	}
	if a.wsConfig.Cache.Location != "workspace" {
		a.wsConfig.Cache.Location = "local"
	}
	// 旧版明文凭证（/data/workspace-secrets.json）仅作只读迁移源加载。
	// 新凭证一律进加密 vault；解锁后 migrateLegacyWorkspaceSecrets 会把旧明文迁入并归档。
	a.wsSecrets = workspaceSecrets{}
	if b, err := os.ReadFile(a.wsSecretsPath); err == nil {
		if err := json.Unmarshal(b, &a.wsSecrets); err != nil {
			return fmt.Errorf("解析 %s: %w", wsSecretsFile, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	err := a.applyWorkspaceConfig()
	if err == nil || a.wsConfig.Workspace.Mode != "local" || a.wsConfig.Workspace.Path == "" {
		return err
	}
	// A synchronized configuration can refer to a path only present on another
	// device. Keep the file intact and expose the saved target in the repair form.
	saved := a.wsConfig
	a.wsConfig.Workspace = defaultWorkspaceConfig().Workspace
	a.wsConfig.Cache = defaultWorkspaceConfig().Cache
	if fallbackErr := a.applyWorkspaceConfig(); fallbackErr != nil {
		return fallbackErr
	}
	a.wsStartupConfig = &saved
	if unavailable, _, resolveErr := a.resolveHostPath(saved.Workspace.Path); resolveErr == nil && unavailable != "" {
		a.wsStartupUnavailableRoot.Store(&unavailable)
	}
	a.wsStartupWarning = fmt.Sprintf("上次工作区无法打开：%s。当前临时使用 /workspace，原配置已保留，请点击工作空间重新选择目录。", saved.Workspace.Path)
	return nil
}

const startupUnavailableSourceMessage = "来源位于上次不可用工作区，请先修复工作空间配置"

// No filesystem probe: a descendant of the failed startup root is not safe to
// reopen through a host share. Preserve its binding and require explicit repair.
// Source reads also call this outside a.mu, so publish the immutable root atomically.
func (a *App) startupUnavailableLocalPath(candidate string) bool {
	unavailable := a.wsStartupUnavailableRoot.Load()
	if unavailable == nil || candidate == "" {
		return false
	}
	rel, err := filepath.Rel(*unavailable, candidate)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (a *App) saveWorkspaceConfig() error {
	if err := atomicJSON(a.wsConfigPath, a.wsConfig); err != nil {
		return err
	}
	a.wsStartupConfig, a.wsStartupWarning = nil, ""
	a.wsStartupUnavailableRoot.Store(nil)
	return nil
}

// migrateLegacyWorkspaceSecrets 在 vault 解锁后调用：把旧明文凭证迁入加密 vault，
// 成功后把旧明文文件改名为 *.migrated（0600），避免再次被当作明文读取。
// 幂等：vault 已有对应条目则跳过；旧文件缺失也视为完成。
func (a *App) migrateLegacyWorkspaceSecrets() {
	if a.vault == nil || !a.vault.Unlocked() {
		return
	}
	migrated := false
	if pw := strings.TrimSpace(a.wsSecrets.Password); pw != "" && !a.vault.Has(VaultIDWSPassword) {
		if err := a.vault.Put(VaultIDWSPassword, VaultTypeSSHPassword, "SSH 登录密码", []byte(pw), ""); err == nil {
			migrated = true
		}
	}
	if key := strings.TrimSpace(a.wsSecrets.Key); key != "" && !a.vault.Has(VaultIDWSKey) {
		fp, _ := sshKeyFingerprint([]byte(key), "")
		if err := a.vault.Put(VaultIDWSKey, VaultTypeSSHKey, "SSH 私钥", []byte(key), fp); err == nil {
			migrated = true
		}
	}
	if migrated {
		_ = a.vault.Save()
		// 归档旧明文文件（不删除，保留可追溯；改名后不再被加载）
		if st, err := os.Stat(a.wsSecretsPath); err == nil && !st.IsDir() {
			_ = os.Rename(a.wsSecretsPath, a.wsSecretsPath+".migrated")
		}
		// 内存中清掉明文，避免长期驻留
		a.wsSecrets.Password = ""
		a.wsSecrets.Key = ""
	}
}

// resolveHostPath 把用户填写的路径翻译为容器路径（FR-79 核心修复）：
// 宿主机绝对路径 → /local 挂载下；容器绝对路径（/workspace|/context|/local）与相对路径（相对 /workspace）向后兼容。
// 返回容器路径与「展示路径」（宿主机视角，用于 AI 提示与界面）。
func (a *App) resolveHostPath(p string) (string, string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", "", nil
	}
	if resolved, _, matched, err := a.mountHostPath(p); matched {
		return resolved, p, err
	}
	if strings.HasPrefix(p, "/mounts/") {
		return "", "", errors.New("目录尚未挂载或路径越界")
	}
	if resolved, matched, err := a.resolveSkillCachePath(p); matched {
		return resolved, p, err
	}
	if strings.HasPrefix(p, "~/") {
		p = strings.TrimRight(a.hostLocal, "/") + strings.TrimPrefix(p, "~")
	}
	// R03：容器虚拟路径必须带边界匹配（/workspaceXYZ 不算 /workspace），且 Join 后必须仍在根内
	joinWithin := func(base, prefix string) (string, bool) {
		if p != prefix && !strings.HasPrefix(p, prefix+"/") {
			return "", false
		}
		joined := filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(p, prefix)))
		rel, err := filepath.Rel(base, joined)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		return joined, true
	}
	if strings.HasPrefix(p, "/workspace") {
		if joined, ok := joinWithin(a.workPath, "/workspace"); ok {
			return joined, p, nil
		}
		return "", "", fmt.Errorf("路径 %s 越出工作区根", p)
	}
	if strings.HasPrefix(p, "/context") {
		if joined, ok := joinWithin(a.reference.Name(), "/context"); ok {
			return joined, p, nil
		}
		return "", "", fmt.Errorf("路径 %s 越出参考根", p)
	}
	if strings.HasPrefix(p, "/local") {
		if joined, ok := joinWithin(a.localRoot.Name(), "/local"); ok {
			return joined, p, nil
		}
		return "", "", fmt.Errorf("路径 %s 越出本地根", p)
	}
	// 容器运行在 Linux，但 Windows Docker Desktop 会把 AIDE_HOST_LOCAL 传成
	// C:\\Users\\name 这类宿主机路径。filepath 在 Linux 下会把它误判为相对路径，
	// 造成工作区落到仓库内的字面量 "C:\\Users…" 目录。这里用 POSIX 词法路径
	// 比较 Windows 盘符路径，再映射回已绑定的 /local。
	isWindowsAbs := func(value string) bool {
		return len(value) >= 3 && ((value[0] >= 'a' && value[0] <= 'z') || (value[0] >= 'A' && value[0] <= 'Z')) && value[1] == ':' && (value[2] == '\\' || value[2] == '/')
	}
	normalizeWindows := func(value string) string {
		value = strings.ReplaceAll(value, "\\", "/")
		for strings.Contains(value, "//") {
			value = strings.ReplaceAll(value, "//", "/")
		}
		if len(value) == 2 && value[1] == ':' {
			return value + "/"
		}
		return strings.TrimRight(value, "/")
	}
	if isWindowsAbs(p) {
		base := normalizeWindows(a.hostLocal)
		candidate := normalizeWindows(p)
		basePrefix := strings.TrimRight(base, "/")
		if strings.EqualFold(candidate, base) || strings.EqualFold(candidate, basePrefix) {
			return "/local", p, nil
		}
		if !strings.HasPrefix(strings.ToLower(candidate), strings.ToLower(basePrefix)+"/") {
			return "", "", fmt.Errorf("路径 %s 不在可访问范围内（本机目录根：%s）", p, a.hostLocal)
		}
		rel := candidate[len(basePrefix)+1:]
		return filepath.Join("/local", filepath.FromSlash(rel)), p, nil
	}
	if !strings.HasPrefix(p, "/") {
		joined := filepath.Join(a.workPath, filepath.FromSlash(p))
		rel, err := filepath.Rel(a.workPath, joined)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", fmt.Errorf("相对路径 %s 越出工作区", p)
		}
		return joined, p, nil
	}
	rel, err := filepath.Rel(a.hostLocal, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("路径 %s 不在可访问范围内（本机目录根：%s）", p, a.hostLocal)
	}
	return filepath.Join("/local", rel), p, nil
}

// defaultWorkspaceID 是「从未定制工作区」时的身份（local、空路径、空主机）。
const defaultWorkspaceID = "local||"

// wsID 返回当前工作区身份（模式+宿主机路径/主机+远程路径），供提案绑定（R02）。
func (a *App) wsID() string {
	w := a.wsConfig.Workspace
	return w.Mode + "|" + w.Path + "|" + w.Host
}

// snapshotAgentRootLocked 在任务创建时对当前工作区根做快照（#61）。调用方须持 a.mu。
// 运行中切工作区不影响已建任务的 CWD；子 agent 整份继承父任务快照。
func (a *App) snapshotAgentRootLocked() AgentRoot {
	return AgentRoot{
		DisplayHost:  a.workspaceDisplay,
		ContainerAbs: a.containerAbs,
		ID:           a.wsID(),
	}
}

// taskContainerAbs 返回任务应使用的容器内 CWD：优先任务创建时快照，回退全局当前值。
// 旧任务（无快照）回退全局，保持向后兼容。调用方无需持锁。
func (a *App) taskContainerAbs(t *Task) string {
	if t != nil && t.AgentRoot.ContainerAbs != "" {
		return t.AgentRoot.ContainerAbs
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.containerAbs
}

// statusWorkspaceLabelLocked 状态 API 暴露的工程目录标签（#61）。调用方须持 a.mu。
// 默认工作区时仍是 /workspace（向后兼容）；选了自定义工程目录后报容器内真实绝对路径。
func (a *App) statusWorkspaceLabelLocked() string {
	if a.containerAbs == "" {
		return "/workspace"
	}
	return a.containerAbs
}

// cwdPromptLineLocked 系统提示中的「当前工作目录」行（#61）。调用方须持 a.mu。
// 新行为报容器内真实绝对路径并禁止写 /workspace；agentCWDMode=legacy 回退旧宿主路径提示。
func (a *App) cwdPromptLineLocked() string {
	if a.settings.AgentCWDMode == "legacy" {
		return "当前工作目录: " + a.workspaceDisplay
	}
	dir := a.containerAbs
	if dir == "" {
		dir = "/workspace"
	}
	return "当前工作目录(容器内绝对路径)=" + dir + "。所有文件操作使用相对路径；禁止使用 /workspace 绝对路径，/workspace 是产品安装目录，不得写入。本地受限命令中的 $AIDE_CACHE 可能在本条命令结束后清理，不能依赖它跨命令保留脚本。临时脚本应在同一条命令中创建并执行；需要跨命令使用或交付的工程文件，通过正常文件提案与审批保存到用户指定的项目位置。不要自行在工作目录创建 .cache；用户要求交付的正式文件仍写到其指定位置。"
}
