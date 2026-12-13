package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// A benchmark file never becomes a workspace Change pending application.
// Only the self-contained before/after image goes through the ordinary reviewer.
type benchFileSnapshot struct {
	Exists                        bool
	Version, Hash, Content, Error string
}

func benchPath(name string) (string, error) {
	if !strings.HasPrefix(name, "/") {
		name = "/app/" + name
	}
	if len(name) > 1024 || name != path.Clean(name) || !(strings.HasPrefix(name, "/app/") || strings.HasPrefix(name, "/output/")) ||
		safePath(name[1:]) != nil || strings.ContainsAny(name, "\\\x00\r\n") || strings.Contains(name, "/.") {
		return "", errors.New("Harbor 文件仅限 /app 或 /output 下的普通文件，禁止隐藏路径、链接和越界")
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
func (a *App) benchSnapshot(ctx context.Context, t *Task, b terminalBenchBridge, p, version, content string) (benchFileSnapshot, error) {
	req := map[string]any{"op": "read", "path": p}
	if version != "" {
		req["op"], req["version"], req["content"] = "write", version, content
	}
	var s benchFileSnapshot
	if err := a.exchangeBench(ctx, t, b, req, 45, &s); err != nil {
		return s, err
	}
	if s.Error != "" {
		return s, fmt.Errorf("Harbor 文件操作未确认成功，请核对目标状态。%s", s.Error)
	}
	if s.Version == "" || len(s.Content) > 32<<10 || strings.ContainsRune(s.Content, 0) || (s.Exists && (s.Version == "missing" || s.Hash != approvalFingerprint(s.Content))) ||
		(!s.Exists && (s.Version != "missing" || s.Hash != "" || s.Content != "")) || (version != "" && (!s.Exists || s.Content != content)) {
		return s, errors.New("Harbor 文件版本或回读内容不匹配，不能确认写入")
	}
	return s, nil
}
func (a *App) terminalBenchFile(ctx context.Context, t *Task, op string, args map[string]any) (string, error) {
	if op == "view_image" {
		return a.viewBenchImage(ctx, t, args)
	}
	if op != "read_file" && op != "write_file" {
		return "", errors.New("Harbor 不支持此工具")
	}
	for k := range args {
		if k != "path" && !(op == "write_file" && k == "content") {
			return "", errors.New("仅支持 path 和写入时的完整 content")
		}
	}
	name, _ := args["path"].(string)
	p, err := benchPath(name)
	if err != nil {
		return "", err
	}
	b, required := a.terminalBenchBridgeForTask(t)
	if !required || b.URL == "" || !t.TerminalBenchBridgeRequired {
		return "", errors.New("Harbor 桥接未激活，禁止回退到工作区")
	}
	content, ok := args["content"].(string)
	if op == "write_file" && (!ok || !utf8.ValidString(content) || len(content) > 32<<10 || strings.ContainsRune(content, 0)) {
		return "", errors.New("请提供完整 UTF-8 文本，最大 32 KiB")
	}
	before, err := a.benchSnapshot(ctx, t, b, p, "", "")
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	if !a.benchCurrentLocked(t, b) || ctx.Err() != nil || t.Status != "running" {
		a.mu.Unlock()
		return "", errors.New("Harbor 会话已失效")
	}
	if t.benchVersions == nil {
		t.benchVersions = map[string]string{}
	}
	if op == "read_file" {
		t.benchVersions[p] = before.Version
		a.mu.Unlock()
		if !before.Exists {
			return "Harbor file missing: " + p + " (write_file can propose creation)", nil
		}
		return "Harbor file " + p + " SHA256 " + before.Hash + "\n" + before.Content, nil
	}
	last, seen := t.benchVersions[p]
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
	a.mu.Unlock()
	files := []Change{{Path: p, Content: content, Before: before.Content, BaseHash: before.Hash, NoSymlinks: true, ApprovalPurpose: approvalPurposeFromContext(ctx)}}
	approved, reason, risk, usage := reviewFileBatches(ctx, cfg, prompt, "/app", "workspace-write", "terminal-bench-container", nil, files)
	a.mu.Lock()
	t.Usage = addUsage(t.Usage, usage)
	current, stillAuthorized := a.approvalAuthorizationLocked(t)
	if !a.benchCurrentLocked(t, b) || !stillAuthorized || current != prompt || t.Status != "running" || !t.AutoReview || gen != t.approvalGeneration || ws != a.wsID() || rev != a.wsRevision || mode != a.settings.SandboxMode || ctx.Err() != nil {
		a.mu.Unlock()
		return "", errors.New("审批期间授权、任务或执行环境变更，文件未写入")
	}
	status := "declined"
	if approved {
		status = "approved"
	}
	scope := "terminal-bench-container:" + b.SessionID
	fp := approvalFingerprint(scope + "\x00" + t.ID + "\x00" + before.Version + "\x00" + approvalFilesFingerprint(files))
	receipt := ApprovalReview{Kind: "files", Source: "model", Workspace: scope, Root: AgentRoot{ID: scope, ContainerAbs: "/app", DisplayHost: "Harbor trial"}, Command: "write_file: " + p, Status: status, Reason: reason, Risk: risk, Fingerprint: fp, At: time.Now().UTC().Format(time.RFC3339Nano), FilePurposes: proposedFilePurposes(files)}
	err = a.approvalAudit.append(approvalAuditEntry{Action: "terminal_bench_file_" + status, SessionID: b.SessionID, RunID: t.ID, Mode: sessionApprovalAssistedAuto, Kind: "files", Fingerprint: fp})
	if err == nil {
		err = a.persistApprovalReceiptLocked(t, receipt)
	}
	a.mu.Unlock()
	if err != nil {
		return "", errors.New("审核记录保存失败，文件未写入")
	}
	if !approved {
		return "", errors.New("独立审核未通过，文件未写入。请补充缺失证据或报告阻碍，不要改用命令覆盖。" + reason)
	}
	after, err := a.benchSnapshot(ctx, t, b, p, before.Version, content)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	t.benchVersions[p] = after.Version
	a.mu.Unlock()
	return "Harbor file verified " + p + " SHA256 " + after.Hash, nil
}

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
	if err := a.exchangeBench(ctx, t, b, map[string]any{"op": "image", "path": p}, 45, &s); err != nil {
		return "", err
	}
	if s.Error != "" {
		return "", fmt.Errorf("Harbor 图像不可用。%s", s.Error)
	}
	if !s.Exists || len(s.Image) == 0 || len(s.Image) > 4<<20 || hash(s.Image) != s.Hash || (args["sha256"] != nil && args["sha256"] != s.Hash) {
		return "", errors.New("图像缺失、超限或摘要不一致")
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
	text, err := json.Marshal(metadata)
	return string(text), err
}

// Rewording the reason for a refused action does not add file evidence.
// A new successful inspection or changed proposal may be reviewed afresh.
func benchRetryWithoutEvidence(t *Task, op string, args map[string]any) bool {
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
		var old struct{ Path, Command, Content string }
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
			if e == nil && p == prior && args["content"] == old.Content {
				return true
			}
		}
	}
	return false
}
