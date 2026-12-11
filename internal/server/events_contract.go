package server

// 本文件冻结 run 维度与全局维度的扇出接缝（proposals/p0-1-interface-inventory.md §5B）。
//
// 现在只到“接缝”这一层：投递语义已收进 internal/events（非阻塞、终态关闭、让位投递），
// 订阅表仍由 App + eventMu 持有——因此这里的方法都不得持 a.mu，只能持 eventMu。
// 这样做是因为订阅表是 server 的私有状态（多个测试与 SSE 端点直接读写它），
// 把锁一起搬出会改变既成事实的锁序（a.mu → eventMu，反向嵌套会死锁）。
//
// 尚未纳入本接缝（留给下一片）：
//   - Replay(taskID, afterSeq, limit)：seq 生成与持久化日志必须同实现，属 coreEventJournal；
//   - 通道元素类型仍是未导出的 streamEvent（36 字段，含 CoreItem/OutputSegment/AvatarCue），
//     用它作为公开接口的参数要求先决定这三个嵌套类型的归属；
//   - 全局通道载荷仍是带前缀的字符串（sessions:/approval:/file-apply-followup:/
//     output-rate:/runtime-stopping:），类型化为 GlobalNotice 会改动 SSE 端点的分派。
type RunEvents interface {
	publishStream(taskID string, ev streamEvent)
	subscribeStream(taskID string) (<-chan streamEvent, func())
	finishStream(taskID, status, errMsg string)
}

type GlobalEvents interface {
	broadcastSessionsChanged(sessionID string)
	broadcastApprovalPolicy()
	broadcastFileApplyFollowup(sessionID string)
}

var (
	_ RunEvents    = (*App)(nil)
	_ GlobalEvents = (*App)(nil)
)
