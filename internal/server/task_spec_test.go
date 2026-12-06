package server

import (
	"encoding/json"
	"testing"
)

func TestTaskSpecFreezesProjectAndSubagentExecution(t *testing.T) {
	parent := &Task{
		WorkspaceID: "workspace-a", WorkspaceRev: 7, WorkspaceMode: "local",
		AgentRoot: AgentRoot{ContainerAbs: "/workspace", DisplayHost: "/workspace", ID: "workspace-a"},
		Model:     "parent-model", AgentTools: []string{"read_file"}, AgentToolsSet: true,
		ExecutionPolicy:           &ExecutionPolicy{ToolMaxRounds: 9, ChatBudgetSec: 44},
		HarnessConfig:             &HarnessConfig{MaxAgentDepth: 3},
		ProjectInstructionContext: "FROZEN_PROJECT_INSTRUCTION",
		ProjectInstructionSources: []string{".aide/instructions.md"},
		ProjectPermissionRules:    []DeclarativeRule{{ID: "allow-read", Decision: "allow", Tool: "read_file"}},
		NetworkAccess:             "disabled",
	}
	parent.Spec = freezeTaskSpec(parent)
	child := &Task{}
	child.applyTaskSpec(parent.Spec)
	child.Model = "child-model"
	child.Spec = freezeTaskSpec(child)

	parent.Spec.ProjectInstructionContext = "MUTATED"
	parent.Spec.ProjectPermissionRules[0].Tool = "run_shell"
	parent.Spec.ExecutionPolicy.ToolMaxRounds = 1
	parent.Spec.AgentTools[0] = "write_file"
	parent.ProjectInstructionContext = "ALSO_MUTATED"
	parent.NetworkAccess = "enabled"
	if child.ProjectInstructionContext != "FROZEN_PROJECT_INSTRUCTION" || child.ProjectPermissionRules[0].Tool != "read_file" {
		t.Fatalf("project snapshot changed through parent alias: %+v", child)
	}
	if child.ExecutionPolicy.ToolMaxRounds != 9 || child.AgentTools[0] != "read_file" || child.NetworkAccess != "disabled" {
		t.Fatalf("execution snapshot changed through parent alias: %+v", child)
	}
	encoded, err := json.Marshal(child)
	if err != nil {
		t.Fatal(err)
	}
	var restored Task
	if err := json.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	if restored.Spec == nil || restored.Spec.ProjectInstructionContext != "FROZEN_PROJECT_INSTRUCTION" || restored.Spec.NetworkAccess != "disabled" {
		t.Fatalf("spec did not survive persistence: %+v", restored.Spec)
	}
}

func TestTaskNetworkPolicyDefaultsAndExplicitEnable(t *testing.T) {
	if !taskNetworkDisabled(&Task{}, "workspace-write") || !taskNetworkDisabled(&Task{NetworkAccess: "disabled"}, "read-only") {
		t.Fatal("restricted task did not default to disabled network")
	}
	if taskNetworkDisabled(&Task{NetworkAccess: "enabled"}, "workspace-write") {
		t.Fatal("explicit network grant was ignored")
	}
	if taskNetworkDisabled(&Task{NetworkAccess: "disabled"}, "danger-full-access") {
		t.Fatal("full-access mode must not claim an enforceable network restriction")
	}
	for _, value := range []string{"", "disabled", "enabled"} {
		if _, err := normalizeNetworkAccess(value); err != nil {
			t.Fatalf("valid network policy %q rejected: %v", value, err)
		}
	}
	if _, err := normalizeNetworkAccess("project-says-yes"); err == nil {
		t.Fatal("invalid network policy accepted")
	}
}
