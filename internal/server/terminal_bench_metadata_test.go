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
