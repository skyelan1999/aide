package server

import (
	"crypto/sha256"
	"fmt"
	"path"
	"strings"
)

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
	existing := -1
	for i, step := range task.Steps {
		if step.Name == "file_application_receipt" {
			existing = i
			break
		}
	}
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
	step := Step{Name: "file_application_receipt", Status: status, Content: content}
	if existing >= 0 {
		old := task.Steps[existing].Content
		task.Steps[existing] = step
		for i := len(s.Messages) - 1; i >= 0; i-- {
			if s.Messages[i].Role == "assistant" && s.Messages[i].Content == old {
				s.Messages[i].Content = content
				break
			}
		}
	} else {
		task.Steps = append(task.Steps, step)
		s.Messages = append(s.Messages, Message{Role: "assistant", Content: content, SourceRunID: task.ID})
	}
	if err := a.save(s); err != nil {
		task.Error = "应用回执保存失败：" + err.Error()
	}
}
