package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
)

// Called with a.mu held. A proposal records the configured binding, never a
// model-supplied absolute destination or an empty-path /context fallback.
func (a *App) proposalSourceLocked(sourceID string) (Source, string, error) {
	src, ok := a.findSource(sourceID)
	if sourceID == systemDocsSource && strings.TrimSpace(a.wsConfig.Docs.Path) == "" {
		return Source{}, "", errors.New("请先在工作空间中配置自动系统文档目录")
	}
	if !ok || !src.RW || !sourceAIVisible(src, a.wsID()) {
		return Source{}, "", errors.New("引用来源对当前工作区不可见或不可写")
	}
	if src.Type != "local" && src.Type != "skill" && src.Type != "workspace-sftp" && src.Type != "sftp" && src.Type != "relay" && src.Type != "pp365" {
		return Source{}, "", errors.New("该类型引用不支持文件写入")
	}
	if sourceID == systemDocsSource {
		src.Config.Path = a.wsConfig.Docs.Path
	}
	if src.Type != "pp365" && strings.TrimSpace(src.Config.Path) == "" {
		return Source{}, "", errors.New("引用目录未配置，不能使用默认回退目录写入")
	}
	if src.Type == "workspace-sftp" {
		src.Config.Path = a.workspaceRemoteConfiguredDir(src.Config.Path)
	}
	binding := hash([]byte(a.wsID() + "\x00" + markdownSourceIdentity(src)))
	if src.Type == "relay" {
		digest, err := a.relayCredentialDigestLocked(src.ID)
		if err != nil {
			return Source{}, "", err
		}
		binding = hash([]byte(binding + digest))
	}
	return src, binding, nil
}

func sourceVersionKey(source, p string) string { return source + "\x00" + path.Clean(p) }
func sourceProposalPath(src Source, p string) string {
	if src.Type == "pp365" {
		return "pp365:" + src.ID + "/" + p
	}
	target := path.Join(src.Config.Path, p)
	if src.Type == "sftp" {
		target = src.Config.Username + "@" + src.Config.Host + ":" + target
	}
	return target
}

func hasDocumentChanges(files []Change) bool {
	for _, f := range files {
		if f.Source != "" || f.Project != nil {
			return true
		}
	}
	return false
}
func proposalDisplayPath(f Change) string {
	if f.Source == systemDocsSource {
		return "自动系统文档 / " + f.Path + "（" + f.TargetPath + "）"
	}
	if f.Source != "" {
		return "引用（" + f.Source + "） / " + f.Path + "（" + f.TargetPath + "）"
	}
	return f.Path
}

type proposalTarget struct {
	relayCredential string
	root            *os.Root
	owned           bool
	remote          string
	generation      uint64
	identity        string
	source          Source
	socket          string
	noSymlinks      bool
}

func (t proposalTarget) close() {
	if t.owned && t.root != nil {
		t.root.Close()
	}
}
func (a *App) proposalTargetLocked(f Change) (proposalTarget, error) {
	if err := safePath(f.Path); err != nil {
		return proposalTarget{}, err
	}
	if f.Source == "" {
		if f.Binding != "" || f.TargetPath != "" {
			return proposalTarget{}, errors.New("工作目录提案不能指定文档绑定")
		}
		if a.workspaceMode() == "ssh" {
			if f.NoSymlinks {
				return proposalTarget{}, errors.New("文件绑定提案仅支持本地工作区")
			}
			return proposalTarget{remote: a.wsConfig.Workspace.Path, socket: sshControlSocket, generation: a.sshSessionGeneration(sshControlSocket), identity: "workspace:" + a.wsID()}, nil
		}
		return proposalTarget{root: a.workspace, identity: "workspace:" + a.wsID(), noSymlinks: f.NoSymlinks}, nil
	}
	src, binding, err := a.proposalSourceLocked(f.Source)
	if err != nil {
		return proposalTarget{}, err
	}
	if binding != f.Binding || sourceProposalPath(src, f.Path) != f.TargetPath {
		return proposalTarget{}, errors.New("自动系统文档绑定已变化，请重新生成提案")
	}
	if src.Type == "pp365" {
		if f.Path != src.Config.PPFile {
			return proposalTarget{}, errors.New("pp365 引用仅包含配置的项目文件")
		}
		return proposalTarget{source: src, identity: markdownSourceIdentity(src)}, nil
	}
	if src.Type == "relay" {
		digest, err := a.relayCredentialDigestLocked(src.ID)
		return proposalTarget{source: src, identity: markdownSourceIdentity(src), relayCredential: digest}, err
	}
	if src.Type == "sftp" {
		return proposalTarget{source: src, socket: sourceSocket(src.ID), generation: a.sshSessionGeneration(sourceSocket(src.ID)), identity: markdownSourceIdentity(src)}, nil
	}
	if src.Type == "workspace-sftp" {
		return proposalTarget{remote: src.Config.Path, socket: sshControlSocket, generation: a.sshSessionGeneration(sshControlSocket), identity: markdownSourceIdentity(src)}, nil
	}
	root, err := a.localSourceRoot(src)
	return proposalTarget{root: root, owned: true, identity: markdownSourceIdentity(src)}, err
}
func (a *App) readProposalTarget(t proposalTarget, p string) ([]byte, error) {
	if t.source.Type == "pp365" {
		b, _, err := a.readPP365(context.Background(), t.source, p, maxExternalTextFile)
		return b, err
	}
	if t.source.Type == "relay" {
		return a.relayReadSource(relayExpectedContext(context.Background(), t.relayCredential), t.source, p, 0)
	}
	if t.root != nil {
		if t.noSymlinks {
			return readBoundText(t.root, p)
		}
		return readText(t.root, p)
	}
	if t.source.ID != "" {
		return a.sftpReadSourceExpected(t.source, p, &t.generation)
	}
	return a.sftpReadAtGeneration(pathJoinRemote(t.remote, p), t.generation)
}

