package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"aide/internal/shellcmd"
)

const maxBenchEditFile = 4 << 20

type benchExactEdit struct {
	oldText, replacement string
}

// An edit is scoped to text the primary agent actually read, not simply a
// guessed string and a version copied from some other range of the file.
func (a *App) previewBenchEdit(ctx context.Context, t *Task, b terminalBenchBridge, p, id string, edit benchExactEdit) (benchFileSnapshot, error) {
	var s benchFileSnapshot
	if terminalBenchReadOnlyPath(p) {
		return s, errors.New("Harbor /shared 仅供读取")
	}
	old := edit.oldText
	a.mu.Lock()
	version := t.benchVersions[p]
	history := append([]ToolUse(nil), t.ToolUses...)
	a.mu.Unlock()
	// The short reference is resolved only against this path's current read
	// version. The full snapshot and exact read proof are still revalidated.
	if strings.HasPrefix(version, "range:") && len(id) == 12 {
		full := approvalFingerprint(version)
		if id == full[:12] {
			id = full
		}
	}
	if old == "" || old == edit.replacement || len(old) > maxBenchRangeBytes || !utf8.ValidString(old) || strings.IndexByte(old, 0) >= 0 || !validOutputLimitHash(id) {
		if strings.HasPrefix(version, "range:") && !validOutputLimitHash(id) {
			return s, fmt.Errorf("局部编辑须提供同一 read_file 分段的 snapshotID 和非空、唯一的 oldText（不超过 12 KiB）。当前分段可使用短 snapshotID=%s；content 为不同的替换文本", approvalFingerprint(version)[:12])
		}
		return s, errors.New("局部编辑须同时提供 read_file 分段的 snapshotID 和非空、唯一的 oldText（不超过 12 KiB），content 为不同的替换文本")
	}
	if !strings.HasPrefix(version, "range:") || approvalFingerprint(version) != id {
		return s, errors.New("局部编辑版本不匹配，请先 read_file 读取目标分段并复制其 snapshotID")
	}
	var proof ToolUse
	for i := len(history) - 1; i >= 0; i-- {
		use := history[i]
		if use.Tool != "read_file" || use.Who == "sub" {
			continue
		}
		meta := terminalBenchRangeMetadata(use.Result, p)
		if meta["snapshotID"] != id {
			continue
		}
		_, chunk, _ := strings.Cut(use.Result, "\n")
		if strings.Contains(chunk, old) && approvalFingerprint(chunk) == meta["rangeSHA256"] {
			proof = use
			break
		}
	}
	if proof.Tool == "" || !a.revalidateTerminalBenchSnapshot(ctx, t, b, proof, false) {
		return s, errors.New("未核实当前版本中的 oldText，请用 read_file 在同一分段读取完整锚点")
	}
	req := map[string]any{"op": "preview_edit", "path": p, "version": version, "oldText": old, "content": edit.replacement}
	if err := a.exchangeBench(ctx, t, b, req, terminalBenchFileReadTimeout, &s); err != nil {
		return s, err
	}
	if s.Error != "" {
		return s, fmt.Errorf("Harbor 局部编辑未写入。%s", s.Error)
	}
	at := strings.Index(s.Content, old)
	if s.Version != version || !s.Exists || !s.Regular || s.LinkCount != 1 || s.RangeKind != "" ||
		(s.PathGuard != "openat2-no-xdev" && s.PathGuard != "mount-id" && s.PathGuard != "device-id") ||
		!validOutputLimitHash(s.FileHash) || !validOutputLimitHash(s.EditedHash) || s.EditedHash == s.FileHash ||
		s.Hash != approvalFingerprint(s.Content) || strings.IndexByte(s.Content, 0) >= 0 || at < 0 || strings.Contains(s.Content[at+1:], old) ||
		len(s.Content) > len(old)+1028 || s.FileSize > maxBenchEditFile || s.ExcerptStart < 0 || s.ExcerptStart > s.FileSize-int64(len(s.Content)) ||
		s.FileSize+int64(len(edit.replacement)-len(old)) > maxBenchEditFile {
		return s, errors.New("Harbor 局部编辑版本、文件类型或预览内容不匹配，未写入")
	}
	return s, nil
}

