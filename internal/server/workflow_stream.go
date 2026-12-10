package server

import (
	"context"
	"strings"
	"time"
)

// subscribeStream 订阅某任务的实时事件；返回 channel 与取消函数。
// 每 subscriber 一个带缓冲 channel（64），单用户本地场景下极少积压。
func (a *App) subscribeStream(taskID string) (<-chan streamEvent, func()) {
	ch := make(chan streamEvent, 64)
	a.eventMu.Lock()
	if a.eventSubs[taskID] == nil {
		a.eventSubs[taskID] = map[chan streamEvent]struct{}{}
	}
	a.eventSubs[taskID][ch] = struct{}{}
	a.eventMu.Unlock()
	return ch, func() {
		a.eventMu.Lock()
		if subs, ok := a.eventSubs[taskID]; ok {
			delete(subs, ch)
			if len(subs) == 0 {
				delete(a.eventSubs, taskID)
			}
		}
		a.eventMu.Unlock()
	}
}

// publishStream 非阻塞广播事件。发送与 finishStream 的关闭都在 eventMu 内进行，
// 保证不存在“向已关闭 channel 发送”的竞态；慢订阅者可能丢弃增量事件（缓冲 64），
// 但终态通过 channel close 可靠送达，最终状态仍由会话轮询兜底。
func (a *App) publishStream(taskID string, ev streamEvent) {
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	ev = a.coreEvents.append(taskID, ev)
	for ch := range a.eventSubs[taskID] {
		select {
		case ch <- ev:
		default:
		}
	}
}

// finishStream 任务终态：广播 status + done 后关闭并清理该任务的所有订阅。
// close(ch) 是不可被缓冲丢弃的终态信号；订阅者据此退出，不依赖 done 事件送达。
func (a *App) finishStream(taskID, status, errMsg string) {
	if status == "failed" && errMsg != "" {
		a.pushError("task-failed", "", taskID, errMsg)
	}
	a.eventMu.Lock()
	defer a.eventMu.Unlock()
	statusEvent := a.coreEvents.append(taskID, streamEvent{Event: "status", Status: status, Error: errMsg})
	doneEvent := a.coreEvents.append(taskID, streamEvent{Event: "done", Status: status})
	for ch := range a.eventSubs[taskID] {
		select {
		case ch <- statusEvent:
		default:
		}
		select {
		case ch <- doneEvent:
		default:
		}
		close(ch)
	}
	delete(a.eventSubs, taskID)
}

// ── #35 流式输出桥接：把 task 维度的 SSE 增量映射到 session 维度的 liveBroker ──

// beginLiveRun 标记某会话开始一轮运行：重置实时缓冲，并记录 taskID→sessionID 映射。
func (a *App) beginLiveRun(sessionID, taskID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if session := a.sessionLocked(sessionID); session == nil || session.Deleted {
		return
	}
	a.liveTaskMu.Lock()
	defer a.liveTaskMu.Unlock()
	if a.liveTaskSess == nil {
		a.liveTaskSess = map[string]string{}
	}
	// A replacement run also fences delayed deltas/finish events from its predecessor.
	for id, sid := range a.liveTaskSess {
		if sid == sessionID {
			delete(a.liveTaskSess, id)
		}
	}
	a.liveTaskSess[taskID] = sessionID
	a.liveBroker.Publish(sessionID, "", streamRunning)
}

// Deletion holds a.mu, then liveTaskMu; delta publication holds liveTaskMu
// through the broker write. No publisher may retain an ID across eviction.
func (a *App) forgetLiveSessionLocked(sessionID string) {
	a.liveTaskMu.Lock()
	defer a.liveTaskMu.Unlock()
	for taskID, sid := range a.liveTaskSess {
		if sid == sessionID {
			delete(a.liveTaskSess, taskID)
		}
	}
	a.liveBroker.Delete(sessionID)
}

func (a *App) publishLiveDelta(taskID, delta string) {
	a.liveTaskMu.RLock()
	defer a.liveTaskMu.RUnlock()
	if sessionID := a.liveTaskSess[taskID]; sessionID != "" {
		a.liveBroker.Publish(sessionID, delta, "")
	}
}

// liveSessionID 返回 taskID 所属会话 ID（进行中运行期间有效）。
func (a *App) liveSessionID(taskID string) string {
	a.liveTaskMu.RLock()
	defer a.liveTaskMu.RUnlock()
	return a.liveTaskSess[taskID]
}

