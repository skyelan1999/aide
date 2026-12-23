package server

import (
	"aide/internal/modelcaps"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ===== 补全调用、流式解析与鉴权错误（自 provider.go 拆出，内容与顺序不变）=====

func complete(ctx context.Context, cfg Settings, messages []Message, params ProfileParams, tools []any, rec func(body []byte)) (string, []ToolCall, TokenUsage, error) {
	return completeWithFinishReason(ctx, cfg, messages, params, tools, rec, nil)
}

// Strict structured consumers need terminal metadata even when text is present.
func completeWithFinishReason(ctx context.Context, cfg Settings, messages []Message, params ProfileParams, tools []any, rec func(body []byte), finishReason *string) (string, []ToolCall, TokenUsage, error) {
	if err := gateMessageImages(cfg, messages); err != nil {
		return "", nil, TokenUsage{}, err
	}
	if isBailianEndpoint(cfg.BaseURL) && !modelcaps.QwenRealtime(cfg.Model) && modelcaps.QwenOmni(cfg.Model) {
		out, calls, usage, finish, err := completeStream(ctx, cfg, messages, params, tools, rec, nil, nil)
		if finishReason != nil {
			*finishReason = finish
		}
		return out, calls, usage, err
	}
	if modelcaps.QwenRealtime(cfg.Model) {
		out, calls, usage, finish, err := completeQwenRealtime(ctx, cfg, messages, tools, rec, nil)
		if finishReason != nil {
			*finishReason = finish
		}
		return out, calls, usage, err
	}
	if generationModelOutput(cfg.Model) != "" {
		return "", nil, TokenUsage{}, fmt.Errorf("媒体生成模型不支持文本补全，请在对话中使用对应的原生生成入口")
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		return "", nil, TokenUsage{}, errors.New("请先在模型设置中配置 API 地址和模型")
	}
	if len(tools) > 0 && modelCapabilityStatus(cfg, "tool_calls") == "unsupported" {
		return "", nil, TokenUsage{}, fmt.Errorf("模型 %q 已标记为不支持工具调用；请切换模型，或先核验并更新能力设置", cfg.Model)
	}
	if params.ResponseFormat != "" && modelCapabilityStatus(cfg, "structured_output") == "unsupported" {
		return "", nil, TokenUsage{}, fmt.Errorf("模型 %q 已标记为不支持结构化输出；请切换模型，或先核验并更新能力设置", cfg.Model)
	}
	rateMeter := newSessionRequestOutputMeter(ctx)
	body := buildChatBody(cfg, messages, params, tools, false)
	endpoint := "/chat/completions"
	if usesGemini(cfg) {
		body = buildGeminiBody(cfg, messages, params, tools)
		endpoint = geminiEndpoint(cfg, false)
	} else if usesOpenAIResponses(cfg) {
		body = buildResponsesBody(cfg, messages, params, tools, false)
		endpoint = "/responses"
	}
	cacheLease, err := prepareKVCacheRequest(ctx, cfg, messages, body)
	if err != nil {
		return "", nil, TokenUsage{}, err
	}
	cacheText, cacheCalls, cacheSuccess := "", []ToolCall(nil), false
	defer func() { cacheLease.finish(cacheSuccess, cacheText, cacheCalls) }()
	promptEstimate := estimateProviderRequestPromptTokens(cfg, messages, tools)
	b, err := json.Marshal(body)
	if err != nil {
		return "", nil, TokenUsage{}, err
	}
	if rec != nil {
		rec(b)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(cfg.BaseURL, "/")+endpoint, bytes.NewReader(b))
	if err != nil {
		return "", nil, TokenUsage{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	if cfg.APIKey != "" {
		if usesGemini(cfg) {
			req.Header.Set("X-goog-api-key", cfg.APIKey)
		} else {
			req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		}
	}
	client := &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, TokenUsage{}, fmt.Errorf("模型连接失败: %w", err)
	}
	defer func() { resp.Body.Close() }()
	if usesOpenAIResponses(cfg) && resp.StatusCode == http.StatusOK {
		if err := normalizeOpenAIResponse(resp, false); err != nil {
			return "", nil, TokenUsage{}, err
		}
	}
	if usesGemini(cfg) && resp.StatusCode == http.StatusOK {
		if err := normalizeGeminiResponse(resp, false); err != nil {
			return "", nil, TokenUsage{}, err
		}
	}
	if resp.StatusCode != 200 {
		if err := providerAuthenticationError(cfg.BaseURL, resp.StatusCode); err != nil {
			return "", nil, TokenUsage{}, newProviderHTTPError(resp.StatusCode, err)
		}
		// Keep a short provider message in the error for the caller's redacted diagnostic
		// log. Do not include response headers or the request body (which may contain secrets).
		var providerErr struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&providerErr)
		detail := strings.TrimSpace(providerErr.Error.Message)
		if cfg.APIKey != "" {
			detail = strings.ReplaceAll(detail, cfg.APIKey, "<redacted>")
		}
		if cfg.BaseURL != "" {
			detail = strings.ReplaceAll(detail, cfg.BaseURL, "<model-endpoint>")
		}
		if len(detail) > 500 {
			detail = detail[:500]
		}
		if detail == "" {
			return "", nil, TokenUsage{}, newProviderHTTPError(resp.StatusCode, fmt.Errorf("模型 API 返回 HTTP %d；请检查地址、模型、密钥和额度", resp.StatusCode))
		}
		return "", nil, TokenUsage{}, newProviderHTTPError(resp.StatusCode, fmt.Errorf("模型 API 返回 HTTP %d: %s", resp.StatusCode, detail))
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "", nil, TokenUsage{}, err
	}
	var out struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content          string     `json:"content"`
				ReasoningContent string     `json:"reasoning_content"`
				ToolCalls        []ToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
		Usage providerUsage `json:"usage"`
	}
	if err = json.Unmarshal(b, &out); err != nil {
		return "", nil, TokenUsage{}, errors.New("模型返回了无效 JSON")
	}
	if len(out.Choices) == 0 {
		return "", nil, TokenUsage{}, errors.New("模型没有返回内容")
	}
	if finishReason != nil {
		*finishReason = out.Choices[0].FinishReason
	}
	msg := out.Choices[0].Message
	usage := TokenUsage{Prompt: out.Usage.PromptTokens, Completion: out.Usage.CompletionTokens, Total: out.Usage.TotalTokens, Model: cfg.Model, Provider: cfg.BaseURL}
	applyPromptCacheUsage(&usage, out.Usage)
	captureDeepSeekReasoning(cfg, &usage, msg.ReasoningContent)
	if usage.Total == 0 {
		// 上游未返回 usage → 使用与上下文卡相同的完整请求估算并标记。
		usage.Prompt = promptEstimate
		usage.Completion = contextMessageTokens(Message{Role: "assistant", Content: msg.Content, ToolCalls: msg.ToolCalls}) + deepSeekReasoningTokens(usage.deepSeekReasoning)
		usage.Total = usage.Prompt + usage.Completion
		usage.Estimated = true
	}
	applyBillingIdentity(&usage, cfg)
	completedAt := time.Now()
	usage.firstOutputAt, usage.lastOutputAt = completedAt, completedAt
	if rec := tokenUsageRecorder.Load(); rec != nil {
		rec.(func(TokenUsage))(usage)
	}
	rateMeter.addMessage(msg.Content, msg.ToolCalls)
	rateMeter.finish(usage.Completion)
	if strings.TrimSpace(msg.Content) == "" && len(msg.ToolCalls) == 0 {
		return "", nil, usage, &emptyCompletionError{finish: out.Choices[0].FinishReason}
	}
	cacheText, cacheCalls, cacheSuccess = msg.Content, msg.ToolCalls, true
	return msg.Content, msg.ToolCalls, usage, nil
}

