package server

import "fmt"

// TaskSpec is the immutable execution portion of a task. Runtime status,
// transcript and pending approvals deliberately remain outside the snapshot.
type TaskSpec struct {
	Version                   int               `json:"version"`
	WorkspaceID               string            `json:"workspaceId"`
	WorkspaceRev              uint64            `json:"workspaceRev"`
	WorkspaceMode             string            `json:"workspaceMode"`
	WorkspaceRemotePath       string            `json:"workspaceRemotePath"`
	AgentRoot                 AgentRoot         `json:"agentRoot"`
	Model                     string            `json:"model"`
	AgentTools                []string          `json:"agentTools,omitempty"`
	AgentToolsSet             bool              `json:"agentToolsSet"`
	ExecutionPolicy           *ExecutionPolicy  `json:"executionPolicy,omitempty"`
	HarnessConfig             *HarnessConfig    `json:"harnessConfig,omitempty"`
	ProjectInstructionContext string            `json:"projectInstructionContext,omitempty"`
	ProjectInstructionSources []string          `json:"projectInstructionSources,omitempty"`
	ProjectInstructionError   string            `json:"projectInstructionError,omitempty"`
	ProjectPermissionRules    []DeclarativeRule `json:"projectPermissionRules,omitempty"`
	ProjectPermissionError    string            `json:"projectPermissionError,omitempty"`
	NetworkAccess             string            `json:"networkAccess"`
}

func normalizeNetworkAccess(value string) (string, error) {
	if value == "" {
		return "disabled", nil
	}
	if value != "disabled" && value != "enabled" {
		return "", fmt.Errorf("networkAccess 只支持 disabled 或 enabled")
	}
	return value, nil
}

func freezeTaskSpec(task *Task) *TaskSpec {
	if task == nil {
		return nil
	}
	network, _ := normalizeNetworkAccess(task.NetworkAccess)
	return &TaskSpec{
		Version: 1, WorkspaceID: task.WorkspaceID, WorkspaceRev: task.WorkspaceRev,
		WorkspaceMode: task.WorkspaceMode, WorkspaceRemotePath: task.WorkspaceRemotePath,
		AgentRoot: task.AgentRoot, Model: task.Model,
		AgentTools: append([]string(nil), task.AgentTools...), AgentToolsSet: task.AgentToolsSet,
		ExecutionPolicy: cloneExecutionValue(task.ExecutionPolicy), HarnessConfig: cloneExecutionValue(task.HarnessConfig),
		ProjectInstructionContext: task.ProjectInstructionContext,
		ProjectInstructionSources: append([]string(nil), task.ProjectInstructionSources...),
		ProjectInstructionError:   task.ProjectInstructionError,
		ProjectPermissionRules:    append([]DeclarativeRule(nil), task.ProjectPermissionRules...),
		ProjectPermissionError:    task.ProjectPermissionError, NetworkAccess: network,
	}
}

// applyTaskSpec deep-copies the parent snapshot before a subagent can modify
// its own role, model or tool list. A nil spec supports pre-v1 persisted tasks.
func (task *Task) applyTaskSpec(spec *TaskSpec) {
	if task == nil || spec == nil {
		return
	}
	copySpec := cloneExecutionValue(spec)
	task.Spec = copySpec
	task.WorkspaceID = copySpec.WorkspaceID
	task.WorkspaceRev = copySpec.WorkspaceRev
	task.WorkspaceMode = copySpec.WorkspaceMode
	task.WorkspaceRemotePath = copySpec.WorkspaceRemotePath
	task.AgentRoot = copySpec.AgentRoot
	task.Model = copySpec.Model
	task.AgentTools = append([]string(nil), copySpec.AgentTools...)
	task.AgentToolsSet = copySpec.AgentToolsSet
	task.ExecutionPolicy = cloneExecutionValue(copySpec.ExecutionPolicy)
	task.HarnessConfig = cloneExecutionValue(copySpec.HarnessConfig)
	task.ProjectInstructionContext = copySpec.ProjectInstructionContext
	task.ProjectInstructionSources = append([]string(nil), copySpec.ProjectInstructionSources...)
	task.ProjectInstructionError = copySpec.ProjectInstructionError
	task.ProjectPermissionRules = append([]DeclarativeRule(nil), copySpec.ProjectPermissionRules...)
	task.ProjectPermissionError = copySpec.ProjectPermissionError
	task.NetworkAccess = copySpec.NetworkAccess
}

func (task *Task) inheritProjectSpec(parent *Task) {
	if parent == nil || task == nil {
		return
	}
	spec := parent.Spec
	if spec == nil {
		spec = freezeTaskSpec(parent)
	}
	task.ProjectInstructionContext = spec.ProjectInstructionContext
	task.ProjectInstructionSources = append([]string(nil), spec.ProjectInstructionSources...)
	task.ProjectInstructionError = spec.ProjectInstructionError
	task.ProjectPermissionRules = append([]DeclarativeRule(nil), spec.ProjectPermissionRules...)
	task.ProjectPermissionError = spec.ProjectPermissionError
	task.NetworkAccess = spec.NetworkAccess
}

func taskNetworkDisabled(task *Task, mode string) bool {
	if mode == "danger-full-access" {
		return false
	}
	return task == nil || task.NetworkAccess != "enabled"
}
