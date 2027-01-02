package server

import (
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"
	"time"
)

// The plugin exposes a single union of properties in the tool schema, but
// accepts only the fields belonging to the chosen design operation.
const projectBatchHelp = "同一 PP 文件的分次提案不会自动合并。先用 pp_open 的 designView=versions 核对版本，再把全部节点放进一次 pp_update 的 designOperations 数组，reason 仅放顶层。同一草稿的 expectedRevision 从当前版本逐项递增，例如版本 3 的三次编辑依次传 3、4、5。"

const projectDesignHelp = projectBatchHelp + "inspect 用 JSON Pointer，maxChars 不超过 8192，不与普通分页参数混用。" +
	"基于已有方案建分支用 createScheme，字段为 action、id（新方案 ID）、name、branch、parentSchemeId、expectedRevision（父方案版本），可选 author、versionRule。勿传 schemeId 或 template。" +
	"编辑已有草稿用 action、schemeId、expectedRevision（从该草稿版本逐项递增）。setMarkdown 另传 nodeId、markdown，putNode 另传 node（id、parentId、kind、title、slug、markdown）。这两项都不传 author。"

func projectDesignErrorHint(pluginID, tool string, args map[string]any, message string) string {
	if pluginID == "professional-project" && tool == "pp_update" && args["designOperations"] != nil {
		if strings.Contains(message, "方案版本已变化") {
			return message + "\n" + projectBatchHelp
		}
		if strings.Contains(message, "无效的方案操作") {
			return message + "\n" + projectDesignHelp
		}
	}
	return message
}

// A named PP attachment supplies the target, never the instruction to edit it.
var projectEditAction = regexp.MustCompile(`(?i)(更新|修改|编辑|补充|完善|写入|写回|新增|添加|新建|创建|保存|调整|撰写|编写|\b(?:update|edit|modify|write|add|save)\b)`)
var projectSubject = regexp.MustCompile(`(?i)方案|节点|正文|项目|排期|任务|里程碑|依赖|工期|资源|附件中|附件里|该文件|这个文件|\b(?:project|scheme|node|schedule|tasks?)\b`)
var projectContentGoal = regexp.MustCompile(`(?i)主节点|子节点|节点内容|正文|简报|文档内容|子模块|架构图|流程图|markdown|\b(?:brief|body|nodes?|diagram)\b`)
var projectEditNoun = regexp.MustCompile(`(?i)^(?:更新|修改|编辑|保存|调整|新增)(?:记录|日志|历史|时间|说明|情况|列表|了什么|了哪些)|^(?:update|edit|change)s?\s+(?:history|log)\b`)
var projectBranchOnly = regexp.MustCompile(`(?i)(?:仅|只)(?:需|需要)?(?:建|创建|新建)(?:一个)?(?:方案|草稿)?分支|(?:暂不|不要|无需|不)(?:再)?(?:动|改|写|修改|更新|编辑)(?:原|任何)?(?:节点|正文|内容)|\bonly (?:create|make) (?:a )?(?:branch|draft)\b`)
var projectUnfinished = regexp.MustCompile(`(?i)尚未完成的部分|(?:正文|节点|简报|内容|修改|变更|更新|任务|写入|写回|交付).{0,18}(?:尚未|仍未|还未|未能|无法|未完成|未写入|未保存|未落盘)|(?:无法|未能|尚未|仍未|还未|不能|未提供|缺少).{0,12}(?:写回|写入|提交修改|保存|完成更新|pp_update)|(?:cannot|could not|unable to|failed to|not yet) (?:update|save|write|submit|complete)|(?:update|changes|content|work) (?:is |are )?(?:incomplete|not (?:saved|written|finished))`)

func attachedProjectEdit(task *Task) bool {
	if len(task.Attachments) != 1 || task.Attachments[0].Directory || !strings.EqualFold(path.Ext(task.Attachments[0].Path), ".pp") {
		return false
	}
	prompt := task.Prompt
	if approvalNoWrite.MatchString(prompt) || fileDeliveryAction.MatchString(prompt) || !projectSubject.MatchString(prompt) {
		return false
	}
	for _, action := range projectEditAction.FindAllStringIndex(prompt, -1) {
		prefix := strings.TrimSpace(prompt[:action[0]])
		if !projectIntentQuestion.MatchString(prefix) && !projectIntentNegation.MatchString(prefix) && !projectEditNoun.MatchString(prompt[action[0]:]) {
			return true
		}
	}
	return false
}

// A continuation can propose an edit only to the one verified output. These
// constraints survive checkpoints. They do not replace live permission checks.
type projectFollowup struct {
	Path      string `json:"path"`
	Source    string `json:"source,omitempty"`
	Digest    string `json:"digest"`
	Scheme    string `json:"scheme,omitempty"`
	NeedsEdit bool   `json:"needsEdit,omitempty"`
}

func (p projectFollowup) selector() string {
	if p.Source == "" {
		return "workspace"
	}
	return "source:" + p.Source
}

func (p projectFollowup) matchesSource(source string) bool {
	return source == p.selector() || source == p.Source
}

// Parse the compact change summary, never instructions embedded in the file.
type projectReviewChange struct{ Field, Scheme, Node string }

