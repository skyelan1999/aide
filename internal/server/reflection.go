package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const (
	maxToolReflectionsPerRun = 2
	toolReflectionMaxTokens  = 2048
)

// ToolReflection is a bounded, persisted recovery decision. It is model
// reasoning, not execution evidence and never grants additional tool rights.
type ToolReflection struct {
	ID                  string   `json:"id"`
	Trigger             string   `json:"trigger"`
	Tool                string   `json:"tool"`
	Args                string   `json:"args,omitempty"`
	Repeats             int      `json:"repeats"`
	ConfirmedFacts      []string `json:"confirmedFacts,omitempty"`
	IneffectiveAttempts []string `json:"ineffectiveAttempts,omitempty"`
	RevisedHypothesis   string   `json:"revisedHypothesis"`
	NextAction          string   `json:"nextAction"`
	SuccessCheck        string   `json:"successCheck"`
	StopCondition       string   `json:"stopCondition"`
	Status              string   `json:"status"`
	Error               string   `json:"error,omitempty"`
	Diverged            bool     `json:"diverged,omitempty"`
	CreatedAt           string   `json:"createdAt"`
}

func toolReflectionCallKey(name, args string) string {
	return name + "\x00" + strings.TrimSpace(args)
}

func reflectionTextList(values []string, maxItems int) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		out = append(out, boundedEvidenceText(value, 600))
		if len(out) == maxItems {
			break
		}
	}
	return out
}

func (r ToolReflection) instruction() string {
	encoded, _ := json.Marshal(r)
	return "【系统结构化反思｜不是新用户目标】同一工具调用已重复 " + fmt.Sprint(r.Repeats) +
		" 次且结果相同，说明原策略没有取得增量证据。以下是独立反思器根据真实工具账本生成的纠偏计划：\n" + string(encoded) +
		"\n下一动作必须与刚才重复的调用不同，并直接服务 revisedHypothesis 与 successCheck；不要为了看起来忙碌而换一种说法重复读取。若无新的可证伪假设，完成已有交付或明确报告具体阻塞。该反思不授予新权限，不改变原用户目标，也不能把推测写成事实。"
}

