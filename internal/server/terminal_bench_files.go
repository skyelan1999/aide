package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const terminalBenchFileReadTimeout = 260

// A benchmark file never becomes a workspace Change pending application.
// Only the self-contained before/after image goes through the ordinary reviewer.
type benchFileSnapshot struct {
	Exists, Regular, WriteDenied  bool
	LinkCount                     uint64
	PathGuard                     string
	Version, Hash, Content, Error string
	FileSize                      int64
	FileHash, EditedHash          string
	ExcerptStart                  int64
	RangeKind                     string
	NextOffset, NextByteOffset    int64
	More                          bool
}

const maxBenchRangeBytes = 12 << 10
const maxBenchInspectableFile = 256 << 20
const terminalBenchSuppressedReadPrefix = "Harbor 文件重复读取已抑制：该精确路径和范围已有成功回执，本次无需重复读取（"
const terminalBenchSuppressedReadSeparator = "）。rangeSHA256 仅摘要当前片段，"

// A suppressed read reuses an existing receipt and performs no new read.
// Keep it distinct from failures so the dispatcher can report a no-op.
type terminalBenchReadSuppressedError struct {
	guidance string
}

func (e *terminalBenchReadSuppressedError) Error() string { return e.guidance }

func benchPath(name string) (string, error) {
	if !strings.HasPrefix(name, "/") {
		name = "/app/" + name
	}
	if len(name) > 1024 || name != path.Clean(name) || benchPathRoot(name) == "" ||
		safePath(name[1:]) != nil || strings.ContainsAny(name, "\\\x00\r\n") || strings.Contains(name, "/.") {
		return "", errors.New("Harbor 文件仅限 /app、/output、/workspace、/results 或只读 /shared 下的普通文件，禁止隐藏路径、链接和越界")
	}
	switch strings.ToLower(path.Base(name)) {
	case "id_rsa", "id_ed25519", "credentials", "credentials.json", "auth.json", "access-token", "authorized_keys", "shadow":
		return "", errors.New("禁止访问凭据")
	}
	if ext := strings.ToLower(path.Ext(name)); ext == ".pem" || ext == ".key" || ext == ".p12" {
		return "", errors.New("禁止访问密钥文件")
	}
	return name, nil
}

func benchPathRoot(name string) string {
	for _, root := range []string{"/app", "/output", "/workspace", "/results", "/shared"} {
		if strings.HasPrefix(name, root+"/") {
			return root
		}
	}
	return ""
}

// Harbor may declare an Agent Skills directory inside the trial. Only the
// exact SKILL.md files one level below that declared directory are readable.
// No other hidden path becomes available to the file tools.
func validBenchSkillsRoot(root string) bool {
	if root == "" {
		return true
	}
	if len(root) > 1024 || root != path.Clean(root) || benchPathRoot(root) == "" || terminalBenchReadOnlyPath(root) ||
		strings.ContainsAny(root, "\\\x00\r\n") || path.Base(root) != "skills" || path.Base(path.Dir(root)) != ".agents" {
		return false
	}
	parts := strings.Split(root, "/")[1:]
	for i, part := range parts {
		if part == "" || (strings.HasPrefix(part, ".") && !(part == ".agents" && i == len(parts)-2)) {
			return false
		}
	}
	return true
}

func benchSkillPath(name, root string) bool {
	if root == "" || !validBenchSkillsRoot(root) || len(name) > 1024 || name != path.Clean(name) ||
		strings.ContainsAny(name, "\\\x00\r\n") || path.Base(name) != "SKILL.md" || path.Dir(path.Dir(name)) != root {
		return false
	}
	child := path.Base(path.Dir(name))
	return child != "" && !strings.HasPrefix(child, ".")
}

// Shared inputs belong to the container image and can only be read.
func terminalBenchReadOnlyPath(p string) bool {
	return benchPathRoot(p) == "/shared"
}

func (a *App) benchSnapshot(ctx context.Context, t *Task, b terminalBenchBridge, p, version, content string, ranges map[string]any) (benchFileSnapshot, error) {
	return a.benchSnapshotForReview(ctx, t, b, p, version, content, ranges, false)
}

