package server

import (
	"slices"
	"testing"
)

func TestBenchLiteralEnvironmentPrefixCollectsEvidence(t *testing.T) {
	command := "NODE_DISABLE_COMPILE_CACHE=1 node ./tools/check.js --noEmit"
	if got := terminalBenchExecutableNames(command); !slices.Contains(got, "node") {
		t.Errorf("executable evidence = %v, want node", got)
	}
	if got := terminalBenchReviewPaths(command); !slices.Contains(got, "/app/tools/check.js") {
		t.Errorf("path evidence = %v, want /app/tools/check.js", got)
	}
}

func TestBenchEvidenceRejectsUnknownEnvironmentPrefix(t *testing.T) {
	for _, command := range []string{
		"PATH=/tmp node ./tools/check.js --noEmit",
		"NODE_OPTIONS=--require=other.js node ./tools/check.js --noEmit",
		"NODE_DISABLE_COMPILE_CACHE=0 node ./tools/check.js --noEmit",
	} {
		if got := terminalBenchExecutableNames(command); slices.Contains(got, "node") {
			t.Errorf("unexpected executable evidence for %q: %v", command, got)
		}
		if got := terminalBenchReviewPaths(command); len(got) != 0 {
			t.Errorf("unexpected path evidence for %q: %v", command, got)
		}
	}
}

func TestBenchNodeReviewWithLiteralEnvironmentPrefixes(t *testing.T) {
	command := "NEXT_TELEMETRY_DISABLED=1 NODE_DISABLE_COMPILE_CACHE=1 node ./tools/check.js --noEmit"
	if target, ok := terminalBenchNodeReviewTarget(command); !ok || target != "/app/tools/check.js" {
		t.Errorf("node review target = %q, %v", target, ok)
	}
}