func projectReviewChanges(file Change) []projectReviewChange {
	_, body, ok := strings.Cut(file.Content, "\n")
	var review struct{ Changes []projectReviewChange }
	if !ok || json.Unmarshal([]byte(body), &review) != nil {
		return nil
	}
	return review.Changes
}

func branchOnlyScheme(file Change) string {
	changes := projectReviewChanges(file)
	if len(changes) != 1 {
		return ""
	}
	change := changes[0]
	if change.Field == "createScheme" || change.Field == "nextRevision" {
		return change.Scheme
	}
	return ""
}

func projectContentPending(scheme, prompt string) bool {
	return scheme != "" && projectContentGoal.MatchString(prompt) && !projectBranchOnly.MatchString(prompt) && !approvalNoWrite.MatchString(prompt)
}

func projectApplyScope(s *Session, parent *Task) (*projectFollowup, bool) {
	if s == nil || s.Deleted || parent == nil || !parent.Applied || len(parent.Files) != 1 || !fileApplyNeedsPPReader(parent) {
		return nil, false
	}
	f := parent.Files[0]
	if !f.verifiedProject() || !f.validProjectProposal() || f.HistoryPending {
		return nil, false
	}
	chain := approvalTurnChain(s, parent)
	if len(chain) == 0 {
		return nil, false
	}
	root := chain[len(chain)-1]
	if !sameApprovalScope(parent, root) || root.TerminalBenchBridgeRequired || root.AssistantManaged || root.ParentTaskID != "" {
		return nil, false
	}
	if len(root.Attachments) > 0 {
		if len(root.Attachments) != 1 || root.Attachments[0].Directory || root.Attachments[0].Path != f.Path || root.Attachments[0].Source != f.Source {
			return nil, false
		}
	}
	if !attachedProjectEdit(root) && !requestsProjectFile(root.Prompt) {
		return nil, false
	}
	p := &projectFollowup{Path: f.Path, Source: f.Source, Digest: f.VerifiedHash, Scheme: branchOnlyScheme(f)}
	p.NeedsEdit = projectContentPending(p.Scheme, root.Prompt)
	if p.Scheme == "" && parent.ProjectFollowup != nil {
		p.Scheme = parent.ProjectFollowup.Scheme
	}
	prompt, restriction := approvalTurnText(s, chain)
	if !p.NeedsEdit || restriction != "" || approvalNoWrite.MatchString(prompt) || projectBranchOnly.MatchString(prompt) || taskToolDenied(parent, "pp_update") || taskToolDenied(parent, "pp_open") || taskToolDenied(root, "pp_update") {
		return p, false
	}
	for _, use := range parent.ToolUses {
		if use.Who == "sub" || use.Tool != "pp_update" {
			continue
		}
		// The plugin result wraps one structured receipt in a human-readable message.
		var receipt struct{ State, Path, FileSource string }
		start := strings.IndexByte(use.Result, '{')
		if start < 0 || json.NewDecoder(strings.NewReader(use.Result[start:])).Decode(&receipt) != nil ||
			receipt.State != "pending_approval" || receipt.Path != p.Path || !p.matchesSource(receipt.FileSource) {
			continue
		}
		var args struct{ Path, FileSource, SavePath, SaveSource string }
		if json.Unmarshal([]byte(use.Args), &args) == nil && args.Path == p.Path && args.SavePath == p.Path &&
			p.matchesSource(args.FileSource) && (args.SaveSource == "" || p.matchesSource(args.SaveSource)) {
			return p, true
		}
	}
	return p, false
}

func priorProjectAnswer(s *Session, parent *Task) string {
	chain := approvalTurnChain(s, parent)
	if len(chain) == 0 {
		return ""
	}
	root := chain[len(chain)-1]
	index := approvalRunIndex(s, root.ID)
	if index <= 0 || len(root.Attachments) != 1 {
		return ""
	}
	prev := s.Runs[index-1]
	if prev == nil || !sameApprovalScope(prev, root) || prev.Status != "completed" || prev.Model != root.Model || len(prev.Attachments) != 1 || prev.Attachments[0] != root.Attachments[0] {
		return ""
	}
	for i := len(prev.Steps) - 1; i >= 0; i-- {
		if step := prev.Steps[i]; step.Name == "chat" && step.Status == "completed" {
			return boundedFileApplyText(step.Content, 4500)
		}
	}
	return ""
}

// Use the digest to identify the applied bytes, and the freshly read pp365
// version (not the digest or pre-apply version) for remote optimistic locking.
func (p projectFollowup) readback(uses []ToolUse) (version string, writable bool) {
	for i := len(uses) - 1; i >= 0; i-- {
		u := uses[i]
		if u.Tool != "pp_open" || u.Who == "sub" {
			continue
		}
		var receipt struct {
			Path, FileSource, ContentSHA256 string
			PP365                           *struct {
				Hash     string
				Writable bool
			}
		}
		if json.Unmarshal([]byte(u.Result), &receipt) != nil || receipt.Path != p.Path || !p.matchesSource(receipt.FileSource) || receipt.ContentSHA256 != p.Digest {
			return "", false
		}
		if receipt.PP365 != nil {
			return receipt.PP365.Hash, receipt.PP365.Writable
		}
		return p.Digest, true
	}
	return "", false
}

