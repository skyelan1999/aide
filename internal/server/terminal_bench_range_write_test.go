package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestBenchWriteAfterCompleteSegmentedRead(t *testing.T) {
	for _, tc := range []struct {
		name          string
		offsets       []int64
		changeVersion bool
		wantOK        bool
	}{
		{"complete", []int64{0, 4, 8}, false, true},
		{"gap", []int64{0, 8}, false, false},
		{"changed", []int64{0, 4, 8}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := testApp(t)
			task := &Task{ID: "trial-run", Status: "running", TerminalBenchBridgeRequired: true}
			session := &Session{ID: "trial-session", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
			a.sessions[session.ID] = session
			a.benchBridges = make(map[string]terminalBenchBridge)
			const content = "abcdefghij"
			var changed atomic.Bool
			trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Op, Path              string
					ByteOffset, ByteLimit *int64
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Path != "/app/source.txt" {
					t.Error("invalid bridge request")
					http.Error(w, "invalid", http.StatusBadRequest)
					return
				}
				if req.ByteOffset == nil {
					jsonOut(w, http.StatusOK, benchFileSnapshot{Exists: true, Version: "full:v1", Content: content, Hash: approvalFingerprint(content)})
					return
				}
				start, end := *req.ByteOffset, *req.ByteOffset+*req.ByteLimit
				if end > int64(len(content)) {
					end = int64(len(content))
				}
				version := "range:v1"
				if changed.Load() {
					version = "range:v2"
				}
				part := content[start:end]
				jsonOut(w, http.StatusOK, benchFileSnapshot{Exists: true, Version: version, Content: part, Hash: approvalFingerprint(part),
					FileSize: int64(len(content)), RangeKind: "bytes", NextByteOffset: end, More: end < int64(len(content))})
			}))
			defer trial.Close()
			a.benchBridges[session.ID] = terminalBenchBridge{SessionID: session.ID, URL: trial.URL, Token: "fixture"}
			for _, offset := range tc.offsets {
				args := map[string]any{"path": "/app/source.txt", "byteOffset": offset, "byteLimit": int64(4)}
				result, err := a.terminalBenchFile(context.Background(), task, "read_file", args)
				if err != nil {
					t.Fatal(err)
				}
				task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(args), Result: result})
			}
			changed.Store(tc.changeVersion)
			result, err := a.terminalBenchFile(context.Background(), task, "write_file", map[string]any{"path": "/app/source.txt", "content": content})
			if tc.wantOK && (err != nil || !strings.HasPrefix(result, "Harbor file unchanged:")) {
				t.Fatalf("complete segmented read was rejected: %q %v", result, err)
			}
			if !tc.wantOK && err == nil {
				t.Fatalf("incomplete or changed read accepted: %q", result)
			}
		})
	}
}

func TestBenchCompleteLineRangeCoverage(t *testing.T) {
	const p, version = "/app/source.txt", "range:v1"
	const content = "α\nβ\nγ"
	full := benchFileSnapshot{Exists: true, Version: "full:v1", Content: content, Hash: approvalFingerprint(content)}
	lines := []string{"α\n", "β\n", "γ"}
	for _, tc := range []struct {
		name       string
		offsets    []int
		alter, sub bool
		want       bool
	}{
		{"complete", []int{0, 1, 2}, false, false, true},
		{"overlap", []int{0, 1, 1, 2}, false, false, true},
		{"gap", []int{0, 2}, false, false, false},
		{"changed receipt", []int{0, 1, 2}, true, false, false},
		{"subagent receipt", []int{0, 1, 2}, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var uses []ToolUse
			for _, offset := range tc.offsets {
				part := lines[offset]
				result := fmt.Sprintf("Harbor file %s rangeSHA256=%s snapshotID=%s range=lines size=%d nextOffset=%d more=%t\n%s",
					p, approvalFingerprint(part), approvalFingerprint(version), len(content), offset+1, offset+1 < len(lines), part)
				use := ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": p, "offset": offset, "limit": 1}), Result: result}
				if tc.alter && offset == 1 {
					use.Result = strings.Replace(use.Result, part, "x\n", 1)
				}
				if tc.sub {
					use.Who = "sub"
				}
				uses = append(uses, use)
			}
			_, got := terminalBenchCompleteRangeRead(uses, p, version, full)
			if got != tc.want {
				t.Fatalf("coverage = %t, want %t", got, tc.want)
			}
		})
	}
}
