package server

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func projectStreamSample(n int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"format":"professional-project","schemaVersion":3,"header":{"projectId":"p","name":"Project"},"records":[
{"collection":"PPv3Fields","key":"0","value":{"name":"projectId","collection":null}},
{"collection":"PPv3Values","key":"0","value":"p"},
{"collection":"PPv3Fields","key":"1","value":{"name":"tasks","collection":"tasks"}}`)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, ",\n"+`{"collection":"tasks","key":"%d","value":{"notes":"%s"}}`, i, strings.Repeat("a", 100000))
	}
	b.WriteString("\n]}\n")
	return b.Bytes()
}

func TestProjectStreamReferencesAndFormat(t *testing.T) {
	a := testApp(t)
	data := projectStreamSample(175)
	if !validProjectFile(data) || validProjectFile(data[:len(data)-3]) || validProjectFile(append(data, 'x')) {
		t.Fatal("incorrect v3 delivery validation")
	}
	name := "project.PP"
	if err := os.WriteFile(filepath.Join(a.workspace.Name(), name), data, 0600); err != nil {
		t.Fatal(err)
	}
	text, media, versions, err := a.attachmentContext([]Attachment{{Root: "workspace", Path: name}})
	if err != nil || len(text) > 1024 || len(media) != 0 || len(versions) != 0 || !strings.Contains(text, "pp_open") || !strings.Contains(text, name) || strings.Contains(text, "PPv3Fields") {
		t.Fatal(err, len(text), len(versions))
	}
	for _, bad := range []Attachment{{Root: "workspace", Path: "../x.pp"}, {Root: "workspace", Path: "missing.pp"}, {Root: "source", Source: "absent", Path: name}} {
		if _, _, _, err := a.attachmentContext([]Attachment{bad}); err == nil {
			t.Fatal("invalid attachment accepted")
		}
	}
}

func TestProjectStreamApproval(t *testing.T) {
	for _, mode := range []string{"commit", "conflict", "tamper", "symlink", "forged", "reject"} {
		t.Run(mode, func(t *testing.T) {
			a := testApp(t)
			_, task := documentProposalTask(a)
			name := "approval.pp"
			original := projectStreamSample(0)
			dest := filepath.Join(a.workspace.Name(), name)
			if err := os.WriteFile(dest, original, 0600); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			after := projectStreamSample(2)
			file := filepath.Join(dir, "output.pp")
			if mode == "symlink" {
				if err := os.Symlink(dest, file); err != nil {
					t.Fatal(err)
				}
			} else if err := os.WriteFile(file, after, 0600); err != nil {
				t.Fatal(err)
			}
			receipts := &pluginStageReceipts{}
			ctx := context.WithValue(context.Background(), pluginStageReceiptKey{}, receipts)
			areas := a.pluginSourceAreasLocked()
			var total int64
			if _, err := a.pluginSourceRequest(ctx, areas, dir, &total, map[string]bool{}, pluginSourceRequest{Operation: "stageFile", Source: "workspace", Path: name, Slot: "path"}); err != nil {
				t.Fatal(err)
			}
			p := map[string]any{"path": name, "type": "file", "content": "updated", "projectStream": map[string]any{"size": float64(len(after)), "sha256": hash(after)}}
			if mode == "forged" {
				if _, err := a.recordToolProposal(task, nil, p); err == nil {
					t.Fatal("JSON reference trusted")
				}
				return
			}
			err := a.bindProjectResult(ctx, dir, "pp_update", map[string]any{"proposal": p})
			if mode == "symlink" {
				if err == nil {
					t.Fatal("symlink accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = a.recordToolProposal(task, nil, p); err != nil {
				t.Fatal(err)
			}
			if b, err := os.ReadFile(dest); err != nil || !bytes.Equal(b, original) {
				t.Fatal("changed without approval")
			}
			b, _ := json.Marshal(task.Files)
			task.Files = nil
			if len(b) > 2048 || json.Unmarshal(b, &task.Files) != nil || !task.Files[0].validProjectProposal() {
				t.Fatal("proposal not portable", len(b))
			}
			blob := a.projectBlob(task.Files[0].Project.ID)
			if mode == "reject" {
				a.discardProjectProposals(task)
				if _, err = os.Stat(blob); !os.IsNotExist(err) {
					t.Fatal("discarded file retained")
				}
				return
			}
			expected, code := after, 200
			if mode == "conflict" {
				expected = []byte("other change")
				if err = os.WriteFile(dest, expected, 0600); err != nil {
					t.Fatal(err)
				}
				code = 409
			}
			if mode == "tamper" {
				after[1] = '?'
				if err = os.WriteFile(blob, after, 0600); err != nil {
					t.Fatal(err)
				}
				expected, code = original, 409
			}
			requireStatus(t, request(a, "POST", "/api/sessions/doc-owner/runs/doc-run/apply", nil), code)
			if b, err = os.ReadFile(dest); err != nil || !bytes.Equal(b, expected) {
				t.Fatal("wrong target data")
			}
			if code == 200 {
				if !task.Files[0].verifiedProject() {
					t.Fatal("missing verified digest")
				}
				if _, err = os.Stat(blob); !os.IsNotExist(err) {
					t.Fatal("committed blob retained")
				}
			}
		})
	}
}

func TestProjectStreamPP365(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, rev, next := strings.Repeat("d", 32), strings.Repeat("a", 32), strings.Repeat("b", 32)
	grant, token := "v1."+strings.Repeat("A", 124), strings.Repeat("c", 64)
	before, after := projectStreamSample(0), projectStreamSample(1)
	var writes, readbacks atomic.Int32
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" && r.Header.Get("Authorization") == "Bearer "+grant {
			json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Permission: "write", Name: "test.pp", Expires: time.Now().Unix() + 900})
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		switch {
		case (r.Method == "GET" || r.Method == "HEAD") && r.URL.Path == "/v1/documents/"+doc+"/download":
			v, data := rev, before
			if writes.Load() > 0 {
				v, data = next, after
				if r.Method == "GET" {
					readbacks.Add(1)
				}
			}
			servePP365Fixture(w, r, v, data, false)
		case r.Method == "PUT" && r.URL.Path == "/v1/documents/"+doc+"/stream":
			b, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("Expect") != "100-continue" || !bytes.Equal(b, after) || r.Header.Get("X-Content-SHA256") != hash(after) || r.Header.Get("If-Match") != `"`+rev+`"` || writes.Add(1) != 1 {
				t.Error("wrong content or precondition")
				w.WriteHeader(409)
				return
			}
			w.Header().Set("ETag", `"`+next+`"`)
			json.NewEncoder(w).Encode(map[string]string{"id": next})
		default:
			w.WriteHeader(405)
		}
	}))
	defer remote.Close()
	fingerprint := sha256.Sum256(remote.Certificate().Raw)
	link := remote.URL + "/share/" + doc + "#access=" + grant + "&cert=" + hex.EncodeToString(fingerprint[:])
	a := testApp(t)
	src := Source{ID: "pp-test", Type: "pp365", Enabled: true, RW: true}
	requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}}}), 200)
	a.mu.Lock()
	text, _, versions, attachmentErr := a.attachmentContextWithSources([]Attachment{{Root: "source", Source: src.ID, Path: "test.pp"}}, a.attachmentSourceLocked)
	a.mu.Unlock()
	if attachmentErr != nil || !strings.Contains(text, "source:pp-test") || len(versions) > 0 {
		t.Fatal("resuming a PP reference did not preserve source identity", attachmentErr)
	}
	s, task := documentProposalTask(a)
	s.ApprovalMode = sessionApprovalAssistedAuto
	task.Prompt = "Update the proposed nodes in test.pp"
	s.Messages[0].Content = task.Prompt
	dir := t.TempDir()
	receipts := &pluginStageReceipts{}
	ctx := context.WithValue(context.Background(), pluginStageReceiptKey{}, receipts)
	var total int64
	if _, err := a.pluginSourceRequest(ctx, a.pluginSourceAreasLocked(), dir, &total, map[string]bool{}, pluginSourceRequest{Operation: "stageFile", Source: "source:pp-test", Path: "test.pp", Slot: "path"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "output.pp"), after, 0600); err != nil {
		t.Fatal(err)
	}
	p := map[string]any{"source": "source:pp-test", "path": "test.pp", "type": "file", "content": "updated", "projectStream": map[string]any{"size": float64(len(after)), "sha256": hash(after)}}
	if err := a.bindProjectResult(ctx, dir, "pp_update", map[string]any{"proposal": p}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.recordToolProposal(task, nil, p); err != nil {
		t.Fatal(err)
	}
	var reviews atomic.Int32
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reviews.Add(1)
		w.WriteHeader(500)
	}))
	defer model.Close()
	a.settings.Model, a.settings.BaseURL = "test", model.URL
	if !preparePendingApproval(task, s) {
		t.Fatal("expected file review")
	}
	a.reviewPendingFiles(ctx, task)
	a.reviewPendingFiles(ctx, task)
	if reviews.Load() != 0 || writes.Load() != 0 || len(task.ApprovalReviews) != 1 || task.Status != "awaiting_approval" ||
		task.ApprovalState != "manual" || task.ApprovalDeadline != "" || task.Error != "" || ignoreFileSnapshot(s, task) == "" || len(a.humanApprovalEventsLocked()) != 1 {
		t.Fatalf("missing PP confirmation before write: %s %+v", task.Status, task.ApprovalReviews)
	}
	if r := task.ApprovalReviews[0]; r.Source != "system" || r.Status != "manual" || r.Recommendation != "manual" || !strings.Contains(r.Reason, "PP") {
		t.Fatalf("incorrect reviewer: %+v", r)
	}
	requireStatus(t, request(a, "POST", "/api/sessions/doc-owner/runs/doc-run/apply", nil), 200)
	if writes.Load() != 1 || readbacks.Load() == 0 || !task.Files[0].verifiedProject() {
		t.Fatal("missing verified remote write")
	}
}

func TestProjectStreamReplacementPreservesPendingNodes(t *testing.T) {
	a := testApp(t)
	_, task := documentProposalTask(a)
	stage := func(summary string) (string, error) {
		t.Helper()
		id := newID()
		path := a.projectBlob(id)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(summary), 0600); err != nil {
			t.Fatal(err)
		}
		p := map[string]any{"path": "test.pp", "content": summary}
		_, err := a.recordProjectProposal(task, p, &approvedProjectCandidate{output: projectOutput{
			ID: id, SHA256: hash([]byte(summary)), Size: int64(len(summary)),
		}}, nil)
		return path, err
	}
	const a1 = `{"field":"setMarkdown","scheme":"s1","node":"a","baseRevision":3}`
	const b1 = `{"field":"setMarkdown","scheme":"s1","node":"b","baseRevision":3}`
	first, err := stage(`{"changes":[` + a1 + `]}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, next := range []string{`{"changes":[` + b1 + `]}`, `{"changes":[{"field":"setMarkdown","scheme":"s2","node":"a"}]}`, "incomplete"} {
		discarded, err := stage(next)
		if err == nil || !strings.Contains(err.Error(), "designOperations") || len(task.Files) != 1 || a.projectBlob(task.Files[0].Project.ID) != first {
			t.Fatalf("unexpected replacement: %v %+v", err, task.Files)
		}
		if _, err := os.Stat(discarded); !os.IsNotExist(err) {
			t.Fatal("discarded candidate retained")
		}
		if _, err := os.Stat(first); err != nil {
			t.Fatal("original staging lost", err)
		}
	}
	combined, err := stage(`{"changes":[` + a1 + `,` + strings.Replace(b1, ":3", ":4", 1) + `]}`)
	if err != nil || len(task.Files) != 1 || a.projectBlob(task.Files[0].Project.ID) != combined || len(projectReviewChanges(task.Files[0])) != 2 {
		t.Fatalf("full candidate not retained: %v %+v", err, task.Files)
	}
	if _, err := os.Stat(first); !os.IsNotExist(err) {
		t.Fatal("superseded candidate retained")
	}
}

func TestProjectStreamLegacyDelivery(t *testing.T) {
	var legacy bytes.Buffer
	legacy.WriteString("{\"format\":\"professional-project\",\"schemaVersion\":1,\"name\":\"L\",\"projectId\":\"p\",\"tasks\":[{}")
	for i := 0; i < 100; i++ {
		fmt.Fprintf(&legacy, ",{\"notes\":%q}", strings.Repeat("x", 100000))
	}
	legacy.WriteString("]}")
	if !validProjectFile(legacy.Bytes()) {
		t.Fatal("large legacy JSON rejected")
	}
	var compressed bytes.Buffer
	z := zlib.NewWriter(&compressed)
	h := sha256.New()
	w := io.MultiWriter(z, h)
	w.Write([]byte("SQLite format 3\x00"))
	block := make([]byte, 1<<20)
	for i := 0; i < 33; i++ {
		w.Write(block)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(map[string]any{"schemaVersion": 2, "format": "professional-project", "storage": "sqlite-zlib-base64", "projectId": "p", "name": "L", "sha256": hex.EncodeToString(h.Sum(nil)), "database": base64.StdEncoding.EncodeToString(compressed.Bytes())})
	if !validProjectFile(data) || validProjectFile(append(data, 'x')) {
		t.Fatal("streamed SQLite validation failed")
	}
}

func TestProjectStreamPP365Errors(t *testing.T) {
	for _, tc := range []struct {
		status     int
		code, want string
	}{
		{405, "", "0.1.2"}, {404, "", "引用"}, {403, "", "权限"}, {413, "", "大小"},
		{400, "digest_mismatch", "传输中断"}, {400, "invalid_manifest", "摘要"},
		{500, "storage_error", "暂存"}, {502, "unknown", "HTTP 502"},
	} {
		body := fmt.Sprintf("{\"error\":%q,\"message\":\"secret\"}", tc.code)
		err := pp365StreamError(&http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(body))})
		if !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%d: %v", tc.status, err)
		}
	}
}
