package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type RunDriver struct{ app *App }

func (a *App) runDriver() *RunDriver { return &RunDriver{app: a} }

// ServeHTTPStart and Start share the exact same task entry point. The CLI does
// not implement a second model/tool loop.
func (d *RunDriver) ServeHTTPStart(w http.ResponseWriter, r *http.Request) {
	d.app.startTask(w, r)
}

type HeadlessStartOptions struct {
	Prompt       string
	SessionID    string
	AllowedTools []string
	MaxTurns     int
	MaxTokens    int
	TimeoutSec   int
	Network      bool
	OutputSchema json.RawMessage
}

type HeadlessEvent struct {
	SchemaVersion int             `json:"schemaVersion,omitempty"`
	Seq           uint64          `json:"seq,omitempty"`
	ItemEvent     string          `json:"itemEvent,omitempty"`
	Item          *CoreItem       `json:"item,omitempty"`
	Type          string          `json:"type"`
	SessionID     string          `json:"sessionId"`
	RunID         string          `json:"runId"`
	Status        string          `json:"status,omitempty"`
	Text          string          `json:"text,omitempty"`
	Tool          *ToolUse        `json:"tool,omitempty"`
	File          *Change         `json:"file,omitempty"`
	Result        *HeadlessResult `json:"result,omitempty"`
	Error         string          `json:"error,omitempty"`
}

type HeadlessResult struct {
	SessionID string     `json:"sessionId"`
	RunID     string     `json:"runId"`
	Status    string     `json:"status"`
	Result    string     `json:"result"`
	Usage     TokenUsage `json:"usage"`
	ToolUses  []ToolUse  `json:"toolUses"`
	Files     []Change   `json:"files"`
	Error     string     `json:"error,omitempty"`
}

func (d *RunDriver) newSession(ctx context.Context, title string) (string, error) {
	body, _ := json.Marshal(map[string]string{"title": title})
	r := httptest.NewRequest(http.MethodPost, "/api/sessions", bytes.NewReader(body)).WithContext(ctx)
	w := httptest.NewRecorder()
	d.app.createSession(w, r)
	if w.Code != http.StatusCreated {
		return "", fmt.Errorf("创建会话失败：%s", strings.TrimSpace(w.Body.String()))
	}
	var session Session
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		return "", err
	}
	return session.ID, nil
}

func (d *RunDriver) ForkSession(sessionID string) (string, error) {
	d.app.mu.Lock()
	defer d.app.mu.Unlock()
	source := d.app.sessionLocked(sessionID)
	if source == nil {
		return "", errors.New("要 fork 的会话不存在")
	}
	for _, run := range source.Runs {
		if run.Status == "running" || run.Status == "awaiting_clarification" || run.Status == "awaiting_approval" {
			return "", errors.New("运行中或等待处理的会话不能 fork")
		}
	}
	raw, err := json.Marshal(source)
	if err != nil {
		return "", err
	}
	var clone Session
	if err := json.Unmarshal(raw, &clone); err != nil {
		return "", err
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	clone.ID, clone.Created, clone.Updated = newID(), now, now
	clone.Title = source.Title + " (fork)"
	clone.TitleSource = "manual"
	clone.PendingPrompt, clone.MCPDraftWorkspace = "", ""
	d.app.assignSessionNumber(&clone)
	if err := d.app.save(&clone); err != nil {
		return "", err
	}
	d.app.sessions[clone.ID] = &clone
	d.app.broadcastSessionsChanged(clone.ID)
	return clone.ID, nil
}

func (d *RunDriver) Start(ctx context.Context, options HeadlessStartOptions) (HeadlessResult, error) {
	sessionID := options.SessionID
	if sessionID == "" {
		var err error
		sessionID, err = d.newSession(ctx, options.Prompt)
		if err != nil {
			return HeadlessResult{}, err
		}
	}
	payload := map[string]any{"prompt": options.Prompt, "mode": "chat", "parallelism": 1, "allowedTools": options.AllowedTools, "maxTurns": options.MaxTurns, "maxTokens": options.MaxTokens, "timeoutSec": options.TimeoutSec, "networkAccess": map[bool]string{true: "enabled", false: "disabled"}[options.Network]}
	if len(options.OutputSchema) > 0 {
		payload["outputSchema"] = options.OutputSchema
	}
	body, _ := json.Marshal(payload)
	r := httptest.NewRequest(http.MethodPost, "/api/sessions/"+sessionID+"/runs", bytes.NewReader(body)).WithContext(ctx)
	r.SetPathValue("id", sessionID)
	w := httptest.NewRecorder()
	d.app.startTask(w, r)
	if w.Code != http.StatusAccepted {
		return HeadlessResult{}, fmt.Errorf("启动任务失败：%s", strings.TrimSpace(w.Body.String()))
	}
	var task Task
	if err := json.Unmarshal(w.Body.Bytes(), &task); err != nil {
		return HeadlessResult{}, err
	}
	return HeadlessResult{SessionID: sessionID, RunID: task.ID, Status: task.Status}, nil
}

func headlessTerminal(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "stopped", "interrupted", "awaiting_approval", "awaiting_clarification", "paused":
		return true
	default:
		return false
	}
}

