package shellcmd

import (
	"strings"
	"testing"
)

func TestBasicReadOnlyShellClassification(t *testing.T) {
	for _, s := range []string{`cat "file with spaces.txt"`, `rg 'TODO|FIXME' .`, `find . -name '*.go'`, `sed -n '1,120p' README.md`, `sed -n '1,$p' README.md`, `pwd && ls -la`, `cat README.md | head -n 5`, `cd 'some folder' && ls`, `grep 'a;b' file.txt`, `ls; echo x`} {
		if !ReadOnlyAllowed(s) {
			t.Errorf("routine read requires approval: %s", s)
		}
	}
	for _, s := range []string{`mkdir docs`, `cat *.txt`, `cat $(touch x)`, `cat "$(touch x)"`, `cat x > out`, `cat x | tee out`, `ls && touch x`, `ls || touch x`, `ls &`, `cd .`, `sed -n '1p;w out' x`, `sed -i 's/a/b/' x`, `sed -n '1p' -i x`, `find . -de'lete'`, `find . -exec sh -c 'touch x' ';'`, `rg --pre=sh x`, `file -C -m magic`, `file -Cm magic`, `file --comp magic`, `git status`, `git diff`, `git log --out=out`, `git diff --output=out`, `git log --output out`, `git diff --ext-diff`, `git show --textconv HEAD`, `ls; touch x`, `ls\nx`, `ls # comment`, `'cat`, `cat <(touch x)`, `echo x\n touch x`} {
		if ReadOnlyAllowed(s) {
			t.Errorf("ambiguous/write/evaluation bypass: %s", s)
		}
	}
}

func TestReadOnlyShellCommandLengthBoundsWithoutCommandCountCap(t *testing.T) {
	parts := make([]string, 256)
	for i := range parts {
		parts[i] = "pwd"
	}
	command := strings.Join(parts, " && ")
	if len(command) >= 16000 {
		t.Fatal("test command unexpectedly exceeds the byte limit")
	}
	if !ReadOnlyAllowed(command) {
		t.Fatal("long chain of literal read-only commands was rejected by a command-count cap")
	}
	if ReadOnlyAllowed(strings.Repeat("x", 16001)) {
		t.Fatal("command exceeding the byte limit was accepted")
	}
}

const applyFollowupDiscovery = `find sglang -name "*test*function*" -o -name "*function*test*" | head; ls sglang/test 2>/dev/null | head -30`

func TestPostApplyReadOnlyDiscoveryWithStderrDiscard(t *testing.T) {
	analysis := Analyze(applyFollowupDiscovery)
	if analysis.RequiresApproval || len(analysis.Segments) != 4 ||
		analysis.Segments[2].Command != "ls sglang/test 2>/dev/null" {
		t.Fatalf("literal discovery did not retain its read-only segments: %+v", analysis)
	}
	if _, _, ok := LiteralCommands(applyFollowupDiscovery); ok {
		t.Fatal("non-classification parser unexpectedly changed its grammar")
	}
	for _, command := range []string{
		`ls 2>/dev/null`,
		`ls 2>/dev/null ; pwd`,
		`find . -name '*.go' 2>/dev/null | head`,
	} {
		if !ReadOnlyAllowed(command) {
			t.Errorf("safe discard rejected: %s", command)
		}
	}
	for _, command := range []string{
		`ls >/dev/null`, `ls 2>/dev/null2`, `ls 2>"$DEST"`, `ls 2>out`,
		`ls 2>/dev/null >out`, `ls 2>/dev/null other`, `ls 2>/dev/null 2>/dev/null`,
		`ls 2>/dev/null ` + "\\" + " ", `ls 2>/dev/null &`, `ls 2>/dev/null | tee out`,
		`find . -delete 2>/dev/null`, `find . -exec touch out ';' 2>/dev/null`,
		`cat x 2>/dev/null; touch out`, `ls 2>/dev/null; curl example.invalid`,
		`ls "foo"2>/dev/null`, `go list 2>/dev/null`, `ls 2>/dev/null$(touch out)`, `2>/dev/null ls`,
	} {
		if ReadOnlyAllowed(command) {
			t.Errorf("ambiguous or write-capable command entered read-only path: %s", command)
		}
	}
}

func TestLegacyReadOnlyAllowlistStaysConservative(t *testing.T) {
	for _, command := range []string{"git status", "git log --oneline", "go version", "ls -la", "python3 --version"} {
		if !LegacyReadOnlyAllowed(command) {
			t.Errorf("legacy allowlist rejected %q", command)
		}
	}
	for _, command := range []string{"git push", "rm -rf /", "cat $(touch x)", "go env -w GOPROXY=x", "pip install x"} {
		if LegacyReadOnlyAllowed(command) {
			t.Errorf("legacy allowlist accepted %q", command)
		}
	}
}