// streamChunk 是上游 SSE 每个 data 行解析后的结构（流式专用）。
type streamChunk struct {
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"` // DeepSeek 等模型的思考链：独立于正文，不进最终回答
			ToolCalls        []struct {
				Index          int    `json:"index"`
				ID             string `json:"id"`
				ProviderCallID string `json:"providerCallId"`
				Type           string `json:"type"`
				Function       struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"` // stop/length/content_filter/tool_calls：区分“真结束”与“被截断/空”
	} `json:"choices"`
	Usage *providerUsage `json:"usage,omitempty"`
}

// completeStream 以 stream:true 发起 Chat Completions，逐 token 聚合响应。
// onDelta 在收到文本增量时被同步调用（不写网络、不加锁即可）；它把增量交给上层推给 SSE 订阅者。
// 返回值：最终文本、工具调用、用量、上游最后一个 finish_reason（stop/length/tool_calls/…，空=未返回）、错误。
// finish_reason 透传给 toolLoop，用于区分“真结束(stop/tool_calls)”与“被输出上限截断(length)”，
// 后者可能意味着工具调用 arguments 还没写完——需要续写补全而不是执行半成品。
// 部分兼容网关会拒绝 stream_options（OpenAI 可选扩展）：HTTP 400 时去掉该字段重试一次，仍失败则按错误返回。
func completeStream(ctx context.Context, cfg Settings, messages []Message, params ProfileParams, tools []any, rec func(body []byte), onDelta func(textDelta string), onReasoning func(reasoningDelta string)) (string, []ToolCall, TokenUsage, string, error) {
	return completeStreamWithIdleTimeout(ctx, cfg, messages, params, tools, rec, onDelta, onReasoning, providerStreamIdleTimeoutFor(cfg))
}