func (a *App) applyBenchEdit(ctx context.Context, t *Task, b terminalBenchBridge, p string, before benchFileSnapshot, edit benchExactEdit) (benchFileSnapshot, error) {
	var after benchFileSnapshot
	if terminalBenchReadOnlyPath(p) {
		return after, errors.New("Harbor /shared 仅供读取")
	}
	req := map[string]any{"op": "write", "path": p, "version": before.Version, "oldText": edit.oldText, "content": edit.replacement, "expectedHash": before.EditedHash}
	if err := a.exchangeBench(ctx, t, b, req, 45, &after); err != nil {
		return after, err
	}
	if after.Error != "" {
		return after, fmt.Errorf("Harbor 局部编辑未确认成功，请核对文件状态。%s", after.Error)
	}
	if !after.Exists || !after.Regular || after.LinkCount != 1 || after.PathGuard != before.PathGuard ||
		after.Version == "" || after.Version == "missing" || after.Version == before.Version || after.Content != "" ||
		after.Hash != before.EditedHash || after.FileSize != before.FileSize+int64(len(edit.replacement)-len(edit.oldText)) {
		return after, errors.New("Harbor 局部编辑回读摘要或大小不匹配，不能确认写入，请先重新检查目标")
	}
	return after, nil
}

// Inline source can refer to an earlier edit by module name. Restrict
// revalidation to a single direct import with an existing edit receipt.
func terminalBenchEditedInlineModule(uses []ToolUse, source string) string {
	edited := map[string]string{}
	for i, n := len(uses)-1, 0; i >= 0 && n < terminalBenchReviewEvidenceMaxCandidates; i, n = i-1, n+1 {
		use := uses[i]
		if use.Tool != "write_file" || use.Who == "sub" {
			continue
		}
		var args struct{ Path, OldText, SnapshotID string }
		if json.Unmarshal([]byte(use.Args), &args) != nil || args.OldText == "" || args.SnapshotID == "" {
			continue
		}
		p, err := benchPath(args.Path)
		if err == nil && benchPathRoot(p) == "/app" && strings.HasSuffix(p, ".py") {
			edited[p] = ""
		}
	}
	if len(edited) == 0 {
		return ""
	}
	var entry string
	for p, depth := range terminalBenchPythonInlineEvidenceDepths(source, edited, nil) {
		if depth != 1 || entry != "" {
			return ""
		}
		entry = p
	}
	return entry
}

// An exact edit records only its replacement, but the verified receipt hashes
// the whole file. Read the explicit entry through the pending review's existing
// bridge. Enrich only the review copy, and only if the complete file still
// matches that receipt. The approval model must still decide on execution.
func (a *App) refreshTerminalBenchEditedEntry(ctx context.Context, task *Task, bridge terminalBenchBridge, snapshot *Task, command string) {
	if !snapshot.TerminalBenchBridgeRequired {
		return
	}
	entry, ok := terminalBenchPythonSourceEntry(command)
	if !ok {
		if source, inline := terminalBenchPythonInlineEvidenceSource(command); inline {
			entry = terminalBenchEditedInlineModule(snapshot.ToolUses, source)
			if entry == "" {
				return
			}
		} else {
			commands, joins, literal := shellcmd.LiteralCommands(command)
			if !literal || len(commands) != 1 || len(joins) != 0 {
				return
			}
			entry = coqReviewSource(commands[0])
			if entry == "" {
				return
			}
		}
	}
	for i := len(snapshot.ToolUses) - 1; i >= 0; i-- {
		use := &snapshot.ToolUses[i]
		if use.Tool != "read_file" && use.Tool != "write_file" {
			continue
		}
		var args struct{ Path, OldText, SnapshotID string }
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			return
		}
		p, err := benchPath(args.Path)
		if err != nil || p != entry {
			continue
		}
		if use.Tool == "read_file" {
			if strings.HasPrefix(use.Result, "Harbor file "+p+" SHA256 ") {
				return
			}
			continue
		}
		prefix := "Harbor file verified " + p + " SHA256 "
		if use.Who == "sub" || args.OldText == "" || args.SnapshotID == "" ||
			!strings.HasPrefix(use.Result, prefix) || !validOutputLimitHash(strings.TrimPrefix(use.Result, prefix)) {
			return
		}
		current, err := a.benchSnapshotForReview(ctx, task, bridge, p, "", "", nil, true)
		if err != nil || !current.Exists || !current.Regular || current.LinkCount != 1 || use.Result != prefix+current.Hash {
			return
		}
		// Use the existing complete-write evidence path, including its
		// range invalidation and bounded review budget.
		full, err := json.Marshal(map[string]string{"path": p, "content": current.Content})
		if err == nil {
			use.Args = string(full)
		}
		return
	}
}
