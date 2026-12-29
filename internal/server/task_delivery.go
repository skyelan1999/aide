package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Delivery is evidence about an output, separate from the executor's status.
// Plans, proposed writes and model assertions never create verified artifacts.
var errDeliveryIncomplete = errors.New("交付未完成")

type TaskDelivery struct {
	State     string   `json:"state"` // delivered, pending_approval, pending_execution, missing
	Kind      string   `json:"kind"`
	Artifacts []string `json:"artifacts,omitempty"`
	Reason    string   `json:"reason,omitempty"`
	CheckedAt string   `json:"checkedAt"`
}

var artifactLink = regexp.MustCompile(`!?\[[^\]\n]*\]\(<?([^\s<>\)]+)>?\)`)
var artifactExtension = regexp.MustCompile(`(?i)\b(png|jpe?g|webp|mp4|mp3|wav|pdf|docx|xlsx|pptx|dxf|stl|step|stp|zip|mxl)\b`)
var fileDeliveryAction = regexp.MustCompile(`(?i)(生成|制作|创建|导出|保存|输出|交付|generate|create|export|save|deliver).{0,60}\b(png|jpe?g|webp|mp4|mp3|wav|pdf|docx|xlsx|pptx|dxf|stl|step|stp|zip|mxl)\b`)
var projectFileAction = regexp.MustCompile(`(?i)(梳理成|整理成|做成|写成|写到|填入|补充|生成|制作|创建|更新|修改|编写|撰写|写入|保存|导出|输出|交付|完善|写|create|update|edit|write|save|export|deliver)[^\n。！？]{0,60}?\bpp\b`)
var projectFileBeforeAction = regexp.MustCompile(`(?i)\.pp\b[^\n。！？]{0,35}?(更新|修改|补充|完善|写入|保存|update|edit|write|save)`)
var projectToolTarget = regexp.MustCompile(`(?i)^(插件|技能|工具|代码|接口|协议|plugin\b|tool\b|api\b)`)
var projectIntentNegation = regexp.MustCompile(`(?i)(不要|不用|无需|不|禁止|不得|别|停止|取消|do not\s*|don't\s*|stop\s*|cancel\s*)$`)
var projectIntentQuestion = regexp.MustCompile(`(?i)(如何|怎么|怎样|是否|how to\s*)$`)

// A read-back often names a file such as PP交付验收.pp. Ignore action-like
// words inside that name, but retain explicit writes elsewhere in the request.
var projectReadIntent = regexp.MustCompile(`(?i)只读|只查|读取|查阅|查询|查看|核对|回读|不写入|read[- ]?only|\bread\b`)
var projectNameOrNoun = regexp.MustCompile(`(?i)^(交付(验收|物|概览|记录|状态|报告|日报|周报|月报|进度)|delivery|deliverable)`)

// PP is a native project file. A mention of the plugin alone does not request
// a file, so require an action that names the format as its output or target.
func requestsProjectFile(prompt string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(prompt))
	for _, prefix := range []string{"不要", "不用", "无需", "停止", "取消", "别", "do not", "don't", "stop", "cancel"} {
		if strings.HasPrefix(trimmed, prefix) {
			return false
		}
	}
	read := projectReadIntent.MatchString(prompt)
	for _, match := range projectFileAction.FindAllStringIndex(prompt, -1) {
		if read && projectNameOrNoun.MatchString(prompt[match[0]:]) {
			continue
		}
		prefix := strings.TrimSpace(prompt[:match[0]])
		if projectIntentNegation.MatchString(prefix) || projectIntentQuestion.MatchString(prefix) {
			continue
		}
		if !projectToolTarget.MatchString(strings.TrimSpace(prompt[match[1]:])) {
			return true
		}
	}
	if mediaCodeRequest.MatchString(prompt) {
		return false
	}
	for _, match := range projectFileBeforeAction.FindAllStringSubmatchIndex(prompt, -1) {
		prefix := strings.TrimSpace(prompt[:match[2]])
		if !projectIntentNegation.MatchString(prefix) && !projectIntentQuestion.MatchString(prefix) {
			return true
		}
	}
	return false
}

