package server

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func TestSaveWritesCompactSingleLineSessionJSON(t *testing.T) {
	a := testApp(t)
	s := &Session{
		ID:      "compact-save",
		Title:   "compact",
		Created: "2026-12-11T00:00:00Z",
		Messages: []Message{
			{Role: "user", Content: "hello\nworld"},
			{Role: "assistant", Content: "done"},
		},
	}
	if err := a.save(s); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(SessionPath(a.dataPath, s.ID, sessionBucketFor(s)))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("\n")) {
		t.Fatalf("session file should be compact single-line JSON, got %d bytes with newlines", len(b))
	}
	var back Session
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("saved session is not valid JSON: %v", err)
	}
	if back.ID != s.ID || len(back.Messages) != 2 || back.Messages[0].Content != "hello\nworld" {
		t.Fatalf("session round-trip mismatch: %+v", back)
	}
}
