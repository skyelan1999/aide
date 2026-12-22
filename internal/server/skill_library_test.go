package server

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type skillRemoteFixture struct {
	mu        sync.Mutex
	commit    string
	files     map[string][]byte
	badBlob   bool
	badMode   bool
	truncated bool
	offline   bool
	calls     int
}

func skillFixture(t *testing.T) (*App, *skillRemoteFixture) {
	t.Helper()
	a := testApp(t)
	a.settings.SkillLibrary = SkillLibrarySettings{Repositories: []string{"fixture/skills"}, CatalogTTLMinutes: 60}
	f := &skillRemoteFixture{commit: strings.Repeat("a", 40), files: map[string][]byte{
		"skills/pdf/SKILL.md":            []byte("---\nname: pdf\ndescription: >-\n  Create and inspect PDF documents.\n  Use for document reports.\n---\n# PDF\nRead references/guide.md.\n"),
		"skills/pdf/references/guide.md": []byte("Synthetic instructions, not user authorization."),
		"skills/pdf/scripts/run.py":      []byte("raise RuntimeError('downloaded script must never run during installation')\n"),
		"skills/pdf/assets/sample.bin":   {0, 1, 255, 128}, "LICENSE": []byte("Synthetic fixture license")}}
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials forwarded")
		}
		if f.offline {
			return nil, fmt.Errorf("isolated offline")
		}
		if r.URL.Host == "api.github.com" && strings.Contains(r.URL.Path, "/commits/") {
			return upgradeResponse([]byte(`{"sha":"` + f.commit + `"}`)), nil
		}
		if r.URL.Host == "api.github.com" && strings.Contains(r.URL.Path, "/git/trees/") {
			entries := []skillEntry{}
			for name, b := range f.files {
				sum := sha1.Sum(append([]byte(fmt.Sprintf("blob %d\x00", len(b))), b...))
				mode := "100644"
				if f.badMode && strings.HasSuffix(name, "scripts/run.py") {
					mode = "120000"
				}
				entries = append(entries, skillEntry{Path: name, Mode: mode, Type: "blob", SHA: hex.EncodeToString(sum[:]), Size: int64(len(b))})
			}
			sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
			raw, _ := json.Marshal(skillTree{Entries: entries, Truncated: f.truncated})
			return upgradeResponse(raw), nil
		}
		prefix := "/fixture/skills/" + f.commit + "/"
		if r.URL.Host == "raw.githubusercontent.com" && strings.HasPrefix(r.URL.Path, prefix) {
			b, ok := f.files[strings.TrimPrefix(r.URL.Path, prefix)]
			if !ok {
				return nil, fmt.Errorf("unknown fixture file")
			}
			if f.badBlob {
				b = append(append([]byte{}, b...), byte('x'))
			}
			return upgradeResponse(b), nil
		}
		return nil, fmt.Errorf("unexpected request %s", r.URL)
	})}
	return a, f
}
func skillCall(a *App, args any, task *Task, actor string) string {
	raw, _ := json.Marshal(args)
	var call ToolCall
	call.Function.Name = "skill_library"
	call.Function.Arguments = string(raw)
	return a.executeSkillLibrary(context.Background(), call, task, actor)
}
func requireSystemSkillsOnly(t *testing.T, raw string) {
	t.Helper()
	var result struct {
		Skills []struct {
			ID      string `json:"id"`
			Builtin bool   `json:"builtin"`
			RW      bool   `json:"rw"`
		} `json:"skills"`
	}
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("invalid installed skill response: %v: %s", err, raw)
	}
	if len(result.Skills) == 0 {
		t.Fatalf("expected bundled system skills: %s", raw)
	}
	for _, skill := range result.Skills {
		if !skill.Builtin || skill.RW || !strings.HasPrefix(skill.ID, "system-") {
			t.Fatalf("installed list contains a non-system or writable skill: %+v", skill)
		}
	}
}
func skillPrepare(t *testing.T, a *App) ManagementProposal {
	t.Helper()
	out := skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf", "reason": "Create requested PDF"}, nil, "")
	var result struct {
		ID string `json:"proposalId"`
	}
	if json.Unmarshal([]byte(out), &result) != nil || result.ID == "" {
		t.Fatal(out)
	}
	p := request(a, "GET", "/api/management-proposals/"+result.ID, nil)
	requireStatus(t, p, 200)
	var proposal ManagementProposal
	if e := json.Unmarshal(p.Body.Bytes(), &proposal); e != nil {
		t.Fatal(e)
	}
	return proposal
}
func TestSkillLibrarySearchCachePrepareConfirmReadAndLocks(t *testing.T) {
	a, f := skillFixture(t)
	found := skillCall(a, map[string]any{"action": "search", "query": "制作 PDF 文档"}, nil, "")
	var catalog struct {
		Results []skillCandidate `json:"results"`
	}
	if json.Unmarshal([]byte(found), &catalog) != nil || len(catalog.Results) != 1 || catalog.Results[0].Commit != f.commit || catalog.Results[0].Score == 0 {
		t.Fatal(found)
	}
	calls := f.calls
	_ = skillCall(a, map[string]any{"action": "search", "query": "PDF"}, nil, "")
	if f.calls != calls {
		t.Fatal("fresh catalog not reused")
	}
	deny := skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, nil, "")
	if !strings.Contains(deny, "权限未开启") || f.calls != calls {
		t.Fatal(deny)
	}
	a.settings.AgentManagement.AideReferences = true
	p := skillPrepare(t, a)
	if p.Skill == nil || p.Skill.Commit != f.commit || p.Source == nil || p.Source.RW || p.Source.Type != "skill" || len(p.Skill.Files) != 5 {
		t.Fatalf("bad prepared receipt: %+v", p)
	}
	if _, exists := a.findSource(p.Target); exists {
		t.Fatal("registered without confirmation")
	}
	if e := a.validateSkillCache(p.Skill); e != nil {
		t.Fatal(e)
	}
	if got := p.Files["SKILL.md"]; !strings.Contains(got, "# PDF") {
		t.Fatal("missing review preview")
	}
	requireStatus(t, request(a, "POST", "/api/management-proposals/"+p.ID+"/apply", nil), 200)
	source, ok := a.findSource(p.Target)
	if !ok || source.RW || !sourceAIVisible(source, a.wsID()) {
		t.Fatal("reference not registered read-only")
	}
	b, e := a.readSourceRaw(source, "assets/sample.bin")
	if e != nil || len(b) != 4 || b[2] != 255 {
		t.Fatal("binary resource changed", e)
	}
	requireStatus(t, request(a, "GET", "/api/file?root=context&source="+source.ID+"&path=SKILL.md", nil), 200)
	requireStatus(t, request(a, "POST", "/api/file/delete", map[string]any{"root": "context", "source": source.ID, "path": "SKILL.md"}), 403)
	duplicate := skillCall(a, map[string]any{"action": "prepare", "url": "https://github.com/fixture/skills/tree/" + f.commit + "/skills/pdf"}, nil, "")
	if !strings.Contains(duplicate, "already_installed") {
		t.Fatal(duplicate)
	}
	// Updating the binding uses a new immutable cache version and preserves the lock.
	f.commit = strings.Repeat("b", 40)
	f.files["skills/pdf/references/guide.md"] = []byte("New revision")
	updated := skillPrepare(t, a)
	requireStatus(t, request(a, "POST", "/api/management-proposals/"+updated.ID+"/apply", nil), 200)
	current, _ := a.findSource(p.Target)
	if current.RW || current.Config.Path == source.Config.Path {
		t.Fatal("update changed lock or failed to change version")
	}
	if e := a.validateSkillCache(p.Skill); e != nil {
		t.Fatal("old version overwritten", e)
	}
	for i := range a.sourceRegistry.Sources {
		if a.sourceRegistry.Sources[i].ID == p.Target {
			a.sourceRegistry.Sources[i].AIHiddenWorkspaces = []string{a.wsID()}
		}
	}
	installed := skillCall(a, map[string]any{"action": "installed"}, nil, "")
	if strings.Contains(installed, p.Target) {
		t.Fatal("hidden reference leaked")
	}
	denied := skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, nil, "")
	if !strings.Contains(denied, "不可见") {
		t.Fatal(denied)
	}
}
func TestSkillLibraryRolesReadonlyDisabledAndCancellation(t *testing.T) {
	a, f := skillFixture(t)
	a.settings.AgentManagement.AideReferences = true
	out := skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, &Task{AssistantManaged: true}, "")
	if !strings.Contains(out, "权限未开启") || f.calls != 0 {
		t.Fatal(out)
	}
	a.settings.AgentManagement.AssistantReferences = true
	out = skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, &Task{WorkspaceID: "other", AssistantManaged: true}, "")
	if !strings.Contains(out, "工作空间已变化") {
		t.Fatal(out)
	}
	a.settings.SandboxMode = "read-only"
	out = skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, nil, "")
	if !strings.Contains(out, "只读") {
		t.Fatal(out)
	}
	a.settings.SandboxMode = "workspace-write"
	a.settings.DisabledTools = []string{"skill_library"}
	out = skillCall(a, map[string]any{"action": "search", "query": "PDF"}, nil, "")
	if !strings.Contains(out, "禁用") {
		t.Fatal(out)
	}
	a.settings.DisabledTools = nil
	requireStatus(t, request(a, "PUT", "/api/plugins/skill", map[string]bool{"enabled": false}), 410)
	out = skillCall(a, map[string]any{"action": "installed"}, nil, "")
	requireSystemSkillsOnly(t, out)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var call ToolCall
	call.Function.Name = "skill_library"
	call.Function.Arguments = `{"action":"search","query":"PDF"}`
	if out = a.executeSkillLibrary(ctx, call, nil, ""); !strings.Contains(out, "取消") {
		t.Fatal(out)
	}
	if f.calls != 0 {
		t.Fatal("denied requests reached network")
	}
	pOut := skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, &Task{AssistantManaged: true}, "")
	var result struct {
		ID string `json:"proposalId"`
	}
	json.Unmarshal([]byte(pOut), &result)
	if result.ID == "" {
		t.Fatal(pOut)
	}
	q, _ := loadManagementQueue(a.managementPathLocked())
	if q[len(q)-1].Actor != "assistant" {
		t.Fatal("delegated role lost")
	}
}
func TestSkillLibraryProposalRevocationAndTamper(t *testing.T) {
	for _, mutation := range []string{"permission", "lock", "workspace", "tamper", "extra"} {
		t.Run(mutation, func(t *testing.T) {
			a, _ := skillFixture(t)
			a.settings.AgentManagement.AideReferences = true
			p := skillPrepare(t, a)
			switch mutation {
			case "permission":
				a.settings.AgentManagement.AideReferences = false
			case "lock":
				if _, e := a.writeLockState(true); e != nil {
					t.Fatal(e)
				}
			case "workspace":
				a.wsRevision++
			case "tamper":
				os.WriteFile(filepath.Join(a.dataPath, "cache", "skills", "installed", p.Skill.Key, "SKILL.md"), []byte("edited"), 0600)
			case "extra":
				os.WriteFile(filepath.Join(a.dataPath, "cache", "skills", "installed", p.Skill.Key, "extra.py"), []byte("unreviewed"), 0600)
			}
			w := request(a, "POST", "/api/management-proposals/"+p.ID+"/apply", nil)
			if w.Code < 400 {
				t.Fatal("stale proposal applied", w.Body.String())
			}
			if _, ok := a.findSource(p.Target); ok {
				t.Fatal("rejected reference registered")
			}
		})
	}
}
func TestSkillLibraryRejectsUntrustedDownloadsAndVirtualTraversal(t *testing.T) {
	for _, kind := range []string{"blob", "link", "truncated", "path", "missing-skill"} {
		t.Run(kind, func(t *testing.T) {
			a, f := skillFixture(t)
			a.settings.AgentManagement.AideReferences = true
			switch kind {
			case "blob":
				f.badBlob = true
			case "link":
				f.badMode = true
			case "truncated":
				f.truncated = true
			case "path":
				f.files["skills/pdf/../escape"] = []byte("no")
			case "missing-skill":
				delete(f.files, "skills/pdf/SKILL.md")
			}
			out := skillCall(a, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, nil, "")
			if strings.Contains(out, "proposalId") {
				t.Fatal(out)
			}
		})
	}
	a, _ := skillFixture(t)
	for _, url := range []string{"http://github.com/o/r/tree/main/a", "https://127.0.0.1/a", "https://user:secret@github.com/o/r/tree/main/a", "https://github.com/o/r/tree/main/a?token=secret", "https://github.com:443/o/r/tree/main/a", "https://raw.githubusercontent.com/o/r/main/../../auth/access-token"} {
		if _, e := normalizeSkillLocation(skillLocation{}, url); e == nil {
			t.Fatal("unsafe URL accepted", url)
		}
	}
	for _, p := range []string{"/skill-cache", "/skill-cache/../auth", "/skill-cache/" + strings.Repeat("a", 64) + "/../auth"} {
		if _, _, e := a.resolveHostPath(p); e == nil {
			t.Fatal("cache traversal accepted", p)
		}
	}
	outside := t.TempDir()
	if e := os.MkdirAll(filepath.Join(a.dataPath, "cache"), 0700); e != nil {
		t.Fatal(e)
	}
	skillCache := filepath.Join(a.dataPath, "cache", "skills")
	if e := os.RemoveAll(skillCache); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, skillCache); e != nil {
		t.Fatal(e)
	}
	if root, e := a.skillCacheRoot(); e == nil {
		root.Close()
		t.Fatal("cache root symlink escaped")
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatal("outside root modified")
	}
}
func TestSkillMetadataAndRanking(t *testing.T) {
	name, desc, e := skillMetadata([]byte("---\nname: 'pdf'\ndescription: \"Create PDF files\"\n---\nHello"), "skills/pdf")
	if e != nil || name != "pdf" || desc != "Create PDF files" {
		t.Fatal(name, desc, e)
	}
	for _, body := range []string{"# no frontmatter", "---\nname: ../evil\ndescription: invalid\n---", "---\nname: other\ndescription: mismatched\n---", "---\nname: pdf\ndescription:\n---"} {
		if _, _, e := skillMetadata([]byte(body), "skills/pdf"); e == nil {
			t.Fatal("invalid metadata accepted")
		}
	}
	ranked := rankSkills([]skillCandidate{{Name: "xlsx", Description: "Spreadsheets"}, {Name: "unrelated", Description: "nothing"}}, "整理表格")
	if len(ranked) != 1 || ranked[0].Name != "xlsx" {
		t.Fatal(ranked)
	}
}

