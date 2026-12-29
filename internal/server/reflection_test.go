package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func reflectionTestTask(t *testing.T, a *App) *Task {
	t.Helper()
	task := &Task{ID: newID(), Prompt: "重复探测后改变策略并交付", Mode: "chat", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 1)}
	task.AgentReviewDone = true
	task.AgentReviewCount = taskExecutionPolicy(task).CompletionReviews
	registerHarnessFixtureTask(t, a, task)
	return task
}

func reflectionJSON() string {
	return `{"confirmed_facts":["同一计划回执已出现三次"],"ineffective_attempts":["原样更新同一计划"],"revised_hypothesis":"当前路径没有新增证据","next_action":"改用不同的计划状态验证交付路径","success_check":"下一动作产生不同且可核查的回执","stop_condition":"没有新假设时报告阻塞"}`
}

func TestRepeatedToolTriggersStructuredReflectionAndDivergence(t *testing.T) {
	a := testApp(t)
	normalCalls, reflectionCalls := 0, 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages       []Message         `json:"messages"`
			Tools          []json.RawMessage `json:"tools"`
			MaxTokens      int               `json:"max_tokens"`
			EnableThinking *bool             `json:"enable_thinking"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		msg := Message{Role: "assistant"}
		if len(body.Tools) == 0 {
			reflectionCalls++
			if body.MaxTokens != toolReflectionMaxTokens {
				t.Errorf("reflection max_tokens=%d", body.MaxTokens)
			}
			if body.EnableThinking == nil || *body.EnableThinking {
				t.Errorf("qwen reflection thinking=%v, want explicit off", body.EnableThinking)
			}
			last := body.Messages[len(body.Messages)-1].Content
			if !strings.Contains(last, "重复调用：update_plan") || !strings.Contains(last, "工具记录") {
				t.Errorf("reflection lost repeated-call evidence: %s", last)
			}
			msg.Content = reflectionJSON()
		} else {
			normalCalls++
			switch normalCalls {
			case 1, 2, 3:
				msg.ToolCalls = []ToolCall{readCall("update_plan", `{"plan":[{"step":"inspect","status":"in_progress"}]}`)}
			case 4:
				last := body.Messages[len(body.Messages)-1].Content
				if !strings.Contains(last, "系统结构化反思") || !strings.Contains(last, "下一动作必须与刚才重复的调用不同") {
					t.Errorf("reflection was not returned to executor: %s", last)
				}
				msg.ToolCalls = []ToolCall{readCall("update_plan", `{"plan":[{"step":"deliver","status":"completed"}]}`)}
			case 5:
				msg.Content = "已按新策略完成。"
			default:
				t.Errorf("unexpected normal request %d", normalCalls)
			}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}, "usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}})
	}))
	defer provider.Close()
	target, err := url.Parse(provider.URL)
	if err != nil {
		t.Fatal(err)
	}
	originalTransport := http.DefaultTransport
	http.DefaultTransport = responsesTestTransport{target: target, base: originalTransport}
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	task := reflectionTestTask(t, a)
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", Model: "qwen4-max", ReasoningEffort: "high"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, []any{updatePlanTool}, task, nil, 0)
	if err != nil || out != "已按新策略完成。" || normalCalls != 5 || reflectionCalls != 1 {
		t.Fatalf("out=%q normal=%d reflection=%d err=%v", out, normalCalls, reflectionCalls, err)
	}
	if len(task.Reflections) != 1 || task.Reflections[0].Status != "completed" || !task.Reflections[0].Diverged {
		t.Fatalf("unexpected reflections: %+v", task.Reflections)
	}
	if len(task.ToolUses) != 4 || task.Usage.Total != 90 {
		t.Fatalf("tool uses=%d usage=%+v", len(task.ToolUses), task.Usage)
	}
}

func TestReflectionBlocksImmediateIdenticalRetry(t *testing.T) {
	a := testApp(t)
	normalCalls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message         `json:"messages"`
			Tools    []json.RawMessage `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		msg := Message{Role: "assistant"}
		if len(body.Tools) == 0 {
			msg.Content = reflectionJSON()
		} else {
			normalCalls++
			switch normalCalls {
			case 1, 2, 3, 4:
				msg.ToolCalls = []ToolCall{readCall("update_plan", `{"plan":[{"step":"inspect","status":"in_progress"}]}`)}
			case 5:
				msg.ToolCalls = []ToolCall{readCall("update_plan", `{"plan":[{"step":"deliver","status":"completed"}]}`)}
			case 6:
				msg.Content = "已改变路径。"
			}
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer provider.Close()
	task := reflectionTestTask(t, a)
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, []any{updatePlanTool}, task, nil, 0)
	if err != nil || out != "已改变路径。" {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if len(task.ToolUses) != 5 || !strings.Contains(task.ToolUses[3].Result, "本次未执行") {
		t.Fatalf("identical retry was not blocked: %+v", task.ToolUses)
	}
	if len(task.Reflections) != 1 || !task.Reflections[0].Diverged {
		t.Fatalf("recovery divergence was not persisted: %+v", task.Reflections)
	}
}

func TestReflectionFallbackAndBudget(t *testing.T) {
	a := testApp(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "not-json"}}}})
	}))
	defer provider.Close()
	task := reflectionTestTask(t, a)
	call := readCall("update_plan", `{"plan":[]}`)
	if a.shouldReflectRepeatedTool(task, call, 3, false, 0) {
		t.Fatal("reflection interrupted an unfinished tool batch")
	}
	if !a.shouldReflectRepeatedTool(task, call, 3, true, 0) {
		t.Fatal("last call in a completed batch did not allow reflection")
	}
	reflection, _ := a.reflectRepeatedTool(context.Background(), Settings{BaseURL: provider.URL, Model: "test"}, ProfileParams{}, task, call, 3)
	if reflection.Status != "fallback" || len(task.Reflections) != 1 || reflection.NextAction == "" {
		t.Fatalf("invalid reflection did not degrade safely: %+v", reflection)
	}
	task.Reflections = append(task.Reflections, reflection)
	if a.shouldReflectRepeatedTool(task, call, 3, true, 0) {
		t.Fatal("reflection budget was exceeded")
	}
}

