package server

import (
	"strings"
	"testing"
)

func TestBenchMetadataDiscoveryEvidence(t *testing.T) {
	for _, command := range []string{
		"command -v python3; command -v stat",
		"pwd; stat -c '%F %a %n' /usr/bin/python3; readlink -e /app/python3",
		"command -V coqtop && namei -l /app/coqtop",
	} {
		if !terminalBenchMetadataRead(command) {
			t.Errorf("metadata command not recognized: %q", command)
		}
	}
	for _, command := range []string{
		"command -v python3; python3 /app/task.py",
		"command -v python3 | cat",
		"command -v $(touch /app/file)",
		"command -v -p python3",
		"readlink -f relative",
		"stat /app/file > /app/output",
	} {
		if terminalBenchMetadataRead(command) {
			t.Errorf("non-metadata command recognized: %q", command)
		}
	}

	discovery := ToolUse{Tool: "run_shell", Args: "{\"command\":\"command -v python3\"}", Result: "exit code: 0\n/usr/local/bin/python3\n"}
	stat := ToolUse{Tool: "run_shell", Args: "{\"command\":\"stat /usr/local/bin/python3\"}", Result: "exit code: 0\nregular file\n"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{discovery, stat}}
	evidence := terminalBenchReviewEvidence(task, "python3 /app/task.py", func(ToolUse) bool { return false })
	if !strings.Contains(evidence, "/usr/local/bin/python3") || !strings.Contains(evidence, "regular file") {
		t.Fatal("current discovery evidence was lost")
	}
	task.ToolUses = append(task.ToolUses, ToolUse{
		Tool: "write_file", Args: "{\"path\":\"/app/task.py\",\"content\":\"updated\"}",
		Result: "Harbor file verified /app/task.py SHA256 " + approvalFingerprint("updated"),
	})
	evidence = terminalBenchReviewEvidence(task, "python3 /app/task.py", func(ToolUse) bool { return true })
	if strings.Contains(evidence, "read command command -v") || strings.Contains(evidence, "regular file") {
		t.Fatal("discovery evidence crossed a later write")
	}
	task.ToolUses = []ToolUse{discovery, {Tool: "run_shell", Args: "{\"command\":\"python3 /app/task.py\"}", Result: "exit code: 0\n"}}
	evidence = terminalBenchReviewEvidence(task, "python3 /app/task.py", func(ToolUse) bool { return true })
	if strings.Contains(evidence, "read command command -v") {
		t.Fatal("discovery evidence crossed an uncertain execution")
	}
}

func TestBenchMetadataKeepsDiscoveryAcrossAbsoluteDiagnostics(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "command -v python3"}), Result: "exit code: 0\n/usr/local/bin/python3\n"},
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "/usr/bin/stat -c '%F %n' /usr/local/bin/python3"}), Result: "exit code: 0\nsymbolic link\n"},
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "/usr/bin/readlink -f /usr/local/bin/python3"}), Result: "exit code: 0\n/usr/local/bin/python3.11\n"},
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "/usr/bin/stat -c '%F %n' /app/missing"}), Result: "exit code: 1\n"},
	}}
	evidence := terminalBenchReviewEvidence(task, "/usr/local/bin/python3.11 /app/task.py", func(ToolUse) bool { return false })
	for _, expected := range []string{"command -v python3", "symbolic link", "/usr/local/bin/python3.11"} {
		if !strings.Contains(evidence, expected) {
			t.Errorf("missing %q in diagnostic evidence", expected)
		}
	}
	for _, command := range []string{"/tmp/stat -c '%F' /app/file", "/usr/bin/stat -c '%F' /app/../etc/passwd", "/usr/bin/readlink -f $(touch /app/out)", "/usr/bin/readlink -f /app/file; touch /app/out"} {
		if terminalBenchMetadataRead(command) {
			t.Errorf("unexpected metadata evidence for %q", command)
		}
	}
}