func (a *App) benchSnapshotForReview(ctx context.Context, t *Task, b terminalBenchBridge, p, version, content string, ranges map[string]any, reviewRead bool) (benchFileSnapshot, error) {
	if version != "" && terminalBenchReadOnlyPath(p) {
		return benchFileSnapshot{}, errors.New("Harbor /shared 仅供读取")
	}
	req := map[string]any{"op": "read", "path": p}
	if version != "" {
		req["op"], req["version"], req["content"] = "write", version, content
	} else {
		for k, v := range ranges {
			req[k] = v
		}
	}
	var s benchFileSnapshot
	timeout := terminalBenchFileReadTimeout
	if version != "" {
		timeout = 45 // A write has an uncertain outcome after a timeout and is never retried.
	}
	if err := a.exchangeBenchRequest(ctx, t, b, req, timeout, &s, reviewRead); err != nil {
		return s, err
	}
	if s.Error != "" {
		if strings.Contains(strings.ToLower(s.Error), "function not implemented") {
			if version == "" {
				return s, fmt.Errorf("Harbor 文件读取不可用：trial 内核未实现安全文件接口（openat2）；目标 %s 未修改。不要重复读取该路径，也不要用 shell/脚本绕过文件写入审核。可用 run_shell 进行只读检查；若任务必须编辑文件而 write_file 不可用，请停止并报告环境兼容问题", p)
			}
			return s, fmt.Errorf("Harbor 文件回读不可用：trial 内核未实现安全文件接口（openat2）；目标 %s 的写入状态未确认。先用 run_shell 只读核对目标状态；未确认前不要再次写入", p)
		}
		return s, fmt.Errorf("Harbor 文件操作未确认成功，请核对目标状态。%s", s.Error)
	}
	maxContent := 32 << 10
	wantRange := ""
	if _, ok := ranges["offset"]; ok {
		wantRange, maxContent = "lines", maxBenchRangeBytes
	}
	if _, ok := ranges["byteOffset"]; ok {
		wantRange, maxContent = "bytes", maxBenchRangeBytes
	}
	if s.Version == "" || len(s.Content) > maxContent || strings.ContainsRune(s.Content, 0) || (s.Exists && (s.Version == "missing" || s.Hash != approvalFingerprint(s.Content))) ||
		(!s.Exists && (s.Version != "missing" || s.Hash != "" || s.Content != "")) || (version != "" && (!s.Exists || s.Content != content)) {
		return s, errors.New("Harbor 文件版本或回读内容不匹配，不能确认写入")
	}
	if wantRange != "" && s.Exists {
		if s.RangeKind != wantRange || s.FileSize < 0 || s.FileSize > maxBenchInspectableFile {
			return s, errors.New("Harbor 分段读取元数据不匹配")
		}
		if wantRange == "lines" && s.NextOffset < 0 || wantRange == "bytes" && (s.NextByteOffset < 0 || s.NextByteOffset > s.FileSize) {
			return s, errors.New("Harbor 分段读取游标无效")
		}
	}
	return s, nil
}

// Re-read only a previously inspected file through the authenticated,
// symlink-safe trial bridge. Require identical content and, for ranges, the
// same whole-file version before reusing a historical snapshot for review.
func (a *App) revalidateTerminalBenchEvidence(ctx context.Context, t *Task, b terminalBenchBridge, use ToolUse) bool {
	return a.revalidateTerminalBenchSnapshot(ctx, t, b, use, true)
}

func (a *App) revalidateTerminalBenchSnapshot(ctx context.Context, t *Task, b terminalBenchBridge, use ToolUse, reviewRead bool) bool {
	if ctx.Err() != nil || (use.Tool != "read_file" && use.Tool != "write_file") {
		return false
	}
	var args map[string]any
	if json.Unmarshal([]byte(use.Args), &args) != nil {
		return false
	}
	name, _ := args["path"].(string)
	p, err := benchPath(name)
	if err != nil {
		return false
	}
	ranges := map[string]any{}
	if use.Tool == "read_file" {
		ranges, err = terminalBenchReadRanges("read_file", args)
		if err != nil {
			return false
		}
		// Oversized full reads automatically start at the first byte range.
		if len(ranges) == 0 && strings.HasPrefix(use.Result, "Harbor file "+p+" rangeSHA256=") {
			ranges = map[string]any{"byteOffset": int64(0), "byteLimit": int64(maxBenchRangeBytes)}
		}
		if ranges, err = terminalBenchServedReadRanges(use.Result, p, ranges); err != nil {
			return false
		}
	}
	s, err := a.benchSnapshotForReview(ctx, t, b, p, "", "", ranges, reviewRead)
	return err == nil && terminalBenchReviewSnapshotMatches(use, p, s)
}

func terminalBenchReviewSnapshotMatches(use ToolUse, p string, s benchFileSnapshot) bool {
	if !s.Exists {
		return false
	}
	if use.Tool == "write_file" {
		var args struct {
			Content string `json:"content"`
		}
		return json.Unmarshal([]byte(use.Args), &args) == nil &&
			use.Result == "Harbor file verified "+p+" SHA256 "+s.Hash && s.Content == args.Content
	}
	header, content, ok := strings.Cut(use.Result, "\n")
	if !ok {
		return false
	}
	if content != s.Content {
		// Older receipts could contain the exact system guidance appended for
		// a repeated read. Accept only that generated suffix after comparing
		// the live content. Arbitrary trailing text is never treated as a receipt.
		raw := header + "\n" + s.Content
		guidance, found := strings.CutPrefix(use.Result, raw+"\n\n")
		const prefix = "[系统提示] 相同 read_file 参数和结果已出现 "
		number, hasNumber := strings.CutPrefix(guidance, prefix)
		countText, _, hasEnd := strings.Cut(number, " ")
		count, err := strconv.Atoi(countText)
		if !found || !hasNumber || !hasEnd || err != nil || count < 3 ||
			guidance != repeatedToolResultGuidance("read_file", raw, count) {
			return false
		}
	}
	if s.RangeKind == "" {
		return header == "Harbor file "+p+" SHA256 "+s.Hash
	}
	return strings.HasPrefix(header, "Harbor file "+p+" rangeSHA256="+s.Hash+" ") &&
		strings.Contains(header, "snapshotID="+approvalFingerprint(s.Version)+" ")
}

