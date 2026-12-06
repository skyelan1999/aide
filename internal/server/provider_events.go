package server

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// ProviderEvent is the protocol-neutral streaming boundary. Chat Completions,
// OpenAI Responses and Gemini already share their wire normalization; Realtime
// now enters the same event contract instead of exposing websocket messages to
// the agent loop.
type ProviderEvent struct {
	Kind      string
	Text      string
	Reasoning string
	ToolCalls []ProviderToolCallDelta
	Calls     []ToolCall
	Usage     *providerUsage
	Finish    string
	Status    string
	Err       error
}

type ProviderToolCallDelta struct {
	Index          int
	ID             string
	ProviderCallID string
	Type           string
	Name           string
	Arguments      string
}

const (
	ProviderEventIgnored = "ignored"
	ProviderEventDelta   = "delta"
	ProviderEventDone    = "done"
	ProviderEventError   = "error"
)

type ProviderEventStream interface {
	Next() (ProviderEvent, error)
}

type openAIProviderEventStream struct {
	scanner   *bufio.Scanner
	ended     bool
	wireBytes int
}

func newOpenAIProviderEventStream(body io.Reader) *openAIProviderEventStream {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	return &openAIProviderEventStream{scanner: scanner}
}

func (s *openAIProviderEventStream) Next() (ProviderEvent, error) {
	for s.scanner.Scan() {
		s.wireBytes += len(s.scanner.Bytes()) + 1
		line := s.scanner.Text()
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			s.ended = true
			return ProviderEvent{}, io.EOF
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue
		}
		event := ProviderEvent{Kind: ProviderEventDelta, Usage: chunk.Usage}
		if chunk.Error != nil {
			event.Kind = ProviderEventError
			event.Err = errors.New(strings.TrimSpace(chunk.Error.Message))
			return event, nil
		}
		if len(chunk.Choices) == 0 {
			event.Kind = ProviderEventIgnored
			return event, nil
		}
		choice := chunk.Choices[0]
		event.Text = choice.Delta.Content
		event.Reasoning = choice.Delta.ReasoningContent
		event.Finish = choice.FinishReason
		for _, call := range choice.Delta.ToolCalls {
			event.ToolCalls = append(event.ToolCalls, ProviderToolCallDelta{Index: call.Index, ID: call.ID, ProviderCallID: call.ProviderCallID, Type: call.Type, Name: call.Function.Name, Arguments: call.Function.Arguments})
		}
		return event, nil
	}
	if err := s.scanner.Err(); err != nil {
		return ProviderEvent{}, err
	}
	return ProviderEvent{}, io.EOF
}

type realtimeProviderEventStream struct {
	read func() (map[string]json.RawMessage, error)
	kind func(map[string]json.RawMessage) string
}

func (s *realtimeProviderEventStream) Next() (ProviderEvent, error) {
	for {
		native, err := s.read()
		if err != nil {
			return ProviderEvent{}, err
		}
		switch s.kind(native) {
		case "error":
			return ProviderEvent{Kind: ProviderEventError, Err: errors.New("Realtime 模型返回错误；请检查服务状态，未自动重复请求")}, nil
		case "response.text.delta", "response.audio_transcript.delta":
			var delta string
			if err := json.Unmarshal(native["delta"], &delta); err != nil {
				return ProviderEvent{}, err
			}
			return ProviderEvent{Kind: ProviderEventDelta, Text: delta}, nil
		case "response.done":
			var response struct {
				Status string `json:"status"`
				Output []struct {
					Type      string `json:"type"`
					CallID    string `json:"call_id"`
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"output"`
				Usage struct {
					Input  int `json:"input_tokens"`
					Output int `json:"output_tokens"`
					Total  int `json:"total_tokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(native["response"], &response); err != nil {
				return ProviderEvent{}, err
			}
			event := ProviderEvent{Kind: ProviderEventDone, Status: response.Status, Usage: &providerUsage{PromptTokens: response.Usage.Input, CompletionTokens: response.Usage.Output, TotalTokens: response.Usage.Total}}
			for _, item := range response.Output {
				if item.Type == "function_call" {
					call := ToolCall{ID: item.CallID, Type: "function"}
					call.Function.Name, call.Function.Arguments = item.Name, item.Arguments
					event.Calls = append(event.Calls, call)
				}
			}
			return event, nil
		default:
			// Session and response lifecycle notices are not model output.
		}
	}
}
