package server

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestTerminalBenchPromptOutputMetadata(t *testing.T) {
	task := &Task{
		TerminalBenchBridgeRequired: true,
		Prompt:                      "Write /app/out/b.npz and /app/out/a.npz. Read /app/input.json. Ignore /app/elsewhere/c.npz.",
	}
	command := "python3 -I -S -B /app/main.py --config /app/input.json --output /app/out"
	want := []string{"/app/main.py", "/app/input.json", "/app/out", "/app/out/a.npz", "/app/out/b.npz"}
	if got := terminalBenchReviewPathsWithDiagnostics(task, command); !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata candidates = %q, want %q", got, want)
	}
}

func TestTerminalBenchPromptOutputMetadataBoundaries(t *testing.T) {
	const prompt = "Write /app/out/a.txt, /app/out/nested/b.txt, /app/out/../secret.txt, /app/out/id_rsa and /app/other/c.txt."
	for _, tc := range []struct {
		command string
		want    []string
	}{
		{"tool --output /app/out", []string{"/app/out/a.txt", "/app/out/nested/b.txt"}},
		{"tool --outdir out", []string{"/app/out/a.txt", "/app/out/nested/b.txt"}},
		{"tool --unknown /app/out", nil},
		{"tool --output /app/out && other", nil},
		{"tool --output ../out", nil},
		{"tool --output /shared/out", nil},
		{"tool -- --output /app/out", nil},
	} {
		t.Run(tc.command, func(t *testing.T) {
			if got := terminalBenchPromptOutputPaths(prompt, tc.command, nil); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("metadata candidates = %q, want %q", got, tc.want)
			}
		})
	}
	task := &Task{Prompt: prompt}
	if got := terminalBenchReviewPathsWithDiagnostics(task, "tool --output /app/out"); len(got) != 1 {
		t.Fatalf("non-Harbor task gained candidates: %q", got)
	}
}

func TestTerminalBenchPromptOutputMetadataLimit(t *testing.T) {
	var prompt strings.Builder
	for i := 0; i < 30; i++ {
		fmt.Fprintf(&prompt, "/app/out/file%02d.txt ", i)
	}
	got := terminalBenchPromptOutputPaths(prompt.String(), "tool --output /app/out", []string{"/app/out"})
	if len(got) != 16 || got[0] != "/app/out" || got[1] != "/app/out/file00.txt" || got[15] != "/app/out/file14.txt" {
		t.Fatalf("unexpected bounded candidates: %q", got)
	}
}

func TestTerminalBenchScriptOutputMetadataBoundaries(t *testing.T) {
	const entry = "/app/job.py"
	const command = "python3 -I -S -B /app/job.py"
	const source = "base = '/app/out/'\nname = 'result.txt'\nother = '/app/unlisted.txt'\n"
	read := ToolUse{Tool: "read_file", Args: `{"path":"/app/job.py"}`, Result: "Harbor file " + entry + " SHA256 " + approvalFingerprint(source) + "\n" + source}
	task := &Task{TerminalBenchBridgeRequired: true, Prompt: "Write /app/out/result.txt, /app/out/other.txt, /app/private/result.txt, /app/secret.key.", ToolUses: []ToolUse{read}}
	verify := func(ToolUse) bool { return true }
	want := []string{entry, "/app/out", "/app/out/result.txt"}
	if got := terminalBenchScriptOutputPaths(task, command, []string{entry}, verify); !reflect.DeepEqual(got, want) {
		t.Fatalf("metadata paths %v, want %v", got, want)
	}
	if got := terminalBenchScriptOutputPaths(task, command, want, verify); !reflect.DeepEqual(got, want) {
		t.Fatalf("duplicated metadata paths %v", got)
	}
	if got := terminalBenchScriptOutputPaths(task, command, nil, func(ToolUse) bool { return false }); len(got) != 0 {
		t.Fatalf("stale metadata %v", got)
	}
	for _, cmd := range []string{command + " && ./test", "python3 -c 'print(1)'", "python3 /app/another.py"} {
		if got := terminalBenchScriptOutputPaths(task, cmd, nil, verify); len(got) != 0 {
			t.Fatalf("unexpected metadata for %q: %v", cmd, got)
		}
	}
	many := make([]string, 15)
	for i := range many {
		many[i] = fmt.Sprintf("/app/file%02d", i)
	}
	if got := terminalBenchScriptOutputPaths(task, command, many, verify); len(got) != len(many) {
		t.Fatalf("incomplete metadata pair: %v", got)
	}
	many[14] = "/app/out"
	if got := terminalBenchScriptOutputPaths(task, command, many, verify); len(got) != 16 || got[15] != "/app/out/result.txt" {
		t.Fatalf("missing last available candidate: %v", got)
	}
	task.ToolUses = append(task.ToolUses, ToolUse{Tool: "write_file", Args: read.Args, Result: "rejected"})
	if got := terminalBenchScriptOutputPaths(task, command, nil, verify); len(got) != 0 {
		t.Fatalf("superseded metadata %v", got)
	}
	task.ToolUses = []ToolUse{read}
	task.TerminalBenchBridgeRequired = false
	if got := terminalBenchScriptOutputPaths(task, command, nil, verify); len(got) != 0 {
		t.Fatalf("non-Harbor metadata %v", got)
	}
}

