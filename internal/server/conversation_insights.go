package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

const (
	conversationInsightSessionLimit        = 150
	conversationInsightMessagesLimit       = 400
	conversationInsightFileLimit     int64 = 8 << 20
	conversationInsightDiskBudget    int64 = 48 << 20
	conversationInsightTextLimit           = 16 << 10
	conversationInsightTextBudget          = 16 << 20
)

type conversationInsightRow struct {
	Label string `json:"label"`
	Count int    `json:"count"`
}

type conversationInsightsResult struct {
	Topics      []conversationInsightRow `json:"topics"`
	Inputs      []conversationInsightRow `json:"inputs"`
	Outputs     []conversationInsightRow `json:"outputs"`
	Sessions    int                      `json:"sessions"`
	InputCount  int                      `json:"inputCount"`
	OutputCount int                      `json:"outputCount"`
	Limited     bool                     `json:"limited"`
	Skipped     int                      `json:"skipped"`
}

type conversationInsightSession struct {
	id, updated string
}

// Categories are human-readable hints, not a model or a personality judgment.
// A conversation can match more than one label, but counts once per category.
var conversationInsightTopics = []struct {
	label string
	match *regexp.Regexp
}{
	{"开发与调试", regexp.MustCompile(`编程|代码|开发|调试|报错|异常|bug|debug|coding|refactor|重构|编译`)},
	{"测试与发布", regexp.MustCompile(`测试|回归|验收|发布|发版|打包|部署|release|benchmark|\bci\b|\btests?\b`)},
	{"文件与文档", regexp.MustCompile(`文件|文档|设计规范|草稿|报告|markdown|\bpdf\b|document|readme`)},
	{"Git 与版本管理", regexp.MustCompile(`\bgit\b|github|gitlab|分支|合并|提交|commit|rebase|cherry.pick|pull request`)},
	{"终端与连接", regexp.MustCompile(`终端|命令|远程|网络|串口|跳板|\bssh\b|terminal|shell|telnet`)},
	{"Aide 设置与插件", regexp.MustCompile(`设置|偏好|快捷键|配置|插件|市场|界面|settings|plugin|marketplace`)},
	{"模型与智能体", regexp.MustCompile(`模型|提示词|智能体|上下文|\bai\b|\bllm\b|agent|prompt|token`)},
	{"写作与表达", regexp.MustCompile(`写作|润色|翻译|文案|总结|改写|邮件|translate|rewrite|resume`)},
	{"查询与学习", regexp.MustCompile(`怎么|如何|为什么|什么意思|查找|搜索|学习|调查|research|explain|tutorial`)},
	{"规划与决策", regexp.MustCompile(`规划|方案|对比|比较|选型|计划|建议|评估|roadmap|evaluate|compare`)},
	{"问候与日常", regexp.MustCompile(`你好|早上好|晚上好|再见|谢谢|晚安|\bhello\b|\bhi\b|\bthanks\b`)},
}

var (
	conversationInsightSecret = regexp.MustCompile(`(?i)密码|口令|密钥|验证码|私钥|访问令牌|身份证|银行卡|secret|password|passwd|passphrase|credential|api[-_ ]?key|access[-_ ]?token|refresh[-_ ]?token|authentication|\bbearer\b|-----begin|\b(?:sk|ghp|github_pat)[_-][a-z0-9_\-]{6,}|[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}|https?://|(?:\+?\d[ ()\-]*){7,}`)
	conversationInsightOpaque = regexp.MustCompile(`[A-Za-z0-9_/+=-]{24,}`)
)

func conversationInsightText(message Message, scoped map[string]bool) (string, bool) {
	if message.Type != "" || (message.Role != "user" && message.Role != "assistant") ||
		message.SourceRunID == "" || !scoped[message.SourceRunID] ||
		len(message.ToolCalls) != 0 || message.ToolCallID != "" ||
		len(message.Content) > conversationInsightTextLimit ||
		strings.HasPrefix(message.Content, "[中断前的部分输出 ·") {
		return "", false
	}
	// Normalize without mutating the original message. Content with markup and
	// credential markers is masked separately before creating labels.
	text := strings.ToLower(strings.Join(strings.FieldsFunc(message.Content, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " "))
	return text, text != ""
}

func conversationInsightLabel(text string) string {
	// Prefer not to display a potentially sensitive passage. This is only a
	// conservative filter, not a guarantee that every personal detail is found.
	if conversationInsightSecret.MatchString(text) || conversationInsightOpaque.MatchString(text) ||
		strings.ContainsAny(text, "`<>") {
		return "内容已隐藏"
	}
	return clip(text, 72)
}

func conversationInsightAdd(dst map[[32]byte]conversationInsightRow, text string) {
	id := sha256.Sum256([]byte(text))
	row, exists := dst[id]
	if !exists {
		row.Label = conversationInsightLabel(text)
	}
	row.Count++
	dst[id] = row
}

func conversationInsightTop(items []conversationInsightRow) []conversationInsightRow {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return items[i].Label < items[j].Label
	})
	if len(items) > 10 {
		items = items[:10]
	}
	return items
}

