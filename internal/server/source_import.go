package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"unicode"
)

// Browser imports can only append an explicitly selected resource. Never accept
// an ID, existing credentials, command, local path or complete source registry.
type sourceImportRequest struct {
	Type              string  `json:"type"`
	URL               string  `json:"url"`
	Name              string  `json:"name"`
	Mode              string  `json:"mode"`
	Workspace         string  `json:"workspace"`
	WorkspaceRevision *uint64 `json:"workspaceRevision"`
}

var (
	errImportSource    = errors.New("请检查引用类型、链接和权限")
	pp365Handoff       = regexp.MustCompile(`^handoff=([0-9a-f]{64})(&cert=[0-9a-f]{64})?(&aide=1)?$`)
	sourceSecretInName = regexp.MustCompile(`(?i)(#access=|#handoff=|v1\.[a-z0-9_-]{124}|[a-f0-9]{64})`)
)

// Use the same host, certificate pin, redirect policy and device requirement
// as the share itself. Neither the single-use code nor the grant goes in a
// request path, error, or public source. No server-supplied URL is followed.
func redeemPP365Handoff(ctx context.Context, raw string) (string, error) {
	base, fragment, ok := strings.Cut(raw, "#")
	if !ok || !strings.HasPrefix(fragment, "handoff=") {
		return raw, nil // preparePP365 validates regular #access links.
	}
	parts := pp365Handoff.FindStringSubmatch(fragment)
	if parts == nil {
		return "", errPP365Link
	}
	share := func(token string) string {
		return base + "#access=" + token + parts[2] + parts[3]
	}
	grant, err := parsePP365Link(share(parts[1]))
	if err != nil {
		return "", errPP365Link
	}
	client, err := newPP365Client(grant)
	if err != nil {
		return "", errPP365Link
	}
	defer client.http.CloseIdleConnections()
	res, err := client.do(ctx, http.MethodPost, "/v1/shares/"+client.doc+"/handoff", grant.Token, nil, "")
	if err != nil {
		return "", errors.New("pp365 临时凭证无法兑换，请检查连接或重新点击「一键添加 Aide」")
	}
	defer res.Body.Close()
	var receipt struct {
		Access string `json:"access"`
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 4097))
	if err != nil || len(body) > 4096 || json.Unmarshal(body, &receipt) != nil || !pp365Token.MatchString(receipt.Access) {
		return "", errPP365Link
	}
	return share(receipt.Access), nil
}

// Recheck the authenticated workspace and lock generation after any network IO.
// Never hold a.mu while exchanging a grant (device signing also takes a.mu).
func (a *App) sourceImportGuardLocked(r *http.Request, in sourceImportRequest, generation *int64) (int, error) {
	if managementGuardLocked(a, r) != nil || r.Context().Err() != nil ||
		in.Workspace != a.wsID() || in.WorkspaceRevision == nil || *in.WorkspaceRevision != a.wsRevision {
		return http.StatusConflict, errors.New("工作区已变化，请重新确认添加引用")
	}
	if sandboxMode(a.settings.SandboxMode) == "read-only" {
		return http.StatusForbidden, errors.New("只读模式下不能添加引用")
	}
	state := a.loadLockStateLocked()
	if state.Locked || (*generation >= 0 && state.Gen != *generation) || (in.Type == "pp365" && (a.vault == nil || !a.vault.Unlocked())) {
		return http.StatusLocked, errors.New("请解锁 Aide 后重新确认添加引用")
	}
	*generation = state.Gen
	return 0, nil
}