func terminalBenchReadRanges(op string, args map[string]any) (map[string]any, error) {
	var ranges = map[string]any{}
	for k, value := range args {
		switch k {
		case "path":
		case "content", "oldText", "snapshotID":
			if op != "write_file" {
				return nil, errors.New("read_file 不接受写入参数")
			}
		case "offset", "limit", "byteOffset", "byteLimit":
			if op != "read_file" {
				return nil, errors.New("分段参数只支持 read_file")
			}
			ranges[k] = value
		default:
			return nil, errors.New("仅支持 path、读取分段参数和写入时的 content 或局部编辑参数")
		}
	}
	_, hasOffset := ranges["offset"]
	_, hasLimit := ranges["limit"]
	_, hasByteOffset := ranges["byteOffset"]
	_, hasByteLimit := ranges["byteLimit"]
	lineMode := hasOffset || hasLimit
	byteMode := hasByteOffset || hasByteLimit
	if lineMode && byteMode {
		return nil, errors.New("请选择行范围或字节范围")
	}
	if lineMode {
		offset, okOffset := benchInteger(ranges["offset"])
		limit, okLimit := benchInteger(ranges["limit"])
		if !okOffset || !okLimit || offset > maxBenchInspectableFile || limit < 1 || limit > 512 {
			return nil, errors.New("offset 和 limit 必须成对提供，且范围有效")
		}
		ranges["offset"], ranges["limit"] = offset, limit
	}
	if byteMode {
		offset, okOffset := benchInteger(ranges["byteOffset"])
		limit, okLimit := benchInteger(ranges["byteLimit"])
		if !okOffset || !okLimit || offset > maxBenchInspectableFile || limit < 1 || limit > maxBenchRangeBytes {
			return nil, errors.New("byteOffset 和 byteLimit 必须成对提供，且范围有效")
		}
		ranges["byteOffset"], ranges["byteLimit"] = offset, limit
	}
	return ranges, nil
}

func benchInteger(value any) (int64, bool) {
	switch n := value.(type) {
	case int:
		return int64(n), n >= 0
	case int64:
		return n, n >= 0
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n >= float64(math.MaxInt64) || math.Trunc(n) != n {
			return 0, false
		}
		return int64(n), true
	default:
		return 0, false
	}
}

func terminalBenchReadSignature(p string, ranges map[string]any) string {
	request := map[string]any{"path": p}
	for key, value := range ranges {
		request[key] = value
	}
	encoded, _ := json.Marshal(request)
	return string(encoded)
}

func terminalBenchRangeMetadata(result, p string) map[string]string {
	header, _, hasContent := strings.Cut(result, "\n")
	prefix := "Harbor file " + p + " rangeSHA256="
	if !hasContent || !strings.HasPrefix(header, prefix) {
		return nil
	}
	fields := map[string]string{}
	for _, field := range strings.Fields(strings.TrimPrefix(header, "Harbor file "+p+" ")) {
		key, value, ok := strings.Cut(field, "=")
		if !ok || fields[key] != "" {
			return nil
		}
		fields[key] = value
	}
	return fields
}

// A repeated byte-range request can return the next verified chunk. Keep the
// requested and served offsets in the receipt so later evidence checks read
// the exact range that was actually returned.
func terminalBenchServedReadRanges(result, p string, ranges map[string]any) (map[string]any, error) {
	meta := terminalBenchRangeMetadata(result, p)
	if meta["continued"] == "" {
		return ranges, nil
	}
	requested, okRequested := benchInteger(ranges["byteOffset"])
	limit, okLimit := benchInteger(ranges["byteLimit"])
	markedRequested, errRequested := strconv.ParseInt(meta["requestedByteOffset"], 10, 64)
	served, errServed := strconv.ParseInt(meta["servedByteOffset"], 10, 64)
	if meta["continued"] != "true" || meta["range"] != "bytes" || !okRequested || !okLimit ||
		errRequested != nil || errServed != nil || markedRequested != requested ||
		served <= requested || served > maxBenchInspectableFile || limit < 1 || limit > maxBenchRangeBytes {
		return nil, errors.New("Harbor 分段回执的读取范围无效")
	}
	return map[string]any{"byteOffset": served, "byteLimit": limit}, nil
}

func terminalBenchNextRepeatedByteRange(use ToolUse, p string, requested map[string]any) (map[string]any, string, bool) {
	meta := terminalBenchRangeMetadata(use.Result, p)
	if use.Tool != "read_file" || meta["range"] != "bytes" || meta["more"] != "true" ||
		!validOutputLimitHash(meta["snapshotID"]) {
		return nil, "", false
	}
	current, err := terminalBenchServedReadRanges(use.Result, p, requested)
	if err != nil {
		return nil, "", false
	}
	start, okStart := benchInteger(current["byteOffset"])
	limit, okLimit := benchInteger(current["byteLimit"])
	next, errNext := strconv.ParseInt(meta["nextByteOffset"], 10, 64)
	size, errSize := strconv.ParseInt(meta["size"], 10, 64)
	if !okStart || !okLimit || errNext != nil || errSize != nil || start < 0 || limit < 1 ||
		limit > maxBenchRangeBytes || next <= start || next-start > limit ||
		next >= size || size > maxBenchInspectableFile {
		return nil, "", false
	}
	return map[string]any{"byteOffset": next, "byteLimit": limit}, meta["snapshotID"], true
}

