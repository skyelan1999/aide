package server

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// A plan records the model's working intent, not proof of execution or approval.
type AgentPlanItem struct {
	Step     string `json:"step"`
	Status   string `json:"status"`
	Evidence []int  `json:"evidence,omitempty"`
}

type AgentPlan struct {
	Seeded      bool            `json:"seeded,omitempty"` // Generated checklist until the first real plan update.
	Explanation string          `json:"explanation,omitempty"`
	Items       []AgentPlanItem `json:"items"`
}

var updatePlanTool = map[string]any{"type": "function", "function": map[string]any{
	"name":        "update_plan",
	"description": "Record and maintain the visible working plan for every task before doing other work, then update it as the current step changes. Put the approach and any needed validation in explanation; order concrete steps in plan. Status is your assessment, not execution proof or user approval. Evidence contains 1-based indices of existing task tool records. Mark blocked steps with a concrete reason in explanation; never invent a completed action.",
	"parameters": map[string]any{"type": "object", "properties": map[string]any{
		"explanation": map[string]any{"type": "string"},
		"plan": map[string]any{"type": "array", "minItems": 1, "maxItems": 12, "items": map[string]any{"type": "object", "properties": map[string]any{
			"step": map[string]any{"type": "string"}, "status": map[string]any{"type": "string", "enum": []string{"pending", "in_progress", "completed", "blocked"}},
			"evidence": map[string]any{"type": "array", "items": map[string]any{"type": "integer", "minimum": 1}},
		}, "required": []string{"step", "status"}}},
	}, "required": []string{"plan"}},
}}

// A focused request without update_plan cannot advance the synthetic
// checklist. Seeding it repeatedly requests the very same completion review.
// Carry the choice across checkpoints, leaving real plans and the evidence
// review after each new operation intact.
func (task *Task) seedInitialPlan(preview *ContextPreview) {
	if task.AgentPlan != nil {
		return
	}
	task.OmitDefaultPlan = (preview.fileFocused || preview.pluginLocating) && !requestToolNames(preview.Tools)["update_plan"]
	if task.OmitDefaultPlan {
		return
	}
	task.AgentPlan = &AgentPlan{Seeded: true, Explanation: "初始计划会随实际执行持续更新。", Items: []AgentPlanItem{
		{Step: "理解目标并确认必要输入", Status: "in_progress"},
		{Step: "执行用户要求的工作", Status: "pending"},
		{Step: "检查结果并汇报", Status: "pending"},
	}}
}

func modelLedWorkflow(task *Task) bool {
	if task.Mode != "workflow" || task.Strategy != "auto" || (task.WorkflowPhase != "" && task.WorkflowPhase != "auto") {
		return false
	}
	// Older paused tasks must finish the same fixed pipeline they started.
	for _, step := range task.Steps {
		if step.Name == "plan" || step.Name == "propose" || step.Name == "review" {
			return false
		}
	}
	return true
}

