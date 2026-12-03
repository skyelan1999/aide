package server

import (
	"context"
	"encoding/json"
	"strings"
)

type approvalVerdict struct {
	Decision        string `json:"decision"`
	Risk            string `json:"risk"`
	WithinWorkspace bool   `json:"withinWorkspace"`
	Authorized      bool   `json:"authorized"`
	Reason          string `json:"reason"`
	Recovery        string `json:"recovery,omitempty"`
}

// Retry empty/format recovery once, never retry an explicit manual verdict
// into approval. Both calls share the original review deadline and no tools.
func reviewApproval(ctx context.Context, cfg Settings, messages []Message) (bool, string, TokenUsage) {
	return reviewApprovalWithScope(ctx, cfg, messages, true)
}

func reviewApprovalWithScope(ctx context.Context, cfg Settings, messages []Message, requireWorkspace bool) (bool, string, TokenUsage) {
	v, usage := requestApprovalVerdict(ctx, cfg, messages)
	return v.approves(requireWorkspace), v.Reason, usage
}

func (v approvalVerdict) approves(requireWorkspace bool) bool {
	return v.Decision == "approve" && strings.TrimSpace(v.Reason) != "" && (v.Risk == "low" || v.Risk == "medium") && (!requireWorkspace || v.WithinWorkspace) && v.Authorized
}

func requestApprovalVerdict(ctx context.Context, cfg Settings, messages []Message) (approvalVerdict, TokenUsage) {
	var usage TokenUsage
	reason := "审核响应无效，请手动确认"
	initialBudget := 512
	for _, message := range messages {
		if len(message.Images) > 0 {
			initialBudget = 1024
			break
		}
	}
	for attempt, budget := range []int{initialBudget, 2048} {
		if ctx.Err() != nil {
			return approvalVerdict{Reason: "审核已取消或超时，请手动确认"}, usage
		}
		out, calls, u, err := complete(ctx, cfg, messages, ProfileParams{MaxTokens: budget, Temperature: fp(0)}, nil, nil)
		usage = addUsage(usage, u)
		if ctx.Err() != nil {
			return approvalVerdict{Reason: "审核已取消或超时，请手动确认"}, usage
		}
		if err != nil {
			reason = "审核模型请求失败，请检查模型连接后重试或手动确认"
			if isEmptyCompletionErr(err) {
				reason = "审核模型未返回决定，可能耗尽输出预算，请手动确认"
			} else {
				return approvalVerdict{Reason: reason}, usage
			}
		} else {
			if len(calls) > 0 {
				return approvalVerdict{Reason: "审核模型返回了工具调用而非审批决定，请手动确认"}, usage
			}
			var v approvalVerdict
			parsed := json.Unmarshal(approvalDecisionJSON(out), &v) == nil
			if parsed && v.Decision != "" {
				// A stated decision is final. Missing or invalid approval fields
				// cannot be repaired by asking for a different verdict.
				if strings.TrimSpace(v.Reason) == "" {
					return approvalVerdict{Risk: v.Risk, Reason: "审核器未提供有效审批理由，请手动确认"}, usage
				}
				return v, usage
			}
			reason = "审核模型返回的审批格式无效，请手动确认"
		}
		if attempt == 0 {
			messages = append(append([]Message(nil), messages...), Message{Role: "user", Content: "上一轮未返回有效审批JSON。本轮只返回策略要求的完整JSON对象；缺证据返回manual，不得因重试降低风险标准。"})
		}
	}
	return approvalVerdict{Reason: reason}, usage
}
