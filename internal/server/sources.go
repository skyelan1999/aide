package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 辅助资料多来源注册表（FR-82~FR-84 / LIM-30）：
// 登记记录存缓存目录 sources.json；密码/密钥存 /data/sources-secrets.json（0600）。

const (
	sourcesFileName    = "sources.json"
	sourcesSecretsFN   = "sources-secrets.json"
	maxSources         = 20
	systemDocsSource   = "system-docs"
	systemSkillsSource = "aide-system-skills"
	// contextSource 是内置只读 /context 来源（AIDE_CONTEXT 常驻挂载）：
	// 恒存在、不可移除、不被 Docs.Path/工作区切换覆盖。Config.Path 恒空，
	// localSourceRoot 据此回落 a.reference（真实 /context）。
	contextSource = "context"
	curlTimeout   = 30 * time.Second
)

var sourceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type Source struct {
	ID                 string       `json:"id"`
	Name               string       `json:"name"`
	Type               string       `json:"type"` // local | skill | link | pp365 | mcp | sftp | workspace-sftp | ftp | ftps | smb | relay
	Enabled            bool         `json:"enabled"`
	RW                 bool         `json:"rw,omitempty"`
	Builtin            bool         `json:"builtin,omitempty"`
	AIHiddenWorkspaces []string     `json:"aiHiddenWorkspaces,omitempty"`
	Config             SourceConfig `json:"config"`
}

// SourceConfig deliberately keeps an MCP command separate from its arguments.
// A reference source is never executed through a shell, so spaces, quoting and
// shell metacharacters in a command field cannot turn into an extra command.
type SourceConfig struct {
	PPFile        string    `json:"ppFile,omitempty"`
	PPWrite       bool      `json:"ppWrite,omitempty"`
	RelayHost     string    `json:"relayHost,omitempty"` // SFTP optional pinned TLS bridge
	RelayPort     int       `json:"relayPort,omitempty"`
	Path          string    `json:"path,omitempty"`          // local/skill 宿主机路径
	URL           string    `json:"url,omitempty"`           // link/ftp/ftps/smb
	Host          string    `json:"host,omitempty"`          // sftp
	Port          int       `json:"port,omitempty"`          // sftp
	Username      string    `json:"username,omitempty"`      // sftp
	Auth          string    `json:"auth,omitempty"`          // sftp: password | key | none
	Command       string    `json:"command,omitempty"`       // mcp: executable only, never a shell string
	Args          []string  `json:"args,omitempty"`          // mcp: one process argument per item
	DockerGateway bool      `json:"dockerGateway,omitempty"` // local authenticated Docker Desktop gateway behind host.docker.internal
	Transport     string    `json:"transport,omitempty"`     // mcp: stdio | streamable-http
	MCPTools      []MCPTool `json:"mcpTools,omitempty"`      // safe, bounded discovery summary
}

type MCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ReadOnly    bool   `json:"readOnly"`
}

type sourcesRegistry struct {
	Version int      `json:"version"`
	Sources []Source `json:"sources"`
}

// sourceSecretEntry 单来源凭据（旧明文回退存储用；新凭据一律进加密 vault）。
type sourceSecretEntry struct {
	RelayKey string `json:"relayKey,omitempty"`
	Password string `json:"password,omitempty"`
	Key      string `json:"key,omitempty"`
}

type sourcesSecrets struct {
	Secrets map[string]sourceSecretEntry `json:"secrets"`
}

func (a *App) sourcesPath() string {
	return filepath.Join(ConfigDir(a.dataPath), sourcesFileName)
}
func (a *App) sourcesSecretsPath() string { return SourcesSecretsPath(a.dataPath) }

func (a *App) loadSources() error {
	defer a.sweepPP365CacheLocked(true)
	a.sourceRegistry = sourcesRegistry{Version: 1, Sources: []Source{}}
	a.sourceSecrets = sourcesSecrets{Secrets: map[string]sourceSecretEntry{}}
	b, err := os.ReadFile(a.sourcesPath())
	if errors.Is(err, os.ErrNotExist) {
		// Copy the previous registry once, keeping the original for rollback.
		for _, legacy := range []string{filepath.Join(a.cacheContainer, sourcesFileName), filepath.Join(a.workPath, ".cache", sourcesFileName)} {
			if old, readErr := os.ReadFile(legacy); readErr == nil {
				if writeErr := os.WriteFile(a.sourcesPath(), old, 0600); writeErr != nil {
					return writeErr
				}
				b, err = old, nil
				break
			}
		}
	}
	if errors.Is(err, os.ErrNotExist) {
		// 全新部署：注册表为空，先补内置来源（#53）
		a.ensureBuiltinSources()
		return a.ensureBundledSystemSkills()
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &a.sourceRegistry); err != nil {
		return fmt.Errorf("解析 %s: %w", sourcesFileName, err)
	}
	a.sourceSecrets = sourcesSecrets{Secrets: map[string]sourceSecretEntry{}}
	if b, err := os.ReadFile(a.sourcesSecretsPath()); err == nil {
		_ = json.Unmarshal(b, &a.sourceSecrets)
	}
	if a.sourceSecrets.Secrets == nil {
		a.sourceSecrets.Secrets = map[string]sourceSecretEntry{}
	}
	// vault 已在启动时由 access-token 自动解锁：立即把旧明文来源凭据密封入 vault，
	// 成功后清掉明文。vault 未解锁时静默保留明文，待后续 unlock 时重试（幂等）。
	a.migrateLegacySourceSecretsLocked()
	// 内置来源常驻兜底：/context、自动系统文档、Aide 系统 Skills。
	a.ensureBuiltinSources()
	return a.ensureBundledSystemSkills()
}

