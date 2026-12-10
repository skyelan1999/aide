package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestComplexRequestCanActBeforePlanning(t *testing.T) {
	a := testApp(t)
	normalCalls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		normalCalls++
		msg := Message{Role: "assistant"}
		if normalCalls == 1 {
			msg.ToolCalls = []ToolCall{readCall("read_file", `{"path":"explore-first.txt"}`)}
		} else {
			msg.Content = "已直接探索并返回结果。"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer provider.Close()

	task := reflectionTestTask(t, a)
	task.Prompt = "先分析现有实现，再设计修复方案，最后验证并交付。"
	readFileTool := map[string]any{"type": "function", "function": map[string]any{
		"name": "read_file", "description": "test read", "parameters": map[string]any{"type": "object"},
	}}
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, []any{updatePlanTool, readFileTool}, task, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if out != "已直接探索并返回结果。" || normalCalls != 2 {
		t.Fatalf("out=%q normalCalls=%d", out, normalCalls)
	}
	if len(task.ToolUses) != 1 || task.ToolUses[0].Tool != "read_file" || task.AgentPlan != nil {
		t.Fatalf("autonomous exploration was intercepted: tools=%+v plan=%+v", task.ToolUses, task.AgentPlan)
	}
}

func TestDirectActionBypassesInitialPlanGate(t *testing.T) {
	a := testApp(t)
	normalCalls := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		normalCalls++
		msg := Message{Role: "assistant"}
		if normalCalls == 1 {
			msg.ToolCalls = []ToolCall{readCall("read_file", `{"path":"direct-action-input.txt"}`)}
		} else {
			msg.Content = "已直接执行指定动作。"
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}})
	}))
	defer provider.Close()

	task := reflectionTestTask(t, a)
	task.Prompt = "这是复杂需求，但第一步必须直接读取指定输入，不要先建计划。"
	readFileTool := map[string]any{"type": "function", "function": map[string]any{
		"name": "read_file", "description": "test read", "parameters": map[string]any{"type": "object"},
	}}
	out, _, err := a.toolLoop(context.Background(), Settings{BaseURL: provider.URL, Model: "test"}, []Message{{Role: "user", Content: task.Prompt}}, ProfileParams{}, []any{updatePlanTool, readFileTool}, task, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if out != "已直接执行指定动作。" || len(task.ToolUses) != 1 || task.ToolUses[0].Tool != "read_file" || task.AgentPlan != nil {
		t.Fatalf("direct action was intercepted: out=%q tools=%+v plan=%+v", out, task.ToolUses, task.AgentPlan)
	}
}