// A completed automatic continuation may have hidden the originally requested
// chunk behind later chunks. Permit one fresh delivery of that original range
// for the same verified file version, then retain the normal repeat guard.
func terminalBenchReplayCompletedRange(task *Task, verified ToolUse, p string, requested map[string]any) (string, bool) {
	if task == nil || verified.Tool != "read_file" {
		return "", false
	}
	meta := terminalBenchRangeMetadata(verified.Result, p)
	if meta["range"] != "bytes" || meta["continued"] != "true" || meta["more"] != "false" || !validOutputLimitHash(meta["snapshotID"]) {
		return "", false
	}
	if _, err := terminalBenchServedReadRanges(verified.Result, p, requested); err != nil {
		return "", false
	}
	next, nextErr := strconv.ParseInt(meta["nextByteOffset"], 10, 64)
	size, sizeErr := strconv.ParseInt(meta["size"], 10, 64)
	if nextErr != nil || sizeErr != nil || next != size {
		return "", false
	}
	wanted := terminalBenchReadSignature(p, requested)
	initialReads := 0
	for _, use := range task.ToolUses {
		if use.Tool != "read_file" {
			continue
		}
		var args map[string]any
		if json.Unmarshal([]byte(use.Args), &args) != nil {
			continue
		}
		name, _ := args["path"].(string)
		path, err := benchPath(name)
		if err != nil || path != p {
			continue
		}
		ranges, err := terminalBenchReadRanges("read_file", args)
		if err != nil || terminalBenchReadSignature(path, ranges) != wanted {
			continue
		}
		prior := terminalBenchRangeMetadata(use.Result, p)
		if prior["range"] == "bytes" && prior["snapshotID"] == meta["snapshotID"] && prior["continued"] == "" && prior["more"] == "true" {
			initialReads++
		}
	}
	return meta["snapshotID"], initialReads == 1
}

func terminalBenchRepeatedReadGuidance(task *Task, p string, ranges map[string]any, verify func(ToolUse) bool) string {
	if task == nil || !task.TerminalBenchBridgeRequired {
		return ""
	}
	wanted := terminalBenchReadSignature(p, ranges)
	needsVerification := false
	crossedExecution := false
	for i := len(task.ToolUses) - 1; i >= 0; i-- {
		use := task.ToolUses[i]
		switch use.Tool {
		case "run_shell":
			var args struct{ Command string }
			if json.Unmarshal([]byte(use.Args), &args) != nil || strings.TrimSpace(args.Command) == "" {
				return ""
			}
			header, _, _ := strings.Cut(use.Result, "\n")
			exitCode, hasExitCode := strings.CutPrefix(header, "exit code: ")
			code, exitErr := strconv.Atoi(exitCode)
			if !hasExitCode || exitErr != nil {
				// Known rejections and execution errors still require a live
				// snapshot check before reusing a full or ranged read.
				knownError := strings.HasPrefix(use.Result, assistedShellDenied) ||
					strings.HasPrefix(use.Result, "Harbor 已拒绝相同操作") ||
					strings.HasPrefix(use.Result, "⚠ 命令执行失败")
				if !knownError || verify == nil {
					return ""
				}
				needsVerification = true
				continue
			}
			if !terminalBenchMetadataRead(args.Command) {
				// Even a failed execution can change files. Reuse a receipt only
				// after live verification, for both full and ranged reads.
				if verify == nil {
					return ""
				}
				if _, byteRange := ranges["byteOffset"]; byteRange && code == 0 {
					crossedExecution = true
				}
			}
			// Diagnostics and executions both require a live bridge check.
			needsVerification = true
			continue
		case "write_file":
			// A write to this file invalidates the receipt. A write to a
			// different file can still affect it through aliases or other
			// filesystem changes, so reuse only after a live bridge check.
			var args struct{ Path string }
			if json.Unmarshal([]byte(use.Args), &args) != nil || verify == nil {
				return ""
			}
			written, err := benchPath(args.Path)
			if err != nil || written == p {
				return ""
			}
			needsVerification = true
			continue
		case "view_image", "update_plan":
			continue
		case "read_file":
			var args map[string]any
			if json.Unmarshal([]byte(use.Args), &args) != nil {
				continue
			}
			name, _ := args["path"].(string)
			previousPath, err := benchPath(name)
			if err != nil {
				continue
			}
			previousRanges, err := terminalBenchReadRanges("read_file", args)
			if err != nil || terminalBenchReadSignature(previousPath, previousRanges) != wanted {
				continue
			}
			if strings.HasPrefix(use.Result, "Harbor 文件重复读取已抑制：") {
				if needsVerification {
					continue
				}
				return use.Result
			}
			if !strings.HasPrefix(use.Result, "Harbor file "+p+" ") && !strings.HasPrefix(use.Result, "Harbor file missing: "+p) {
				// The most recent identical read failed, so a retry may recover.
				return ""
			}
			if crossedExecution {
				if _, _, ok := terminalBenchNextRepeatedByteRange(use, p, ranges); !ok {
					return ""
				}
			}
			_, byteRange := ranges["byteOffset"]
			if (needsVerification && verify == nil) || (verify != nil && (needsVerification || byteRange) && !verify(use)) {
				return ""
			}
			header := strings.SplitN(use.Result, "\n", 2)[0]
			return terminalBenchSuppressedReadPrefix + header + terminalBenchSuppressedReadSeparator + "snapshotID 标识同一文件版本；more=true 时严格使用 nextOffset 或 nextByteOffset 继续，more=false 时停止读取并使用已有内容。"
		default:
			// Unknown tools may have changed state; allow a fresh read.
			return ""
		}
	}
	return ""
}

