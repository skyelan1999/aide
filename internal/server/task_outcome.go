package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Outcome cards are projections of durable task records. A model plan, a file
// proposal, a returned tool result and a verification report remain distinct.
type outcomeFile struct {
	Source        string `json:"source,omitempty"`
	TargetPath    string `json:"targetPath,omitempty"`
	Path          string `json:"path"`
	State         string `json:"state"`
	BeforeHash    string `json:"beforeHash"`
	ProposedHash  string `json:"proposedHash"`
	ProposedBytes int    `json:"proposedBytes"`
}
type outcomeExecution struct {
	ID        string `json:"id"`
	Index     int    `json:"index"`
	Tool      string `json:"tool"`
	Who       string `json:"who,omitempty"`
	State     string `json:"state"`
	Digest    string `json:"digest"`
	Preview   string `json:"preview"`
	Truncated bool   `json:"truncated"`
}
type outcomeWriteTarget struct {
	Path           string `json:"path"`
	Execution      string `json:"execution"`
	Digest         string `json:"digest"`
	ResultRecorded bool   `json:"resultRecorded"`
	State          string `json:"state"`
}
type outcomeReport struct {
	Title     string `json:"title"`
	Content   string `json:"content"`
	Evidence  string `json:"evidence"`
	State     string `json:"state"`
	Truncated bool   `json:"truncated"`
}
type outcomeSystemReceipt struct {
	ID        string `json:"id"`
	State     string `json:"state"`
	Content   string `json:"content"`
	Digest    string `json:"digest"`
	Truncated bool   `json:"truncated"`
}

func outcomeReceiptDigest(step Step) string {
	b, _ := json.Marshal([]string{step.Name, step.Status, step.Content})
	return hash(b)
}

func outcomeDigest(use ToolUse) string {
	b, _ := json.Marshal([]string{use.Tool, use.Args, use.Result})
	return hash(b)
}

// Saved public chat stages are previews, not new execution/verification evidence.
// Retain the latest bounded window, but bind all saved stages in the digest.
type outcomeOutputSegment struct {
	ID        string `json:"id"`
	Index     int    `json:"index"`
	Round     int    `json:"round"`
	Content   string `json:"content"`
	Digest    string `json:"digest"`
	Truncated bool   `json:"truncated"`
}

func outcomeStagePreviews(segments []OutputSegment) ([]outcomeOutputSegment, string) {
	raw, _ := json.Marshal(segments)
	rows := []outcomeOutputSegment{}
	budget := 32000
	for i := len(segments) - 1; i >= 0 && len(rows) < 100 && budget > 0; i-- {
		segment := segments[i]
		if strings.TrimSpace(segment.Content) == "" {
			continue
		}
		text, truncated := outcomeText(segment.Content, min(8000, budget))
		budget -= len([]rune(text))
		rows = append(rows, outcomeOutputSegment{ID: segment.ID, Index: i + 1, Round: segment.Round, Content: text, Digest: hash([]byte(segment.Content)), Truncated: truncated})
	}
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows, hash(raw)
}

func outcomeText(s string, n int) (string, bool) {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]), true
	}
	return s, false
}

