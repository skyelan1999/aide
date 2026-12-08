package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const providerProtocolGemini = "gemini"

func usesGemini(cfg Settings) bool {
	return strings.EqualFold(strings.TrimSpace(cfg.Protocol), providerProtocolGemini)
}

// fetchGeminiModels reads the complete native catalog. Unlike billable generation,
// catalog GETs are idempotent, so transient transport errors and throttling can be
// retried safely. Credentials stay in the native header and never enter the URL.
func fetchGeminiModels(ctx context.Context, baseURL, key string) ([]string, error) {
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	ids := []string{}
	seen := map[string]bool{}
	pageToken := ""
	for page := 0; page < 20; page++ {
		u, err := url.Parse(strings.TrimRight(baseURL, "/") + "/models")
		if err != nil {
			return nil, err
		}
		query := u.Query()
		query.Set("pageSize", "100")
		if pageToken != "" {
			query.Set("pageToken", pageToken)
		}
		u.RawQuery = query.Encode()
		var payload []byte
		var requestErr error
		for attempt := 0; attempt < 3; attempt++ {
			if attempt > 0 {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
				}
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
			if err != nil {
				return nil, err
			}
			if key != "" {
				req.Header.Set("X-goog-api-key", key)
			}
			resp, err := client.Do(req)
			if err != nil {
				requestErr = err
				continue
			}
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
			status := resp.StatusCode
			resp.Body.Close()
			if readErr != nil {
				requestErr = readErr
				continue
			}
			if status == http.StatusOK {
				payload = body
				requestErr = nil
				break
			}
			requestErr = fmt.Errorf("模型列表接口返回 HTTP %d", status)
			if status != http.StatusTooManyRequests && (status < 500 || status > 599) {
				return nil, requestErr
			}
		}
		if requestErr != nil {
			return nil, requestErr
		}
		var out struct {
			Models []struct {
				Name                       string   `json:"name"`
				SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			NextPageToken string `json:"nextPageToken"`
		}
		if err := json.Unmarshal(payload, &out); err != nil {
			return nil, errors.New("Gemini 模型列表返回格式无法解析")
		}
		for _, model := range out.Models {
			supported := false
			for _, method := range model.SupportedGenerationMethods {
				if method == "generateContent" {
					supported = true
					break
				}
			}
			id := strings.TrimPrefix(strings.TrimSpace(model.Name), "models/")
			if supported && id != "" && !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		next := strings.TrimSpace(out.NextPageToken)
		if next == "" {
			if len(ids) == 0 {
				return nil, errors.New("未获取到模型列表")
			}
			return ids, nil
		}
		if next == pageToken {
			return nil, errors.New("Gemini 模型列表分页标记重复")
		}
		pageToken = next
	}
	return nil, errors.New("Gemini 模型列表分页超过安全上限")
}

func geminiEndpoint(cfg Settings, stream bool) string {
	model := strings.TrimPrefix(strings.TrimSpace(cfg.Model), "models/")
	if stream {
		return "/models/" + url.PathEscape(model) + ":streamGenerateContent?alt=sse"
	}
	return "/models/" + url.PathEscape(model) + ":generateContent"
}

func geminiImagePart(image MessageImage) (map[string]any, bool) {
	metadata, encoded, ok := strings.Cut(image.DataURL, ",")
	if !ok || !strings.HasPrefix(metadata, "data:") || !strings.Contains(metadata, ";base64") || encoded == "" {
		return nil, false
	}
	mediaType := strings.TrimSpace(image.MediaType)
	if mediaType == "" {
		mediaType = strings.TrimSuffix(strings.TrimPrefix(metadata, "data:"), ";base64")
	}
	return map[string]any{"inlineData": map[string]any{"mimeType": mediaType, "data": encoded}}, true
}

func geminiReplayParts(message Message) ([]any, bool) {
	parts := make([]any, 0, len(message.ResponseItems))
	for _, raw := range message.ResponseItems {
		var part map[string]json.RawMessage
		if json.Unmarshal(raw, &part) != nil {
			return nil, false
		}
		_, hasText := part["text"]
		_, hasCall := part["functionCall"]
		_, hasSignature := part["thoughtSignature"]
		if !hasText && !hasCall && !hasSignature {
			return nil, false
		}
		parts = append(parts, raw)
	}
	return parts, len(parts) > 0
}

func geminiToolCallPart(call ToolCall) map[string]any {
	args := map[string]any{}
	_ = json.Unmarshal([]byte(call.Function.Arguments), &args)
	functionCall := map[string]any{"name": call.Function.Name, "args": args}
	if call.ProviderCallID != "" {
		functionCall["id"] = call.ProviderCallID
	}
	return map[string]any{"functionCall": functionCall}
}

func buildGeminiBody(cfg Settings, messages []Message, params ProfileParams, tools []any) map[string]any {
	contents := []any{}
	systemParts := []any{}
	toolNames := map[string]string{}
	toolProviderIDs := map[string]string{}
	for _, message := range messages {
		for _, call := range message.ToolCalls {
			toolNames[call.ID] = call.Function.Name
			toolProviderIDs[call.ID] = call.ProviderCallID
		}
	}
	for i, message := range messages {
		switch message.Role {
		case "system":
			if message.Content != "" {
				systemParts = append(systemParts, map[string]any{"text": message.Content})
			}
		case "assistant":
			if message.ResponseModel == cfg.Model {
				if parts, ok := geminiReplayParts(message); ok {
					contents = append(contents, map[string]any{"role": "model", "parts": parts})
					continue
				}
			}
			parts := []any{}
			if message.Content != "" {
				parts = append(parts, map[string]any{"text": message.Content})
			}
			for _, call := range message.ToolCalls {
				parts = append(parts, geminiToolCallPart(call))
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "model", "parts": parts})
			}
		case "tool":
			name := toolNames[message.ToolCallID]
			if name == "" {
				name = message.ToolCallID
			}
			response := map[string]any{"name": name, "response": map[string]any{"result": message.Content}}
			if id := toolProviderIDs[message.ToolCallID]; id != "" {
				response["id"] = id
			}
			part := map[string]any{"functionResponse": response}
			if i > 0 && messages[i-1].Role == "tool" && len(contents) > 0 {
				previous := contents[len(contents)-1].(map[string]any)
				previous["parts"] = append(previous["parts"].([]any), part)
			} else {
				contents = append(contents, map[string]any{"role": "user", "parts": []any{part}})
			}
		default:
			parts := []any{}
			if message.Content != "" {
				parts = append(parts, map[string]any{"text": message.Content})
			}
			for _, image := range message.Images {
				if part, ok := geminiImagePart(image); ok {
					parts = append(parts, part)
				}
			}
			if len(parts) > 0 {
				contents = append(contents, map[string]any{"role": "user", "parts": parts})
			}
		}
	}
	body := map[string]any{"contents": contents}
	if len(systemParts) > 0 {
		body["systemInstruction"] = map[string]any{"parts": systemParts}
	}
	generation := map[string]any{}
	if params.MaxTokens > 0 {
		generation["maxOutputTokens"] = params.MaxTokens
	}
	if params.Temperature != nil {
		generation["temperature"] = *params.Temperature
	}
	if params.TopP != nil {
		generation["topP"] = *params.TopP
	}
	if len(params.Stop) > 0 {
		generation["stopSequences"] = params.Stop
	}
	if params.ResponseFormat != "" && params.ResponseFormat != "text" && modelCapabilityStatus(cfg, "structured_output") != "unsupported" {
		generation["responseMimeType"] = "application/json"
	}
	if thinking := geminiThinkingConfig(cfg); len(thinking) > 0 {
		generation["thinkingConfig"] = thinking
	}
	if len(generation) > 0 {
		body["generationConfig"] = generation
	}
	if len(tools) > 0 && modelCapabilityStatus(cfg, "tool_calls") != "unsupported" {
		declarations := []any{}
		for _, tool := range tools {
			encoded, _ := json.Marshal(tool)
			var wrapped struct {
				Type     string         `json:"type"`
				Function map[string]any `json:"function"`
			}
			if json.Unmarshal(encoded, &wrapped) != nil || wrapped.Type != "function" || wrapped.Function == nil {
				continue
			}
			declaration := map[string]any{"name": wrapped.Function["name"], "description": wrapped.Function["description"]}
			if parameters, ok := wrapped.Function["parameters"]; ok {
				declaration["parametersJsonSchema"] = parameters
			}
			declarations = append(declarations, declaration)
		}
		if len(declarations) > 0 {
			body["tools"] = []any{map[string]any{"functionDeclarations": declarations}}
		}
	}
	return body
}

