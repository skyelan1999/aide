package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

func rememberedApprovalReceipt(rule ApprovalRule, command string) ApprovalReview {
	return ApprovalReview{Command: command, Status: "approved", Reason: "命中同一工作区、根目录与完整载荷摘要的有效授权；审批通过不代表执行成功", At: time.Now().UTC().Format(time.RFC3339Nano), Source: "remembered", Kind: rule.Kind, Workspace: rule.Workspace, Root: rule.Root, Fingerprint: rule.Fingerprint, RuleID: approvalRuleID(rule), ExpiresAt: rule.ExpiresAt}
}

// approvalReviewDuplicate reports whether an equivalent receipt is already
// recorded. Resumed runs inherit their parent's reviews, so the same decision
// must not be counted (or displayed) twice.
func approvalReviewDuplicate(reviews []ApprovalReview, record ApprovalReview) bool {
	if record.Fingerprint == "" {
		return false
	}
	for _, r := range reviews {
		if r.Kind == record.Kind && r.Fingerprint == record.Fingerprint && r.Status == record.Status && r.Source == record.Source {
			return true
		}
	}
	return false
}

// dedupeApprovalReviews returns receipts without repeats of the same decision.
// Durability is never short-circuited: callers persist first and dedupe for
// display only.
func dedupeApprovalReviews(reviews []ApprovalReview) []ApprovalReview {
	if len(reviews) < 2 {
		return reviews
	}
	seen := make(map[string]bool, len(reviews))
	out := make([]ApprovalReview, 0, len(reviews))
	for _, r := range reviews {
		key := r.Kind + "\x00" + r.Fingerprint + "\x00" + r.Status + "\x00" + r.Source
		if r.Fingerprint != "" && seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, r)
	}
	return out
}

// Caller holds a.mu. Receipt must be durable before an operation is released.
func (a *App) persistApprovalReceiptLocked(task *Task, record ApprovalReview) error {
	s := a.approvalSessionLocked(task)
	if s == nil || s.Deleted {
		return errors.New("审批任务会话不可用，未放行")
	}
	previous := task.ApprovalReviews
	var evicted []ApprovalReview
	next := append([]ApprovalReview(nil), previous...)
	if len(next) >= 50 {
		evicted = next[:len(next)-49]
		next = next[len(next)-49:]
	}
	task.ApprovalReviews = append(next, record)
	task.benchEvictReviews(evicted)
	if err := a.save(s); err != nil {
		task.ApprovalReviews = previous
		if task.BenchMetrics != nil {
			for _, r := range evicted {
				task.BenchMetrics.PriorApprovals[r.Status]--
			}
		}
		return err
	}
	return nil
}
func (a *App) approveRememberedShell(task *Task, command string, purpose *approvalPurpose) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if approvalCommandProtected(command) {
		return false, nil
	}
	rule, matched := a.matchApprovalRuleLocked(task, "shell", command)
	if !matched {
		return false, nil
	}
	receipt := rememberedApprovalReceipt(rule, command)
	receipt.Purpose = purpose
	if err := a.persistApprovalReceiptLocked(task, receipt); err != nil {
		return false, err
	}
	return true, nil
}

// ── approval_reviewer.go：辅助审批回执 ──

type approvalVerdict struct {
	Decision        string `json:"decision"`
	Risk            string `json:"risk"`
	WithinWorkspace bool   `json:"withinWorkspace"`
	Authorized      bool   `json:"authorized"`
	Reason          string `json:"reason"`
	Recovery        string `json:"recovery,omitempty"`
}

// Retry empty or malformed responses once. A transient transport failure may
// also be retried once with the same request, within the original deadline.
// An explicit decision is final and is never retried.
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

type benchApprovalBudgetKey struct{}

