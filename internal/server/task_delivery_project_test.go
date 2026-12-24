package server

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestProjectDeliveryValidatesNativeEnvelope(t *testing.T) {
	db := make([]byte, 100)
	copy(db, "SQLite format 3\x00")
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(db); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(db)
	envelope := map[string]any{
		"format": "professional-project", "schemaVersion": 2,
		"storage": "sqlite-zlib-base64", "name": "Example",
		"projectId": "1", "sha256": hex.EncodeToString(digest[:]),
		"database": base64.StdEncoding.EncodeToString(compressed.Bytes()),
	}
	check := func(want bool) {
		t.Helper()
		data, err := json.Marshal(envelope)
		if err != nil {
			t.Fatal(err)
		}
		if got := validProjectFile(data); got != want {
			t.Fatalf("validProjectFile = %v, want %v", got, want)
		}
	}
	check(true)
	envelope["sha256"] = "incorrect"
	check(false)
	envelope["schemaVersion"] = 1
	envelope["storage"] = ""
	envelope["tasks"] = []any{}
	check(true)
}

func TestProjectReadProgressDetectsRepeatedAndChangedReads(t *testing.T) {
	progress := projectReadProgress{}
	call := asstToolCall("pp_open", `{"path":"plan.pp","fileSource":"source:test","includeProject":true}`)
	for i := 1; i <= 3; i++ {
		if n, ok := progress.observe(call, `{"project":{"name":"A"}}`, true); !ok || n != i {
			t.Fatalf("read %d: got %d, %v", i, n, ok)
		}
	}
	if n, ok := progress.observe(call, `{"project":{"name":"B"}}`, true); !ok || n != 1 {
		t.Fatalf("changed project: got %d, %v", n, ok)
	}
	if n, ok := progress.observe(call, "错误：不可读", false); !ok || n != 1 {
		t.Fatalf("failed read: got %d, %v", n, ok)
	}
}

func TestProjectReadProgressTracksInspectedFieldsAndPages(t *testing.T) {
	progress := projectReadProgress{}
	full := asstToolCall("pp_open", `{"path":"plan.pp","includeProject":true}`)
	progress.observe(full, `{"project":{"name":"A"}}`, true)
	first := asstToolCall("pp_open", `{"path":"plan.pp","inspect":{"pointer":"/tasks","offset":0}}`)
	second := asstToolCall("pp_open", `{"path":"plan.pp","inspect":{"pointer":"/tasks","offset":50}}`)
	document := asstToolCall("pp_open", `{"path":"plan.pp","inspect":{"pointer":"/design/schemes/0/nodes/0/markdown"}}`)
	for _, call := range []ToolCall{first, second, document} {
		if n, ok := progress.observe(call, `{"value":"page"}`, true); !ok || n != 1 {
			t.Fatalf("new inspected page: got %d, %v", n, ok)
		}
	}
	if n, ok := progress.observe(first, `{"value":"page"}`, true); !ok || n != 2 {
		t.Fatalf("repeated page: got %d, %v", n, ok)
	}
	if n, ok := progress.observe(first, `{"value":"changed"}`, true); !ok || n != 1 {
		t.Fatalf("changed page: got %d, %v", n, ok)
	}
}