func completeStreamWithIdleTimeout(ctx context.Context, cfg Settings, messages []Message, params ProfileParams, tools []any, rec func(body []byte), onDelta func(textDelta string), onReasoning func(reasoningDelta string), idleTimeout time.Duration) (string, []ToolCall, TokenUsage, string, error) {
	if err := gateMessageImages(cfg, messages); err != nil {
		return "", nil, TokenUsage{}, "", err
	}
	if modelcaps.QwenRealtime(cfg.Model) {
		return completeQwenRealtime(ctx, cfg, messages, tools, rec, onDelta)
	}
	if generationModelOutput(cfg.Model) != "" {
		return "", nil, TokenUsage{}, "", fmt.Errorf("图像模型不支持流式聊天，请使用对话模式文生图")
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		return "", nil, TokenUsage{}, "", errors.New("请先在模型设置中配置 API 地址和模型")
	}
	requestStartedAt := time.Now()
	rateMeter := newSessionRequestOutputMeter(ctx)
	var firstOutputAt, lastOutputAt time.Time
	var reasoningStreamed bool
	markOutput := func(delta string) {
		if delta == "" {
			return
		}
		now := time.Now()
		if firstOutputAt.IsZero() {
			firstOutputAt = now
		}
		lastOutputAt = now
	}
	body := buildChatBody(cfg, messages, params, tools, true)
	endpoint := "/chat/completions"
	if usesGemini(cfg) {
		body = buildGeminiBody(cfg, messages, params, tools)
		endpoint = geminiEndpoint(cfg, true)
	} else if usesOpenAIResponses(cfg) {
		body = buildResponsesBody(cfg, messages, params, tools, true)
		endpoint = "/responses"
	}
	cacheLease, err := prepareKVCacheRequest(ctx, cfg, messages, body)
	if err != nil {
		return "", nil, TokenUsage{}, "", err
	}
	cacheText, cacheCalls, cacheSuccess := "", []ToolCall(nil), false
	defer func() { cacheLease.finish(cacheSuccess, cacheText, cacheCalls) }()
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	// The initial request and any compatibility retry can both stall before
	// headers arrive. Keep the same idle watchdog active throughout the call.
	idleWatch := startStreamIdleWatch(streamCtx, cancelStream, idleTimeout)
	defer idleWatch.stop()
	connectionError := func(err error) error {
		if idleWatch.expired() {
			return providerStreamIdleError{duration: idleTimeout}
		}
		return fmt.Errorf("模型连接失败: %w", err)
	}
	promptEstimate := estimateProviderRequestPromptTokens(cfg, messages, tools)
	send := func(bodyBytes []byte) (*http.Response, error) {
		req, err := http.NewRequestWithContext(streamCtx, "POST", strings.TrimRight(cfg.BaseURL, "/")+endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		if cfg.APIKey != "" {
			if usesGemini(cfg) {
				req.Header.Set("X-goog-api-key", cfg.APIKey)
			} else {
				req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
			}
		}
		client := &http.Client{Timeout: providerStreamTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := client.Do(req)
		if err == nil {
			idleWatch.activity()
		}
		return resp, err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", nil, TokenUsage{}, "", err
	}
	if rec != nil {
		rec(b)
	}
	resp, err := send(b)
	if err != nil {
		return "", nil, TokenUsage{}, "", connectionError(err)
	}
	if resp.StatusCode == 400 && !usesOpenAIResponses(cfg) && !usesGemini(cfg) {
		// 兼容性重试：去掉 stream_options 再试一次（只重试 400，且只此一次）。
		resp.Body.Close()
		delete(body, "stream_options")
		b, err = json.Marshal(body)
		if err != nil {
			return "", nil, TokenUsage{}, "", err
		}
		if rec != nil {
			rec(b) // 请求快照记录最终生效的请求体
		}
		resp, err = send(b)
		if err != nil {
			return "", nil, TokenUsage{}, "", connectionError(err)
		}
	}
	defer func() { resp.Body.Close() }()
	if usesOpenAIResponses(cfg) && resp.StatusCode == http.StatusOK {
		if err := normalizeOpenAIResponse(resp, true); err != nil {
			return "", nil, TokenUsage{}, "", err
		}
	}
	if usesGemini(cfg) && resp.StatusCode == http.StatusOK {
		if err := normalizeGeminiResponse(resp, true); err != nil {
			return "", nil, TokenUsage{}, "", err
		}
	}
	if resp.StatusCode != 200 {
		if err := providerAuthenticationError(cfg.BaseURL, resp.StatusCode); err != nil {
			return "", nil, TokenUsage{}, "", err
		}
		rb, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		detail := strings.TrimSpace(string(rb))
		if len(detail) > 300 {
			detail = detail[:300] + "…"
		}
		return "", nil, TokenUsage{}, "", newProviderHTTPError(resp.StatusCode, fmt.Errorf("模型 API 返回 HTTP %d：%s", resp.StatusCode, detail))
	}
	// 兼容：上游声称流式但实际返回完整 JSON（少数网关如此）时，回退到非流式解析。
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "event-stream") {
		var out struct {
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Message      struct {
					Content          string     `json:"content"`
					ReasoningContent string     `json:"reasoning_content"`
					ToolCalls        []ToolCall `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
			Usage providerUsage `json:"usage"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&out); err != nil {
			if idleWatch.expired() {
				return "", nil, TokenUsage{}, "", connectionError(err)
			}
			return "", nil, TokenUsage{}, "", errors.New("模型返回了无效 JSON")
		}
		if len(out.Choices) == 0 {
			return "", nil, TokenUsage{}, "", errors.New("模型没有返回内容")
		}
		msg := out.Choices[0].Message
		if onReasoning != nil && msg.ReasoningContent != "" {
			onReasoning(msg.ReasoningContent)
		}
		if onDelta != nil && msg.Content != "" {
			onDelta(msg.Content)
		}
		usage := TokenUsage{Prompt: out.Usage.PromptTokens, Completion: out.Usage.CompletionTokens, Total: out.Usage.TotalTokens, Model: cfg.Model, Provider: cfg.BaseURL}
		applyPromptCacheUsage(&usage, out.Usage)
		captureDeepSeekReasoning(cfg, &usage, msg.ReasoningContent)
		if usage.Total == 0 {
			usage.Prompt = promptEstimate
			usage.Completion = contextMessageTokens(Message{Role: "assistant", Content: msg.Content, ToolCalls: msg.ToolCalls}) + deepSeekReasoningTokens(usage.deepSeekReasoning)
			usage.Total = usage.Prompt + usage.Completion
			usage.Estimated = true
		}
		applyBillingIdentity(&usage, cfg)
		if rec := tokenUsageRecorder.Load(); rec != nil {
			rec.(func(TokenUsage))(usage)
		}
		rateMeter.addMessage(msg.Content, msg.ToolCalls)
		rateMeter.finish(usage.Completion)
		cacheText, cacheCalls, cacheSuccess = msg.Content, msg.ToolCalls, true
		return msg.Content, msg.ToolCalls, usage, out.Choices[0].FinishReason, nil
	}

	var content, deepSeekReason strings.Builder
	keepDeepSeekReason := deepSeekThinking(cfg)
	toolCallsByIndex := map[int]*ToolCall{}
	toolArgumentsByIndex := map[int]*strings.Builder{}
	var finishReason string
	var streamErr error
	var usage *providerUsage
	stream := newOpenAIProviderEventStream(resp.Body)
	wireLimit := chatStreamWireLimit(params.MaxTokens)
	deltaBytes := 0
	for {
		event, nextErr := stream.Next()
		if stream.wireBytes > wireLimit {
			return content.String(), nil, TokenUsage{}, "", fmt.Errorf("%w: wire limit: input exceeds %d bytes", errProviderStreamByteLimit, wireLimit)
		}
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			if idleWatch.expired() {
				return content.String(), nil, TokenUsage{}, "", providerStreamIdleError{duration: idleTimeout}
			}
			if streamCtx.Err() != nil {
				return content.String(), nil, TokenUsage{}, "", streamCtx.Err()
			}
			if errors.Is(nextErr, io.ErrUnexpectedEOF) {
				// A short HTTP body takes the same completion checks as a clean EOF.
				// Keep text and usage, but require a terminal event before returning
				// buffered calls. A failed optional usage tail cannot undo a finish.
				break
			}
			return content.String(), nil, TokenUsage{}, "", fmt.Errorf("读取模型流式响应失败: %w", nextErr)
		}
		select {
		case <-streamCtx.Done():
			if idleWatch.expired() {
				return content.String(), nil, TokenUsage{}, "", providerStreamIdleError{duration: idleTimeout}
			}
			return content.String(), nil, TokenUsage{}, "", streamCtx.Err()
		default:
		}
		idleWatch.activity()
		if event.Usage != nil {
			usage = event.Usage
		}
		if event.Kind == ProviderEventError {
			detail := event.Err.Error()
			if cfg.APIKey != "" {
				detail = strings.ReplaceAll(detail, cfg.APIKey, "<redacted>")
			}
			detail = strings.ReplaceAll(detail, cfg.BaseURL, "<model-endpoint>")
			detail = truncateRunes(redactSystemLog(detail), 500)
			streamErr = errIncompleteProviderStream
			if detail != "" {
				streamErr = fmt.Errorf("%w：%s", streamErr, detail)
			}
			break
		}
		if event.Kind == ProviderEventIgnored {
			continue
		}
		deltaBytes += len(event.Text) + len(event.Reasoning)
		for _, tc := range event.ToolCalls {
			deltaBytes += len(tc.ID) + len(tc.ProviderCallID) + len(tc.Type) + len(tc.Name) + len(tc.Arguments)
		}
		if deltaBytes > maxChatDeltaBytes {
			return content.String(), nil, TokenUsage{}, "", fmt.Errorf("%w: decoded output limit: output exceeds %d bytes", errProviderStreamByteLimit, maxChatDeltaBytes)
		}
		if event.Finish != "" {
			finishReason = event.Finish
		}
		if event.Reasoning != "" {
			reasoningStreamed = true
			if keepDeepSeekReason {
				deepSeekReason.WriteString(event.Reasoning)
			}
			markOutput(event.Reasoning)
			rateMeter.add(event.Reasoning)
			if onReasoning != nil {
				onReasoning(event.Reasoning)
			}
		}
		if event.Text != "" {
			content.WriteString(event.Text)
			markOutput(event.Text)
			rateMeter.add(event.Text)
			if onDelta != nil {
				onDelta(event.Text)
			}
		}
		for _, tc := range event.ToolCalls {
			slot, ok := toolCallsByIndex[tc.Index]
			if !ok {
				slot = &ToolCall{}
				toolCallsByIndex[tc.Index] = slot
				toolArgumentsByIndex[tc.Index] = &strings.Builder{}
			}
			if tc.ID != "" {
				slot.ID = tc.ID
			}
			if tc.ProviderCallID != "" {
				slot.ProviderCallID = tc.ProviderCallID
			}
			if tc.Type != "" {
				slot.Type = tc.Type
			}
			if tc.Name != "" {
				if slot.Function.Name == "" {
					markOutput(tc.Name)
					rateMeter.add(tc.Name)
				}
				slot.Function.Name = tc.Name
			}
			markOutput(tc.Arguments)
			rateMeter.add(tc.Arguments)
			toolArgumentsByIndex[tc.Index].WriteString(tc.Arguments)
		}
	}
	// 按 index 顺序还原 tool_calls
	callIndexes := make([]int, 0, len(toolCallsByIndex))
	for i := range toolCallsByIndex {
		callIndexes = append(callIndexes, i)
	}
	sort.Ints(callIndexes)
	calls := make([]ToolCall, 0, len(callIndexes))
	for _, i := range callIndexes {
		call := *toolCallsByIndex[i]
		call.Function.Arguments = toolArgumentsByIndex[i].String()
		calls = append(calls, call)
	}
	text := content.String()
	emptyOutput := strings.TrimSpace(text) == "" && len(calls) == 0
	tu := TokenUsage{Model: cfg.Model, Provider: cfg.BaseURL, firstOutputAt: firstOutputAt, lastOutputAt: lastOutputAt, requestStartedAt: requestStartedAt, reasoningStreamed: reasoningStreamed, toolCallOutput: len(calls) > 0}
	if usage != nil {
		tu.Prompt = usage.PromptTokens
		tu.Completion = usage.CompletionTokens
		tu.Total = usage.TotalTokens
		applyPromptCacheUsage(&tu, *usage)
	}
	captureDeepSeekReasoning(cfg, &tu, deepSeekReason.String())
	if tu.Total == 0 && !emptyOutput {
		tu.Prompt = promptEstimate
		tu.Completion = contextMessageTokens(Message{Role: "assistant", Content: text, ToolCalls: calls}) + deepSeekReasoningTokens(tu.deepSeekReasoning)
		tu.Total = tu.Prompt + tu.Completion
		tu.Estimated = true
	}
	applyBillingIdentity(&tu, cfg)
	if rec := tokenUsageRecorder.Load(); rec != nil && (!emptyOutput || tu.Total > 0) {
		rec.(func(TokenUsage))(tu)
	}
	rateMeter.finish(tu.Completion)
	if streamErr != nil {
		return text, nil, tu, "", streamErr
	}

	if streamCtx.Err() != nil {
		return text, nil, tu, finishReason, streamCtx.Err()
	}
	if !stream.ended && finishReason == "" {
		return text, nil, tu, "", fmt.Errorf("%w: %w；请从检查点继续", errIncompleteProviderStream, io.ErrUnexpectedEOF)
	}
	if emptyOutput {
		return "", nil, tu, finishReason, &emptyCompletionError{finish: finishReason}
	}
	cacheText, cacheCalls, cacheSuccess = text, calls, true
	return text, calls, tu, finishReason, nil
}

// Provider subscriptions use credentials and endpoints isolated from metered usage.
func providerAuthenticationError(baseURL string, status int) error {
	if err := mimoAuthenticationError(baseURL, status); err != nil {
		return err
	}
	return bailianTokenPlanAuthenticationError(baseURL, status)
}

// Xiaomi uses different credentials and endpoints for metered and subscription usage.
func mimoAuthenticationError(baseURL string, status int) error {
	if status != http.StatusUnauthorized {
		return nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" {
		return nil
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.xiaomimimo.com":
		return errors.New("小米 MiMo 认证失败（HTTP 401）。请在模型设置中确认当前密钥。此地址使用按量计费的 sk- 密钥。tp- 或 ttp- 密钥需填写小米 Token Plan 控制台显示的 OpenAI 兼容地址")
	case "token-plan-cn.xiaomimimo.com", "token-plan-sgp.xiaomimimo.com", "token-plan-ams.xiaomimimo.com":
		return errors.New("小米 MiMo Token Plan 认证失败（HTTP 401）。请在模型设置中确认当前密钥为有效套餐的 tp- 或 ttp- 密钥，并核对小米 Token Plan 控制台显示的 OpenAI 兼容地址与集群")
	default:
		return nil
	}
}

func bailianTokenPlanAuthenticationError(baseURL string, status int) error {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return nil
	}
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" || u.User != nil || !strings.EqualFold(u.Hostname(), "token-plan.cn-beijing.maas.aliyuncs.com") {
		return nil
	}
	return fmt.Errorf("通义千问 Token Plan 认证失败（HTTP %d）。请确认使用有效套餐的 sk-sp- 专属密钥，Base URL 为 https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1；Token Plan、Coding Plan 和按量付费的密钥与地址不可混用", status)
}