func proposalMatchesRequestedArtifact(prompt, filePath string) bool {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(filePath)), ".")
	if ext == "" {
		return false
	}
	if ext == "jpg" {
		ext = "jpeg"
	}
	if ext == "stp" {
		ext = "step"
	}
	for _, requested := range artifactExtension.FindAllString(strings.ToLower(prompt), -1) {
		if requested == "jpg" {
			requested = "jpeg"
		}
		if requested == "stp" {
			requested = "step"
		}
		if requested == ext {
			return true
		}
	}
	return false
}

func requiredDeliveryKind(prompt string) string {
	for _, prefix := range []string{"不要", "不用", "停止", "取消", "别生成", "do not", "don't", "stop", "cancel"} {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(prompt)), prefix) {
			return ""
		}
	}
	if kind := generationIntent(prompt); kind != "" {
		return kind
	}
	if requestsProjectFile(prompt) {
		return "file"
	}
	if fileDeliveryAction.MatchString(prompt) && !mediaCodeRequest.MatchString(prompt) && artifactExtension.MatchString(prompt) {
		return "file"
	}
	return ""
}

type deliveryWorkspace struct {
	root     *os.Root
	id       string
	revision uint64
	dataPath string
	remote   bool
}

func (a *App) deliveryWorkspaceLocked() deliveryWorkspace {
	return deliveryWorkspace{a.workspace, a.wsID(), a.wsRevision, a.dataPath, a.workspaceMode() == "ssh"}
}

// Caller holds a.mu. Runtime checkTaskDelivery uses an immutable snapshot so
// bounded hashing does not hold the application's global lock.
func (a *App) inspectTaskDeliveryLocked(task *Task, out string) *TaskDelivery {
	return a.deliveryWorkspaceLocked().inspect(task, out)
}

func (scope deliveryWorkspace) inspect(task *Task, out string) *TaskDelivery {
	if task.ProjectFollowup != nil {
		return task.ProjectFollowup.delivery(task, out)
	}
	prompt := taskMediaPrompt(task)
	project := requestsProjectFile(prompt) || attachedProjectEdit(task)
	kind := requiredDeliveryKind(prompt)
	if kind == "" && project {
		kind = "file"
	}
	if task.MediaGeneration != nil {
		kind = task.MediaGeneration.Kind
	} else if native := generationModelOutput(task.Model); native != "" {
		kind = native
	}
	if kind == "" {
		return nil
	}
	d := &TaskDelivery{State: "missing", Kind: kind, CheckedAt: time.Now().UTC().Format(time.RFC3339Nano), Reason: "尚无格式匹配且能验证由本任务新建、修改或写入的交付文件"}
	seen := map[string]bool{}
	remaining := int64(deliveryBaselineReadBytes)
	pathEntries := deliveryBaselineEntries
	for _, m := range artifactLink.FindAllStringSubmatch(out, 32) {
		u, err := url.Parse(m[1])
		if err != nil || u.IsAbs() || u.Host != "" || u.RawQuery != "" || u.Fragment != "" {
			continue
		}
		p := u.Path
		if safePath(p) != nil || !utf8.ValidString(p) || scope.root == nil || scope.remote {
			continue
		}
		if ok, _ := canAccessMemory(scope.dataPath, callerAide, filepath.Join(scope.root.Name(), p), opRead); !ok {
			continue
		}
		f, info, err := openDeliveryFile(scope.root, p)
		if err != nil {
			continue
		}
		b, readErr := io.ReadAll(io.LimitReader(f, 512))
		if readErr != nil || info.Size() == 0 {
			f.Close()
			continue
		}
		valid := true
		switch kind {
		case "image":
			valid = strings.HasPrefix(http.DetectContentType(b), "image/")
		case "video":
			valid = strings.EqualFold(filepath.Ext(p), ".mp4") && mediaFileMatches(b, "mp4")
		case "file":
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")
			valid = false
			if project {
				valid = ext == "pp" && validProjectFileReader(f, info.Size())
			} else {
				for _, requested := range artifactExtension.FindAllString(strings.ToLower(prompt), -1) {
					if requested == ext {
						valid = true
					}
				}
			}
		case "speech":
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")
			valid = (ext == "mp3" || ext == "wav") && mediaFileMatches(b, ext)
		}
		if valid && !seen[p] && scope.deliveryIsCurrent(task, p, f, info, &remaining, &pathEntries) {
			if strings.EqualFold(filepath.Ext(p), ".mxl") && !validCompressedMusicXML(f, info.Size(), &remaining) {
				f.Close()
				continue
			}
			after, statErr := f.Stat()
			linked, linkErr := scope.root.Lstat(p)
			if statErr == nil && linkErr == nil && os.SameFile(info, after) && os.SameFile(info, linked) &&
				after.Size() == info.Size() && after.ModTime().Equal(info.ModTime()) {
				d.Artifacts = append(d.Artifacts, p)
				seen[p] = true
			}
		}
		f.Close()
	}
	if len(d.Artifacts) > 0 {
		d.State = "delivered"
		d.Reason = ""
		return d
	}
	for _, f := range task.Files {
		// A source proposal (for example a STEP generator) must reach the
		// ordinary approval flow before checking for the final artifact. Its
		// extension does not need to match the requested output format.
		if !f.Applied {
			if project && (!strings.EqualFold(filepath.Ext(f.Path), ".pp") || !f.validProjectProposal()) {
				continue
			}
			d.State = "pending_approval"
			d.Reason = "文件修改仍是待审批提案"
			return d
		}
	}
	// #969: preparation files need normal approval before they can produce a
	// final-format artifact. This handoff is not proof of artifact delivery.
	// Native media keeps its separate generation/provenance rules.
	if kind == "file" && !project {
		for _, f := range task.Files {
			if !f.Applied && !f.HistoryPending && strings.TrimSpace(f.Content) != "" {
				d.State = "pending_approval"
				d.Reason = "前置文件修改仍待正常审批；目标格式的制品尚未生成或核验"
				return d
			}
		}
	}
	return d
}

