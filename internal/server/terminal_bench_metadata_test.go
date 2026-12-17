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
