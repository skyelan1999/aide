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
		!strings.Contains(string(encoded), `"targetDir"`) {
		t.Fatal("Python dependency tool or its online/offline inputs are not exposed")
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
	for _, want := range []string{"网络、代理或软件源不可达", "聊天附件", "localPaths", "Could not resolve host"} {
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
	task := &Task{ID: "offline-install", Status: "running", WorkspaceID: a.wsID()}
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
		output, err := a.installPythonDependencies(ctx, task, root, "local", nil, []string{archive}, "")
		done <- installResult{output: output, err: err}
	}()
	command := "python3 -m pip install --disable-pip-version-check --target " + shellQuote(pythonDependencyDir) + " --no-index " + shellQuote(archive)
	for {
		a.mu.Lock()
		question := task.PendingQuestion
		answerCh := task.AnswerCh
		a.mu.Unlock()
		if question != nil && answerCh != nil {
			if !strings.Contains(string(question), command) {
				t.Fatalf("approval did not contain the exact offline command: %s", question)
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
	output, err := a.installPythonDependencies(ctx, task, root, "local", nil, []string{archive}, "satb-audio-transcription/.cache/aide/python-deps")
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
	if _, err := a.installPythonDependencies(context.Background(), task, root, "ssh", []string{"requests"}, nil, ""); err == nil || !strings.Contains(err.Error(), "SSH") {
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
		if _, err := a.installPythonDependencies(context.Background(), task, root, "workspace-write", test.packages, test.local, ""); err == nil {
			t.Fatalf("invalid install arguments accepted: %+v", test)
		}
	}
}

func runConfirmedPythonDependencyInstall(t *testing.T, a *App, task *Task, root *os.Root, packages, localPaths []string, targetDir string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	type installResult struct {
		output string
		err    error
	}
	done := make(chan installResult, 1)
	go func() {
		output, err := a.installPythonDependencies(ctx, task, root, "local", packages, localPaths, targetDir)
		done <- installResult{output: output, err: err}
	}()
	for {
		a.mu.Lock()
		question := task.PendingQuestion
		answerCh := task.AnswerCh
		a.mu.Unlock()
		if question != nil && answerCh != nil {
			if !strings.Contains(string(question), "python3 -m pip install") {
				t.Fatalf("unexpected dependency approval: %s", question)
			}
			answerCh <- "确认"
			break
		}
		select {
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
	result := runConfirmedPythonDependencyInstall(t, a, task, root, []string{"six==1.17.0"}, nil, "satb-audio-transcription/.cache/aide/python-deps")
	if !strings.Contains(result, "Python 依赖安装完成") {
		t.Fatalf("online install failed: %s", result)
	}
	out, code, err := a.execShellCommand(context.Background(), task, `python3 -c "import six; assert six.__version__ == '1.17.0'; print(six.__version__)"`)
	if err != nil || code != 0 || !strings.Contains(out, "1.17.0") {
		t.Fatalf("installed online dependency is not importable: code=%d err=%v out=%q", code, err, out)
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
	result := runConfirmedPythonDependencyInstall(t, a, task, root, nil, []string{uploaded}, "satb-audio-transcription/.cache/aide/python-deps")
	if !strings.Contains(result, "Python 依赖安装完成") || !strings.Contains(result, "离线本地包") {
		t.Fatalf("offline install failed: %s", result)
	}
	out, code, err := a.execShellCommand(context.Background(), task, `python3 -c "import aide_offline_probe; assert aide_offline_probe.VALUE == 'offline-ok'; print(aide_offline_probe.VALUE)"`)
	if err != nil || code != 0 || !strings.Contains(out, "offline-ok") {
		t.Fatalf("uploaded offline dependency is not importable: code=%d err=%v out=%q", code, err, out)
	}
}
