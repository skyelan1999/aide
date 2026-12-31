package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestMCPPPUploadRoundTrip(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := new(mcpPPState)
	data := bytes.Repeat([]byte("0123456789"), 203417)
	tool := mcpPPDefinition("pp_update_project")
	send := func(payload map[string]any, valid bool) map[string]any {
		t.Helper()
		b, _ := json.Marshal(map[string]any{"referenceId": "source:test", "expectedVersion": "v", "operation": "designAssetUpload", "reason": "test", "payload": payload})
		if len(b) >= 256<<10 {
			t.Fatal("oversized MCP call")
		}
		a, err := tool.arguments(b)
		if err != nil {
			t.Fatal(err)
		}
		result, err := st.upload(ctx, a)
		if (err == nil) != valid {
			t.Fatalf("%v: %v", payload["action"], err)
		}
		if valid && payload["action"] == "finish" {
			edit, _ := json.Marshal(a)
			if result != nil || a["operation"] != "designAsset" || len(edit) > 512 || strings.Contains(string(edit), "contentBase64") {
				t.Fatal("finish must be metadata only")
			}
		}
		return result
	}
	init := map[string]any{"action": "begin", "assetPath": "m.assets/附件.bin", "mime": "application/octet-stream", "size": len(data), "sha256": hash(data)}
	first := send(init, true)
	id := first["uploadId"].(string)
	if send(init, true)["uploadId"] != id {
		t.Fatal("not resumable")
	}
	op := func(a string) map[string]any { return map[string]any{"action": a, "uploadId": id} }
	send(op("finish"), false)
	send(map[string]any{"action": "status", "uploadId": "some-other-ref"}, false)
	chunk := func(pos int, b []byte, valid bool) map[string]any {
		return send(map[string]any{"action": "chunk", "uploadId": id, "offset": pos, "contentBase64": base64.StdEncoding.EncodeToString(b)}, valid)
	}
	chunk(1, data[:1], false)
	chunk(0, data[:mcpPPPart+1], false)
	for pos := 0; pos < len(data); pos += mcpPPPart {
		end := min(pos+mcpPPPart, len(data))
		for range 2 {
			if chunk(pos, data[pos:end], true)["nextOffset"] != int64(end) {
				t.Fatal("incorrect retry offset")
			}
		}
	}
	chunk(0, []byte("bad"), false)
	chunk(len(data), data[:1], false)
	if send(op("status"), true)["nextOffset"] != int64(len(data)) {
		t.Fatal("status")
	}
	send(op("finish"), true)
	files := mcpPPUploads{id: st.incoming}
	for _, pos := range []int64{-1, int64(len(data))} {
		if _, e := files.part(id, pos); e == nil {
			t.Fatal("offset")
		}
	}
	if _, e := files.part("other", 0); e == nil {
		t.Fatal("foreign upload")
	}
	var out []byte
	for len(out) < len(data) {
		r, e := files.part(id, int64(len(out)))
		if e != nil {
			t.Fatal(e)
		}
		b, e := base64.StdEncoding.DecodeString(r["data"].(string))
		if e != nil {
			t.Fatal(e)
		}
		out = append(out, b...)
	}
	if !bytes.Equal(data, out) {
		t.Fatal("mismatch")
	}
	st.uploads = files
	st.incoming = nil
	send(init, false)
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for {
		st.mu.Lock()
		cleared := st.uploads == nil
		st.mu.Unlock()
		if cleared {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("grant cleanup")
		}
		time.Sleep(time.Millisecond)
	}
	if _, e := files.part(id, 0); e == nil {
		t.Fatal("orphan file")
	}
}

func TestMCPPPUploadRejectsBadData(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := new(mcpPPState)
	send := func(p map[string]any, ok bool) {
		t.Helper()
		_, e := st.upload(ctx, map[string]any{"payload": p, "reason": "test"})
		if (e == nil) != ok {
			t.Errorf("%v: %v", p["action"], e)
		}
	}
	p := map[string]any{"action": "begin", "assetPath": "test.assets/f.bin", "size": float64(1), "mime": "application/octet-stream", "sha256": hash([]byte("x"))}
	for key, val := range map[string]any{"assetPath": "../test.assets/x", "size": float64(mcpPPFileBudget + 1), "sha256": "invalid", "mime": "bad"} {
		prev := p[key]
		p[key] = val
		send(p, false)
		p[key] = prev
	}
	send(p, true)
	id := st.incoming.id
	for _, b := range []string{"***", "YQ", "YQ==\n", "YWI="} {
		send(map[string]any{"action": "chunk", "uploadId": id, "offset": 0.0, "contentBase64": b}, false)
	}
	send(map[string]any{"action": "chunk", "uploadId": id, "offset": 0.0, "contentBase64": "YQ=="}, true)
	send(map[string]any{"action": "finish", "uploadId": id}, false)
	if st.incoming != nil {
		t.Fatal("corrupt upload retained")
	}
	send(p, true)
	send(map[string]any{"action": "abort", "uploadId": st.incoming.id}, true)
	if st.incoming != nil {
		t.Fatal("abort")
	}
}
