package server

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"aide/internal/execsandbox"
)

func TestShellMemoryBudgetValidation(t *testing.T) {
	for _, v := range []any{nil, float64(128), float64(768), float64(1536), float64(4096), float64(4864)} {
		ctx, err := shellMemoryBudgetContext(context.Background(), v)
		if err != nil || shellMemoryBudget(ctx) < 128 || shellMemoryBudget(ctx) > execsandbox.MaxCommandMemoryMiB {
			t.Fatalf("valid memory policy: %v %v", v, err)
		}
	}
	for _, v := range []any{"128", float64(127), float64(4865), 128.5, math.NaN(), math.Inf(1)} {
		if _, err := shellMemoryBudgetContext(context.Background(), v); err == nil {
			t.Fatalf("invalid memory budget accepted: %v", v)
		}
	}
	if shellMemoryBudget(context.Background()) != 768 {
		t.Fatal("missing context must retain default")
	}
}

func TestShellTimeoutValidation(t *testing.T) {
	for _, v := range []any{nil, float64(1), float64(300), float64(3600), float64(7200)} {
		ctx, err := shellTimeoutContext(context.Background(), v)
		if err != nil {
			t.Fatalf("valid timeout rejected: %v %v", v, err)
		}
		if v != nil {
			got, ok := shellTimeoutOverride(ctx)
			if !ok || got != int(v.(float64)) {
				t.Fatalf("timeout round trip: %v got %d %v", v, got, ok)
			}
		}
	}
	for _, v := range []any{"300", float64(0), float64(7201), 1.5, math.NaN(), math.Inf(1)} {
		if _, err := shellTimeoutContext(context.Background(), v); err == nil {
			t.Fatalf("invalid timeout accepted: %v", v)
		}
	}
	if _, ok := shellTimeoutOverride(context.Background()); ok {
		t.Fatal("missing timeout must retain the configured default")
	}
}

func TestRunShellToolAdvertisesRaisedMemoryBudget(t *testing.T) {
	found := false
	for _, raw := range builtinTools {
		tool, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		fn, _ := tool["function"].(map[string]any)
		if fn["name"] != "run_shell" {
			continue
		}
		found = true
		parameters, _ := fn["parameters"].(map[string]any)
		properties, _ := parameters["properties"].(map[string]any)
		memory, _ := properties["memoryMiB"].(map[string]any)
		if memory["maximum"] != execsandbox.MaxCommandMemoryMiB {
			t.Fatalf("web tool memory maximum = %v, want %d", memory["maximum"], execsandbox.MaxCommandMemoryMiB)
		}
		timeout, _ := properties["timeoutSec"].(map[string]any)
		if timeout["maximum"] != maxShellCommandTimeoutSec {
			t.Fatalf("web tool timeout maximum = %v, want %d", timeout["maximum"], maxShellCommandTimeoutSec)
		}
	}
	if !found {
		t.Fatal("run_shell web tool not found")
	}
}

func TestShellMemoryFailureReturnsRepairGuidance(t *testing.T) {
	text := analyzeShellFailure("python3 process-source.dwg.py", "", -1, errors.New("command memory budget exceeded: 800 MiB RSS > 768 MiB"))
	if !strings.Contains(text, "超过作业内存预算") || !strings.Contains(text, "更小批次") || !strings.Contains(text, "memoryMiB") || !strings.Contains(text, "不得通过 setsid") || strings.Contains(text, "不要再探测/安装") {
		t.Fatalf("resource failure misclassified: %s", text)
	}
}
