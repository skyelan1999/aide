package server

import (
	"path"
	"strings"
)

// ToolExecutionProfile 是单个工具在一次工具批次中的执行画像。
//
// 这张表是唯一事实来源：readOnlyTool()（工具结果的只读/写入分类）和
// parallelReadOnlyToolBatchEligible()（只读并发判定）都从这里派生，避免
// 两处各自手写一份名单后逐渐漂移。
//
// 新增工具默认不在表里，也就是“串行 + 副作用未知”。只有显式登记并写清
// 各字段之后，工具才会获得并发执行资格——这比默认并行安全。
type ToolExecutionProfile struct {
	// ReadOnly 声明工具不产生工作区/配置副作用，只观察现有状态。
	// 决定 ToolResult.SideEffect 是 "read" 还是 "write"/"unknown"。
	ReadOnly bool
	// ParallelReadOnly 允许该工具进入只读并发批次。
	// 必须与 MaxParallel > 0、非空 AllowedWorkspaceModes 同时成立才生效。
	ParallelReadOnly bool
	// MaxParallel 是该工具在同一批次内的并发上限；<=0 表示不参与并发。
	// 整批还受 maxParallelReadOnlyToolCalls 约束，单工具上限只会更严。
	MaxParallel int
	// AllowedWorkspaceModes 列出允许并发执行的工作区模式。
	// 未登记的模式（例如 "ssh"）一律退回串行。
	AllowedWorkspaceModes []string
	// ValidateParallelArgs 拒绝不适合并发执行的参数组合（例如越界路径、
	// 空查询、非 DOCX 目标）。nil 表示任何合法 JSON 对象都可并发。
	ValidateParallelArgs func(map[string]any) bool
}

// 并发上限取值依据：本地文件读取是纯 IO、无共享可变状态，收到整批上限；
// 语义检索每次都要在批次内共享一份 TF-IDF 语料（内存与 CPU 都更贵），
// 压低到 3；DOCX 结构解析会起解析器进程、正文检索要遍历目录树，取 4。
//
// remote（ssh/sftp）只读为什么仍不进并发批次：
//  1. “是否可复用客户端”不是障碍：sftpRead/sftpList 每次调用各自 exec 一个
//     sftp 客户端进程（transfer_stream_fs.go、ssh_sftp_batch.go），并不共享
//     客户端对象，只有 OpenSSH ControlMaster 控制套接字是共享的。
//  2. 真正的竞争面在主会话生命周期：sftpBatch 的传输失败路径会调用
//     resetSSHMasterIfUnchanged 重建 master，此时同一 master 上正在读的兄弟
//     调用会拿到 “SSH 连接配置已变化” 或 broken pipe。数据不会被写坏
//     （只读），但并发读会变成随机失败，属于可用性回退。
//  3. 仓库内只有 ssh 命令 stub fixture（ssh_session_reliability_test.go），
//     没有可复现的并发 sftp 集成夹具，无法用测试钉住“并发读 + master 重建”。
//
// 结论：等有夹具能覆盖上述路径再放开 remote 只读；在那之前
// AllowedWorkspaceModes 只登记 "local"。放开的方式是把远端工具条目的模式
// 列表改成 {"local","ssh"} 并配一个较低上限（建议 4）+ 并发用例。
var toolExecutionProfiles = map[string]ToolExecutionProfile{
	// 本地只读，参数无条件可并发。
	"read_file": {
		ReadOnly:              true,
		ParallelReadOnly:      true,
		MaxParallel:           10,
		AllowedWorkspaceModes: []string{"local"},
	},
	"list_files": {
		ReadOnly:              true,
		ParallelReadOnly:      true,
		MaxParallel:           10,
		AllowedWorkspaceModes: []string{"local"},
	},
	"search_text": {
		// 故意不标记 ReadOnly：历史上 readOnlyTool() 不含 search_text，
		// 它的 ToolResult.SideEffect 因此是 "unknown"。本批只做并发收敛，
		// 不顺手改副作用分类，避免把行为变化混进这次改造。
		ParallelReadOnly:      true,
		MaxParallel:           4,
		AllowedWorkspaceModes: []string{"local"},
	},
	"docx_structure": {
		ReadOnly:              true,
		ParallelReadOnly:      true,
		MaxParallel:           4,
		AllowedWorkspaceModes: []string{"local"},
		ValidateParallelArgs:  validParallelDocxPath,
	},
	"semantic_search": {
		ReadOnly:              true,
		ParallelReadOnly:      true,
		MaxParallel:           3,
		AllowedWorkspaceModes: []string{"local"},
		ValidateParallelArgs:  validParallelSemanticQuery,
	},

	// 只读但保持串行：这些工具要么依赖会话/全局状态、要么输出体量与耗时
	// 都不适合成批放大，目前没有并发收益证据，先按串行登记。
	"document_search":  {ReadOnly: true},
	"list_sources":     {ReadOnly: true},
	"search_sessions":  {ReadOnly: true},
	"get_session":      {ReadOnly: true},
	"goal-status":      {ReadOnly: true},
	"todo-list":        {ReadOnly: true},
	"plan-review":      {ReadOnly: true},
	"feedback-summary": {ReadOnly: true},
	"subagent-report":  {ReadOnly: true},
	"workflow-status":  {ReadOnly: true},
}

func validParallelDocxPath(args map[string]any) bool {
	p, _ := args["path"].(string)
	return safePath(p) == nil && strings.EqualFold(path.Ext(p), ".docx")
}

func validParallelSemanticQuery(args map[string]any) bool {
	query, _ := args["query"].(string)
	return strings.TrimSpace(query) != ""
}

// toolExecutionProfileOf 返回工具画像；未登记的工具得到零值画像，
// 即“非只读、不可并发”。
func toolExecutionProfileOf(name string) ToolExecutionProfile {
	return toolExecutionProfiles[name]
}

func (p ToolExecutionProfile) allowsWorkspaceMode(mode string) bool {
	for _, allowed := range p.AllowedWorkspaceModes {
		if allowed == mode {
			return true
		}
	}
	return false
}

// parallelEligible 判断该工具能否以给定参数进入只读并发批次。
func (p ToolExecutionProfile) parallelEligible(mode string, args map[string]any) bool {
	if !p.ReadOnly && !p.ParallelReadOnly {
		return false
	}
	if !p.ParallelReadOnly || p.MaxParallel <= 0 {
		return false
	}
	if !p.allowsWorkspaceMode(mode) {
		return false
	}
	if p.ValidateParallelArgs == nil {
		return true
	}
	return p.ValidateParallelArgs(args)
}

// toolBatchSemaphores 为一批调用建立按工具计的并发配额。
//
// 只为真正参与并发、且本批出现多次的工具建信号量：单次调用不需要配额，
// 未登记的工具保持串行（不建配额也就不会被这里放大）。
func toolBatchSemaphores(calls []ToolCall) map[string]chan struct{} {
	counts := make(map[string]int, len(calls))
	for _, call := range calls {
		counts[call.Function.Name]++
	}
	limits := make(map[string]chan struct{}, len(counts))
	for name, count := range counts {
		profile := toolExecutionProfileOf(name)
		if !profile.ParallelReadOnly || profile.MaxParallel <= 0 || count < 2 {
			continue
		}
		limits[name] = make(chan struct{}, profile.MaxParallel)
	}
	return limits
}
