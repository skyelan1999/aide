package server

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	CoreEventSchemaVersion = 1
	coreEventReplayLimit   = 512
)

// CoreItem is the stable lifecycle envelope shared by SSE and headless clients.
// Legacy streamEvent fields remain on the wire during the v1 compatibility window.
type CoreItem struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Status  string `json:"status"`
	CallID  string `json:"callId,omitempty"`
	Tool    string `json:"tool,omitempty"`
	Step    string `json:"step,omitempty"`
	Round   int    `json:"round,omitempty"`
	Text    string `json:"text,omitempty"`
	Preview string `json:"preview,omitempty"`
	OK      bool   `json:"ok,omitempty"`
}

type coreEventStream struct {
	Events  []streamEvent `json:"events"`
	NextSeq uint64        `json:"nextSeq"`
	LastErr string        `json:"lastError,omitempty"`
}

type coreEventJournal struct {
	mu      sync.Mutex
	dir     string
	streams map[string]*coreEventStream
}

func newCoreEventJournal(data string) (*coreEventJournal, error) {
	dir := filepath.Join(data, "events")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("事件日志目录创建失败: %w", err)
	}
	return &coreEventJournal{dir: dir, streams: map[string]*coreEventStream{}}, nil
}

func (j *coreEventJournal) path(streamID string) string {
	digest := sha256.Sum256([]byte(streamID))
	return filepath.Join(j.dir, hex.EncodeToString(digest[:])+".jsonl")
}

func coreItemForEvent(ev streamEvent) *CoreItem {
	item := &CoreItem{ID: ev.CallID, CallID: ev.CallID, Tool: ev.Tool, Step: ev.Step, Round: ev.Round, Text: ev.Text, Preview: ev.Preview, OK: ev.OK}
	switch ev.Event {
	case "intent":
		item.Type, item.Status = "tool", "started"
	case "tool":
		item.Type, item.Status = "tool", "completed"
		if !ev.OK {
			item.Status = "failed"
		}
	case "delta", "segment":
		item.Type, item.Status = "message", "delta"
	case "reasoning":
		item.Type, item.Status = "reasoning", "delta"
	case "step":
		item.Type, item.Status = "step", ev.Status
	case "clarification":
		item.Type, item.Status = "approval", "pending"
	case "clarification-resolved":
		item.Type, item.Status = "approval", "completed"
	case "status", "done":
		item.Type, item.Status = "run", ev.Status
	default:
		item.Type, item.Status = ev.Event, "updated"
	}
	if item.ID == "" {
		switch item.Type {
		case "message", "reasoning":
			item.ID = fmt.Sprintf("%s-%d", item.Type, ev.Round)
		case "step":
			item.ID = ev.Step
		case "run":
			item.ID = "run"
		default:
			item.ID = ev.Event
		}
	}
	return item
}

func coreItemEvent(ev streamEvent) string {
	item := ev.Item
	if item == nil {
		item = coreItemForEvent(ev)
	}
	switch item.Status {
	case "started", "pending":
		return "item.started"
	case "delta":
		return "item.delta"
	case "completed", "failed":
		return "item.completed"
	default:
		return "item.updated"
	}
}

func enrichCoreEvent(streamID string, ev streamEvent, seq uint64) streamEvent {
	ev.SchemaVersion = CoreEventSchemaVersion
	ev.RunID = streamID
	ev.Seq = seq
	if ev.Item == nil {
		ev.Item = coreItemForEvent(ev)
	}
	if ev.ItemEvent == "" {
		ev.ItemEvent = coreItemEvent(ev)
	}
	return ev
}

func (j *coreEventJournal) loadLocked(streamID string) (*coreEventStream, error) {
	if stream := j.streams[streamID]; stream != nil {
		return stream, nil
	}
	stream := &coreEventStream{NextSeq: 1}
	j.streams[streamID] = stream
	file, err := os.Open(j.path(streamID))
	if errors.Is(err, os.ErrNotExist) {
		return stream, nil
	}
	if err != nil {
		return stream, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64<<10), 16<<20)
	for scanner.Scan() {
		var ev streamEvent
		if err := json.Unmarshal(scanner.Bytes(), &ev); err != nil {
			return stream, fmt.Errorf("事件日志记录无效: %w", err)
		}
		if ev.Seq >= stream.NextSeq {
			stream.NextSeq = ev.Seq + 1
		}
		stream.Events = append(stream.Events, ev)
	}
	if err := scanner.Err(); err != nil {
		return stream, err
	}
	if len(stream.Events) > coreEventReplayLimit {
		stream.Events = append([]streamEvent(nil), stream.Events[len(stream.Events)-coreEventReplayLimit:]...)
	}
	return stream, nil
}

