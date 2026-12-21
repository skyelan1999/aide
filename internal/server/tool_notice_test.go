package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestToolNoticeUsesOnlyUnquotedTrailingWorkbenchLabel(t *testing.T) {
	const notice = "工具调用中：list_files, read_file"
	for _, sample := range []string{notice, "进度已保存\n\n" + notice + "\r\n"} {
		prose, names := splitUnissuedToolNotice(sample)
		if len(names) != 2 || names[0] != "list_files" || names[1] != "read_file" || strings.Contains(prose, notice) {
			t.Errorf("did not split %q: %q %v", sample, prose, names)
		}
	}
	for _, sample := range []string{"文档引用：" + notice, "> " + notice, "    " + notice, "```text\n" + notice, "~~~\n" + notice + "\n~~~", notice + "\n已完成", notice + "。"} {
		prose, names := splitUnissuedToolNotice(sample)
		if len(names) != 0 || prose != sample {
			t.Errorf("modified ordinary prose %q", sample)
		}
	}
	tools := []any{updatePlanTool}
	const plan = "工具调用中：update_plan"
	for _, tc := range []struct{ prompt, text, finish string }{
		{"请原样输出工具调用的状态", plan, "stop"},
		{"继续", notice, "stop"}, // Names are not offered on this request.
		{"继续", plan, "length"}, // The existing continuation path owns truncation.
	} {
		if out, missing := toolResponseProse(tc.prompt, tc.text, tc.finish, tools, nil, nil); missing || out != tc.text {
			t.Fatalf("incorrect repair for %+v: %q", tc, out)
		}
	}
	if _, missing := toolResponseProse("继续", "模型响应", "tool_calls", tools, nil, nil); !missing {
		t.Fatal("provider declared tool_calls without a structured call")
	}
	if out, missing := toolResponseProse("继续", plan, "tool_calls", tools, []ToolCall{readCall("update_plan", "{}")}, nil); out != plan || missing {
		t.Fatal("structured calls must use the ordinary execution path")
	}
}

func TestToolLoopRepairsUnissuedToolNotice(t *testing.T) {
	const notice = "工具调用中：list_files, list_files"
	for _, name := range []string{"valid_call_after_correction", "duplicate_notice_pauses", "empty_sse_declared_call_pauses"} {
		t.Run(name, func(t *testing.T) {
			repeated := name != "valid_call_after_correction"
			emptySSE := name == "empty_sse_declared_call_pauses"
			a := testApp(t)
			var requests atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct{ Messages []Message }
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				count := requests.Add(1)
				msg := Message{Role: "assistant"}
				finish := "stop"
				switch count {
				case 1:
					if emptySSE {
						sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
						return
					}
					msg.Content = "第一段\n\n" + notice
				case 2:
					last := request.Messages[len(request.Messages)-1]
					if last.Role != "user" || last.Content != unissuedToolCorrection {
						t.Error("missing tool protocol correction")
					}
					for _, item := range request.Messages {
						if strings.Contains(item.Content, notice) {
							t.Error("copied progress label back into the request")
						}
					}
					if emptySSE {
						sseRaw(w, w.(http.Flusher), `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`)
						return
					}
					if repeated {
						msg.Content = notice
					} else {
						finish = "tool_calls"
						msg.ToolCalls = []ToolCall{readCall("list_files", `{"path":"."}`)}
					}
				default:
					hasReceipt := false
					for _, item := range request.Messages {
						if item.Role == "tool" && item.ToolCallID != "" {
							hasReceipt = true
						}
					}
					if !hasReceipt {
						t.Error("missing result of actual tool call")
					}
					msg.Content = "已取得目录结果。"
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
			}))
			defer provider.Close()
			task := &Task{ID: newID(), Mode: "chat", Prompt: "读取工作目录", Status: "running", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1)}
			registerHarnessFixtureTask(t, a, task)
			out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
			count := requests.Load()
			if repeated {
				if !errors.Is(err, errDeliveryIncomplete) || count != 2 || len(task.ToolUses) != 0 {
					t.Fatalf("repeated notice: %q err=%v requests=%d tools=%d", out, err, count, len(task.ToolUses))
				}
			} else if err != nil || count < 3 || out != "已取得目录结果。" || len(task.ToolUses) != 1 {
				t.Fatalf("real call: %q err=%v requests=%d tools=%d", out, err, count, len(task.ToolUses))
			}
			wantFinish := "stop"
			if emptySSE {
				wantFinish = "tool_calls"
			}
			var chatSnapshot *RequestSnapshot
			for i := range task.RequestSnapshots {
				if task.RequestSnapshots[i].Purpose == "chat#0" {
					chatSnapshot = &task.RequestSnapshots[i]
					break
				}
			}
			if chatSnapshot == nil || chatSnapshot.Outcome != "missing_tool_call" || chatSnapshot.FailureCode != "MISSING_TOOL_CALL" || chatSnapshot.FinishReason != wantFinish {
				t.Fatalf("request snapshot lost the no-call outcome or upstream finish reason: %+v", task.RequestSnapshots)
			}
			segments := task.Steps[0].OutputSegments
			if !emptySSE && (len(segments) == 0 || segments[0].Content != "第一段") {
				t.Fatalf("saved progress = %+v", segments)
			}
			for _, segment := range segments {
				if strings.Contains(segment.Content, notice) {
					t.Fatal("simulated tool activity persisted as output")
				}
			}
		})
	}
}

