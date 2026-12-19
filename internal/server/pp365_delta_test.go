package server

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"testing"
)

func testPPEnvelope(data []byte) []byte {
	return []byte(`{ "storage":"sqlite-zlib-base64", "unknown":"保留", "database":"` + base64.StdEncoding.EncodeToString(data) + `", "tail":true }`)
}
func testPPDeflate(t *testing.T, data []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := zlib.NewWriter(&out)
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
func testPPWrap(pre, db, suffix []byte) []byte {
	return append(append(bytes.Clone(pre), []byte(base64.StdEncoding.EncodeToString(db))...), suffix...)
}
func TestPPDeltaRoundTrip(t *testing.T) {
	random := rand.New(rand.NewSource(1))
	base := make([]byte, 512<<10)
	_, _ = random.Read(base)
	next := bytes.Clone(base)
	copy(next[12345:], "changed")
	copy(next[310000:], "another change")
	for _, tc := range []struct {
		name       string
		base, next []byte
		encoding   string
	}{
		{"raw", append(append([]byte(`{"x":"`), bytes.Repeat([]byte("a"), 10000)...), []byte(`"}`)...), []byte(`{"x":"new"}`), "raw"},
		{"database", testPPEnvelope(base), testPPEnvelope(next), "base64-database"},
		{"unchanged", testPPEnvelope(base), testPPEnvelope(base), "base64-database"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wire, stored, err := makePPDelta(tc.base, tc.next)
			if err != nil {
				t.Fatal(err)
			}
			var d ppDelta
			if err = json.Unmarshal(wire, &d); err != nil || d.Encoding != tc.encoding {
				t.Fatal(err, d.Encoding)
			}
			var out []byte
			source := tc.base
			if d.Encoding == "base64-database" {
				_, source, _, _ = ppDatabase(tc.base)
			}
			for _, op := range d.Ops {
				if op.Copy != nil {
					a, n := op.Copy[0], op.Copy[1]
					out = append(out, source[a:a+n]...)
				} else {
					out = append(out, op.Data...)
				}
			}
			if d.Encoding == "base64-database" {
				out = append(append(bytes.Clone(d.Prefix), []byte(base64.StdEncoding.EncodeToString(out))...), d.Suffix...)
			}
			if !bytes.Equal(out, stored) || !bytes.Equal(stored, tc.next) {
				t.Fatal("different reconstructed bytes")
			}
			sum := sha256.Sum256(out)
			if d.SHA256 != hex.EncodeToString(sum[:]) {
				t.Fatal("wrong digest")
			}
			if tc.name == "database" && len(wire) > len(tc.next)/10 {
				t.Fatalf("sparse delta too large: %d / %d", len(wire), len(tc.next))
			}
		})
	}
}
func TestPPDeltaShiftedAndBounded(t *testing.T) {
	base := make([]byte, 20000)
	rand.New(rand.NewSource(4)).Read(base)
	next := append(bytes.Clone(base[:3000]), []byte("inserted bytes")...)
	next = append(next, base[3000:15000]...)
	next = append(next, []byte("other edit")...)
	next = append(next, base[15000:]...)
	ops := ppDeltaOps(base, next, 64)
	var out []byte
	for _, op := range ops {
		if op.Copy != nil {
			p, n := op.Copy[0], op.Copy[1]
			out = append(out, base[p:p+n]...)
		} else {
			out = append(out, op.Data...)
		}
	}
	if !bytes.Equal(out, next) {
		t.Fatal("shifted delta differs")
	}
}

func TestPPDeltaSQLiteSparseEdit(t *testing.T) {
	raw := make([]byte, 512<<10)
	copy(raw, []byte("SQLite format 3\x00"))
	rand.New(rand.NewSource(32)).Read(raw[16:])
	updated := bytes.Clone(raw)
	copy(updated[12345:], "one small edit")
	copy(updated[402010:], "another edit")
	oldZip := testPPDeflate(t, raw)
	newZip := testPPDeflate(t, updated)
	pre := []byte(`{"storage":"sqlite-zlib-base64","database":"`)
	// A large unchanged attachment must also be copied, not sent again.
	suf := append([]byte(`","attachment":"`), bytes.Repeat([]byte("a"), 100000)...)
	suf = append(suf, []byte(`"}`)...)
	base, next := testPPWrap(pre, oldZip, suf), testPPWrap(pre, newZip, suf)
	wire, stored, err := makePPDelta(base, next)
	if err != nil {
		t.Fatal(err)
	}
	var d ppDelta
	if json.Unmarshal(wire, &d) != nil || d.Encoding != "sqlite-zlib9-v1" {
		t.Fatal("wrong encoding")
	}
	if !bytes.Equal(stored, next) {
		t.Fatal("target representation was changed")
	}
	if len(wire) > len(next)/10 {
		t.Fatalf("sparse update sent %d of %d bytes", len(wire), len(next))
	}
	_, db, _, ok := ppDatabase(stored)
	if !ok {
		t.Fatal("invalid result")
	}
	decoded, err := ppInflate(db)
	if err != nil || !bytes.Equal(decoded, updated) {
		t.Fatal("database changed", err)
	}
	oldTemplate := append(bytes.Clone(pre), suf...)
	apply := func(source []byte, ops []ppDeltaOp) []byte {
		var out []byte
		for _, op := range ops {
			if op.Copy != nil {
				a, n := op.Copy[0], op.Copy[1]
				out = append(out, source[a:a+n]...)
			} else {
				out = append(out, op.Data...)
			}
		}
		return out
	}
	template := apply(oldTemplate, d.TemplateOps)
	if !bytes.Equal(template, oldTemplate) || !bytes.Equal(apply(raw, d.Ops), updated) {
		t.Fatal("incorrect delta")
	}
}
