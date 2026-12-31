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

// Offline trial and reviewer fixtures. Large files stay in the trial.
func TestTerminalBenchExactEdit(t *testing.T) {
	const path = "/app/window.txt"
	const old = "heading = 'blue'\nrows = 17\n"
	const version = "range:bound-v1"
	const reviewTokens = 20001
	left, right := strings.Repeat("a", 65536), strings.Repeat("b", 65536)
	hashBefore := approvalFingerprint(left + old + right)
	id := approvalFingerprint(version)
	for _, scenario := range []string{"small-context", "changed-context", "success", "delete", "line-read", "cross-path", "unsafe-path", "subagent", "read-only", "unread", "unseen-anchor", "mismatched-id", "missing-id", "short-id", "bad-short-id", "malformed-id", "short-id-stale", "empty-anchor", "ambiguous", "stale", "bad-link", "manual", "budget", "exact-budget", "changed-after-review", "bad-readback", "oversized", "whole-budget"} {
		t.Run(scenario, func(t *testing.T) {
			small := scenario == "small-context" || scenario == "changed-context"
			left, right, hashBefore := left, right, hashBefore
			if small {
				left = "title = 'example'\n" + strings.Repeat("a", 48)
				right = strings.Repeat("b", 48) + "\nrender()\n"
				hashBefore = approvalFingerprint(left + old + right)
			}
			next := "heading = '湖蓝'\nrows = 23\n"
			if scenario == "delete" {
				next = ""
			}
			hashAfter := approvalFingerprint(left + next + right)
			a := testApp(t)
			task := &Task{ID: "run", Prompt: "Change two display settings in /app/window.txt.", Status: "running", AutoReview: true, TerminalBenchBridgeRequired: true, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, AgentRoot: a.snapshotAgentRootLocked(), Model: "test", BenchMetrics: &terminalBenchMetrics{}}
			session := &Session{ID: "owner", ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
			a.sessions[session.ID] = session
			whole := scenario == "whole-budget"
			if scenario == "budget" || whole {
				task.TokenBudget = reviewTokens - 1
			}
			if scenario == "exact-budget" {
				task.TokenBudget = reviewTokens
			}
			var reviews, writes atomic.Int32
			trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Op, Path, Version, OldText, Content, ExpectedHash string
					ByteOffset                                        *int64
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != path {
					t.Error("invalid request")
					return
				}
				s := benchFileSnapshot{Exists: true, Regular: true, LinkCount: 1, PathGuard: "mount-id", Version: version, FileSize: int64(len(left + old + right))}
				if req.Op != "read" && (req.Version != version || req.OldText != old || req.Content != next) {
					t.Error("lost version or edit")
				}
				switch req.Op {
				case "read":
					s.Content, s.Hash = old, approvalFingerprint(old)
					if small && req.ByteOffset == nil {
						s.Version = "current-v1"
						s.Content = left + old + right
						if scenario == "changed-context" {
							s.Content = strings.Replace(s.Content, "example", "changed", 1)
						}
						s.Hash = approvalFingerprint(s.Content)
					} else if whole {
						s.Version = "small-v1"
						s.FileSize = int64(len(old))
					} else if scenario == "line-read" {
						s.RangeKind = "lines"
						s.NextOffset = 3
						s.More = true
					} else {
						s.RangeKind = "bytes"
						s.NextByteOffset = int64(len(left) + len(old))
						s.More = true
					}
				case "preview_edit":
					s.Content = "aa" + old + "bb"
					s.Hash = approvalFingerprint(s.Content)
					s.ExcerptStart = int64(len(left) - 2)
					s.FileHash, s.EditedHash = hashBefore, hashAfter
					switch scenario {
					case "ambiguous":
						s.Error = "non-unique anchor"
					case "stale", "short-id-stale":
						s.Version = "range:v2"
					case "read-only":
						s.WriteDenied = true
					case "bad-link":
						s.LinkCount = 2
					}
				case "write":
					writes.Add(1)
					a.mu.Lock()
					if reviews.Load() != 1 || len(task.ApprovalReviews) != 1 || task.ApprovalReviews[0].Status != "approved" || req.ExpectedHash != hashAfter {
						t.Error("commit before bound approval")
					}
					a.mu.Unlock()
					s.Hash, s.Version, s.FileSize = hashAfter, "v3", int64(len(left+next+right))
					if scenario == "bad-readback" {
						s.Hash = hashBefore
					}
					if scenario == "changed-after-review" {
						s.Error = "version mismatch"
					}
				default:
					t.Errorf("unexpected op %s", req.Op)
				}
				jsonOut(w, 200, s)
			}))
			defer trial.Close()
			a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: "fixture"}}
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				reviews.Add(1)
				var req struct{ Messages []Message }
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Messages) < 2 {
					t.Error("invalid review")
					return
				}
				payload := req.Messages[1].Content
				expectedWindow := "aaheading = '湖蓝'"
				if next == "" {
					expectedWindow = "aabb"
				}
				if !whole && (!strings.Contains(payload, "excerptStartByte") || !strings.Contains(payload, hashBefore) || !strings.Contains(payload, hashAfter) || !strings.Contains(payload, "'blue'") || !strings.Contains(payload, expectedWindow) || (!small && strings.Contains(payload, left))) {
					t.Error("missing scoped before/after evidence")
				}
				if small {
					var data struct{ TrialEditedSource string }
					if json.Unmarshal([]byte(payload), &data) != nil {
						t.Error("invalid approval payload")
					}
					if scenario == "small-context" && data.TrialEditedSource != left+old+right {
						t.Error("current full source missing from exact edit review")
					}
					if scenario == "changed-context" && data.TrialEditedSource != "" {
						t.Error("stale source supplied for edit review")
					}
				}
				decision := "approve"
				if scenario == "manual" {
					decision = "manual"
				}
				reply := fmt.Sprintf(`{"decision":%q,"risk":"low","withinWorkspace":true,"authorized":true,"reason":"fixture"}`, decision)
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: reply}}}, "usage": map[string]int{"prompt_tokens": reviewTokens - 3, "completion_tokens": 3, "total_tokens": reviewTokens}})
			}))
			defer provider.Close()
			a.settings.Model, a.settings.BaseURL = "test", provider.URL
			run := func(tool string, args map[string]any) string {
				var call ToolCall
				call.ID, call.Function.Name, call.Function.Arguments = "fixture", tool, mustJSON(args)
				return a.executeToolCall(context.Background(), call, task, map[string]Change{})
			}
			read := map[string]any{"path": path, "byteOffset": len(left), "byteLimit": len(old)}
			write := map[string]any{"path": path, "content": next, "oldText": old, "snapshotID": id}
			if whole {
				read = map[string]any{"path": path}
				write = map[string]any{"path": path, "content": next}
			}
			if scenario == "line-read" {
				read = map[string]any{"path": path, "offset": 1, "limit": 2}
			}
			if scenario != "unread" {
				result := run("read_file", read)
				if !strings.HasSuffix(result, old) {
					t.Fatalf("read failed: %s", result)
				}
				if !whole && !strings.Contains(result, "snapshotRef="+id[:12]+" ") {
					t.Fatal("range read did not include the matching short snapshot reference")
				}
				task.ToolUses = append(task.ToolUses, ToolUse{Tool: "read_file", Args: mustJSON(read), Result: result})
			}
			switch scenario {
			case "subagent":
				task.ToolUses[0].Who = "sub"
			case "cross-path":
				write["path"] = "/output/window.txt"
			case "unsafe-path":
				write["path"] = "/app/../output/window.txt"
			case "unseen-anchor":
				write["oldText"] = "not seen"
			case "mismatched-id":
				write["snapshotID"] = hashBefore
			case "empty-anchor":
				write["oldText"] = ""
			case "missing-id":
				delete(write, "snapshotID")
			case "short-id", "short-id-stale":
				write["snapshotID"] = id[:12]
			case "bad-short-id":
				write["snapshotID"] = strings.Repeat("0", 12)
			case "malformed-id":
				write["snapshotID"] = id[:47] + strings.Repeat("0", 15)
			case "oversized":
				write["content"] = strings.Repeat("x", 32769)
			}
			result := run("write_file", write)
			if scenario == "malformed-id" && !strings.Contains(result, "snapshotID="+id[:12]) {
				t.Errorf("missing actionable short snapshot ID: %s", result)
			}
			success := small || scenario == "success" || scenario == "delete" || scenario == "line-read" || scenario == "short-id" || scenario == "exact-budget"
			committed := success || scenario == "changed-after-review" || scenario == "bad-readback"
			reviewed := committed || scenario == "manual" || scenario == "budget" || whole
			if success != (result == "Harbor file verified "+path+" SHA256 "+hashAfter) || committed != (writes.Load() == 1) || reviewed != (reviews.Load() == 1) || writes.Load() > 1 || reviews.Load() > 1 {
				t.Fatalf("result=%q writes=%d reviews=%d", result, writes.Load(), reviews.Load())
			}
			if reviewed && (len(task.ApprovalReviews) != 1 || task.Usage.Total != reviewTokens || task.BenchMetrics.Usage["file_review"].Total != reviewTokens) {
				t.Fatalf("missing accounting: approvals=%d usage=%d", len(task.ApprovalReviews), task.Usage.Total)
			}
			if (scenario == "budget" || whole) && (!strings.Contains(result, "token budget exhausted") || task.ApprovalReviews[0].Status != "declined" || !strings.Contains(task.ApprovalReviews[0].Reason, "fixture")) {
				t.Fatalf("budget failure: %s", result)
			}
			if success && task.benchReadFull[path] {
				t.Fatal("edit must not confer full-read authorization")
			}
		})
	}
}
