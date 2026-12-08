package server

// NetworkSaverSettings reduces browser-facing transport without changing the
// model's reasoning effort, prompt, tools, or persisted continuation state.
// Both options default to false to preserve the existing streaming behavior.
type NetworkSaverSettings struct {
	DisableReasoning bool `json:"disableReasoning,omitempty"`
	CoalesceDeltas   bool `json:"coalesceDeltas,omitempty"`
}

// omitReasoningFromSessionView trims only the response copy. Stored messages,
// encrypted reasoning/tool continuation, and provider request construction keep
// using the original session so model quality and follow-up behavior are intact.
func omitReasoningFromSessionView(view *sessionHistoryView) {
	if view == nil || view.Session == nil {
		return
	}
	messages := append([]Message(nil), view.Messages...)
	for i := range messages {
		messages[i].DeepSeekReasoning = nil
		messages[i].ResponseItems = nil
		messages[i].ContextOpaqueReason = ""
	}
	view.Messages = messages

	runs := make([]*Task, len(view.Runs))
	for i, run := range view.Runs {
		if run == nil {
			continue
		}
		trimmed := *run
		trimmed.Steps = append([]Step(nil), run.Steps...)
		for j := range trimmed.Steps {
			trimmed.Steps[j].Reasoning = ""
		}
		runs[i] = &trimmed
	}
	view.Runs = runs
}
