package server

import (
	"aide/internal/messaging"
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// HEAD exposes the same immutable revision and exact byte length as the GET.
func servePP365Fixture(w http.ResponseWriter, r *http.Request, rev string, data []byte, delta bool) {
	if delta {
		w.Header().Set("Accept-Patch", "application/vnd.pp365.delta+json")
	}
	w.Header().Set("ETag", `"`+rev+`"`)
	w.Header().Set("X-PP365-Revision", rev)
	w.Header().Set("Content-Length", fmt.Sprint(len(data)))
	if r.Method == http.MethodGet {
		_, _ = w.Write(data)
	}
}

func TestPP365Reference(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, rev, next := strings.Repeat("d", 32), strings.Repeat("a", 32), strings.Repeat("b", 32)
	grant, token := "v1."+strings.Repeat("A", 124), strings.Repeat("c", 64)
	var exchanges, saves atomic.Int32
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" && r.URL.RawQuery != "revision="+rev {
			t.Error("unexpected query")
		}
		if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" && r.Header.Get("Authorization") == "Bearer "+grant {
			exchanges.Add(1)
			json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Permission: "write", Name: "test.pp", Expires: time.Now().Unix() + 900})
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(401)
			return
		}
		document := "/v1/documents/" + doc
		switch {
		case (r.Method == "GET" || r.Method == "HEAD") && (r.URL.Path == document || r.URL.Path == document+"/download"):
			if saves.Load() > 0 && r.URL.RawQuery == "" {
				servePP365Fixture(w, r, next, []byte(`{"tasks":[1]}`), true)
			} else {
				servePP365Fixture(w, r, rev, []byte(`{"tasks":[]}`), true)
			}
		case r.Method == "PATCH" && r.URL.Path == document:
			if r.Header.Get("Content-Type") != "application/vnd.pp365.delta+json" {
				t.Error("missing delta media type")
			}
			var delta ppDelta
			if json.NewDecoder(r.Body).Decode(&delta) != nil || delta.Encoding != "raw" || delta.Size != len(`{"tasks":[1]}`) {
				t.Error("invalid delta")
			}
			if r.Header.Get("If-Match") != `"`+rev+`"` || r.Header.Get("X-PP365-Conflict-Policy") != "reject" || r.Header.Get("Idempotency-Key") == "" {
				t.Error("missing conditional write")
			}
			if saves.Add(1) > 1 {
				w.WriteHeader(409)
				return
			}
			w.Header().Set("ETag", `"`+next+`"`)
			json.NewEncoder(w).Encode(map[string]string{"id": next})
		default:
			w.WriteHeader(405)
		}
	}))
	defer remote.Close()
	fingerprint := sha256.Sum256(remote.Certificate().Raw)
	base := remote.URL + "/share/" + doc
	link := base + "#access=" + grant + "&cert=" + hex.EncodeToString(fingerprint[:])
	a := testApp(t)
	src := Source{ID: "pp-test", Type: "pp365", Enabled: true, RW: true}
	putSource := func(s Source, link string) *httptest.ResponseRecorder {
		body := map[string]any{"sources": []Source{s}}
		if link != "" {
			body["secrets"] = map[string]any{s.ID: map[string]string{"pp365": link}}
		}
		return request(a, "PUT", "/api/sources", body)
	}
	requireStatus(t, putSource(src, base+"#access="+grant+"&cert="+strings.Repeat("0", 64)), 400)
	requireStatus(t, putSource(src, link), 200)
	list := request(a, "GET", "/api/sources", nil)
	requireStatus(t, list, 200)
	if strings.Contains(list.Body.String(), grant) || strings.Contains(list.Body.String(), token) || strings.Contains(list.Body.String(), "#access=") {
		t.Fatal("credential in public registry")
	}
	src, ok := a.findSource(src.ID)
	if !ok || src.Config.URL != base || !src.RW || src.Config.PPFile != "test.pp" || !a.vault.Has(sourceVaultID(src.ID)) {
		t.Fatal("bad source binding")
	}
	get := "/api/file?source=pp-test&path=test.pp"
	rr := request(a, "GET", get, nil)
	requireStatus(t, rr, 200)
	var file map[string]string
	if err := json.Unmarshal(rr.Body.Bytes(), &file); err != nil {
		t.Fatal(err)
	}
	if file["content"] != `{"tasks":[]}` || !strings.HasSuffix(file["hash"], "."+rev) {
		t.Fatal("bad remote version")
	}
	put := func(v string) *httptest.ResponseRecorder {
		return request(a, "PUT", "/api/file", map[string]string{"workspaceId": "source:pp-test", "path": "test.pp", "source": "pp-test", "content": `{"tasks":[1]}`, "hash": v})
	}
	requireStatus(t, put(strings.Repeat("f", 32)+"."+rev), 409)
	requireStatus(t, put(file["hash"]), 200)
	requireStatus(t, put(file["hash"]), 409)
	if saves.Load() != 2 || exchanges.Load() != 1 {
		t.Fatal("unexpected writes or ticket renewal")
	}
	if request(a, "GET", get+"x", nil).Code == 200 {
		t.Fatal("read outside grant")
	}
	src.Enabled = false
	requireStatus(t, putSource(src, ""), 200)
	if request(a, "GET", get, nil).Code == 200 || put(file["hash"]).Code == 200 {
		t.Fatal("disabled reference usable")
	}
}