func (d *RunDriver) snapshot(sessionID, runID string) (HeadlessResult, error) {
	d.app.mu.Lock()
	defer d.app.mu.Unlock()
	s := d.app.sessionLocked(sessionID)
	if s == nil {
		return HeadlessResult{}, errors.New("会话不存在")
	}
	var task *Task
	for _, candidate := range s.Runs {
		if candidate.ID == runID {
			task = candidate
			break
		}
	}
	if task == nil {
		return HeadlessResult{}, errors.New("任务不存在")
	}
	result := HeadlessResult{SessionID: sessionID, RunID: runID, Status: task.Status, Usage: task.Usage, Error: task.Error, ToolUses: append([]ToolUse(nil), task.ToolUses...), Files: append([]Change(nil), task.Files...)}
	for i := len(task.Steps) - 1; i >= 0; i-- {
		if task.Steps[i].Name == "chat" && task.Steps[i].Content != "" {
			result.Result = task.Steps[i].Content
			break
		}
	}
	if result.Result == "" {
		for i := len(s.Messages) - 1; i >= 0; i-- {
			message := s.Messages[i]
			if message.Role == "assistant" && message.SourceRunID == runID {
				result.Result = message.Content
				break
			}
		}
	}
	return result, nil
}

func headlessEventFromStream(sessionID string, ev streamEvent) (HeadlessEvent, bool) {
	out := HeadlessEvent{SchemaVersion: ev.SchemaVersion, Seq: ev.Seq, ItemEvent: ev.ItemEvent, Item: ev.Item, SessionID: sessionID, RunID: ev.RunID, Status: ev.Status, Text: ev.Text, Error: ev.Error}
	switch ev.Event {
	case "intent":
		out.Type = "tool_started"
		out.Tool = &ToolUse{Tool: ev.Tool, Args: ev.Args, CallID: ev.CallID}
	case "tool":
		out.Type = "tool_result"
		out.Tool = &ToolUse{Tool: ev.Tool, CallID: ev.CallID, Preview: ev.Preview, Result: ev.Preview}
	case "delta", "reasoning":
		out.Type = "message_delta"
	case "note":
		out.Type = "note"
	case "clarification":
		out.Type = "approval_requested"
		out.Text = ev.Question
	case "status":
		out.Type = "run_status"
	case "done":
		// RunCLI emits the single terminal run_completed after attaching the
		// authoritative snapshot result; the stream done remains a transport hint.
		return HeadlessEvent{}, false
	case "step":
		out.Type = "step"
		out.Text = ev.Step
	default:
		return HeadlessEvent{}, false
	}
	return out, true
}

