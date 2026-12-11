package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

// ── knowledge_conclusion_ai_test.go ──
func conclusionAISession() (*Session, knowledgeGraph) {
	r := &Task{ID: "r1", Prompt: "同一问题", WorkspaceID: "scope", Status: "completed", Model: "fixture-model"}
	s := &Session{ID: "s", Number: 1, Title: "会话", Runs: []*Task{r}, Messages: []Message{{Role: "user", SourceRunID: r.ID, Content: r.Prompt}, {Role: "assistant", SourceRunID: r.ID, Content: "## 结论\n甲。\n"}}}
	g := knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "S1", Kind: "session", Session: s.ID}}, Sources: []knowledgeSource{{Region: "sessions", State: "ready"}}}
	return s, g
}

func TestKnowledgeConclusionAICaptureAndAttribution(t *testing.T) {
	s, g := conclusionAISession()
	s.Compact = "## 结论\nCOMPACT-SECRET"
	s.Runs = append(s.Runs, &Task{ID: "foreign", Prompt: "别处问题", WorkspaceID: "other", Status: "completed"})
	s.Messages = append(s.Messages, Message{Role: "tool", SourceRunID: "r1", Content: "## 结论\nTOOL-SECRET"}, Message{Role: "user", SourceRunID: "r1", Content: "## 结论\nUSER-SECRET"}, Message{Role: "assistant", SourceRunID: "foreign", Content: "## 结论\nFOREIGN-SECRET"}, Message{Role: "assistant", Content: "## 结论\nLEGACY-SECRET"})
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	if len(ai.Records) != 1 || !ai.Partial || ai.Unattributed != 1 {
		t.Fatalf("capture attribution: %+v", ai)
	}
	r := ai.Records[0]
	if r.Origin != "persisted_assistant" || r.Run != "r1" || !r.QuestionBound || r.Conclusions.Items[0].Text != "甲。" {
		t.Fatal(r)
	}
	b, _ := json.Marshal(ai)
	for _, secret := range []string{"COMPACT-SECRET", "TOOL-SECRET", "FOREIGN-SECRET", "LEGACY-SECRET", "USER-SECRET"} {
		if strings.Contains(string(b), secret) {
			t.Fatalf("wrong role/scope entered AI capture: %s", secret)
		}
	}
	body, partial := knowledgeScopedSessionText(s, "scope")
	if !partial || strings.Contains(body, "FOREIGN-SECRET") || strings.Contains(body, "LEGACY-SECRET") || strings.Contains(body, "COMPACT-SECRET") {
		t.Fatal("map text crossed workspace/legacy boundary", body)
	}
	if err := validateKnowledgeAIHistory(ai, g); err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeConclusionAIQuestionIsolation(t *testing.T) {
	s, g := conclusionAISession()
	before := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	r := &Task{ID: "r2", Prompt: "同一问题", WorkspaceID: "scope", Status: "completed", Model: "other-model"}
	s.Runs = append(s.Runs, r)
	s.Messages = append(s.Messages, Message{Role: "user", SourceRunID: r.ID, Content: r.Prompt}, Message{Role: "assistant", SourceRunID: r.ID, Content: "## 结论\n乙。\n"})
	after := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	if len(after.Records) != 1 || after.Records[0].Run != "r2" {
		t.Fatal("did not keep latest answer per exact input", after)
	}
	out := compareKnowledgeTime(knowledgeTimeSnapshot{Graph: g, AI: before}, knowledgeTimeSnapshot{Graph: g, AI: after}).Conclusions
	if len(out.Changes) != 1 || out.Changes[0].Change.Kind != "changed" || out.Changes[0].BeforeAI.Run != "r1" || out.Changes[0].AfterAI.Run != "r2" || out.Changes[0].SourceKind != "assistant_conclusion" {
		t.Fatalf("same question did not compare: %+v", out)
	}
	r3 := &Task{ID: "r3", Prompt: "另一个问题", WorkspaceID: "scope", Status: "completed"}
	s.Runs = append(s.Runs, r3)
	s.Messages = append(s.Messages, Message{Role: "user", SourceRunID: r3.ID, Content: r3.Prompt}, Message{Role: "assistant", SourceRunID: r3.ID, Content: "## 结论\n丙。\n"})
	next := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	out = compareKnowledgeTime(knowledgeTimeSnapshot{Graph: g, AI: after}, knowledgeTimeSnapshot{Graph: g, AI: next}).Conclusions
	for _, change := range out.Changes {
		if change.Change.Kind == "changed" {
			t.Fatalf("different question became changed conclusion: %+v", change)
		}
	}
	if len(out.Changes) != 1 || out.Changes[0].Change.Kind != "observed" {
		t.Fatal(out)
	}
}

func TestKnowledgeConclusionAIUnheadedAndIncomplete(t *testing.T) {
	s, g := conclusionAISession()
	s.Messages[1].Content = "没有标题的原始回答甲。"
	before := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	s.Messages[1].Content = "没有标题的原始回答乙。"
	after := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	out := compareKnowledgeTime(knowledgeTimeSnapshot{Graph: g, AI: before}, knowledgeTimeSnapshot{Graph: g, AI: after}).Conclusions
	if !after.Records[0].Unclassified || len(out.Changes) != 1 || out.Changes[0].Change.Kind != "reply_changed" || out.Changes[0].SourceKind != "assistant_reply" {
		t.Fatal(out)
	}
	s.Runs[0].Status = "cancelled"
	s.Messages[1].Content = "## 结论\n中断输出。"
	partial := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	if !partial.Records[0].Conclusions.Partial {
		t.Fatal("cancelled answer became complete", partial)
	}
	out = compareKnowledgeTime(knowledgeTimeSnapshot{Graph: g}, knowledgeTimeSnapshot{Graph: g, AI: partial}).Conclusions
	if out.AIState != "legacy_capture_unknown" {
		t.Fatal(out)
	}
	for _, change := range out.Changes {
		if change.Change.Kind == "changed" || change.Change.Kind == "added" {
			t.Fatal("legacy missing capture inferred new fact", change)
		}
	}
}

func TestKnowledgeConclusionAIHistoryBeyondGraphPrefix(t *testing.T) {
	a := testApp(t)
	s, _ := conclusionAISession()
	a.mu.Lock()
	scope := a.wsID()
	s.Runs[0].WorkspaceID = scope
	s.Messages[1].Content = strings.Repeat("前言", 600) + "\n\n## 结论\nPRIVATE-TAIL-A"
	a.sessions[s.ID] = s
	a.mu.Unlock()
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
	b, _ := json.Marshal(g)
	if strings.Contains(string(b), "PRIVATE-TAIL-A") {
		t.Fatal("full AI data escaped through graph payload")
	}
	if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	s.Messages[1].Content = strings.Repeat("前言", 600) + "\n\n## 结论\nPRIVATE-TAIL-B"
	a.mu.Unlock()
	next := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
	if err := a.recordKnowledgeTime(next, false, epoch); err != nil {
		t.Fatal(err)
	}
	store, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
	if err != nil {
		t.Fatal(err)
	}
	if len(store.Snapshots) != 2 {
		t.Fatal("AI-only change beyond800 chars lost", len(store.Snapshots))
	}
	out := compareKnowledgeTime(store.Snapshots[0], store.Snapshots[1]).Conclusions
	if len(out.Changes) != 1 || out.Changes[0].Change.Before.Text != "PRIVATE-TAIL-A" || out.Changes[0].Change.After.Text != "PRIVATE-TAIL-B" {
		t.Fatalf("AI history lost source quotes: %+v", out)
	}
	bad := *store.Snapshots[1].AI
	bad.Workspace = "other"
	if _, changed, err := appendKnowledgeTimeAI(store, next, &bad, time.Now()); err == nil || changed {
		t.Fatal("foreign AI sidecar accepted")
	}
}

func TestKnowledgeConclusionAIUpgradePreservesEncryptedV1(t *testing.T) {
	s, g := conclusionAISession()
	key := knowledgeTimeKey("fixture-key")
	file := filepath.Join(t.TempDir(), "history.json")
	old := knowledgeTimeStore{Version: 1, Workspace: g.Workspace, Snapshots: []knowledgeTimeSnapshot{}}
	old, _, err := appendKnowledgeTime(old, g, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err := saveKnowledgeTime(file, old, key); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := loadKnowledgeTime(file, g.Workspace, false, key)
	if err != nil {
		t.Fatal(err)
	}
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	next, changed, err := appendKnowledgeTimeAI(loaded, g, ai, time.Unix(2, 0))
	if err != nil || !changed || next.Version != 3 {
		t.Fatal(changed, err, next.Version)
	}
	if err := saveKnowledgeTime(file, next, key); err != nil {
		t.Fatal(err)
	}
	backups, err := filepath.Glob(file + ".before-body-v3-*.json")
	if err != nil || len(backups) != 1 {
		t.Fatal(backups, err)
	}
	backup, err := os.ReadFile(backups[0])
	if err != nil || !bytes.Equal(original, backup) {
		t.Fatal("encrypted original not preserved", err)
	}
	legacy, err := loadKnowledgeTime(backups[0], g.Workspace, false, key)
	if err != nil || legacy.Version != 1 {
		t.Fatal(legacy.Version, err)
	}
	current, err := loadKnowledgeTime(file, g.Workspace, false, key)
	if err != nil || current.Version != 3 || len(current.Snapshots) != 2 || current.Snapshots[1].AI == nil {
		t.Fatal("format3 not readable", err)
	}
	if err := saveKnowledgeTime(file, next, key); err == nil {
		t.Fatal("stale v1 upgrade replaced newer history")
	}
	if reloaded, err := loadKnowledgeTime(file, g.Workspace, false, key); err != nil || len(reloaded.Snapshots) != 2 {
		t.Fatal("stale upgrade damaged current history", err)
	}
}

func TestKnowledgeConclusionAIBudgetsAndUnboundQuestions(t *testing.T) {
	s, g := conclusionAISession()
	s.Messages = s.Messages[1:]
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	if len(ai.Records) != 1 || ai.Records[0].QuestionBound || !ai.Partial {
		t.Fatal("missing initial prompt silently bound", ai)
	}
	s, g = conclusionAISession()
	for i := 0; i < 10; i++ {
		id := string(rune('a' + i))
		r := &Task{ID: id, Prompt: id, WorkspaceID: "scope", Status: "completed"}
		s.Runs = append(s.Runs, r)
		s.Messages = append(s.Messages, Message{Role: "user", SourceRunID: id, Content: id}, Message{Role: "assistant", SourceRunID: id, Content: "## 结论\n" + strings.Repeat("证据", 3000)})
	}
	ai = captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	if len(ai.Records) > 4 || !ai.Partial || knowledgeAIHistoryBytes(ai) > knowledgeAIHistoryByteLimit(ai.Version) {
		t.Fatal("AI capture not bounded", len(ai.Records), knowledgeAIHistoryBytes(ai))
	}
	if err := validateKnowledgeAIHistory(ai, g); err != nil {
		t.Fatal(err)
	}
}

// ── knowledge_conclusion_body_test.go ──
// Uses real indexing, encrypted history writes and disk reload. Both answers
// share the same visible graph prefix and conclusion; only the appendix differs.
func knowledgeBodyFixture(t *testing.T) (*App, knowledgeTimeStore, string) {
	t.Helper()
	a := testApp(t)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	s, _ := conclusionAISession()
	a.mu.Lock()
	s.Runs[0].WorkspaceID = a.wsID()
	a.sessions[s.ID] = s
	a.mu.Unlock()
	for _, name := range []string{"topic.md", "basis.txt"} {
		if err := os.WriteFile(filepath.Join(a.workspace.Name(), name), []byte("临时来源\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tail := range []string{"历史尾段甲😀", "历史尾段乙😀"} {
		a.mu.Lock()
		s.Messages[1].Content = "## 结论\n原结论保持。\n\n## 附录\n" + strings.Repeat("保存当时的上下文，不读取当前来源。\n", 300) + tail + "\n[依据]: basis.txt\n"
		a.mu.Unlock()
		g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
		if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
			t.Fatal(err)
		}
	}
	history, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
	if err != nil || len(history.Snapshots) != 2 {
		t.Fatal("body-only history observation lost", err, len(history.Snapshots))
	}
	return a, history, workspace
}

func TestKnowledgeConclusionBodyIndexedHTTPAndSavedSelection(t *testing.T) {
	a, h, workspace := knowledgeBodyFixture(t)
	// Remove live inputs before asking the registered HTTP handler for history.
	a.mu.Lock()
	delete(a.sessions, "s")
	a.mu.Unlock()
	for _, name := range []string{"topic.md", "basis.txt"} {
		if err := os.Remove(filepath.Join(a.workspace.Name(), name)); err != nil {
			t.Fatal(err)
		}
	}
	query := "/api/knowledge-map/timeline/topics?workspace=" + workspace
	w := request(a, "GET", query+"&before="+h.Snapshots[0].ID+"&after="+h.Snapshots[1].ID, nil)
	requireStatus(t, w, 200)
	var data struct {
		Before []knowledgeConclusionCandidate `json:"before"`
		After  []knowledgeConclusionCandidate `json:"after"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	pick := func(s knowledgeTimeSnapshot, candidates []knowledgeConclusionCandidate, text string) knowledgeConclusionPick {
		for _, c := range candidates {
			if !strings.HasPrefix(c.Quote.Key, "saved_assistant_body:") {
				continue
			}
			if start := strings.Index(c.Quote.Text, text); start >= 0 {
				return knowledgeConclusionPick{Snapshot: s.ID, Node: c.Node, Candidate: c.Token, Start: len(utf16.Encode([]rune(c.Quote.Text[:start]))), End: len(utf16.Encode([]rune(c.Quote.Text[:start] + text)))}
			}
		}
		t.Fatal("saved tail not returned by HTTP", text)
		return knowledgeConclusionPick{}
	}
	bp, ap := pick(h.Snapshots[0], data.Before, "历史尾段甲😀"), pick(h.Snapshots[1], data.After, "历史尾段乙😀")
	requireStatus(t, request(a, "PUT", query, map[string]any{"expected": 0, "action": "upsert", "label": "附录原话对齐", "before": bp, "after": ap}), 200)
	w = request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": bp.Snapshot, "after": ap.Snapshot})
	requireStatus(t, w, 200)
	var result knowledgeTimeComparison
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Conclusions.Manual) != 1 || !result.Conclusions.Manual[0].TextChanged || result.Conclusions.Manual[0].Before.Candidate.Quote.Text != "历史尾段甲😀" || result.Conclusions.Manual[0].After.Candidate.Quote.Text != "历史尾段乙😀" {
		t.Fatal("historical tail comparison unavailable")
	}
	if result.Before.AI != nil || result.After.AI != nil || bytes.Contains(w.Body.Bytes(), []byte(strings.Repeat("保存当时的上下文，不读取当前来源。\n", 100))) {
		t.Fatal("unselected full body leaked through compare")
	}
	notes, err := loadKnowledgeTopics(knowledgeTopicFile(a.dataPath, workspace, false), workspace, false, knowledgeTopicKey(a.token))
	if err != nil || len(notes.Topics) != 1 || !knowledgeTopicSelectionCurrent(h.Snapshots[0], notes.Topics[0].Members[0]) {
		t.Fatal("tail note disk restore failed", err)
	}
}

func TestKnowledgeConclusionBodyCaptureAndTailSelection(t *testing.T) {
	s, g := conclusionAISession()
	text := strings.Repeat("历史上下文😀\r\n", 700) + "\n## 结论\n原话。\n\n## 附录\nTAIL-ONLY😀\n[依据]: basis.txt\n"
	s.Messages[1].Content = text
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	if err := validateKnowledgeAIHistory(ai, g); err != nil {
		t.Fatal(err)
	}
	b := ai.Records[0].Body
	if ai.Version != 2 || b.Text != text || !b.Complete || b.Hash != hash([]byte(text)) || b.SourceBytes != len(text) {
		t.Fatal("original body not retained", b)
	}
	if strings.Contains(ai.Records[0].Conclusions.Items[0].Text, "TAIL-ONLY") {
		t.Fatal("fixture tail entered conclusion")
	}
	snapshot := knowledgeTimeSnapshot{ID: "Hbody", Digest: strings.Repeat("a", 64), Graph: g, AI: ai}
	candidates, _ := knowledgeConclusionCandidates(snapshot, "S1")
	var chunks string
	var tail knowledgeConclusionCandidate
	for _, c := range candidates {
		if strings.HasPrefix(c.Quote.Key, "saved_assistant_body:") {
			chunks += c.Quote.Text
			if strings.Contains(c.Quote.Text, "TAIL-ONLY") {
				tail = c
			}
		}
	}
	if chunks != text || tail.Token == "" || tail.AI.Run != "r1" {
		t.Fatal("body chunks lost text or attribution")
	}
	start := strings.Index(tail.Quote.Text, "TAIL-ONLY")
	p := knowledgeConclusionPick{Snapshot: snapshot.ID, Node: tail.Node, Candidate: tail.Token, Start: len(utf16.Encode([]rune(tail.Quote.Text[:start]))), End: len(utf16.Encode([]rune(tail.Quote.Text[:start] + "TAIL-ONLY😀")))}
	m, err := knowledgeConclusionSelect(snapshot, p, "fixture")
	if err != nil || m.Candidate.Quote.Text != "TAIL-ONLY😀" || !knowledgeTopicSelectionCurrent(snapshot, m) {
		t.Fatal("tail selection failed", err, m)
	}
	store := knowledgeConclusionTopics{Version: 1, Workspace: g.Workspace, Topics: []knowledgeConclusionTopic{{ID: strings.Repeat("a", 32), Label: "历史尾段", Members: []knowledgeConclusionSelection{m}}}}
	if err := validateKnowledgeTopics(store, g.Workspace, false); err != nil {
		t.Fatal(err)
	}
	plain, _ := json.Marshal(g)
	if bytes.Contains(plain, []byte("TAIL-ONLY")) {
		t.Fatal("body leaked into graph")
	}
}

func TestKnowledgeConclusionBodyBudgetsIntegrityAndLegacy(t *testing.T) {
	s, g := conclusionAISession()
	s.Messages[1].Content = strings.Repeat("😀\n", 20000)
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	b := ai.Records[0].Body
	if len(b.Text) > knowledgeConclusionScanBytes || !utf8.ValidString(b.Text) || b.Complete || b.SourceBytes != len(s.Messages[1].Content) {
		t.Fatal("body truncation hidden")
	}
	if err := validateKnowledgeAIHistory(ai, g); err != nil {
		t.Fatal(err)
	}
	for _, mutate := range []func(*knowledgeAIConclusionRecord){
		func(r *knowledgeAIConclusionRecord) { r.Body.Hash = strings.Repeat("0", 64) },
		func(r *knowledgeAIConclusionRecord) { r.Body.Complete = true },
		func(r *knowledgeAIConclusionRecord) { r.Body.SourceBytes = 1 },
		func(r *knowledgeAIConclusionRecord) { r.Body = nil },
		func(r *knowledgeAIConclusionRecord) {
			r.ReplyExcerpt = "forged prefix"
			r.ReplyHash = hash([]byte(r.ReplyExcerpt))
		},
	} {
		bad := *ai
		bad.Records = append([]knowledgeAIConclusionRecord(nil), ai.Records...)
		copyBody := *b
		bad.Records[0].Body = &copyBody
		mutate(&bad.Records[0])
		if validateKnowledgeAIHistory(&bad, g) == nil {
			t.Fatal("invalid body accepted")
		}
	}
	legacy := *ai
	legacy.Version = 1
	legacy.Records = append([]knowledgeAIConclusionRecord(nil), ai.Records...)
	legacy.Records[0].Body = nil
	if err := validateKnowledgeAIHistory(&legacy, g); err != nil {
		t.Fatal("legacy rejected", err)
	}
	snap := knowledgeTimeSnapshot{ID: "Hlegacy", Digest: strings.Repeat("a", 64), Graph: g, AI: &legacy}
	candidates, _ := knowledgeConclusionCandidates(snap, "S1")
	for _, c := range candidates {
		if strings.HasPrefix(c.Quote.Key, "saved_assistant_body:") {
			t.Fatal("legacy was backfilled")
		}
	}
	legacy.Records[0].Body = b
	if validateKnowledgeAIHistory(&legacy, g) == nil {
		t.Fatal("legacy body silently accepted")
	}
	// All JSON control characters exercise the worst escaping expansion.
	s.Messages[1].Content = strings.Repeat("\x00", knowledgeConclusionScanBytes)
	ai = captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	if err := validateKnowledgeAIHistory(ai, g); err != nil {
		t.Fatal("valid escaped body rejected", err)
	}
}

func TestKnowledgeConclusionBodyV2UpgradeAndEncryptedRoundTrip(t *testing.T) {
	s, g := conclusionAISession()
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	legacy := *ai
	legacy.Version = 1
	legacy.Records = append([]knowledgeAIConclusionRecord(nil), ai.Records...)
	legacy.Records[0].Body = nil
	file := filepath.Join(t.TempDir(), "history.json")
	key := knowledgeTimeKey("body-fixture")
	old, _, err := appendKnowledgeTimeAI(knowledgeTimeStore{Version: 2, Workspace: g.Workspace}, g, &legacy, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if err = saveKnowledgeTime(file, old, key); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(file)
	loaded, err := loadKnowledgeTime(file, g.Workspace, false, key)
	if err != nil {
		t.Fatal(err)
	}
	s.Messages[1].Content += "\n## 附录\nPRIVATE-HISTORICAL-BODY😀"
	ai = captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	next, changed, err := appendKnowledgeTimeAI(loaded, g, ai, time.Unix(2, 0))
	if err != nil || !changed || next.Version != 3 {
		t.Fatal(err, changed, next.Version)
	}
	if err = saveKnowledgeTime(file, next, key); err != nil {
		t.Fatal(err)
	}
	backupPath := file + ".before-body-v3-" + hash(original)[:12] + ".json"
	backup, err := os.ReadFile(backupPath)
	if err != nil || !bytes.Equal(backup, original) {
		t.Fatal("encrypted backup not byte exact", err)
	}
	info, err := os.Stat(backupPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("backup mode", err)
	}
	raw, _ := os.ReadFile(file)
	if bytes.Contains(raw, []byte("PRIVATE-HISTORICAL-BODY")) {
		t.Fatal("plaintext body persisted")
	}
	reloaded, err := loadKnowledgeTime(file, g.Workspace, false, key)
	if err != nil || reloaded.Version != 3 || len(reloaded.Snapshots) != 2 || reloaded.Snapshots[0].AI.Records[0].Body != nil || reloaded.Snapshots[1].AI.Records[0].Body.Text != s.Messages[1].Content {
		t.Fatal("body round trip", err)
	}
	// A pre-body writer accepts only payload1/2 and must reject this envelope's
	// decrypted format before it has an opportunity to drop unknown body fields.
	var envelope knowledgeVectorEnvelope
	_ = json.Unmarshal(raw, &envelope)
	plain, err := openWithKey(key, envelope.Ciphertext, envelope.Nonce)
	if err != nil {
		t.Fatal(err)
	}
	defer zeroBytes(plain)
	if envelope.Version != 2 {
		t.Fatal("old envelope reader would accept compressed history")
	}
	plain, err = decompressKnowledgeTime(plain)
	if err != nil {
		t.Fatal(err)
	}
	defer zeroBytes(plain)
	var oldReader struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(plain, &oldReader)
	if oldReader.Version <= 2 {
		t.Fatal("old writer would accept body history")
	}
	if err = saveKnowledgeTime(file, next, key); err == nil {
		t.Fatal("stale migration replaced current history")
	}
	current, _ := os.ReadFile(file)
	if !bytes.Equal(current, raw) {
		t.Fatal("stale migration damaged history")
	}
	// Document-only or legacy writes must never downgrade the payload.
	retained, _, err := appendKnowledgeTime(reloaded, g, time.Unix(3, 0))
	if err != nil || retained.Version != 3 {
		t.Fatal("format downgrade", err)
	}
}

func TestKnowledgeConclusionBodyDocumentTailAndStableLegacyToken(t *testing.T) {
	text := strings.Repeat("段落😀\n", 800) + "DOC-TAIL"
	n := conclusionDocument(text)
	n.Size = int64(len(text))
	n.ReadState = "ready"
	s := knowledgeTimeSnapshot{ID: "Hdoc", Digest: strings.Repeat("a", 64), Graph: knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{n}}}
	cs, _ := knowledgeConclusionCandidates(s, n.ID)
	var joined string
	found := false
	for _, c := range cs {
		if c.Quote.Key == "saved_document_excerpt" {
			q := knowledgeConclusion{Key: "saved_document_excerpt", Heading: "文档摘录（未标记结论）", HeadingLine: 1, Line: 1, EndLine: strings.Count(conclusionBytePrefix(text, knowledgeConclusionTextBytes), "\n") + 1, Text: conclusionBytePrefix(text, knowledgeConclusionTextBytes), SourceHash: hash([]byte(text)), Partial: true}
			q.TextHash = hash([]byte(q.Text))
			old := c
			old.Quote = q
			if knowledgeCandidateToken(s, old) != c.Token {
				t.Fatal("existing document token changed")
			}
			found = true
		}
		if strings.HasPrefix(c.Quote.Key, "saved_document_body:") {
			joined += c.Quote.Text
		}
	}
	if !found || joined != text {
		t.Fatal("saved document tail inaccessible")
	}
}

func TestKnowledgeConclusionBodyUpgradeFailurePreservesOriginal(t *testing.T) {
	for _, kind := range []string{"corrupt_backup", "symlink_backup", "stale_source"} {
		t.Run(kind, func(t *testing.T) {
			dir := t.TempDir()
			file := filepath.Join(dir, "history.json")
			original := []byte("synthetic encrypted envelope")
			if err := os.WriteFile(file, original, 0600); err != nil {
				t.Fatal(err)
			}
			expected := hash(original)
			backup := file + ".before-body-v3-" + expected[:12] + ".json"
			switch kind {
			case "corrupt_backup":
				if err := os.WriteFile(backup, []byte("wrong backup"), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink_backup":
				if err := os.Symlink(file, backup); err != nil {
					t.Fatal(err)
				}
			case "stale_source":
				expected = strings.Repeat("0", 64)
			}
			if err := backupKnowledgeTimeUpgrade(file, expected, 3); err == nil {
				t.Fatal("unsafe migration backup accepted")
			}
			raw, err := os.ReadFile(file)
			if err != nil || !bytes.Equal(raw, original) {
				t.Fatal("original damaged", err)
			}
		})
	}
}

// ── knowledge_conclusion_catalog_test.go ──
func TestKnowledgeConclusionCatalogNonMarkdownSavedText(t *testing.T) {
	for _, format := range []string{".txt", ".go", ".pdf", ".docx", ""} {
		t.Run(format, func(t *testing.T) {
			n := conclusionDocument("## 结论\n这不是自动结论😀\n[例](basis.txt)\n\n[例]: basis.txt\n")
			n.Path = "saved" + format
			n.Format = format
			if format == ".pdf" || format == ".docx" {
				n.Size = 9000
			}
			s := knowledgeTimeSnapshot{ID: "Hplain", Digest: strings.Repeat("a", 64), Graph: knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{n}}}
			cs, _ := knowledgeConclusionCandidates(s, n.ID)
			if len(cs) == 0 {
				t.Fatal("saved non-Markdown text excluded")
			}
			c := cs[0]
			if c.SourceKind != "document_excerpt" || !strings.Contains(c.Quote.Heading, "非Markdown") {
				t.Fatal(c)
			}
			p := knowledgeConclusionPick{Snapshot: s.ID, Node: c.Node, Candidate: c.Token, End: len(utf16.Encode([]rune(c.Quote.Text)))}
			m, err := knowledgeConclusionSelect(s, p, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			set := knowledgeItemEvidence(knowledgeSelectionEvidenceItem("manual", m), s, newKnowledgeConclusionReferenceIndex(s.Graph))
			if set.Context != "source_not_markdown" || len(set.References) != 0 || !set.Partial {
				t.Fatal("non-Markdown text interpreted as Markdown citation", set)
			}
			out := compareKnowledgeTime(s, s).Conclusions
			if len(out.Changes) != 0 || out.Sources != 0 {
				t.Fatal("non-Markdown headings became automatic conclusions", out)
			}
			if (format == ".pdf" || format == ".docx") && !c.Quote.Partial {
				t.Fatal("extracted text claimed complete original document")
			}
		})
	}
}

func TestKnowledgeConclusionCatalogLargeNodeFilterReachability(t *testing.T) {
	a := testApp(t)
	workspace, _ := a.knowledgeUpdatesWorkspace()
	g := knowledgeGraph{Workspace: workspace, Nodes: []knowledgeNode{}, Sources: []knowledgeSource{{Region: "workspace", State: "ready"}}}
	for i := 0; i < 1000; i++ {
		body := fmt.Sprintf("historical item %04d first", i)
		g.Nodes = append(g.Nodes, knowledgeNode{ID: fmt.Sprintf("F%012x", i), Kind: "file", Root: "workspace", Region: "workspace", Path: fmt.Sprintf("item-%04d.txt", i), Text: body, Size: int64(len(body)), ReadState: "ready"})
	}
	store, _, err := appendKnowledgeTime(knowledgeTimeStore{Version: 1, Workspace: workspace}, g, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	g.Nodes = append([]knowledgeNode(nil), g.Nodes...)
	g.Nodes[999].Text = "historical item 0999 after"
	g.Nodes[999].Size = int64(len(g.Nodes[999].Text))
	store, _, err = appendKnowledgeTime(store, g, time.Unix(2, 0))
	if err != nil {
		t.Fatal(err)
	}
	before, after := store.Snapshots[0], store.Snapshots[1]
	cs, partial := knowledgeConclusionCandidates(before, "")
	if !partial || len(cs) != 128 {
		t.Fatal("unfiltered catalog not bounded", len(cs), partial)
	}
	last := g.Nodes[999]
	for _, c := range cs {
		if c.Node == last.ID {
			t.Fatal("fixture did not put target beyond first list")
		}
	}
	// Every retained source, not a sampled subset, must be reachable by the
	// existing bounded node filter without consulting the live filesystem.
	for _, n := range before.Graph.Nodes {
		filtered, _ := knowledgeConclusionCandidates(before, n.ID)
		if len(filtered) == 0 || filtered[0].Node != n.ID || filtered[0].Quote.Text != n.Text {
			t.Fatal("retained source inaccessible", n.ID)
		}
	}
	if err = saveKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), store, knowledgeTimeKey(a.token)); err != nil {
		t.Fatal(err)
	}
	query := "/api/knowledge-map/timeline/topics?workspace=" + workspace
	read := query + "&before=" + before.ID + "&after=" + after.ID + "&beforeNode=" + last.ID + "&afterNode=" + last.ID
	w := request(a, "GET", read, nil)
	requireStatus(t, w, 200)
	var response struct {
		Before, After []knowledgeConclusionCandidate
	}
	if err = json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Before) == 0 || len(response.After) == 0 || response.Before[0].Node != last.ID {
		t.Fatal("HTTP node filter unreachable")
	}
	pick := func(s knowledgeTimeSnapshot, c knowledgeConclusionCandidate) knowledgeConclusionPick {
		return knowledgeConclusionPick{Snapshot: s.ID, Node: c.Node, Candidate: c.Token, End: len(utf16.Encode([]rune(c.Quote.Text)))}
	}
	bp, ap := pick(before, response.Before[0]), pick(after, response.After[0])
	requireStatus(t, request(a, "PUT", query, map[string]any{"expected": 0, "action": "upsert", "label": "last retained source", "before": bp, "after": ap}), 200)
	w = request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": bp.Snapshot, "after": ap.Snapshot})
	requireStatus(t, w, 200)
	var out knowledgeTimeComparison
	if err = json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Conclusions.Manual) != 1 || !out.Conclusions.Manual[0].TextChanged || len(out.Conclusions.Changes) != 0 {
		t.Fatal("last source comparison failed")
	}
}

func knowledgeTextFixture(t *testing.T) (*App, knowledgeTimeStore, string) {
	t.Helper()
	a := testApp(t)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	for _, name := range []string{"topic.md", "basis.txt"} {
		if err := os.WriteFile(filepath.Join(a.workspace.Name(), name), []byte("fixture source"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, word := range []string{"纯文本甲😀", "纯文本乙😀"} {
		if err := os.WriteFile(filepath.Join(a.workspace.Name(), "note.txt"), []byte("## 结论\n"+word+"\n[例](basis.txt)\n"), 0600); err != nil {
			t.Fatal(err)
		}
		g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
		if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
			t.Fatal(err)
		}
	}
	h, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
	if err != nil || len(h.Snapshots) != 2 {
		t.Fatal("text fixture history", err, len(h.Snapshots))
	}
	if err := os.Remove(filepath.Join(a.workspace.Name(), "note.txt")); err != nil {
		t.Fatal(err)
	}
	return a, h, workspace
}

func TestKnowledgeConclusionCatalogUnavailableTextRemainsUnknown(t *testing.T) {
	for _, kind := range []string{"missing_path", "not_captured", "invalid_utf8", "read_error", "source_unavailable", "duplicate"} {
		t.Run(kind, func(t *testing.T) {
			n := knowledgeNode{ID: "Ftext", Kind: "file", Root: "workspace", Region: "workspace", Path: "note.txt", Text: "saved text", Size: 10, ReadState: "ready"}
			s := knowledgeTimeSnapshot{ID: "H", Graph: knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{n}}}
			switch kind {
			case "missing_path":
				s.Graph.Nodes[0].Path = ""
			case "not_captured":
				s.Graph.Nodes[0].Text = ""
			case "invalid_utf8":
				s.Graph.Nodes[0].Text = string([]byte{0xff})
			case "read_error":
				s.Graph.Nodes[0].ReadState = "read_error"
			case "source_unavailable":
				s.Graph.Sources = []knowledgeSource{{Region: "workspace", State: "unavailable"}}
			case "duplicate":
				s.Graph.Nodes = append(s.Graph.Nodes, n)
			}
			cs, partial := knowledgeConclusionCandidates(s, "")
			if len(cs) != 0 || !partial {
				t.Fatal("unavailable source became selectable/complete", kind, len(cs), partial)
			}
		})
	}
}

// ── knowledge_conclusion_evidence_test.go ──
func conclusionEvidenceSnapshot(id, content string) knowledgeTimeSnapshot {
	quote := conclusionDocument("## 结论\n采用方案甲，见[原始依据](basis.txt)。")
	basis := knowledgeNode{ID: "F0123456789ab", Kind: "file", Root: "workspace", Region: "workspace", Path: "basis.txt", Text: content, Size: int64(len(content)), ReadState: "ready"}
	return knowledgeTimeSnapshot{ID: id, Graph: knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{quote, basis}}}
}
func TestKnowledgeConclusionEvidenceChangesWithoutQuoteChange(t *testing.T) {
	a, b := conclusionEvidenceSnapshot("old", "原始依据甲"), conclusionEvidenceSnapshot("new", "原始依据乙")
	out := compareKnowledgeTime(a, b).Conclusions
	if len(out.Changes) != 0 || len(out.Evidence) != 1 || out.EvidenceState != "saved_snapshot_explicit_references" {
		t.Fatalf("lost independent evidence delta: %+v", out)
	}
	r := out.Evidence[0]
	if !r.ContentChanged || r.ReferencesChanged || r.Unknown || r.Kind != "evidence_changed" {
		t.Fatal(r)
	}
	ref := r.Before.References[0]
	if ref.Node != "F0123456789ab" || ref.Excerpt != "原始依据甲" || ref.ExcerptHash != hash([]byte("原始依据甲")) || !r.Before.Historical || r.Before.ModelUse != "not_proven" || r.After.Snapshot != "new" {
		t.Fatal(r)
	}
	if same := compareKnowledgeTime(b, b).Conclusions; len(same.Evidence) != 0 {
		t.Fatal("stable references became changed", same)
	}
	// Moving the paragraph or target modification time is not an evidence edit.
	b.Graph.Nodes[0] = conclusionDocument("\n\n## 结论\n采用方案甲，见[原始依据](basis.txt)。")
	b.Graph.Nodes[1].Modified = "later"
	if same := compareKnowledgeTime(conclusionEvidenceSnapshot("old", "原始依据乙"), b).Conclusions; len(same.Evidence) != 0 || len(same.Changes) != 0 {
		t.Fatal(same)
	}
}
func TestKnowledgeConclusionEvidenceReferencesAndUnknowns(t *testing.T) {
	a, b := conclusionEvidenceSnapshot("old", "甲"), conclusionEvidenceSnapshot("new", "甲")
	b.Graph.Nodes[0] = conclusionDocument("## 结论\n采用方案甲，见[另一依据](other.txt)。")
	b.Graph.Nodes = append(b.Graph.Nodes, knowledgeNode{ID: "F123456789abc", Kind: "file", Root: "workspace", Region: "workspace", Path: "other.txt", Text: "乙", Size: 3, ReadState: "ready"})
	r := compareKnowledgeTime(a, b).Conclusions.Evidence[0]
	if !r.ReferencesChanged || r.ContentChanged || r.Unknown {
		t.Fatal(r)
	}
	for _, state := range []string{"missing", "disabled", "read_error", "partial", "ambiguous", "coverage"} {
		t.Run(state, func(t *testing.T) {
			b := conclusionEvidenceSnapshot("new", "乙")
			switch state {
			case "missing":
				b.Graph.Nodes = b.Graph.Nodes[:1]
			case "disabled":
				b.Graph.Sources = []knowledgeSource{{Region: "workspace", State: "disabled"}}
			case "read_error":
				b.Graph.Nodes[1].ReadState = "unavailable"
			case "partial":
				b.Graph.Nodes[1].Size = 100
			case "ambiguous":
				b.Graph.Nodes = append(b.Graph.Nodes, b.Graph.Nodes[1])
			case "coverage":
				b.Graph.Nodes[1].Text = "甲扩展"
				b.Graph.Nodes[1].Size = 100
			}
			out := compareKnowledgeTime(a, b).Conclusions
			if len(out.Evidence) != 1 || !out.Evidence[0].Unknown {
				t.Fatal("missing/partial scope became certainty", out)
			}
			if state == "coverage" && out.Evidence[0].ContentChanged {
				t.Fatal("extended coverage became content edit", out.Evidence)
			}
		})
	}
}
func TestKnowledgeConclusionEvidenceScopeAndSyntax(t *testing.T) {
	g := conclusionEvidenceSnapshot("saved", "依据").Graph
	from := g.Nodes[0]
	text := "真实[F0123456789ab]，链接[依据](<basis.txt#片段>)。\n```md\n[F0123456789ab] [假](missing.txt)\n```\n`[F111111111111]`\n<!-- [假](secret.txt) -->\n[外部](https://example.invalid/private) [未解析][ref]"
	s := knowledgeConclusionEvidence(text, from, "saved", newKnowledgeConclusionReferenceIndex(g), false)
	if len(s.References) != 3 || !s.Partial {
		t.Fatal(s)
	}
	if s.References[0].Node != "F0123456789ab" || s.References[1].Node != "F0123456789ab" || s.References[2].State != "external_unfetched" {
		t.Fatal(s)
	}
	// A relative reference stays in its own area; an AI relative path must be unique.
	foreign := g.Nodes[1]
	foreign.ID = "F222222222222"
	foreign.Root = "source"
	foreign.Source = "other"
	foreign.Region = "source:other"
	foreign.Text = "FOREIGN"
	g.Nodes = append(g.Nodes, foreign)
	s = knowledgeConclusionEvidence("[依据](basis.txt)", from, "saved", newKnowledgeConclusionReferenceIndex(g), false)
	if len(s.References) != 1 || s.References[0].Root != "workspace" {
		t.Fatal(s)
	}
	s = knowledgeConclusionEvidence("[依据](basis.txt)", knowledgeNode{Kind: "session"}, "saved", newKnowledgeConclusionReferenceIndex(g), false)
	if s.References[0].State != "ambiguous_target" {
		t.Fatal(s)
	}
	s = knowledgeConclusionEvidence("[明确来源](other:basis.txt)", from, "saved", newKnowledgeConclusionReferenceIndex(g), false)
	if s.References[0].Source != "other" {
		t.Fatal(s)
	}
	// Escaped citations and examples are not accepted.
	s = knowledgeConclusionEvidence("\\[F0123456789ab] \\[假](basis.txt)", from, "saved", newKnowledgeConclusionReferenceIndex(g), false)
	if len(s.References) != 0 {
		t.Fatal(s)
	}
	for _, broken := range []string{"[假](basis.txt", "[假](basis.txt(foo))"} {
		s = knowledgeConclusionEvidence(broken, from, "saved", newKnowledgeConclusionReferenceIndex(g), false)
		if len(s.References) != 0 || !s.Partial {
			t.Fatal("incomplete Markdown bound to a real file", s)
		}
	}
	s = knowledgeConclusionEvidence("[真](<basis.txt> \"标题\")", from, "saved", newKnowledgeConclusionReferenceIndex(g), false)
	if len(s.References) != 1 || s.References[0].Root != "workspace" {
		t.Fatal("complete angled target not resolved", s)
	}
	large := strings.Repeat("[重复](basis.txt) ", 1000)
	s = knowledgeConclusionEvidence(large, from, "saved", newKnowledgeConclusionReferenceIndex(g), false)
	if !s.Partial || len(s.References) > 16 {
		t.Fatal("reference budget unbounded", s)
	}
}
func TestKnowledgeConclusionEvidenceAIExactQuestion(t *testing.T) {
	s, g := conclusionAISession()
	s.Messages[1].Content = "## 结论\n采用方案甲，[依据](basis.txt)。"
	g.Nodes = append(g.Nodes, conclusionEvidenceSnapshot("a", "甲").Graph.Nodes[1])
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	a := knowledgeTimeSnapshot{ID: "a", Graph: g, AI: ai}
	b := a
	b.ID = "b"
	b.Graph.Nodes = append([]knowledgeNode(nil), g.Nodes...)
	b.Graph.Nodes[1].Text = "乙"
	out := compareKnowledgeTime(a, b).Conclusions
	if len(out.Changes) != 0 || len(out.Evidence) != 1 || !out.Evidence[0].ContentChanged || out.Evidence[0].Session != s.ID {
		t.Fatal(out)
	}
	// A different question is not aligned merely because its heading matches.
	s.Runs[0].Prompt = "不同问题"
	s.Messages[0].Content = s.Runs[0].Prompt
	b.AI = captureKnowledgeAIConclusions(b.Graph, map[string]*Session{s.ID: s}, "scope")
	for _, r := range compareKnowledgeTime(a, b).Conclusions.Evidence {
		if r.Kind == "evidence_changed" {
			t.Fatal("different question was aligned", r)
		}
	}
}
func TestKnowledgeConclusionEvidenceActualIndexDiskHTTP(t *testing.T) {
	a := testApp(t)
	session, _ := conclusionAISession()
	a.mu.Lock()
	session.Runs[0].WorkspaceID = a.wsID()
	session.Messages[1].Content = "## 结论\n保持方案甲，[依据](basis.txt)。"
	a.sessions[session.ID] = session
	a.mu.Unlock()
	// Test only temporary workspace files; no live source read is possible after removal.
	root := a.workspace.Name()
	if err := os.WriteFile(filepath.Join(root, "conclusion.md"), []byte("## 结论\n使用方案甲，[依据](basis.txt)。"), 0600); err != nil {
		t.Fatal(err)
	}
	for i, body := range []string{"实际依据甲", "实际依据乙"} {
		if i == 1 {
			if err := os.WriteFile(filepath.Join(root, "conclusion.md"), []byte("## 结论\n使用方案乙，[依据](basis.txt)。"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(root, "basis.txt"), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		_, epoch := a.knowledgeUpdatesWorkspace()
		g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
		if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
			t.Fatal(err)
		}
	}
	workspace, _ := a.knowledgeUpdatesWorkspace()
	file := knowledgeTimeFile(a.dataPath, workspace, false)
	raw, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(raw), "实际依据") {
		t.Fatal("plaintext history", err)
	}
	store, err := loadKnowledgeTime(file, workspace, false, knowledgeTimeKey(a.token))
	if err != nil || len(store.Snapshots) != 2 {
		t.Fatal(len(store.Snapshots), err)
	}
	for _, p := range []string{"conclusion.md", "basis.txt"} {
		if err := os.Remove(filepath.Join(root, p)); err != nil {
			t.Fatal(err)
		}
	}
	w := request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": store.Snapshots[0].ID, "after": store.Snapshots[1].ID})
	requireStatus(t, w, 200)
	var result knowledgeTimeComparison
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range result.Conclusions.Evidence {
		if r.Path == "conclusion.md" {
			found = r.ContentChanged && !r.ReferencesChanged && r.Before.References[0].Excerpt == "实际依据甲" && r.After.References[0].Excerpt == "实际依据乙"
		}
	}
	if !found {
		t.Fatalf("actual saved evidence not compared: %+v", result.Conclusions)
	}
	aiFound := false
	for _, r := range result.Conclusions.Evidence {
		if r.SourceKind == "assistant_conclusion" && r.Session == session.ID && r.ContentChanged {
			aiFound = true
		}
	}
	if !aiFound {
		t.Fatal("unchanged actual AI quote lost basis changes", result.Conclusions)
	}
	if result.Before.AI != nil || result.After.AI != nil {
		t.Fatal("unrelated private AI history leaked through metadata")
	}
	if os.Getenv("AIDE_EXPORT_CONCLUSION_FIXTURE") == "1" {
		raw, _ := json.Marshal(result)
		t.Log("CONCLUSION_FIXTURE=" + string(raw))
	}
	// No evidence sidecar changes v1 document-only append semantics.
	_, _, err = appendKnowledgeTime(store, store.Snapshots[1].Graph, time.Now())
	if err != nil {
		t.Fatal(err)
	}
}

func TestKnowledgeConclusionEvidenceCodeHashAndBudgets(t *testing.T) {
	a, b := conclusionEvidenceSnapshot("a", "同一摘录"), conclusionEvidenceSnapshot("b", "同一摘录")
	a.Graph.Nodes[1].Size = 9000
	b.Graph.Nodes[1].Size = 9000
	a.Graph.Nodes[1].ContentHash = hash([]byte("完整索引代码甲"))
	b.Graph.Nodes[1].ContentHash = hash([]byte("完整索引代码乙"))
	r := compareKnowledgeTime(a, b).Conclusions.Evidence[0]
	if !r.ContentChanged || !r.Unknown || r.Before.References[0].ExcerptHash != r.After.References[0].ExcerptHash {
		t.Fatal("code capture beyond text excerpt missed", r)
	}
	text := "## 结论\n"
	for i := 0; i < 25; i++ {
		text += "[来源](file" + string(rune('a'+i)) + ".txt) "
	}
	s := knowledgeConclusionEvidence(text, a.Graph.Nodes[0], "a", newKnowledgeConclusionReferenceIndex(a.Graph), false)
	if !s.Partial || len(s.References) != 16 {
		t.Fatal("per-quote reference limit failed", s)
	}
	x := newKnowledgeConclusionReferenceIndex(a.Graph)
	x.budget = 1
	s = knowledgeConclusionEvidence("[来源](basis.txt)", a.Graph.Nodes[0], "a", x, false)
	if !s.Partial || s.References[0].State != "comparison_budget" {
		t.Fatal("hash input budget failed", s)
	}
	b.Graph.Workspace = "other"
	out := compareKnowledgeTime(a, b).Conclusions
	if out.EvidenceState != "workspace_identity_unknown" || len(out.Evidence) != 0 {
		t.Fatal("foreign workspace evidence aligned", out)
	}
}

// ── knowledge_conclusion_markdown_test.go ──
func knowledgeReferenceFixture(t *testing.T) (*App, knowledgeTimeStore, string) {
	t.Helper()
	a := testApp(t)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	session, _ := conclusionAISession()
	a.mu.Lock()
	session.Runs[0].WorkspaceID = a.wsID()
	a.sessions[session.ID] = session
	a.mu.Unlock()
	for i, word := range []string{"甲", "乙"} {
		title := []string{"original", "revised"}[i]
		definition := "[ref]: basis.txt \"" + title + "\"\n"
		document := "# 报告\n## 结论\n采用方案甲，见[依据][ref]。\n\n## 附录\n\n" + definition
		for name, body := range map[string]string{"topic.md": document, "basis.txt": "保存的依据" + word} {
			if err := os.WriteFile(filepath.Join(a.workspace.Name(), name), []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
		}
		a.mu.Lock()
		session.Messages[1].Content = "## 结论\n采用方案甲，见[依据][ref]。\n\n## 附录\n" + strings.Repeat("这段上下文位于结论之外。\n", 300) + "\n" + definition
		a.mu.Unlock()
		g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
		if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
			t.Fatal(err)
		}
	}
	h, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
	if err != nil || len(h.Snapshots) != 2 {
		t.Fatal("reference fixture history", err, len(h.Snapshots))
	}
	// The history API must not borrow a present-day assistant's definitions.
	a.mu.Lock()
	delete(a.sessions, session.ID)
	a.mu.Unlock()
	return a, h, workspace
}

func TestKnowledgeConclusionMarkdownIndexedDiskHTTP(t *testing.T) {
	a, h, workspace := knowledgeReferenceFixture(t)
	for _, name := range []string{"topic.md", "basis.txt"} {
		if err := os.Remove(filepath.Join(a.workspace.Name(), name)); err != nil {
			t.Fatal(err)
		}
	}
	w := request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": h.Snapshots[0].ID, "after": h.Snapshots[1].ID})
	requireStatus(t, w, 200)
	var result knowledgeTimeComparison
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Conclusions.Changes) != 0 || len(result.Conclusions.Evidence) != 2 {
		t.Fatal("actual history did not retain independent AI/document references", w.Body.String())
	}
	kinds := map[string]bool{}
	for _, row := range result.Conclusions.Evidence {
		kinds[row.SourceKind] = true
		if !row.ReferencesChanged || !row.ContentChanged || row.Unknown || len(row.Before.References) != 1 || len(row.After.References) != 1 || row.Before.Context != "saved_source" {
			t.Fatal("actual reference difference incomplete", row)
		}
		old, next := row.Before.References[0], row.After.References[0]
		if old.Reference != "[依据][ref]" || old.Target != "basis.txt" || !strings.Contains(old.Definition, "original") || !strings.Contains(next.Definition, "revised") || old.DefinitionHash == next.DefinitionHash || old.ExcerptHash == next.ExcerptHash {
			t.Fatal("historical definition/original basis not retained", old, next)
		}
	}
	if !kinds["document"] || !kinds["assistant_conclusion"] || result.Before.AI != nil || result.After.AI != nil {
		t.Fatal("source attribution or metadata isolation lost")
	}
}

func markdownEvidence(t *testing.T, body string) knowledgeConclusionEvidenceSet {
	t.Helper()
	s := conclusionEvidenceSnapshot("Hmd", "saved basis")
	s.Graph.Nodes[0] = conclusionDocument(body)
	items, _ := knowledgeConclusionEvidenceItems(s)
	if len(items) != 1 {
		t.Fatalf("expected one quote, got %d", len(items))
	}
	return knowledgeItemEvidence(items[0], s, newKnowledgeConclusionReferenceIndex(s.Graph))
}

func TestKnowledgeConclusionMarkdownReferenceDefinitions(t *testing.T) {
	for _, tt := range []struct{ name, usage, definition string }{
		{"full", "[依据][ref]", "[REF]: basis.txt \"original\""},
		{"collapsed", "[ref][]", "[ref]: <basis.txt>"},
		{"shortcut", "[ref]", "[ref]: basis.txt"},
		{"image", "![ref][]", "[ref]: basis.txt"},
		{"multiline label", "[依据][Ref\n label]", "[ref label]: basis.txt"},
		{"unicode case fold", "[ẞ]", "[SS]: basis.txt"},
		{"escaped label", "[依据][a\\*b]", "[a\\*b]: basis.txt"},
		{"duplicate first wins", "[ref]", "[ref]: basis.txt\n[ref]: wrong.txt"},
		{"multiline destination title", "[依据][ref]", "[ref]:\n  basis.txt\n  \"title on\n  two lines\""},
		{"container definition", "[依据][ref]", "> [ref]: basis.txt"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			body := "## 结论\n采用方案，见" + tt.usage + "。\n\n## 后续\n\n" + tt.definition + "\n"
			set := markdownEvidence(t, body)
			if len(set.References) != 1 {
				t.Fatalf("reference missing: %+v", set)
			}
			r := set.References[0]
			if r.Kind != "markdown_reference" || r.Reference != tt.usage || r.Target != "basis.txt" || r.Node != "F0123456789ab" || r.DefinitionLine != 6+strings.Count(tt.usage, "\n") || r.SourceLine != 2 || len(r.DefinitionHash) != 64 || r.Definition == "" || set.Context != "saved_source" || set.SourceExcerptHash != hash([]byte(body)) {
				t.Fatalf("wrong reference provenance: %+v / %+v", r, set)
			}
		})
	}
	before := "[ref]: basis.txt\n\n## 结论\n[ref]"
	if set := markdownEvidence(t, before); len(set.References) != 1 || set.References[0].DefinitionLine != 1 || set.References[0].SourceLine != 4 {
		t.Fatal(set)
	}
}

func TestKnowledgeConclusionMarkdownIndependentDefinitionChanges(t *testing.T) {
	makeSnapshot := func(id, target, title, basis string) knowledgeTimeSnapshot {
		s := conclusionEvidenceSnapshot(id, basis)
		s.Graph.Nodes[0] = conclusionDocument("## 结论\n见[依据][ref]。\n\n## 附录\n\n[ref]: " + target + " \"" + title + "\"\n")
		other := s.Graph.Nodes[1]
		other.ID = "F111111111111"
		other.Path = "other.txt"
		s.Graph.Nodes = append(s.Graph.Nodes, other)
		return s
	}
	a := makeSnapshot("a", "basis.txt", "one", "甲")
	for _, tt := range []struct {
		name, target, title, basis string
		references, content        bool
	}{
		{"target", "other.txt", "one", "甲", true, false},
		{"title", "basis.txt", "two", "甲", true, false},
		{"basis", "basis.txt", "one", "乙", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := makeSnapshot("b", tt.target, tt.title, tt.basis)
			out := compareKnowledgeTime(a, b).Conclusions
			if len(out.Changes) != 0 || len(out.Evidence) != 1 {
				t.Fatalf("unchanged quote lost independent evidence change: %+v", out)
			}
			r := out.Evidence[0]
			if r.ReferencesChanged != tt.references || r.ContentChanged != tt.content || r.Unknown {
				t.Fatal(r)
			}
		})
	}
	b := a
	b.Graph.Nodes = append([]knowledgeNode(nil), a.Graph.Nodes...)
	b.Graph.Nodes[0] = conclusionDocument("## 结论\n见[依据][ref]。\n\n## 附录\n\n\n\n[ref]: basis.txt \"one\"\n\n[unused]: missing.txt\n")
	if out := compareKnowledgeTime(a, b).Conclusions; len(out.Evidence) != 0 || len(out.Changes) != 0 {
		t.Fatal("moving/unused definition became basis change", out)
	}
}

func TestKnowledgeConclusionMarkdownSyntaxDoesNotInventUsage(t *testing.T) {
	for _, body := range []string{
		"## 结论\n仅文字。\n[unused]: basis.txt\n",   // cannot interrupt the paragraph
		"## 结论\n仅文字。\n\n[unused]: basis.txt\n", // real definition, unused
		"## 结论\n```md\n[ref]\n```\n\n## 附录\n\n[ref]: basis.txt\n",
		"## 结论\n`[ref]`，\\[ref]。\n\n## 附录\n\n[ref]: basis.txt\n",
		"## 结论\n<!-- [ref] -->\n\n## 附录\n\n[ref]: basis.txt\n",
	} {
		if set := markdownEvidence(t, body); len(set.References) != 0 {
			t.Fatalf("example/definition became used evidence: %+v", set)
		}
	}
	set := markdownEvidence(t, "## 结论\n[F0123456789ab]。\n")
	if len(set.References) != 1 || set.References[0].Kind != "node_id" {
		t.Fatal("explicit node reference lost", set)
	}
	set = markdownEvidence(t, "## 结论\n[ref]\n\n## 附录\n\n```md\n[ref]: basis.txt\n```\n")
	if len(set.References) != 0 {
		t.Fatal("code definition used", set)
	}
	set = knowledgeConclusionEvidence("[unused]: basis.txt", conclusionDocument(""), "H", newKnowledgeConclusionReferenceIndex(conclusionEvidenceSnapshot("a", "x").Graph), false)
	if len(set.References) != 0 {
		t.Fatal("legacy definition counted without a use", set)
	}
	set = markdownEvidence(t, "## 结论\n[ref]\n\n## 后续\n[未定义][missing]\n\n[ref]: basis.txt\n")
	if len(set.References) != 1 || set.Partial {
		t.Fatal("unrelated unresolved prose contaminated the selected quote", set)
	}
}

func TestKnowledgeConclusionMarkdownAIBodyAndLegacyIsolation(t *testing.T) {
	s, g := conclusionAISession()
	basis := conclusionEvidenceSnapshot("a", "甲").Graph.Nodes[1]
	g.Nodes = append(g.Nodes, basis)
	s.Messages[1].Content = "## 结论\n[依据][ref]\n\n## 附录\n" + strings.Repeat("历史上下文。\n", 1000) + "\n[ref]: basis.txt\n"
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	a := knowledgeTimeSnapshot{ID: "a", Graph: g, AI: ai}
	b := a
	b.ID = "b"
	b.Graph.Nodes = append([]knowledgeNode(nil), g.Nodes...)
	b.Graph.Nodes[1].Text = "乙"
	b.Graph.Nodes[1].Size = int64(len("乙"))
	out := compareKnowledgeTime(a, b).Conclusions
	if len(out.Changes) != 0 || len(out.Evidence) != 1 || !out.Evidence[0].ContentChanged || out.Evidence[0].Before.References[0].Target != "basis.txt" {
		t.Fatal("AI saved definition outside conclusion lost", out)
	}
	legacy := *ai
	legacy.Version = 1
	legacy.Records = append([]knowledgeAIConclusionRecord(nil), ai.Records...)
	legacy.Records[0].Body = nil
	a.AI = &legacy
	b.AI = &legacy
	a.Graph.Nodes[0].Text = "[ref]: basis.txt"
	b.Graph.Nodes[0].Text = "[ref]: basis.txt"
	out = compareKnowledgeTime(a, b).Conclusions
	if len(out.Evidence) != 1 || !out.Evidence[0].Unknown || len(out.Evidence[0].Before.References) != 0 || out.Evidence[0].Before.Context != "selected_excerpt_only" {
		t.Fatal("mixed session text backfilled legacy AI definition", out)
	}
}

func TestKnowledgeConclusionMarkdownManualSelectionContext(t *testing.T) {
	s, g := conclusionAISession()
	g.Nodes = append(g.Nodes, conclusionEvidenceSnapshot("a", "甲").Graph.Nodes[1])
	s.Messages[1].Content = "长行重复[依据][ref] 原话 [依据][ref]\r\n\r\n```md\r\n[依据][ref]\r\n```\r\n\r\n[ref]: basis.txt\r\n"
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	snapshot := knowledgeTimeSnapshot{ID: "Hmanual", Digest: strings.Repeat("a", 64), Graph: g, AI: ai}
	candidates, _ := knowledgeConclusionCandidates(snapshot, "S1")
	for _, c := range candidates {
		if !strings.HasPrefix(c.Quote.Key, "saved_assistant_body:") {
			continue
		}
		for _, tt := range []struct {
			start int
			want  int
		}{
			{strings.Index(c.Quote.Text, "[依据][ref]"), 1},
			{strings.Index(c.Quote.Text, " 原话 ") + len(" 原话 "), 1},
			{strings.LastIndex(c.Quote.Text, "[依据][ref]"), 0},
		} {
			prefix := c.Quote.Text[:tt.start]
			p := knowledgeConclusionPick{Snapshot: snapshot.ID, Node: c.Node, Candidate: c.Token, Start: len(utf16.Encode([]rune(prefix))), End: len(utf16.Encode([]rune(prefix + "[依据][ref]")))}
			m, err := knowledgeConclusionSelect(snapshot, p, "fixture")
			if err != nil {
				t.Fatal(err)
			}
			item := knowledgeSelectionEvidenceItem("manual", m)
			evidence := knowledgeItemEvidence(item, snapshot, newKnowledgeConclusionReferenceIndex(g))
			if len(evidence.References) != tt.want || evidence.Context != "saved_source" {
				t.Fatalf("manual offset/code context lost: %+v", evidence)
			}
		}
		return
	}
	t.Fatal("body candidate missing")
}

func TestKnowledgeConclusionMarkdownBudgetsAndUnknownAnchor(t *testing.T) {
	s := conclusionEvidenceSnapshot("H", "x")
	s.Graph.Nodes[0] = conclusionDocument("## 结论\n[ref]\n\n## 后续\n\n[ref]: basis.txt\n")
	items, _ := knowledgeConclusionEvidenceItems(s)
	x := newKnowledgeConclusionReferenceIndex(s.Graph)
	x.parseBudget = 0
	set := knowledgeItemEvidence(items[0], s, x)
	if set.Context != "source_parse_budget" || !set.Partial || len(set.References) != 0 {
		t.Fatal(set)
	}
	bad := items[0]
	bad.conclusion.Line = 99
	set = knowledgeItemEvidence(bad, s, newKnowledgeConclusionReferenceIndex(s.Graph))
	if set.Context != "source_anchor_unknown" || !set.Partial {
		t.Fatal(set)
	}
	x = newKnowledgeConclusionReferenceIndex(s.Graph)
	_ = knowledgeItemEvidence(items[0], s, x)
	remaining := x.parseBudget
	_ = knowledgeItemEvidence(items[0], s, x)
	if x.parseBudget != remaining || len(x.markdown) != 1 {
		t.Fatal("same source was parsed repeatedly")
	}
}

func TestKnowledgeConclusionMarkdownLegacySelectionDoesNotLoseCodeContext(t *testing.T) {
	s, g := conclusionAISession()
	g.Nodes = append(g.Nodes, conclusionEvidenceSnapshot("a", "甲").Graph.Nodes[1])
	s.Messages[1].Content = "历史答复原话\n\n```md\n[依据][ref]\n```\n\n[ref]: basis.txt\n"
	ai := captureKnowledgeAIConclusions(g, map[string]*Session{s.ID: s}, "scope")
	ai.Version = 1
	ai.Records[0].Body = nil
	snapshot := knowledgeTimeSnapshot{ID: "Hlegacy", Digest: strings.Repeat("a", 64), Graph: g, AI: ai}
	cs, _ := knowledgeConclusionCandidates(snapshot, "S1")
	for _, c := range cs {
		if c.Quote.Key != "unclassified_reply" {
			continue
		}
		start := strings.Index(c.Quote.Text, "[依据][ref]")
		prefix := c.Quote.Text[:start]
		p := knowledgeConclusionPick{Snapshot: snapshot.ID, Node: c.Node, Candidate: c.Token, Start: len(utf16.Encode([]rune(prefix))), End: len(utf16.Encode([]rune(prefix + "[依据][ref]")))}
		m, err := knowledgeConclusionSelect(snapshot, p, "fixture")
		if err != nil {
			t.Fatal(err)
		}
		set := knowledgeItemEvidence(knowledgeSelectionEvidenceItem("manual", m), snapshot, newKnowledgeConclusionReferenceIndex(g))
		if len(set.References) != 0 || set.Context != "selected_excerpt_only" || !set.Partial {
			t.Fatal("legacy code example became a citation", set)
		}
		return
	}
	t.Fatal("legacy candidate missing")
}

func TestKnowledgeConclusionMarkdownEmptyDestinationCannotBindLiteralUsageFile(t *testing.T) {
	s := conclusionEvidenceSnapshot("H", "甲")
	s.Graph.Nodes[0] = conclusionDocument("## 结论\n[r]\n\n## 附录\n\n[r]: <>\n")
	s.Graph.Nodes[1].Path = "[r]"
	items, _ := knowledgeConclusionEvidenceItems(s)
	set := knowledgeItemEvidence(items[0], s, newKnowledgeConclusionReferenceIndex(s.Graph))
	if len(set.References) != 1 || set.References[0].Node != "" || set.References[0].State == "saved_excerpt" || !set.Partial {
		t.Fatal("empty destination bound the literal usage as filename", set)
	}
}

func TestKnowledgeConclusionMarkdownDefinitionPreservesOriginalCRLF(t *testing.T) {
	definition := "[ref label]: basis.txt \"first\r\nsecond\""
	usage := "[依据][ref\r\n label]"
	set := markdownEvidence(t, "## 结论\r\n"+usage+"\r\n\r\n## 附录\r\n\r\n"+definition+"\r\n")
	if len(set.References) != 1 {
		t.Fatal(set)
	}
	r := set.References[0]
	if r.Reference != usage || r.Definition != definition || r.DefinitionHash != hash([]byte(definition)) || r.SourceLine != 2 || r.DefinitionLine != 7 {
		t.Fatal("definition/usage bytes were normalized instead of preserved", r)
	}
}

// ── knowledge_conclusion_topics_browser_test.go ──
// Opt-in browser host: only synthetic temporary App history is exposed, and
// only the three history routes are proxied. No live configuration or models.
func TestKnowledgeConclusionTopicsLiveBrowser(t *testing.T) {
	if os.Getenv("AIDE_TOPIC_BROWSER_FIXTURE") != "1" {
		t.Skip("opt-in local browser fixture")
	}
	if leanBuild {
		t.Skip("lean 构建不嵌入星图页与 starmap-*.js（见 assets_optional_lean.go）")
	}
	fixture := knowledgeTopicFixture
	if os.Getenv("AIDE_TOPIC_BODY_FIXTURE") == "1" {
		fixture = knowledgeBodyFixture
	}
	if os.Getenv("AIDE_TOPIC_REFERENCE_FIXTURE") == "1" {
		fixture = knowledgeReferenceFixture
	}
	if os.Getenv("AIDE_TOPIC_TEXT_FIXTURE") == "1" {
		fixture = knowledgeTextFixture
	}
	a, history, workspace := fixture(t)
	for _, name := range []string{"topic.md", "basis.txt"} {
		if err := os.Remove(filepath.Join(a.workspace.Name(), name)); err != nil {
			t.Fatal(err)
		}
	}
	// 星图页已移出核心 embed（见 assets_starmap.go），这里直接读仓库文件：
	// 该用例只做临时 App 的真实浏览器验收，不验证嵌入，两种构建都能跑。
	markup, err := os.ReadFile(filepath.Join("web", "starmap", "starmap.html"))
	if err != nil {
		t.Fatal(err)
	}
	source := string(markup)
	start := strings.Index(source, "<details id=\"knowledge-timeline\">")
	if start < 0 {
		t.Fatal("timeline markup not found")
	}
	end := strings.Index(source[start:], "<details class=\"logbook-diagnostics\">") + start
	if end < start {
		t.Fatal("timeline markup not found")
	}
	fragment := strings.Replace(source[start:end], "<details id=\"knowledge-timeline\">", "<details id=\"knowledge-timeline\" open>", 1)
	page := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><script src="/settings-init.js"></script><link rel="stylesheet" href="/themes/light/tokens.css"><link rel="stylesheet" href="/themes/dark/tokens.css"><link rel="stylesheet" href="/starmap.css"><title>人工主题 · 临时App验收</title><style>body{overflow:auto}#limits{position:static;max-width:900px;width:calc(100% - 32px);margin:16px auto;box-sizing:border-box}</style></head><body><details id="limits" open><summary>临时App真实API · 人工主题验收</summary><p>仅合成资料，不连接生产或真实模型。</p>` + fragment + `<button id="fixture-expire">模拟旧观察淘汰</button><button id="fixture-finish">结束临时验收</button></details><script src="/starmap-topics.js"></script><script src="/starmap-timeline.js"></script><script src="/fixture/client.js"></script></body></html>`
	client := fmt.Sprintf(`const request=async(path,options={})=>{const r=await fetch('/fixture/api'+path,{...options,headers:{'Content-Type':'application/json'}});const d=await r.json();if(!r.ok)throw Error(d.error||'读取失败');return d;};const timeline=window.AideKnowledgeTimeline.create({request});timeline.sync({workspace:%q,code:false,revision:'1'});document.getElementById('fixture-finish').onclick=()=>{document.getElementById('fixture-finish').textContent='临时验收已结束';fetch('/fixture/finish',{method:'POST'});};`, workspace)
	client += fmt.Sprintf(`document.getElementById('fixture-expire').onclick=async()=>{const r=await fetch('/fixture/expire',{method:'POST'});if(r.ok){document.getElementById('fixture-expire').disabled=true;timeline.sync({workspace:%q,code:false,revision:'2'});}};`, workspace)
	done := make(chan struct{})
	var once sync.Once
	mux := http.NewServeMux()
	handler := a.Handler()
	mux.HandleFunc("/fixture/api/", func(w http.ResponseWriter, r *http.Request) {
		tail := strings.TrimPrefix(r.URL.Path, "/fixture/api")
		allowed := r.Method == "GET" && (tail == "/timeline" || tail == "/timeline/topics") || r.Method == "POST" && tail == "/timeline/compare" || r.Method == "PUT" && tail == "/timeline/topics"
		if !allowed {
			http.NotFound(w, r)
			return
		}
		cp := r.Clone(r.Context())
		cp.URL.Path = "/api/knowledge-map" + tail
		cp.Header.Set("Authorization", "Bearer "+a.token)
		handler.ServeHTTP(w, cp)
	})
	mux.HandleFunc("POST /fixture/finish", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		once.Do(func() { close(done) })
	})
	mux.HandleFunc("POST /fixture/expire", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		file := knowledgeTimeFile(a.dataPath, workspace, false)
		h, e := loadKnowledgeTime(file, workspace, false, knowledgeTimeKey(a.token))
		if e != nil || h.Dropped > 0 {
			http.Error(w, "fixture already expired", 409)
			return
		}
		last := h.Snapshots[len(h.Snapshots)-1]
		g := last.Graph
		g.Nodes = append([]knowledgeNode(nil), g.Nodes...)
		g.Nodes[0].Modified = "fixture-third-observation"
		h, _, e = appendKnowledgeTimeAI(h, g, last.AI, time.Now())
		if e == nil {
			h.Snapshots = h.Snapshots[1:]
			h.Dropped++
			e = saveKnowledgeTime(file, h, knowledgeTimeKey(a.token))
		}
		if e != nil {
			http.Error(w, "fixture retention failed", 500)
			return
		}
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/fixture/client.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript")
		_, _ = w.Write([]byte(client))
	})
	static := map[string]string{"/settings-init.js": "web/settings-init.js", "/themes/light/tokens.css": "web/themes/light/tokens.css", "/themes/dark/tokens.css": "web/themes/dark/tokens.css", "/starmap.css": "web/starmap/starmap.css", "/starmap-topics.js": "web/starmap/starmap-topics.js", "/starmap-timeline.js": "web/starmap/starmap-timeline.js"}
	for route, name := range static {
		mux.HandleFunc(route, func(w http.ResponseWriter, r *http.Request) {
			b, e := assets.ReadFile(name)
			if e != nil {
				http.NotFound(w, r)
				return
			}
			if strings.HasSuffix(name, ".js") {
				w.Header().Set("Content-Type", "text/javascript")
			} else {
				w.Header().Set("Content-Type", "text/css")
			}
			_, _ = w.Write(b)
		})
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/fixture/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(page))
	})
	listener, err := net.Listen("tcp", ":18787")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	defer server.Close()
	go server.Serve(listener)
	t.Log("TOPIC_FIXTURE_READY http://127.0.0.1:18787/fixture/")
	select {
	case <-done:
	case <-time.After(8 * time.Minute):
		t.Fatal("browser fixture lease expired")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
	store, err := loadKnowledgeTopics(knowledgeTopicFile(a.dataPath, workspace, false), workspace, false, knowledgeTopicKey(a.token))
	if os.Getenv("AIDE_TOPIC_TEXT_FIXTURE") == "1" {
		if err != nil || len(store.Topics) != 1 || store.Revision != 1 || len(store.Topics[0].Members) != 2 {
			t.Fatal("text browser topic missing", err)
		}
		members := store.Topics[0].Members
		if members[0].Candidate.Quote.Text != "纯文本甲😀" || members[1].Candidate.Quote.Text != "纯文本乙😀" {
			t.Fatal("text browser selection mismatch")
		}
		out := compareKnowledgeTime(history.Snapshots[0], history.Snapshots[1]).Conclusions
		appendKnowledgeManualTopics(&out, history.Snapshots[0], history.Snapshots[1], store)
		if len(out.Changes) != 0 || len(out.Manual) != 1 || !out.Manual[0].TextChanged || len(out.Manual[0].Evidence) != 1 || out.Manual[0].Evidence[0].Before.Context != "source_not_markdown" {
			t.Fatal("text browser classification changed", out)
		}
		proof, _ := json.Marshal(map[string]any{"revision": store.Revision, "manual": out.Manual, "temporaryApp": true, "sourceFilesRemovedBeforeUI": true, "liveProvider": false})
		t.Log("TEXT_BROWSER_PROOF=" + string(proof))
		return
	}
	if os.Getenv("AIDE_TOPIC_REFERENCE_FIXTURE") == "1" {
		if err != nil || len(store.Topics) != 0 {
			t.Fatal("reference browser unexpectedly wrote topics", err)
		}
		current, e := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
		if e != nil || len(current.Snapshots) != 2 {
			t.Fatal("reference browser history", e)
		}
		out := compareKnowledgeTime(current.Snapshots[0], current.Snapshots[1]).Conclusions
		if len(out.Changes) != 0 || len(out.Evidence) != 2 {
			t.Fatal("reference browser evidence count")
		}
		for _, row := range out.Evidence {
			if !row.ReferencesChanged || !row.ContentChanged || row.Unknown {
				t.Fatal("reference browser difference incomplete")
			}
		}
		proof, _ := json.Marshal(map[string]any{"conclusions": out, "temporaryApp": true, "sourceFilesRemovedBeforeUI": true, "liveProvider": false})
		t.Log("REFERENCE_BROWSER_PROOF=" + string(proof))
		return
	}
	if os.Getenv("AIDE_TOPIC_BODY_FIXTURE") == "1" {
		if err != nil || len(store.Topics) != 1 || store.Revision != 2 || len(store.Topics[0].Members) != 2 {
			t.Fatal("body browser did not save whole chunk then exact tail", err, store.Revision)
		}
		members := store.Topics[0].Members
		if members[0].Candidate.Quote.Text != "历史尾段甲😀" || members[1].Candidate.Quote.Text != "历史尾段乙😀" {
			t.Fatal("body browser selections differ from exact tails")
		}
		current, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
		if err != nil || current.Version != 3 || current.Dropped != 0 || len(current.Snapshots) != 2 {
			t.Fatal("body browser history mismatch", err)
		}
		out := compareKnowledgeTime(current.Snapshots[0], current.Snapshots[1]).Conclusions
		appendKnowledgeManualTopics(&out, current.Snapshots[0], current.Snapshots[1], store)
		if len(out.Manual) != 1 || out.Manual[0].State != "selected_excerpts_compared" || !out.Manual[0].TextChanged || len(out.Changes) != 0 {
			t.Fatal("body browser comparison mismatch")
		}
		proof, _ := json.Marshal(map[string]any{"revision": store.Revision, "topics": store.Topics, "manual": out.Manual, "liveProvider": false, "temporaryApp": true, "sourceFilesRemovedBeforeUI": true, "historyFormat": current.Version})
		t.Log("BODY_BROWSER_PROOF=" + string(proof))
		return
	}
	if err != nil || len(store.Topics) < 2 || store.Revision < 4 {
		t.Fatal("browser did not complete two topics plus disable/reactivate", err, store.Revision)
	}
	current, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
	if err != nil || current.Dropped != 1 {
		t.Fatal("browser did not exercise retention fixture", err)
	}
	out := compareKnowledgeTime(current.Snapshots[0], current.Snapshots[1]).Conclusions
	appendKnowledgeManualTopics(&out, current.Snapshots[0], current.Snapshots[1], store)
	if len(out.Manual) != 2 {
		t.Fatal("expected both active browser topics", out.Manual)
	}
	for _, r := range out.Manual {
		if r.State != "not_aligned_for_pair" || r.TextChanged {
			t.Fatal("expired observation compared as fact", r)
		}
	}
	proof, _ := json.Marshal(map[string]any{"revision": store.Revision, "topics": store.Topics, "expiredViews": knowledgeTopicsView(store, current, current.Snapshots[0].ID, current.Snapshots[1].ID), "manual": out.Manual, "liveProvider": false, "temporaryApp": true, "sourceFilesRemovedBeforeUI": true, "initialSnapshots": []string{history.Snapshots[0].ID, history.Snapshots[1].ID}})
	t.Log("TOPIC_BROWSER_PROOF=" + string(proof))
}

// ── knowledge_conclusion_topics_test.go ──
func knowledgeTopicFixture(t *testing.T) (*App, knowledgeTimeStore, string) {
	t.Helper()
	a := testApp(t)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	session, _ := conclusionAISession()
	a.mu.Lock()
	session.Runs[0].WorkspaceID = a.wsID()
	session.Messages[1].Content = "答复甲😀，这是没有结论标题的原话。"
	a.sessions[session.ID] = session
	a.mu.Unlock()
	for i, text := range []string{"# 报告\n## 结论\n原话甲😀，[依据](basis.txt)。", "# 报告\n## 最终结论\n原话乙😀，[依据](basis.txt)。"} {
		if i == 1 {
			a.mu.Lock()
			r := &Task{ID: "r2", Prompt: "另一个实际问题", WorkspaceID: a.wsID(), Status: "completed", Model: "fixture-model"}
			session.Runs = append(session.Runs, r)
			session.Messages = append(session.Messages, Message{Role: "user", SourceRunID: r.ID, Content: r.Prompt}, Message{Role: "assistant", SourceRunID: r.ID, Content: "答复乙😀，这是另一问题的无标题原话。"})
			a.mu.Unlock()
		}
		if err := os.WriteFile(filepath.Join(a.workspace.Name(), "topic.md"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(a.workspace.Name(), "basis.txt"), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		g := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
		if err := a.recordKnowledgeTime(g, false, epoch); err != nil {
			t.Fatal(err)
		}
	}
	history, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
	if err != nil || len(history.Snapshots) != 2 {
		t.Fatal(err, len(history.Snapshots))
	}
	return a, history, workspace
}
func knowledgeTopicPick(t *testing.T, s knowledgeTimeSnapshot, kind string) knowledgeConclusionPick {
	t.Helper()
	candidates, _ := knowledgeConclusionCandidates(s, "")
	for _, c := range candidates {
		if c.SourceKind == kind && (c.Path == "topic.md" || c.Session != "") {
			return knowledgeConclusionPick{Snapshot: s.ID, Node: c.Node, Candidate: c.Token, End: len(utf16.Encode([]rune(c.Quote.Text)))}
		}
	}
	t.Fatal("candidate missing", candidates)
	return knowledgeConclusionPick{}
}
func TestKnowledgeConclusionSelectionUTF16AndRetitles(t *testing.T) {
	for _, x := range []struct {
		start, end int
		want       string
		ok         bool
	}{{0, 1, "甲", true}, {1, 3, "😀", true}, {3, 4, "乙", true}, {1, 2, "", false}, {2, 3, "", false}, {0, 5, "", false}, {-1, 1, "", false}} {
		got, ok := knowledgeConclusionUTF16("甲😀乙", x.start, x.end)
		if got != x.want || ok != x.ok {
			t.Fatal(x, got, ok)
		}
	}
	a, h, workspace := knowledgeTopicFixture(t)
	before, after := h.Snapshots[0], h.Snapshots[1]
	bp, ap := knowledgeTopicPick(t, before, "document"), knowledgeTopicPick(t, after, "document")
	bm, err := knowledgeConclusionSelect(before, bp, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	am, err := knowledgeConclusionSelect(after, ap, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	store := knowledgeConclusionTopics{Version: 1, Workspace: workspace, Topics: []knowledgeConclusionTopic{{ID: strings.Repeat("a", 32), Label: "同一主题", Members: []knowledgeConclusionSelection{bm, am}}}}
	out := compareKnowledgeTime(before, after).Conclusions
	appendKnowledgeManualTopics(&out, before, after, store)
	if len(out.Manual) != 1 || !out.Manual[0].TextChanged || !out.Manual[0].HeadingChanged || out.Manual[0].Alignment != "explicit_user" || len(out.Manual[0].Evidence) != 1 || !out.Manual[0].Evidence[0].ContentChanged {
		t.Fatalf("manual retitle alignment missing: %+v", out.Manual)
	}
	for _, c := range out.Changes {
		if c.Change.Kind == "changed" {
			t.Fatal("automatic heading inference changed", c)
		}
	}
	if a == nil {
		t.Fatal("nil fixture")
	}
	bad := bp
	bad.Candidate = strings.Repeat("0", 64)
	if _, err := knowledgeConclusionSelect(before, bad, "fixture"); err == nil {
		t.Fatal("forged candidate accepted")
	}
	if _, err := knowledgeConclusionSelect(before, bp, "fixture", true); err == nil {
		t.Fatal("candidate token crossed code view despite identical snapshot")
	}
	changed := before
	changed.Graph.Nodes = append([]knowledgeNode(nil), before.Graph.Nodes...)
	for i := range changed.Graph.Nodes {
		if changed.Graph.Nodes[i].ID == bp.Node {
			changed.Graph.Nodes[i].Text += "后续"
		}
	}
	if knowledgeTopicSelectionCurrent(changed, bm) {
		t.Fatal("changed source anchor accepted")
	}
}
func TestKnowledgeConclusionTopicsHTTPPersistenceAndConflicts(t *testing.T) {
	a, h, workspace := knowledgeTopicFixture(t)
	bp, ap := knowledgeTopicPick(t, h.Snapshots[0], "document"), knowledgeTopicPick(t, h.Snapshots[1], "document")
	query := "/api/knowledge-map/timeline/topics?workspace=" + workspace
	get := query + "&before=" + bp.Snapshot + "&after=" + ap.Snapshot
	w := request(a, "GET", get, nil)
	requireStatus(t, w, 200)
	requireStatus(t, request(a, "HEAD", get, nil), 200)
	body := map[string]any{"expected": 0, "action": "upsert", "label": "手动方案主题", "before": bp, "after": ap}
	w = request(a, "PUT", query, body)
	requireStatus(t, w, 200)
	file := knowledgeTopicFile(a.dataPath, workspace, false)
	raw, err := os.ReadFile(file)
	if err != nil || bytes.Contains(raw, []byte("手动方案")) || bytes.Contains(raw, []byte("原话")) {
		t.Fatal("plaintext topic storage", err)
	}
	info, err := os.Stat(file)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("topic permissions", err)
	}
	loaded, err := loadKnowledgeTopics(file, workspace, false, knowledgeTopicKey(a.token))
	if err != nil || loaded.Revision != 1 || len(loaded.Topics) != 1 {
		t.Fatal(err, loaded)
	}
	if _, err := loadKnowledgeTopics(file, workspace, true, knowledgeTopicKey(a.token)); err == nil {
		t.Fatal("view identity mismatch accepted")
	}
	if _, err := loadKnowledgeTopics(file, workspace, false, knowledgeTopicKey("wrong")); err == nil {
		t.Fatal("wrong key accepted")
	}
	requireStatus(t, request(a, "PUT", query, body), 409)
	w = request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": bp.Snapshot, "after": ap.Snapshot})
	requireStatus(t, w, 200)
	var result knowledgeTimeComparison
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Conclusions.Manual) != 1 || !result.Conclusions.Manual[0].HeadingChanged || result.Conclusions.Manual[0].Before.Candidate.Quote.Text == result.Conclusions.Manual[0].After.Candidate.Quote.Text {
		t.Fatal(result.Conclusions.Manual)
	}
	requireStatus(t, request(a, "PUT", query+"&code=1", body), 404) // observations do not belong to the other view
	requireStatus(t, request(a, "GET", get+"&code=1", nil), 404)
	requireStatus(t, request(a, "PUT", "/api/knowledge-map/timeline/topics?workspace=foreign", body), 409)
	unauth := httptest.NewRecorder()
	a.Handler().ServeHTTP(unauth, httptest.NewRequest("GET", get, nil))
	requireStatus(t, unauth, 401)
	// Exactly one of two same-revision writers wins; the loser preserves the file.
	body["expected"] = 1
	body["id"] = loaded.Topics[0].ID
	var wg sync.WaitGroup
	codes := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); codes <- request(a, "PUT", query, body).Code }()
	}
	wg.Wait()
	close(codes)
	seen := map[int]int{}
	for code := range codes {
		seen[code]++
	}
	if seen[200] != 1 || seen[409] != 1 {
		t.Fatal(seen)
	}
	// Disable retains the captured original and allows a later explicit reactivation.
	w = request(a, "PUT", query, map[string]any{"expected": 2, "action": "disable", "id": loaded.Topics[0].ID})
	requireStatus(t, w, 200)
	current, err := loadKnowledgeTopics(file, workspace, false, knowledgeTopicKey(a.token))
	if err != nil || !current.Topics[0].Disabled || len(current.Topics[0].Members) != 2 {
		t.Fatal(err, current)
	}
	out := compareKnowledgeTime(h.Snapshots[0], h.Snapshots[1]).Conclusions
	appendKnowledgeManualTopics(&out, h.Snapshots[0], h.Snapshots[1], current)
	if len(out.Manual) != 0 {
		t.Fatal("disabled topic still compared", out.Manual)
	}
	// Corruption does not erase notes or block ordinary node/quote comparison.
	if err := os.WriteFile(file, []byte("broken encrypted record"), 0600); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "GET", get, nil), 500)
	w = request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": bp.Snapshot, "after": ap.Snapshot})
	requireStatus(t, w, 200)
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.Conclusions.ManualState != "unavailable" {
		t.Fatal(err, result.Conclusions.ManualState)
	}
	before, _ := os.ReadFile(file)
	requireStatus(t, request(a, "PUT", query, body), 500)
	after, _ := os.ReadFile(file)
	if !bytes.Equal(before, after) {
		t.Fatal("corrupt notes overwritten")
	}
}
func TestKnowledgeConclusionTopicsLockCancelAndSymlinks(t *testing.T) {
	a, h, workspace := knowledgeTopicFixture(t)
	bp, ap := knowledgeTopicPick(t, h.Snapshots[0], "document"), knowledgeTopicPick(t, h.Snapshots[1], "document")
	query := "/api/knowledge-map/timeline/topics?workspace=" + workspace
	body := map[string]any{"expected": 0, "action": "upsert", "label": "主题", "before": bp, "after": ap}
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("PUT", query, bytes.NewReader(raw)).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer "+a.token)
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	requireStatus(t, w, 408)
	file := knowledgeTopicFile(a.dataPath, workspace, false)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("cancelled write created notes")
	}
	a.mu.Lock()
	a.settings.UserPasswordHash = "configured"
	a.mu.Unlock()
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "PUT", query, body), 423)
	a.mu.Lock()
	a.settings.UserPasswordHash = ""
	a.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "protected")
	if err := os.WriteFile(target, []byte("unchanged"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, file); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "PUT", query, body), 500)
	protected, _ := os.ReadFile(target)
	if string(protected) != "unchanged" {
		t.Fatal("symlink target changed")
	}
}