func TestUnobservedBenchToolFailure(t *testing.T) {
	tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
	for _, tc := range []struct {
		name, output, want string
		uses               []ToolUse
	}{
		{"explicit Chinese", "`view_image` 实际返回了 ‘No execution environment is selected for this turn’。", "view_image", nil},
		{"past call with description", "任务受阻：实际调用 `view_image` 查看布局时返回 `No execution environment is selected for this turn.`", "view_image", nil},
		{"past call next line", "已调用 `view_image` 查看图片时返回：\n\n`No execution environment is selected for this turn.`", "view_image", nil},
		{"past call failure verb", "已经执行 view_image 检查图片时执行失败。", "view_image", nil},
		{"past call success", "实际调用 view_image 查看布局时返回成功。", "", nil},
		{"past call comma", "实际调用 view_image 查看布局，返回错误。", "view_image", nil},
		{"other clause failure", "实际调用 view_image 查看布局成功，另一步返回错误。", "", nil},
		{"past call successful after checking failure", "实际调用 view_image 查看失败原因时返回成功。", "", nil},
		{"past call conditional", "如果实际调用 view_image 查看布局时返回错误，请重试。", "", nil},
		{"past call negated", "尚未实际调用 view_image 查看布局时返回的错误。", "", nil},
		{"past call instruction", "请实际调用 view_image 查看布局时返回的错误。", "", nil},
		{"past call quoted", "> 实际调用 view_image 查看布局时返回错误。", "", nil},
		{"past call recorded", "实际调用 view_image 查看布局时返回错误。", "", []ToolUse{{Tool: "view_image", Result: "error"}}},
		{"explicit English", "view_image returned an error.", "view_image", nil},
		{"call syntax and next-line error", "本轮实际调用 `view_image(\"/app/input.png\")`，返回：\n\n`No execution environment is selected for this turn.`", "view_image", nil},
		{"call syntax inline error", "view_image(path) returned an error.", "view_image", nil},
		{"call syntax success", "view_image(path) returned successfully.", "", nil},
		{"call syntax conditional", "如果 view_image(path) 返回错误，请重试。", "", nil},
		{"failure verb", "view_image 调用失败。", "view_image", nil},
		{"recorded", "view_image returned an error.", "", []ToolUse{{Tool: "view_image", Result: "error"}}},
		{"not offered", "read_file returned an error.", "", nil},
		{"success", "view_image returned successfully, with no errors.", "", nil},
		{"conditional", "如果 view_image 返回错误，请重试。", "", nil},
		{"quoted", "> view_image returned an error.", "", nil},
		{"code", "```text\nview_image returned an error.\n```", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := unobservedBenchToolFailure(tc.output, tools, tc.uses); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestToolLoopRepairsUnobservedBenchToolFailure(t *testing.T) {
	const claim = "本轮实际调用 `view_image(\"/app/input.png\")`，返回：\n\n`No execution environment is selected for this turn.`"
	for _, repeated := range []bool{false, true} {
		t.Run(map[bool]string{false: "corrected", true: "repeated"}[repeated], func(t *testing.T) {
			a := testApp(t)
			var requests atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Messages []Message }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				count := requests.Add(1)
				out := claim
				if count >= 2 {
					last := req.Messages[len(req.Messages)-1]
					if last.Role != "user" || !strings.Contains(last.Content, "没有 view_image 的调用") {
						t.Error("missing evidence correction")
					}
					if count == 3 && (!strings.Contains(last.Content, "tool_calls") || !strings.Contains(last.Content, "path")) {
						t.Error("missing structured image call guidance")
					}
					if !repeated {
						out = "I have not inspected the image."
					}
				}
				jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: out}, "finish_reason": "stop"}}})
			}))
			defer provider.Close()
			task := &Task{ID: newID(), Mode: "chat", Prompt: "Inspect the image", Status: "running", TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1)}
			registerHarnessFixtureTask(t, a, task)
			tools := []any{map[string]any{"function": map[string]any{"name": "view_image"}}}
			out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, tools, task, nil, 0)
			wantRequests := int32(2)
			if repeated {
				wantRequests = 3
			}
			if requests.Load() != wantRequests || len(task.ToolUses) != 0 {
				t.Fatalf("requests=%d tools=%d", requests.Load(), len(task.ToolUses))
			}
			if repeated && !errors.Is(err, errDeliveryIncomplete) {
				t.Fatalf("repeated claim: %q, %v", out, err)
			}
			if !repeated && (err != nil || out != "I have not inspected the image.") {
				t.Fatalf("corrected claim: %q, %v", out, err)
			}
		})
	}
}

