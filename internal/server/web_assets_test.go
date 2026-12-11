package server

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedWebAssetsMatchRuntimeInventory(t *testing.T) {
	// Optional trees are embedded only in the default build (assets_optional.go).
	// They are covered by TestOptionalAssetsServeFromOwnPrefixes instead.
	optional := func(path string) bool {
		for _, prefix := range []string{
			"web/vendor/drawio/", "web/vendor/markdown-export/",
			"web/avatars/xiaomi-enhanced/", "web/avatars/xiaomi-original/",
			"web/starmap/",
		} {
			if strings.HasPrefix(path, prefix) {
				return true
			}
		}
		return false
	}
	buildOnly := func(path string) bool {
		name := strings.TrimPrefix(path, "web/")
		return strings.HasSuffix(path, ".ts") || path == "web/TYPESCRIPT.md" ||
			(!strings.Contains(name, "/") && strings.HasPrefix(name, "tsconfig") && strings.HasSuffix(name, ".json"))
	}
	err := filepath.WalkDir("web", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		// Finder/AppleDouble metadata is not a runtime asset and must not fail the inventory.
		if name := entry.Name(); strings.HasPrefix(name, ".") || strings.HasPrefix(name, "._") {
			return nil
		}
		path = filepath.ToSlash(path)
		if optional(path) {
			return nil
		}
		file, err := assets.Open(path)
		if buildOnly(path) {
			if err == nil {
				file.Close()
				t.Errorf("build-time source leaked into runtime assets: %s", path)
			}
			return nil
		}
		if err != nil {
			t.Errorf("runtime asset is not embedded: %s: %v", path, err)
			return nil
		}
		return file.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}