func TestKnowledgeConclusionTopicsSelectedReplyExpiryAndCapacity(t *testing.T) {
	a, h, workspace := knowledgeTopicFixture(t)
	find := func(s knowledgeTimeSnapshot, run string) knowledgeConclusionPick {
		candidates, _ := knowledgeConclusionCandidates(s, "")
		for _, c := range candidates {
			if c.SourceKind == "assistant_reply" && c.AI.Run == run {
				return knowledgeConclusionPick{Snapshot: s.ID, Node: c.Node, Candidate: c.Token, End: 5}
			}
		}
		t.Fatal("unheaded reply missing")
		return knowledgeConclusionPick{}
	}
	bp, ap := find(h.Snapshots[0], "r1"), find(h.Snapshots[1], "r2")
	query := "/api/knowledge-map/timeline/topics?workspace=" + workspace
	requireStatus(t, request(a, "PUT", query, map[string]any{"expected": 0, "action": "upsert", "label": "无标题主题", "before": bp, "after": ap}), 200)
	file := knowledgeTopicFile(a.dataPath, workspace, false)
	store, err := loadKnowledgeTopics(file, workspace, false, knowledgeTopicKey(a.token))
	if err != nil {
		t.Fatal(err)
	}
	before, after := store.Topics[0].Members[0], store.Topics[0].Members[1]
	if before.Candidate.Quote.Text != "答复甲😀" || after.Candidate.Quote.Text != "答复乙😀" || before.Candidate.AI.QuestionHash == after.Candidate.AI.QuestionHash {
		t.Fatal("selected reply/original question mismatch", store)
	}
	out := compareKnowledgeTime(h.Snapshots[0], h.Snapshots[1]).Conclusions
	appendKnowledgeManualTopics(&out, h.Snapshots[0], h.Snapshots[1], store)
	if len(out.Manual) != 1 || !out.Manual[0].TextChanged || !out.Manual[0].SourceChanged || out.Manual[0].Before.Candidate.SourceKind != "assistant_reply" {
		t.Fatal(out.Manual)
	}
	for _, c := range out.Changes {
		if c.Change.Kind == "reply_changed" {
			t.Fatal("different questions were automatically aligned", c)
		}
	}
	// Retention removes the source observation, never the operator's selected quote.
	g := h.Snapshots[1].Graph
	g.Nodes = append([]knowledgeNode(nil), g.Nodes...)
	g.Nodes[0].Modified = "third-observation"
	updated, _, err := appendKnowledgeTimeAI(h, g, h.Snapshots[1].AI, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	updated.Snapshots = updated.Snapshots[1:]
	updated.Dropped++
	if err := saveKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), updated, knowledgeTimeKey(a.token)); err != nil {
		t.Fatal(err)
	}
	w := request(a, "GET", query+"&before="+updated.Snapshots[0].ID+"&after="+updated.Snapshots[1].ID, nil)
	requireStatus(t, w, 200)
	var view struct {
		Topics []knowledgeTopicView `json:"topics"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Topics) != 1 || view.Topics[0].ExpiredMembers != 1 || len(view.Topics[0].Archived) != 1 || view.Topics[0].Archived[0].Candidate.Quote.Text != "答复甲😀" {
		t.Fatal(view)
	}
	out = compareKnowledgeTime(updated.Snapshots[0], updated.Snapshots[1]).Conclusions
	appendKnowledgeManualTopics(&out, updated.Snapshots[0], updated.Snapshots[1], store)
	if len(out.Manual) != 1 || out.Manual[0].State != "not_aligned_for_pair" || out.Manual[0].TextChanged {
		t.Fatal("expired observation inferred a retraction", out.Manual)
	}
	// A failed capacity write cannot replace the prior encrypted notes.
	original, _ := os.ReadFile(file)
	large := store
	large.Topics = nil
	for i := 0; i < 32; i++ {
		topic := store.Topics[0]
		topic.ID = fmt.Sprintf("%032x", i+1)
		topic.Members = nil
		for j := 0; j < 32; j++ {
			m := before
			m.Pick.Snapshot = fmt.Sprintf("H%032x", j+1)
			m.Pick.Start = 0
			m.Pick.End = 4096
			m.Candidate.Quote.Text = strings.Repeat("x", 4096)
			m.Candidate.Quote.TextHash = hash([]byte(m.Candidate.Quote.Text))
			topic.Members = append(topic.Members, m)
		}
		large.Topics = append(large.Topics, topic)
	}
	if err := saveKnowledgeTopics(file, large, knowledgeTopicKey(a.token)); err == nil {
		t.Fatal("oversized notes accepted")
	}
	retained, _ := os.ReadFile(file)
	if !bytes.Equal(original, retained) {
		t.Fatal("capacity rejection changed prior notes")
	}
	if err := os.RemoveAll(filepath.Join(a.dataPath, "cache")); err != nil {
		t.Fatal(err)
	}
	retained, err = os.ReadFile(file)
	if err != nil || !bytes.Equal(original, retained) {
		t.Fatal("rebuildable cache cleanup removed operator notes", err)
	}
}

// ── knowledge_conclusions_test.go（原文件保留） ──
func TestKnowledgeConclusionComparisonWire(t *testing.T) {
	before := knowledgeTimeSnapshot{ID: "old", Graph: knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "F", Kind: "file", Root: "workspace", Path: "report.md", Text: "# 报告\n## 结论\n采用方案甲。\n"}}}}
	after := knowledgeTimeSnapshot{ID: "new", Graph: knowledgeGraph{Workspace: "w", Nodes: []knowledgeNode{{ID: "F", Kind: "file", Root: "workspace", Path: "report.md", Text: "# 报告\n## 结论\n采用方案乙。\n"}}}}
	b, err := json.Marshal(compareKnowledgeTime(before, after))
	if err != nil {
		t.Fatal(err)
	}
	var data map[string]json.RawMessage
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
	if _, ok := data["conclusions"]; !ok {
		t.Fatal("timeline only reports node changes; explicit conclusion changes are missing")
	}
}

func conclusionDocument(text string) knowledgeNode {
	return knowledgeNode{ID: "F", Kind: "file", Root: "workspace", Region: "workspace", Path: "report.md", Text: text, Size: int64(len(text)), ReadState: "ready"}
}

func TestKnowledgeConclusionExplicitCapture(t *testing.T) {
	text := "# 报告\n## 结论 ###\n采用方案甲。\n### 依据\n[来源](source.md)\n## 后续\n其他内容。\n"
	s := extractKnowledgeConclusions(text, true)
	if len(s.Items) != 1 || s.Partial {
		t.Fatalf("%+v", s)
	}
	c := s.Items[0]
	if c.Heading != "结论" || c.Line != 3 || c.EndLine != 5 || c.HeadingLine != 2 || c.Text != "采用方案甲。\n### 依据\n[来源](source.md)" || c.TextHash != hash([]byte(c.Text)) || c.SourceHash != hash([]byte(text)) || len(c.HeadingPath) != 2 {
		t.Fatalf("lost exact excerpt/provenance: %+v", c)
	}
	setext := extractKnowledgeConclusions("结论\n----\n中文结论。\n", true)
	if len(setext.Items) != 1 || setext.Items[0].Line != 3 || setext.Items[0].HeadingLine != 1 {
		t.Fatal(setext)
	}
	bom := extractKnowledgeConclusions("\uFEFF##\t结论\t###\r\n中文结论。\r\n", true)
	if len(bom.Items) != 1 || bom.Items[0].Text != "中文结论。" || bom.Items[0].Line != 2 {
		t.Fatalf("BOM/CRLF/tab source failed: %+v", bom)
	}
	for _, text := range []string{
		"```md\n## 结论\n伪结论\n```\n", "~~~\n## 结论\n~~~\n",
		"> ## 结论\n> 引用内容\n", "    ## 结论\n    代码内容\n",
		"<!--\n## 结论\n-->\n", "<script>\n## 结论\n</script>\n",
		"不是单行标题\n结论\n---\n正文", "##结论\n缺少空格\n", "## 尚无结论\n不属于明确结论标题\n",
	} {
		if got := extractKnowledgeConclusions(text, true); len(got.Items) != 0 {
			t.Fatalf("non-section became conclusion: %q %+v", text, got)
		}
	}
}