func (a *App) updateAgentPlan(task *Task, raw string) string {
	var in struct {
		Explanation string          `json:"explanation"`
		Plan        []AgentPlanItem `json:"plan"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return "错误：无效的计划参数"
	}
	if len(in.Plan) == 0 || len(in.Plan) > 12 || len([]rune(in.Explanation)) > 2000 {
		return "错误：计划须包含1至12项，说明不超过2000字"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	active := 0
	for i := range in.Plan {
		item := &in.Plan[i]
		item.Step = strings.TrimSpace(item.Step)
		if item.Step == "" || len([]rune(item.Step)) > 300 || len(item.Evidence) > 20 {
			return "错误：计划步骤或证据数量超限"
		}
		switch item.Status {
		case "in_progress":
			active++
		case "pending", "completed", "blocked":
		default:
			return "错误：无效的计划状态"
		}
		for _, id := range item.Evidence {
			if id < 1 || id > len(task.ToolUses) {
				return "错误：证据必须引用已有工具记录编号"
			}
		}
	}
	if active > 1 {
		return "错误：同一时间最多一个执行中的计划步骤"
	}
	if task.AgentPlan != nil {
		task.AgentPlan.Seeded = false
		task.AgentPlan.Explanation = in.Explanation
		task.AgentPlan.Items = in.Plan
	} else {
		task.AgentPlan = &AgentPlan{Explanation: in.Explanation, Items: in.Plan}
	}
	if session := a.approvalSessionLocked(task); session != nil {
		a.syncAgentPlanLocked(session, task)
		_ = a.save(session)
	}
	// Checkpoint callback persists this alongside the paired tool response.
	encoded, _ := json.Marshal(task.AgentPlan)
	return "计划已更新（模型评估，不代表文件已应用或操作已授权）：" + string(encoded)
}

// Count execution progress, excluding bookkeeping that cannot justify another
// completion review on its own. Called under a.mu with the task fields stable.
func agentReviewExecutionTool(tool string) bool {
	switch tool {
	case "update_plan", "research_status", "record_research_finding", "avatar_cue":
		return false
	default:
		return true
	}
}

func agentExecutionCount(task *Task) int {
	count := 0
	for _, use := range task.ToolUses {
		if agentReviewExecutionTool(use.Tool) {
			count++
		}
	}
	return count
}

func agentPendingFileApproval(task *Task) bool {
	for _, change := range task.Files {
		if !change.Applied || change.HistoryPending {
			return true
		}
	}
	return false
}

// Keep the persisted execution-count numbering intact, including legacy
// read_proposal records. Inspecting unchanged candidates is not new work that
// can resolve their application gate; a write or other actual operation is.
func agentUnreviewedProposalWork(task *Task) bool {
	count := 0
	for _, use := range task.ToolUses {
		if !agentReviewExecutionTool(use.Tool) {
			continue
		}
		count++
		if count > task.AgentReviewToolCount && use.Tool != "read_proposal" {
			return true
		}
	}
	return false
}

func agentReviewNeeded(task *Task) bool {
	count := agentExecutionCount(task)
	reviews := task.AgentReviewCount
	if task.AgentReviewDone && reviews == 0 {
		reviews = 1
	}
	unfinishedPlan := false
	// An unchanged starter checklist cannot add evidence on repeat reviews.
	// Keep the first review, real pending plans and any subsequent new work.
	if task.AgentPlan != nil && (!task.AgentPlan.Seeded || reviews == 0) {
		for _, item := range task.AgentPlan.Items {
			if item.Status == "pending" || item.Status == "in_progress" {
				unfinishedPlan = true
				break
			}
		}
	}
	newWork := count > 0 && (!task.AgentReviewDone || count > task.AgentReviewToolCount)
	if agentPendingFileApproval(task) {
		// Remaining steps may require the normal post-round file application.
		// Retain the initial review and reviews of new work, then yield to that
		// gate instead of spending the budget restating an unfinished plan.
		unfinishedPlan = false
		newWork = !task.AgentReviewDone || agentUnreviewedProposalWork(task)
	}
	return reviews < taskExecutionPolicy(task).CompletionReviews && (unfinishedPlan || newWork)
}

var deliveryRequestStart = regexp.MustCompile(`(?i)^\s*(?:(?:请|你|帮我|给我|直接|麻烦|现在|please|can you|could you)\s*)*(?:写|撰写|编写|生成|制作|创建|输出|整理|write\b|draft\b|create\b|generate\b|compose\b)`)
var deliveryPromiseStart = regexp.MustCompile(`(?i)^\s*(?:i['’]ll|i will|我(?:会|将|先|来|现在|这就|接下来))[\s\S]{0,90}(?:write\b|draft\b|create\b|generate\b|deliver\b|写|撰写|生成|制作|创建|交付|整理)`)

// A short, standalone promise is not the requested artifact. Keep this narrow:
// quotations, capability questions and actual multi-line deliverables are not
// completion failures merely because they mention future work.
func deliveryPromisedOnly(prompt, out string) bool {
	text := strings.TrimSpace(out)
	return len([]rune(text)) <= 600 && !strings.Contains(text, "\n") && deliveryRequestStart.MatchString(prompt) && deliveryPromiseStart.MatchString(text)
}

func agentReviewNeededForOutput(task *Task, out string) bool {
	if agentReviewNeeded(task) {
		return true
	}
	reviews := task.AgentReviewCount
	if task.AgentReviewDone && reviews == 0 {
		reviews = 1
	}
	return reviews < taskExecutionPolicy(task).CompletionReviews && deliveryPromisedOnly(task.Prompt, out)
}

// Persist the reviewed progress with the checkpoint. Work discovered during
// a review still needs a fresh review once it has been performed. Caller holds a.mu.
func (task *Task) beginAgentReview() {
	if task.AgentReviewDone && task.AgentReviewCount == 0 {
		task.AgentReviewCount = 1 // Legacy checkpoint compatibility.
	}
	task.AgentReviewDone = true
	task.AgentReviewCount++
	task.AgentReviewToolCount = agentExecutionCount(task)
}

// Compact factual ledger for a bounded model-owned completion decision. It does
// not choose a business action, grant permission, or hide failed tool results.
func (a *App) agentCompletionReview(task *Task) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var b strings.Builder
	pendingFiles := agentPendingFileApproval(task)
	instruction := taskExecutionPolicy(task).CompletionInstruction
	if !pendingFiles || instruction != defaultExecutionPolicy(0).CompletionInstruction {
		b.WriteString(instruction + "\n")
	}
	if pendingFiles {
		b.WriteString("【文件审批交接自检】本次检查的对象是提案是否已准备好提交独立审批。已有完整候选且下一步依赖落盘时，现在结束本阶段，简述候选与待验证项。文件应用审批在响应结束后开始；进入文件应用审批不表示用户总目标已完成。仅在已发现具体缺项时继续修改；读取旧磁盘版本或轮询待审状态都不能开始审批。\n")
	}
	goal := task.Prompt
	if !task.TerminalBenchBridgeRequired {
		goal = boundedEvidenceText(goal, 8000)
	}
	// A Harbor request is already byte-bounded at admission. Its acceptance
	// criteria may be at the very end, after the environment instructions.
	b.WriteString("原用户目标（本轮插话仍按前文生效）：" + goal + "\n")
	if task.AgentPlan != nil {
		p, _ := json.Marshal(task.AgentPlan)
		b.WriteString("当前计划：" + string(p) + "\n")
	}
	start := len(task.ToolUses) - 16
	if start < 0 {
		start = 0
	}
	for i := start; i < len(task.ToolUses); i++ {
		use := task.ToolUses[i]
		result := []rune(reviewResult(use))
		if len(result) > 400 {
			result = result[:400]
		}
		fmt.Fprintf(&b, "工具记录%d %s 参数：%s；返回：%s\n", i+1, use.Tool, boundedEvidenceText(use.Args, 1000), string(result))
	}
	b.WriteString("\n文件实际状态（计划状态不等于落盘状态）：\n")
	benchLedger := terminalBenchCompletionFileLedger(task)
	if len(task.Files) == 0 && benchLedger == "" {
		b.WriteString("无文件提案或落盘记录。\n")
	}
	for i, file := range task.Files {
		if i >= 20 {
			b.WriteString("……更多文件记录省略。\n")
			break
		}
		state := "待审批/未应用"
		if file.Applied {
			state = "已应用"
		}
		if file.HistoryPending {
			state += "；历史待处理"
		}
		path := file.Path
		if file.TargetPath != "" && file.TargetPath != path {
			path += " -> " + file.TargetPath
		}
		fmt.Fprintf(&b, "- %s：%s\n", path, state)
	}
	b.WriteString(benchLedger)
	b.WriteString("\n反思记录（只用于核对策略是否真正改变，不作为完成证据）：\n")
	for _, reflection := range task.Reflections {
		encoded, _ := json.Marshal(reflection)
		b.WriteString(boundedEvidenceText(string(encoded), 2400) + "\n")
	}
	b.WriteString("\n验证证据核对：只有真实工具回执能够证明命令执行和测试结果；read_file、update_plan、submit_file_proposals 或模型自述均不等于验证通过。按“原用户目标 → 实际修改 → 验证证据 → 未验证缺口”逐项核对，缺少对应成功回执时必须准确报告缺口。\n")
	if pendingFiles {
		b.WriteString("待验证事项留给落盘后的阶段。仅报告当前候选和实际验证范围，不得把待审文件称为已交付。")
		return b.String()
	}
	b.WriteString("\n实际来源与参数账本（早期记录仍保留，不以最近16条替代覆盖）：" + researchEvidenceReport(task.ToolUses, task.ResearchFindings) + "\n")
	b.WriteString("完整结果已在前文；本账本只展示最近16条的摘要，不代表其他资料已读取。\n")
	b.WriteString("若本轮实际生成了用户要求的文件，请在最终回复中提供相对于当前工作区的 Markdown 文件链接，如 [文件](项目目录/文件.step)，以便系统核查实际新产物；只有反引号文件名或路径不是可核查的交付链接。待审批候选仍不是磁盘文件，不得伪造链接或将其称为已交付。\n")

	b.WriteString("不要把本次自检当作新的用户请求。直接面向原用户交付所需结果，不叙述内部审核指令或账本流程。不要重复读取已有成功结果的同一文件来证明自己完成；只有用户要求复核、内容发生变化或现有读取不完整时才再次读取。若计划仍有未交付项，仅有正文写作而没有工具执行也应继续，不要为触发检查而凑调用。若文档/正文或计划尚未交付完，继续追加未完成部分，不要把简短摘要或继续承诺当作最终成果；已交付正文不重复。若确实完成或受阻，按真实结果更新计划状态，再准确报告结果及缺口。")
	return b.String()
}

func boundedEvidenceText(text string, limit int) string {
	r := []rune(text)
	if len(r) > limit {
		return string(r[:limit]) + "（摘要截断）"
	}
	return text
}

const modelLedInstruction = "你是 aide 的执行智能体。每个任务开始时都先给出简短、可见的有序计划，至少说明先做什么、当前做什么、之后做什么；调用 update_plan 保存它，再开始执行。任务简单时计划可以只有两三步，用户指定直接动作时把该动作列为第一步立即执行，但仍记录后续步骤。执行中依据真实情况更新当前步骤、调整或合并步骤。状态是你的评估，不代表操作成功或授权。不要为形式启动子智能体或要求用户改参数。已授权且必要的工作持续推进；只有确实缺少关键输入、遇到权限边界或用户指定审核关卡才暂停。用户插话修正当前目标时保留已完成工作，不重新起跑。每次工具结果返回后判断下一步；工具失败时选择合理替代路径，保留事实和缺口。用户明确指定阶段或审核关卡时遵守。文件写入仍使用提案和现有批准流程；未应用的提案不得写成已完成。遇到 Python 包、解释器版本或模型依赖缺失时，必须优先调用 install_python_dependencies 自救：在线包用 packages，项目指定 Python 3.x 时用 pythonVersion，任务子目录用 venvDir；大型依赖合理提高 timeoutSec。安装成功后立即实际 import、核对版本或做最小运行，再继续原任务。除用户明确禁止安装、真实网络/软件源持续不可用或包冲突无法解决外，不得把可安装依赖当作最终阻塞，不得伪造依赖、模型结果或验证。运行不可分割的模型等任务遇到内存预算不足时，先核对容器/宿主可用内存，再用 run_shell 的 memoryMiB 显式提高预算（最高 4864 MiB）；不得通过 setsid、脱离进程组等方式规避监控。不可分割且已有 checkpoint 的长任务超时，可用 timeoutSec 显式延长本次受管执行（最高 7200 秒），任务总截止时间和取消仍然生效，不得后台脱离规避超时。已下载到任务缓存的模型应通过固定 revision 对应的本地快照路径加载，或设置同一缓存目录并启用离线模式，避免重复下载。专用安装工具要求的导入/版本验证属于安装闭环，不是额外测试。仅在用户要求测试/验证时执行其他测试。计划完成状态是你的评估，最终结论须依据实际证据。"

const completionInstruction = "【任务收尾自检】请根据用户当前目标、插话、计划和本轮真实工具结果，自行判断任务是否已交付。若仍有授权内可完成的必要步骤，直接调用工具并修订计划；若已经完成或有实际阻塞，给出准确的最终结果与缺口。不得因为计划写completed就宣称执行成功。不得承诺下一步自动执行却结束。没有证据的检查写未验证。已发现、与当前目标相关且可访问的真实来源链接，应在授权范围内现在读取；不得用预判无结果代替访问，也不得把其留作需要用户再次同意的下一轮。区分“已读范围未找到”与“官方不公开”，不能声称全部渠道已查尽。PDF必须依据本轮元数据报告页码、截断和缺页，不根据章节猜测省略未读页；参数测量条件缺失时不得宣称已足够校准仿真。历史助手声称的已读/已执行不是工具证据。收尾检查次数遵守当前执行策略，仅在新增实际执行记录或计划仍有未交付项时再次检查；纯正文任务不要求凑工具调用。不要求额外测试或泛泛确认。\n"