// A writable source can supply a Markdown proposal baseline only through the
// same pinned target that approval and application use. Read-only sources
// continue through the ordinary reference reader.
func (a *App) readMarkdownProposalWindow(task *Task, source, p string, offset, limit int64) (streamedTextWindow, string, error) {
	if err := safePath(p); err != nil {
		return streamedTextWindow{}, "", err
	}
	a.mu.Lock()
	src, binding, err := a.proposalSourceLocked(source)
	if err != nil || task.WorkspaceID != "" && task.WorkspaceID != a.wsID() {
		a.mu.Unlock()
		return streamedTextWindow{}, "", nil
	}
	target, err := a.proposalTargetLocked(Change{Path: p, Source: source, Binding: binding, TargetPath: sourceProposalPath(src, p)})
	a.mu.Unlock()
	if err != nil {
		return streamedTextWindow{}, "", err
	}
	defer target.close()
	if target.root != nil {
		window, err := readTextWindowWithOpener(p, target.root.Open, 0, 0, true, offset, limit)
		return window, binding, err
	}
	raw, err := a.readProposalTarget(target, p)
	if err != nil {
		return streamedTextWindow{}, "", err
	}
	window, err := streamTextWindow(p, bytes.NewReader(raw), 0, 0, true, offset, limit)
	return window, binding, err
}

func (a *App) writeProposalTarget(t proposalTarget, f Change) error {
	if t.source.Type == "pp365" {
		current, version, err := a.readPP365(context.Background(), t.source, f.Path, maxExternalTextFile)
		if err != nil {
			return err
		}
		if err = proposalVersion(current, nil, f); err != nil {
			return err
		}
		if _, err = a.writePP365(context.Background(), t.source, f.Path, version, []byte(f.Content)); err != nil {
			return err
		}
		actual, _, err := a.readPP365Text(context.Background(), t.source, f.Path, maxExternalTextFile, true)
		if err != nil || hash(actual) != hash([]byte(f.Content)) {
			return &documentReadbackError{errors.New("pp365 文件已写入，读回尚未确认，请重新打开核对")}
		}
		return nil
	}
	return a.withMarkdownHistory(t.identity, f.Path, []byte(f.Content), func(p string) ([]byte, error) { return a.readProposalTarget(t, p) }, func() error {
		if t.root != nil {
			if t.noSymlinks {
				return putBoundText(t.root, f.Path, []byte(f.Content))
			}
			return putText(t.root, f.Path, []byte(f.Content))
		}
		if t.source.Type == "relay" {
			return a.relayWriteSourceContext(relayExpectedContext(context.Background(), t.relayCredential), t.source, f.Path, []byte(f.Content), false)
		}
		if t.source.ID != "" {
			return a.sftpWriteSourceExpected(t.source, f.Path, []byte(f.Content), &t.generation)
		}
		return a.sftpWriteAtGeneration(pathJoinRemote(t.remote, f.Path), []byte(f.Content), t.generation)
	})
}

type documentReadbackError struct{ error }

func proposalVersion(b []byte, err error, f Change) error {
	if err == nil {
		if hash(b) != f.BaseHash {
			return errors.New("文件已改变，请重新生成提案")
		}
		return nil
	}
	if f.BaseHash == "" && (errors.Is(err, os.ErrNotExist) || isSFTPNotExistErr(err)) {
		return nil
	}
	return fmt.Errorf("无法确认文件版本: %w", err)
}

