package server

import (
	"encoding/json"
	"time"
)

// Cumulative totals are independent of the bounded UI histories. Do not copy
// authorization payloads, prompts, provider URLs or API keys into these entries.
type terminalBenchUsage struct {
	ReasoningTokens int   `json:"reasoningTokens,omitempty"`
	Count           int   `json:"count"`
	Prompt          int   `json:"prompt"`
	Completion      int   `json:"completion"`
	Total           int   `json:"total"`
	ElapsedMS       int64 `json:"elapsedMs"`
	Estimated       bool  `json:"estimated,omitempty"`
}
type terminalBenchMetrics struct {
	ModelContextWindow      int                           `json:"modelContextWindow,omitempty"`
	ConfiguredContextWindow int                           `json:"configuredContextWindow,omitempty"`
	PriorApprovals          map[string]int                `json:"priorApprovals,omitempty"`
	Usage                   map[string]terminalBenchUsage `json:"usage,omitempty"`
	RequestProfiles         map[string]int                `json:"requestProfiles,omitempty"`
	ModelMismatch           bool                          `json:"modelMismatch,omitempty"`
	ReadBatches             int                           `json:"readBatches,omitempty"`
	ParallelReads           int                           `json:"parallelReads,omitempty"`
}

// All mutators run under App.mu. Count only evicted decisions here.
// A retained reviewing record can still become approved, aborted or declined.
func (t *Task) benchEvictReviews(reviews []ApprovalReview) {
	if t.BenchMetrics == nil {
		return
	}
	m := t.BenchMetrics
	if m.PriorApprovals == nil {
		m.PriorApprovals = make(map[string]int)
	}
	for _, r := range reviews {
		m.PriorApprovals[r.Status]++
	}
}
func (t *Task) benchUsage(purpose string, u TokenUsage, elapsed time.Duration) {
	m := t.BenchMetrics
	if m == nil {
		return
	}
	if m.Usage == nil {
		m.Usage = make(map[string]terminalBenchUsage)
	}
	v := m.Usage[purpose]
	v.Count++
	v.Prompt += u.Prompt
	v.Completion += u.Completion
	if u.reasoningTokens > 0 && u.reasoningTokens <= u.Completion && !u.Estimated {
		v.ReasoningTokens += u.reasoningTokens
	}
	if purpose == "model" && u.modelContextWindow > 0 && !u.Estimated && u.Model == t.Model {
		m.ModelContextWindow = u.modelContextWindow
	}
	v.Total += u.Total
	v.ElapsedMS += elapsed.Milliseconds()
	v.Estimated = v.Estimated || u.Estimated
	m.Usage[purpose] = v
	if u.Model != "" && t.Model != "" && u.Model != t.Model {
		m.ModelMismatch = true
	}
}
func (t *Task) benchRequestProfile(body []byte, model string, maxOutput int) {
	m := t.BenchMetrics
	if m == nil {
		return
	}
	var req struct {
		Model    string `json:"model"`
		Effort   string `json:"reasoning_effort"`
		Thinking struct {
			Type string `json:"type"`
		} `json:"thinking"`
		Enable    *bool `json:"enable_thinking"`
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Output struct {
			Effort string `json:"effort"`
		} `json:"output_config"`
	}
	if json.Unmarshal(body, &req) != nil {
		return
	}
	if req.Model == "" {
		req.Model = model
	}
	if req.Model != t.Model {
		m.ModelMismatch = true
	}
	if req.Effort == "" {
		req.Effort = req.Reasoning.Effort
	}
	if req.Effort == "" {
		req.Effort = req.Output.Effort
	}
	if req.Enable != nil {
		if *req.Enable {
			req.Thinking.Type = "enabled"
		} else {
			req.Thinking.Type = "disabled"
		}
	}
	profile, _ := json.Marshal(struct {
		Model    string `json:"model"`
		Effort   string `json:"effort"`
		Thinking string `json:"thinking"`
		Output   int    `json:"outputBudget"`
	}{req.Model, req.Effort, req.Thinking.Type, maxOutput})
	if m.RequestProfiles == nil {
		m.RequestProfiles = make(map[string]int)
	}
	k := string(profile)
	if len(m.RequestProfiles) >= 128 && m.RequestProfiles[k] == 0 {
		k = "other"
	}
	m.RequestProfiles[k]++
}
