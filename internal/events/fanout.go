// Package events 提供事件扇出的纯内核：非阻塞投递、终态关闭、控制事件的让位投递。
//
// 它刻意不含锁，也不持有订阅表：调用方（internal/server 的 App）用既有的
// eventMu 保护自己的 map，然后把 map 交给这里的函数操作。这样做的原因是
// 订阅表本身是 server 的私有状态（测试与 SSE 端点直接读写它），把锁一起搬出来
// 会改变既成事实的锁序；先只把"投递语义"收敛成一份实现。
//
// 语义底线（冻结自 proposals/p0-1-interface-inventory.md §3.3）：
//   - 增量可丢：缓冲满时 select default 丢弃，订阅者靠回放/轮询兜底；
//   - 终态可靠：终态事件之后必须 close(channel)，让订阅者无需依赖事件本身退出；
//   - 控制事件可让位：必须送达的极少数事件（审批策略变更、运行时停机）满缓冲时
//     丢弃最旧一条再投递，而不是自己也被丢弃。
package events

// Fanout 在调用方已持有宿主锁的前提下，把 ev 非阻塞投递给每个订阅者，
// 返回实际送达的订阅者数量（缓冲已满的被跳过并计入丢弃）。
func Fanout[T any](subs map[chan T]struct{}, ev T) int {
	delivered := 0
	for ch := range subs {
		select {
		case ch <- ev:
			delivered++
		default:
		}
	}
	return delivered
}

// Count 返回订阅者数量；调用方持有宿主锁。
func Count[T any](subs map[chan T]struct{}) int { return len(subs) }

// PriorityPush 投递必须送达的控制事件：缓冲已满时先丢弃最旧的一条再写入，
// 避免旧刷新事件把终态/策略变更挤掉。返回真正写入的订阅者数量。
//
// 第二次写入仍失败（并发消费者刚写入），该订阅者本轮收不到事件；这与既有
// 实现一致：后续事件或订阅者的重连会补上。
func PriorityPush[T any](subs map[chan T]struct{}, ev T) int {
	pushed := 0
	for ch := range subs {
		select {
		case ch <- ev:
			pushed++
			continue
		default:
		}
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- ev:
			pushed++
		default:
		}
	}
	return pushed
}

// CloseAll 投递终态事件（可能多个）后关闭并清空订阅表。
// 关闭与投递必须发生在同一把锁内，否则会出现"向已关闭 channel 发送"的竞态。
// 返回被关闭的订阅者数量。
func CloseAll[T any](subs map[chan T]struct{}, final ...T) int {
	closed := 0
	for ch := range subs {
		for _, ev := range final {
			select {
			case ch <- ev:
			default:
			}
		}
		close(ch)
		delete(subs, ch)
		closed++
	}
	return closed
}