func geminiThinkingConfig(cfg Settings) map[string]any {
	if modelCapabilityStatus(cfg, "reasoning") == "unsupported" {
		return nil
	}
	effort := strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort))
	if effort == "" || effort == "auto" {
		return nil
	}
	model := strings.ToLower(strings.TrimSpace(cfg.Model))
	// Thought summaries are optional output and independent of the model's
	// thinking level/budget. Disabling their transfer must not reduce reasoning.
	includeThoughts := effort != "off" && !cfg.NetworkSaver.DisableReasoning
	if strings.HasPrefix(model, "models/") {
		model = strings.TrimPrefix(model, "models/")
	}
	if strings.HasPrefix(model, "gemini-3") || strings.HasPrefix(model, "gemini-4") {
		level := strings.ToUpper(effort)
		if effort == "off" {
			level = "MINIMAL"
		}
		// Gemini 3.8 Flash rejects MINIMAL; LOW is its lowest supported level.
		// Keep thought summaries off when the caller requested "off".
		if model == "gemini-3.8-flash" && level == "MINIMAL" {
			level = "LOW"
		}
		switch level {
		case "MINIMAL", "LOW", "MEDIUM", "HIGH":
			return map[string]any{"thinkingLevel": level, "includeThoughts": includeThoughts}
		default:
			return nil
		}
	}
	budgets := map[string]int{"off": 0, "minimal": 512, "low": 1024, "medium": 8192, "high": 24576}
	budget, ok := budgets[effort]
	if !ok {
		return nil
	}
	return map[string]any{"thinkingBudget": budget, "includeThoughts": includeThoughts}
}

