package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// Keep the host-owned proposal outside chat history. Only the identity, version,
// digest and the compact review are persisted in the session.
type projectOutput struct {
	ID               string `json:"id"`
	Size             int64  `json:"size"`
	SHA256           string `json:"sha256"`
	ReferenceVersion string `json:"referenceVersion,omitempty"`
}

type projectReadReceipt struct {
	hash, version, origin string
	size                  int64
}

// This concrete type cannot be constructed by JSON from a tool or model.
type approvedProjectCandidate struct {
	output projectOutput
	base   projectReadReceipt
}

func (r *pluginStageReceipts) rememberProject(ar knowledgeArea, p, digest, version string, size int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.projects == nil {
		r.projects = map[string]projectReadReceipt{}
	}
	r.projects[pluginSourceID(ar)+"\x00"+p] = projectReadReceipt{digest, version, ar.origin, size}
}
func (a *App) projectBlob(id string) string {
	if len(id) != 32 {
		return ""
	}
	if _, err := hex.DecodeString(id); err != nil {
		return ""
	}
	return filepath.Join(a.dataPath, "plugin-project-proposals", id+".pp")
}

func (a *App) receiveProject(ctx context.Context, dir string, meta map[string]any, validate bool) (projectOutput, error) {
	var empty projectOutput
	want, _ := meta["sha256"].(string)
	n, _ := meta["size"].(float64)
	if len(want) != 64 || n < 1 || n != float64(int64(n)) {
		return empty, errors.New("无效的 PP 暂存记录")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return empty, err
	}
	defer root.Close()
	info, err := root.Lstat("output.pp")
	if err != nil || !info.Mode().IsRegular() || info.Size() != int64(n) {
		return empty, errors.New("PP 暂存文件缺失或已变化")
	}
	input, err := root.Open("output.pp")
	if err != nil {
		return empty, err
	}
	defer input.Close()
	if actual, e := input.Stat(); e != nil || !os.SameFile(info, actual) {
		return empty, errors.New("PP 暂存文件已替换")
	}
	result := projectOutput{ID: newID(), Size: info.Size(), SHA256: want}
	target := a.projectBlob(result.ID)
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return empty, err
	}
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return empty, err
	}
	ok := false
	defer func() {
		file.Close()
		if !ok {
			os.Remove(target)
		}
	}()
	h := sha256.New()
	writer := io.MultiWriter(file, h)
	buf := make([]byte, 512<<10)
	var copied int64
	for {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		count, e := input.Read(buf)
		if count > 0 {
			copied += int64(count)
			if copied > info.Size() {
				return empty, errors.New("PP 暂存文件大小变化")
			}
			if _, err = writer.Write(buf[:count]); err != nil {
				return empty, err
			}
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return empty, e
		}
	}
	if copied != info.Size() || hex.EncodeToString(h.Sum(nil)) != want {
		return empty, errors.New("PP 暂存文件校验失败")
	}
	if err = file.Sync(); err != nil {
		return empty, err
	}
	if validate && !validProjectFileReader(file, copied) {
		return empty, errors.New("PP 项目容器校验失败")
	}
	ok = true
	return result, nil
}

// The plugin never supplies a path on the host. It can return only the output
// of its current invocation, bound to that invocation's host-side read.
func (a *App) bindProjectResult(ctx context.Context, dir, tool string, raw any) error {
	m, _ := raw.(map[string]any)
	p, _ := m["proposal"].(map[string]any)
	if p == nil {
		return nil
	}
	meta, ok := p["projectStream"].(map[string]any)
	if !ok {
		return nil
	}
	switch tool {
	case "pp_save", "pp_update", "pp_procurement", "pp_inventory", "pp_freeze", "pp_organization", "pp_overtime":
	default:
		return errors.New("此工具不可提交 PP 文件")
	}
	receipts, _ := ctx.Value(pluginStageReceiptKey{}).(*pluginStageReceipts)
	if receipts == nil || p["type"] != "file" {
		return errors.New("PP 提案需要本次调用的来源凭据")
	}
	pluginProposalSource(p)
	source, _ := p["source"].(string)
	if source == "" {
		source = "workspace"
	} else {
		source = "source:" + source
	}
	name, _ := p["path"].(string)
	if safePath(name) != nil || path.Clean(name) != name || !strings.EqualFold(path.Ext(name), ".pp") {
		return errors.New("无效 PP 目标路径")
	}
	receipts.mu.Lock()
	base, exists := receipts.projects[source+"\x00"+name]
	receipts.mu.Unlock()
	if !exists && (source != "workspace" || a.workspaceStatExists(name)) {
		return errors.New("请用 pp_update 在同一次调用中读取已有文件并提案")
	}
	output, err := a.receiveProject(ctx, dir, meta, true)
	if err != nil {
		return err
	}
	output.ReferenceVersion = base.version
	p["projectStream"] = &approvedProjectCandidate{output, base}
	return nil
}

