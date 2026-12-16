package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

// ===== 来源接口与名称解析（自 sources.go 拆出，内容与顺序不变）=====

func (a *App) listSources(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	items := make([]map[string]any, 0, len(a.sourceRegistry.Sources))
	for _, s := range a.sourceRegistry.Sources {
		items = append(items, map[string]any{
			"id": s.ID, "name": s.Name, "type": s.Type, "enabled": s.Enabled, "rw": s.RW, "builtin": s.Builtin,
			"aiVisible": sourceAIVisible(s, a.wsID()), "aiHiddenWorkspaces": s.AIHiddenWorkspaces,
			"config": s.Config, "hasSecret": a.sourceHasSecretLocked(s.ID),
		})
	}
	jsonOut(w, 200, map[string]any{"sources": items})
}

// manageSkillReference changes only a user-managed workspace Skill reference.
// Bundled system Skills and other built-in sources are never editable here.
func (a *App) manageSkillReference(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !sourceIDPattern.MatchString(id) {
		fail(w, http.StatusBadRequest, errors.New("无效的 Skill 引用 id"))
		return
	}
	var update struct {
		Enabled *bool `json:"enabled"`
	}
	if r.Method == http.MethodPatch {
		if err := decode(w, r, &update); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		if update.Enabled == nil {
			fail(w, http.StatusBadRequest, errors.New("需要提供 enabled 状态"))
			return
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if err := managementGuardLocked(a, r); err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	index := -1
	for i := range a.sourceRegistry.Sources {
		if a.sourceRegistry.Sources[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		fail(w, http.StatusNotFound, errors.New("Skill 引用不存在"))
		return
	}
	source := a.sourceRegistry.Sources[index]
	if source.Builtin || id == systemSkillsSource {
		fail(w, http.StatusForbidden, errors.New("系统 Skill 为只读，不能修改或删除"))
		return
	}
	if source.Type != "skill" {
		fail(w, http.StatusBadRequest, errors.New("该来源不是工作区 Skill 引用"))
		return
	}

	previous := append([]Source(nil), a.sourceRegistry.Sources...)
	switch r.Method {
	case http.MethodPatch:
		a.sourceRegistry.Sources[index].Enabled = *update.Enabled
	case http.MethodDelete:
		a.sourceRegistry.Sources = append(a.sourceRegistry.Sources[:index], a.sourceRegistry.Sources[index+1:]...)
	default:
		fail(w, http.StatusMethodNotAllowed, errors.New("不支持的 Skill 引用操作"))
		return
	}
	if err := a.saveSources(); err != nil {
		a.sourceRegistry.Sources = previous
		fail(w, http.StatusInternalServerError, err)
		return
	}
	if r.Method == http.MethodPatch {
		jsonOut(w, http.StatusOK, map[string]any{"ok": true, "id": id, "enabled": *update.Enabled})
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"ok": true, "id": id, "deleted": true})
}

func defaultSourceName(s Source) string {
	switch s.Type {
	case "local", "skill":
		if p := strings.TrimSpace(s.Config.Path); p != "" {
			name := filepath.Base(filepath.Clean(p))
			if name != "." && name != string(filepath.Separator) && name != "" {
				return name
			}
		}
	case "sftp", "relay":
		if host := strings.TrimSpace(s.Config.Host); host != "" {
			return host
		}
	case "link", "ftp", "ftps", "smb":
		if u, err := url.Parse(strings.TrimSpace(s.Config.URL)); err == nil && u.Hostname() != "" {
			return u.Hostname()
		}
	case "mcp":
		for i := len(s.Config.Args) - 1; i >= 0; i-- {
			arg := strings.TrimSpace(s.Config.Args[i])
			if arg != "" && !strings.HasPrefix(arg, "-") {
				return path.Base(arg)
			}
		}
		if command := strings.TrimSpace(s.Config.Command); command != "" {
			return filepath.Base(command)
		}
	}
	return s.ID
}

func (a *App) updateSources(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Sources []Source `json:"sources"`
		Secrets map[string]struct {
			PP365    string `json:"pp365"`
			Password string `json:"password"`
			Key      string `json:"key"`
			RelayKey string `json:"relayKey"`
			Clear    bool   `json:"clear"`
		} `json:"secrets"`
	}
	if err := decode(w, r, &in); err != nil {
		fail(w, 400, err)
		return
	}
	configuredSources := 0
	for _, source := range in.Sources {
		if source.ID != systemSkillsSource {
			configuredSources++
		}
	}
	if configuredSources > maxSources {
		fail(w, 400, fmt.Errorf("来源最多 %d 个", maxSources))
		return
	}
	var ppRegistration *pp365Registration
	var ppID string
	seen := map[string]bool{}
	for i := range in.Sources {
		s := &in.Sources[i]
		if s.ID == systemDocsSource && !s.Builtin {
			fail(w, 400, errors.New("自动系统文档来源由系统管理，不可修改 id"))
			return
		}
		if s.ID == contextSource && !s.Builtin {
			fail(w, 400, errors.New("内置 /context 来源由系统管理，不可移除或降级"))
			return
		}
		if !sourceIDPattern.MatchString(s.ID) {
			fail(w, 400, errors.New("来源 id 只能含字母、数字、-、_，长度 1–64"))
			return
		}
		if seen[s.ID] {
			fail(w, 400, fmt.Errorf("来源 id %s 重复", s.ID))
			return
		}
		seen[s.ID] = true
		s.Name = strings.TrimSpace(s.Name)
		secret := in.Secrets[s.ID]
		if strings.Contains(s.Name, "#access=") || (s.Type != "pp365" && (secret.PP365 != "" || strings.Contains(s.Config.URL, "#access="))) {
			fail(w, 400, errPP365Link)
			return
		}
		switch s.Type {
		case "pp365":
			if s.Builtin || secret.Password != "" || secret.Key != "" || secret.RelayKey != "" || secret.Clear {
				fail(w, 400, errPP365Link)
				return
			}
			if secret.PP365 != "" {
				if ppRegistration != nil {
					fail(w, 400, errors.New("请逐个添加 pp365 来源"))
					return
				}
				a.mu.Lock()
				_, exists := a.findSource(s.ID)
				unlocked := a.vault != nil && a.vault.Unlocked()
				guard := managementGuardLocked(a, r)
				a.mu.Unlock()
				if guard != nil {
					fail(w, 409, guard)
					return
				}
				if exists || !unlocked {
					fail(w, 409, errors.New("请解锁凭据保险库，并使用新来源添加链接"))
					return
				}
				var err error
				ppRegistration, err = a.preparePP365(r.Context(), s, secret.PP365)
				if err != nil {
					fail(w, 400, err)
					return
				}
				ppID = s.ID
			}
		case "local", "skill":
			if _, ro, ok, _ := a.mountHostPath(s.Config.Path); ok && ro && s.RW {
				fail(w, 400, errors.New("只读挂载不能登记为读写来源"))
				return
			}
			if strings.TrimSpace(s.Config.Path) == "" {
				fail(w, 400, errors.New("本地来源需要路径"))
				return
			}
			if _, _, err := a.resolveHostPath(s.Config.Path); err != nil {
				fail(w, 400, err)
				return
			}
		case "relay":
			if err := validateSourceRelay(s); err != nil {
				fail(w, 400, err)
				return
			}
		case "sftp":
			if err := validateSFTPRelay(s); err != nil {
				fail(w, 400, err)
				return
			}
			if strings.TrimSpace(s.Config.Host) == "" {
				fail(w, 400, errors.New("SFTP 来源需要主机"))
				return
			}
			if s.Config.Port == 0 {
				s.Config.Port = 22
			}
			if s.Config.Auth == "" {
				s.Config.Auth = "none"
			}
		case "workspace-sftp":
			if s.ID != systemDocsSource || !s.Builtin {
				fail(w, 400, errors.New("仅自动系统文档可以使用工作空间 SFTP"))
				return
			}
			if a.wsConfig.Workspace.Mode != "ssh" {
				fail(w, 400, errors.New("工作空间未连接 SSH/SFTP"))
				return
			}
		case "link", "ftp", "ftps", "smb":
			{
				u, err := url.Parse(strings.TrimSpace(s.Config.URL))
				valid := err == nil && u.Host != "" && u.User == nil
				if valid {
					switch s.Type {
					case "link":
						valid = u.Scheme == "http" || u.Scheme == "https"
					case "ftp":
						valid = u.Scheme == "ftp"
					case "ftps":
						valid = u.Scheme == "ftps" || u.Scheme == "ftp"
					case "smb":
						valid = u.Scheme == "smb" || u.Scheme == "smbs"
					}
				}
				if !valid {
					fail(w, 400, errors.New("URL 协议必须与来源类型匹配；账号密码请使用独立字段"))
					return
				}
			}
			if s.RW {
				fail(w, 400, errors.New("该来源类型只支持读取，不能标记读写"))
				return
			}
			if strings.TrimSpace(s.Config.URL) == "" {
				fail(w, 400, errors.New("该类型来源需要 URL"))
				return
			}
		case "mcp":
			if err := validateMCPConfig(&s.Config); err != nil {
				fail(w, 400, err)
				return
			}
			s.RW = false
		default:
			fail(w, 400, errors.New("未知来源类型"))
			return
		}
		if s.Name == "" {
			s.Name = defaultSourceName(*s)
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := managementGuardLocked(a, r); err != nil {
		fail(w, 409, err)
		return
	}
	for _, src := range in.Sources {
		old, exists := a.findSource(src.ID)
		if src.ID == ppID && ppRegistration != nil {
			if exists {
				fail(w, 409, errors.New("来源已存在"))
				return
			}
			continue
		}
		if src.Type == "pp365" || old.Type == "pp365" {
			if !exists || old.Type != "pp365" || src.Type != "pp365" || markdownSourceIdentity(src) != markdownSourceIdentity(old) || (src.RW && !old.Config.PPWrite) {
				fail(w, 403, errors.New("pp365 文件和权限由分享链接限定，请重新添加链接"))
				return
			}
		}
	}
	// Validate every patch before storing any credentials or retiring a master.
	// A sealed entry is absent from the fallback map; partial updates must merge
	// the decrypted payload instead of silently dropping its other field.
	credentials := make(map[string]sourceCredPayload, len(in.Secrets))
	for id, sec := range in.Secrets {
		if !sec.Clear && sec.Password == "" && sec.Key == "" && sec.RelayKey == "" {
			continue // An empty patch leaves existing credentials untouched.
		}
		var entry sourceCredPayload
		if !sec.Clear && (sec.Password == "" || sec.Key == "" || sec.RelayKey == "") {
			if a.vault != nil && a.vault.Has(sourceVaultID(id)) {
				if !a.vault.Unlocked() {
					fail(w, http.StatusLocked, fmt.Errorf("来源 %s 的凭据保险库未解锁，无法保留未修改字段；请先解锁后再更新", id))
					return
				}
				payload, err := a.vault.Get(sourceVaultID(id))
				if err != nil {
					fail(w, 500, fmt.Errorf("来源 %s 的现有凭据无法读取，未修改任何来源凭据", id))
					return
				}
				err = json.Unmarshal(payload, &entry)
				zeroBytes(payload)
				if err != nil {
					fail(w, 500, fmt.Errorf("来源 %s 的现有凭据载荷损坏，未修改任何来源凭据", id))
					return
				}
			} else {
				entry = a.sourceCredentialEntryLocked(id)
			}
		}
		if sec.Password != "" {
			entry.Password = sec.Password
		}
		if sec.Key != "" {
			entry.Key = sec.Key
		}
		if sec.RelayKey != "" {
			if _, err := sourceRelayKey(sec.RelayKey); err != nil {
				fail(w, 400, err)
				return
			}
			entry.RelayKey = sec.RelayKey
		}
		credentials[id] = entry
	}
	// Relay keys stay in the existing private source credential store. A new
	// offline source needs no network access and receives a strong key here.
	for _, src := range in.Sources {
		if src.Type != "relay" {
			continue
		}
		entry, patched := credentials[src.ID]
		old, exists := a.findSource(src.ID)
		hasSecret := a.sourceHasSecretLocked(src.ID) || (a.vault != nil && a.vault.Has(sourceVaultID(src.ID)))
		if !patched && exists && old.Type == "relay" && hasSecret {
			continue
		}
		if entry.Password != "" {
			fail(w, 400, errors.New("中继来源仅使用独立的 256 位密钥"))
			return
		}
		if entry.Key == "" {
			var err error
			entry.Key, err = newSourceRelayKey()
			if err != nil {
				fail(w, 500, errors.New("无法生成中继密钥"))
				return
			}
		}
		if _, err := sourceRelayKey(entry.Key); err != nil {
			fail(w, 400, err)
			return
		}
		credentials[src.ID] = entry
	}
	for _, src := range in.Sources {
		if !isSFTPRelay(src) {
			continue
		}
		entry, patched := credentials[src.ID]
		if !patched {
			// Enabling a relay must not overwrite unreadable sealed SSH fields.
			if a.vault != nil && a.vault.Has(sourceVaultID(src.ID)) {
				if !a.vault.Unlocked() {
					fail(w, http.StatusLocked, errors.New("请先解锁凭据保险库"))
					return
				}
				payload, err := a.vault.Get(sourceVaultID(src.ID))
				if err != nil {
					fail(w, 500, errors.New("现有来源凭据无法读取"))
					return
				}
				err = json.Unmarshal(payload, &entry)
				zeroBytes(payload)
				if err != nil {
					fail(w, 500, errors.New("现有来源凭据载荷损坏"))
					return
				}
			} else {
				entry = a.sourceCredentialEntryLocked(src.ID)
			}
		}
		if entry.RelayKey == "" {
			if a.vault != nil && a.vault.Has(sourceVaultID(src.ID)) && !a.vault.Unlocked() {
				fail(w, http.StatusLocked, errors.New("请先解锁凭据保险库"))
				return
			}
			var err error
			entry.RelayKey, err = newSourceRelayKey()
			if err != nil {
				fail(w, 500, err)
				return
			}
		}
		if patched || a.sourceCredentialEntryLocked(src.ID).RelayKey == "" {
			credentials[src.ID] = entry
		}
	}
	if ppRegistration != nil {
		if err := a.storePP365Locked(ppID, ppRegistration); err != nil {
			fail(w, 500, err)
			return
		}
	}
	for id, entry := range credentials {
		// 同步收敛进加密 vault（已解锁则密封并清掉回退明文；未解锁则保留明文回退，稍后迁移）。
		a.storeSourceCredentialLocked(id, entry.Password, entry.Key, entry.RelayKey)
	}
	// 回退明文文件仍需落盘：vault 未解锁时它是唯一持久化凭据；已解锁时此处已无明文。
	if err := a.saveSourcesSecrets(); err != nil {
		fail(w, 500, err)
		return
	}
	// 来源被删除，或 SFTP 连接参数/凭据变化时，关闭旧
	// ControlMaster 并清理其临时凭据文件；否则 -O check 会命中指向旧主机的残留 socket，
	// 后续 sftpBatchSource 仍走旧连接。下次使用时由 ensureSourceSession 以新参数重建。
	oldSFTP := map[string]Source{}
	for _, old := range a.sourceRegistry.Sources {
		if old.Type == "sftp" {
			oldSFTP[old.ID] = old
		}
	}
	newByID := make(map[string]Source, len(in.Sources))
	for _, fresh := range in.Sources {
		newByID[fresh.ID] = fresh
	}
	for id, old := range oldSFTP {
		fresh, exists := newByID[id]
		_, credentialsChanged := credentials[id]
		if !exists || fresh.Type != "sftp" || sftpConnIdentity(old) != sftpConnIdentity(fresh) || credentialsChanged {
			a.killSourceSession(id, a.sftpTargetOf(old))
		}
	}
	for _, old := range a.sourceRegistry.Sources {
		if old.Builtin {
			found := false
			for _, fresh := range in.Sources {
				if fresh.ID == old.ID {
					found = true
					break
				}
			}
			if !found {
				in.Sources = append(in.Sources, old)
			}
		}
	}
	a.sourceRegistry.Sources = in.Sources
	// 内置来源常驻：/context（只读）+ 自动系统文档（Docs.Path 读写）；被客户端漏提交时补回
	a.ensureBuiltinSources()
	// 来源被删除时，其凭据（vault 密文 + 回退明文）一并清除，无残留。
	alive := make(map[string]bool, len(a.sourceRegistry.Sources))
	for _, sr := range a.sourceRegistry.Sources {
		alive[sr.ID] = true
	}
	a.sweepSourceCredentialsLocked(alive)
	if err := a.saveSources(); err != nil {
		fail(w, 500, err)
		return
	}
	items := make([]map[string]any, 0, len(a.sourceRegistry.Sources))
	for _, src := range a.sourceRegistry.Sources {
		items = append(items, map[string]any{
			"id": src.ID, "name": src.Name, "type": src.Type, "enabled": src.Enabled, "rw": src.RW, "builtin": src.Builtin,
			"aiVisible": sourceAIVisible(src, a.wsID()), "aiHiddenWorkspaces": src.AIHiddenWorkspaces,
			"config": src.Config, "hasSecret": a.sourceHasSecretLocked(src.ID),
		})
	}
	jsonOut(w, 200, map[string]any{"sources": items})
}

func (a *App) writeSourceText(src Source, p string, b []byte) error {
	if !src.RW {
		return errors.New("该来源为只读")
	}
	return a.withMarkdownHistory(markdownSourceIdentity(src), p, b, func(p string) ([]byte, error) { return a.readSourceRaw(src, p) }, func() error { return a.writeSourceTextRaw(src, p, b) })
}