// shellRedirectionTargets extracts only explicit, standalone > and >> shell
// redirection tokens. These are command-declared destinations, never proof
// that a file exists or that its content was saved.
func shellRedirectionTargets(command string) []string {
	var tokens []string
	var word strings.Builder
	flush := func() {
		if word.Len() > 0 {
			tokens = append(tokens, word.String())
			word.Reset()
		}
	}
	quote := byte(0)
	escaped := false
	for i := 0; i < len(command); i++ {
		c := command[i]
		if escaped {
			word.WriteByte(c)
			escaped = false
			continue
		}
		if quote == '\'' {
			if c == '\'' {
				quote = 0
			} else {
				word.WriteByte(c)
			}
			continue
		}
		if quote == '"' {
			switch c {
			case '"':
				quote = 0
			case '\\':
				escaped = true
			default:
				word.WriteByte(c)
			}
			continue
		}
		switch {
		case c == '\\':
			escaped = true
		case c == '#' && word.Len() == 0:
			// In POSIX shells an unquoted # at the beginning of a word
			// starts a comment through the end of this command line.
			for i+1 < len(command) && command[i+1] != '\n' {
				i++
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '>':
			flush()
			if i+1 < len(command) && command[i+1] == '>' {
				tokens = append(tokens, ">>")
				i++
			} else {
				tokens = append(tokens, ">")
			}
		case c == ' ' || c == '\t' || c == '\r' || c == '\n' || c == ';' || c == '|':
			flush()
		case c == '&':
			flush()
			tokens = append(tokens, "&")
		default:
			word.WriteByte(c)
		}
	}
	flush()
	seen := map[string]bool{}
	targets := []string{}
	for i := 0; i+1 < len(tokens); i++ {
		if tokens[i] != ">" && tokens[i] != ">>" {
			continue
		}
		path := tokens[i+1]
		// `2>&1` redirects to another descriptor, not to a file path.
		if path == "" || path == "&" || strings.HasPrefix(path, "&") || seen[path] {
			continue
		}
		seen[path] = true
		targets = append(targets, path)
	}
	return targets
}

func outcomeWriteTargets(uses []ToolUse, start, end int) []outcomeWriteTarget {
	start = min(start, len(uses))
	end = min(end, len(uses))
	if end < start {
		return nil
	}
	var targets []outcomeWriteTarget
	for i := start; i < end; i++ {
		use := uses[i]
		if use.Tool != "run_shell" {
			continue
		}
		var args struct {
			Command string `json:"command"`
		}
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			continue
		}
		for _, path := range shellRedirectionTargets(args.Command) {
			targets = append(targets, outcomeWriteTarget{Path: path, Execution: fmt.Sprintf("E%04d", i+1), Digest: outcomeDigest(use), ResultRecorded: use.Result != "", State: "command_redirection_unverified"})
		}
	}
	return targets
}
func outcomeOffset(r *http.Request, key string) (int, error) {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return 0, nil
	}
	n, e := strconv.Atoi(raw)
	if e != nil || n < 0 {
		return 0, errors.New("invalid " + key)
	}
	return n, nil
}
func (a *App) outcomeTaskSnapshot(sessionID, runID string) (*Task, int, string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.outcomeTaskSnapshotLocked(sessionID, runID)
}

