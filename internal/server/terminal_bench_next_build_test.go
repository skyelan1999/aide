package server

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestTerminalBenchNextBuildMetadataCandidate(t *testing.T) {
	task := &Task{TerminalBenchBridgeRequired: true}
	command := "NEXT_TELEMETRY_DISABLED=1 /usr/local/bin/node /app/node_modules/next/dist/bin/next build"
	got := terminalBenchReviewPathsWithDiagnostics(task, command)
	if !reflect.DeepEqual(got, []string{"/app/node_modules/next/dist/bin/next", "/app/.next"}) {
		t.Fatalf("Next build must observe the default output path as metadata: got %q", got)
	}
	for _, command := range []string{
		"node /app/node_modules/next/dist/bin/next dev",
		"node /app/node_modules/next/dist/bin/next build /other",
		"node /app/node_modules/next/dist/bin/next build && echo done",
		"PATH=/tmp node /app/node_modules/next/dist/bin/next build",
		"node /app/bin/next build",
	} {
		for _, p := range terminalBenchReviewPathsWithDiagnostics(task, command) {
			if p == "/app/.next" {
				t.Errorf("unexpected output candidate for %q", command)
			}
		}
	}
}

func TestTerminalBenchNextBuildPrioritizesObservedProjectFiles(t *testing.T) {
	uses := []ToolUse{
		benchDependencyRead("/app/node_modules/next/dist/bin/next", "require('../cli/next-build');"),
		benchDependencyRead("/app/next.config.ts", "export default { poweredByHeader: false };"),
		benchDependencyRead("/app/app/page.tsx", "export default function Page() { return <main/> }"),
	}
	for i := 0; i < 6; i++ {
		uses = append(uses, benchDependencyRead(fmt.Sprintf("/app/aaa%d.js", i), strings.Repeat("x", 12000)))
	}
	task := &Task{TerminalBenchBridgeRequired: true, ToolUses: uses}
	command := "node /app/node_modules/next/dist/bin/next build"
	evidence := terminalBenchReviewEvidence(task, command, func(ToolUse) bool { return true })
	for _, p := range []string{"/app/node_modules/next/dist/bin/next", "/app/next.config.ts", "/app/app/page.tsx"} {
		if !strings.Contains(evidence, "file "+p+"\n") {
			t.Errorf("missing observed project source %s", p)
		}
	}
	evidence = terminalBenchReviewEvidence(task, command, func(u ToolUse) bool {
		return !strings.Contains(u.Args, "/app/app/page.tsx")
	})
	if strings.Contains(evidence, "file /app/app/page.tsx\n") {
		t.Fatal("unverified source included")
	}
}