func TestPP365DeviceProof(t *testing.T) {
	a := testApp(t)
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc := strings.Repeat("e", 32)
	grant := "v1." + strings.Repeat("D", 124)
	var attempts atomic.Int32
	remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			DeviceID string
			Proof    struct {
				PublicKey, Signature []byte
				At                   int64
				Nonce                string
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		d, e := messaging.PublicDevice(req.Proof.PublicKey)
		msg := fmt.Sprintf("pp365/aide/v1\n%x\n%s\n%s\n%s\n%d", sha256.Sum256([]byte(grant)), doc, req.DeviceID, req.Proof.Nonce, req.Proof.At)
		if e != nil || !messaging.Verify(d, []byte(msg), req.Proof.Signature) || len(req.Proof.Nonce) != 32 {
			t.Error("invalid device signature")
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(403)
			return
		}
		json.NewEncoder(w).Encode(pp365Session{Token: strings.Repeat("c", 64), Document: doc, Permission: "read", Name: "test.pp", Expires: time.Now().Unix() + 60})
	}))
	defer remote.Close()
	link := fmt.Sprintf("%s/share/%s#access=%s&cert=%x&aide=1", remote.URL, doc, grant, sha256.Sum256(remote.Certificate().Raw))
	if _, e := a.preparePP365(t.Context(), &Source{}, link); e == nil || attempts.Load() != 0 || a.vault.Has("message:device") {
		t.Fatal("created or bypassed device")
	}
	seed, err := a.messageVaultSecret("message:device", VaultTypeMessageIdentity)
	if err != nil {
		t.Fatal(err)
	}
	defer zeroBytes(seed)
	id, _ := messaging.FromSeed(seed)
	if _, e := a.preparePP365(t.Context(), &Source{}, link); e == nil || !strings.Contains(e.Error(), id.Device().Fingerprint) || strings.Contains(e.Error(), grant) {
		t.Fatal("missing device approval prompt")
	}
	if _, e := a.preparePP365(t.Context(), &Source{}, link); e != nil {
		t.Fatal(e)
	}
	if _, e := parsePP365Link(link + "&aide=0"); e == nil {
		t.Fatal("duplicate proof parameter")
	}
}

func TestPP365LinkRestrictions(t *testing.T) {
	base := "https://localhost:18443/share/" + strings.Repeat("d", 32)
	cap := "#access=v1." + strings.Repeat("A", 124)
	for _, raw := range []string{base, base + "?key=x" + cap, base + cap + "&access=second", strings.Replace(base, "https:", "http:", 1) + cap, base + cap + "&cert=bad", base + "/more" + cap} {
		if _, err := parsePP365Link(raw); err == nil {
			t.Fatal("invalid link accepted")
		}
	}
	g, err := parsePP365Link(base + cap)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = newPP365Client(g); err == nil {
		t.Fatal("local connection without pin")
	}
}