func TestTerminalBenchScriptOutputMetadataFromByteRanges(t *testing.T) {
	const entry = "/app/job.py"
	const command = "python3 -I -S -B /app/job.py"
	const source = "base = '/app/out/'\nname = 'result.txt'\n"
	const split = 15
	version := approvalFingerprint("current")
	first := benchRelatedByteRange(entry, source[:split], version, 0, len(source))
	last := benchRelatedByteRange(entry, source[split:], version, split, len(source))
	task := &Task{
		TerminalBenchBridgeRequired: true,
		Prompt:                      "Write /app/out/result.txt and /app/out/other.txt.",
		ToolUses:                    []ToolUse{first, last},
	}
	want := []string{entry, "/app/out", "/app/out/result.txt"}
	var checked []string
	verify := func(use ToolUse) bool {
		checked = append(checked, use.Args)
		return true
	}
	got := terminalBenchScriptOutputPaths(task, command, []string{entry}, verify)
	if !reflect.DeepEqual(got, want) || !reflect.DeepEqual(checked, []string{first.Args, last.Args}) {
		t.Fatalf("complete ranges: got %v, verified %d parts, want %v and 2 verified parts", got, len(checked), want)
	}
	other := benchRelatedByteRange(entry, source[split:], approvalFingerprint("other"), split, len(source))
	sub := first
	sub.Who = "sub"
	for _, uses := range [][]ToolUse{
		{first}, {last}, {first, other}, {first, last, other}, {sub, last},
		{first, last, {Tool: "write_file", Args: first.Args, Result: "rejected"}},
	} {
		task.ToolUses = uses
		if got := terminalBenchScriptOutputPaths(task, command, nil, verify); len(got) != 0 {
			t.Fatalf("incomplete, foreign or superseded receipt produced %v", got)
		}
	}
	task.ToolUses = []ToolUse{first, last}
	for _, stale := range task.ToolUses {
		if got := terminalBenchScriptOutputPaths(task, command, nil, func(use ToolUse) bool {
			return use.Args != stale.Args
		}); len(got) != 0 {
			t.Fatalf("stale range produced %v", got)
		}
	}
}

func TestTerminalBenchScriptOutputMetadataInline(t *testing.T) {
	const prefix = "python3 -I -S -B -c "
	const literal = `'folder = "/app/out/"
name = "report.txt"
print("/app/results/another.txt", "/app/out/unknown.txt", "/app/out/auth.json", "/app/.secret/data.txt", "/shared/out/input.txt")'`
	task := &Task{
		TerminalBenchBridgeRequired: true,
		Prompt:                      "Write /app/out/report.txt and /app/results/another.txt. See /app/out/auth.json, /app/.secret/data.txt, /shared/out/input.txt and /app/output/unrelated.txt.",
	}
	verify := func(ToolUse) bool {
		t.Fatal("an inline command has no script receipt")
		return false
	}
	want := []string{"/app/out", "/app/out/report.txt", "/app/results", "/app/results/another.txt"}
	for _, cmd := range []string{
		prefix + literal,
		prefix + `'print("/app/out/report.txt", "/app/results/another.txt")'`,
		prefix + `'print('"'"'/app/out/report.txt'"'"')
print("/app/results/another.txt")'`,
		prefix + `'print('\''/app/out/report.txt'\'')
print("/app/results/another.txt")'`,
	} {
		if got := terminalBenchScriptOutputPaths(task, cmd, nil, verify); !reflect.DeepEqual(got, want) {
			t.Errorf("inline metadata paths = %v, want %v", got, want)
		}
	}
	for _, cmd := range []string{
		"python3 -c " + literal,
		prefix + literal + " && other",
		prefix + literal + " extra",
		prefix + `'print("/app/out/report.txt")
print('"$VALUE"')'`,
		prefix + `'print("/app/out/report.txt")
print('"'"'x'"'"')' && other`,
		prefix + literal + "\nother",
		prefix + "'print(\"/app/out/report.txt\")\n#" + strings.Repeat("x", 16000) + "'",
	} {
		if got := terminalBenchScriptOutputPaths(task, cmd, nil, verify); len(got) != 0 {
			t.Errorf("unsafe or oversized invocation gained paths: %v", got)
		}
	}
	const quoted = `'print('"'"'/app/out/report.txt'"'"')
print("/app/results/another.txt")'`
	if _, ok := terminalBenchPythonInlineEvidenceSource(prefix + quoted); ok {
		t.Fatal("path-only quoting must not extend imported source evidence")
	}
	many := make([]string, 15)
	for i := range many {
		many[i] = fmt.Sprintf("/app/path%02d", i)
	}
	if got := terminalBenchScriptOutputPaths(task, prefix+literal, many, verify); len(got) != 15 {
		t.Errorf("unexpected partial pair: %v", got)
	}
	task.TerminalBenchBridgeRequired = false
	if got := terminalBenchScriptOutputPaths(task, prefix+literal, nil, verify); len(got) != 0 {
		t.Errorf("non-benchmark paths: %v", got)
	}
}