func TestToolLoopRepairsUnobservedBenchToolFailureAfterRecordedCalls(t *testing.T) {
	const claim = "view_image returned an error: no execution environment is selected."
	for _, bounded := range []bool{false, true} {
		t.Run(map[bool]string{false: "recovery_after_call", true: "run_limit"}[bounded], func(t *testing.T) {
			a := testApp(t)
			var reads, requests, corrections atomic.Int32
			const token = "test-only-capability"
			trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct {
					Op       string
					Protocol int
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || req.Op != "read" || req.Protocol != 2 || r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("invalid Harbor read request")
					http.Error(w, "bad request", http.StatusForbidden)
					return
				}
				reads.Add(1)
				content := "fixture input"
				jsonOut(w, http.StatusOK, benchFileSnapshot{Exists: true, Version: "v1", Content: content, Hash: approvalFingerprint(content)})
			}))
			defer trial.Close()

			task := &Task{ID: newID(), Mode: "chat", Prompt: "Inspect the input and image", Status: "running",
				TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1),
				AgentToolsSet: true, AgentTools: []string{"read_file", "view_image"}}
			session := &Session{ID: "fixture-" + task.ID, ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
			a.mu.Lock()
			a.sessions[session.ID] = session
			a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: token}}
			if err := a.save(session); err != nil {
				a.mu.Unlock()
				t.Fatal(err)
			}
			a.mu.Unlock()

			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req struct{ Messages []Message }
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				n := int(requests.Add(1))
				last := req.Messages[len(req.Messages)-1]
				if last.Role == "user" && strings.Contains(last.Content, "【工具证据纠正】") {
					corrections.Add(1)
					if !strings.Contains(last.Content, "通过试次桥") {
						t.Error("missing Harbor image guidance")
					}
				}
				msg := Message{Role: "assistant"}
				finish := "stop"
				switch {
				case n%2 == 0 && (bounded || n == 2):
					finish = "tool_calls"
					msg.ToolCalls = []ToolCall{readCall("read_file", fmt.Sprintf(`{"path":"/app/input-%d.txt"}`, n))}
				case !bounded && n >= 4:
					msg.Content = "I have not inspected the image."
				default:
					msg.Content = claim
				}
				jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
			}))
			defer provider.Close()

			out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "fixture"},
				[]Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
			if bounded {
				if !errors.Is(err, errDeliveryIncomplete) || requests.Load() != 7 || reads.Load() != 3 || corrections.Load() != 3 {
					t.Fatalf("bounded recovery: out=%q err=%v requests=%d reads=%d corrections=%d", out, err, requests.Load(), reads.Load(), corrections.Load())
				}
			} else if err != nil || out != "I have not inspected the image." || requests.Load() < 4 || reads.Load() != 1 || corrections.Load() != 2 {
				t.Fatalf("recovery: out=%q err=%v requests=%d reads=%d corrections=%d", out, err, requests.Load(), reads.Load(), corrections.Load())
			}
		})
	}
}