func (a *App) recordDocumentProposal(task *Task, versions map[string]Change, source, p, content string, purpose *approvalPurpose) (string, error) {
	if err := safePath(p); err != nil {
		return "", err
	}
	p = path.Clean(p)
	if p == "." {
		return "", errors.New("无效路径")
	}
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if task.WorkspaceID != "" && task.WorkspaceID != a.wsID() {
		return "", errors.New("工作区已切换，请重新生成提案")
	}
	src, binding, err := a.proposalSourceLocked(source)
	if err != nil {
		return "", err
	}
	f := Change{Path: p, Source: source, Binding: binding, TargetPath: sourceProposalPath(src, p), Content: content, ApprovalPurpose: purpose}
	key := sourceVersionKey(binding, p)
	if task.restoredOutputLimitReads[key] && task.WorkspaceRev != a.wsRevision {
		return "", errors.New("工作区已变化，请用同一来源的 read_file 重新完整读取后再生成提案")
	}
	v, found := task.readSnapshots[key]
	if !found {
		v = versions[sourceVersionKey(source, p)]
	}
	f.BaseHash = v.BaseHash
	f.Before = v.Before
	target, err := a.proposalTargetLocked(f)
	if err != nil {
		return "", err
	}
	defer target.close()
	revision := a.wsRevision
	a.mu.Unlock()
	b, readErr := a.readProposalTarget(target, p)
	a.mu.Lock()
	_, currentBinding, bindingErr := a.proposalSourceLocked(source)
	if revision != a.wsRevision || bindingErr != nil || currentBinding != binding {
		return "", errors.New("工作空间配置已变化，请重新生成提案")
	}
	if readErr == nil && f.BaseHash == "" {
		if markdownAttachmentPath(p) {
			return "", fmt.Errorf("%s：请先用同一来源的 read_file 完整读取现有 Markdown（大文件请继续读取剩余字节），或附加现有文档后再生成修改", p)
		}
		return "", fmt.Errorf("%s：请先附加现有文档后再生成修改", p)
	}
	if err = proposalVersion(b, readErr, f); err != nil {
		return "", fmt.Errorf("%s: %w", p, err)
	}
	index := -1
	for i, old := range task.Files {
		if old.Source == source && old.Path == p {
			index = i
		}
	}
	if index >= 0 {
		task.Files[index] = f
	} else {
		task.Files = append(task.Files, f)
	}
	link := (&url.URL{Path: "/sources/" + f.Source + "/" + f.Path}).EscapedPath()
	return "已生成文件修改提案：" + proposalDisplayPath(f) + "（审批后才写入；请使用相同 source 的 read_file 读取）。答复中请原样使用此来源链接，不要改成工作区相对路径：[应用后打开文件](<" + link + ">)", nil
}

// An explicit configured local document binding is eligible for independent
// review; remote targets and original-file replacement remain manual.
func (a *App) newProposalTargetEligibleLocked(f Change) bool {
	t, err := a.proposalTargetLocked(f)
	if err != nil {
		return false
	}
	defer t.close()
	check := checkVersion
	if t.noSymlinks {
		check = checkBoundVersion
	}
	return t.root != nil && check(t.root, f.Path, "") == nil
}
func (a *App) readAppliedProposalLocked(task *Task, f Change) ([]byte, error) {
	if f.Project != nil {
		return nil, errors.New("请通过 pp_open 按需读取项目")
	}
	f.NoSymlinks = pwChangeNoSymlinks(task, f)
	t, err := a.proposalTargetLocked(f)
	if err != nil {
		return nil, err
	}
	defer t.close()
	if t.source.Type == "pp365" && f.VerifiedHash != "" && f.VerifiedHash == hash([]byte(f.Content)) {
		// The remote bytes were read back after the approved write. Do not do
		// network I/O while the caller holds the application lock.
		return []byte(f.Content), nil
	}
	if t.root == nil {
		return nil, errors.New("远程文档未进行本地字节读回验证")
	}
	return a.readProposalTarget(t, f.Path)
}

