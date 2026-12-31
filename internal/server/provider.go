package server

import (
	"aide/internal/modelcaps"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const providerStreamTimeout = 2 * time.Hour
const providerStreamIdleTimeout = 3 * time.Minute

// Max-reasoning bridges can take longer to produce their first data event.
// The optional local override remains bounded by the overall provider timeout.
const providerMaxReasoningStreamIdleTimeout = 16 * time.Minute
const providerMaxReasoningIdleSecondsEnv = "AIDE_MAX_REASONING_STREAM_IDLE_SECONDS"
const maxChatDeltaBytes = 8 << 20

var errProviderStreamByteLimit = errors.New("provider stream byte limit exceeded")

func providerStreamIdleTimeoutFor(cfg Settings) time.Duration {
	switch strings.ToLower(strings.TrimSpace(cfg.ReasoningEffort)) {
	case "max", "xhigh":
		if seconds, err := strconv.Atoi(strings.TrimSpace(os.Getenv(providerMaxReasoningIdleSecondsEnv))); err == nil &&
			seconds >= 60 && seconds <= int(providerStreamTimeout/time.Second) {
			return time.Duration(seconds) * time.Second
		}
		return providerMaxReasoningStreamIdleTimeout
	default:
		return providerStreamIdleTimeout
	}
}

// A watchdog expiry is a retryable timeout even though its request was
// canceled internally. It remains distinct from cancellation by the caller.
type providerStreamIdleError struct{ duration time.Duration }

func (e providerStreamIdleError) Error() string {
	return fmt.Sprintf("模型流式响应连续 %s 没有数据，已停止等待；可重试当前任务", e.duration)
}
func (providerStreamIdleError) Timeout() bool   { return true }
func (providerStreamIdleError) Temporary() bool { return true }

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
	responseOutput     *openAIResponse
	deepSeekReasoning  *deepSeekReasoning
	firstOutputAt      time.Time
	lastOutputAt       time.Time
	requestStartedAt   time.Time
	reasoningTokens    int
	modelContextWindow int
	reasoningStreamed  bool
	toolCallOutput     bool
	ProviderID         string `json:"providerId,omitempty"`
	KeyID              string `json:"keyId,omitempty"`
	KeyLabel           string `json:"keyLabel,omitempty"`
	ReasoningKnown     bool   `json:"reasoningKnown,omitempty"`
	Reasoning          bool   `json:"reasoning,omitempty"`
	Prompt             int    `json:"prompt"`
	CacheHit           int    `json:"cacheHit,omitempty"`
	CacheMiss          int    `json:"cacheMiss,omitempty"`
	CacheKnown         bool   `json:"cacheKnown,omitempty"`
	Completion         int    `json:"completion"`
	Total              int    `json:"total"`
	Estimated          bool   `json:"estimated,omitempty"`
	Model              string `json:"model,omitempty"`
	Provider           string `json:"provider,omitempty"` // R08：调用归属的 provider（baseURL 快照）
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
	_, snapshot.TPOTMillis, snapshot.DecodeTokensPerSecond = tokenUsageTiming(started, usage)
}

// Events can be delivered together after buffering. A sub-millisecond span
// cannot reliably measure token generation speed at this observation point.
const minimumTokenTimingWindow = time.Millisecond

func tokenUsageTiming(started time.Time, usage TokenUsage) (ttftMillis int64, tpotMillis, decodeTokensPerSecond float64) {
	first := usage.firstOutputAt
	if started.IsZero() || first.IsZero() {
		return 0, 0, 0
	}
	if !first.Before(started) {
		ttftMillis = first.Sub(started).Milliseconds()
	}
	// Tool calls can be delivered as a buffered handoff, so their chunk timing
	// does not reliably measure token generation speed.
	if usage.toolCallOutput || usage.reasoningTokens < 0 || usage.reasoningTokens > usage.Completion {
		return ttftMillis, 0, 0
	}
	visibleTokens := usage.Completion
	if !usage.reasoningStreamed {
		visibleTokens -= usage.reasoningTokens
	}
	if visibleTokens <= 1 || usage.lastOutputAt.Sub(first) < minimumTokenTimingWindow {
		return ttftMillis, 0, 0
	}
	seconds := usage.lastOutputAt.Sub(first).Seconds()
	tokens := float64(visibleTokens - 1)
	tpotMillis = seconds * 1000 / tokens
	decodeTokensPerSecond = tokens / seconds
	return ttftMillis, tpotMillis, decodeTokensPerSecond
}

// displayTokenCallTiming filters older measurements using the same window
// without changing the persisted usage or cost snapshot.
func displayTokenCallTiming(call TokenCallRec) TokenCallRec {
	if call.Completion <= 1 || call.TPOTMillis <= 0 ||
		call.TPOTMillis*float64(call.Completion-1) < float64(minimumTokenTimingWindow)/float64(time.Millisecond) {
		call.TPOTMillis = 0
		call.DecodeTokensPerSecond = 0
	}
	return call
}

// providerUsage carries both DeepSeek's explicit cache counters and the
// OpenAI-compatible prompt_tokens_details.cached_tokens fallback.
type providerUsage struct {
	ModelContextWindow json.RawMessage `json:"model_context_window"`
	ResponseOutput     *openAIResponse `json:"aide_response,omitempty"`
	CompletionDetails  struct {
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
	// Optional provider metadata is observational. It cannot change the configured window.
	if len(src.ModelContextWindow) != 0 {
		var window int
		if json.Unmarshal(src.ModelContextWindow, &window) == nil && window > 0 {
			dst.modelContextWindow = window
		}
	}
	if src.CompletionDetails.ReasoningTokens != nil {
		dst.reasoningTokens = *src.CompletionDetails.ReasoningTokens
	}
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
		if modelcaps.OpenAIReasoningModel(cfg.Model) || modelCapabilityStatus(cfg, "reasoning") == "supported" {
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
				if isOpenAIEndpoint(cfg.BaseURL) && modelcaps.OpenAIRequiresReasoning(cfg.Model) {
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