func TestCompletionReviewIncludesFileAndValidationLedger(t *testing.T) {
	a := testApp(t)
	task := &Task{
		Prompt:      "修复并验证",
		Files:       []Change{{Path: "applied.go", Applied: true}, {Path: "pending.go", Applied: false}},
		ToolUses:    []ToolUse{{Tool: "run_shell", Args: `{"command":"go test ./..."}`, Result: "exit 1: failed"}},
		Reflections: []ToolReflection{{ID: "reflection-1", RevisedHypothesis: "旧路径无效", NextAction: "改用命令验证"}},
	}
	review := a.agentCompletionReview(task)
	for _, want := range []string{"applied.go：已应用", "pending.go：待审批/未应用", "原用户目标 → 实际修改 → 验证证据 → 未验证缺口", "reflection-1", "模型自述均不等于验证通过"} {
		if !strings.Contains(review, want) {
			t.Fatalf("completion review missing %q: %s", want, review)
		}
	}
}

func TestDirectActionProgressReviewInterruptsDistinctProbes(t *testing.T) {
	a := testApp(t)
	normalCalls, reflectionCalls := 0, 0
	sawProgressInstruction := false
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages  []Message `json:"messages"`
			Tools     []any     `json:"tools"`
			MaxTokens int       `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
			return
		}
		if len(in.Tools) == 0 {
			reflectionCalls++
			if in.MaxTokens != toolReflectionMaxTokens {
				t.Errorf("reflection budget = %d", in.MaxTokens)
			}
			jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"confirmed_facts":["已读取相同材料"],"ineffective_attempts":["继续换参数前置读取"],"revised_hypothesis":"现有证据已足够执行指定动作","next_action":"直接复制并执行已确认脚本","success_check":"目标脚本真实执行并产生落盘结果","stop_condition":"不再做前置读取"}`}}}})
			return
		}
		normalCalls++
		for _, m := range in.Messages {
			if m.Role == "user" && strings.Contains(m.Content, "系统执行进度提醒") && strings.Contains(m.Content, "可继续当前策略") && strings.Contains(m.Content, "直接复制并执行已确认脚本") {
				sawProgressInstruction = true
			}
		}
		out := Message{Role: "assistant"}
		if normalCalls <= directActionProgressInterval {
			out.ToolCalls = []ToolCall{readCall("update_plan", fmt.Sprintf(`{"plan":[{"step":"probe-%d","status":"in_progress"}]}`, normalCalls))}
		} else {
			out.Content = "已按指定动作继续"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": out}}})
	}))
	defer provider.Close()

	task := reflectionTestTask(t, a)
	task.Prompt = "下一步必须直接复制并执行已确认脚本，不要重读。"
	task.Model = "test"
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, []any{updatePlanTool}, task, nil, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out != "已按指定动作继续" || normalCalls != directActionProgressInterval+1 || reflectionCalls != 1 {
		t.Fatalf("unexpected review sequence: out=%q normal=%d reflections=%d", out, normalCalls, reflectionCalls)
	}
	if len(task.ToolUses) != directActionProgressInterval || len(task.Reflections) != 1 {
		t.Fatalf("unexpected ledger: tools=%d reflections=%d", len(task.ToolUses), len(task.Reflections))
	}
	reflection := task.Reflections[0]
	if reflection.Trigger != "progress_review" || reflection.Repeats != 0 || reflection.Diverged || !sawProgressInstruction {
		t.Fatalf("progress review was not advisory and goal-bound: %+v instruction=%v", reflection, sawProgressInstruction)
	}
	if interval := toolProgressReviewInterval("普通复杂任务，没有指定立即动作"); interval != defaultToolProgressReviewInterval {
		t.Fatalf("default progress interval = %d", interval)
	}
	if key, allowed := a.toolReflectionRecovery(task); !allowed || key != "" {
		t.Fatalf("progress review must not lock the last tool: key=%q allowed=%v", key, allowed)
	}
}

