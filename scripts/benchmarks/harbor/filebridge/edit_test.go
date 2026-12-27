//go:build linux

package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

func TestExactEditLifecycle(t *testing.T) {
	const anchor = "heading = 'blue'\nrows = 17\n"
	const replacement = "heading = '湖蓝'\nrows = 23\n"
	const path = "/app/window.txt"
	prefix := strings.Repeat("甲", 23000)
	suffix := strings.Repeat("乙", 23000)
	initial := prefix + anchor + suffix
	want := prefix + replacement + suffix
	for _, scenario := range []string{"success", "changed", "ambiguous", "overlap", "symlink", "hardlink", "binary", "wrong-hash", "wrong-version", "oversize-content", "oversize-file", "delete"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "app"), 0755); err != nil {
				t.Fatal(err)
			}
			fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(fd)
			target := filepath.Join(root, path)
			seed := initial
			switch scenario {
			case "ambiguous":
				seed += anchor
			case "overlap":
				seed += "xxx"
			case "binary":
				seed += "\x00"
			case "oversize-file":
				seed += strings.Repeat("x", maxEditFile)
			}
			if err = os.WriteFile(target, []byte(seed), 0750); err != nil {
				t.Fatal(err)
			}
			verify := func(expected string) {
				t.Helper()
				b, err := os.ReadFile(target)
				if err != nil || string(b) != expected {
					t.Fatalf("file mismatch (%d bytes), err %v", len(b), err)
				}
			}
			if _, err = operate(fd, request{Op: "read", Path: path}); err == nil {
				t.Fatal("large file received full read")
			}
			if _, err = operate(fd, request{Op: "write", Path: path, Version: "missing", Content: "replace"}); err == nil {
				t.Fatal("unbounded full write")
			}
			start, count := int64(len(prefix)), int64(len(anchor))
			part, err := operate(fd, request{Op: "read", Path: path, ByteOffset: &start, ByteLimit: &count})
			if err != nil || part.Content != anchor {
				t.Fatalf("range: %v", err)
			}
			proposal := request{Op: "preview_edit", Path: path, Version: part.Version, OldText: anchor, Content: replacement}
			switch scenario {
			case "overlap":
				proposal.OldText = "xx"
			case "wrong-version":
				proposal.Version = "range:stale"
			case "oversize-content":
				proposal.Content = strings.Repeat("x", maxText+1)
			case "delete":
				proposal.Content = ""
			}
			preview, err := operate(fd, proposal)
			verify(seed)
			switch scenario {
			case "ambiguous", "overlap", "binary", "wrong-version", "oversize-content", "oversize-file":
				if err == nil {
					t.Fatal("unsafe preview accepted")
				}
				return
			}
			if err != nil || preview.FileSize <= 128<<10 || len(preview.Content) > len(anchor)+1028 || !utf8.ValidString(preview.Content) ||
				!strings.Contains(preview.Content, anchor) || preview.FileHash != fmt.Sprintf("%x", sha256.Sum256([]byte(seed))) {
				t.Fatalf("preview %v, %v", preview, err)
			}
			proposal.Op, proposal.ExpectedHash = "write", preview.EditedHash
			switch scenario {
			case "wrong-hash":
				proposal.ExpectedHash = strings.Repeat("a", 64)
			case "changed":
				seed = seed[:len(seed)-3] + "丙"
				if err = os.WriteFile(target, []byte(seed), 0750); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err = os.Rename(target, target+".other"); err != nil {
					t.Fatal(err)
				}
				if err = os.Symlink(target+".other", target); err != nil {
					t.Fatal(err)
				}
			case "hardlink":
				if err = os.Link(target, target+".other"); err != nil {
					t.Fatal(err)
				}
			}
			after, err := operate(fd, proposal)
			if scenario != "success" && scenario != "delete" {
				if err == nil {
					t.Fatal("unsafe write")
				}
				verify(seed)
				return
			}
			expected := want
			if scenario == "delete" {
				expected = prefix + suffix
			}
			if err != nil || after.Hash != fmt.Sprintf("%x", sha256.Sum256([]byte(expected))) || after.Hash != preview.EditedHash ||
				after.Content != "" || after.FileSize != int64(len(expected)) || after.mode != 0750 {
				t.Fatalf("unverified result %v, %v", after, err)
			}
			verify(expected)
			if _, err = operate(fd, proposal); err == nil {
				t.Fatal("replayed stale write")
			}
		})
	}
}
