package server

import (
	"archive/zip"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPythonDependencyToolExposed(t *testing.T) {
	encoded, err := json.Marshal(builtinTools)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"name":"install_python_dependencies"`) ||
		!strings.Contains(string(encoded), `"localPaths"`) || !strings.Contains(string(encoded), `"packages"`) ||
		!strings.Contains(string(encoded), `"targetDir"`) || !strings.Contains(string(encoded), `"venvDir"`) ||
		!strings.Contains(string(encoded), `"pythonVersion"`) || !strings.Contains(string(encoded), `"timeoutSec"`) {
		t.Fatal("Python dependency tool or its venv, version, timeout and online/offline inputs are not exposed")
	}
}

func TestModelLedDependencySelfRecoveryInstruction(t *testing.T) {
	for _, want := range []string{"install_python_dependencies", "pythonVersion", "venvDir", "实际 import", "不得把可安装依赖当作最终阻塞"} {
		if !strings.Contains(modelLedInstruction, want) {
			t.Errorf("模型依赖自救提示缺少 %q", want)
		}
	}
}

func TestPythonPackageSpecValidation(t *testing.T) {
	valid := []string{"requests", "requests==2.32.3", "numpy>=2", "demo[security,test]~=1.4", "package_name-1.2<3", "demo==1.0+local", "demo==2.*"}
	for _, spec := range valid {
		if !validPythonPackageSpec(spec) {
			t.Errorf("valid package rejected: %q", spec)
		}
	}
	invalid := []string{"", " requests", "requests ", "--no-index", "-r requirements.txt", "https://example.test/demo.whl", "./demo.whl", "requests;touch x", "requests && touch x", "requests$(touch x)", "requests\nwhoami", "@evil", "demo>=1; python_version>'3'"}
	for _, spec := range invalid {
		if validPythonPackageSpec(spec) {
			t.Errorf("unsafe or unsupported package accepted: %q", spec)
		}
	}
}

func TestPythonDependencyTargetValidation(t *testing.T) {
	for _, target := range []string{"", pythonDependencyDir, "satb-audio-transcription/.cache/aide/python-deps", "satb-audio-transcription/nested/../.cache/aide/python-deps"} {
		if _, err := pythonDependencyTarget(target); err != nil {
			t.Errorf("valid scoped target rejected: %q: %v", target, err)
		}
	}
	for _, target := range []string{".", "work/deps", "/tmp/python-deps", "../.cache/aide/python-deps", "satb-audio-transcription/.cache/aide/other"} {
		if _, err := pythonDependencyTarget(target); err == nil {
			t.Errorf("unsafe or unscoped target accepted: %q", target)
		}
	}
}

func TestPythonLocalArchiveValidation(t *testing.T) {
	workspace := t.TempDir()
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.MkdirAll(filepath.Join(workspace, ".cache/aide/attachments"), 0700); err != nil {
		t.Fatal(err)
	}
	validPaths := []string{".cache/aide/attachments/demo.whl", ".cache/aide/attachments/demo.tar.gz", ".cache/aide/attachments/demo.zip"}
	for _, name := range validPaths {
		if err := os.WriteFile(filepath.Join(workspace, filepath.FromSlash(name)), []byte("archive"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	got, err := validatePythonLocalArchives(root, append(validPaths, validPaths[0]))
	if err != nil || len(got) != len(validPaths) {
		t.Fatalf("valid local archives rejected or not deduplicated: %v %v", got, err)
	}
	if err := os.WriteFile(filepath.Join(workspace, "outside.whl"), []byte("archive"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(workspace, "outside.whl"), filepath.Join(workspace, ".cache/aide/attachments/link.whl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(workspace, ".cache/aide/attachments/dir.whl"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, ".cache/aide/attachments/empty.whl"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workspace, ".cache/aide/attachments/notes.txt"), []byte("not an archive"), 0600); err != nil {
		t.Fatal(err)
	}
	invalid := []string{"../outside.whl", "/tmp/outside.whl", ".cache/aide/attachments/missing.whl", ".cache/aide/attachments/link.whl", ".cache/aide/attachments/dir.whl", ".cache/aide/attachments/empty.whl", ".cache/aide/attachments/notes.txt"}
	for _, name := range invalid {
		if _, err := validatePythonLocalArchives(root, []string{name}); err == nil {
			t.Errorf("invalid local archive accepted: %q", name)
		}
	}
}

func TestPythonVenvTargetAndVersion(t *testing.T) {
	for _, valid := range []string{"", ".cache/aide/venv", "math-eval-grader/.cache/aide/venv"} {
		if _, err := pythonVenvTarget(valid); err != nil {
			t.Fatalf("合法 venvDir %q 被拒绝：%v", valid, err)
		}
	}
	for _, invalid := range []string{".venv", "../.cache/aide/venv", "/tmp/.cache/aide/venv", "math-eval-grader/.cache/aide/other"} {
		if _, err := pythonVenvTarget(invalid); err == nil {
			t.Errorf("非法 venvDir %q 未被拒绝", invalid)
		}
	}
	for _, valid := range []string{"", "3.9", "3.10", "3.12", "3.99"} {
		if !validPythonVersion(valid) {
			t.Errorf("合法 Python 版本 %q 被拒绝", valid)
		}
	}
	for _, invalid := range []string{"3", "3.10.1", "2.7", "3.010", "latest", "3.10;id"} {
		if validPythonVersion(invalid) {
			t.Errorf("非法 Python 版本 %q 未被拒绝", invalid)
		}
	}
}

func TestPythonVenvCreateCommandUsesManagedRuntime(t *testing.T) {
	command := pythonVenvCreateCommand("math-eval-grader/.cache/aide/venv", "3.10", true)
	for _, want := range []string{"python3.10", "uv venv --seed", pythonUVBootstrapDir, pythonManagedRuntimeDir, pythonUVCacheDir} {
		if !strings.Contains(command, want) {
			t.Errorf("受管解释器命令缺少 %q：%s", want, command)
		}
	}
	offline := pythonVenvCreateCommand(pythonVenvDir, "3.10", false)
	if strings.Contains(offline, "pip install") || !strings.Contains(offline, "离线模式") {
		t.Fatalf("离线模式不应尝试引导 uv：%s", offline)
	}
	if got := pythonVenvVersionCheck("3.10"); !strings.Contains(got, "(3, 10)") {
		t.Fatalf("Python 版本核验命令错误：%s", got)
	}
}

func TestTaskPythonShellPrefix(t *testing.T) {
	a := &App{}
	task := &Task{PythonVenvDir: "math-eval-grader/.cache/aide/venv"}
	prefix := a.taskPythonShellPrefix(task, "/workspace", false)
	for _, want := range []string{"PYTHONPATH= ", "/workspace/math-eval-grader/.cache/aide/venv/bin", "VIRTUAL_ENV="} {
		if !strings.Contains(prefix, want) {
			t.Errorf("venv 命令前缀缺少 %q：%s", want, prefix)
		}
	}
	pinned := a.taskPythonShellPrefix(task, "/workspace", true)
	if strings.Contains(pinned, "VIRTUAL_ENV") || !strings.Contains(pinned, "PYTHONPATH=") {
		t.Fatalf("pinned Python 不应进入普通 venv：%s", pinned)
	}
	legacy := a.taskPythonShellPrefix(&Task{PythonDependencyDir: ".cache/aide/python-deps"}, "/workspace", false)
	if strings.Contains(legacy, "VIRTUAL_ENV") || !strings.Contains(legacy, "/workspace/.cache/aide/python-deps") {
		t.Fatalf("旧 PYTHONPATH 模式未保持：%s", legacy)
	}
}

func TestPythonDependencyPolicyCommandDoesNotRelaxOrdinaryShell(t *testing.T) {
	command := "python3 -m venv math-eval-grader/.cache/aide/venv"
	if err := shellSandboxPolicy("workspace-write", command, false, false); err != nil {
		t.Fatalf("连字符目录名不应被误判为 eval：%v", err)
	}
	if err := shellSandboxPolicy("workspace-write", "eval 'printf unsafe'", false, false); err == nil {
		t.Fatal("真正的 eval 仍必须被普通 Shell 拦截")
	}
	ctx := context.WithValue(context.Background(), pythonDependencyApprovalKey{}, &pythonDependencyApproval{})
	if err := shellSandboxPolicy("workspace-write", pythonDependencyPolicyCommand(ctx, command), false, false); err != nil {
		t.Fatalf("参数已校验的服务端专用安装命令被目录名误判：%v", err)
	}
	if got := pythonDependencyPolicyCommand(context.Background(), command); got != command {
		t.Fatalf("普通命令策略输入被改变：%q", got)
	}
}

func TestPythonDependencyUploadedArchiveStaging(t *testing.T) {
	workspace := t.TempDir()
	root, err := os.OpenRoot(workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	uploaded := ".cache/aide/attachments/chat-d5745d75-95aa-4af7-a194-aa19b9673412-aide_offline_probe-1.0.0-py3-none-any.whl"
	if err := root.MkdirAll(".cache/aide/attachments", 0700); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(uploaded, []byte("wheel"), 0600); err != nil {
		t.Fatal(err)
	}
	staged, cleanup, err := stagePythonLocalArchives(root, []string{uploaded})
	if err != nil {
		t.Fatal(err)
	}
	if len(staged) != 1 || filepath.Base(staged[0]) != "aide_offline_probe-1.0.0-py3-none-any.whl" {
		t.Fatalf("uploaded wheel filename was not restored: %v", staged)
	}
	if _, err := root.Stat(staged[0]); err != nil {
		t.Fatalf("staged wheel is unavailable: %v", err)
	}
	cleanup()
	if _, err := root.Stat(staged[0]); !os.IsNotExist(err) {
		t.Fatalf("staged wheel was not cleaned up: %v", err)
	}
	if _, err := root.Stat(uploaded); err != nil {
		t.Fatalf("cleanup removed the uploaded original: %v", err)
	}
}

func TestPythonDependencyFailureGuidesOfflineUpload(t *testing.T) {
	network := analyzeShellFailure("python3 -m pip install --target .cache/aide/python-deps requests", "[stderr]\nCould not resolve host pypi.org", 1, errors.New("exit status 1"))
	for _, want := range []string{"网络、代理或软件源不可达", "检查 DNS", "localPaths", "Could not resolve host"} {
		if !strings.Contains(network, want) {
			t.Errorf("network diagnosis missing %q: %s", want, network)
		}
	}
	if strings.Contains(network, "Dockerfile 里预装") {
		t.Fatal("obsolete Dockerfile-only advice remains")
	}
	offline := analyzeShellFailure("python3 -m pip install --no-index --target .cache/aide/python-deps .cache/aide/attachments/demo.whl", "No matching distribution found for transitive-demo", 1, nil)
	for _, want := range []string{"离线依赖包不完整", "传递依赖", "localPaths"} {
		if !strings.Contains(offline, want) {
			t.Errorf("offline diagnosis missing %q: %s", want, offline)
		}
	}
}

func TestPythonDependencyEnvironmentAndScopedNetwork(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is required for the scoped-network regression")
	}
	a := testApp(t)
	task := &Task{ID: "python-network", Status: "running", NetworkAccess: "disabled"}
	out, code, err := a.execShellCommand(context.Background(), task, `printf '%s' "$PYTHONPATH"`)
	if err != nil || code != 0 || !strings.Contains(out, filepath.Join(a.containerAbs, filepath.FromSlash(pythonDependencyDir))) {
		t.Fatalf("workspace dependency PYTHONPATH missing: code=%d err=%v out=%q", code, err, out)
	}
	task.PythonDependencyDir = "satb-audio-transcription/.cache/aide/python-deps"
	out, code, err = a.execShellCommand(context.Background(), task, `printf '%s' "$PYTHONPATH"`)
	if err != nil || code != 0 || !strings.Contains(out, filepath.Join(a.containerAbs, "satb-audio-transcription", ".cache/aide/python-deps")) {
		t.Fatalf("scoped dependency PYTHONPATH missing: code=%d err=%v out=%q", code, err, out)
	}
	const socketProbe = `python3 -c "import socket; socket.socket()"`
	if out, code, err := a.execShellCommand(context.Background(), task, socketProbe); err == nil || code == 0 || !strings.Contains(strings.ToLower(out), "operation not permitted") {
		t.Fatalf("ordinary shell unexpectedly created a network socket: code=%d err=%v out=%q", code, err, out)
	}
	ctx := context.WithValue(context.Background(), pythonDependencyNetworkKey{}, true)
	if out, code, err := a.execShellCommand(ctx, task, socketProbe); err != nil || code != 0 {
		t.Fatalf("dedicated dependency context did not enable its socket: code=%d err=%v out=%q", code, err, out)
	}
	if !taskNetworkDisabled(task, "workspace-write") {
		t.Fatal("task network policy itself was mutated")
	}
}

func TestPythonDependencyOfflineUsesExistingApproval(t *testing.T) {
	a := testApp(t)
	archive := ".cache/aide/attachments/broken.whl"
	if err := os.MkdirAll(filepath.Join(a.workPath, filepath.Dir(archive)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, filepath.FromSlash(archive)), []byte("not a wheel"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	task := &Task{ID: "offline-install", Status: "running", WorkspaceID: a.wsID(), PythonDependencyDir: pythonDependencyDir}
	session := &Session{ID: "offline-install-session", Runs: []*Task{task}}
	a.sessions[session.ID] = session
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	type installResult struct {
		output string
		err    error
	}
	done := make(chan installResult, 1)
	go func() {
		output, err := a.installPythonDependencies(ctx, task, root, "local", nil, []string{archive}, "", "", "", 0)
		done <- installResult{output: output, err: err}
	}()
	pythonExecutable := pythonVenvDir + "/bin/python"
	command := "export PYTHONPATH= VIRTUAL_ENV=; if [ ! -x " + shellQuote(pythonExecutable) + " ]; then python3 -m venv " + shellQuote(pythonVenvDir) + "; fi && " +
		shellQuote(pythonExecutable) + " -c " + shellQuote("import sys") + " && " + shellQuote(pythonExecutable) +
		" -m pip install --disable-pip-version-check --no-index " + shellQuote(archive)
	encodedCommand, err := json.Marshal(command)
	if err != nil {
		t.Fatal(err)
	}
	for {
		a.mu.Lock()
		question := task.PendingQuestion
		answerCh := task.AnswerCh
		a.mu.Unlock()
		if question != nil && answerCh != nil {
			if !strings.Contains(string(question), string(encodedCommand[1:len(encodedCommand)-1])) {
				t.Fatalf("approval did not contain the exact offline command:\nexpected=%q\nactual=%q", command, question)
			}
			answerCh <- "确认"
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("offline install did not reach shell approval")
		case <-time.After(10 * time.Millisecond):
		}
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	if strings.Contains(result.output, "Python 依赖安装完成") {
		t.Fatalf("invalid archive was reported as installed: %s", result.output)
	}
	if task.PythonVenvDir != "" || task.PythonDependencyDir != pythonDependencyDir {
		t.Fatal("失败的 venv 切换不应保存新状态或清除仍可用的旧依赖状态")
	}
	if task.PendingQuestion != nil {
		t.Fatal("offline approval remained pending after confirmation")
	}
}

func TestPythonDependencyAssistedReviewContext(t *testing.T) {
	a := testApp(t)
	archive := ".cache/aide/attachments/broken.whl"
	if err := os.MkdirAll(filepath.Join(a.workPath, filepath.Dir(archive)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.workPath, filepath.FromSlash(archive)), []byte("not a wheel"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	reviewPayload := make(chan string, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Messages []Message }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if len(body.Messages) > 0 {
			reviewPayload <- body.Messages[len(body.Messages)-1].Content
		}
		jsonOut(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: `{"decision":"approve","risk":"medium","withinWorkspace":true,"authorized":true,"reason":"用户授权在题目录内离线安装指定依赖"}`}}}})
	}))
	defer model.Close()
	a.settings.BaseURL, a.settings.Model = model.URL, "test"
	task := &Task{ID: "dependency-review", Prompt: `只调用 install_python_dependencies，禁止直接调用 run_shell pip；用 localPaths 离线安装到 satb-audio-transcription/.cache/aide/python-deps`, Status: "running", AutoReview: true, WorkspaceID: a.wsID()}
	session := &Session{ID: "dependency-review-session", ApprovalMode: sessionApprovalAssistedAuto, Runs: []*Task{task}, Messages: []Message{{Role: "user", Content: task.Prompt}}}
	a.sessions[session.ID] = session
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	output, err := a.installPythonDependencies(ctx, task, root, "local", nil, []string{archive}, "satb-audio-transcription/.cache/aide/python-deps", "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, "Python 依赖安装完成") {
		t.Fatalf("invalid archive was reported as installed: %s", output)
	}
	var raw string
	select {
	case raw = <-reviewPayload:
	case <-ctx.Done():
		t.Fatal("assisted reviewer did not receive the dependency request")
	}
	var payload struct {
		Command    string `json:"command"`
		Tool       string `json:"tool"`
		ActionArgs struct {
			TargetDir  string   `json:"targetDir"`
			LocalPaths []string `json:"localPaths"`
			Online     bool     `json:"online"`
		} `json:"actionArgs"`
	}
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Tool != "install_python_dependencies" || payload.ActionArgs.TargetDir != "satb-audio-transcription/.cache/aide/python-deps" ||
		len(payload.ActionArgs.LocalPaths) != 1 || payload.ActionArgs.LocalPaths[0] != archive || payload.ActionArgs.Online ||
		!strings.Contains(payload.Command, "--no-index") {
		t.Fatalf("reviewer lost trusted dependency-tool context: %s", raw)
	}
}

func TestPythonDependencyRejectsUnsupportedModesAndArguments(t *testing.T) {
	a := testApp(t)
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	task := &Task{ID: "invalid-install", Status: "running"}
	if _, err := a.installPythonDependencies(context.Background(), task, root, "ssh", []string{"requests"}, nil, "", "", "", 0); err == nil || !strings.Contains(err.Error(), "SSH") {
		t.Fatalf("SSH install was not explicitly rejected: %v", err)
	}
	for _, test := range []struct {
		packages []string
		local    []string
	}{
		{packages: []string{"requests"}, local: []string{"demo.whl"}},
		{},
		{packages: []string{"requests;touch x"}},
	} {
		if _, err := a.installPythonDependencies(context.Background(), task, root, "workspace-write", test.packages, test.local, "", "", "", 0); err == nil {
			t.Fatalf("invalid install arguments accepted: %+v", test)
		}
	}
	if _, err := a.installPythonDependencies(context.Background(), task, root, "local", []string{"six"}, nil, pythonDependencyDir, pythonVenvDir, "", 0); err == nil || !strings.Contains(err.Error(), "互斥") {
		t.Fatalf("targetDir 与 venvDir 同时提供未被拒绝：%v", err)
	}
	if _, err := a.installPythonDependencies(context.Background(), task, root, "local", []string{"six"}, nil, pythonDependencyDir, "", "3.10", 0); err == nil {
		t.Fatal("旧 targetDir 不应接受 pythonVersion")
	}
	for _, timeoutSec := range []int{59, 3601} {
		if _, err := a.installPythonDependencies(context.Background(), task, root, "local", []string{"six"}, nil, "", pythonVenvDir, "", timeoutSec); err == nil {
			t.Errorf("非法安装超时 %d 未被拒绝", timeoutSec)
		}
	}
}

func runConfirmedPythonDependencyInstall(t *testing.T, a *App, task *Task, root *os.Root, packages, localPaths []string, targetDir, venvDir, pythonVersion string, timeoutSec int) string {
	t.Helper()
	wait := 45 * time.Second
	if timeoutSec > 0 {
		wait = time.Duration(timeoutSec+60) * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	type installResult struct {
		output string
		err    error
	}
	done := make(chan installResult, 1)
	go func() {
		output, err := a.installPythonDependencies(ctx, task, root, "local", packages, localPaths, targetDir, venvDir, pythonVersion, timeoutSec)
		done <- installResult{output: output, err: err}
	}()
	for {
		a.mu.Lock()
		question := task.PendingQuestion
		answerCh := task.AnswerCh
		a.mu.Unlock()
		if question != nil && answerCh != nil {
			if !strings.Contains(string(question), "-m pip install") {
				t.Fatalf("unexpected dependency approval: %s", question)
			}
			answerCh <- "确认"
			break
		}
		select {
		case result := <-done:
			t.Fatalf("dependency install ended before approval: err=%v output=%s", result.err, result.output)
		case <-ctx.Done():
			t.Fatal("dependency install did not reach shell approval")
		case <-time.After(10 * time.Millisecond):
		}
	}
	result := <-done
	if result.err != nil {
		t.Fatal(result.err)
	}
	return result.output
}

func writePythonDependencyProbeWheel(t *testing.T, workspace string) string {
	t.Helper()
	name := ".cache/aide/attachments/aide_offline_probe-1.0.0-py3-none-any.whl"
	full := filepath.Join(workspace, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(full)
	if err != nil {
		t.Fatal(err)
	}
	archive := zip.NewWriter(file)
	files := map[string]string{
		"aide_offline_probe.py":                       "VALUE = 'offline-ok'\n",
		"aide_offline_probe-1.0.0.dist-info/METADATA": "Metadata-Version: 2.1\nName: aide-offline-probe\nVersion: 1.0.0\n",
		"aide_offline_probe-1.0.0.dist-info/WHEEL":    "Wheel-Version: 1.0\nGenerator: aide-test\nRoot-Is-Purelib: true\nTag: py3-none-any\n",
		"aide_offline_probe-1.0.0.dist-info/RECORD":   "aide_offline_probe.py,,\naide_offline_probe-1.0.0.dist-info/RECORD,,\n",
	}
	for path, content := range files {
		entry, err := archive.Create(path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	return name
}

func TestPythonDependencyRealOnlineInstall(t *testing.T) {
	if os.Getenv("AIDE_TEST_REAL_PIP") != "1" {
		t.Skip("set AIDE_TEST_REAL_PIP=1 in a Python/pip runtime")
	}
	a := testApp(t)
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	task := &Task{ID: "real-online-install", Status: "running", WorkspaceID: a.wsID()}
	a.sessions["real-online-install"] = &Session{ID: "real-online-install", Runs: []*Task{task}}
	result := runConfirmedPythonDependencyInstall(t, a, task, root, []string{"six==1.17.0"}, nil, "satb-audio-transcription/.cache/aide/python-deps", "", "", 0)
	if !strings.Contains(result, "Python 依赖安装完成") {
		t.Fatalf("online install failed: %s", result)
	}
	out, code, err := a.execShellCommand(context.Background(), task, `python3 -c "import six; assert six.__version__ == '1.17.0'; print(six.__version__)"`)
	if err != nil || code != 0 || !strings.Contains(out, "1.17.0") {
		t.Fatalf("installed online dependency is not importable: code=%d err=%v out=%q", code, err, out)
	}
}

func TestPythonDependencyRealOnlineVenvInstall(t *testing.T) {
	if os.Getenv("AIDE_TEST_REAL_PIP") != "1" {
		t.Skip("set AIDE_TEST_REAL_PIP=1 in a Python/pip runtime")
	}
	a := testApp(t)
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	task := &Task{ID: "real-online-venv", Status: "running", WorkspaceID: a.wsID()}
	a.sessions["real-online-venv"] = &Session{ID: "real-online-venv", Runs: []*Task{task}}
	venvDir := "math-eval-grader/.cache/aide/venv"
	result := runConfirmedPythonDependencyInstall(t, a, task, root, []string{"six==1.17.0"}, nil, "", venvDir, "", 900)
	if !strings.Contains(result, "任务级虚拟环境") || task.PythonVenvDir != venvDir || task.PythonDependencyDir != "" {
		t.Fatalf("online venv install state is wrong: task=%+v result=%s", task, result)
	}
	command := `python3 -c "import os, sys, six; assert six.__version__ == '1.17.0'; assert sys.prefix != sys.base_prefix; assert os.environ['VIRTUAL_ENV'] == sys.prefix; print(sys.version.split()[0], six.__version__, sys.prefix)"`
	out, code, err := a.execShellCommand(context.Background(), task, command)
	if err != nil || code != 0 || !strings.Contains(out, "1.17.0") || !strings.Contains(out, venvDir) {
		t.Fatalf("installed venv dependency is not importable in automatic environment: code=%d err=%v out=%q", code, err, out)
	}
}

func TestPythonDependencyRealManagedVersionInstall(t *testing.T) {
	if os.Getenv("AIDE_TEST_REAL_UV") != "1" {
		t.Skip("set AIDE_TEST_REAL_UV=1 to download uv and a managed Python")
	}
	a := testApp(t)
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	task := &Task{ID: "real-managed-python", Status: "running", WorkspaceID: a.wsID()}
	a.sessions["real-managed-python"] = &Session{ID: "real-managed-python", Runs: []*Task{task}}
	venvDir := "math-eval-grader/.cache/aide/venv"
	result := runConfirmedPythonDependencyInstall(t, a, task, root, []string{"sympy==1.14.0"}, nil, "", venvDir, "3.10", 1800)
	if !strings.Contains(result, "解释器：3.10") || task.PythonVenvDir != venvDir {
		t.Fatalf("managed Python install failed: %s", result)
	}
	out, code, err := a.execShellCommand(context.Background(), task, `python3 -c "import sys, sympy; assert sys.version_info[:2] == (3, 10); assert sympy.__version__ == '1.14.0'; print(sys.version.split()[0], sympy.__version__)"`)
	if err != nil || code != 0 || !strings.Contains(out, "3.10") || !strings.Contains(out, "1.14.0") {
		t.Fatalf("managed Python or dependency is not usable: code=%d err=%v out=%q", code, err, out)
	}
}

func TestPythonDependencyRealOfflineInstall(t *testing.T) {
	if os.Getenv("AIDE_TEST_REAL_PIP") != "1" {
		t.Skip("set AIDE_TEST_REAL_PIP=1 in a Python/pip runtime")
	}
	a := testApp(t)
	archive := writePythonDependencyProbeWheel(t, a.workPath)
	uploaded := ".cache/aide/attachments/chat-d5745d75-95aa-4af7-a194-aa19b9673412-aide_offline_probe-1.0.0-py3-none-any.whl"
	if err := os.Rename(filepath.Join(a.workPath, filepath.FromSlash(archive)), filepath.Join(a.workPath, filepath.FromSlash(uploaded))); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(a.workPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	task := &Task{ID: "real-offline-install", Status: "running", WorkspaceID: a.wsID()}
	a.sessions["real-offline-install"] = &Session{ID: "real-offline-install", Runs: []*Task{task}}
	result := runConfirmedPythonDependencyInstall(t, a, task, root, nil, []string{uploaded}, "satb-audio-transcription/.cache/aide/python-deps", "", "", 0)
	if !strings.Contains(result, "Python 依赖安装完成") || !strings.Contains(result, "离线本地包") {
		t.Fatalf("offline install failed: %s", result)
	}
	out, code, err := a.execShellCommand(context.Background(), task, `python3 -c "import aide_offline_probe; assert aide_offline_probe.VALUE == 'offline-ok'; print(aide_offline_probe.VALUE)"`)
	if err != nil || code != 0 || !strings.Contains(out, "offline-ok") {
		t.Fatalf("uploaded offline dependency is not importable: code=%d err=%v out=%q", code, err, out)
	}
}