// Each PP operation produces a complete file from the persisted base, not a
// patch on top of the previous pending blob. The summary can disqualify a
// replacement but never grants permission to write it.
func checkProjectReplacement(old, next Change) error {
	if old.Project == nil || old.BaseHash != next.BaseHash || old.Binding != next.Binding ||
		old.TargetPath != next.TargetPath || old.Project.ReferenceVersion != next.Project.ReferenceVersion {
		return errors.New("待审 PP 提案的来源或基准版本不同，已保留原提案，请核对后重新提交")
	}
	remaining := make(map[projectReviewChange]int)
	for _, change := range projectReviewChanges(next) {
		remaining[change]++
	}
	for _, change := range projectReviewChanges(old) {
		if change.Node == "" {
			continue
		}
		if remaining[change] == 0 {
			return errors.New("新提案遗漏了待审的节点修改，已保留原提案，本次修改未加入。" + projectBatchHelp)
		}
		remaining[change]--
	}
	return nil
}

func (a *App) recordProjectProposal(task *Task, p map[string]any, c *approvedProjectCandidate, purpose *approvalPurpose) (string, error) {
	retained := false
	defer func() {
		if !retained {
			os.Remove(a.projectBlob(c.output.ID))
		}
	}()
	name, _ := p["path"].(string)
	source, _ := p["source"].(string)
	description, _ := p["content"].(string)
	if len(description) > 16384 {
		return "", errors.New("PP 审批摘要过长")
	}
	f := Change{Project: &c.output, Path: name, Source: source, BaseHash: c.base.hash, ApprovalPurpose: purpose}
	f.Content = fmt.Sprintf("PP v3 · %d 字节 · SHA-256 %s\n%s", c.output.Size, c.output.SHA256, description)
	if c.base.hash != "" {
		f.Before = fmt.Sprintf("PP · %d 字节 · SHA-256 %s", c.base.size, c.base.hash)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if task.WorkspaceID != "" && task.WorkspaceID != a.wsID() {
		return "", errors.New("工作区已切换")
	}
	if executionFileContractsRequired(task) {
		return "", fileContractError("unsupported_project_stream")
	}
	selector := "workspace"
	if source != "" {
		selector = "source:" + source
		src, binding, err := a.proposalSourceLocked(source)
		if err != nil {
			return "", err
		}
		if src.Type == "pp365" && (src.Config.PPFile != name || c.base.version == "") {
			return "", errPP365Conflict
		}
		f.Binding = binding
		f.TargetPath = sourceProposalPath(src, name)
	}
	if c.base.hash != "" {
		ar, ok := pluginSourceArea(a.pluginSourceAreasLocked(), selector)
		if !ok || ar.origin != c.base.origin {
			return "", errors.New("PP 来源已变化，请重新打开")
		}
	}
	if scope := task.ProjectFollowup; scope != nil {
		session := a.approvalSessionLocked(task)
		chain := approvalTurnChain(session, task)
		if session == nil || session.Deleted || task.WorkspaceRev != a.wsRevision || len(chain) < 2 || len(chain[1].Files) != 1 ||
			chain[1].Files[0].Binding != f.Binding || chain[1].Files[0].TargetPath != f.TargetPath || !scope.accepts(f) {
			return "", errors.New("PP 续接提案的原项目、基准版本或草稿内容不匹配，请重新核对")
		}
	}
	for i, old := range task.Files {
		if old.Path == name && old.Source == source {
			if old.Project != nil && old.Project.ID == f.Project.ID {
				retained = true
				return "", errors.New("该 PP 候选已提交，原提案未变化")
			}
			if old.Applied || executionFileActionUnresolved(old) {
				return "", errors.New("该文件已有待核对的写入")
			}
			if err := checkProjectReplacement(old, f); err != nil {
				return "", err
			}
			task.Files[i] = f
			retained = true
			os.Remove(a.projectBlob(old.Project.ID))
			return "新的完整 PP 候选已替换原提案，未自动合并。仍待审批，尚未写入。", nil
		}
	}
	task.Files = append(task.Files, f)
	retained = true
	return "已生成 PP 修改提案 " + proposalDisplayPath(f) + "，审批前未写入。多节点修改须一次提交，后续提案不会自动合并。审批后请用相同来源的 pp_open 回读。", nil
}

func (a *App) writeProjectProposal(ctx context.Context, t proposalTarget, f Change, current func() error) (string, error) {
	output := f.Project
	stage := &pluginDocumentStage{Path: a.projectBlob(output.ID), Size: output.Size, Version: f.BaseHash, ExpectedSHA256: output.SHA256}
	if stage.Path == "" || len(output.SHA256) != 64 {
		return "", errors.New("PP 提案暂存无效")
	}
	admit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		return current()
	}
	selector := "workspace"
	if f.Source != "" {
		selector = "source:" + f.Source
	}
	selection, err := workbenchFileSelection(selector, f.Path)
	if err != nil {
		return "", err
	}
	if t.source.Type == "pp365" {
		_, rev, ok := strings.Cut(output.ReferenceVersion, ".")
		if !ok {
			return "", errPP365Conflict
		}
		d := &pluginDocumentBinding{SnapshotVersion: f.BaseHash, RemoteRevision: rev, RemoteReferenceVersion: output.ReferenceVersion}
		if _, err = a.commitPP365Document(ctx, selection, stage, d, admit, false); err != nil {
			return "", err
		}
		file, digest, revision, size, e := a.stagePP365Snapshot(ctx, t.source, f.Path, true)
		if file != "" {
			defer os.Remove(file)
		}
		if e != nil || digest != output.SHA256 || revision != d.RemoteReferenceVersion || size != output.Size {
			return "", &documentReadbackError{errors.New("pp365 已写入，回读版本或摘要不一致，请核对")}
		}
		return hash([]byte(revision)), nil
	} else {
		if _, err = a.commitPluginDocument(ctx, selection, stage, admit, current); err != nil {
			return "", err
		}
		fs, e := a.pluginDocumentFS(ctx, selection, false)
		if e != nil {
			return "", &documentReadbackError{e}
		}
		defer fs.Close()
		digest, e := pluginDocumentVersion(ctx, fs, f.Path)
		if e != nil || digest != output.SHA256 {
			return "", &documentReadbackError{errors.New("PP 已写入，回读校验失败，请核对")}
		}
	}
	return "", nil
}

