package server

import (
	"fmt"
	"strings"
	"testing"
)

func TestBenchPythonPackageRootEvidence(t *testing.T) {
	const entry = "/app/project/project/parsers/entry.py"
	const dependency = "/app/project/project/parsers/base.py"
	source := "from project.parsers.base import Parser\n"
	refs := terminalBenchPythonImportPaths(entry, source)
	if !refs[dependency] {
		t.Errorf("missing local package source candidate %s", dependency)
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: []ToolUse{
		benchDependencyRead(dependency, "class Parser: pass\n"),
		benchDependencyRead("/output/project/parsers/base.py", "unrelated = True\n"),
	}}
	related := terminalBenchRelatedFiles(task, Change{Path: entry, Content: source}, func(ToolUse) bool { return true })
	if len(related) != 1 || related[0].Path != dependency {
		t.Errorf("expected the verified local dependency %s, got %+v", dependency, related)
	}
	if rejected := terminalBenchRelatedFiles(task, Change{Path: entry, Content: source}, func(ToolUse) bool { return false }); len(rejected) != 0 {
		t.Errorf("unverified dependency was included: %+v", rejected)
	}
	for p := range refs {
		if !strings.HasPrefix(p, "/app/") {
			t.Errorf("candidate escaped the trial root: %s", p)
		}
	}
}

func TestBenchPythonPackageRootCandidates(t *testing.T) {
	cases := []struct {
		entry, source, dependency string
	}{
		{"/app/project/src/pkg/parsers/entry.py", "from pkg.parsers.base import Parser\n", "/app/project/src/pkg/parsers/base.py"},
		{"/app/project/src/pkg/entry.py", "from helpers.common import value\n", "/app/project/src/helpers/common.py"},
		{"/app/pkg/sub/entry.py", "from pkg.helper import value\n", "/app/pkg/helper.py"},
	}
	for _, tc := range cases {
		refs := terminalBenchPythonImportPaths(tc.entry, tc.source)
		if !refs[tc.dependency] {
			t.Errorf("%s: missing %s", tc.entry, tc.dependency)
		}
		for p := range refs {
			if !strings.HasPrefix(p, "/app/") {
				t.Errorf("candidate escaped the trial root: %s", p)
			}
		}
	}
	source := ""
	for i := 0; i < 100; i++ {
		source += fmt.Sprintf("import package_%d.long_name\n", i)
	}
	if refs := terminalBenchPythonImportPaths(cases[0].entry, source); len(refs) > 128 {
		t.Fatalf("candidate limit exceeded: %d", len(refs))
	}
}
