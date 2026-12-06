// run-audit classifies Aide run records offline, without a provider or a
// running server. It exists so evaluation and release steps can replay what a
// run actually did (executions, applied files, failures, approval waits) and
// refuse to continue when the record is not deliverable.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
)

type sessionFile struct {
	ID    string  `json:"id"`
	Title string  `json:"title"`
	Runs  []runRec `json:"runs"`
}

type runRec struct {
	ID               string            `json:"id"`
	Status           string            `json:"status"`
	Error            string            `json:"error"`
	Applied          bool              `json:"applied"`
	Files            []json.RawMessage `json:"files"`
	ToolUses         []json.RawMessage `json:"toolUses"`
	Failures         int               `json:"failures"`
	ApprovalReviews  []json.RawMessage `json:"approvalReviews"`
	OrchestrationEvt []struct {
		Kind          string `json:"kind"`
		ElapsedMillis int64  `json:"elapsedMillis"`
		Outcome       string `json:"outcome"`
	} `json:"orchestrationEvents"`
}

type verdict struct {
	RunID            string `json:"runId"`
	Status           string `json:"status"`
	Class            string `json:"class"`
	Executions       int    `json:"executions"`
	Files            int    `json:"files"`
	Applied          bool   `json:"applied"`
	Failures         int    `json:"failures"`
	Approvals        int    `json:"approvals"`
	ApprovalWaitsMs  int64  `json:"approvalWaitsMs"`
	GatePass         bool   `json:"gatePass"`
	Reason           string `json:"reason"`
	DeclinedApproval int    `json:"declinedApprovals"`
}

const (
	classCompletedApplied   = "已应用"
	classCompletedNoWrite   = "已执行未落盘"
	classProposalUnapplied  = "提案未应用"
	classFailed             = "失败"
	classInterrupted        = "中断"
	classNoEffect           = "无执行"
	classStillRunning       = "未完成"
	classCompletedEmpty     = "空完成"
)

func classify(run runRec) verdict {
	v := verdict{
		RunID:      run.ID,
		Status:     run.Status,
		Executions: len(run.ToolUses),
		Files:      len(run.Files),
		Applied:    run.Applied,
		Failures:   run.Failures,
		Approvals:  len(run.ApprovalReviews),
	}
	for _, evt := range run.OrchestrationEvt {
		if evt.Kind == "approval_wait" {
			v.ApprovalWaitsMs += evt.ElapsedMillis
		}
	}
	switch run.Status {
	case "running", "awaiting_clarification", "awaiting_approval", "paused", "reviewing", "resumed":
		v.Class = classStillRunning
		v.Reason = "运行尚未结束，不能作为交付证据"
	case "failed":
		v.Class = classFailed
		v.Reason = firstLine(run.Error, "Run 失败")
	case "cancelled", "interrupted":
		v.Class = classInterrupted
		v.Reason = "用户或系统中断，未完成交付"
	default:
		switch {
		case v.Files > 0 && !v.Applied:
			v.Class = classProposalUnapplied
			v.Reason = "存在未应用的候选文件；盘上状态与运行结论不一致"
		case v.Files > 0 && v.Applied:
			v.Class = classCompletedApplied
			v.Reason = "候选项已应用到工作区"
		case v.Executions == 0 && v.Failures == 0:
			v.Class = classNoEffect
			v.Reason = "没有任何工具执行，也没有产生文件"
		case v.Executions == 0:
			v.Class = classCompletedEmpty
			v.Reason = "没有工具执行，只有失败记录"
		default:
			v.Class = classCompletedNoWrite
			v.Reason = "有工具执行，但未产生可应用文件"
		}
	}
	v.GatePass = gatePasses(v)
	return v
}

func gatePasses(v verdict) bool {
	if v.Class != classCompletedApplied && v.Class != classCompletedNoWrite {
		return false
	}
	return v.Failures == 0
}

func firstLine(text, fallback string) string {
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

func main() {
	var (
		sessionPath = flag.String("session", "", "Aide 会话 JSON 文件路径")
		runPrefix   = flag.String("run", "", "只审计 ID 前缀匹配的 Run；留空审计全部")
		asJSON      = flag.Bool("json", true, "输出 JSON 行")
		gate        = flag.Bool("gate", false, "任一被审计 Run 未通过回归门时以非零退出")
	)
	flag.Parse()
	if *sessionPath == "" {
		fmt.Fprintln(os.Stderr, "缺少 -session")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*sessionPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "读取会话失败:", err)
		os.Exit(2)
	}
	var session sessionFile
	if err := json.Unmarshal(raw, &session); err != nil {
		fmt.Fprintln(os.Stderr, "解析会话失败:", err)
		os.Exit(2)
	}
	selected := make([]runRec, 0, len(session.Runs))
	for _, run := range session.Runs {
		if *runPrefix == "" || strings.HasPrefix(run.ID, *runPrefix) {
			selected = append(selected, run)
		}
	}
	if len(selected) == 0 {
		fmt.Fprintln(os.Stderr, "没有匹配的 Run")
		os.Exit(2)
	}
	sort.SliceStable(selected, func(i, j int) bool { return selected[i].ID < selected[j].ID })
	failed := false
	for _, run := range selected {
		v := classify(run)
		if !v.GatePass {
			failed = true
		}
		if *asJSON {
			encoded, _ := json.Marshal(v)
			fmt.Println(string(encoded))
			continue
		}
		fmt.Printf("%s %s %-8s 执行=%d 文件=%d 应用=%v 失败=%d 审批=%d 等批=%ds 门=%v\n",
			shortID(v.RunID), v.Status, v.Class, v.Executions, v.Files, v.Applied, v.Failures, v.Approvals, v.ApprovalWaitsMs/1000, v.GatePass)
		if v.Reason != "" && !v.GatePass {
			fmt.Println("     ", v.Reason)
		}
	}
	if *gate && failed {
		os.Exit(1)
	}
}

func shortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}
