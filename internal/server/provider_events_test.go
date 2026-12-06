package server

import (
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestOpenAIProviderEventStreamNormalizesOutput(t *testing.T) {
	wire := strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"hello ","reasoning_content":"think"}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
		`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"a.txt\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":4,"completion_tokens":3,"total_tokens":7}}`,
		`data: [DONE]`,
	}, "\n")
	stream := newOpenAIProviderEventStream(strings.NewReader(wire))
	first, err := stream.Next()
	if err != nil || first.Text != "hello " || first.Reasoning != "think" {
		t.Fatalf("unexpected first event: %#v, %v", first, err)
	}
	second, err := stream.Next()
	if err != nil || len(second.ToolCalls) != 1 || second.ToolCalls[0].Name != "read_file" {
		t.Fatalf("unexpected tool start: %#v, %v", second, err)
	}
	third, err := stream.Next()
	if err != nil || third.Finish != "tool_calls" || third.Usage == nil || third.Usage.TotalTokens != 7 || third.ToolCalls[0].Arguments != `"a.txt"}` {
		t.Fatalf("unexpected final delta: %#v, %v", third, err)
	}
	if _, err = stream.Next(); !errors.Is(err, io.EOF) || !stream.ended {
		t.Fatalf("done marker not preserved: %v, ended=%v", err, stream.ended)
	}
}

func TestRealtimeProviderEventStreamNormalizesDone(t *testing.T) {
	native := []map[string]json.RawMessage{
		{"type": json.RawMessage(`"response.created"`)},
		{"type": json.RawMessage(`"response.text.delta"`), "delta": json.RawMessage(`"ok"`)},
		{"type": json.RawMessage(`"response.done"`), "response": json.RawMessage(`{"status":"completed","output":[{"type":"function_call","call_id":"call-rt","name":"read_file","arguments":"{\"path\":\"a.txt\"}"}],"usage":{"input_tokens":8,"output_tokens":2,"total_tokens":10}}`)},
	}
	index := 0
	stream := &realtimeProviderEventStream{read: func() (map[string]json.RawMessage, error) {
		if index >= len(native) {
			return nil, io.EOF
		}
		event := native[index]
		index++
		return event, nil
	}, kind: func(event map[string]json.RawMessage) string {
		var kind string
		_ = json.Unmarshal(event["type"], &kind)
		return kind
	}}
	first, err := stream.Next()
	if err != nil || first.Kind != ProviderEventDelta || first.Text != "ok" {
		t.Fatalf("unexpected realtime delta: %#v, %v", first, err)
	}
	done, err := stream.Next()
	if err != nil || done.Kind != ProviderEventDone || len(done.Calls) != 1 || done.Calls[0].ID != "call-rt" || done.Usage.TotalTokens != 10 {
		t.Fatalf("unexpected realtime done: %#v, %v", done, err)
	}
}
