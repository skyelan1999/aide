package server

import (
	"strings"
	"testing"
)

func toolCall(name, args string) ToolCall {
	var call ToolCall
	call.Function.Name = name
	call.Function.Arguments = args
	return call
}

func TestInvalidToolCallReasonClassifiesProtocolFailures(t *testing.T) {
	tools := []any{
		map[string]any{"type": "function", "function": map[string]any{"name": "run_shell"}},
		map[string]any{"type": "function", "function": map[string]any{"name": "read_file"}},
	}
	cases := []struct {
		name string
		call ToolCall
		want string
	}{
		{name: "empty name", call: toolCall("  ", `{}`), want: "工具名称为空"},
		{name: "undeclared", call: toolCall("run_terminal", `{}`), want: "工具未在本次声明中"},
		{name: "bad json", call: toolCall("run_shell", `{"command": "ls`), want: "工具参数不是有效 JSON"},
		{name: "valid", call: toolCall("run_shell", `{"command":"ls"}`), want: ""},
		{name: "empty args allowed", call: toolCall("read_file", ""), want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason, bad := invalidToolCallReason([]ToolCall{tc.call}, tools)
			if tc.want == "" {
				if bad {
					t.Fatalf("valid call flagged: %s", reason)
				}
				return
			}
			if !bad {
				t.Fatal("expected invalid, got valid")
			}
			if !strings.Contains(reason, tc.want) {
				t.Fatalf("reason %q must mention %q", reason, tc.want)
			}
		})
	}
}

func TestDeclaredToolNamesReadsProviderShape(t *testing.T) {
	names := declaredToolNames([]any{
		map[string]any{"type": "function", "function": map[string]any{"name": "run_shell"}},
		map[string]any{"type": "function", "function": map[string]any{"name": " "}},
	})
	if len(names) != 1 || !names["run_shell"] {
		t.Fatalf("declared names wrong: %v", names)
	}
	if len(declaredToolNames(nil)) != 0 {
		t.Fatal("nil tool list must not invent names")
	}
}
