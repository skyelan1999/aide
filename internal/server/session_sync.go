package server

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	stdhash "hash"
	"io"
	"strings"
)

// sessionRunRev is the cheap change token used by timeline polling. The
// manifest stays small and avoids a full session JSON serialization; a separate
// streaming SHA-256 covers large mutable payloads so same-length edits cannot
// be mistaken for an unchanged run.
type sessionRunRev struct {
	ID             string `json:"id"`
	Revision       string `json:"revision"`
	IgnoreSnapshot string `json:"ignoreSnapshot,omitempty"`
}

type sessionStepRev struct {
	Name           string             `json:"name"`
	Status         string             `json:"status"`
	ContentLength  int                `json:"contentLength"`
	ReasoningLen   int                `json:"reasoningLength"`
	OutputSegments []sessionOutputRev `json:"outputSegments,omitempty"`
}

type sessionOutputRev struct {
	ID            string `json:"id"`
	Round         int    `json:"round"`
	At            string `json:"at,omitempty"`
	ContentLength int    `json:"contentLength"`
}

type sessionToolRev struct {
	Tool           string `json:"tool"`
	CallID         string `json:"callId,omitempty"`
	CompletedAt    string `json:"completedAt,omitempty"`
	Who            string `json:"who,omitempty"`
	ChildSessionID string `json:"childSessionId,omitempty"`
	ChildNumber    int    `json:"childNumber,omitempty"`
	ChildTitle     string `json:"childTitle,omitempty"`
	ArgsLength     int    `json:"argsLength"`
	ResultLength   int    `json:"resultLength"`
	PreviewLength  int    `json:"previewLength"`
}

type sessionFileRev struct {
	Path           string `json:"path"`
	Source         string `json:"source,omitempty"`
	Binding        string `json:"binding,omitempty"`
	TargetPath     string `json:"targetPath,omitempty"`
	BaseHash       string `json:"baseHash"`
	ContentLength  int    `json:"contentLength"`
	BeforeLength   int    `json:"beforeLength"`
	Applied        bool   `json:"applied,omitempty"`
	HistoryPending bool   `json:"historyPending,omitempty"`
	NoSymlinks     bool   `json:"noSymlinks,omitempty"`
}

type sessionRunProjection struct {
	ID                    string                        `json:"id"`
	Mode                  string                        `json:"mode"`
	Status                string                        `json:"status"`
	Created               string                        `json:"created"`
	Model                 string                        `json:"model,omitempty"`
	Profile               string                        `json:"profile,omitempty"`
	Error                 string                        `json:"error,omitempty"`
	Applied               bool                          `json:"applied"`
	CanResume             bool                          `json:"canResume,omitempty"`
	PauseRequested        bool                          `json:"pauseRequested,omitempty"`
	StopRequested         bool                          `json:"stopRequested,omitempty"`
	ApprovalState         string                        `json:"approvalState,omitempty"`
	ApprovalDeadline      string                        `json:"approvalDeadline,omitempty"`
	ApprovalWaitMs        int64                         `json:"approvalWaitMs,omitempty"`
	PendingSince          int64                         `json:"pendingSince,omitempty"`
	PendingQuestion       string                        `json:"pendingQuestion,omitempty"`
	ApprovalReviews       []ApprovalReview              `json:"approvalReviews,omitempty"`
	UndoneAt              string                        `json:"undoneAt,omitempty"`
	FileAppliedFrom       string                        `json:"fileAppliedFrom,omitempty"`
	FileApplyFollowupID   string                        `json:"fileApplyFollowupId,omitempty"`
	FileAuditRevision     int                           `json:"fileAuditRevision,omitempty"`
	OutputLimitRecovery   string                        `json:"outputLimitRecovery,omitempty"`
	OutputLimitModel      string                        `json:"outputLimitModel,omitempty"`
	OutputLimitProvider   string                        `json:"outputLimitProvider,omitempty"`
	ExecutionSequence     uint64                        `json:"executionSequence,omitempty"`
	ContentRevision       string                        `json:"contentRevision"`
	Usage                 TokenUsage                    `json:"usage"`
	Attachments           []Attachment                  `json:"attachments,omitempty"`
	Steps                 []sessionStepRev              `json:"steps"`
	Files                 []sessionFileRev              `json:"files"`
	ToolUses              []sessionToolRev              `json:"toolUses,omitempty"`
	CommandLengths        []int                         `json:"commandLengths,omitempty"`
	QueueLengths          []int                         `json:"queueLengths,omitempty"`
	Steers                []SteerMsg                    `json:"steers,omitempty"`
	PluginPlans           []*PluginExecutionPlan        `json:"pluginPlans,omitempty"`
	ModelRoutes           []ModelRouteDecision          `json:"modelRoutes,omitempty"`
	Environments          *ExecutionEnvironmentProgress `json:"environments,omitempty"`
	Parallelism           int                           `json:"parallelism,omitempty"`
	Parallel              *ParallelProgress             `json:"parallel,omitempty"`
	PW                    *pwExecution                  `json:"pw,omitempty"`
	Delivery              *TaskDelivery                 `json:"delivery,omitempty"`
	Strategy              string                        `json:"strategy,omitempty"`
	AutoReview            bool                          `json:"autoReview,omitempty"`
	AssistantManaged      bool                          `json:"assistantManaged,omitempty"`
	FileAudit             *groupedFileAudit             `json:"fileAudit,omitempty"`
	TurnFileSnapshotCount int                           `json:"turnFileSnapshotCount,omitempty"`
}

