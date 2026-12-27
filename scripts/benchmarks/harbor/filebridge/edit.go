//go:build linux

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxEditFile = 4 << 20

// Both preview and commit recompute the same deterministic replacement in
// the trial. The caller sees only the edited window and whole-file hashes.
func prepareEdit(before snapshot, r request) (snapshot, string, error) {
	if !before.Exists || r.Version == "" || before.rangeIdentity != r.Version {
		return snapshot{}, "", errors.New("version mismatch; read_file the target range again")
	}
	if r.OldText == "" || len(r.OldText) > maxRangeText || r.OldText == r.Content ||
		!utf8.ValidString(r.OldText) || strings.IndexByte(r.OldText, 0) >= 0 {
		return snapshot{}, "", errors.New("provide a nonempty, changed UTF-8 anchor up to 12 KiB")
	}
	at := strings.Index(before.Content, r.OldText)
	// Count overlapping occurrences as ambiguous too (e.g. "xx" in "xxx").
	if at < 0 || strings.Contains(before.Content[at+1:], r.OldText) {
		return snapshot{}, "", errors.New("oldText must occur exactly once; read_file more surrounding text")
	}
	end := at + len(r.OldText)
	if len(before.Content)-len(r.OldText)+len(r.Content) > maxEditFile {
		return snapshot{}, "", errors.New("edited file exceeds 4 MiB")
	}
	updated := before.Content[:at] + r.Content + before.Content[end:]
	lo, hi := max(0, at-512), min(len(before.Content), end+512)
	for lo < at && !utf8.RuneStart(before.Content[lo]) {
		lo++
	}
	for hi < len(before.Content) && !utf8.RuneStart(before.Content[hi]) {
		hi++
	}
	excerpt := before.Content[lo:hi]
	return snapshot{
		Exists: true, Regular: before.Regular, LinkCount: before.LinkCount, Version: r.Version,
		Content: excerpt, Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(excerpt))),
		FileSize: int64(len(before.Content)), ExcerptStart: int64(lo),
		FileHash: before.Hash, EditedHash: fmt.Sprintf("%x", sha256.Sum256([]byte(updated))),
	}, updated, nil
}
