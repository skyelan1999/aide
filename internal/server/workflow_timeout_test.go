package server

import (
	"testing"
	"time"
)

func TestTaskExecutionBudgetDefaults(t *testing.T) {
	policy := defaultExecutionPolicy(60)
	if got := time.Duration(policy.ChatBudgetSec) * time.Second; got != 2*time.Hour {
		t.Fatalf("chat budget default = %s, want 2h", got)
	}
	if got := time.Duration(policy.WorkflowBudgetSec) * time.Second; got != 15*time.Minute {
		t.Fatalf("workflow budget default = %s, want 15m", got)
	}
	if got := taskExecutionTimeout(&Task{Mode: "chat", ExecutionPolicy: &policy}); got != 2*time.Hour {
		t.Fatalf("chat task timeout = %s, want 2h", got)
	}
	if got := taskExecutionTimeout(&Task{Mode: "workflow", ExecutionPolicy: &policy}); got != 15*time.Minute {
		t.Fatalf("workflow task timeout = %s, want 15m", got)
	}
	if got := taskExecutionTimeout(&Task{Mode: "chat", ExecutionPolicy: &ExecutionPolicy{Version: 1, ChatBudgetSec: 360}}); got != 6*time.Minute {
		t.Fatalf("an existing task policy snapshot should remain unchanged, got %s", got)
	}
	if providerStreamTimeout != 2*time.Hour {
		t.Fatalf("provider stream timeout = %s, want 2h", providerStreamTimeout)
	}
	if got := providerStreamIdleTimeoutFor(Settings{}); got != 3*time.Minute {
		t.Fatalf("default provider stream idle timeout = %s, want 3m", got)
	}
	if got := providerStreamIdleTimeoutFor(Settings{ReasoningEffort: "max"}); got != 16*time.Minute {
		t.Fatalf("max reasoning provider stream idle timeout = %s, want 16m", got)
	}
	if got := providerStreamIdleTimeoutFor(Settings{ReasoningEffort: " xhigh "}); got != 16*time.Minute {
		t.Fatalf("xhigh reasoning provider stream idle timeout = %s, want 16m", got)
	}
	if contextCompactionTimeout != 2*time.Hour {
		t.Fatalf("context compaction timeout = %s, want 2h", contextCompactionTimeout)
	}
}

func TestAssistedFileReviewTimeoutScopesTerminalBench(t *testing.T) {
	if got := assistedFileReviewTimeout("terminal-bench-container"); got != 17*time.Minute {
		t.Fatalf("Terminal-Bench file review timeout = %s, want 17m", got)
	}
	if got := assistedFileReviewTimeout("local"); got != 60*time.Second {
		t.Fatalf("local file review timeout = %s, want 1m", got)
	}
}

func TestTaskExecutionBudgetMaximum(t *testing.T) {
	policy := defaultExecutionPolicy(60)
	policy.ChatBudgetSec = maxTaskExecutionBudgetSec
	policy.WorkflowBudgetSec = maxTaskExecutionBudgetSec
	if err := policy.validate(); err != nil {
		t.Fatalf("maximum task budget should validate: %v", err)
	}
	policy.ChatBudgetSec++
	if err := policy.validate(); err == nil {
		t.Fatal("task budget above the supported maximum should be rejected")
	}
}

func TestTaskResumeRefreshesOnlyModeBudget(t *testing.T) {
	original := ExecutionPolicy{Version: 1, ChatBudgetSec: 360, WorkflowBudgetSec: 900, ToolMaxRounds: 42, CompletionReviews: 2, ResearchCorrections: 1}
	current := ExecutionPolicy{Version: 1, ChatBudgetSec: 7200, WorkflowBudgetSec: 1200, ToolMaxRounds: 60, CompletionReviews: 3, ResearchCorrections: 2}

	chat := taskExecutionPolicyForResume(&Task{Mode: "chat", ExecutionPolicy: &original}, current)
	if chat.ChatBudgetSec != 7200 || chat.WorkflowBudgetSec != 900 || chat.ToolMaxRounds != 42 || chat.CompletionReviews != 2 || chat.ResearchCorrections != 1 {
		t.Fatalf("chat resume policy = %+v; want only chat budget refreshed", chat)
	}
	workflow := taskExecutionPolicyForResume(&Task{Mode: "workflow", ExecutionPolicy: &original}, current)
	if workflow.WorkflowBudgetSec != 1200 || workflow.ChatBudgetSec != 360 || workflow.ToolMaxRounds != 42 || workflow.CompletionReviews != 2 || workflow.ResearchCorrections != 1 {
		t.Fatalf("workflow resume policy = %+v; want only workflow budget refreshed", workflow)
	}
}
