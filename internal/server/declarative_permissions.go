package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	declarativePermissionVersion = 1
	declarativePermissionManaged = "managed"
	declarativePermissionProject = "project"
	declarativePermissionUser    = "user"
)

type DeclarativeRule struct {
	ID        string   `json:"id"`
	Decision  string   `json:"decision"`
	Tool      string   `json:"tool"`
	Workspace string   `json:"workspace,omitempty"`
	Paths     []string `json:"paths,omitempty"`
	Commands  []string `json:"commands,omitempty"`
	ExpiresAt string   `json:"expiresAt,omitempty"`
	Source    string   `json:"source,omitempty"`
}

type declarativePermissionFile struct {
	Version  int               `json:"version"`
	Revision uint64            `json:"revision,omitempty"`
	Rules    []DeclarativeRule `json:"rules"`
}

type declarativePermissionMatch struct {
	Rule  DeclarativeRule
	Index int
}

var declarativeRuleIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func declarativeSourceRank(source string) int {
	switch source {
	case declarativePermissionManaged:
		return 3
	case declarativePermissionProject:
		return 2
	case declarativePermissionUser:
		return 1
	default:
		return 0
	}
}

func readDeclarativePermissionFile(name, source string) (declarativePermissionFile, error) {
	body, err := os.ReadFile(name)
	if errors.Is(err, os.ErrNotExist) {
		return declarativePermissionFile{Version: declarativePermissionVersion, Rules: []DeclarativeRule{}}, nil
	}
	if err != nil {
		return declarativePermissionFile{}, err
	}
	if len(body) > 96<<10 {
		return declarativePermissionFile{}, errors.New("权限规则文件超过 96 KiB")
	}
	var file declarativePermissionFile
	if err := json.Unmarshal(body, &file); err != nil {
		return declarativePermissionFile{}, fmt.Errorf("权限规则 JSON 无效：%w", err)
	}
	if err := validateDeclarativePermissionFile(file, source); err != nil {
		return declarativePermissionFile{}, err
	}
	for i := range file.Rules {
		file.Rules[i].Source = source
	}
	return file, nil
}

func validateDeclarativePermissionFile(file declarativePermissionFile, source string) error {
	if file.Version != declarativePermissionVersion {
		return fmt.Errorf("不支持的权限规则版本 %d", file.Version)
	}
	if len(file.Rules) > 200 {
		return errors.New("每个来源最多 200 条权限规则")
	}
	seen := map[string]bool{}
	for _, rule := range file.Rules {
		if !declarativeRuleIDPattern.MatchString(rule.ID) {
			return fmt.Errorf("权限规则 ID %q 无效", rule.ID)
		}
		if seen[rule.ID] {
			return fmt.Errorf("权限规则 ID %q 重复", rule.ID)
		}
		seen[rule.ID] = true
		if rule.Decision != "allow" && rule.Decision != "ask" && rule.Decision != "deny" {
			return fmt.Errorf("规则 %s 的 decision 必须为 allow、ask 或 deny", rule.ID)
		}
		if rule.Tool == "" || rule.Tool == "*" || strings.ContainsAny(rule.Tool, " \t\r\n") {
			return fmt.Errorf("规则 %s 必须指定一个精确工具名", rule.ID)
		}
		if len(rule.Paths) > 32 || len(rule.Commands) > 32 {
			return fmt.Errorf("规则 %s 的匹配项过多", rule.ID)
		}
		for _, pattern := range rule.Paths {
			if err := validatePermissionGlob(pattern); err != nil {
				return fmt.Errorf("规则 %s 的文件 glob 无效：%w", rule.ID, err)
			}
		}
		for _, prefix := range rule.Commands {
			if err := validateCommandPrefix(prefix); err != nil {
				return fmt.Errorf("规则 %s 的命令前缀无效：%w", rule.ID, err)
			}
		}
		if rule.Decision == "allow" && rule.Tool == "run_shell" && len(rule.Commands) == 0 {
			return fmt.Errorf("规则 %s：run_shell allow 必须限定命令前缀，不接受宽泛 shell 授权", rule.ID)
		}
		if rule.Decision == "allow" && rule.Tool == "write_file" && len(rule.Paths) == 0 {
			return fmt.Errorf("规则 %s：write_file allow 必须限定文件 glob", rule.ID)
		}
		if rule.ExpiresAt != "" {
			if _, err := time.Parse(time.RFC3339Nano, rule.ExpiresAt); err != nil {
				return fmt.Errorf("规则 %s 的 expiresAt 无效", rule.ID)
			}
		}
	}
	return nil
}