func (f Change) verifiedProject() bool {
	return f.Project != nil && f.Applied && len(f.VerifiedHash) == 64 && f.VerifiedHash == f.Project.SHA256
}
func (f Change) validProjectProposal() bool {
	if f.Project != nil {
		return f.Project.Size > 0 && len(f.Project.SHA256) == 64
	}
	return validProjectFile([]byte(f.Content))
}

func (a *App) discardProjectProposals(task *Task) {
	for _, f := range task.Files {
		if f.Project != nil && !f.Applied {
			os.Remove(a.projectBlob(f.Project.ID))
		}
	}
}

func (a *App) checkProjectProposal(ctx context.Context, t proposalTarget, f Change) error {
	file, err := os.Open(a.projectBlob(f.Project.ID))
	if err != nil {
		return errors.New("PP 暂存提案不存在，请重新生成")
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.Project.Size {
		return errors.New("PP 暂存提案已变化")
	}
	digest, err := pluginDocumentDigest(ctx, file)
	if err != nil || digest != f.Project.SHA256 {
		return errors.New("PP 暂存提案校验失败")
	}
	if t.source.Type == "pp365" {
		a.mu.Lock()
		g := a.sourceCredentialEntryLocked(f.Source).PP365
		valid := g != nil && g.CanWrite && strings.HasPrefix(f.Project.ReferenceVersion, g.Device+".")
		a.mu.Unlock()
		if !valid {
			return errPP365Conflict
		}
		// The remote If-Match is authoritative; no unversioned upload is allowed.
		return nil
	}
	sel := pluginDocumentSelection{Root: "workspace", Source: f.Source, Path: f.Path}
	fs, err := a.pluginDocumentFS(ctx, sel, false)
	if err != nil {
		return err
	}
	defer fs.Close()
	if err = pluginDocumentTargetSafePath(fs, f.Path, f.BaseHash == ""); err != nil {
		return err
	}
	version, err := pluginDocumentTargetVersion(ctx, fs, f.Path, f.BaseHash == "")
	if err != nil || version != f.BaseHash {
		return errors.New("PP 原文件已变化，请重新打开核对")
	}
	return nil
}

type projectDraftKey struct{}

// A fast replacement for the chunk loop, never for selection or commit.
// The caller still needs a fresh writable binding and document.save.begin.
func (a *App) receiveProjectDraft(ctx context.Context, dir string, meta map[string]any) error {
	b, _ := ctx.Value(projectDraftKey{}).(*pluginWorkbenchBridge)
	if b == nil {
		return errors.New("PP 草稿仅限工作台使用")
	}
	a.mu.Lock()
	d := b.Document
	if d == nil || !d.FileAccess || !d.Editable || d.Stage == nil || !strings.EqualFold(path.Ext(d.Selection.Path), ".pp") {
		a.mu.Unlock()
		return errors.New("请先选择可写的 PP 文件")
	}
	stage := d.Stage
	size, _ := meta["size"].(float64)
	valid := stage.Received == 0 && !stage.Ready && size == float64(stage.Size)
	a.mu.Unlock()
	if !valid {
		return errors.New("PP 草稿状态已变化")
	}
	output, err := a.receiveProject(ctx, dir, meta, false)
	if err != nil {
		return err
	}
	file := a.projectBlob(output.ID)
	defer os.Remove(file)
	a.mu.Lock()
	defer a.mu.Unlock()
	if ctx.Err() != nil || b.Document != d || d.Stage != stage || stage.Ready || stage.Received != 0 {
		return errors.New("PP 草稿已撤销")
	}
	if err = os.Rename(file, stage.Path); err != nil {
		return err
	}
	stage.Received = output.Size
	stage.ExpectedSHA256 = output.SHA256
	return nil
}
