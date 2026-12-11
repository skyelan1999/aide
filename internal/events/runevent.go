package events

// RunEvent 是 run 维度流事件的最小值视图：只承载全局通道需要的字段，
// 不复制 server 内部 36 字段的完整事件（那台机器还带着 seq/工具批处理等细节）。
//
// 用途：需要跨通道转发一次 run 事件摘要（如 output-rate 的会话级兜底）时，
// 用它作为值对象，而不是临时 map[string]any——字段名即线上 JSON 契约。
type RunEvent struct {
	Event        string `json:"event"`
	SessionID    string `json:"sessionId"`
	RunID        string `json:"runId"`
	StreamID     string `json:"streamId"`
	OutputTokens int    `json:"outputTokens"`
}