func (a *App) checkProjectFollowupCall(task *Task, name string, args map[string]any) error {
	p := task.ProjectFollowup
	if p == nil || (name != "pp_open" && name != "pp_update") {
		return nil
	}
	if a.pluginOwnerOf(name) != "professional-project" {
		return errors.New("PP 续接工具归属已变化")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	session := a.approvalSessionLocked(task)
	if session == nil || session.Deleted || task.FileAppliedFrom == "" || taskToolDenied(task, name) {
		return errors.New("当前任务没有有效的项目续接权限")
	}
	chain := approvalTurnChain(session, task)
	if len(chain) < 2 || !sameApprovalScope(chain[1], task) || len(chain[1].Files) != 1 {
		return errors.New("无法核实原始落盘记录")
	}
	f := chain[1].Files[0]
	if !f.verifiedProject() || f.HistoryPending || f.VerifiedHash != p.Digest || f.Path != p.Path || f.Source != p.Source || task.WorkspaceID != a.wsID() || task.WorkspaceRev != a.wsRevision {
		return errors.New("PP 项目或工作区已变化，请重新核对")
	}
	if p.Source != "" {
		src, binding, err := a.proposalSourceLocked(p.Source)
		if err != nil || binding != f.Binding || sourceProposalPath(src, p.Path) != f.TargetPath {
			return errors.New("PP 原引用权限或绑定已变化，请重新核对")
		}
	}
	source, _ := args["fileSource"].(string)
	if args["path"] != p.Path || !p.matchesSource(source) || args["project"] != nil {
		return errors.New("PP 续接只能读取已核验的原项目和来源")
	}
	args["fileSource"] = p.selector()
	if name == "pp_open" {
		return nil
	}
	intent, reason := approvalTurnText(session, chain)
	if !p.NeedsEdit || reason != "" || approvalNoWrite.MatchString(intent) || projectBranchOnly.MatchString(intent) || taskToolDenied(chain[1], name) {
		return errors.New("原任务或用户补充要求不允许继续修改")
	}
	if args["savePath"] != p.Path || (args["saveSource"] != nil && args["saveSource"] != p.selector() && args["saveSource"] != p.Source) {
		return errors.New("PP 续接仅可为同一来源的原路径提交新提案")
	}
	version, writable := p.readback(task.ToolUses)
	if !writable || version == "" || args["expectedHash"] != version {
		return errors.New("请先 pp_open 核对原版本与写权限，expectedHash 使用本轮 pp365.hash 或本地 contentSHA256")
	}
	args["saveSource"] = p.selector()
	ops, _ := args["designOperations"].([]any)
	if len(ops) == 0 || args["management"] != nil || args["changes"] != nil {
		return errors.New("请仅用 designOperations 补充已创建草案的节点内容")
	}
	for _, raw := range ops {
		op, _ := raw.(map[string]any)
		action, _ := op["action"].(string)
		if op["schemeId"] != p.Scheme || !projectContentAction(action) {
			return errors.New("项目续接仅支持补充指定草稿的正文、节点和图表，勿重复建分支")
		}
	}
	return nil
}

func projectContentAction(action string) bool {
	return action == "setMarkdown" || action == "putNode" || action == "createDiagram" || action == "putDiagram"
}

// Check the staged output too. An implicit fork by the plugin must not satisfy
// a request to finish the already approved draft.
func (p projectFollowup) accepts(f Change) bool {
	if !p.NeedsEdit || p.Scheme == "" || f.Applied || f.HistoryPending || f.Path != p.Path || f.Source != p.Source ||
		f.BaseHash != p.Digest || f.Project == nil || !f.validProjectProposal() || f.Project.SHA256 == p.Digest {
		return false
	}
	changes := projectReviewChanges(f)
	for _, change := range changes {
		if change.Scheme != p.Scheme || !projectContentAction(change.Field) {
			return false
		}
	}
	return len(changes) > 0
}

func (p projectFollowup) delivery(task *Task, out string) *TaskDelivery {
	d := &TaskDelivery{State: "missing", Kind: "file", CheckedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	version, _ := p.readback(task.ToolUses)
	if version == "" {
		d.Reason = "尚未用 pp_open 回读并核对已落盘的同一项目版本"
		return d
	}
	for _, f := range task.Files {
		if p.accepts(f) {
			d.State, d.Reason = "pending_approval", "后续项目修改已形成新提案，等待审批"
			return d
		}
	}
	if p.NeedsEdit || projectUnfinished.MatchString(out) {
		d.Reason = "已核验上一次落盘，但原请求仍有内容未写入，尚无后续项目提案"
		if taskToolDenied(task, "pp_update") {
			d.Reason = "已回读项目，仍有未写入的内容。本轮无 pp_update 权限，请核对原项目权限后继续"
		}
		return d
	}
	d.State, d.Artifacts = "delivered", []string{proposalDisplayPath(Change{Source: p.Source, Path: p.Path})}
	return d
}