func TestKnowledgeConclusionChangesAreScoped(t *testing.T) {
	old := extractKnowledgeConclusions("前言甲\n\n## 结论\n采用方案甲。\n", true)
	unchanged := extractKnowledgeConclusions("前言乙\n\n\n## 结论\n采用方案甲。\n", true)
	if changes := compareKnowledgeConclusionSets(&old, &unchanged); len(changes) != 0 {
		t.Fatalf("position/outside text changed the conclusion: %+v", changes)
	}
	next := extractKnowledgeConclusions("## 结论\n采用方案乙。\n", true)
	changes := compareKnowledgeConclusionSets(&old, &next)
	if len(changes) != 1 || changes[0].Kind != "changed" || changes[0].Before.Text != "采用方案甲。" || changes[0].After.Text != "采用方案乙。" {
		t.Fatal(changes)
	}
	partial := extractKnowledgeConclusions("前言仍在，结论未覆盖。", false)
	if got := compareKnowledgeConclusionSets(&old, &partial); len(got) != 1 || got[0].Kind != "unknown" {
		t.Fatalf("partial capture inferred retraction: %+v", got)
	}
	if got := compareKnowledgeConclusionSets(nil, &next); len(got) != 1 || got[0].Kind != "observed" {
		t.Fatalf("legacy missing capture inferred new claim: %+v", got)
	}
	commented := extractKnowledgeConclusions("## 结论 <!--注释-->\n采用方案甲。", true)
	if got := compareKnowledgeConclusionSets(&old, &commented); len(got) != 1 || got[0].Kind != "unknown" {
		t.Fatalf("unsupported heading format became a retraction: %+v", got)
	}
	plain := extractKnowledgeConclusions("没有结论段。", true)
	if got := compareKnowledgeConclusionSets(&plain, &partial); len(got) != 0 {
		t.Fatal(got)
	}
	duplicate := extractKnowledgeConclusions("## 结论\n甲\n## 结论\n乙\n", true)
	if len(duplicate.Items) != 2 || !duplicate.Items[0].Ambiguous || !duplicate.Items[1].Ambiguous {
		t.Fatal(duplicate)
	}
	for _, change := range compareKnowledgeConclusionSets(&duplicate, &next) {
		if change.Kind == "changed" || change.Kind == "removed" {
			t.Fatal("duplicate topics were aligned", change)
		}
	}
}