func TestToolLoopRecoversImageCallAfterRepeatedUnsupportedClaim(t *testing.T) {
	for _, tc := range []struct{ name, claim string }{
		{"direct", "view_image returned an error: no execution environment is selected."},
		{"descriptive", "任务受阻：实际调用 `view_image` 查看布局时返回 `No execution environment is selected for this turn.`"},
	} {
		t.Run(tc.name, func(t *testing.T) { testToolLoopRecoversImageCall(t, tc.claim) })
	}
}

func testToolLoopRecoversImageCall(t *testing.T, claim string) {
	t.Helper()
	a := testApp(t)
	raw := imageViewFixturePNG(t, 12, 8)
	var requests, imageCalls atomic.Int32
	var pixels atomic.Bool
	const token = "test-only-capability"
	trial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Op, Path, SessionID, RunID string
			Protocol                   int
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Op != "image" ||
			req.Path != "/app/drawing.png" || req.Protocol != 2 || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("invalid Harbor image request")
			http.Error(w, "invalid request", http.StatusForbidden)
			return
		}
		imageCalls.Add(1)
		jsonOut(w, http.StatusOK, map[string]any{"image": base64.StdEncoding.EncodeToString(raw), "hash": hash(raw), "exists": true})
	}))
	defer trial.Close()
	task := &Task{ID: newID(), Mode: "chat", Prompt: "Inspect the image", Status: "running",
		TerminalBenchBridgeRequired: true, Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1),
		AgentToolsSet: true, AgentTools: []string{"view_image"}}
	session := &Session{ID: "fixture-" + task.ID, ApprovalMode: sessionApprovalAssistedAuto, TerminalBenchBridgeRequired: true, Runs: []*Task{task}}
	a.mu.Lock()
	a.sessions[session.ID] = session
	a.benchBridges = map[string]terminalBenchBridge{session.ID: {SessionID: session.ID, URL: trial.URL, Token: token}}
	if err := a.save(session); err != nil {
		a.mu.Unlock()
		t.Fatal(err)
	}
	a.mu.Unlock()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(body), "data:image/png;base64,") {
			pixels.Store(true)
		}
		n := requests.Add(1)
		msg := Message{Role: "assistant"}
		finish := "stop"
		switch n {
		case 1, 2:
			msg.Content = claim
		case 3:
			msg.ToolCalls = []ToolCall{readCall("view_image", `{"path":"/app/drawing.png"}`)}
			finish = "tool_calls"
		default:
			msg.Content = "Image inspected."
		}
		jsonOut(w, http.StatusOK, map[string]any{"choices": []any{map[string]any{"message": msg, "finish_reason": finish}}})
	}))
	defer provider.Close()
	cfg := Settings{BaseURL: provider.URL, Model: "fixture-vision", Models: []ModelRef{{ID: "fixture-vision", Vision: true}}}
	out, _, err := a.toolLoop(context.Background(), cfg, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, builtinTools, task, nil, 0)
	if err != nil || out != "Image inspected." || requests.Load() < 4 || imageCalls.Load() != 1 ||
		!pixels.Load() || len(task.ToolUses) == 0 || task.ToolUses[len(task.ToolUses)-1].Tool != "view_image" {
		t.Fatalf("out=%q err=%v requests=%d imageCalls=%d pixels=%t uses=%v", out, err, requests.Load(), imageCalls.Load(), pixels.Load(), task.ToolUses)
	}
}