// Caller holds App.mu. Snapshot the remaining balance without passing a
// mutable task to the provider. Reviewers also check the live total under
// the lock before they release a command, file write or MCP request.
func withBenchApprovalBudget(ctx context.Context, t *Task) context.Context {
	if t == nil || !t.TerminalBenchBridgeRequired || t.TokenBudget <= 0 {
		return ctx
	}
	return context.WithValue(ctx, benchApprovalBudgetKey{}, t.TokenBudget-t.Usage.Total)
}

// Thinking tokens share the completion limit with the verdict. A large review
// at high effort can otherwise consume the entire allowance before the JSON.
func approvalOutputBudgets(cfg Settings, messages []Message) [2]int {
	if deepSeekThinking(cfg) || (tokenPlanDeepSeekFlash(cfg) && cfg.ReasoningEffort != "off" && modelCapabilityStatus(cfg, "reasoning") != "unsupported") {
		return [2]int{4096, 8192}
	}
	for _, message := range messages {
		if len(message.Images) > 0 {
			return [2]int{1024, 2048}
		}
	}
	return [2]int{512, 2048}
}

func requestApprovalVerdict(ctx context.Context, cfg Settings, messages []Message) (approvalVerdict, TokenUsage) {
	available, limited := ctx.Value(benchApprovalBudgetKey{}).(int)
	var usage TokenUsage
	reason := "审核响应无效，请手动确认"
	transientRetried := false
	for attempt, budget := range approvalOutputBudgets(cfg, messages) {
		if ctx.Err() != nil {
			return approvalVerdict{Reason: "审核已取消或超时，请手动确认"}, usage
		}
		var out string
		var calls []ToolCall
		var err error
		for {
			maxOutput := budget
			if limited {
				// A malformed reply adds a message to the next prompt. Account
				// for that new input, as well as every response already billed.
				remaining := available - usage.Total
				input := estimateProviderRequestPromptTokens(cfg, messages, nil)
				if remaining <= input {
					return approvalVerdict{Reason: fmt.Sprintf("token budget exhausted: remaining=%d estimated_input=%d，未发送新的审核请求", remaining, input)}, usage
				}
				maxOutput = min(maxOutput, remaining-input)
			}
			var u TokenUsage
			out, calls, u, err = complete(ctx, cfg, messages, ProfileParams{MaxTokens: maxOutput, Temperature: fp(0)}, nil, nil)
			usage = addUsage(usage, u)
			if limited && usage.Total > available {
				// Retain a reported reason, but no decision or recovery
				// instruction from an over-budget response may authorize work.
				var report approvalVerdict
				_ = json.Unmarshal(approvalDecisionJSON(out), &report)
				return approvalVerdict{Reason: fmt.Sprintf("token budget exhausted: review_used=%d available=%d，未放行。%s", usage.Total, available, report.Reason)}, usage
			}
			if err == nil || transientRetried || ctx.Err() != nil || !retryableProviderFailure(err) {
				break
			}
			transientRetried = true
			timer := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				timer.Stop()
				return approvalVerdict{Reason: "审核已取消或超时，请手动确认"}, usage
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return approvalVerdict{Reason: "审核已取消或超时，请手动确认"}, usage
		}
		if err != nil {
			reason = "审核模型请求失败，请检查模型连接后重试或手动确认"
			var empty *emptyCompletionError
			if errors.As(err, &empty) {
				if empty.finish == "content_filter" {
					return approvalVerdict{Reason: "审核响应被内容过滤，未放行"}, usage
				}
				reason = "审核模型未返回决定，未放行"
				if empty.finish == "length" {
					reason = "审核模型达到输出上限，未返回决定，未放行"
				}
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

// ── approval_file_result.go：文件提案结果 ──

// A pending proposal is not a failed disk write. Never return its proposed
// contents as if read_file had read them from disk.
func (a *App) pendingNewFileRead(task *Task, p string, sources ...string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	source := ""
	if len(sources) > 0 {
		source = sources[0]
	}
	for _, f := range task.Files {
		if f.Source == source && f.Path == path.Clean(p) && !f.Applied && f.BaseHash == "" && f.Before == "" {
			return "文件状态：待审批的新文件提案，尚未写入磁盘。审批在本轮模型结束后执行；这不是读取失败。不要重复读取或改用其他工具绕过审批，也不要断言最终写入失败。请结束本轮并说明待审批，最终应用结果由系统回执补充。"
		}
	}
	return ""
}

// The model's final answer precedes independent review. Preserve that answer
// and append a distinctly identified, verified system receipt after review.
// Lock in writer order and pin the workspace before reading actual bytes.
func (a *App) recordReviewedFileResult(task *Task) {
	a.recordFileApplicationResult(task, false)
}

func (a *App) recordFileApplicationResult(task *Task, automatic bool) {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.approvalSessionLocked(task)
	if s == nil || s.Deleted || (!task.AutoReview && !automatic) || len(task.Files) == 0 {
		return
	}
	existing := fileApplicationReceiptIndex(task)
	if existing >= 0 && !task.Applied {
		return
	}
	var lines []string
	status := "completed"
	if !task.Applied {
		lines = append(lines, "文件提案尚未全部应用。需要人工确认或处理审批记录中的原因；本回执不证明写入成功。")
	} else if task.WorkspaceID != a.wsID() || a.workspaceMode() == "ssh" {
		lines = append(lines, "应用记录显示已写入；当前工作区已变化或为远程环境，未进行本地字节读回验证。")
	} else {
		for _, f := range task.Files {
			if f.verifiedProject() {
				lines = append(lines, fmt.Sprintf("- %s 已写入并回读一致，%d 字节，SHA-256 %s。", proposalDisplayPath(f), f.Project.Size, f.VerifiedHash))
				continue
			}
			b, err := a.readAppliedProposalLocked(task, f)
			if err != nil {
				lines = append(lines, fmt.Sprintf("- `%s`：应用后读回失败：%v。", proposalDisplayPath(f), err))
				status = "failed"
			} else if string(b) != f.Content {
				lines = append(lines, fmt.Sprintf("- `%s`：应用后内容已变化，当前字节与提案不一致。", proposalDisplayPath(f)))
				status = "failed"
			} else {
				lines = append(lines, fmt.Sprintf("- `%s`：已实际写入并读回一致，%d 字节，SHA-256 `%x`。", proposalDisplayPath(f), len(b), sha256.Sum256(b)))
			}
		}
	}
	if task.Applied && task.Delivery != nil && task.Delivery.State == "pending_execution" {
		lines = append(lines, "\n前置文件已保存；目标制品尚未生成或核验。文件应用不等于制品交付，请继续实际执行与验收。")
	}
	content := "### 系统应用回执（模型回复后的实际状态）\n\n" + strings.Join(lines, "\n")
	setFileApplicationReceiptLocked(s, task, existing, status, content)
	if err := a.save(s); err != nil {
		task.Error = "应用回执保存失败：" + err.Error()
	}
}

func fileApplicationReceiptIndex(task *Task) int {
	for i, step := range task.Steps {
		if step.Name == "file_application_receipt" {
			return i
		}
	}
	return -1
}

func setFileApplicationReceiptLocked(s *Session, task *Task, existing int, status, content string) {
	step := Step{Name: "file_application_receipt", Status: status, Content: content}
	if existing >= 0 {
		old := task.Steps[existing].Content
		task.Steps[existing] = step
		for i := len(s.Messages) - 1; i >= 0; i-- {
			if s.Messages[i].Role == "assistant" && s.Messages[i].Content == old &&
				(s.Messages[i].SourceRunID == task.ID || s.Messages[i].SourceRunID == "") {
				s.Messages[i].Content = content
				break
			}
		}
	} else {
		task.Steps = append(task.Steps, step)
		s.Messages = append(s.Messages, Message{Role: "assistant", Content: content, SourceRunID: task.ID})
	}
}