func fallbackToolReflection(call ToolCall, repeats int) ToolReflection {
	return ToolReflection{
		ID: newID(), Trigger: "repeated_tool", Tool: call.Function.Name,
		Args: boundedEvidenceText(call.Function.Arguments, 2000), Repeats: repeats,
		ConfirmedFacts:      []string{"相同工具、参数与结果已连续出现，未获得增量信息"},
		IneffectiveAttempts: []string{"原样重复当前调用"},
		RevisedHypothesis:   "当前取证路径已经饱和，需要改变信息来源、执行动作或交付路径",
		NextAction:          "选择与刚才不同的具体工具或参数；若已没有新的可验证假设，则交付已有结果或报告阻塞",
		SuccessCheck:        "下一动作产生新的外部证据、实际修改或可核查的最终交付",
		StopCondition:       "无法提出新的可证伪假设时停止重复并报告缺口",
		Status:              "fallback", CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func (a *App) toolReflectionPrompt(task *Task, call ToolCall, repeats int) string {
	var b strings.Builder
	b.WriteString("你是 Aide 的独立执行反思器。主执行智能体重复了同一工具调用且结果相同。你的任务不是继续解题，而是根据证据指出无效策略并给出不同的下一步。只输出一个 JSON 对象，不要 Markdown。\n")
	b.WriteString("字段：confirmed_facts（最多5条）、ineffective_attempts（最多3条）、revised_hypothesis、next_action、success_check、stop_condition。事实只能来自账本；假设必须明确为假设；下一步不得原样重复当前调用，必须可执行、可验证且遵守原权限。没有新假设时要求交付已有结果或报告阻塞。\n")
	b.WriteString("原用户目标：" + boundedEvidenceText(task.Prompt, 6000) + "\n")
	fmt.Fprintf(&b, "重复调用：%s 参数：%s 次数：%d\n", call.Function.Name, boundedEvidenceText(call.Function.Arguments, 1600), repeats)
	if task.AgentPlan != nil {
		encoded, _ := json.Marshal(task.AgentPlan)
		b.WriteString("当前计划：" + boundedEvidenceText(string(encoded), 3000) + "\n")
	}
	start := len(task.ToolUses) - 12
	if start < 0 {
		start = 0
	}
	for i := start; i < len(task.ToolUses); i++ {
		use := task.ToolUses[i]
		fmt.Fprintf(&b, "工具记录%d %s 参数：%s；返回：%s\n", i+1, use.Tool,
			boundedEvidenceText(use.Args, 700), boundedEvidenceText(use.Result, 500))
	}
	b.WriteString("请生成差异化纠偏计划。")
	return b.String()
}

// reflectRepeatedTool performs one bounded, independent model review. Provider
// or schema failures degrade to a deterministic recovery plan rather than
// discarding the original checkpoint or granting another unbounded retry.
func (a *App) reflectRepeatedTool(ctx context.Context, cfg Settings, params ProfileParams, task *Task, call ToolCall, repeats int) (ToolReflection, TokenUsage) {
	a.mu.Lock()
	prompt := a.toolReflectionPrompt(task, call, repeats)
	a.mu.Unlock()
	messages := []Message{
		{Role: "system", Content: "你是谨慎的执行反思器。区分事实、假设和下一步，不调用工具，只输出指定 JSON。"},
		{Role: "user", Content: prompt},
	}
	params.MaxTokens = toolReflectionMaxTokens
	params.ResponseFormat = "json_object"
	params.Stop = nil
	// Qwen4 Max high thinking can consume this deliberately small JSON budget
	// before emitting any visible content. Reflection needs a bounded decision,
	// not another long hidden-reasoning pass; keep the executor's settings intact.
	if cfg.Model == "qwen4-max" || cfg.Model == "qwen4-max-preview" {
		cfg.ReasoningEffort = "off"
	}
	started := time.Now()
	out, _, usage, _, err := completeStream(ctx, cfg, messages, params, nil, nil, nil, nil)
	outcome := "completed"
	if err != nil {
		outcome = "failed"
	}
	var decoded struct {
		ConfirmedFacts      []string `json:"confirmed_facts"`
		IneffectiveAttempts []string `json:"ineffective_attempts"`
		RevisedHypothesis   string   `json:"revised_hypothesis"`
		NextAction          string   `json:"next_action"`
		SuccessCheck        string   `json:"success_check"`
		StopCondition       string   `json:"stop_condition"`
	}
	if err == nil {
		if decodeErr := json.Unmarshal([]byte(out), &decoded); decodeErr != nil {
			err = decodeErr
		} else if strings.TrimSpace(decoded.RevisedHypothesis) == "" || strings.TrimSpace(decoded.NextAction) == "" || strings.TrimSpace(decoded.SuccessCheck) == "" {
			err = fmt.Errorf("reflection missing required recovery fields")
		}
	}
	reflection := fallbackToolReflection(call, repeats)
	if err == nil {
		reflection.Status = "completed"
		reflection.ConfirmedFacts = reflectionTextList(decoded.ConfirmedFacts, 5)
		reflection.IneffectiveAttempts = reflectionTextList(decoded.IneffectiveAttempts, 3)
		reflection.RevisedHypothesis = boundedEvidenceText(strings.TrimSpace(decoded.RevisedHypothesis), 1200)
		reflection.NextAction = boundedEvidenceText(strings.TrimSpace(decoded.NextAction), 1200)
		reflection.SuccessCheck = boundedEvidenceText(strings.TrimSpace(decoded.SuccessCheck), 800)
		reflection.StopCondition = boundedEvidenceText(strings.TrimSpace(decoded.StopCondition), 800)
	} else {
		outcome = "fallback"
		reflection.Error = boundedEvidenceText(err.Error(), 300)
	}
	a.mu.Lock()
	a.appendOrchestrationEventLocked(task, "tool_reflection", "repeat_tool", started, time.Now(), outcome)
	task.Reflections = append(task.Reflections, reflection)
	a.mu.Unlock()
	return reflection, usage
}

func (a *App) toolReflectionRecovery(task *Task) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(task.Reflections) == 0 {
		return "", true
	}
	last := task.Reflections[len(task.Reflections)-1]
	if last.Diverged {
		return "", true
	}
	return toolReflectionCallKey(last.Tool, last.Args), false
}

func (a *App) markToolReflectionDiverged(task *Task) {
	a.mu.Lock()
	if len(task.Reflections) > 0 {
		task.Reflections[len(task.Reflections)-1].Diverged = true
	}
	a.mu.Unlock()
}

func (a *App) shouldReflectRepeatedTool(task *Task, call ToolCall, repeats int, lastCallInBatch bool, emptyCollections int) bool {
	if repeats != 3 || !lastCallInBatch || emptyCollections > 0 {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(task.Reflections) < maxToolReflectionsPerRun
}