func (a *App) terminalBenchFile(ctx context.Context, t *Task, op string, args map[string]any) (string, error) {
	if op == "view_image" {
		return a.viewBenchImage(ctx, t, args)
	}
	if op != "read_file" && op != "write_file" {
		return "", errors.New("Harbor 不支持此工具")
	}
	ranges, err := terminalBenchReadRanges(op, args)
	if err != nil {
		return "", err
	}
	name, _ := args["path"].(string)
	b, required := a.terminalBenchBridgeForTask(t)
	if !required || b.URL == "" || !t.TerminalBenchBridgeRequired {
		return "", errors.New("Harbor 桥接未激活，禁止回退到工作区")
	}
	p := name
	if op != "read_file" || !benchSkillPath(name, b.SkillsRoot) {
		p, err = benchPath(name)
		if err != nil {
			return "", err
		}
	}
	if op != "read_file" && terminalBenchReadOnlyPath(p) {
		return "", errors.New("Harbor /shared 仅供读取")
	}
	if op == "read_file" {
		switch strings.ToLower(path.Ext(p)) {
		case ".png", ".jpg", ".jpeg":
			return "", errors.New(terminalBenchImageReadDirective)
		}
	}
	var continuedFrom, continuedAt int64
	var continuationSnapshot, replaySnapshot string
	if op == "read_file" {
		a.mu.Lock()
		// Bridge verification takes the application lock, so scan a copy.
		history := &Task{TerminalBenchBridgeRequired: t.TerminalBenchBridgeRequired, ToolUses: append([]ToolUse(nil), t.ToolUses...)}
		a.mu.Unlock()
		var verified ToolUse
		duplicateGuidance := terminalBenchRepeatedReadGuidance(history, p, ranges, func(use ToolUse) bool {
			if a.revalidateTerminalBenchSnapshot(ctx, t, b, use, false) {
				verified = use
				return true
			}
			return false
		})
		if duplicateGuidance != "" {
			next, snapshot, ok := terminalBenchNextRepeatedByteRange(verified, p, ranges)
			if !ok {
				var replay bool
				replaySnapshot, replay = terminalBenchReplayCompletedRange(history, verified, p, ranges)
				if !replay {
					return "", &terminalBenchReadSuppressedError{guidance: duplicateGuidance}
				}
			} else {
				continuedFrom, _ = benchInteger(ranges["byteOffset"])
				continuedAt, _ = benchInteger(next["byteOffset"])
				ranges, continuationSnapshot = next, snapshot
			}
		}
	}
	content, ok := args["content"].(string)
	if op == "write_file" && (!ok || !utf8.ValidString(content) || len(content) > 32<<10 || strings.ContainsRune(content, 0)) {
		return "", errors.New("请提供完整 UTF-8 文本，最大 32 KiB")
	}
	_, hasOld := args["oldText"]
	_, hasID := args["snapshotID"]
	localEdit := hasOld || hasID
	var edit benchExactEdit
	var before benchFileSnapshot
	if localEdit {
		edit.oldText, _ = args["oldText"].(string)
		edit.replacement = content
		id, _ := args["snapshotID"].(string)
		before, err = a.previewBenchEdit(ctx, t, b, p, id, edit)
		if err == nil {
			content = strings.Replace(before.Content, edit.oldText, edit.replacement, 1)
		}
	} else {
		before, err = a.benchSnapshot(ctx, t, b, p, "", "", ranges)
	}
	if err != nil && op == "read_file" && len(ranges) == 0 && strings.Contains(err.Error(), "up to 32768 bytes") {
		// Large input files are common in benchmark tasks. Start with one
		// bounded chunk instead of making the model infer the retry parameters
		// from a size error; later chunks remain explicit and version-checked.
		ranges = map[string]any{"byteOffset": int64(0), "byteLimit": int64(maxBenchRangeBytes)}
		before, err = a.benchSnapshot(ctx, t, b, p, "", "", ranges)
	}
	if err != nil {
		return "", err
	}
	if op == "write_file" && before.WriteDenied {
		return "", errors.New("Harbor 目标文件或父目录当前不可写，未提交审核且未修改。请继续处理任务授权的可写路径，避免重复写入或绕过权限")
	}
	expectedSnapshot := continuationSnapshot
	if replaySnapshot != "" {
		expectedSnapshot = replaySnapshot
	}
	if expectedSnapshot != "" && approvalFingerprint(before.Version) != expectedSnapshot {
		return "", errors.New("文件在分段读取期间发生变化；请从 byteOffset=0 重新读取")
	}
	// A complete set of bounded reads can authorize the same review as a full
	// read. Revalidate one range against the live whole-file identity first.
	var coveredVersion string
	if op == "write_file" && before.Exists && !localEdit {
		a.mu.Lock()
		version := t.benchVersions[p]
		needsCoverage := !t.benchReadFull[p] && strings.HasPrefix(version, "range:")
		uses := append([]ToolUse(nil), t.ToolUses...)
		a.mu.Unlock()
		if needsCoverage {
			if proof, ok := terminalBenchCompleteRangeRead(uses, p, version, before); ok &&
				a.revalidateTerminalBenchSnapshot(ctx, t, b, proof, false) {
				coveredVersion = version
			}
		}
	}
	a.mu.Lock()
	if !a.benchCurrentLocked(t, b) || ctx.Err() != nil || t.Status != "running" {
		a.mu.Unlock()
		return "", errors.New("Harbor 会话已失效")
	}
	if t.benchVersions == nil {
		t.benchVersions = map[string]string{}
	}
	if t.benchReadFull == nil {
		t.benchReadFull = map[string]bool{}
	}
	if op == "write_file" && coveredVersion != "" && t.benchVersions[p] == coveredVersion && !t.benchReadFull[p] {
		t.benchVersions[p] = before.Version
		t.benchReadFull[p] = true
	}
	if op == "read_file" {
		partial := len(ranges) != 0 && before.Exists
		if partial {
			start := int64(0)
			if v, ok := ranges["offset"].(int64); ok {
				start = v
			} else if v, ok := ranges["byteOffset"].(int64); ok {
				start = v
			}
			if t.benchRangeRestart != nil && t.benchRangeRestart[p] && start != 0 {
				a.mu.Unlock()
				return "", errors.New("文件在分段读取期间发生变化；请从 offset=0 或 byteOffset=0 重新读取")
			}
			if previous, seen := t.benchVersions[p]; seen && strings.HasPrefix(previous, "range:") && previous != before.Version {
				if t.benchRangeRestart == nil {
					t.benchRangeRestart = map[string]bool{}
				}
				t.benchRangeRestart[p] = true
				t.benchReadFull[p] = false
				delete(t.benchVersions, p)
				a.mu.Unlock()
				return "", errors.New("文件在分段读取期间发生变化；请从 offset=0 或 byteOffset=0 重新读取")
			}
			if start == 0 && t.benchRangeRestart != nil {
				delete(t.benchRangeRestart, p)
			}
		} else if t.benchRangeRestart != nil {
			delete(t.benchRangeRestart, p)
		}
		t.benchVersions[p] = before.Version
		t.benchReadFull[p] = !partial
		a.mu.Unlock()
		if !before.Exists {
			return "Harbor file missing: " + p + " (write_file can propose creation)", nil
		}
		if partial {
			snapshot := approvalFingerprint(before.Version)
			meta := fmt.Sprintf("snapshotID=%s snapshotRef=%s range=%s size=%d", snapshot, snapshot[:12], before.RangeKind, before.FileSize)
			if before.RangeKind == "lines" {
				meta += fmt.Sprintf(" nextOffset=%d", before.NextOffset)
			} else {
				meta += fmt.Sprintf(" nextByteOffset=%d", before.NextByteOffset)
			}
			if continuationSnapshot != "" {
				meta += fmt.Sprintf(" continued=true requestedByteOffset=%d servedByteOffset=%d", continuedFrom, continuedAt)
			}
			meta += fmt.Sprintf(" more=%t", before.More)
			return "Harbor file " + p + " rangeSHA256=" + before.Hash + " " + meta + "\n" + before.Content, nil
		}
		return "Harbor file " + p + " SHA256 " + before.Hash + "\n" + before.Content, nil
	}
	last, seen := t.benchVersions[p]
	if before.Exists && !t.benchReadFull[p] && !localEdit {
		a.mu.Unlock()
		return "", errors.New("现有文件仅做过分段读取；先 read_file 完整读取后再提交 write_file")
	}
	if (!seen && before.Exists) || (seen && last != before.Version) {
		a.mu.Unlock()
		return "", errors.New("文件未读或版本已变化。先 read_file 重新核对再提交完整内容")
	}
	if before.Exists && content == before.Content {
		a.mu.Unlock()
		return "Harbor file unchanged: " + p + " SHA256 " + before.Hash, nil
	}
	prompt, authorized := a.approvalAuthorizationLocked(t)
	if !authorized || !t.AutoReview || sandboxMode(a.settings.SandboxMode) == "read-only" || a.workspaceMode() == "ssh" || a.approvalAudit == nil {
		a.mu.Unlock()
		return "", errors.New("当前授权或沙箱不支持 Harbor 文件写入")
	}
	cfg, keyErr := settingsForSelectedModel(a.settings, t.Model)
	if t.ModelSelection != nil {
		cfg.ReasoningEffort = t.ModelSelection.ReasoningEffort
	}
	if keyErr == nil {
		cfg.APIKey, keyErr = a.modelAPIKeyForConfigLocked(cfg)
	}
	if keyErr != nil {
		a.mu.Unlock()
		return "", errors.New("审核模型不可用，文件未写入")
	}
	gen, ws, rev, mode := t.approvalGeneration, a.wsID(), a.wsRevision, a.settings.SandboxMode
	reviewCtx := withBenchApprovalBudget(ctx, t)
	createdByThisTrial := before.Exists && t.benchCreatedVersions[p] == before.Version
	previousShell := terminalBenchPreviousShellObservation(t, p)
	if previousShell == nil {
		previousShell = terminalBenchPreviousCheckFailure(t, p, before)
	}
	snapshot := &Task{TerminalBenchBridgeRequired: true, Prompt: t.Prompt, ToolUses: append([]ToolUse(nil), t.ToolUses...)}
	a.mu.Unlock()
	files := []Change{{Path: p, Content: content, Before: before.Content, BaseHash: before.Hash, NoSymlinks: true, ApprovalPurpose: approvalPurposeFromContext(ctx)}}
	root := benchPathRoot(p)
	proof := terminalBenchFileReviewSnapshot{path: p, snapshot: before, previousShell: previousShell, createdByThisTrial: createdByThisTrial}
	readCtx, stopReading := context.WithTimeout(ctx, 15*time.Second)
	if localEdit && before.FileSize <= 32<<10 && before.FileSize > int64(len(before.Content)) {
		// The edit window can omit declarations needed for independent review.
		// A fresh full read is evidence only, never an agent read or write grant.
		current, err := a.benchSnapshotForReview(readCtx, t, b, p, "", "", nil, true)
		if err == nil && current.Exists && current.Regular && current.LinkCount == 1 &&
			current.PathGuard == before.PathGuard && current.Hash == before.FileHash &&
			int64(len(current.Content)) == before.FileSize && current.Content[before.ExcerptStart:before.ExcerptStart+int64(len(before.Content))] == before.Content {
			proof.editedSource = current.Content
		}
	}
	proof.relatedFiles = terminalBenchRelatedFiles(snapshot, files[0], func(use ToolUse) bool {
		return a.revalidateTerminalBenchEvidence(readCtx, t, b, use)
	})
	stopReading()
	reviewStarted := time.Now()
	approved, reason, risk, usage := reviewFileBatches(reviewCtx, cfg, prompt, root, "workspace-write", "terminal-bench-container", nil, files, proof)
	a.mu.Lock()
	t.Usage = addUsage(t.Usage, usage)
	t.benchUsage("file_review", usage, time.Since(reviewStarted))
	current, stillAuthorized := a.approvalAuthorizationLocked(t)
	if !a.benchCurrentLocked(t, b) || !stillAuthorized || current != prompt || t.Status != "running" || !t.AutoReview || gen != t.approvalGeneration || ws != a.wsID() || rev != a.wsRevision || mode != a.settings.SandboxMode || ctx.Err() != nil {
		a.mu.Unlock()
		return "", errors.New("审批期间授权、任务或执行环境变更，文件未写入")
	}
	used, budget := t.Usage.Total, t.TokenBudget
	if budget > 0 && used > budget {
		approved = false
		if !strings.HasPrefix(reason, "token budget exhausted") {
			reason = fmt.Sprintf("token budget exhausted: used=%d budget=%d，文件未放行。审核意见：%s", used, budget, reason)
		}
	}
	status := "declined"
	if approved {
		status = "approved"
	}
	scope := "terminal-bench-container:" + b.SessionID
	versionProof := before.Version
	if localEdit {
		versionProof += "\x00" + before.FileHash + "\x00" + before.EditedHash
	}
	fp := approvalFingerprint(scope + "\x00" + t.ID + "\x00" + versionProof + "\x00" + approvalFilesFingerprint(files))
	receipt := ApprovalReview{Kind: "files", Source: "model", Workspace: scope, Root: AgentRoot{ID: scope, ContainerAbs: root, DisplayHost: "Harbor trial"}, Command: "write_file: " + p, Status: status, Reason: reason, Risk: risk, Fingerprint: fp, At: time.Now().UTC().Format(time.RFC3339Nano), FilePurposes: proposedFilePurposes(files)}
	err = a.approvalAudit.append(approvalAuditEntry{Action: "terminal_bench_file_" + status, SessionID: b.SessionID, RunID: t.ID, Mode: sessionApprovalAssistedAuto, Kind: "files", Fingerprint: fp})
	if err == nil {
		err = a.persistApprovalReceiptLocked(t, receipt)
	}
	a.mu.Unlock()
	if err != nil {
		return "", errors.New("审核记录保存失败，文件未写入")
	}
	if budget > 0 && used > budget {
		return "", errors.New(reason)
	}
	if !approved {
		return "", errors.New("独立审核未通过，文件未写入。请先理解审核理由；只有补足新的只读证据或实质修订完整内容后，才可再次用 read_file/write_file 复核。不得用 run_shell、脚本、重定向或其他写入方式绕过拒绝。若审核要求人工确认或指出操作超出范围，请停止并报告阻碍。审核理由：" + reason)
	}
	var after benchFileSnapshot
	if localEdit {
		after, err = a.applyBenchEdit(ctx, t, b, p, before, edit)
	} else {
		after, err = a.benchSnapshot(ctx, t, b, p, before.Version, content, nil)
	}
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	// Only a verified creation from an absent snapshot establishes this
	// provenance. Follow successful revisions of the exact same version.
	if !before.Exists || createdByThisTrial {
		if t.benchCreatedVersions == nil {
			t.benchCreatedVersions = make(map[string]string)
		}
		t.benchCreatedVersions[p] = after.Version
	} else {
		delete(t.benchCreatedVersions, p)
	}
	t.benchVersions[p] = after.Version
	if t.benchReadFull == nil {
		t.benchReadFull = map[string]bool{}
	}
	t.benchReadFull[p] = !localEdit
	a.mu.Unlock()
	return "Harbor file verified " + p + " SHA256 " + after.Hash, nil
}

