package server

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const pythonRuntimeDir = "/usr/local/share/aide/python-runtime"
const pythonRuntimeMaxBytes = 32 << 20

type pinnedPythonRuntimeKey struct{}
type pinnedPythonRuntime struct {
	SHA256   string   `json:"sha256"`
	Origin   string   `json:"origin"`
	Packages []string `json:"packages"`
}

// The operator provisions this directory outside the workspace. The tool call
// cannot supply a path, a digest, or package provenance.
func readPinnedPythonRuntime(dir string) (*pinnedPythonRuntime, error) {
	f, err := os.Open(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	var rt pinnedPythonRuntime
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &rt) != nil || !validOutputLimitHash(rt.SHA256) || strings.ToLower(rt.SHA256) != rt.SHA256 || len(rt.Packages) == 0 || rt.Origin == "" {
		return nil, errors.New("invalid operator-provided Python runtime manifest")
	}
	z, err := os.Open(filepath.Join(dir, rt.SHA256+".zip"))
	if err != nil {
		return nil, err
	}
	defer z.Close()
	info, err := z.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > pythonRuntimeMaxBytes {
		return nil, errors.New("invalid Python runtime archive")
	}
	// The child verifies the very bytes it imports against this approved digest.
	return &rt, nil
}