func (a *App) importSource(w http.ResponseWriter, r *http.Request) {
	var in sourceImportRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&in) != nil || decoder.Decode(new(any)) != io.EOF ||
		(in.Type != "pp365" && in.Type != "link") || (in.Mode != "read" && in.Mode != "write") ||
		in.URL != strings.TrimSpace(in.URL) || len(in.URL) > 4096 || len(in.Name) > 255 ||
		strings.IndexFunc(in.Name, unicode.IsControl) >= 0 || sourceSecretInName.MatchString(in.Name) {
		fail(w, 400, errImportSource)
		return
	}
	generation := int64(-1)
	allowed := func() bool {
		a.mu.Lock()
		defer a.mu.Unlock()
		if status, err := a.sourceImportGuardLocked(r, in, &generation); err != nil {
			fail(w, status, err)
			return false
		}
		return true
	}
	if !allowed() {
		return
	}
	src := Source{ID: "s-" + newID(), Type: in.Type, Name: strings.TrimSpace(in.Name), Enabled: true, RW: in.Mode == "write"}
	var reg *pp365Registration
	if src.Type == "pp365" {
		link, err := redeemPP365Handoff(r.Context(), in.URL)
		if err != nil {
			fail(w, 400, err)
			return
		}
		// A lock or workspace change while redeeming a code must also
		// prevent the subsequent device proof and ticket request.
		if link != in.URL && !allowed() {
			return
		}
		reg, err = a.preparePP365(r.Context(), &src, link)
		if err != nil {
			if errors.Is(err, errPP365Device) {
				fail(w, 403, errPP365Device)
			} else {
				fail(w, 400, errors.New("无法验证 pp365 分享，请检查链接、证书和有效期"))
			}
			return
		}
		defer func() {
			if reg != nil {
				reg.client.http.CloseIdleConnections()
			}
		}()
		if sourceSecretInName.MatchString(src.Config.PPFile) {
			fail(w, 400, errPP365Link)
			return
		}
	} else {
		u, err := publicBrowserLink(in.URL)
		if err != nil || src.RW {
			fail(w, 400, errImportSource)
			return
		}
		src.ID = browserLinkPrefix + newID()
		src.Config.URL = u.String()
		if src.Name == "" {
			src.Name = defaultSourceName(src)
		}
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if status, err := a.sourceImportGuardLocked(r, in, &generation); err != nil {
		fail(w, status, err)
		return
	}
	count := 0
	for _, old := range a.sourceRegistry.Sources {
		if old.ID != systemSkillsSource {
			count++
		}
		if old.Type != src.Type || old.Config.URL != src.Config.URL {
			continue
		}
		// Two grants can refer to the same document with different permissions
		// or expiration. A repeat must not re-enable or widen an existing entry.
		if reg != nil {
			prev := a.sourceCredentialEntryLocked(old.ID).PP365
			if prev == nil || prev.Token != reg.grant.Token || prev.Pin != reg.grant.Pin || prev.RequireProof != reg.grant.RequireProof {
				continue
			}
		}
		jsonOut(w, 200, map[string]any{"source": a.publicSourceLocked(old), "existing": true})
		return
	}
	if count >= maxSources {
		fail(w, 400, errors.New("引用数量已达上限，请先清理不用的引用"))
		return
	}
	if _, exists := a.findSource(src.ID); exists || a.sourceHasSecretLocked(src.ID) {
		fail(w, 409, errors.New("来源 ID 已存在"))
		return
	}
	if reg != nil {
		if err := a.storePP365Locked(src.ID, reg); err != nil {
			fail(w, 500, errors.New("无法加密保存 pp365 凭据"))
			return
		}
	}
	previous := a.sourceRegistry.Sources
	a.sourceRegistry.Sources = append(previous, src)
	if err := a.saveSources(); err != nil {
		a.sourceRegistry.Sources = previous
		if reg != nil {
			delete(a.pp365Clients, src.ID)
			a.vault.Delete(sourceVaultID(src.ID))
			_ = a.vault.Save()
		}
		fail(w, 500, errors.New("无法保存引用"))
		return
	}
	if reg != nil {
		a.warmPP365Locked(src.ID)
	}
	reg = nil // The registered client now belongs to a.pp365Clients.
	jsonOut(w, 200, map[string]any{"source": a.publicSourceLocked(src), "existing": false})
}