func conversationInsightRankMessages(rows map[[32]byte]conversationInsightRow) []conversationInsightRow {
	items := make([]conversationInsightRow, 0, len(rows))
	// Merge redacted/truncated previews with the same label to avoid identical
	// indistinguishable lines; separate full texts are otherwise counted exactly.
	displayed := make(map[string]int, len(rows))
	for _, row := range rows {
		displayed[row.Label] += row.Count
	}
	for label, count := range displayed {
		items = append(items, conversationInsightRow{label, count})
	}
	return conversationInsightTop(items)
}

func conversationInsightScope(s *Session, scope string) map[string]bool {
	runs := make(map[string]bool)
	for _, task := range s.Runs {
		if task != nil && task.ID != "" && task.WorkspaceID == scope && !task.AssistantManaged {
			runs[task.ID] = true
		}
	}
	return runs
}

func eligibleConversationInsightSession(s *Session) bool {
	// Exclude every system/child session even if normally unlocked. This view
	// analyzes Aide conversations, not the private Xiaomì or worker history.
	return s != nil && s.Kind == "" && !s.Deleted && s.ParentID == ""
}

type conversationInsightDiskRun struct {
	ID               string
	WorkspaceID      string
	AssistantManaged bool
}

func readConversationInsightSession(path, id string, remaining int64) (*Session, int64) {
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() > remaining {
		return nil, 0
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(before, st) || st.Size() != before.Size() {
		return nil, 0
	}
	// Decode only the fields of interest, never checkpoint, tool or hidden data.
	var src struct {
		ID, Kind, ParentID string
		Deleted            bool
		Messages           []struct {
			Role, Content, Type, SourceRunID string
			ToolCallID                       string     `json:"tool_call_id"`
			ToolCalls                        []struct{} `json:"tool_calls"`
		}
		Runs []*conversationInsightDiskRun
	}
	blob, err := io.ReadAll(io.LimitReader(f, remaining+1))
	if err != nil || int64(len(blob)) > remaining {
		return nil, int64(len(blob))
	}
	if json.Unmarshal(blob, &src) != nil || src.ID != id {
		return nil, int64(len(blob))
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		return nil, int64(len(blob))
	}
	s := &Session{ID: src.ID, Kind: src.Kind, ParentID: src.ParentID, Deleted: src.Deleted}
	for _, run := range src.Runs {
		if run != nil {
			s.Runs = append(s.Runs, &Task{ID: run.ID, WorkspaceID: run.WorkspaceID, AssistantManaged: run.AssistantManaged})
		}
	}
	for _, message := range src.Messages {
		if len(message.ToolCalls) != 0 {
			// Preserve eligibility/position without retaining tool data.
			s.Messages = append(s.Messages, Message{})
		} else {
			s.Messages = append(s.Messages, Message{Role: message.Role, Content: message.Content, Type: message.Type, SourceRunID: message.SourceRunID, ToolCallID: message.ToolCallID})
		}
	}
	if !eligibleConversationInsightSession(s) {
		return nil, int64(len(blob))
	}
	return s, int64(len(blob))
}

func (a *App) conversationInsights(ctx context.Context) (conversationInsightsResult, uint64, string, error) {
	out := conversationInsightsResult{Topics: []conversationInsightRow{}, Inputs: []conversationInsightRow{}, Outputs: []conversationInsightRow{}}
	a.mu.Lock()
	scope, rev := a.wsID(), a.wsRevision
	initialLock := a.loadLockStateLocked()
	if initialLock.Locked {
		a.mu.Unlock()
		return out, rev, scope, errors.New("locked")
	}
	catalog := make([]conversationInsightSession, 0, len(a.sessions))
	for id, s := range a.sessions {
		if eligibleConversationInsightSession(s) {
			updated := s.Updated
			if updated == "" {
				updated = s.Created
			}
			catalog = append(catalog, conversationInsightSession{id, updated})
		}
	}
	a.mu.Unlock()

	sort.Slice(catalog, func(i, j int) bool {
		if catalog[i].updated != catalog[j].updated {
			return catalog[i].updated > catalog[j].updated
		}
		return catalog[i].id < catalog[j].id
	})
	if len(catalog) > conversationInsightSessionLimit {
		catalog = catalog[:conversationInsightSessionLimit]
		out.Limited = true
	}

	input := make(map[[32]byte]conversationInsightRow)
	output := make(map[[32]byte]conversationInsightRow)
	topics := make(map[string]int)
	var diskRead int64
	var textBytes int
scan:
	for _, item := range catalog {
		if err := ctx.Err(); err != nil {
			return out, rev, scope, err
		}
		var messages []Message
		var scoped map[string]bool
		var path string
		a.mu.Lock()
		lock := a.loadLockStateLocked()
		if a.wsRevision != rev || a.wsID() != scope || lock.Locked || lock.Gen != initialLock.Gen {
			a.mu.Unlock()
			return out, rev, scope, errors.New("scope changed")
		}
		s := a.sessions[item.id]
		if !eligibleConversationInsightSession(s) {
			a.mu.Unlock()
			continue
		}
		if s.historyDeferred {
			if record := a.lazySessions[item.id]; record != nil {
				path = record.path
			} else {
				out.Skipped++
			}
		} else {
			scoped = conversationInsightScope(s, scope)
			if len(scoped) != 0 {
				start := max(0, len(s.Messages)-conversationInsightMessagesLimit)
				out.Limited = out.Limited || start != 0
				messages = append([]Message(nil), s.Messages[start:]...)
			}
		}
		a.mu.Unlock()
		if path != "" {
			body, used := readConversationInsightSession(path, item.id, min(conversationInsightFileLimit, max(0, conversationInsightDiskBudget-diskRead)))
			diskRead += used
			if body == nil {
				out.Skipped++
				continue
			}
			a.mu.Lock()
			stillVisible := eligibleConversationInsightSession(a.sessions[item.id])
			a.mu.Unlock()
			if !stillVisible {
				continue
			}
			scoped = conversationInsightScope(body, scope)
			if len(scoped) != 0 {
				start := max(0, len(body.Messages)-conversationInsightMessagesLimit)
				out.Limited = out.Limited || start != 0
				messages = body.Messages[start:]
			}
		}
		localTopics := make(map[string]struct{})
		sampled := false
		for i := len(messages) - 1; i >= 0; i-- {
			if ctx.Err() != nil {
				return out, rev, scope, ctx.Err()
			}
			message := messages[i]
			value, ok := conversationInsightText(message, scoped)
			if !ok {
				continue
			}
			if textBytes+len(value) > conversationInsightTextBudget {
				out.Limited = true
				break
			}
			textBytes += len(value)
			sampled = true
			if message.Role == "user" {
				out.InputCount++
				conversationInsightAdd(input, value)
				for _, topic := range conversationInsightTopics {
					if topic.match.MatchString(value) {
						localTopics[topic.label] = struct{}{}
					}
				}
			} else {
				out.OutputCount++
				conversationInsightAdd(output, value)
			}
		}
		if sampled {
			out.Sessions++
		}
		for label := range localTopics {
			topics[label]++
		}
		if textBytes > conversationInsightTextBudget-conversationInsightTextLimit {
			out.Limited = true
			break scan
		}
	}
	for label, count := range topics {
		out.Topics = append(out.Topics, conversationInsightRow{label, count})
	}
	out.Topics = conversationInsightTop(out.Topics)
	out.Inputs = conversationInsightRankMessages(input)
	out.Outputs = conversationInsightRankMessages(output)
	a.mu.Lock()
	lock := a.loadLockStateLocked()
	a.mu.Unlock()
	if lock.Locked || lock.Gen != initialLock.Gen {
		return out, rev, scope, errors.New("lock changed")
	}
	return out, rev, scope, nil
}

func (a *App) conversationInsightsHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if lanAuthorized(r) {
		fail(w, http.StatusForbidden, errors.New("请在本机查看会话分析"))
		return
	}
	out, revision, scope, err := a.conversationInsights(r.Context())
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.loadLockStateLocked().Locked {
		fail(w, http.StatusForbidden, errors.New("请先解锁 Aide"))
		return
	}
	if err != nil || a.wsRevision != revision || a.wsID() != scope {
		fail(w, http.StatusConflict, errors.New("会话分析无法继续，请刷新后重试"))
		return
	}
	jsonOut(w, http.StatusOK, out)
}