func (j *coreEventJournal) append(streamID string, ev streamEvent) streamEvent {
	if j == nil {
		return enrichCoreEvent(streamID, ev, 0)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	stream, err := j.loadLocked(streamID)
	if err != nil {
		stream.LastErr = err.Error()
	}
	seq := stream.NextSeq
	if seq == 0 {
		seq = 1
	}
	ev = enrichCoreEvent(streamID, ev, seq)
	stream.NextSeq = seq + 1
	stream.Events = append(stream.Events, ev)
	if len(stream.Events) > coreEventReplayLimit {
		stream.Events = append([]streamEvent(nil), stream.Events[len(stream.Events)-coreEventReplayLimit:]...)
	}
	encoded, marshalErr := json.Marshal(ev)
	if marshalErr != nil {
		stream.LastErr = marshalErr.Error()
		return ev
	}
	file, openErr := os.OpenFile(j.path(streamID), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if openErr == nil {
		_, writeErr := file.Write(append(encoded, '\n'))
		closeErr := file.Close()
		if writeErr != nil {
			openErr = writeErr
		} else {
			openErr = closeErr
		}
	}
	if openErr != nil {
		stream.LastErr = openErr.Error()
	}
	return ev
}

func (j *coreEventJournal) replay(streamID string, afterSeq uint64, limit int) (events []streamEvent, nextSeq uint64, truncated bool, err error) {
	if j == nil {
		return nil, 0, false, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	stream, err := j.loadLocked(streamID)
	if err != nil {
		return nil, stream.NextSeq, false, err
	}
	if limit <= 0 {
		limit = 100
	}
	if limit > coreEventReplayLimit {
		limit = coreEventReplayLimit
	}
	if len(stream.Events) > 0 && afterSeq > 0 && afterSeq+1 < stream.Events[0].Seq {
		truncated = true
	}
	for _, ev := range stream.Events {
		if ev.Seq > afterSeq && len(events) < limit {
			events = append(events, ev)
		}
	}
	nextSeq = afterSeq
	if len(events) > 0 {
		nextSeq = events[len(events)-1].Seq
	} else if stream.NextSeq > 0 {
		nextSeq = stream.NextSeq - 1
	}
	return events, nextSeq, truncated, nil
}

func (a *App) coreSchemaAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/schema+json")
	_, _ = io.WriteString(w, CoreEventSchemaJSON)
}

func (a *App) coreEventsAPI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	streamID := strings.TrimSpace(r.URL.Query().Get("runId"))
	if streamID == "" {
		fail(w, http.StatusBadRequest, errors.New("runId 不能为空"))
		return
	}
	afterSeq, _ := strconv.ParseUint(r.URL.Query().Get("afterSeq"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, nextSeq, truncated, err := a.coreEvents.replay(streamID, afterSeq, limit)
	if err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	jsonOut(w, http.StatusOK, map[string]any{"schemaVersion": CoreEventSchemaVersion, "runId": streamID, "events": events, "nextSeq": nextSeq, "truncated": truncated})
}

const CoreEventSchemaJSON = `{
  "$schema":"https://json-schema.org/draft/2020-12/schema",
  "$id":"https://aide.local/schemas/core-event-v1.json",
  "title":"Aide Core Event",
  "type":"object",
  "required":["schemaVersion","runId","seq","event","itemEvent","item"],
  "properties":{
    "schemaVersion":{"const":1},
    "sessionId":{"type":"string"},
    "runId":{"type":"string"},
    "seq":{"type":"integer","minimum":1},
    "event":{"type":"string"},
    "itemEvent":{"enum":["item.started","item.delta","item.completed","item.updated"]},
    "item":{"type":"object","required":["id","type","status"],"properties":{"id":{"type":"string"},"type":{"type":"string"},"status":{"type":"string"},"callId":{"type":"string"},"tool":{"type":"string"},"step":{"type":"string"},"round":{"type":"integer"},"text":{"type":"string"},"preview":{"type":"string"},"ok":{"type":"boolean"}},"additionalProperties":false}
  },
  "additionalProperties":true
}`

const CoreEventTypeScript = `// Generated from Aide Core Event schema v1. Do not edit manually.
export const CORE_EVENT_SCHEMA_VERSION = 1 as const;
export type CoreItemEvent = "item.started" | "item.delta" | "item.completed" | "item.updated";
export interface CoreItem {
  id: string;
  type: string;
  status: string;
  callId?: string;
  tool?: string;
  step?: string;
  round?: number;
  text?: string;
  preview?: string;
  ok?: boolean;
}
export interface CoreEvent {
  schemaVersion: typeof CORE_EVENT_SCHEMA_VERSION;
  sessionId?: string;
  runId: string;
  seq: number;
  event: string;
  itemEvent: CoreItemEvent;
  item: CoreItem;
  [legacyField: string]: unknown;
}
`

func RunCoreSchemaCLI(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("aide core schema", flag.ContinueOnError)
	flags.SetOutput(stderr)
	format := flags.String("format", "json", "json or typescript")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	switch *format {
	case "json":
		_, _ = io.WriteString(stdout, CoreEventSchemaJSON+"\n")
	case "typescript", "ts":
		_, _ = io.WriteString(stdout, CoreEventTypeScript)
	default:
		_, _ = fmt.Fprintln(stderr, "unsupported schema format")
		return 2
	}
	return 0
}