type geminiContent struct {
	Role  string            `json:"role,omitempty"`
	Parts []json.RawMessage `json:"parts"`
}

type geminiResponse struct {
	Candidates []struct {
		Content       geminiContent `json:"content"`
		FinishReason  string        `json:"finishReason"`
		FinishMessage string        `json:"finishMessage"`
	} `json:"candidates"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Usage *struct {
		PromptTokenCount        int  `json:"promptTokenCount"`
		CachedContentTokenCount *int `json:"cachedContentTokenCount"`
		CandidatesTokenCount    int  `json:"candidatesTokenCount"`
		ThoughtsTokenCount      *int `json:"thoughtsTokenCount"`
		TotalTokenCount         int  `json:"totalTokenCount"`
	} `json:"usageMetadata"`
	ModelVersion string `json:"modelVersion"`
	ResponseID   string `json:"responseId"`
}

type geminiPart struct {
	Text         string `json:"text"`
	Thought      bool   `json:"thought"`
	FunctionCall *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
}

func geminiInternalCallID(responseID string, index int) string {
	if responseID == "" {
		responseID = "response"
	}
	return fmt.Sprintf("gemini-%s-%d", responseID, index)
}

func geminiFinishReason(native string, calls int) string {
	switch native {
	case "STOP":
		if calls > 0 {
			return "tool_calls"
		}
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "LANGUAGE", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "RECITATION":
		return "content_filter"
	default:
		return strings.ToLower(native)
	}
}

func geminiChatResult(native geminiResponse, firstCallIndex int) (string, string, []ToolCall, string, []json.RawMessage, error) {
	if len(native.Candidates) == 0 {
		if native.PromptFeedback.BlockReason != "" {
			return "", "", nil, "", nil, fmt.Errorf("Gemini 未返回候选内容（block_reason=%s）", native.PromptFeedback.BlockReason)
		}
		return "", "", nil, "", nil, errors.New("Gemini 没有返回候选内容")
	}
	candidate := native.Candidates[0]
	var text, reasoning strings.Builder
	calls := []ToolCall{}
	for _, raw := range candidate.Content.Parts {
		var part geminiPart
		if json.Unmarshal(raw, &part) != nil {
			continue
		}
		if part.Text != "" {
			if part.Thought {
				reasoning.WriteString(part.Text)
			} else {
				text.WriteString(part.Text)
			}
		}
		if part.FunctionCall != nil && part.FunctionCall.Name != "" {
			index := firstCallIndex + len(calls)
			id := part.FunctionCall.ID
			if id == "" {
				id = geminiInternalCallID(native.ResponseID, index)
			}
			args := string(part.FunctionCall.Args)
			if args == "" || !json.Valid(part.FunctionCall.Args) {
				args = "{}"
			}
			call := ToolCall{ID: id, Type: "function", ProviderCallID: part.FunctionCall.ID}
			call.Function.Name = part.FunctionCall.Name
			call.Function.Arguments = args
			calls = append(calls, call)
		}
	}
	return text.String(), reasoning.String(), calls, geminiFinishReason(candidate.FinishReason, len(calls)), candidate.Content.Parts, nil
}

func geminiProviderUsage(native geminiResponse, state *openAIResponse) *providerUsage {
	if native.Usage == nil && state == nil {
		return nil
	}
	usage := &providerUsage{ResponseOutput: state}
	if native.Usage == nil {
		return usage
	}
	usage.PromptTokens = native.Usage.PromptTokenCount
	usage.CompletionTokens = native.Usage.CandidatesTokenCount
	usage.TotalTokens = native.Usage.TotalTokenCount
	if native.Usage.ThoughtsTokenCount != nil {
		usage.CompletionTokens += *native.Usage.ThoughtsTokenCount
		usage.CompletionDetails.ReasoningTokens = native.Usage.ThoughtsTokenCount
	}
	usage.PromptDetails.CachedTokens = native.Usage.CachedContentTokenCount
	return usage
}

func normalizeGeminiResponse(resp *http.Response, stream bool) error {
	original := resp.Body
	if stream && strings.Contains(resp.Header.Get("Content-Type"), "event-stream") {
		reader, writer := io.Pipe()
		resp.Body = &responsesBody{ReadCloser: reader, upstream: original}
		go func() {
			defer original.Close()
			err := translateGeminiStream(original, func(data []byte) error {
				_, err := writer.Write(data)
				return err
			})
			_ = writer.CloseWithError(err)
		}()
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(original, 8<<20))
	original.Close()
	if err != nil {
		return err
	}
	var native geminiResponse
	if err := json.Unmarshal(body, &native); err != nil {
		return errors.New("Gemini 返回了无效 JSON")
	}
	text, _, calls, finish, parts, err := geminiChatResult(native, 0)
	if err != nil {
		return err
	}
	state := &openAIResponse{Status: "completed", GeminiContent: &geminiContent{Role: "model", Parts: parts}}
	result := map[string]any{
		"choices": []any{map[string]any{"finish_reason": finish, "message": map[string]any{"role": "assistant", "content": text, "tool_calls": calls}}},
		"usage":   geminiProviderUsage(native, state),
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	resp.Body = io.NopCloser(bytes.NewReader(encoded))
	resp.ContentLength = int64(len(encoded))
	resp.Header.Set("Content-Type", "application/json")
	return nil
}

type geminiStreamState struct {
	parts         []json.RawMessage
	nextCallIndex int
	responseID    string
}

func translateGeminiStream(body io.Reader, on func([]byte) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64<<10), 1<<20)
	state := &geminiStreamState{}
	streamBytes := 0
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		streamBytes += len(line)
		if streamBytes > 8<<20 {
			return errors.New("Gemini stream exceeds 8 MiB byte limit")
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var native geminiResponse
		if json.Unmarshal([]byte(payload), &native) != nil {
			continue
		}
		if len(native.Candidates) == 0 && native.PromptFeedback.BlockReason != "" {
			_, _, _, _, _, err := geminiChatResult(native, state.nextCallIndex)
			return err
		}
		choices := []any{}
		if native.ResponseID != "" {
			state.responseID = native.ResponseID
		} else {
			native.ResponseID = state.responseID
		}
		if len(native.Candidates) > 0 {
			text, reasoning, calls, finish, parts, err := geminiChatResult(native, state.nextCallIndex)
			if err != nil {
				return err
			}
			state.parts = append(state.parts, parts...)
			state.nextCallIndex += len(calls)
			toolCalls := []any{}
			for i, call := range calls {
				toolCalls = append(toolCalls, map[string]any{
					"index": state.nextCallIndex - len(calls) + i, "id": call.ID, "providerCallId": call.ProviderCallID, "type": "function",
					"function": map[string]any{"name": call.Function.Name, "arguments": call.Function.Arguments},
				})
			}
			choices = append(choices, map[string]any{"delta": map[string]any{"content": text, "reasoning_content": reasoning, "tool_calls": toolCalls}, "finish_reason": finish})
		}
		providerState := &openAIResponse{Status: "in_progress", GeminiContent: &geminiContent{Role: "model", Parts: state.parts}}
		chunk := map[string]any{"choices": choices, "usage": geminiProviderUsage(native, providerState)}
		encoded, err := json.Marshal(chunk)
		if err != nil {
			return err
		}
		if err := on(append([]byte("data: "), append(encoded, '\n', '\n')...)); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return on([]byte("data: [DONE]\n\n"))
}
