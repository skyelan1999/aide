package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBinarySHA256FreshContent(t *testing.T) {
	file := filepath.Join(t.TempDir(), "program")
	stamp := time.Unix(1000, 0)
	check := func(content []byte) {
		t.Helper()
		if err := os.WriteFile(file, content, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(file, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		got, err := binarySHA256(file)
		want := sha256.Sum256(content)
		if err != nil || got != hex.EncodeToString(want[:]) {
			t.Fatalf("digest mismatch: %v", err)
		}
	}
	check(nil)
	content := bytes.Repeat([]byte("fresh executable bytes"), 8192)
	check(content)
	// Same size and timestamp must not reuse an earlier result.
	content[len(content)/2] ^= 1
	check(content)
	replacement := filepath.Join(filepath.Dir(file), "replacement")
	if err := os.Rename(file, replacement); err != nil {
		t.Fatal(err)
	}
	check(bytes.Repeat([]byte("z"), len(content)))
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if sum, err := binarySHA256(file); err == nil || sum != "" {
		t.Fatal("missing executable accepted")
	}
	if sum, err := binarySHA256(filepath.Dir(file)); err == nil || sum != "" {
		t.Fatal("unreadable content accepted")
	}
}

func TestStartupIntegrityReusesOnlySuppliedDigest(t *testing.T) {
	data := t.TempDir()
	digest := strings.Repeat("a", 64)
	if err := buildBaseline(data, digest, nil); err != nil {
		t.Fatal(err)
	}
	startup := verifyIntegrityCachedWithBinary(data, os.ReadFile, nil, digest, nil)
	if len(startup.Checks) == 0 || startup.Checks[0].Name != "binary" || !startup.Checks[0].OK {
		t.Fatalf("startup did not use its fresh digest: %+v", startup.Checks)
	}
	// A later independent check must read the real executable again, not treat
	// the startup digest as a process-wide cache.
	later := verifyIntegrityCached(data, os.ReadFile, nil)
	if len(later.Checks) == 0 || later.Checks[0].Name != "binary" || later.Checks[0].OK {
		t.Fatalf("later check reused a stale digest: %+v", later.Checks)
	}
}

func BenchmarkBinarySHA256(b *testing.B) {
	file := filepath.Join(b.TempDir(), "program")
	data := bytes.Repeat([]byte("x"), 16<<20)
	if err := os.WriteFile(file, data, 0600); err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := binarySHA256(file); err != nil {
			b.Fatal(err)
		}
	}
}