// Enters/returns with a.mu and filesMu held. Pin all local roots and remote
// generations, validate all originals before the first write, and persist each
// successful file independently so a partial failure can be retried safely.
func (a *App) applyDocumentProposalLocked(w http.ResponseWriter, r *http.Request, s *Session, task *Task) {
	files := append([]Change(nil), task.Files...)
	revision, workspace := a.wsRevision, a.wsID()
	targets := make([]proposalTarget, len(files))
	defer func() {
		for _, t := range targets {
			t.close()
		}
	}()
	current := func() error {
		found := false
		for _, run := range s.Runs {
			if run == task {
				found = true
				break
			}
		}
		if !found || a.wsRevision != revision || a.wsID() != workspace || a.sessionLocked(s.ID) != s || s.Deleted || task.Status != "awaiting_approval" || len(task.Files) != len(files) {
			return errors.New("工作空间配置或任务状态已变化")
		}
		if sandboxMode(a.settings.SandboxMode) == "read-only" || sessionApprovalDenies(s.ApprovalMode) {
			return errors.New("只读沙箱不能写入")
		}
		for i, t := range targets {
			if !files[i].Applied && t.root == nil && t.source.Type != "pp365" && t.identity != "" && a.sshSessionGeneration(t.socket) != t.generation {
				return errors.New("远程连接已变化")
			}
		}
		for i, f := range files {
			if task.Files[i] != f {
				return errors.New("文件提案已变化")
			}
			if f.Source != "" {
				src, binding, err := a.proposalSourceLocked(f.Source)
				if err != nil {
					return err
				}
				if binding != f.Binding || sourceProposalPath(src, f.Path) != f.TargetPath {
					return errors.New("自动系统文档绑定已变化")
				}
			}
		}
		return nil
	}
	for i, f := range files {
		if f.Applied {
			continue
		}
		t, err := a.proposalTargetLocked(f)
		if err == nil && pwChangeNoSymlinks(task, f) {
			t.noSymlinks = true
			if t.root == nil {
				err = errors.New("文件绑定提案仅支持本地工作区")
			}
		}
		if err != nil {
			fail(w, 409, err)
			return
		}
		targets[i] = t
		a.mu.Unlock()
		if f.Project != nil {
			err = a.checkProjectProposal(r.Context(), t, f)
		} else {
			b, readErr := a.readProposalTarget(t, f.Path)
			err = proposalVersion(b, readErr, f)
		}
		a.mu.Lock()
		if err == nil {
			err = current()
		}
		if err != nil {
			fail(w, 409, fmt.Errorf("%s: %w", proposalDisplayPath(f), err))
			return
		}
	}
	for i, f := range files {
		if f.Applied {
			continue
		}
		if err := current(); err != nil {
			fail(w, 409, err)
			return
		}
		// filesMu serializes approvals. Expose only the file being published,
		// never proposed bytes, task text or an unapproved change.
		a.workbenchWrites.applying = workbenchWriteTarget{revision, f.Source, f.Path}
		a.mu.Unlock()
		var writeErr error
		var verifiedVersion string
		if f.Project != nil {
			verifiedVersion, writeErr = a.writeProjectProposal(r.Context(), targets[i], f, current)
		} else {
			writeErr = a.writeProposalTarget(targets[i], f)
		}
		if writeErr == nil && f.Project == nil && targets[i].root != nil && isProjectPath(f.Path) {
			if st, err := targets[i].root.Stat(f.Path); err == nil {
				a.noteFileWrite(workbenchWriteTarget{revision, f.Source, f.Path}, fileMarker(st), hash([]byte(f.Content)))
			}
		}
		a.mu.Lock()
		a.workbenchWrites.applying = workbenchWriteTarget{}
		if i >= len(task.Files) || task.Files[i] != f {
			fail(w, 409, errors.New("保存期间文件提案已变化，请检查文件状态"))
			return
		}
		var afterWrite *markdownPostWriteError
		var readback *documentReadbackError
		if writeErr != nil {
			if errors.As(writeErr, &afterWrite) || errors.As(writeErr, &readback) {
				task.Files[i].Applied = true
				files[i].Applied = true
			}
			task.Error = "部分应用失败: " + writeErr.Error()
			_ = a.save(s)
			fail(w, 500, errors.New(task.Error))
			return
		}
		task.Files[i].Applied = true
		if f.Project != nil {
			task.Files[i].VerifiedVersion, files[i].VerifiedVersion = verifiedVersion, verifiedVersion
			task.Files[i].VerifiedHash = f.Project.SHA256
			files[i].VerifiedHash = f.Project.SHA256
		} else if targets[i].source.Type == "pp365" {
			task.Files[i].VerifiedHash = hash([]byte(f.Content))
			files[i].VerifiedHash = task.Files[i].VerifiedHash
		}
		files[i].Applied = true
		validationErr := current()
		saveErr := a.save(s)
		if saveErr == nil && f.Project != nil {
			os.Remove(a.projectBlob(f.Project.ID))
		}
		if validationErr != nil {
			fail(w, 409, fmt.Errorf("文件已写入，后续应用已停止: %w", validationErr))
			return
		}
		if saveErr != nil {
			fail(w, 500, saveErr)
			return
		}
	}
	task.Applied = true
	a.finalizeProposalDeliveryLocked(task)
	task.Status = "completed"
	task.Error = ""
	s.Checked = false
	if err := a.save(s); err != nil {
		fail(w, 500, err)
		return
	}
	jsonOut(w, 200, task)
}