func TestArkReflectionUsesBoundedNonThinkingRequest(t *testing.T) {
	a := testApp(t)
	cfg := Settings{Model: "deepseek-v4-1-flash-261214", BaseURL: "https://ark.cn-beijing.volces.com/api/v3", ReasoningEffort: "max"}
	task := reflectionTestTask(t, a)
	task.ToolUses = []ToolUse{{Tool: "browser_read", Result: browserContextFixture(t, 175)}}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages  []Message         `json:"messages"`
			Thinking  map[string]string `json:"thinking"`
			MaxTokens int               `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body.Thinking["type"] != "disabled" || body.MaxTokens != toolReflectionMaxTokens || len(body.Messages) < 2 || !strings.Contains(body.Messages[1].Content, "正文保留") || strings.Contains(body.Messages[1].Content, "example.org/p?id=") {
			t.Error("expected non-thinking progress review with page text, without link array")
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: reflectionJSON()}}}})
	}))
	defer provider.Close()
	target, err := url.Parse(provider.URL)
	if err != nil {
		t.Fatal(err)
	}
	original := http.DefaultTransport
	http.DefaultTransport = responsesTestTransport{target: target, base: original}
	t.Cleanup(func() { http.DefaultTransport = original })
	result, _ := a.reflectRepeatedTool(context.Background(), cfg, ProfileParams{}, task, readCall("browser_read", "{}"), 0)
	if result.Status != "completed" || !deepSeekThinking(cfg) {
		t.Fatalf("progress review status=%s", result.Status)
	}
}