func syncDigest(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		// All projection fields are JSON-safe. Keep a deterministic fallback if a
		// future field introduces an unsupported value rather than skipping sync.
		return "projection-error"
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

func writeRevisionContent(digest stdhash.Hash, value string) {
	var size [8]byte
	binary.LittleEndian.PutUint64(size[:], uint64(len(value)))
	_, _ = digest.Write(size[:])
	_, _ = io.WriteString(digest, value)
}

// sessionRunContentRevision hashes only the large mutable payloads, without
// converting them to interface trees or JSON. Length-prefixing prevents field
// boundary ambiguity and detects same-length edits as well as appended tokens.
func sessionRunContentRevision(run *Task) string {
	digest := sha256.New()
	writeRevisionContent(digest, run.Prompt)
	for _, step := range run.Steps {
		writeRevisionContent(digest, step.Content)
		writeRevisionContent(digest, step.Reasoning)
		for _, segment := range step.OutputSegments {
			writeRevisionContent(digest, segment.Content)
		}
	}
	for _, file := range run.Files {
		writeRevisionContent(digest, file.Content)
		writeRevisionContent(digest, file.Before)
	}
	for _, tool := range run.ToolUses {
		writeRevisionContent(digest, tool.Args)
		writeRevisionContent(digest, tool.Result)
		writeRevisionContent(digest, tool.Preview)
	}
	for _, command := range run.Commands {
		writeRevisionContent(digest, command)
	}
	for _, queued := range run.Queue {
		writeRevisionContent(digest, queued)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func sessionRunRevision(run *Task) string {
	if run == nil {
		return "nil"
	}
	projection := sessionRunProjection{
		ID: run.ID, Mode: run.Mode, Status: run.Status, Created: run.Created,
		Model: run.Model, Profile: run.Profile, Error: run.Error, Applied: run.Applied,
		CanResume: run.CanResume, PauseRequested: run.PauseRequested, StopRequested: run.StopRequested,
		ApprovalState: run.ApprovalState, ApprovalDeadline: run.ApprovalDeadline,
		ApprovalWaitMs: run.ApprovalWaitMs, PendingSince: run.PendingSince,
		PendingQuestion: string(run.PendingQuestion), ApprovalReviews: run.ApprovalReviews,
		UndoneAt: run.UndoneAt, FileAppliedFrom: run.FileAppliedFrom,
		FileApplyFollowupID: run.FileApplyFollowupID, OutputLimitRecovery: run.OutputLimitRecovery,
		OutputLimitModel: run.OutputLimitModel, OutputLimitProvider: run.OutputLimitProvider,
		ExecutionSequence: run.ExecutionSequence, ContentRevision: sessionRunContentRevision(run),
		Usage: run.Usage, Attachments: run.Attachments, Steers: run.Steers,
		PluginPlans: run.PluginPlans, ModelRoutes: run.ModelRoutes, Environments: run.Environments,
		Parallelism: run.Parallelism, Parallel: run.Parallel, PW: run.PW, Delivery: run.Delivery,
		Strategy: run.Strategy, AutoReview: run.AutoReview, AssistantManaged: run.AssistantManaged,
		FileAudit: run.FileAudit, TurnFileSnapshotCount: len(run.TurnFileSnapshots),
	}
	if run.FileAudit != nil {
		projection.FileAuditRevision = run.FileAudit.Revision
	}
	projection.Steps = make([]sessionStepRev, 0, len(run.Steps))
	for _, step := range run.Steps {
		item := sessionStepRev{
			Name: step.Name, Status: step.Status, ContentLength: len(step.Content),
			ReasoningLen:   len(step.Reasoning),
			OutputSegments: make([]sessionOutputRev, 0, len(step.OutputSegments)),
		}
		for _, segment := range step.OutputSegments {
			item.OutputSegments = append(item.OutputSegments, sessionOutputRev{
				ID: segment.ID, Round: segment.Round, At: segment.At, ContentLength: len(segment.Content),
			})
		}
		projection.Steps = append(projection.Steps, item)
	}
	projection.Files = make([]sessionFileRev, 0, len(run.Files))
	for _, file := range run.Files {
		projection.Files = append(projection.Files, sessionFileRev{
			Path: file.Path, Source: file.Source, Binding: file.Binding, TargetPath: file.TargetPath,
			BaseHash: file.BaseHash, ContentLength: len(file.Content), BeforeLength: len(file.Before),
			Applied: file.Applied, HistoryPending: file.HistoryPending, NoSymlinks: file.NoSymlinks,
		})
	}
	projection.ToolUses = make([]sessionToolRev, 0, len(run.ToolUses))
	for _, tool := range run.ToolUses {
		projection.ToolUses = append(projection.ToolUses, sessionToolRev{
			Tool: tool.Tool, CallID: tool.CallID, CompletedAt: tool.CompletedAt, Who: tool.Who,
			ChildSessionID: tool.ChildSessionID, ChildNumber: tool.ChildNumber, ChildTitle: tool.ChildTitle,
			ArgsLength: len(tool.Args), ResultLength: len(tool.Result), PreviewLength: len(tool.Preview),
		})
	}
	projection.CommandLengths = make([]int, 0, len(run.Commands))
	for _, command := range run.Commands {
		projection.CommandLengths = append(projection.CommandLengths, len(command))
	}
	projection.QueueLengths = make([]int, 0, len(run.Queue))
	for _, queued := range run.Queue {
		projection.QueueLengths = append(projection.QueueLengths, len(queued))
	}
	return syncDigest(projection)
}

func sessionMessageRevision(message Message) string {
	return syncDigest(message)
}

// decorateSessionSync adds revisions for the current history window. The
// overall revision also covers non-run session metadata and assistant messages,
// so callers can safely fall back to a full response when those change.
func decorateSessionSync(view *sessionHistoryView, source *Session) {
	if view == nil || source == nil {
		return
	}
	view.RunRevisions = make([]sessionRunRev, 0, len(view.Runs))
	for _, run := range view.Runs {
		if run == nil {
			continue
		}
		view.RunRevisions = append(view.RunRevisions, sessionRunRev{ID: run.ID, Revision: sessionRunRevision(run), IgnoreSnapshot: ignoreFileSnapshot(source, run)})
	}
	view.MessageRevisions = make([]string, 0, len(view.Messages))
	for _, message := range view.Messages {
		view.MessageRevisions = append(view.MessageRevisions, sessionMessageRevision(message))
	}
	metadata := *source
	metadata.Runs = nil
	metadata.Messages = nil
	metadata.historyDeferred = false
	view.SyncRevision = syncDigest(struct {
		Metadata         *Session        `json:"metadata"`
		RunRevisions     []sessionRunRev `json:"runRevisions"`
		MessageRevisions []string        `json:"messageRevisions"`
		RunsTotal        int             `json:"runsTotal"`
		RunningRuns      int             `json:"runningRuns"`
		MessagesTotal    int             `json:"messagesTotal"`
		HasOlder         bool            `json:"hasOlder"`
		SessionUsage     TokenUsage      `json:"sessionUsage"`
	}{
		Metadata: &metadata, RunRevisions: view.RunRevisions, MessageRevisions: view.MessageRevisions,
		RunsTotal: view.RunsTotal, RunningRuns: view.RunningRuns, MessagesTotal: view.MessagesTotal,
		HasOlder: view.HasOlder, SessionUsage: view.SessionUsage,
	})
}

func makeSessionSyncManifest(view *sessionHistoryView) {
	if view == nil {
		return
	}
	copy := *view.Session
	copy.Runs = nil
	copy.Messages = nil
	view.Session = &copy
	view.SyncView = true
}

func filterSessionHistoryRuns(view *sessionHistoryView, rawIDs string) {
	if view == nil {
		return
	}
	wanted := map[string]bool{}
	for _, id := range strings.Split(rawIDs, ",") {
		if id = strings.TrimSpace(id); id != "" {
			wanted[id] = true
		}
	}
	runs := make([]*Task, 0, len(wanted))
	for _, run := range view.Runs {
		if run != nil && wanted[run.ID] {
			runs = append(runs, run)
		}
	}
	copy := *view.Session
	copy.Runs = runs
	view.Session = &copy
	view.PartialRuns = true
}