func TestKnowledgeConclusionBounds(t *testing.T) {
	s := extractKnowledgeConclusions("## 结论\n"+strings.Repeat("中文", 5000), true)
	if len(s.Items) != 1 || !s.Items[0].Partial || len(s.Items[0].Text) > knowledgeConclusionTextBytes || !utf8.ValidString(s.Items[0].Text) {
		t.Fatal("quote budget invalid", s)
	}
	s = extractKnowledgeConclusions(strings.Repeat("x", knowledgeConclusionScanBytes)+"\n## 结论\n不可见", true)
	if !s.Partial || len(s.Items) != 0 {
		t.Fatal("read beyond scan budget", s)
	}
	s = extractKnowledgeConclusions(strings.Repeat("## 结论\n文字\n", 20), true)
	if len(s.Items) != knowledgeConclusionItems || !s.Partial {
		t.Fatal("item budget invalid", s)
	}
	s = extractKnowledgeConclusions("## 结论\n"+string([]byte{255}), true)
	if !s.Partial || len(s.Items) != 0 {
		t.Fatal("invalid UTF8 quoted", s)
	}
}

func TestKnowledgeConclusionHistoricalAPI(t *testing.T) {
	a := testApp(t)
	workspace, _ := a.knowledgeUpdatesWorkspace()
	store := knowledgeTimeStore{Version: 1, Workspace: workspace, Snapshots: []knowledgeTimeSnapshot{}}
	for i, text := range []string{"## 结论\n采用方案甲。\n", "## 结论\n采用方案乙。\n"} {
		var err error
		store, _, err = appendKnowledgeTime(store, knowledgeGraph{Workspace: workspace, Nodes: []knowledgeNode{conclusionDocument(text)}}, time.Unix(int64(i+1), 0))
		if err != nil {
			t.Fatal(err)
		}
	}
	file := knowledgeTimeFile(a.dataPath, workspace, false)
	if err := saveKnowledgeTime(file, store, knowledgeTimeKey(a.token)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(raw), "采用方案") {
		t.Fatal("conclusion plaintext on disk", err)
	}
	loaded, err := loadKnowledgeTime(file, workspace, false, knowledgeTimeKey(a.token))
	if err != nil {
		t.Fatal(err)
	}
	w := request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": loaded.Snapshots[0].ID, "after": loaded.Snapshots[1].ID})
	requireStatus(t, w, 200)
	var result knowledgeTimeComparison
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Conclusions.Changes) != 1 || result.Conclusions.Changes[0].Change.Kind != "changed" || result.Conclusions.AIState != "not_captured" || result.Conclusions.EvidenceState != "saved_snapshot_explicit_references" {
		t.Fatalf("document phase missing/overclaimed: %+v", result.Conclusions)
	}
	requireStatus(t, request(a, "POST", "/api/knowledge-map/timeline/compare?workspace=other", map[string]string{"before": loaded.Snapshots[0].ID, "after": loaded.Snapshots[1].ID}), 409)
	a.mu.Lock()
	a.settings.UserPasswordHash = "configured"
	a.mu.Unlock()
	if _, err := a.writeLockState(true); err != nil {
		t.Fatal(err)
	}
	requireStatus(t, request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": loaded.Snapshots[0].ID, "after": loaded.Snapshots[1].ID}), 423)
}