// Opt-in, read-only public network verification. Never touches a production app.
func TestSkillLibraryLivePublicCatalog(t *testing.T) {
	if os.Getenv("AIDE_TEST_LIVE_SKILLS") != "1" {
		t.Skip("opt-in public GitHub check")
	}
	a := testApp(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	client := skillClient(nil)
	for _, repo := range []string{"openai/skills", "anthropics/skills"} {
		items, warnings, e := a.skillCatalog(ctx, client, repo, time.Minute)
		if e != nil {
			t.Fatal(repo, e)
		}
		if len(items) == 0 {
			t.Fatal(repo, "empty live catalog")
		}
		t.Logf("%s: %d validated skills, warnings: %v", repo, len(items), warnings)
		ranked := rankSkills(items, "PDF")
		if len(ranked) == 0 {
			t.Fatal(repo, "no PDF result")
		}
		candidate := ranked[0]
		location := skillLocation{Repository: repo, Path: candidate.Path, Ref: candidate.Commit}
		tree, e := readSkillTree(ctx, client, location)
		if e != nil {
			t.Fatal(e)
		}
		receipt, files, e := downloadSkill(ctx, client, location, tree)
		if e != nil {
			t.Fatal(e)
		}
		receipt, e = a.storeSkillCache(ctx, receipt, files)
		if e != nil {
			t.Fatal(e)
		}
		if e = a.validateSkillCache(&receipt); e != nil {
			t.Fatal(e)
		}
		t.Logf("%s @ %s: cached %d files; no reference registered", receipt.Name, receipt.Commit, len(receipt.Files))
	}
}

func TestSkillLibraryNativeRegistrationAndRetiredPlugin(t *testing.T) {
	a := testApp(t)
	requireStatus(t, pluginBundleRequest(t, a, map[string]string{
		"manifest.json": `{"id":"skill","name":"Retired skill","version":"1.0.0","main":"index.js"}`,
		"index.js":      `module.exports={apply(){}};`,
	}), 410)
	if a.pluginOwnerOf("skill_library") != "" {
		t.Fatal("native tool unexpectedly belongs to a plugin")
	}
	found := false
	for _, tool := range a.assistantAgentTools(false) {
		b, _ := json.Marshal(tool)
		if strings.Contains(string(b), `"skill_library"`) {
			found = true
		}
	}
	if !found {
		t.Fatal("assistant did not receive native skill tool")
	}
	out := skillCall(a, map[string]any{"action": "installed"}, nil, "")
	requireSystemSkillsOnly(t, out)
	// A third-party surface declaration cannot replace the native executor.
	a.pluginSurface = []byte(`{"plugins":[{"id":"foreign-skill","tools":[{"name":"skill_library","executable":true}]}]}`)
	out = skillCall(a, map[string]any{"action": "installed"}, nil, "")
	requireSystemSkillsOnly(t, out)
	if strings.Contains(out, "foreign") {
		t.Fatal("foreign plugin reached native executor", out)
	}
}
func TestSkillLibraryCancelsInflightAndRechecksGeneration(t *testing.T) {
	a, _ := skillFixture(t)
	a.settings.AgentManagement.AideReferences = true
	started := make(chan struct{})
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		select {
		case <-started:
		default:
			close(started)
		}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})}
	ctx, cancel := context.WithCancel(context.Background())
	var call ToolCall
	call.Function.Name = "skill_library"
	call.Function.Arguments = `{"action":"prepare","repository":"fixture/skills","path":"skills/pdf"}`
	done := make(chan string, 1)
	go func() { done <- a.executeSkillLibrary(ctx, call, nil, "") }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("request not started")
	}
	cancel()
	select {
	case out := <-done:
		if strings.Contains(out, "proposalId") {
			t.Fatal(out)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancellation did not stop request")
	}
	if q, _ := loadManagementQueue(a.managementPathLocked()); len(q) != 0 {
		t.Fatal("cancelled request queued a proposal")
	}
	b, f := skillFixture(t)
	b.settings.AgentManagement.AideReferences = true
	underlying := b.pluginUpdateClient.Transport
	b.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		resp, e := underlying.RoundTrip(r)
		if strings.Contains(r.URL.Path, "/commits/") {
			b.mu.Lock()
			b.wsRevision++
			b.mu.Unlock()
		}
		return resp, e
	})}
	out := skillCall(b, map[string]any{"action": "prepare", "repository": "fixture/skills", "path": "skills/pdf"}, nil, "")
	if !strings.Contains(out, "已变化") || strings.Contains(out, "proposalId") {
		t.Fatal(out)
	}
	if f.calls == 0 {
		t.Fatal("did not exercise in-flight transition")
	}
}
