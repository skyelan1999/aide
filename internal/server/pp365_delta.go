package server

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
)

const ppDeltaMaxOps = 8192

type ppDeltaOp struct {
	Copy *[2]int `json:"copy,omitempty"`
	Data []byte  `json:"data,omitempty"`
}
type ppDelta struct {
	Version      int         `json:"version"`
	Encoding     string      `json:"encoding"`
	Size         int         `json:"size"`
	SHA256       string      `json:"sha256"`
	Prefix       []byte      `json:"prefix,omitempty"`
	Suffix       []byte      `json:"suffix,omitempty"`
	Ops          []ppDeltaOp `json:"ops"`
	InnerSize    int         `json:"innerSize,omitempty"`
	TemplateSize int         `json:"templateSize,omitempty"`
	TemplateOps  []ppDeltaOp `json:"templateOps,omitempty"`
}

// Locate the top-level, unescaped base64 database value. Other JSON bytes,
// including unknown fields and whitespace, are preserved verbatim.
func ppDatabase(data []byte) (prefix, database, suffix []byte, ok bool) {
	d := json.NewDecoder(bytes.NewReader(data))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return
	}
	seen := map[string]bool{}
	var rawDB json.RawMessage
	var start, end int
	var storage string
	for d.More() {
		k, e := d.Token()
		key, good := k.(string)
		if e != nil || !good || seen[key] {
			return nil, nil, nil, false
		}
		seen[key] = true
		var raw json.RawMessage
		if d.Decode(&raw) != nil {
			return nil, nil, nil, false
		}
		if key == "storage" {
			_ = json.Unmarshal(raw, &storage)
		}
		if key == "database" {
			rawDB = raw
			end = int(d.InputOffset())
			start = end - len(raw)
		}
	}
	if _, err = d.Token(); err != nil || d.Decode(new(any)) != io.EOF || storage != "sqlite-zlib-base64" ||
		len(rawDB) < 2 || rawDB[0] != '"' || rawDB[len(rawDB)-1] != '"' {
		return nil, nil, nil, false
	}
	encoded := rawDB[1 : len(rawDB)-1]
	db := make([]byte, base64.StdEncoding.DecodedLen(len(encoded)))
	n, err := base64.StdEncoding.Decode(db, encoded)
	if err != nil || base64.StdEncoding.EncodeToString(db[:n]) != string(encoded) {
		return nil, nil, nil, false
	}
	return data[:start+1], db[:n], data[end-1:], true
}

func ppBlockHash(b []byte) uint64 {
	var h uint64
	for _, c := range b {
		h = h*257 + uint64(c)
	}
	return h
}

// Produce a bounded rolling-hash delta. Copies always refer to the immutable
// base. The server verifies the exact reconstructed file before saving it.
func ppDeltaOps(base, next []byte, block int) []ppDeltaOp {
	var ops []ppDeltaOp
	addCopy := func(offset, length int) {
		if length > 0 {
			x := [2]int{offset, length}
			ops = append(ops, ppDeltaOp{Copy: &x})
		}
	}
	addData := func(b []byte) {
		if len(b) > 0 {
			ops = append(ops, ppDeltaOp{Data: b})
		}
	}
	p := 0
	for p < len(base) && p < len(next) && base[p] == next[p] {
		p++
	}
	s := 0
	for s < len(base)-p && s < len(next)-p && base[len(base)-1-s] == next[len(next)-1-s] {
		s++
	}
	addCopy(0, p)
	end := len(next) - s
	if end-p < block || len(base) < block {
		addData(next[p:end])
		addCopy(len(base)-s, s)
		return ops
	}
	index := make(map[uint64]int, len(base)/block)
	for i := 0; i+block <= len(base); i += block {
		h := ppBlockHash(base[i : i+block])
		if _, exists := index[h]; !exists {
			index[h] = i
		}
	}
	var power uint64 = 1
	for i := 1; i < block; i++ {
		power *= 257
	}
	i, literal := p, p
	h := ppBlockHash(next[i : i+block])
	for i+block <= end && len(ops) < ppDeltaMaxOps-3 {
		pos, found := index[h]
		if found && bytes.Equal(base[pos:pos+block], next[i:i+block]) {
			addData(next[literal:i])
			n := block
			for pos+n < len(base) && i+n < end && base[pos+n] == next[i+n] {
				n++
			}
			addCopy(pos, n)
			i += n
			literal = i
			if i+block <= end {
				h = ppBlockHash(next[i : i+block])
			}
		} else {
			if i+block < end {
				h = (h-uint64(next[i])*power)*257 + uint64(next[i+block])
			}
			i++
		}
	}
	addData(next[literal:end])
	addCopy(len(base)-s, s)
	return ops
}

// SQLite is bounded by the PP file format. Work on its uncompressed bytes
// so a small edit does not invalidate most of a deflate stream.
func ppInflate(data []byte) ([]byte, error) {
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, (32<<20)+1))
	if err != nil || len(b) > 32<<20 || !bytes.HasPrefix(b, []byte("SQLite format 3\x00")) {
		return nil, errors.New("invalid PP database")
	}
	return b, nil
}

// Preserve the exact target bytes. The server attempts to reproduce the
// standard PP zlib stream and verifies the file digest before saving.
func makePPDelta(base, next []byte) (wire, stored []byte, err error) {
	stored = next
	d := ppDelta{Version: 1, Encoding: "raw"}
	oldPre, oldDB, oldSuf, oldOK := ppDatabase(base)
	pre, newDB, suf, newOK := ppDatabase(next)
	if oldOK && newOK {
		oldRaw, e1 := ppInflate(oldDB)
		newRaw, e2 := ppInflate(newDB)
		if e1 == nil && e2 == nil {
			oldTemplate := append(bytes.Clone(oldPre), oldSuf...)
			newTemplate := append(bytes.Clone(pre), suf...)
			d.Encoding = "sqlite-zlib9-v1"
			d.InnerSize = len(newRaw)
			d.TemplateSize = len(newTemplate)
			block := 32
			if len(oldRaw) > 4<<20 {
				block = 64
			}
			if len(oldRaw) > 8<<20 {
				block = 256
			}
			d.Ops = ppDeltaOps(oldRaw, newRaw, block)
			d.TemplateOps = ppDeltaOps(oldTemplate, newTemplate, 1024)
		}
	}
	if d.Encoding == "raw" && oldOK && newOK && len(pre)+len(suf) <= 1<<20 {
		d.Encoding = "base64-database"
		d.Prefix = pre
		d.Suffix = suf
		d.Ops = ppDeltaOps(oldDB, newDB, 32)
	} else if d.Encoding == "raw" {
		d.Ops = ppDeltaOps(base, next, 1024)
	}
	if len(d.Ops) > ppDeltaMaxOps || len(d.TemplateOps) > ppDeltaMaxOps {
		return nil, nil, errors.New("pp365 增量操作过多")
	}
	sum := sha256.Sum256(stored)
	d.Size = len(stored)
	d.SHA256 = hex.EncodeToString(sum[:])
	wire, err = json.Marshal(d)
	return
}

// Some producers use a different zlib implementation or compression level.
// If the server cannot reproduce the exact stream, send a byte-level delta.
func makePPRawDelta(base, next []byte) ([]byte, error) {
	sum := sha256.Sum256(next)
	d := ppDelta{Version: 1, Encoding: "raw", Size: len(next),
		SHA256: hex.EncodeToString(sum[:]), Ops: ppDeltaOps(base, next, 1024)}
	return json.Marshal(d)
}
