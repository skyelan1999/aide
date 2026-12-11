package events

import (
	"encoding/json"
	"testing"
)

func newSubs(buffer, n int) (map[chan string]struct{}, []chan string) {
	subs := map[chan string]struct{}{}
	chans := make([]chan string, 0, n)
	for i := 0; i < n; i++ {
		ch := make(chan string, buffer)
		subs[ch] = struct{}{}
		chans = append(chans, ch)
	}
	return subs, chans
}

func TestFanoutDeliversToEverySubscriber(t *testing.T) {
	subs, chans := newSubs(4, 3)
	if got := Fanout(subs, "sessions:x"); got != 3 {
		t.Fatalf("delivered = %d, want 3", got)
	}
	for _, ch := range chans {
		if msg := <-ch; msg != "sessions:x" {
			t.Fatalf("msg = %q", msg)
		}
	}
}

func TestFanoutDropsWhenFull(t *testing.T) {
	subs, chans := newSubs(1, 2)
	if got := Fanout(subs, "a"); got != 2 {
		t.Fatalf("first delivered = %d", got)
	}
	if got := Fanout(subs, "b"); got != 0 {
		t.Fatalf("full buffers must drop, delivered = %d", got)
	}
	for _, ch := range chans {
		if msg := <-ch; msg != "a" {
			t.Fatalf("queued = %q, want a", msg)
		}
	}
}

func TestFanoutWithoutSubscribers(t *testing.T) {
	if got := Fanout(nil, "x"); got != 0 {
		t.Fatalf("nil subs delivered = %d", got)
	}
	if Count[string](nil) != 0 {
		t.Fatal("nil count must be 0")
	}
}

func TestPriorityPushReplacesOldest(t *testing.T) {
	subs, chans := newSubs(2, 1)
	ch := chans[0]
	ch <- "sessions:old"
	ch <- "sessions:newer"
	if got := PriorityPush(subs, "runtime-stopping:"); got != 1 {
		t.Fatalf("pushed = %d", got)
	}
	// 最旧一条被挤出，新事件进入队尾。
	if msg := <-ch; msg != "sessions:newer" {
		t.Fatalf("first = %q", msg)
	}
	if msg := <-ch; msg != "runtime-stopping:" {
		t.Fatalf("second = %q", msg)
	}
}

func TestPriorityPushOnEmptyBuffer(t *testing.T) {
	subs, chans := newSubs(1, 1)
	if got := PriorityPush(subs, "approval:"); got != 1 {
		t.Fatalf("pushed = %d", got)
	}
	if msg := <-chans[0]; msg != "approval:" {
		t.Fatalf("msg = %q", msg)
	}
}

func TestCloseAllSendsFinalsThenCloses(t *testing.T) {
	subs, chans := newSubs(4, 2)
	closed := CloseAll(subs, "status", "done")
	if closed != 2 {
		t.Fatalf("closed = %d", closed)
	}
	if len(subs) != 0 {
		t.Fatalf("subs not cleared: %d", len(subs))
	}
	for _, ch := range chans {
		if msg := <-ch; msg != "status" {
			t.Fatalf("first = %q", msg)
		}
		if msg := <-ch; msg != "done" {
			t.Fatalf("second = %q", msg)
		}
		if _, ok := <-ch; ok {
			t.Fatal("channel must be closed after terminal events")
		}
	}
}

func TestCloseAllOnUnknownKey(t *testing.T) {
	subs := map[chan string]struct{}{}
	if closed := CloseAll(subs, "status"); closed != 0 {
		t.Fatalf("closed = %d", closed)
	}
}

func TestRunEventJSONShape(t *testing.T) {
	raw, err := json.Marshal(RunEvent{Event: "output-rate", SessionID: "s1", RunID: "r1", StreamID: "s1/req/2", OutputTokens: 7})
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"event": "output-rate", "sessionId": "s1", "runId": "r1", "streamId": "s1/req/2", "outputTokens": float64(7)}
	for k, v := range want {
		if decoded[k] != v {
			t.Fatalf("%s = %v, want %v (raw %s)", k, decoded[k], v, raw)
		}
	}
	// 旧实现用 map 组装，五个键始终出现在 JSON 里（即使为空/0）；结构体不得用 omitempty 改变线形状。
	raw, _ = json.Marshal(RunEvent{Event: "output-rate"})
	if string(raw) != `{"event":"output-rate","sessionId":"","runId":"","streamId":"","outputTokens":0}` {
		t.Fatalf("zero payload = %s", raw)
	}
}
