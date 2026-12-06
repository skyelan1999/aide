package server

import (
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
	"sync/atomic"
	"time"
)

const providerStreamTimeout = 2 * time.Hour
const providerStreamIdleTimeout = 3 * time.Minute
const maxChatDeltaBytes = 8 << 20

var errProviderStreamByteLimit = errors.New("provider stream byte limit exceeded")

// Per-token SSE envelopes can occupy much more space than their decoded delta.
func chatStreamWireLimit(maxTokens int) int {
	return min(max(maxTokens, 8<<10), 32<<10) * 1024
}

type streamIdleWatch struct {
	activityCh chan struct{}
	stopCh     chan struct{}
	doneCh     chan struct{}
	expiredAt  atomic.Bool
}

func startStreamIdleWatch(ctx context.Context, cancel context.CancelFunc, timeout time.Duration) *streamIdleWatch {
	w := &streamIdleWatch{activityCh: make(chan struct{}, 1), stopCh: make(chan struct{}), doneCh: make(chan struct{})}
	go func() {
		defer close(w.doneCh)
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case <-w.activityCh:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(timeout)
			case <-timer.C:
				w.expiredAt.Store(true)
				cancel()
				return
			}
		}
	}()
	return w
}

func (w *streamIdleWatch) activity() {
	select {
	case w.activityCh <- struct{}{}:
	default:
	}
}

func (w *streamIdleWatch) expired() bool { return w.expiredAt.Load() }

func (w *streamIdleWatch) stop() {
	close(w.stopCh)
	<-w.doneCh
}

// TokenUsage 一次模型调用的用量（FR-90）；Estimated 表示上游未返回 usage 时的估算值。
type TokenUsage struct {
	responseOutput    *openAIResponse
	deepSeekReasoning *deepSeekReasoning
	firstOutputAt     time.Time
	lastOutputAt      time.Time
	ProviderID        string `json:"providerId,omitempty"`
	KeyID             string `json:"keyId,omitempty"`
	KeyLabel          string `json:"keyLabel,omitempty"`
	ReasoningKnown    bool   `json:"reasoningKnown,omitempty"`
	Reasoning         bool   `json:"reasoning,omitempty"`
	Prompt            int    `json:"prompt"`
	CacheHit          int    `json:"cacheHit,omitempty"`
	CacheMiss         int    `json:"cacheMiss,omitempty"`
	CacheKnown        bool   `json:"cacheKnown,omitempty"`
	Completion        int    `json:"completion"`
	Total             int    `json:"total"`
	Estimated         bool   `json:"estimated,omitempty"`
	Model             string `json:"model,omitempty"`
	Provider          string `json:"provider,omitempty"` // R08：调用归属的 provider（baseURL 快照）
}

func applyProviderRequestTiming(snapshot *RequestSnapshot, started time.Time, usage TokenUsage) {
	if snapshot == nil || usage.firstOutputAt.IsZero() {
		return
	}
	first := usage.firstOutputAt
	snapshot.FirstTokenAt = first.UTC().Format(time.RFC3339Nano)
	if !first.Before(started) {
		snapshot.TTFTMillis = first.Sub(started).Milliseconds()
	}
	if usage.Completion <= 1 || !usage.lastOutputAt.After(first) {
		return
	}
	seconds := usage.lastOutputAt.Sub(first).Seconds()
	tokens := float64(usage.Completion - 1)
	snapshot.TPOTMillis = seconds * 1000 / tokens
	snapshot.DecodeTokensPerSecond = tokens / seconds
}

