package server

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestPP365StagedDeltaNegotiation(t *testing.T) {
	for _, mode := range []string{"stream", "delta", "unchanged", "stale", "corrupt", "full"} {
		t.Run(mode, func(t *testing.T) {
			before := []byte("header\nbefore\n" + strings.Repeat("same attachment\n", 2048))
			after := bytes.Replace(before, []byte("before"), []byte("after + new row\n"), 1)
			rev := strings.Repeat("a", 32)
			if mode == "unchanged" {
				after = before
			}
			if mode == "full" {
				after = []byte("tiny")
			}
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer ticket" {
					t.Error("missing ticket")
				}
				if r.Method == "HEAD" {
					if mode == "stale" {
						servePP365Fixture(w, r, strings.Repeat("b", 32), before, true)
						return
					}
					if mode == "stream" {
						w.Header().Set("X-PP365-Stream-Delta", "1")
					}
					servePP365Fixture(w, r, rev, before, true)
					return
				}
				if r.Header.Get("If-Match") != "\""+rev+"\"" || r.Header.Get("X-Content-SHA256") != hash(after) {
					t.Error("missing CAS or digest")
				}
				if mode == "full" {
					if r.Method != "PUT" {
						t.Error("expected PUT")
					}
					return
				}
				if r.Method != "PATCH" || r.Header.Get("Idempotency-Key") == "" || r.ContentLength > 512 {
					t.Error("not an incremental request", r.ContentLength)
				}
				var out bytes.Buffer
				if mode == "stream" {
					if !strings.HasSuffix(r.URL.Path, "/stream") {
						t.Error(r.URL)
					}
					for {
						var pair [2]int64
						err := binary.Read(r.Body, binary.BigEndian, &pair)
						if err == io.EOF {
							break
						}
						if err != nil {
							t.Error(err)
							return
						}
						if pair[0] < 0 {
							io.CopyN(&out, r.Body, pair[1])
						} else {
							out.Write(before[pair[0] : pair[0]+pair[1]])
						}
					}
				} else {
					var d ppDelta
					if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
						t.Error(err)
						return
					}
					for _, x := range d.Ops {
						if x.Copy != nil {
							out.Write(before[x.Copy[0] : x.Copy[0]+x.Copy[1]])
						} else {
							out.Write(x.Data)
						}
					}
				}
				if !bytes.Equal(out.Bytes(), after) {
					t.Error("wrong reconstructed bytes")
				}
			}))
			defer remote.Close()
			c := &pp365Client{origin: remote.URL, doc: "test", http: remote.Client()}
			f, e := os.CreateTemp(t.TempDir(), "stage")
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			if _, e = f.Write(after); e != nil {
				t.Fatal(e)
			}
			d := &pluginDocumentBinding{Snapshot: f.Name() + ".before", SnapshotVersion: hash(before), RemoteRevision: rev}
			if mode == "corrupt" {
				d.SnapshotVersion = hash([]byte("wrong"))
			}
			if e = os.WriteFile(d.Snapshot, before, 0600); e != nil {
				t.Fatal(e)
			}
			s := &pluginDocumentStage{Path: f.Name(), Size: int64(len(after))}
			ctx := context.Background()
			body, e := (&App{}).planPP365Save(ctx, Source{}, c, "ticket", s, d, f, hash(after))
			if mode == "stale" || mode == "corrupt" {
				if e != errPP365Conflict {
					t.Fatal("expected conflict", e)
				}
				return
			}
			if e != nil || body.mode != mode {
				t.Fatal(e, body.mode, mode)
			}
			if mode == "unchanged" {
				if body.size != 0 {
					t.Fatal(body.size)
				}
				return
			}
			res, e := sendPP365Save(ctx, c, "ticket", rev, hash(after), s.Size, body)
			if e != nil {
				t.Fatal(e)
			}
			res.Body.Close()
		})
	}
}

func TestMCPPPProjectControlContract(t *testing.T) {
	for _, tc := range []struct {
		tool, raw string
		ok        bool
	}{
		{"pp_read_project", `{"referenceId":"source:a","query":"inspect","options":{"pointer":"/tasks/0"}}`, true},
		{"pp_update_project", `{"referenceId":"source:a","expectedVersion":"v","reason":"add","operation":"inventory","payload":{"action":"material"}}`, true},
		{"pp_update_project", `{"referenceId":"source:a","expectedVersion":"v","reason":"x","operation":"save","payload":{}}`, false},
		{"pp_update_project", `{"referenceId":"source:a","operation":"update","payload":{"changes":{}}}`, false},
		{"pp_read_project", `{"referenceId":"source:a","query":"field","path":"x"}`, false},
	} {
		if _, e := mcpPPDefinition(tc.tool).arguments(json.RawMessage(tc.raw)); (e == nil) != tc.ok {
			t.Error(tc.tool, e, tc.ok)
		}
	}
}

func TestMCPPPProjectDomainRestrictions(t *testing.T) {
	a := &App{}
	a.settings.DisabledTools = []string{"pp_status", "pp_procurement", "pp_export"}
	for _, query := range []string{"stock", "delivery", "schedule", "relation", "export"} {
		if _, err := mcpPPDefinition("pp_read_project").arguments(json.RawMessage(`{"referenceId":"source:a","query":"` + query + `"}`)); err != nil {
			t.Fatal(query, err)
		}
		if a.ppOperationsAllowedLocked(nil, map[string]any{"view": "project", "query": query}) != (query != "stock" && query != "export") {
			t.Error(query)
		}
	}
	for _, op := range []string{"designAsset", "procurement", "baseline", "other"} {
		if a.ppOperationsAllowedLocked([]map[string]any{{"type": "project", "operation": op}}, nil) != (op == "baseline") {
			t.Error(op)
		}
	}
}