// Callers already holding a.mu must use the same detached projection as reads.
func (a *App) outcomeTaskSnapshotLocked(sessionID, runID string) (*Task, int, string, error) {
	s := a.sessionLocked(sessionID)
	if s == nil || s.Deleted {
		return nil, 0, "", errors.New("任务不存在")
	}
	for _, run := range s.Runs {
		if run == nil || run.ID != runID {
			continue
		}
		// Copy only the inputs this projection uses. Never expose request snapshots,
		// checkpoint prompts, live approval channels, or model credentials.
		t := &Task{ID: run.ID, Mode: run.Mode, Prompt: run.Prompt, Status: run.Status, Created: run.Created, WorkspaceID: run.WorkspaceID, Error: run.Error, Applied: run.Applied, ExecutionSequence: run.ExecutionSequence}
		t.Files = append([]Change(nil), run.Files...)
		if run.RecoveryContinuation != nil {
			b, _ := json.Marshal(run.RecoveryContinuation)
			_ = json.Unmarshal(b, &t.RecoveryContinuation)
			t.RecoveryContinuation.Note = ""
		}
		t.Attachments = append([]Attachment(nil), run.Attachments...)
		t.Steers = append([]SteerMsg(nil), run.Steers...)
		t.Commands = append([]string(nil), run.Commands...)
		t.ToolUses = append([]ToolUse(nil), run.ToolUses...)
		t.Steps = append([]Step(nil), run.Steps...)
		for i := range t.Steps {
			t.Steps[i].OutputSegments = append([]OutputSegment(nil), run.Steps[i].OutputSegments...)
		}
		for _, pair := range []struct{ src, dst any }{
			{run.ApprovalReviews, &t.ApprovalReviews},
			{run.ReleaseReceipts, &t.ReleaseReceipts},
			{run.ResearchFindings, &t.ResearchFindings},
			{run.ToolExecutionIntents, &t.ToolExecutionIntents},
		} {
			b, _ := json.Marshal(pair.src)
			_ = json.Unmarshal(b, pair.dst)
		}
		// Outcome needs uncertain identities, not private plan arguments,
		// dependency text or proposal payloads. Detach only these summaries.
		for _, plan := range run.PluginPlans {
			if plan == nil {
				continue
			}
			copy := &PluginExecutionPlan{ID: plan.ID}
			for _, node := range plan.Nodes {
				if node.State == "uncertain" {
					n := PluginPlanNode{pluginPlanNodeSpec: pluginPlanNodeSpec{ID: node.ID, Tool: node.Tool}, State: node.State}
					for _, check := range node.EffectChecks {
						check.Evidence = "" // Evidence stays in its owning session, not outcome exports.
						n.EffectChecks = append(n.EffectChecks, check)
					}
					copy.Nodes = append(copy.Nodes, n)
				}
			}
			if len(copy.Nodes) > 0 {
				t.PluginPlans = append(t.PluginPlans, copy)
			}
		}
		if run.AgentPlan != nil {
			b, _ := json.Marshal(run.AgentPlan)
			_ = json.Unmarshal(b, &t.AgentPlan)
		}
		return t, s.Number, s.Title, nil
	}
	return nil, 0, "", errors.New("任务不存在")
}
func taskOutcomeProjection(task *Task, sessionID string, number int, title string, fileOffset, executionOffset, limit int) map[string]any {
	var continuation *TaskRecoveryContinuation
	if task.RecoveryContinuation != nil {
		b, _ := json.Marshal(task.RecoveryContinuation)
		_ = json.Unmarshal(b, &continuation)
		continuation.Note = ""
	}
	files := []outcomeFile{}
	uses := []outcomeExecution{}
	reports := []outcomeReport{}
	receipts := []outcomeSystemReceipt{}
	gaps := []string{}
	applied := 0
	unknown := []ToolExecutionIntent{}
	operatorChecks := []map[string]any{}
	for _, intent := range task.ToolExecutionIntents {
		if intent.State != "completed" {
			unknown = append(unknown, intent)
		}
	}
	// Recovery retires transient dispatch intents, but uncertain graph effects
	// remain an outcome gap until explicitly reconciled, including resumed runs.
	knownUnknown := map[string]bool{}
	for _, intent := range unknown {
		knownUnknown[intent.CallID] = true
	}
	if task.RecoveryContinuation != nil {
		for _, call := range task.RecoveryContinuation.Calls {
			if !knownUnknown[call.ID] {
				unknown = append(unknown, ToolExecutionIntent{CallID: call.ID, Tool: call.Tool, State: "dispatched"})
				knownUnknown[call.ID] = true
			}
		}
	}
	for _, plan := range task.PluginPlans {
		if plan == nil {
			continue
		}
		for _, node := range plan.Nodes {
			id := plan.ID + "/" + node.ID
			for _, check := range node.EffectChecks {
				operatorChecks = append(operatorChecks, map[string]any{"callId": id, "conclusion": check.Conclusion, "recordedAt": check.RecordedAt, "source": check.Source, "digest": check.Digest})
			}
			if node.State == "uncertain" && !knownUnknown[id] {
				unknown = append(unknown, ToolExecutionIntent{CallID: id, Tool: node.Tool, State: "dispatched"})
				knownUnknown[id] = true
			}
		}
	}
	for _, f := range task.Files {
		if f.Applied || task.Applied {
			applied++
		}
	}
	fEnd := min(len(task.Files), fileOffset+limit)
	for i := min(fileOffset, len(task.Files)); i < fEnd; i++ {
		f := task.Files[i]
		state := "proposed"
		if f.Applied || task.Applied {
			state = "application_recorded"
		}
		if f.HistoryPending {
			state = "saved_history_pending"
		}
		files = append(files, outcomeFile{Source: f.Source, TargetPath: f.TargetPath, Path: f.Path, State: state, BeforeHash: f.BaseHash, ProposedHash: hash([]byte(f.Content)), ProposedBytes: len(f.Content)})
	}
	eEnd := min(len(task.ToolUses), executionOffset+limit)
	for i := min(executionOffset, len(task.ToolUses)); i < eEnd; i++ {
		u := task.ToolUses[i]
		preview, truncated := outcomeText(u.Result, 1200)
		state := "result_recorded"
		if u.Result == "" {
			state = "no_result"
		}
		uses = append(uses, outcomeExecution{fmt.Sprintf("E%04d", i+1), i + 1, u.Tool, u.Who, state, outcomeDigest(u), preview, truncated})
	}
	writeTargets := outcomeWriteTargets(task.ToolUses, executionOffset, eEnd)
	allWriteTargets := outcomeWriteTargets(task.ToolUses, 0, len(task.ToolUses))
	for i, u := range task.ToolUses {
		if u.Tool != "record_verification" {
			continue
		}
		var args struct{ Title, Content string }
		_ = json.Unmarshal([]byte(u.Args), &args)
		title, _ := outcomeText(args.Title, 300)
		content, truncated := outcomeText(args.Content, 2400)
		state := "report_submitted"
		if u.Result == "" {
			state = "no_result"
		}
		reports = append(reports, outcomeReport{title, content, fmt.Sprintf("E%04d", i+1), state, truncated})
	}
	for i, step := range task.Steps {
		if step.Name != "file_application_receipt" {
			continue
		}
		content, truncated := outcomeText(step.Content, 2400)
		receipts = append(receipts, outcomeSystemReceipt{fmt.Sprintf("S%04d", i+1), step.Status, content, outcomeReceiptDigest(step), truncated})
	}
	if len(reports) == 0 {
		gaps = append(gaps, "没有验证报告记录；任务完成不代表验收通过")
	}
	if applied > 0 {
		gaps = append(gaps, "已应用标记是历史记录，未重新读取当前文件确认其仍与提案一致")
	}
	if len(task.Commands) > 0 {
		gaps = append(gaps, "建议命令不属于执行证据；实际返回记录见执行列表")
	}
	if len(unknown) > 0 {
		gaps = append(gaps, "存在未取得持久化结果的调用；不得自动重放有副作用操作")
	}
	if continuation != nil && continuation.HookWarning {
		gaps = append(gaps, "已按操作者决定继续后续工作；早期后台调用或 Hook 效果仍未确认")
	}
	if len(allWriteTargets) > 0 {
		gaps = append(gaps, "命令中存在 shell 输出重定向目标线索；未据此确认文件存在或内容已保存，需单独读回复核")
	}
	if task.Error != "" {
		gaps = append(gaps, task.Error)
	}
	outputs := []map[string]any{}
	for _, step := range task.Steps {
		if step.Name == "file_application_receipt" {
			continue
		}
		var segments []outcomeOutputSegment
		var segmentDigest string
		if task.Mode == "chat" && step.Name == "chat" && len(step.OutputSegments) > 0 {
			segments, segmentDigest = outcomeStagePreviews(step.OutputSegments)
		}
		if step.Content == "" && len(segments) == 0 {
			continue
		}
		text, truncated := outcomeText(step.Content, 8000)
		output := map[string]any{"name": step.Name, "status": step.Status, "content": text, "truncated": truncated, "digest": hash([]byte(step.Content))}
		if segmentDigest != "" {
			output["segments"] = segments
			output["segmentsTotal"] = len(step.OutputSegments)
			output["segmentsOmitted"] = len(step.OutputSegments) - len(segments)
			output["segmentsDigest"] = segmentDigest
		}
		outputs = append(outputs, output)
	}
	goal, goalTruncated := outcomeText(task.Prompt, 20000)
	return map[string]any{
		"version": 1, "taskId": task.ID, "sessionId": sessionID, "sessionNumber": number, "sessionTitle": title, "workspaceId": task.WorkspaceID, "created": task.Created, "status": task.Status, "mode": task.Mode, "goal": goal, "goalTruncated": goalTruncated, "goalDigest": hash([]byte(task.Prompt)), "plan": task.AgentPlan, "goalContract": task.GoalContract,
		"inputs": map[string]any{"attachments": task.Attachments, "steers": task.Steers}, "outputs": outputs,
		"summary":        map[string]any{"files": len(task.Files), "applicationRecords": applied, "writeTargets": len(allWriteTargets), "executions": len(task.ToolUses), "verificationReports": len(reports), "systemReceipts": len(receipts), "findings": len(task.ResearchFindings), "unknownOutcomes": len(unknown)},
		"systemReceipts": receipts, "systemReceiptNote": "系统应用回执记录应用后的检查及其限制，不等于当前文件复核或完整产品验收；completed也可能记录待人工审批或远程未读回，请查看原文",
		"files": files, "writeTargets": writeTargets, "writeTargetNote": "来自已记录 run_shell 参数中的显式 > 或 >> 重定向；只是命令目标线索，不证明写入或当前文件内容。", "executions": uses, "verification": reports, "findings": task.ResearchFindings, "suggestedCommands": task.Commands, "unknownCalls": unknown, "gaps": gaps,
		"approvals": dedupeApprovalReviews(task.ApprovalReviews), "approvalNote": "审批记录仅证明当时的决策及匹配依据，不证明执行成功；最多保留最近50条，旧记录可能缺少来源字段；同一决定的重复记录已合并展示",
		"release":              taskReleaseProjection(task.ReleaseReceipts),
		"operatorChecks":       operatorChecks,
		"recoveryContinuation": continuation,
		"page":                 map[string]any{"fileNext": fEnd, "filesMore": fEnd < len(task.Files), "executionNext": eEnd, "executionsMore": eEnd < len(task.ToolUses), "limit": limit},
		"journal":              map[string]any{"sequence": task.ExecutionSequence, "url": "/api/sessions/" + url.PathEscape(sessionID) + "/runs/" + url.PathEscape(task.ID) + "/journal", "note": "执行日志为独立记录；工具结果可由证据编号读取原文与摘要"},
	}
}