// providerUsage carries both DeepSeek's explicit cache counters and the
// OpenAI-compatible prompt_tokens_details.cached_tokens fallback.
type providerUsage struct {
	ResponseOutput    *openAIResponse `json:"aide_response,omitempty"`
	CompletionDetails struct {
		ReasoningTokens *int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	PromptTokens     int  `json:"prompt_tokens"`
	CompletionTokens int  `json:"completion_tokens"`
	TotalTokens      int  `json:"total_tokens"`
	PromptCacheHit   *int `json:"prompt_cache_hit_tokens"`
	PromptCacheMiss  *int `json:"prompt_cache_miss_tokens"`
	PromptDetails    struct {
		CachedTokens *int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}

func applyPromptCacheUsage(dst *TokenUsage, src providerUsage) {
	dst.responseOutput = src.ResponseOutput
	if src.CompletionDetails.ReasoningTokens != nil && *src.CompletionDetails.ReasoningTokens > 0 {
		dst.ReasoningKnown = true
		dst.Reasoning = *src.CompletionDetails.ReasoningTokens > 0
	}
	if src.PromptCacheHit == nil && src.PromptCacheMiss == nil && src.PromptDetails.CachedTokens == nil {
		return
	}
	hit := 0
	if src.PromptCacheHit != nil {
		hit = *src.PromptCacheHit
	} else if src.PromptDetails.CachedTokens != nil {
		hit = *src.PromptDetails.CachedTokens
	}
	miss := dst.Prompt - hit
	if src.PromptCacheMiss != nil {
		miss = *src.PromptCacheMiss
	}
	if hit < 0 {
		hit = 0
	}
	if miss < 0 {
		miss = 0
	}
	dst.CacheHit, dst.CacheMiss, dst.CacheKnown = hit, miss, true
}

// tokenUsageRecorder 由 New() 注入（atomic 防并行测试竞态）；complete() 成功后调用。
var tokenUsageRecorder atomic.Value // func(TokenUsage)

// emptyCompletionError 上游正常结束（HTTP 200、流跑完）但既无正文也无工具调用。
// 这是“空返回”根因分类里的 d 类：模型在长工具链后什么都没说就停了。
// toolLoop 据此区分“可兜底续接”与“真·上游错误”，避免盲重试把空响应原样重放。
var errIncompleteProviderStream = errors.New("模型流式响应提前结束")

type emptyCompletionError struct {
	finish string // 上游最后一个 finish_reason（stop/length/content_filter/…），可能为空
}

func (e *emptyCompletionError) Error() string {
	if e.finish != "" {
		return "模型没有返回文本内容（finish_reason=" + e.finish + "）"
	}
	return "模型没有返回文本内容"
}

// isEmptyCompletionErr 判断 err 是否为 d 类空响应（含包装）。
func isEmptyCompletionErr(err error) bool {
	var e *emptyCompletionError
	return errors.As(err, &e)
}

// providerHTTPError preserves the provider status without changing the safe,
// user-facing error text. Context compaction uses it to retry only transient
// statuses; ordinary task execution keeps its existing single-request policy.
type providerHTTPError struct {
	status int
	err    error
}

func (e *providerHTTPError) Error() string { return e.err.Error() }
func (e *providerHTTPError) Unwrap() error { return e.err }

func newProviderHTTPError(status int, err error) error {
	return &providerHTTPError{status: status, err: err}
}

// The provider boundary is intentionally small: any Chat Completions compatible
// endpoint can be used, including a local model through host.docker.internal.
// params 是本次任务的采样参数（FR-61），未设置字段不进入请求体；
// deepseek-reasoner 不支持的参数会被剔除，避免上游 400。
// rec 为可选的请求体记录回调（R08-04 请求快照）；在真正发出前以已序列化字节调用。
// buildChatBody 构造 Chat Completions 请求体；stream 控制是否要求上游流式返回。
// deepseek-reasoner 不支持的采样参数会被剔除，避免上游 400。
func buildChatBody(cfg Settings, messages []Message, params ProfileParams, tools []any, stream bool) map[string]any {
	body := map[string]any{"model": cfg.Model, "messages": outgoingMessages(messages), "stream": stream}
	if len(tools) > 0 && modelCapabilityStatus(cfg, "tool_calls") != "unsupported" {
		body["tools"] = tools
	}
	if params.Temperature != nil {
		body["temperature"] = *params.Temperature
	}
	if params.TopP != nil {
		body["top_p"] = *params.TopP
	}
	if params.MaxTokens != 0 {
		body["max_tokens"] = params.MaxTokens
	}
	if params.FrequencyPenalty != nil {
		body["frequency_penalty"] = *params.FrequencyPenalty
	}
	if params.PresencePenalty != nil {
		body["presence_penalty"] = *params.PresencePenalty
	}
	if params.ResponseFormat != "" && modelCapabilityStatus(cfg, "structured_output") != "unsupported" {
		body["response_format"] = map[string]string{"type": params.ResponseFormat}
	}
	if len(params.Stop) > 0 {
		body["stop"] = params.Stop
	}
	// 推理强度：auto 不传；off 显式关闭；low/medium/high 开启 thinking + 设 effort
	switch {
	case modelCapabilityStatus(cfg, "reasoning") == "unsupported":
		// Do not send reasoning extensions to a model explicitly marked unsupported.
	case cfg.ReasoningEffort == "off":
		body["thinking"] = map[string]string{"type": "disabled"}
	case cfg.ReasoningEffort == "low" || cfg.ReasoningEffort == "medium" || cfg.ReasoningEffort == "high":
		body["thinking"] = map[string]string{"type": "enabled"}
		body["reasoning_effort"] = cfg.ReasoningEffort
	}
	if strings.Contains(strings.ToLower(cfg.Model), "reasoner") {
		delete(body, "temperature")
		delete(body, "top_p")
		delete(body, "frequency_penalty")
		delete(body, "presence_penalty")
	}
	if stream {
		// 多数 OpenAI 兼容端点通过该字段在最后一个 chunk 返回 usage；不支持的端点忽略它。
		body["stream_options"] = map[string]any{"include_usage": true}
	}
	// Official OpenAI requests need their native parameters even in manual mode.
	wireFormat := "deepseek"
	if profile := cfg.routedProfile; profile != nil {
		wireFormat = profile.WireFormat
	}
	if providerUsesOpenAIReasoningEffort(cfg) {
		wireFormat = "openai-reasoning"
	}
	if isOpenAIEndpoint(cfg.BaseURL) {
		wireFormat = "openai-compatible"
		if isOpenAIReasoningModel(cfg.Model) || modelCapabilityStatus(cfg, "reasoning") == "supported" {
			wireFormat = "openai-reasoning"
		}
	}
	if wireFormat != "deepseek" {
		delete(body, "thinking")
		if wireFormat == "openai-reasoning" {
			if value, ok := body["max_tokens"]; ok {
				body["max_completion_tokens"] = value
				delete(body, "max_tokens")
			}
			if modelCapabilityStatus(cfg, "reasoning") == "unsupported" {
				delete(body, "reasoning_effort")
			} else if cfg.ReasoningEffort == "off" {
				offValue := "none"
				if providerReasoningEffortFormat(cfg) == "codex-bridge" {
					offValue = "off"
				}
				body["reasoning_effort"] = offValue
				// These models require reasoning; use their lowest supported effort.
				if isOpenAIEndpoint(cfg.BaseURL) && openAIRequiresReasoning(cfg.Model) {
					body["reasoning_effort"] = "low"
				}
			} else if isOpenAIEndpoint(cfg.BaseURL) || providerUsesOpenAIReasoningEffort(cfg) {
				switch cfg.ReasoningEffort {
				case "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
					if effort := adaptedReasoningEffort(cfg, cfg.ReasoningEffort); effort != "auto" {
						body["reasoning_effort"] = effort
					}
				}
			}
			for _, key := range []string{"temperature", "top_p", "frequency_penalty", "presence_penalty", "stop"} {
				delete(body, key)
			}
		} else {
			delete(body, "reasoning_effort")
		}
	}
	adaptQwenChatBody(cfg, body)
	adaptDeepSeekChatBody(cfg, messages, body)
	return body
}

func modelCapabilityStatus(cfg Settings, capability string) string {
	for _, model := range cfg.Models {
		if model.ID == cfg.Model {
			return model.Capabilities[capability]
		}
	}
	return ""
}

func complete(ctx context.Context, cfg Settings, messages []Message, params ProfileParams, tools []any, rec func(body []byte)) (string, []ToolCall, TokenUsage, error) {
	return completeWithFinishReason(ctx, cfg, messages, params, tools, rec, nil)
}

// Strict structured consumers need terminal metadata even when text is present.
func completeWithFinishReason(ctx context.Context, cfg Settings, messages []Message, params ProfileParams, tools []any, rec func(body []byte), finishReason *string) (string, []ToolCall, TokenUsage, error) {
	if err := gateMessageImages(cfg, messages); err != nil {
		return "", nil, TokenUsage{}, err
	}
	if isBailianEndpoint(cfg.BaseURL) && !isQwenRealtime(cfg.Model) && (strings.HasPrefix(cfg.Model, "qwen3.5-omni-") || strings.HasPrefix(cfg.Model, "qwen3-omni-")) {
		out, calls, usage, finish, err := completeStream(ctx, cfg, messages, params, tools, rec, nil, nil)
		if finishReason != nil {
			*finishReason = finish
		}
		return out, calls, usage, err
	}
	if isQwenRealtime(cfg.Model) {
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
	return completeStreamWithIdleTimeout(ctx, cfg, messages, params, tools, rec, onDelta, onReasoning, providerStreamIdleTimeout)
}

func completeStreamWithIdleTimeout(ctx context.Context, cfg Settings, messages []Message, params ProfileParams, tools []any, rec func(body []byte), onDelta func(textDelta string), onReasoning func(reasoningDelta string), idleTimeout time.Duration) (string, []ToolCall, TokenUsage, string, error) {
	if err := gateMessageImages(cfg, messages); err != nil {
		return "", nil, TokenUsage{}, "", err
	}
	if isQwenRealtime(cfg.Model) {
		return completeQwenRealtime(ctx, cfg, messages, tools, rec, onDelta)
	}
	if generationModelOutput(cfg.Model) != "" {
		return "", nil, TokenUsage{}, "", fmt.Errorf("图像模型不支持流式聊天，请使用对话模式文生图")
	}
	if cfg.BaseURL == "" || cfg.Model == "" {
		return "", nil, TokenUsage{}, "", errors.New("请先在模型设置中配置 API 地址和模型")
	}
	rateMeter := newSessionRequestOutputMeter(ctx)
	var firstOutputAt, lastOutputAt time.Time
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
		return client.Do(req)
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
		return "", nil, TokenUsage{}, "", fmt.Errorf("模型连接失败: %w", err)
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
			return "", nil, TokenUsage{}, "", fmt.Errorf("模型连接失败: %w", err)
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
	idleWatch := startStreamIdleWatch(streamCtx, cancelStream, idleTimeout)
	defer idleWatch.stop()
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
				return content.String(), nil, TokenUsage{}, "", fmt.Errorf("模型流式响应连续 %s 没有数据，已停止等待；可重试当前任务", idleTimeout)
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
				return content.String(), nil, TokenUsage{}, "", fmt.Errorf("模型流式响应连续 %s 没有数据，已停止等待；可重试当前任务", idleTimeout)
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
	tu := TokenUsage{Model: cfg.Model, Provider: cfg.BaseURL, firstOutputAt: firstOutputAt, lastOutputAt: lastOutputAt}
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

// listModels 代理 GET {baseURL}/models 拉取可用模型 id 列表（FR-68 / LIM-25）。
// 返回 OpenAI 兼容格式 {models:[id,…]}；上游失败或格式不符时给出友好错误。
func (a *App) listModels(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	baseURL := a.settings.BaseURL
	protocol := a.settings.Protocol
	key, _ := a.modelAPIKeyLocked() // 存储的 key 从加密 vault 取；未配置/未解锁时为空，由显式入参覆盖
	a.mu.Unlock()
	if r.Method == http.MethodPost {
		var in struct {
			BaseURL    string `json:"baseURL"`
			APIKey     string `json:"apiKey"`
			ClearKey   bool   `json:"clearKey"`
			ProviderID string `json:"providerId"`
			Protocol   string `json:"protocol"`
		}
		if err := decode(w, r, &in); err != nil {
			fail(w, 400, err)
			return
		}
		requested := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
		if strings.TrimSpace(in.Protocol) != "" {
			protocol = strings.TrimSpace(in.Protocol)
		}
		if in.ProviderID != "" {
			a.mu.Lock()
			providerFound := false
			key = "" // Never reuse another provider's credential for an unsaved provider ID.
			var keyErr error
			for _, provider := range a.settings.ModelProviders {
				if provider.ID != in.ProviderID {
					continue
				}
				providerFound = true
				if strings.TrimSpace(in.Protocol) == "" {
					protocol = provider.Protocol
				}
				if requested == "" {
					requested = provider.BaseURL
				}
				if provider.ActiveKeyID != "" {
					key, keyErr = a.vaultKeyByIDLocked(modelProviderVaultID(provider.ID, provider.ActiveKeyID))
				}
				break
			}
			a.mu.Unlock()
			if !providerFound && requested == "" {
				fail(w, 400, errors.New("模型提供商不存在或 API 地址为空"))
				return
			}
			if keyErr != nil {
				fail(w, 423, keyErr)
				return
			}
			baseURL = requested
		} else {
			if requested != strings.TrimRight(baseURL, "/") || in.ClearKey {
				key = ""
			}
			baseURL = requested
		}
		if in.ClearKey {
			key = ""
		}
		if !in.ClearKey && strings.TrimSpace(in.APIKey) != "" {
			key = strings.TrimSpace(in.APIKey)
		}
	}
	u, parseErr := url.Parse(baseURL)
	if parseErr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		fail(w, 400, errors.New("请输入有效的 HTTP(S) API Base URL"))
		return
	}
	if baseURL == "" {
		fail(w, 400, errors.New("请先在模型设置中填写 API Base URL"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if strings.EqualFold(strings.TrimSpace(protocol), providerProtocolGemini) {
		ids, err := fetchGeminiModels(ctx, baseURL, key)
		if err != nil {
			fail(w, http.StatusBadRequest, fmt.Errorf("获取模型列表失败: %w", err))
			return
		}
		jsonOut(w, http.StatusOK, map[string]any{"models": ids})
		return
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		fail(w, 400, fmt.Errorf("获取模型列表失败: %w", err))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if err := providerAuthenticationError(baseURL, resp.StatusCode); err != nil {
			fail(w, 400, err)
			return
		}
		fail(w, 400, fmt.Errorf("模型列表接口返回 HTTP %d（该服务可能不支持模型列表）", resp.StatusCode))
		return
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		fail(w, 400, err)
		return
	}
	ids := []string{}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		fail(w, 400, errors.New("模型列表返回格式无法解析"))
		return
	}
	for _, model := range out.Data {
		if model.ID != "" {
			ids = append(ids, model.ID)
		}
	}
	if len(ids) == 0 {
		fail(w, 400, errors.New("未获取到模型列表"))
		return
	}
	jsonOut(w, 200, map[string]any{"models": ids})
}
