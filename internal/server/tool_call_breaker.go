package server

import (
	"encoding/json"
	"strings"
)

// invalidToolCallStreakLimit stops a model that keeps emitting calls Aide can
// never execute. Three consecutive malformed rounds are a protocol failure, not
// a task failure: the run halts with a checkpoint and a precise diagnosis
// instead of burning rounds on synthetic "unknown tool" receipts.
const invalidToolCallStreakLimit = 3

// declaredToolNames mirrors the exact tool list sent to the provider. A name
// outside it cannot be executed by this round, even if a plugin with that
// owner exists.
func declaredToolNames(tools []any) map[string]bool {
	names := make(map[string]bool, len(tools))
	encoded, err := json.Marshal(tools)
	if err != nil {
		return names
	}
	var defs []struct {
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(encoded, &defs) != nil {
		return names
	}
	for _, def := range defs {
		if name := strings.TrimSpace(def.Function.Name); name != "" {
			names[name] = true
		}
	}
	return names
}

// invalidToolCallReason reports the first structural problem that makes a
// round unexecutable. Empty names, undeclared names and malformed arguments
// are all invalid; execution errors and approval refusals are not.
func invalidToolCallReason(calls []ToolCall, tools []any) (string, bool) {
	names := declaredToolNames(tools)
	for _, call := range calls {
		name := strings.TrimSpace(call.Function.Name)
		if name == "" {
			return "工具名称为空", true
		}
		if len(names) > 0 && !names[name] {
			return "工具未在本次声明中: " + name, true
		}
		args := strings.TrimSpace(call.Function.Arguments)
		if args == "" || args == "null" {
			continue
		}
		var probe map[string]any
		if err := json.Unmarshal([]byte(args), &probe); err != nil {
			return "工具参数不是有效 JSON: " + name, true
		}
	}
	return "", false
}