// Bind every page to the complete visible projection, including changes to
// existing records that do not advance the execution journal sequence.
func outcomeSnapshotDigest(task *Task, sessionID string, number int, title string) string {
	projection := taskOutcomeProjection(task, sessionID, number, title, 0, 0, max(1, max(len(task.Files), len(task.ToolUses))))
	delete(projection, "page")
	b, _ := json.Marshal(projection)
	return hash(b)
}

func (a *App) taskOutcomeAPI(w http.ResponseWriter, r *http.Request) {
	task, number, title, err := a.outcomeTaskSnapshot(r.PathValue("id"), r.PathValue("run"))
	if err != nil {
		fail(w, 404, err)
		return
	}
	f, e := outcomeOffset(r, "fileOffset")
	if e != nil {
		fail(w, 400, e)
		return
	}
	x, e := outcomeOffset(r, "executionOffset")
	if e != nil {
		fail(w, 400, e)
		return
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		limit, e = strconv.Atoi(raw)
		if e != nil || limit < 1 || limit > 500 {
			fail(w, 400, errors.New("limit 必须为1–500"))
			return
		}
	}
	// Clamp before addition so attacker-controlled offsets cannot overflow.
	f = min(f, len(task.Files))
	x = min(x, len(task.ToolUses))
	digest := outcomeSnapshotDigest(task, r.PathValue("id"), number, title)
	if expected := r.URL.Query().Get("snapshot"); expected != "" && expected != digest {
		fail(w, 409, errors.New("成果记录已更新，请重新加载；旧页与新页不能混合"))
		return
	}
	projection := taskOutcomeProjection(task, r.PathValue("id"), number, title, f, x, limit)
	projection["snapshot"] = digest
	jsonOut(w, 200, projection)
}
func (a *App) taskOutcomeEvidenceAPI(w http.ResponseWriter, r *http.Request) {
	task, _, _, err := a.outcomeTaskSnapshot(r.PathValue("id"), r.PathValue("run"))
	if err != nil {
		fail(w, 404, err)
		return
	}
	if strings.HasPrefix(r.PathValue("evidence"), "S") {
		index, err := strconv.Atoi(strings.TrimPrefix(r.PathValue("evidence"), "S"))
		if err != nil || index < 1 || index > len(task.Steps) || task.Steps[index-1].Name != "file_application_receipt" {
			fail(w, 404, errors.New("系统回执编号不存在"))
			return
		}
		step := task.Steps[index-1]
		digest := outcomeReceiptDigest(step)
		if expected := r.URL.Query().Get("digest"); expected != "" && expected != digest {
			fail(w, 409, errors.New("证据记录已变化，请重新打开成果舱"))
			return
		}
		jsonOut(w, 200, map[string]any{"id": fmt.Sprintf("S%04d", index), "index": index, "tool": step.Name, "source": "system", "state": step.Status, "result": step.Content, "digest": digest, "note": "历史系统应用回执；查看原文中的检查范围，不推断当前文件或产品验收通过"})
		return
	}
	index, err := strconv.Atoi(strings.TrimPrefix(r.PathValue("evidence"), "E"))
	if err != nil || index < 1 || index > len(task.ToolUses) {
		fail(w, 404, errors.New("证据编号不存在"))
		return
	}
	use := task.ToolUses[index-1]
	digest := outcomeDigest(use)
	if expected := r.URL.Query().Get("digest"); expected != "" && expected != digest {
		fail(w, 409, errors.New("证据记录已变化，请重新打开成果舱"))
		return
	}
	jsonOut(w, 200, map[string]any{"id": fmt.Sprintf("E%04d", index), "index": index, "tool": use.Tool, "who": use.Who, "args": use.Args, "result": use.Result, "digest": digest, "note": "原始工具返回，不等于独立验证成功"})
}