func proposalMatchesDeliveryFormat(task *Task, kind, p string) bool {
	if kind != "file" {
		return true // Preserve existing native media proposal finalization.
	}
	prompt := task.Prompt
	if task.MediaPrompt != "" {
		prompt = task.MediaPrompt
	}
	if task.ProjectFollowup != nil || requestsProjectFile(prompt) || attachedProjectEdit(task) {
		return strings.EqualFold(filepath.Ext(p), ".pp")
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")
	for _, requested := range artifactExtension.FindAllString(strings.ToLower(prompt), -1) {
		if requested == ext {
			return true
		}
	}
	return false
}

func (a *App) checkTaskDelivery(task *Task, out string) error {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	a.mu.Lock()
	scope := a.deliveryWorkspaceLocked()
	owner := a.approvalSessionLocked(task)
	snapshot := &Task{Prompt: task.Prompt, MediaPrompt: task.MediaPrompt, Model: task.Model,
		WorkspaceID: task.WorkspaceID, WorkspaceRev: task.WorkspaceRev, DeliveryBaseline: task.DeliveryBaseline,
		Files: append([]Change(nil), task.Files...)}
	snapshot.Attachments = append([]Attachment(nil), task.Attachments...)
	if task.ProjectFollowup != nil {
		snapshot.ProjectFollowup = task.ProjectFollowup
		snapshot.ToolUses = append([]ToolUse(nil), task.ToolUses...)
	}
	if task.MediaGeneration != nil {
		generation := *task.MediaGeneration
		snapshot.MediaGeneration = &generation
	}
	a.mu.Unlock()
	d := scope.inspect(snapshot, out)
	a.mu.Lock()
	defer a.mu.Unlock()
	stable := scope.root == a.workspace && scope.id == a.wsID() && scope.revision == a.wsRevision && scope.dataPath == a.dataPath && scope.remote == (a.workspaceMode() == "ssh") &&
		task.WorkspaceID == snapshot.WorkspaceID && task.WorkspaceRev == snapshot.WorkspaceRev &&
		task.ProjectFollowup == snapshot.ProjectFollowup && slices.Equal(task.Attachments, snapshot.Attachments) &&
		(task.ProjectFollowup == nil || slices.Equal(task.ToolUses, snapshot.ToolUses)) &&
		task.Prompt == snapshot.Prompt && task.MediaPrompt == snapshot.MediaPrompt && task.DeliveryBaseline == snapshot.DeliveryBaseline &&
		generationModelOutput(task.Model) == generationModelOutput(snapshot.Model) && len(task.Files) == len(snapshot.Files)
	if stable {
		for i := range task.Files {
			stable = stable && task.Files[i] == snapshot.Files[i]
		}
	}
	if task.MediaGeneration == nil || snapshot.MediaGeneration == nil {
		stable = stable && task.MediaGeneration == nil && snapshot.MediaGeneration == nil
	} else {
		left, right := task.MediaGeneration, snapshot.MediaGeneration
		stable = stable && left.Kind == right.Kind && left.Asset == right.Asset && left.Identity == right.Identity && left.RequestHash == right.RequestHash
	}
	if owner != nil {
		stable = stable && !owner.Deleted && a.approvalSessionLocked(task) == owner
	}
	if !stable {
		return fmt.Errorf("%w：工作区或任务证据已变化，请重新检查交付", errDeliveryIncomplete)
	}
	task.Delivery = d
	if d != nil && d.State != "delivered" {
		if d.State == "pending_approval" {
			hasContent := false
			for _, f := range snapshot.Files {
				if !f.Applied && strings.TrimSpace(f.Content) != "" {
					hasContent = true
					break
				}
			}
			// file: a real content proposal is a normal approval handoff, but
			// an empty placeholder must not bypass the final-artifact gate.
			// Native media: empty proposals keep the original approval handoff,
			// while a real proposal never substitutes generation/provenance.
			if hasContent == (d.Kind == "file") {
				return nil
			}
		}
		return fmt.Errorf("%w：%s；已有记录保留，请检查产物或继续当前任务，不能把执行承诺作为完成", errDeliveryIncomplete, d.Reason)
	}
	return nil
}

// Called by the existing proposal application path, not by model assertions.
func (a *App) finalizeProposalDeliveryLocked(task *Task) {
	if task.Delivery == nil || task.Delivery.State != "pending_approval" || !task.Applied {
		return
	}
	d := &TaskDelivery{State: "missing", Kind: task.Delivery.Kind, Reason: "提案已应用，尚未验证交付文件", CheckedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	remaining := int64(deliveryBaselineReadBytes)
	invalidMXL, invalidProject := false, false
	for _, f := range task.Files {
		if !proposalMatchesDeliveryFormat(task, d.Kind, f.Path) {
			d.State = "pending_execution"
			d.Reason = "前置文件已保存；目标制品尚未生成或核验，需要继续实际执行与验收"
			continue
		}
		if f.verifiedProject() {
			if projectContentPending(branchOnlyScheme(f), task.Prompt) {
				d.State, d.Reason = "pending_execution", "项目分支已建立，用户要求的内容仍需续接写入并回读"
				continue
			}
			d.Artifacts = append(d.Artifacts, proposalDisplayPath(f))
			continue
		}
		b, err := a.readAppliedProposalLocked(task, f)
		if err != nil || len(b) == 0 || string(b) != f.Content {
			continue
		}
		if strings.EqualFold(filepath.Ext(f.Path), ".pp") && !validProjectFile(b) {
			invalidProject = true
			continue
		}
		// An exact readback proves the write, not that a binary score is valid.
		// Use the same bounded format check as linked artifact delivery.
		if strings.EqualFold(filepath.Ext(f.Path), ".mxl") && !validCompressedMusicXML(bytes.NewReader(b), int64(len(b)), &remaining) {
			invalidMXL = true
			continue
		}
		d.Artifacts = append(d.Artifacts, proposalDisplayPath(f))
	}
	if len(d.Artifacts) > 0 {
		d.State = "delivered"
		d.Reason = ""
	} else if invalidProject {
		d.State = "pending_execution"
		d.Reason = "文件已保存，但未通过 PP 格式和完整性检查"
	} else if invalidMXL {
		d.State = "pending_execution"
		d.Reason = "文件已保存，但未通过压缩 MusicXML 格式验证，尚未交付有效乐谱"
	} else if d.State == "missing" {
		d.Reason = "前置源码提案已应用，目标制品尚未执行或验证"
	}
	task.Delivery = d
	if d.State == "delivered" {
		task.DeliveryBaseline = nil
	}
}
