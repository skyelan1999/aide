package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type volcengineRecoveryRequestCapture struct {
	base    http.RoundTripper
	mu      sync.Mutex
	budgets []int
}

func (c *volcengineRecoveryRequestCapture) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.EqualFold(req.URL.Hostname(), "ark.cn-beijing.volces.com") && req.URL.Path == "/api/v3/chat/completions" {
		data, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		req.Body = io.NopCloser(bytes.NewReader(data))
		var body struct {
			MaxTokens int       `json:"max_tokens"`
			Messages  []Message `json:"messages"`
		}
		if json.Unmarshal(data, &body) == nil {
			for _, message := range body.Messages {
				if message.Role == "user" && message.Content == outputLimitNudge {
					c.mu.Lock()
					c.budgets = append(c.budgets, body.MaxTokens)
					c.mu.Unlock()
					break
				}
			}
		}
	}
	return c.base.RoundTrip(req)
}

func (c *volcengineRecoveryRequestCapture) recoveryBudgets() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]int(nil), c.budgets...)
}

// This paid acceptance probe is opt-in. It uses one temporary Aide workspace,
// a caller-supplied test key, and only read-only file tools; no saved settings
// or user workspace are loaded or changed.
func TestVolcengineFlashLiveEmptyLengthRecovery(t *testing.T) {
	apiKey := strings.TrimSpace(os.Getenv("AIDE_VOLCENGINE_LIVE_API_KEY"))
	if apiKey == "" {
		t.Skip("explicit Volcengine live-model opt-in required")
	}
	const endpoint = "https://ark.cn-beijing.volces.com/api/v3"
	const model = volcengineDeepSeekFlashModel
	a := testApp(t)
	cfg := Settings{
		BaseURL:         endpoint,
		Model:           model,
		APIKey:          apiKey,
		ReasoningEffort: "high",
		Models: []ModelRef{{
			ID:            model,
			ContextWindow: 1_048_576,
			Capabilities:  map[string]string{"reasoning": "supported", "tool_calls": "supported"},
		}},
	}
	a.settings = Settings{BaseURL: endpoint, Model: model, ReasoningEffort: "high", Models: cfg.Models}

	var readOnlyTools []any
	for _, raw := range builtinTools {
		definition, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		function, ok := definition["function"].(map[string]any)
		if !ok {
			continue
		}
		name, _ := function["name"].(string)
		if name == "list_files" || name == "read_file" {
			readOnlyTools = append(readOnlyTools, raw)
		}
	}
	if len(readOnlyTools) != 2 {
		t.Fatal("read-only file tools unavailable")
	}

	var taskText strings.Builder
	for i := 0; i < 8; i++ {
		var document strings.Builder
		fmt.Fprintf(&document, "# Synthetic policy %02d\n", i+1)
		for j := 0; j < 24; j++ {
			fmt.Fprintf(&document, "Rule %02d.%02d: In phase %d, the owner must verify dependency %d before approving state %d; if phase %d is delayed, preserve the previous state and record the reason.\n", i+1, j+1, (i+j)%5+1, (i*7+j*3)%19+1, (i+j*2)%11+1, (i+j+2)%5+1)
		}
		name := fmt.Sprintf("policy-%02d.md", i+1)
		if err := os.WriteFile(filepath.Join(a.workPath, name), []byte(document.String()), 0600); err != nil {
			t.Fatal("synthetic workspace setup failed")
		}
		taskText.WriteString(name + "\n")
	}
	question := "只允许调用 list_files 和 read_file；不得写入、修改或删除文件。请先列出工作区，再读取全部八份 policy 文档，交叉核对规则中的阶段、依赖、状态和延迟处理，找出相互冲突或无法同时满足的要求。只有完成读取与核对后才输出简短的编号问题清单；不要输出内部推理过程。\n文件：" + taskText.String()
	task := &Task{ID: newID(), Mode: "chat", Profile: "default", Status: "running", Prompt: question, Model: model, WorkspaceID: a.wsID(), WorkspaceRev: a.wsRevision, WorkspaceMode: "local", Steps: []Step{{Name: "chat"}}, Steer: make(chan string, 4)}
	registerHarnessFixtureTask(t, a, task)

	base := http.DefaultTransport
	capture := &volcengineRecoveryRequestCapture{base: base}
	http.DefaultTransport = capture
	t.Cleanup(func() { http.DefaultTransport = base })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, _, err := a.toolLoop(ctx, cfg, []Message{{Role: "user", Content: question}}, ProfileParams{MaxTokens: maxTokensDefault}, readOnlyTools, task, map[string]Change{}, 0)
	if err != nil {
		t.Fatalf("live model tool task failed (%T)", err)
	}
	if strings.TrimSpace(out) == "" || len(task.ToolUses) == 0 {
		t.Fatal("live model did not complete a read-only tool task")
	}
	budgets := capture.recoveryBudgets()
	if len(budgets) == 0 {
		t.Fatal("live model did not reproduce an empty length completion; no recovery request was observed")
	}
	for _, budget := range budgets {
		if budget != 4*maxTokensDefault {
			t.Fatalf("live recovery max_tokens=%d, want %d", budget, 4*maxTokensDefault)
		}
	}
	t.Logf("live high-reasoning file task recovered after empty length; read-only tool calls=%d; recovery requests=%d; recovery max_tokens=%d", len(task.ToolUses), len(budgets), budgets[0])
}