// A server whose zlib output differs must reject before writing. The client
// retries as a byte delta and never falls back to a full-file PUT.
func TestPP365DeltaCompatibility(t *testing.T) {
	t.Setenv("AIDE_PP365_LOCAL_HOST", "127.0.0.1")
	doc, rev, next := strings.Repeat("d", 32), strings.Repeat("a", 32), strings.Repeat("b", 32)
	grant, token := "v1."+strings.Repeat("A", 124), strings.Repeat("c", 64)
	wrap := func(label string) []byte {
		var compressed bytes.Buffer
		z := zlib.NewWriter(&compressed)
		_, _ = z.Write(append([]byte("SQLite format 3\x00"), bytes.Repeat([]byte(label), 500)...))
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
		return []byte(`{"storage":"sqlite-zlib-base64","database":"` + base64.StdEncoding.EncodeToString(compressed.Bytes()) + `"}`)
	}
	original, changed := wrap("old"), wrap("new")
	for _, supports := range []bool{true, false} {
		t.Run(fmt.Sprintf("supports=%v", supports), func(t *testing.T) {
			var patches atomic.Int32
			remote := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "POST" && r.URL.Path == "/v1/shares/exchange" {
					json.NewEncoder(w).Encode(pp365Session{Token: token, Document: doc, Permission: "write", Name: "test.pp", Expires: time.Now().Unix() + 900})
					return
				}
				if r.Header.Get("Authorization") != "Bearer "+token {
					t.Error("missing document ticket")
					w.WriteHeader(401)
					return
				}
				document := "/v1/documents/" + doc
				switch {
				case (r.Method == "GET" || r.Method == "HEAD") && (r.URL.Path == document || r.URL.Path == document+"/download"):
					servePP365Fixture(w, r, rev, original, supports)
				case r.Method == "PATCH" && r.URL.Path == document:
					n := patches.Add(1)
					var d ppDelta
					if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
						t.Error(err)
						w.WriteHeader(400)
						return
					}
					if n == 1 {
						if d.Encoding != "sqlite-zlib9-v1" {
							t.Error(d.Encoding)
						}
						w.WriteHeader(422)
						_, _ = io.WriteString(w, `{"error":"delta_representation_mismatch"}`)
						return
					}
					if n != 2 || d.Encoding != "raw" {
						t.Error("expected exact byte delta")
						w.WriteHeader(400)
						return
					}
					var result []byte
					for _, op := range d.Ops {
						if op.Copy != nil {
							i, n := op.Copy[0], op.Copy[1]
							result = append(result, original[i:i+n]...)
						} else {
							result = append(result, op.Data...)
						}
					}
					if !bytes.Equal(result, changed) {
						t.Error("incorrect raw delta")
					}
					w.Header().Set("ETag", `"`+next+`"`)
					json.NewEncoder(w).Encode(map[string]string{"id": next})
				default:
					t.Error("unexpected method or path", r.Method, r.URL.Path)
					w.WriteHeader(405)
				}
			}))
			defer remote.Close()
			a := testApp(t)
			src := Source{ID: "pp-test", Type: "pp365", Enabled: true, RW: true}
			fingerprint := sha256.Sum256(remote.Certificate().Raw)
			link := remote.URL + "/share/" + doc + "#access=" + grant + "&cert=" + hex.EncodeToString(fingerprint[:])
			requireStatus(t, request(a, "PUT", "/api/sources", map[string]any{"sources": []Source{src}, "secrets": map[string]any{src.ID: map[string]string{"pp365": link}}}), 200)
			src, _ = a.findSource(src.ID)
			_, version, err := a.readPP365(t.Context(), src, "test.pp", maxExternalTextFile)
			if err != nil {
				t.Fatal(err)
			}
			got, err := a.writePP365(t.Context(), src, "test.pp", version, changed)
			if supports {
				if err != nil || !strings.HasSuffix(got, "."+next) || patches.Load() != 2 {
					t.Fatal(got, err, patches.Load())
				}
			} else if err == nil || patches.Load() != 0 {
				t.Fatal("old server received a write", err, patches.Load())
			}
		})
	}
}