// finishLiveRun 标记一轮运行终态并清理映射。cancelled→interrupted（保留已产出），failed→failed。
func (a *App) finishLiveRun(sessionID, taskID, taskStatus string) {
	a.liveTaskMu.Lock()
	defer a.liveTaskMu.Unlock()
	if sessionID == "" || a.liveTaskSess[taskID] != sessionID {
		return
	}
	delete(a.liveTaskSess, taskID)
	status := streamDone
	switch taskStatus {
	case "cancelled", "paused":
		status = streamInterrupted
	case "failed":
		status = streamFailed
	}
	a.liveBroker.Publish(sessionID, "", status)
}

// wrapSteer 给运行中插话/排队消息加上下文包装：模型刚以为回答结束，
// 裸 user 消息会被误判成全新话题，导致接不住上文。包装后明确告知这是
// 对上文的补充或调整，需承接前面已给出的内容继续作答。
func wrapSteer(content string) string {
	return "【你回答过程中用户插话】" + strings.TrimSpace(content) +
		"\n\n请把这条视为对上文的补充或调整，承接前面已经给出的内容继续作答，不要当作全新话题从头开始。"
}

// preservePendingSteersLocked moves accepted but unconsumed steering into the
// resumable conversation. Caller holds a.mu and the execute-owned channel is
// still open, so each message is transferred exactly once and in arrival order.
func (a *App) preservePendingSteersLocked(task *Task) {
	if task == nil || task.Steer == nil {
		return
	}
	for {
		select {
		case steer, ok := <-task.Steer:
			if !ok {
				return
			}
			if strings.TrimSpace(steer) != "" {
				task.CheckpointMessages = append(task.CheckpointMessages, Message{Role: "user", Content: wrapSteer(steer)})
			}
		default:
			return
		}
	}
}

// emptyNudgePrompt 在模型空响应（d 类）后注入，引导它基于已有工具结果直接收尾，
// 而不是再做无关的环境探测——这正是 dwg 长工具链最后“闭嘴”的根因。
func emptyNudgePrompt(attempt int) string {
	if attempt >= 2 {
		return "【系统提示】你又一次没有返回正文。请现在就用一段话面向用户总结：已经做了什么、产出在哪里、还差什么或建议下一步。不要再调用工具，直接输出结论。"
	}
	return "【系统提示】你刚刚这一轮没有返回任何正文，也没有继续调用工具。请基于上面已经完成的所有工具调用结果，直接给用户最终结论或产出；不要再做无关的环境探测。如果任务确实受环境限制无法完成，请如实说明卡在哪一步、建议用户怎么做。"
}

// 单轮响应可能含多个工具调用；按配置的轮数推导总调用预算，避免固定 24 次
// 把正常的远程排查误判成 SSH 挂死，同时防止单次响应无限派发。
func maxToolCallsForRounds(rounds int) int {
	if rounds < 1 {
		rounds = 60
	}
	if rounds*4 < 64 {
		return 64
	}
	return rounds * 4
}

// beginSteerRound 为当前模型轮次挂一个可被插话取消的句柄。取消只作用于本轮
// 流式请求，不结束整个任务：toolLoop 会把已生成的部分正文保留下来，再把插话
// 注入下一轮。
func (a *App) beginSteerRound(ctx context.Context, task *Task) (context.Context, context.CancelFunc) {
	roundCtx, cancel := context.WithCancel(ctx)
	a.mu.Lock()
	task.roundCancel = cancel
	task.roundStartedAt = time.Now().UTC().Format(time.RFC3339Nano)
	a.mu.Unlock()
	return roundCtx, cancel
}

func (a *App) endSteerRound(task *Task) {
	a.mu.Lock()
	task.roundCancel = nil
	task.roundStartedAt = ""
	a.mu.Unlock()
}

// steerRoundStart 返回本轮开始生成的时间，供插话打断时给保留的正文打时间戳。
func (a *App) steerRoundStart(task *Task) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return task.roundStartedAt
}

// cancelRoundLocked 中止当前流式请求；调用方必须已持有 a.mu。
// 插话已进入通道后才调用，保证“先登记、再打断”。
func cancelRoundLocked(task *Task) {
	if task.roundCancel != nil {
		task.roundCancel()
	}
}

// takeSteer 取出一条等待注入的插话；插话先于排队消息处理。
func takeSteer(task *Task) (string, bool) {
	if task.Steer == nil {
		return "", false
	}
	select {
	case steer := <-task.Steer:
		return steer, strings.TrimSpace(steer) != ""
	default:
		return "", false
	}
}