func (d *RunDriver) Wait(ctx context.Context, sessionID, runID string, emit func(HeadlessEvent) error) (HeadlessResult, error) {
	ch, unsubscribe := d.app.subscribeStream(runID)
	defer unsubscribe()
	lastSeq := uint64(0)
	emittedTools := map[string]bool{}
	emittedFiles := 0

	emitEvent := func(event HeadlessEvent) error {
		if emit == nil {
			return nil
		}
		return emit(event)
	}
	finish := func() (HeadlessResult, error) {
		result, err := d.snapshot(sessionID, runID)
		if err != nil {
			return HeadlessResult{}, err
		}
		for index := range result.ToolUses {
			tool := result.ToolUses[index]
			key := tool.CallID
			if key == "" {
				key = fmt.Sprintf("index-%d", index)
			}
			if emittedTools[key] {
				continue
			}
			emittedTools[key] = true
			if err := emitEvent(HeadlessEvent{SchemaVersion: CoreEventSchemaVersion, Type: "tool_result", SessionID: sessionID, RunID: runID, Status: result.Status, Tool: &tool}); err != nil {
				return HeadlessResult{}, err
			}
		}
		for emittedFiles < len(result.Files) {
			file := result.Files[emittedFiles]
			emittedFiles++
			if err := emitEvent(HeadlessEvent{SchemaVersion: CoreEventSchemaVersion, Type: "file_proposal", SessionID: sessionID, RunID: runID, Status: result.Status, File: &file}); err != nil {
				return HeadlessResult{}, err
			}
		}
		return result, nil
	}
	handle := func(ev streamEvent) (bool, error) {
		if ev.Seq > 0 && ev.Seq <= lastSeq {
			return false, nil
		}
		if ev.Seq > lastSeq {
			lastSeq = ev.Seq
		}
		out, ok := headlessEventFromStream(sessionID, ev)
		if ok {
			if ev.Event == "tool" && out.Tool != nil {
				key := out.Tool.CallID
				if key != "" {
					emittedTools[key] = true
				}
			}
			if err := emitEvent(out); err != nil {
				return false, err
			}
		}
		if ev.Event == "done" || ev.Event == "clarification" || (ev.Event == "status" && headlessTerminal(ev.Status)) {
			return true, nil
		}
		return false, nil
	}

	replay, _, _, err := d.app.coreEvents.replay(runID, 0, coreEventReplayLimit)
	if err != nil {
		return HeadlessResult{}, err
	}
	for _, ev := range replay {
		terminal, err := handle(ev)
		if err != nil {
			return HeadlessResult{}, err
		}
		if terminal {
			return finish()
		}
	}
	initial, err := d.snapshot(sessionID, runID)
	if err != nil {
		return HeadlessResult{}, err
	}
	if headlessTerminal(initial.Status) {
		return finish()
	}
	for {
		select {
		case <-ctx.Done():
			d.app.mu.Lock()
			if cancel := d.app.cancels[runID]; cancel != nil {
				cancel()
			}
			d.app.mu.Unlock()
			return HeadlessResult{}, ctx.Err()
		case ev, open := <-ch:
			if !open {
				return finish()
			}
			terminal, err := handle(ev)
			if err != nil {
				return HeadlessResult{}, err
			}
			if terminal {
				return finish()
			}
		}
	}
}

type headlessCLIConfig struct {
	format, resume, fork, allowed, schema, schemaFile string
	workspace, reference, data, prompt                string
	maxTurns, maxTokens, timeout                      int
	network                                           bool
}

