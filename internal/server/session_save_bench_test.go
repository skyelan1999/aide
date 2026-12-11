package server

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// buildSyntheticSession approximates a long-lived session: 200 messages of
// roughly 1.5 KiB plus 20 runs with a few steps each (~350 KiB of JSON).
func buildSyntheticSession() *Session {
	body := strings.Repeat("the assistant explains the change and the evidence behind it. ", 24)
	s := &Session{
		ID:      "session-synthetic-bench",
		Title:   "benchmark session",
		Created: "2026-12-11T00:00:00Z",
		Updated: "2026-12-11T01:00:00Z",
	}
	for i := 0; i < 200; i++ {
		role := "user"
		if i%2 == 1 {
			role = "assistant"
		}
		s.Messages = append(s.Messages, Message{Role: role, Content: fmt.Sprintf("[%03d] %s", i, body)})
	}
	for i := 0; i < 20; i++ {
		task := &Task{ID: fmt.Sprintf("run-%02d", i), Prompt: body, Status: "completed"}
		for j := 0; j < 3; j++ {
			task.Steps = append(task.Steps, Step{Name: fmt.Sprintf("step %d", j), Status: "done", Content: body})
		}
		s.Runs = append(s.Runs, task)
	}
	return s
}

func TestSyntheticSessionSize(t *testing.T) {
	s := buildSyntheticSession()
	compact, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	indented, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("compact=%d bytes indented=%d bytes (+%.1f%%)", len(compact), len(indented), float64(len(indented)-len(compact))*100/float64(len(compact)))
	if len(compact) < 200<<10 {
		t.Fatalf("synthetic session too small: %d bytes", len(compact))
	}
}

func BenchmarkSessionMarshal(b *testing.B) {
	s := buildSyntheticSession()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := json.Marshal(s); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSessionMarshalIndent(b *testing.B) {
	s := buildSyntheticSession()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := json.MarshalIndent(s, "", "  "); err != nil {
			b.Fatal(err)
		}
	}
}
