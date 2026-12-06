package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"time"
)

// Workspace trust is an application-owned decision. Project files can tighten
// access before trust, but can never grant themselves automatic allowances.
type workspaceTrustEntry struct {
	Trusted   bool   `json:"trusted"`
	UpdatedAt string `json:"updatedAt"`
}

type workspaceTrustFile struct {
	Version int                            `json:"version"`
	Entries map[string]workspaceTrustEntry `json:"entries"`
}

type workspaceTrustStore struct {
	mu      sync.Mutex
	path    string
	entries map[string]workspaceTrustEntry
}

func newWorkspaceTrustStore(data string) (*workspaceTrustStore, error) {
	store := &workspaceTrustStore{path: ConfigDir(data) + "/workspace-trust.json", entries: map[string]workspaceTrustEntry{}}
	raw, err := os.ReadFile(store.path)
	if errors.Is(err, os.ErrNotExist) {
		return store, nil
	}
	if err != nil {
		return nil, fmt.Errorf("工作区信任配置读取失败: %w", err)
	}
	var stored workspaceTrustFile
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("工作区信任配置无效: %w", err)
	}
	if stored.Version != 1 {
		return nil, fmt.Errorf("工作区信任配置版本不受支持: %d", stored.Version)
	}
	if stored.Entries != nil {
		store.entries = stored.Entries
	}
	return store, nil
}

// The identity includes connection and account details that can change the
// meaning of the same remote path. It is a local configuration identity, not a
// replacement for SSH host-key verification.
func workspaceTrustIdentity(config WorkspaceConfig) string {
	workspace := config.Workspace
	root := path.Clean(strings.TrimSpace(workspace.Path))
	if root == "" {
		root = "."
	}
	canonical := strings.Join([]string{
		strings.ToLower(strings.TrimSpace(workspace.Mode)), root,
		strings.ToLower(strings.TrimSpace(workspace.Host)), fmt.Sprint(workspace.Port),
		strings.TrimSpace(workspace.Username), strings.TrimSpace(workspace.KeyFingerprint),
	}, "\x00")
	digest := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(digest[:])
}

func (a *App) workspaceTrusted(config WorkspaceConfig) bool {
	if a.workspaceTrust == nil {
		return false
	}
	identity := workspaceTrustIdentity(config)
	a.workspaceTrust.mu.Lock()
	defer a.workspaceTrust.mu.Unlock()
	return a.workspaceTrust.entries[identity].Trusted
}

func (a *App) currentWorkspaceTrusted() bool {
	return a.workspaceTrusted(a.wsConfig)
}

func (s *workspaceTrustStore) set(identity string, trusted bool) (workspaceTrustEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous := s.entries[identity]
	if trusted {
		s.entries[identity] = workspaceTrustEntry{Trusted: true, UpdatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	} else {
		delete(s.entries, identity)
	}
	if err := atomicJSON(s.path, workspaceTrustFile{Version: 1, Entries: s.entries}); err != nil {
		if previous.Trusted {
			s.entries[identity] = previous
		} else {
			delete(s.entries, identity)
		}
		return previous, err
	}
	return previous, nil
}

func (s *workspaceTrustStore) restore(identity string, entry workspaceTrustEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry.Trusted {
		s.entries[identity] = entry
	} else {
		delete(s.entries, identity)
	}
	return atomicJSON(s.path, workspaceTrustFile{Version: 1, Entries: s.entries})
}

func (a *App) workspaceTrustAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		a.mu.Lock()
		config := a.wsConfig
		a.mu.Unlock()
		jsonOut(w, http.StatusOK, map[string]any{"version": 1, "trusted": a.workspaceTrusted(config), "identity": workspaceTrustIdentity(config)})
	case http.MethodPut:
		var input struct {
			Trusted bool `json:"trusted"`
		}
		if err := decode(w, r, &input); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		a.workspaceConfigMu.Lock()
		defer a.workspaceConfigMu.Unlock()
		a.mu.Lock()
		config := a.wsConfig
		a.mu.Unlock()
		if a.workspaceTrust == nil {
			fail(w, http.StatusInternalServerError, errors.New("工作区信任存储未初始化"))
			return
		}
		identity := workspaceTrustIdentity(config)
		previous, err := a.workspaceTrust.set(identity, input.Trusted)
		if err != nil {
			fail(w, http.StatusInternalServerError, fmt.Errorf("工作区信任状态保存失败: %w", err))
			return
		}
		if a.approvalAudit != nil {
			action := "workspace_trust_revoked"
			if input.Trusted {
				action = "workspace_trust_granted"
			}
			if err = a.approvalAudit.append(approvalAuditEntry{Action: action, Fingerprint: identity, Detail: "project allow rules require an explicit application-owned trust decision"}); err != nil {
				rollbackErr := a.workspaceTrust.restore(identity, previous)
				if rollbackErr != nil {
					err = fmt.Errorf("%w；信任状态回滚失败: %v", err, rollbackErr)
				}
				fail(w, http.StatusInternalServerError, fmt.Errorf("工作区信任审计写入失败: %w", err))
				return
			}
		}
		jsonOut(w, http.StatusOK, map[string]any{"ok": true, "trusted": input.Trusted, "identity": identity})
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
