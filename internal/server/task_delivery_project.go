package server

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strings"
)

func validProjectFile(data []byte) bool {
	return validProjectReader(bytes.NewReader(data), int64(len(data)))
}

func validProjectFileReader(f *os.File, size int64) bool {
	return validProjectReader(f, size)
}

func validProjectReader(file io.ReaderAt, size int64) bool {
	if size <= 0 {
		return false
	}
	return validRecordProject(io.NewSectionReader(file, 0, size)) ||
		validLegacyProject(io.NewSectionReader(file, 0, size))
}

// Older envelopes have no per-record framing. Discard unrelated values as
// they are decoded and checksum the SQLite stream without expanding it in RAM.
func validLegacyProject(input io.Reader) bool {
	dec := json.NewDecoder(input)
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	var format, storage, name, projectID, checksum, database string
	fields := map[string]*string{"format": &format, "storage": &storage, "name": &name, "projectId": &projectID, "sha256": &checksum, "database": &database}
	seen := map[string]bool{}
	version := 0
	tasks := false
	var discard json.RawMessage
	for dec.More() {
		tok, err := dec.Token()
		key, ok := tok.(string)
		if err != nil || !ok || seen[key] {
			return false
		}
		seen[key] = true
		switch key {
		case "schemaVersion":
			if dec.Decode(&version) != nil || (version != 1 && version != 2) {
				return false
			}
		case "records":
			// Never retry an invalid v3 record array as one legacy value.
			return false
		case "tasks":
			if tok, err = dec.Token(); err != nil || tok != json.Delim('[') {
				return false
			}
			for dec.More() {
				if dec.Decode(&discard) != nil {
					return false
				}
			}
			if tok, err = dec.Token(); err != nil || tok != json.Delim(']') {
				return false
			}
			tasks = true
		default:
			var dest any = &discard
			if field := fields[key]; field != nil {
				dest = field
			}
			if dec.Decode(dest) != nil {
				return false
			}
		}
	}
	if tok, err := dec.Token(); err != nil || tok != json.Delim('}') {
		return false
	}
	if _, err := dec.Token(); err != io.EOF || format != "professional-project" || strings.TrimSpace(name) == "" || strings.TrimSpace(projectID) == "" {
		return false
	}
	if version == 1 {
		return storage == "" && tasks
	}
	if version != 2 || storage != "sqlite-zlib-base64" || len(checksum) != 64 {
		return false
	}
	source := bufio.NewReader(base64.NewDecoder(base64.StdEncoding, strings.NewReader(database)))
	reader, err := zlib.NewReader(source)
	if err != nil {
		return false
	}
	defer reader.Close()
	var head [100]byte
	if _, err := io.ReadFull(reader, head[:]); err != nil || !bytes.HasPrefix(head[:], []byte("SQLite format 3\x00")) {
		return false
	}
	h := sha256.New()
	h.Write(head[:])
	if _, err := io.Copy(h, reader); err != nil {
		return false
	}
	_, err = source.ReadByte()
	return err == io.EOF && strings.EqualFold(hex.EncodeToString(h.Sum(nil)), checksum)
}

// V3 stores large values as 128 KiB records. Reset the decoder's input budget
// per record, never per project, and require the complete closing envelope.
func validRecordProject(r io.Reader) bool {
	const window = 512 << 10
	limited := &io.LimitedReader{R: r, N: window}
	dec := json.NewDecoder(limited)
	token := func(want json.Delim) bool { v, e := dec.Token(); return e == nil && v == want }
	if !token('{') {
		return false
	}
	seen := map[string]bool{}
	var header struct{ ProjectID, Name string }
	var format string
	var schema int
	tasks, identity := false, false
	for dec.More() {
		k, e := dec.Token()
		field, ok := k.(string)
		if e != nil || !ok || seen[field] {
			return false
		}
		seen[field] = true
		limited.N = window
		switch field {
		case "format":
			if dec.Decode(&format) != nil || format != "professional-project" {
				return false
			}
		case "schemaVersion":
			if dec.Decode(&schema) != nil || schema != 3 {
				return false
			}
		case "header":
			if dec.Decode(&header) != nil {
				return false
			}
		case "records":
			if !token('[') {
				return false
			}
			for dec.More() {
				limited.N = window
				var rec struct {
					Collection, Key string
					Value           json.RawMessage
				}
				if dec.Decode(&rec) != nil || rec.Collection == "" || rec.Key == "" || len(rec.Value) == 0 {
					return false
				}
				if rec.Collection == "PPv3Fields" {
					var field struct{ Name, Collection string }
					if json.Unmarshal(rec.Value, &field) != nil || field.Name == "" {
						return false
					}
					if field.Name == "tasks" && field.Collection == "tasks" {
						tasks = true
					}
					if field.Name == "projectId" {
						identity = true
					}
				}
			}
			if !token(']') {
				return false
			}
		default:
			return false
		}
	}
	if !token('}') || !tasks || !identity || format == "" || schema != 3 || strings.TrimSpace(header.ProjectID) == "" || strings.TrimSpace(header.Name) == "" {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF && limited.N > 0
}