func validatePermissionGlob(pattern string) error {
	if pattern == "" || len(pattern) > 256 || strings.HasPrefix(pattern, "/") || strings.Contains(pattern, "\\") {
		return errors.New("glob 必须是 1–256 字节的相对路径")
	}
	for _, segment := range strings.Split(pattern, "/") {
		if segment == ".." {
			return errors.New("glob 不能包含 ..")
		}
		if segment != "**" {
			if _, err := path.Match(segment, "probe"); err != nil {
				return err
			}
		}
	}
	return nil
}

func permissionGlobMatch(pattern, name string) bool {
	pattern, name = path.Clean(pattern), path.Clean(name)
	if safePath(name) != nil {
		return false
	}
	var match func([]string, []string) bool
	match = func(patterns, segments []string) bool {
		if len(patterns) == 0 {
			return len(segments) == 0
		}
		if patterns[0] == "**" {
			if match(patterns[1:], segments) {
				return true
			}
			return len(segments) > 0 && match(patterns, segments[1:])
		}
		if len(segments) == 0 {
			return false
		}
		ok, err := path.Match(patterns[0], segments[0])
		return err == nil && ok && match(patterns[1:], segments[1:])
	}
	return match(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func validateCommandPrefix(prefix string) error {
	prefix = strings.TrimSpace(prefix)
	if prefix == "" || len(prefix) > 256 || strings.ContainsAny(prefix, "\r\n") {
		return errors.New("命令前缀必须为单行 1–256 字节")
	}
	if !declarativeSimpleCommand(prefix) {
		return errors.New("命令前缀不能包含管道、重定向、命令替换或复合命令")
	}
	return nil
}

func declarativeSimpleCommand(command string) bool {
	return !strings.ContainsAny(command, "&;|`<>$(){}[]\r\n") && !strings.Contains(command, "\\")
}

func commandPrefixMatch(prefix, command string) bool {
	prefixFields := strings.Fields(prefix)
	commandFields := strings.Fields(command)
	if len(prefixFields) == 0 || len(commandFields) < len(prefixFields) {
		return false
	}
	for i := range prefixFields {
		if prefixFields[i] != commandFields[i] {
			return false
		}
	}
	return true
}

func (a *App) declarativeUserPath() string {
	return filepath.Join(a.dataPath, "config", "permissions.json")
}
func (a *App) declarativeManagedPath() string {
	return filepath.Join(a.dataPath, "config", "managed-permissions.json")
}

func (a *App) projectDeclarativeRulesLocked() ([]DeclarativeRule, error) {
	body, err := a.readProjectInstructionFile(".aide/permissions.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var file declarativePermissionFile
	if err := json.Unmarshal(body, &file); err != nil {
		return nil, fmt.Errorf("项目权限规则 JSON 无效：%w", err)
	}
	if err := validateDeclarativePermissionFile(file, declarativePermissionProject); err != nil {
		return nil, err
	}
	for i := range file.Rules {
		file.Rules[i].Source = declarativePermissionProject
	}
	if !a.currentWorkspaceTrusted() {
		filtered := make([]DeclarativeRule, 0, len(file.Rules))
		for _, rule := range file.Rules {
			// Before trust a project may tighten access, but cannot grant itself
			// automatic allowances. ask rules still result in the normal approval.
			if rule.Decision != "allow" {
				filtered = append(filtered, rule)
			}
		}
		return filtered, nil
	}
	return file.Rules, nil
}

func (a *App) loadRootProjectConfiguration() ([]ContextSection, error, []DeclarativeRule, error) {
	a.workspaceConfigMu.RLock()
	defer a.workspaceConfigMu.RUnlock()
	sections, instructionErr := a.projectInstructionSections([]string{"."})
	rules, permissionErr := a.projectDeclarativeRulesLocked()
	return sections, instructionErr, rules, permissionErr
}

func (a *App) declarativeRules(task *Task) ([]DeclarativeRule, error) {
	managed, err := readDeclarativePermissionFile(a.declarativeManagedPath(), declarativePermissionManaged)
	if err != nil {
		return nil, fmt.Errorf("管理级权限规则加载失败：%w", err)
	}
	user, err := readDeclarativePermissionFile(a.declarativeUserPath(), declarativePermissionUser)
	if err != nil {
		return nil, fmt.Errorf("用户级权限规则加载失败：%w", err)
	}
	if task != nil && task.ProjectPermissionError != "" {
		return nil, errors.New(task.ProjectPermissionError)
	}
	rules := make([]DeclarativeRule, 0, len(managed.Rules)+len(user.Rules)+len(taskProjectRules(task)))
	rules = append(rules, managed.Rules...)
	rules = append(rules, taskProjectRules(task)...)
	rules = append(rules, user.Rules...)
	return rules, nil
}

func taskProjectRules(task *Task) []DeclarativeRule {
	if task == nil {
		return nil
	}
	return task.ProjectPermissionRules
}

func permissionTarget(args map[string]any) (string, string) {
	file, _ := args["path"].(string)
	command, _ := args["command"].(string)
	return path.Clean(strings.TrimSpace(file)), strings.TrimSpace(command)
}

func declarativeRuleMatches(rule DeclarativeRule, task *Task, tool string, args map[string]any, now time.Time) bool {
	if rule.Tool != tool || rule.Workspace != "" && (task == nil || rule.Workspace != task.WorkspaceID) {
		return false
	}
	if rule.ExpiresAt != "" {
		expires, err := time.Parse(time.RFC3339Nano, rule.ExpiresAt)
		if err != nil || !now.Before(expires) {
			return false
		}
	}
	file, command := permissionTarget(args)
	if len(rule.Paths) > 0 {
		if file == "" || file == "." {
			return false
		}
		matched := false
		for _, pattern := range rule.Paths {
			if permissionGlobMatch(pattern, file) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(rule.Commands) > 0 {
		if tool != "run_shell" || command == "" {
			return false
		}
		matched := false
		for _, prefix := range rule.Commands {
			if commandPrefixMatch(prefix, command) {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

func selectDeclarativeRule(rules []DeclarativeRule, task *Task, tool string, args map[string]any, now time.Time) (declarativePermissionMatch, bool) {
	matches := make([]declarativePermissionMatch, 0)
	for index, rule := range rules {
		if declarativeRuleMatches(rule, task, tool, args, now) {
			matches = append(matches, declarativePermissionMatch{Rule: rule, Index: index})
		}
	}
	if len(matches) == 0 {
		return declarativePermissionMatch{}, false
	}
	for _, match := range matches {
		if match.Rule.Decision == "deny" {
			return match, true
		}
	}
	best := matches[0]
	for _, match := range matches[1:] {
		bestRank, rank := declarativeSourceRank(best.Rule.Source), declarativeSourceRank(match.Rule.Source)
		if rank > bestRank || rank == bestRank && best.Rule.Decision == "allow" && match.Rule.Decision == "ask" {
			best = match
		}
	}
	return best, true
}

func (a *App) evaluateDeclarativePermission(task *Task, callID, tool string, args map[string]any) (DeclarativeRule, error) {
	rules, err := a.declarativeRules(task)
	if err != nil {
		return DeclarativeRule{}, err
	}
	match, ok := selectDeclarativeRule(rules, task, tool, args, time.Now())
	if !ok {
		return DeclarativeRule{}, nil
	}
	rule := match.Rule
	if rule.Decision == "allow" && tool == "run_shell" {
		command, _ := args["command"].(string)
		if !declarativeSimpleCommand(strings.TrimSpace(command)) || approvalCommandProtected(command) {
			rule.Decision = "ask"
		}
	}
	if err := a.approvalAudit.append(approvalAuditEntry{Action: "declarative_permission_match", SessionID: taskParentSessionID(task), Mode: rule.Decision, Detail: fmt.Sprintf("source=%s rule=%s tool=%s call=%s workspace=%s targetSHA256=%s", rule.Source, rule.ID, tool, callID, taskWorkspaceID(task), approvalFingerprint(tool+"\x00"+fmt.Sprint(args)))}); err != nil {
		return DeclarativeRule{}, fmt.Errorf("权限规则命中审计写入失败，操作未执行：%w", err)
	}
	return rule, nil
}

func taskWorkspaceID(task *Task) string {
	if task == nil {
		return ""
	}
	return task.WorkspaceID
}
func taskParentSessionID(task *Task) string {
	if task == nil {
		return ""
	}
	if task.ParentSessionID != "" {
		return task.ParentSessionID
	}
	return task.ChildSessionID
}

func (a *App) approveDeclarativeShell(task *Task, rule DeclarativeRule, command string, purpose *approvalPurpose) (bool, error) {
	if rule.Decision != "allow" || task == nil || task.FileAppliedFrom != "" {
		return false, nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if sessionApprovalDenies(a.taskSessionApprovalModeLocked(task)) || sandboxMode(a.settings.SandboxMode) == "read-only" {
		return false, nil
	}
	receipt := ApprovalReview{Command: command, Status: "approved", Reason: rule.Source + "/" + rule.ID, At: time.Now().UTC().Format(time.RFC3339Nano), Source: "declarative", Kind: "shell", Workspace: task.WorkspaceID, Root: task.AgentRoot, Fingerprint: approvalFingerprint(command), Purpose: cleanApprovalPurpose(purpose)}
	if err := a.persistApprovalReceiptLocked(task, receipt); err != nil {
		return false, err
	}
	return true, nil
}

type declarativePermissionContextKey struct{}

func declarativePermissionFromContext(ctx context.Context) (DeclarativeRule, bool) {
	rule, ok := ctx.Value(declarativePermissionContextKey{}).(DeclarativeRule)
	return rule, ok && rule.ID != ""
}

func (a *App) checkDeclarativeToolPermission(ctx context.Context, task *Task, call ToolCall, args map[string]any) (context.Context, bool, string) {
	if call.Function.Name == "run_shell" {
		return ctx, true, ""
	}
	rule, err := a.evaluateDeclarativePermission(task, call.ID, call.Function.Name, args)
	if err != nil {
		return ctx, false, err.Error()
	}
	if rule.ID == "" {
		return ctx, true, ""
	}
	if rule.Decision == "deny" {
		return ctx, false, fmt.Sprintf("声明式权限规则 %s（%s）拒绝了工具 %s；操作未执行。", rule.ID, rule.Source, call.Function.Name)
	}
	ctx = context.WithValue(ctx, declarativePermissionContextKey{}, rule)
	if rule.Decision == "ask" && call.Function.Name != "write_file" {
		question, _ := json.Marshal(map[string]any{"question": "声明式权限规则 " + rule.ID + " 要求审批工具 " + call.Function.Name + "；仅本次确认，不保存长期授权。", "type": "confirm", "approvalKind": "tool", "tool": call.Function.Name, "callId": call.ID})
		if answer := a.awaitUserAnswer(ctx, task, question); answer != "确认" {
			return ctx, false, "用户未批准声明式权限规则要求的工具调用；操作未执行。"
		}
	}
	return ctx, true, ""
}

func (a *App) applyDeclarativeFiles(task *Task) bool {
	a.mu.Lock()
	if task == nil || task.Status != "awaiting_approval" || len(task.Files) == 0 || task.FileAudit != nil || task.FileAppliedFrom != "" {
		a.mu.Unlock()
		return false
	}
	files := append([]Change(nil), task.Files...)
	s := a.approvalSessionLocked(task)
	a.mu.Unlock()
	if s == nil || s.Deleted {
		return false
	}
	matched := false
	for _, file := range files {
		if file.Source != "" {
			return false
		}
		args := map[string]any{"path": file.Path}
		rule, err := a.evaluateDeclarativePermission(task, task.ID, "write_file", args)
		if err != nil || rule.Decision == "deny" {
			reason := "声明式权限规则拒绝了文件应用"
			if err != nil {
				reason = err.Error()
			}
			a.mu.Lock()
			task.Status, task.Error = "failed", reason
			_ = a.save(s)
			a.mu.Unlock()
			return true
		}
		if rule.Decision != "allow" {
			return false
		}
		matched = true
	}
	if !matched {
		return false
	}
	r, _ := http.NewRequest(http.MethodPost, "/", nil)
	r.SetPathValue("id", s.ID)
	r.SetPathValue("run", task.ID)
	w := &approvalApplyResult{header: make(http.Header)}
	a.applyTaskGuarded(w, r, func(current *Task) error {
		if current != task || a.sessionLocked(s.ID) != s || s.Deleted || len(current.Files) != len(files) {
			return errors.New("声明式权限应用前任务已变化")
		}
		ruleIDs := make([]string, 0, len(files))
		for i, file := range files {
			if current.Files[i] != file {
				return errors.New("声明式权限应用前提案已变化")
			}
			rule, err := a.evaluateDeclarativePermission(current, current.ID, "write_file", map[string]any{"path": file.Path})
			if err != nil {
				return err
			}
			if rule.Decision != "allow" {
				return errors.New("声明式权限规则已变化，文件不再自动应用")
			}
			ruleIDs = append(ruleIDs, rule.Source+"/"+rule.ID)
		}
		receipt := ApprovalReview{Command: "write_file: declarative rules", Status: "approved", Reason: strings.Join(ruleIDs, ","), At: time.Now().UTC().Format(time.RFC3339Nano), Source: "declarative", Kind: "files", Workspace: current.WorkspaceID, Root: current.AgentRoot, Fingerprint: approvalFingerprint(approvalFilesFingerprint(current.Files)), FilePurposes: proposedFilePurposes(current.Files)}
		return a.persistApprovalReceiptLocked(current, receipt)
	})
	if w.status != http.StatusOK {
		log.Printf("declarative file apply deferred: status=%d error=%s", w.status, strings.TrimSpace(w.body.String()))
		a.mu.Lock()
		if task.Status == "awaiting_approval" {
			task.ApprovalState = "manual"
			_ = a.save(s)
		}
		a.mu.Unlock()
	}
	a.broadcastSessionsChanged(s.ID)
	return true
}

func (a *App) declarativePermissionsAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		managed, managedErr := readDeclarativePermissionFile(a.declarativeManagedPath(), declarativePermissionManaged)
		user, userErr := readDeclarativePermissionFile(a.declarativeUserPath(), declarativePermissionUser)
		a.workspaceConfigMu.RLock()
		project, projectErr := a.projectDeclarativeRulesLocked()
		a.workspaceConfigMu.RUnlock()
		if err := errors.Join(managedErr, userErr, projectErr); err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		rules := append(append(append([]DeclarativeRule{}, managed.Rules...), project...), user.Rules...)
		jsonOut(w, http.StatusOK, map[string]any{"version": declarativePermissionVersion, "userRevision": user.Revision, "rules": rules})
	case http.MethodPut:
		var input declarativePermissionFile
		r.Body = http.MaxBytesReader(w, r.Body, 96<<10)
		if err := decode(w, r, &input); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		current, err := readDeclarativePermissionFile(a.declarativeUserPath(), declarativePermissionUser)
		if err != nil {
			fail(w, http.StatusConflict, err)
			return
		}
		if input.Revision != current.Revision {
			fail(w, http.StatusConflict, errors.New("用户权限规则已变化，请重新读取"))
			return
		}
		input.Version = declarativePermissionVersion
		if err := validateDeclarativePermissionFile(input, declarativePermissionUser); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		for i := range input.Rules {
			if input.Rules[i].ExpiresAt != "" {
				deadline, err := validateApprovalExpiry(input.Rules[i].ExpiresAt)
				if err != nil {
					fail(w, http.StatusBadRequest, fmt.Errorf("规则 %s：%w", input.Rules[i].ID, err))
					return
				}
				input.Rules[i].ExpiresAt = deadline
			}
			input.Rules[i].Source = ""
		}
		input.Revision++
		if err := os.MkdirAll(filepath.Dir(a.declarativeUserPath()), 0o700); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		if err := atomicJSON(a.declarativeUserPath(), input); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		jsonOut(w, http.StatusOK, map[string]any{"ok": true, "userRevision": input.Revision})
	default:
		fail(w, http.StatusMethodNotAllowed, errors.New("method not allowed"))
	}
}
