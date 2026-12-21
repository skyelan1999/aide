package server

import (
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

const (
	maxProjectFileBytes = 8 << 20
	maxProjectDBBytes   = 32 << 20
)

// Validate the native PP envelope and its compressed SQLite checksum before
// treating a proposal or a linked file as a project deliverable.
func validProjectFile(data []byte) bool {
	if len(data) == 0 || len(data) > maxProjectFileBytes {
		return false
	}
	var envelope struct {
		Format        string          `json:"format"`
		SchemaVersion int             `json:"schemaVersion"`
		Storage       string          `json:"storage"`
		Name          string          `json:"name"`
		ProjectID     string          `json:"projectId"`
		SHA256        string          `json:"sha256"`
		Database      string          `json:"database"`
		Tasks         json.RawMessage `json:"tasks"`
	}
	if json.Unmarshal(data, &envelope) != nil || envelope.Format != "professional-project" ||
		strings.TrimSpace(envelope.Name) == "" || strings.TrimSpace(envelope.ProjectID) == "" {
		return false
	}
	if envelope.SchemaVersion == 1 && envelope.Storage == "" {
		tasks := bytes.TrimSpace(envelope.Tasks)
		return len(tasks) > 0 && tasks[0] == '['
	}
	if envelope.SchemaVersion != 2 || envelope.Storage != "sqlite-zlib-base64" {
		return false
	}
	compressed, err := base64.StdEncoding.DecodeString(envelope.Database)
	if err != nil {
		return false
	}
	source := bytes.NewReader(compressed)
	reader, err := zlib.NewReader(source)
	if err != nil {
		return false
	}
	db, err := io.ReadAll(io.LimitReader(reader, maxProjectDBBytes+1))
	closeErr := reader.Close()
	if err != nil || closeErr != nil || len(db) < 100 || len(db) > maxProjectDBBytes || source.Len() != 0 ||
		!bytes.HasPrefix(db, []byte("SQLite format 3\x00")) {
		return false
	}
	digest := sha256.Sum256(db)
	return strings.EqualFold(hex.EncodeToString(digest[:]), envelope.SHA256)
}

func validProjectFileReader(f *os.File, size int64) bool {
	if size <= 0 || size > maxProjectFileBytes {
		return false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(f, size+1))
	return err == nil && int64(len(data)) == size && validProjectFile(data)
}