func parseHeadlessCLI(args []string, stderr io.Writer) (headlessCLIConfig, error) {
	var config headlessCLIConfig
	flags := flag.NewFlagSet("aide run", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.StringVar(&config.format, "output-format", "print", "print, json 或 stream-json")
	flags.StringVar(&config.format, "format", "print", "output-format 的别名")
	flags.StringVar(&config.resume, "resume", "", "继续指定会话 ID")
	flags.StringVar(&config.fork, "fork-session", "", "复制指定会话 ID 后运行")
	flags.StringVar(&config.allowed, "allowedTools", "", "逗号分隔的工具白名单")
	flags.StringVar(&config.allowed, "allowed-tools", "", "allowedTools 的别名")
	flags.IntVar(&config.maxTurns, "max-turns", 0, "最大模型/工具轮次")
	flags.IntVar(&config.maxTokens, "max-tokens", 0, "本任务累计 token 预算")
	flags.IntVar(&config.timeout, "timeout", 0, "任务秒级时间预算")
	flags.BoolVar(&config.network, "network", false, "允许受限 Shell 创建网络连接；默认禁网")
	flags.StringVar(&config.schema, "output-schema", "", "JSON Schema 字符串或 @文件")
	flags.StringVar(&config.schemaFile, "output-schema-file", "", "JSON Schema 文件")
	flags.StringVar(&config.workspace, "workspace", env("AIDE_WORKSPACE", "."), "工作区")
	flags.StringVar(&config.reference, "context", env("AIDE_CONTEXT", "context"), "引用目录")
	flags.StringVar(&config.data, "data", env("AIDE_DATA", ".data"), "Aide 数据目录")
	if err := flags.Parse(args); err != nil {
		return config, err
	}
	if flags.NArg() > 1 || config.resume != "" && config.fork != "" || config.schema != "" && config.schemaFile != "" {
		return config, errors.New("prompt 最多一个；resume 与 fork-session 互斥；output-schema 与 output-schema-file 互斥")
	}
	if flags.NArg() == 1 {
		config.prompt = flags.Arg(0)
	}
	if config.format != "print" && config.format != "json" && config.format != "stream-json" {
		return config, errors.New("output-format 只支持 print、json、stream-json")
	}
	return config, nil
}

func readHeadlessSchema(config headlessCLIConfig, stdin io.Reader) (json.RawMessage, error) {
	value := config.schema
	if config.schemaFile != "" {
		value = "@" + config.schemaFile
	}
	if value == "" {
		return nil, nil
	}
	if strings.HasPrefix(value, "@") {
		body, err := os.ReadFile(filepath.Clean(strings.TrimPrefix(value, "@")))
		if err != nil {
			return nil, err
		}
		return body, nil
	}
	if value == "-" {
		return io.ReadAll(io.LimitReader(stdin, 64<<10+1))
	}
	return json.RawMessage(value), nil
}

func RunCLI(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	config, err := parseHeadlessCLI(args, stderr)
	if err != nil {
		return 2
	}
	if config.prompt == "-" {
		body, err := io.ReadAll(io.LimitReader(stdin, 20001))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		config.prompt = string(body)
	}
	if strings.TrimSpace(config.prompt) == "" {
		if config.resume != "" {
			config.prompt = "继续上次任务。"
		} else {
			fmt.Fprintln(stderr, "用法: aide run [flags] <prompt|->")
			return 2
		}
	}
	schema, err := readHeadlessSchema(config, stdin)
	if err == nil && len(schema) > 0 {
		err = validateStructuredOutputSchema(schema)
	}
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	app, err := New(config.workspace, config.reference, config.data)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	driver := app.runDriver()
	sessionID := config.resume
	if config.fork != "" {
		sessionID, err = driver.ForkSession(config.fork)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	allowed := []string{}
	for _, name := range strings.Split(config.allowed, ",") {
		if name = strings.TrimSpace(name); name != "" {
			allowed = append(allowed, name)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	started, err := driver.Start(ctx, HeadlessStartOptions{Prompt: config.prompt, SessionID: sessionID, AllowedTools: allowed, MaxTurns: config.maxTurns, MaxTokens: config.maxTokens, TimeoutSec: config.timeout, Network: config.network, OutputSchema: schema})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetEscapeHTML(false)
	emit := func(event HeadlessEvent) error {
		if config.format == "stream-json" {
			return encoder.Encode(event)
		}
		return nil
	}
	_ = emit(HeadlessEvent{SchemaVersion: CoreEventSchemaVersion, ItemEvent: "item.started", Item: &CoreItem{ID: "run", Type: "run", Status: "started"}, Type: "run_started", SessionID: started.SessionID, RunID: started.RunID, Status: started.Status})
	result, err := driver.Wait(ctx, started.SessionID, started.RunID, emit)
	if err != nil {
		_ = emit(HeadlessEvent{SchemaVersion: CoreEventSchemaVersion, ItemEvent: "item.completed", Item: &CoreItem{ID: "run", Type: "run", Status: "failed"}, Type: "error", SessionID: started.SessionID, RunID: started.RunID, Error: err.Error()})
		fmt.Fprintln(stderr, err)
		return 1
	}
	if len(schema) > 0 && result.Status == "completed" {
		if schemaErr := validateStructuredOutput(schema, result.Result); schemaErr != nil {
			result.Status, result.Error = "failed", "outputSchema 校验失败："+schemaErr.Error()
		}
	}
	switch config.format {
	case "print":
		fmt.Fprintln(stdout, result.Result)
	case "json":
		_ = encoder.Encode(result)
	case "stream-json":
		_ = emit(HeadlessEvent{SchemaVersion: CoreEventSchemaVersion, ItemEvent: "item.completed", Item: &CoreItem{ID: "run", Type: "run", Status: result.Status}, Type: "run_completed", SessionID: result.SessionID, RunID: result.RunID, Status: result.Status, Result: &result})
	}
	if result.Error != "" && config.format == "print" {
		fmt.Fprintln(stderr, result.Error)
	}
	if result.Status != "completed" {
		return 1
	}
	return 0
}