// ensureBuiltinSources 保证内置来源常驻且语义正确（#53）：
//   - contextSource：只读、内置、路径恒空 → localSourceRoot 回落 a.reference（真实 /context）。
//     任何工作区切换/Docs.Path 改动都不改变它，用户不可删除。
//   - systemDocsSource：读写、内置、路径跟随 wsConfig.Docs.Path（空路径亦回落 /context）。
//   - systemSkillsSource：Aide 随应用内置的只读 Skill 目录，不受工作区路径影响。
//
// 新增/缺失时补回；已存在时就地校正为内置标记。调用方负责并发（loadSources 启动单线程；
// updateSources 已持 a.mu）。
func (a *App) ensureBuiltinSources() {
	hasCtx, hasSys, hasSkills := false, false, false
	for i := range a.sourceRegistry.Sources {
		switch a.sourceRegistry.Sources[i].ID {
		case contextSource:
			hasCtx = true
			s := &a.sourceRegistry.Sources[i]
			s.Name = "引用"
			s.Type = "local"
			s.Enabled = true
			s.RW = false // /context 只读参考
			s.Builtin = true
			s.Config.Path = "" // 恒指向 /context，不被 Docs.Path 覆盖
		case systemDocsSource:
			hasSys = true
			s := &a.sourceRegistry.Sources[i]
			s.Name = "自动系统文档"
			s.Enabled = true
			s.Builtin = true
			s.RW = true
			if a.wsConfig.Docs.Location == "workspace" && a.wsConfig.Workspace.Mode == "ssh" {
				s.Type = "workspace-sftp"
			} else {
				s.Type = "local"
			}
			s.Config.Path = a.wsConfig.Docs.Path // Docs.Path 叠加为读写来源
		case systemSkillsSource:
			hasSkills = true
			s := &a.sourceRegistry.Sources[i]
			s.Name = "Aide 系统 Skills"
			s.Type = "skill"
			s.Enabled = true
			s.RW = false
			s.Builtin = true
			s.AIHiddenWorkspaces = nil
			s.Config = SourceConfig{Path: systemSkillsPath}
		}
	}
	if !hasSys {
		entry := Source{ID: systemDocsSource, Name: "自动系统文档", Type: "local", Enabled: true, RW: true, Builtin: true}
		if a.wsConfig.Docs.Location == "workspace" && a.wsConfig.Workspace.Mode == "ssh" {
			entry.Type = "workspace-sftp"
		}
		entry.Config.Path = a.wsConfig.Docs.Path
		a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, entry)
	}
	if !hasCtx {
		entry := Source{ID: contextSource, Name: "引用", Type: "local", Enabled: true, RW: false, Builtin: true}
		// 路径恒空 → 回落 a.reference（/context）；置顶
		a.sourceRegistry.Sources = append([]Source{entry}, a.sourceRegistry.Sources...)
	}
	if !hasSkills {
		a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, Source{ID: systemSkillsSource, Name: "Aide 系统 Skills", Type: "skill", Enabled: true, RW: false, Builtin: true, Config: SourceConfig{Path: systemSkillsPath}})
	}
}

// localSourceRoot 本地类来源根：空路径回落参考根（/context）。
func (a *App) localSourceRoot(src Source) (*os.Root, error) {
	if strings.TrimSpace(src.Config.Path) == "" {
		return a.openLocalSourceRoot(context.Background(), a.reference.Name())
	}
	cp, _, err := a.resolveHostPath(src.Config.Path)
	if err != nil {
		return nil, err
	}
	if a.startupUnavailableLocalPath(cp) {
		return nil, errors.New(startupUnavailableSourceMessage)
	}
	if r, rel, _, matched := a.localMountPath(cp); matched {
		return r.OpenRoot(rel)
	}
	return a.openLocalSourceRoot(context.Background(), cp)
}
func (a *App) saveSources() error {
	if err := os.MkdirAll(filepath.Dir(a.sourcesPath()), 0755); err != nil {
		return err
	}
	return atomicJSON(a.sourcesPath(), a.sourceRegistry)
}
func (a *App) saveSourcesSecrets() error { return atomicJSON(a.sourcesSecretsPath(), a.sourceSecrets) }

func (a *App) findSource(id string) (Source, bool) {
	for _, s := range a.sourceRegistry.Sources {
		if s.ID == id {
			return s, true
		}
	}
	return Source{}, false
}

// upsertSystemDocs 把自动系统文档挂载为内置来源（读写标记；不可删除）——工作空间配置保存后调用。
func (a *App) upsertSystemDocs() error {
	docs := a.wsConfig.Docs.Path
	entry := Source{ID: systemDocsSource, Name: "自动系统文档", Type: "local", Enabled: true, RW: true, Builtin: true}
	entry.Config.Path = docs
	if a.wsConfig.Docs.Location == "workspace" && a.wsConfig.Workspace.Mode == "ssh" {
		entry.Type = "workspace-sftp"
	}
	for i := range a.sourceRegistry.Sources {
		if a.sourceRegistry.Sources[i].ID == systemDocsSource {
			a.sourceRegistry.Sources[i].Name = entry.Name
			a.sourceRegistry.Sources[i].Type = entry.Type
			a.sourceRegistry.Sources[i].Config.Path = docs
			a.sourceRegistry.Sources[i].Enabled = true
			a.sourceRegistry.Sources[i].RW = true
			a.sourceRegistry.Sources[i].Builtin = true
			return a.saveSources()
		}
	}
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, entry)
	return a.saveSources()
}

// ── 来源访问驱动 ──