func TestKnowledgeConclusionSourceIdentity(t *testing.T) {
	old := conclusionDocument("## 结论\n甲\n")
	next := conclusionDocument("## 结论\n乙\n")
	next.Root = "context"
	result := compareKnowledgeConclusions(knowledgeGraph{Nodes: []knowledgeNode{old}}, knowledgeGraph{Nodes: []knowledgeNode{next}})
	if len(result.Changes) != 1 || result.Changes[0].Change.Kind != "unknown" || result.Changes[0].Change.Reason != "source_identity_ambiguous" {
		t.Fatal(result)
	}
	next.Root = old.Root
	result = compareKnowledgeConclusions(knowledgeGraph{Nodes: []knowledgeNode{old}}, knowledgeGraph{Nodes: []knowledgeNode{next}, Sources: []knowledgeSource{{ID: "workspace", Region: "workspace", State: "unavailable"}}})
	if len(result.Changes) != 1 || result.Changes[0].Change.Kind != "unknown" {
		t.Fatalf("unavailable source claimed a new conclusion: %+v", result)
	}
}

func TestKnowledgeConclusionActualIndexHistory(t *testing.T) {
	a := testApp(t)
	workspace, epoch := a.knowledgeUpdatesWorkspace()
	file := filepath.Join(a.workPath, "report.md")
	for _, text := range []string{"# 报告\n## 结论\n采用方案甲。\n", "# 报告\n## 结论\n采用方案乙。\n"} {
		if err := os.WriteFile(file, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		graph := a.knowledgeSnapshotModeCached(context.Background(), false, nil)
		if err := a.recordKnowledgeTime(graph, false, epoch); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	store, err := loadKnowledgeTime(knowledgeTimeFile(a.dataPath, workspace, false), workspace, false, knowledgeTimeKey(a.token))
	if err != nil {
		t.Fatal(err)
	}
	if len(store.Snapshots) != 2 {
		t.Fatalf("unexpected history observations %d", len(store.Snapshots))
	}
	w := request(a, "POST", "/api/knowledge-map/timeline/compare?workspace="+workspace, map[string]string{"before": store.Snapshots[0].ID, "after": store.Snapshots[1].ID})
	requireStatus(t, w, 200)
	var result knowledgeTimeComparison
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, change := range result.Conclusions.Changes {
		if change.Path == "report.md" {
			found = true
			if change.Change.Kind != "changed" || change.Change.Before.Text != "采用方案甲。" || change.Change.After.Text != "采用方案乙。" || change.Change.Before.Line != 3 || change.Change.After.Line != 3 {
				t.Fatalf("actual saved source provenance lost: %+v", change)
			}
		}
	}
	if !found {
		t.Fatalf("actual index/history/API missed conclusion: %+v", result.Conclusions)
	}
}

func TestKnowledgeConclusionNoMixedSessionAttribution(t *testing.T) {
	before := knowledgeGraph{Nodes: []knowledgeNode{{ID: "S", Kind: "session", Text: "## 结论\n用户文字或混合摘要"}}}
	after := knowledgeGraph{Nodes: []knowledgeNode{{ID: "S", Kind: "session", Text: "## 结论\n工具文字或混合摘要"}}}
	if got := compareKnowledgeConclusions(before, after); len(got.Changes) != 0 || got.AIState != "not_captured" {
		t.Fatalf("mixed text became AI conclusion: %+v", got)
	}
}