const terminalBenchImageReadDirective = "Harbor 图像不能用 read_file 当作 UTF-8 文本读取；请调用 view_image 查看 PNG/JPEG。没有读取图像字节。"

func (a *App) viewBenchImage(ctx context.Context, t *Task, args map[string]any) (string, error) {
	name, _ := args["path"].(string)
	p, err := benchPath(name)
	if err != nil {
		return "", err
	}
	if ext := strings.ToLower(path.Ext(p)); ext != ".png" && ext != ".jpg" && ext != ".jpeg" {
		return "", errors.New("Harbor 仅支持 PNG 或 JPEG")
	}
	sink, _ := ctx.Value(pluginImageKey{}).(*pluginImageSink)
	if sink == nil {
		return "", errors.New("图像通道不可用")
	}
	sink.mu.Lock()
	full := len(sink.images) >= 4 || sink.bytes >= 4<<20
	sink.mu.Unlock()
	if full {
		return "", errors.New("本轮图像预算已用完")
	}
	b, required := a.terminalBenchBridgeForTask(t)
	if !required || b.URL == "" {
		return "", errors.New("Harbor 图像桥接未激活")
	}
	var s struct {
		Image       []byte
		Hash, Error string
		Exists      bool
	}
	if err := a.exchangeBench(ctx, t, b, map[string]any{"op": "image", "path": p}, terminalBenchFileReadTimeout, &s); err != nil {
		return "", err
	}
	if s.Error != "" {
		return "", fmt.Errorf("Harbor 图像不可用。%s", s.Error)
	}
	if !s.Exists || len(s.Image) == 0 || len(s.Image) > 4<<20 || hash(s.Image) != s.Hash || (args["sha256"] != nil && args["sha256"] != s.Hash) {
		return "", errors.New("图像缺失、超限或摘要不一致")
	}
	if sink.textOnly {
		a.mu.Lock()
		current := a.benchCurrentLocked(t, b) && t.Status == "running"
		receipt, repeated := terminalBenchRepeatedImageReceipt(t, args, s.Hash)
		a.mu.Unlock()
		if !current || ctx.Err() != nil {
			return "", errors.New("Harbor 图像会话已取消")
		}
		if repeated {
			data, _ := json.Marshal(receipt)
			return terminalBenchImageSuppressedPrefix + string(data), nil
		}
	}
	select {
	case imageViewDecodeSlot <- struct{}{}:
		defer func() { <-imageViewDecodeSlot }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	encoded, metadata, err := imageViewRaster(s.Image, args)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	current := a.benchCurrentLocked(t, b) && t.Status == "running"
	a.mu.Unlock()
	if !current || ctx.Err() != nil {
		return "", errors.New("Harbor 图像会话已取消")
	}
	if err := capturePluginImages(ctx, map[string]any{"protocol": "plugin-tool-images-v1", "images": []any{map[string]any{"mediaType": "image/png", "dataBase64": base64.StdEncoding.EncodeToString(encoded), "sha256": hash(encoded)}}}); err != nil {
		return "", err
	}
	metadata["path"], metadata["sourceSHA256"], metadata["sourceBytes"] = p, s.Hash, len(s.Image)
	if sink.textOnly {
		grid, err := imageTextGrid(encoded, metadata)
		if err != nil {
			return "", err
		}
		sink.mu.Lock()
		sink.benchPixelGrids = append(sink.benchPixelGrids, grid)
		sink.mu.Unlock()
		metadata["textEvidence"] = "An approximate pixel grid and connected color-region summary are provided to the text-only model."
	}
	text, err := json.Marshal(metadata)
	return string(text), err
}

// Rewording the reason for a refused action does not add file evidence.
// A new successful inspection or changed proposal may be reviewed afresh.
func benchRetryWithoutEvidence(t *Task, op string, args map[string]any) bool {
	if t == nil || !t.TerminalBenchBridgeRequired {
		return false
	}
	if op == "read_file" {
		if len(t.ToolUses) == 0 {
			return false
		}
		u := t.ToolUses[len(t.ToolUses)-1]
		if u.Tool != "read_file" || !(strings.HasPrefix(u.Result, "Harbor 文件读取不可用") || strings.HasPrefix(u.Result, "Harbor 文件操作未确认成功")) {
			return false
		}
		var old struct{ Path string }
		if json.Unmarshal([]byte(u.Args), &old) != nil {
			return false
		}
		name, _ := args["path"].(string)
		current, currentErr := benchPath(name)
		previous, previousErr := benchPath(old.Path)
		if currentErr != nil || previousErr != nil || current != previous {
			return false
		}
		// A full read over the single-call text limit can be retried once as
		// a validated bounded range. Other read failures stay blocked until
		// fresh task evidence is collected.
		if strings.Contains(u.Result, "up to 32768 bytes") {
			ranges, rangeErr := terminalBenchReadRanges(op, args)
			return rangeErr != nil || len(ranges) == 0
		}
		if strings.Contains(u.Result, "line exceeds bounded read size; use byteOffset=") {
			ranges, rangeErr := terminalBenchReadRanges(op, args)
			_, hasByteOffset := ranges["byteOffset"]
			return rangeErr != nil || !hasByteOffset
		}
		return true
	}
	if op == "write_file" && len(t.ToolUses) > 0 {
		u := t.ToolUses[len(t.ToolUses)-1]
		if u.Tool == "write_file" && strings.HasPrefix(u.Result, "Harbor 文件读取不可用") {
			var old struct{ Path string }
			if json.Unmarshal([]byte(u.Args), &old) != nil {
				return false
			}
			name, _ := args["path"].(string)
			current, currentErr := benchPath(name)
			previous, previousErr := benchPath(old.Path)
			return currentErr == nil && previousErr == nil && current == previous
		}
	}
	if t == nil || !t.TerminalBenchBridgeRequired || (op != "run_shell" && op != "write_file") {
		return false
	}
	for i := len(t.ToolUses) - 1; i >= 0 && i >= len(t.ToolUses)-8; i-- {
		u := t.ToolUses[i]
		denied := strings.HasPrefix(u.Result, assistedShellDenied) || strings.HasPrefix(u.Result, "独立审核未通过，文件未写入") || strings.HasPrefix(u.Result, "Harbor 已拒绝相同操作")
		if !denied {
			return false
		}
		if u.Tool != op {
			continue
		}
		var old struct{ Path, Command, Content, OldText string }
		if json.Unmarshal([]byte(u.Args), &old) != nil {
			return false
		}
		if op == "run_shell" {
			cmd, _ := args["command"].(string)
			if strings.TrimSpace(cmd) == strings.TrimSpace(old.Command) {
				return true
			}
		} else {
			name, _ := args["path"].(string)
			p, e := benchPath(name)
			prior, _ := benchPath(old.Path)
			anchor, _ := args["oldText"].(string)
			if e == nil && p == prior && args["content"] == old.Content && anchor == old.OldText {
				return true
			}
		}
	}
	return false
}