func TestBenchAbsoluteDiagnosticsRequireFreshFileSnapshots(t *testing.T) {
	content := "print('example')\n"
	read := ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": "/app/task.py"}),
		Result: "Harbor file /app/task.py SHA256 " + approvalFingerprint(content) + "\n" + content}
	diagnostic := ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "/usr/bin/stat -c '%F' /app/task.py"}), Result: "exit code: 0\nregular file\n"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{read, diagnostic}}
	for _, valid := range []bool{false, true} {
		checked := false
		evidence := terminalBenchReviewEvidence(task, "python3 /app/task.py", func(use ToolUse) bool {
			checked = use.Tool == "read_file"
			return valid
		})
		if !checked || strings.Contains(evidence, content) != valid {
			t.Errorf("file snapshot was not revalidated, valid=%v", valid)
		}
	}
	task.ToolUses = []ToolUse{diagnostic, {Tool: "unknown_tool", Args: "{}", Result: "done"}}
	if evidence := terminalBenchReviewEvidence(task, "python3 /app/task.py", func(ToolUse) bool { return true }); strings.Contains(evidence, "regular file") {
		t.Fatal("metadata crossed an uncertain tool execution")
	}
}

func TestBenchPathDiscoveryPreservesEarlierDiagnostics(t *testing.T) {
	for _, command := range []string{"type -P python3.11", "/usr/bin/readlink -- /usr/local/bin/python3"} {
		if !terminalBenchMetadataRead(command) || !terminalBenchMetadataNeedsRevalidation(command) {
			t.Errorf("expected diagnostic boundary for %q", command)
		}
	}
	for _, command := range []string{"type -P $(touch /app/out)", "type -P -a python3", "/usr/bin/readlink -- /app/../etc/passwd", "type -P python3; touch /app/out"} {
		if terminalBenchMetadataRead(command) {
			t.Errorf("unexpected diagnostic evidence for %q", command)
		}
	}
	read := ToolUse{Tool: "read_file", Args: mustJSON(map[string]any{"path": "/app/task.py"}), Result: "Harbor file /app/task.py SHA256 example\nsource"}
	stat := ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "/usr/bin/stat -c '%F %n' /usr/local/bin/python3.11"}), Result: "exit code: 0\nregular file /usr/local/bin/python3.11\n"}
	discovery := ToolUse{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "type -P python3.11"}), Result: "exit code: 0\n/usr/local/bin/python3.11\n"}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{read, stat, discovery}}
	checked := false
	evidence := terminalBenchReviewEvidence(task, "/usr/local/bin/python3.11 /app/task.py", func(use ToolUse) bool {
		checked = use.Tool == "read_file"
		return false
	})
	if !checked || strings.Contains(evidence, "\nsource") || !strings.Contains(evidence, "regular file /usr/local/bin/python3.11") || !strings.Contains(evidence, "read command type -P python3.11") {
		t.Fatal("diagnostic history or file revalidation was lost")
	}
}

func TestBenchHistoricalDiagnosticsAreSeparateFromCurrentEvidence(t *testing.T) {
	statCommand := "stat -c '%F %a %U:%G %n -> %N' /usr/local/bin/python3.11"
	if !terminalBenchMetadataRead(statCommand) {
		t.Fatal("quoted stat format was not recognized")
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": statCommand}), Result: "exit code: 0\nregular file\n"},
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "some-operation"}), Result: "exit code: 0\n"},
		{Tool: "run_shell", Args: mustJSON(map[string]any{"command": "stat /usr/local/bin/python3.11; touch /app/out"}), Result: "exit code: 0\nnot metadata\n"},
	}}
	command := "/usr/local/bin/python3.11 /app/task.py"
	current := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true })
	if strings.Contains(current, "regular file") {
		t.Fatal("stale diagnostic presented as current evidence")
	}
	history := terminalBenchHistoricalDiagnostics(task, command, current)
	if !strings.Contains(history, "state may have changed") || !strings.Contains(history, statCommand) || strings.Contains(history, "not metadata") {
		t.Fatal("historical diagnostic was missing or not clearly separated")
	}
	if terminalBenchHistoricalDiagnostics(task, "/usr/bin/other", current) != "" {
		t.Fatal("unrelated diagnostic was retained")
	}
}