func TestTerminalBenchScriptOutputMetadataFromRootedPath(t *testing.T) {
	const entry = "/app/job.py"
	const command = "python3 -I -S -B /app/job.py"
	const source = `from pathlib import Path
ROOT = Path("/app")
output = ROOT / "out/result.txt"
`
	task := &Task{
		TerminalBenchBridgeRequired: true,
		Prompt:                      "Write /app/out/result.txt and /app/out/other.txt.",
		ToolUses:                    []ToolUse{benchDependencyRead(entry, source)},
	}
	want := []string{entry, "/app/out", "/app/out/result.txt"}
	if got := terminalBenchScriptOutputPaths(task, command, []string{entry}, func(ToolUse) bool { return true }); !reflect.DeepEqual(got, want) {
		t.Errorf("missing metadata for the named output: got %v, want %v", got, want)
	}
	if got := terminalBenchScriptOutputPaths(task, command, nil, func(ToolUse) bool { return false }); len(got) != 0 {
		t.Errorf("stale evidence selected output metadata: %v", got)
	}
}

func TestTerminalBenchScriptOutputMetadataRootedBoundaries(t *testing.T) {
	const target = "/app/out/result.txt"
	const root = "ROOT = Path(\"/app\")\n"
	const join = "output = ROOT / \"out/result.txt\""
	for _, tc := range []struct{ name, source string }{
		{"unbound", join},
		{"input_read", root + `data = read_json(ROOT / "out/result.txt")`},
		{"input_argument", root + `parser.add_argument("--input", default=ROOT / "out/result.txt")`},
		{"different_root", "ROOT = Path('/workspace')\n" + join},
		{"reassigned", root + "ROOT = other\n" + join},
		{"conditional", "if flag:\n    " + root + join},
		{"commented", root + "# " + join},
		{"dynamic", root + join + " + suffix"},
		{"absolute", root + "output = ROOT / '/out/result.txt'"},
		{"traversal", root + "output = ROOT / 'dir/../out/result.txt'"},
		{"hidden", root + "output = ROOT / '.cache/result.txt'"},
		{"unlisted", root + "output = ROOT / 'out/other.txt'"},
		{"quoted", root + `text = 'example ROOT / "out/result.txt"'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := terminalBenchOutputCandidates("Write "+target, tc.source, ""); len(got) != 0 {
				t.Errorf("unexpected candidate: %v", got)
			}
		})
	}
	const source = "base = pathlib.Path('/app')\nparser.add_argument('--output', default=base / 'out/result.txt')"
	if got := terminalBenchOutputCandidates("Write "+target, source, ""); !reflect.DeepEqual(got, []string{target}) {
		t.Errorf("missing literal argument candidate: %v", got)
	}
}

func TestTerminalBenchPromptOutputMetadataFileParents(t *testing.T) {
	const command = "python3 -I -S -B /app/job.py --input /app/data --output /app/out/result.txt"
	task := &Task{TerminalBenchBridgeRequired: true, Prompt: "Read /app/data and write /app/out/result.txt."}
	want := []string{"/app/job.py", "/app/data", "/app/out/result.txt", "/app/out", "/app"}
	if got := terminalBenchReviewPathsWithDiagnostics(task, command); !reflect.DeepEqual(got, want) {
		t.Errorf("missing metadata for output ancestors: got %v, want %v", got, want)
	}
	for _, arg := range []string{"--output /app/out/result.txt", "-o /app/out/result.txt"} {
		if got := terminalBenchPromptOutputPaths(task.Prompt, "python3 /app/job.py "+arg, want[:3]); !reflect.DeepEqual(got, want) {
			t.Errorf("file target %s: got %v, want %v", arg, got, want)
		}
	}
	many := make([]string, 15)
	for i := range many {
		many[i] = fmt.Sprintf("/app/input-%d", i)
	}
	many[len(many)-1] = "/app/out/result.txt"
	if got := terminalBenchPromptOutputPaths(task.Prompt, command, many); len(got) != len(many) {
		t.Errorf("partial ancestor chain crossed metadata cap: %v", got)
	}
	task.Prompt = "Read /app/data."
	if got := terminalBenchReviewPathsWithDiagnostics(task, command); !reflect.DeepEqual(got, want[:3]) {
		t.Errorf("unlisted argument added metadata: %v", got)
	}
}
