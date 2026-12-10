package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syscall"
	"time"
)

// 外部 AI 机器可读诊断接口（/api/debug 路由组）。
//
// 设计红线（硬编码白名单制，绝不放行敏感字段）：
//   - 总开关默认关；关闭时 /api/debug/* 整体 404，不暴露存在性。
//   - 调试令牌与普通 access-token 物理分离：只存 SHA-256 哈希，明文仅创建时返回一次。
//   - 调试令牌仅能访问 /api/debug/*；管理面（/admin、/audit）只认普通 access-token。
//   - 全程审计落 data/debug-audit.jsonl。
//   - 响应白名单脱敏：绝不返回 APIKey/密码哈希/人格密文/请求快照正文/access-token。

const (
	debugErrorRingCap = 200
	debugAuditFile    = "debug-audit.jsonl"
	debugTokenBytes   = 32 // hex 后 64 字符
	debugTokenTTL     = 365 * 24 * time.Hour
)

// recentError 最近一条错误（errorRing 条目）。只保留脱敏后的元信息，不含消息正文。
type recentError struct {
	Time    string `json:"time"`
	Kind    string `json:"kind"` // task-failed | provider | runtime
	Session string `json:"sessionId,omitempty"`
	Run     string `json:"runId,omitempty"`
	Message string `json:"message"`
}

// providerHealth 最近一次 Provider 连通性探测缓存。
type providerHealth struct {
	reachable   bool
	lastProbeMs int
	checkedAt   time.Time
}

// debugAuditEntry 一条接入审计记录（落盘 JSONL）。
type debugAuditEntry struct {
	Time    string `json:"time"`
	IP      string `json:"ip,omitempty"`
	UA      string `json:"ua,omitempty"`
	Method  string `json:"method"`
	Path    string `json:"path"`
	Owner   bool   `json:"owner,omitempty"`   // true=普通 access-token；false=调试令牌
	TokenFP string `json:"tokenFp,omitempty"` // 调试令牌短指纹（前 8 位）；owner 请求为空，绝不存完整令牌
	Result  string `json:"result"`
}

// pushError 把一条错误放入环形缓冲（线程安全）。message 调用方需已脱敏。
func (a *App) pushError(kind, sessionID, runID, message string) {
	if message != "" {
		a.recordIncident(context.Background(), incident{Module: "workflow", Phase: kind, Task: runID, Session: sessionID}, errors.New(message), time.Time{})
	}
	if message == "" {
		return
	}
	if len(message) > 500 {
		message = message[:500]
	}
	a.debugMu.Lock()
	a.errorRing = append(a.errorRing, recentError{
		Time:    time.Now().UTC().Format(time.RFC3339Nano),
		Kind:    kind,
		Session: sessionID,
		Run:     runID,
		Message: message,
	})
	if len(a.errorRing) > debugErrorRingCap {
		a.errorRing = a.errorRing[len(a.errorRing)-debugErrorRingCap:]
	}
	a.debugMu.Unlock()
}

// serveDebug 是 /api/debug/* 的统一入口，替代外层默认的 access-token 鉴权。
// 四段中间件：开关判定 → 独立鉴权 → 审计 → 路由分发（handler 内再做白名单脱敏）。
func (a *App) serveDebug(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	a.mu.Lock()
	enabled := a.settings.DebugAccessEnabled
	ownerToken := a.token
	debugHash := a.settings.DebugTokenHash
	debugExp := a.settings.DebugTokenExpiresAt
	allowOrigins := append([]string{}, a.settings.DebugAllowOrigins...)
	a.mu.Unlock()

	// 段1：总开关。关闭即整体 404，不区分是否携带令牌，避免暴露接口存在性；静默不写审计（外部轮询时不制造噪声）。
	if !enabled {
		http.NotFound(w, r)
		return
	}

	// 管理面：令牌管理 + 审计查看/导出，只认普通 access-token。
	isAdmin := strings.HasPrefix(path, "/api/debug/admin/") || strings.HasPrefix(path, "/api/debug/audit")

	// 段2：独立鉴权。调试令牌走 Authorization: Bearer；SSE（EventSource 无法带头）允许 ?access_token=。
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if token == "" && r.Method == http.MethodGet && strings.HasSuffix(path, "/events") {
		token = r.URL.Query().Get("access_token")
	}

	ownerOK := subtle.ConstantTimeCompare([]byte(token), []byte(ownerToken)) == 1
	debugOK := false
	if !ownerOK && token != "" && debugHash != "" {
		h := sha256Hex(token)
		if subtle.ConstantTimeCompare([]byte(h), []byte(debugHash)) == 1 {
			if exp, err := time.Parse(time.RFC3339Nano, debugExp); err == nil {
				debugOK = time.Now().Before(exp)
			} else {
				debugOK = debugExp == "" // 无过期时间视为长期有效
			}
		}
	}
	// 短指纹：仅取调试令牌前 8 位，用于区分不同外部程序；绝不回显/落盘完整令牌。
	tokenFP := ""
	if debugOK && len(token) >= 8 {
		tokenFP = token[:8]
	}

	// 来源白名单：仅当携带浏览器 Origin 头且配置了白名单时校验；curl 无 Origin 不受影响。
	if origin := r.Header.Get("Origin"); origin != "" && len(allowOrigins) > 0 && !originAllowed(origin, allowOrigins) {
		a.debugAuditWrite(r, ownerOK, tokenFP, "403_origin")
		fail(w, 403, errors.New("来源不在调试白名单"))
		return
	}

	// 管理面只认普通 access-token；调试令牌不得管理或读取审计。
	if isAdmin && !ownerOK {
		a.debugAuditWrite(r, false, tokenFP, "401_admin_denied")
		fail(w, 401, errors.New("管理面需要普通访问令牌"))
		return
	}
	// 只读/动作端点：普通 access-token（owner）或有效调试令牌均可。
	if !isAdmin && !ownerOK && !debugOK {
		a.debugAuditWrite(r, false, tokenFP, "401_unauthorized")
		fail(w, 401, errors.New("调试令牌无效或已过期"))
		return
	}

	if ownerOK {
		if recorder, ok := w.(interface{ markIncidentAuthenticated() }); ok {
			recorder.markIncidentAuthenticated()
		}
	}

	// 段3：审计（按降噪规则决定是否记录）+ 段4：分发到 mux。
	a.debugAuditWrite(r, ownerOK, tokenFP, "200_ok")
	a.routes.ServeHTTP(w, r)
}

// originAllowed 判断 Origin 是否命中白名单（scheme+host 精确匹配，或白名单条目为带通配的后缀）。
func originAllowed(origin string, allow []string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	host := u.Scheme + "://" + u.Host
	for _, item := range allow {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if item == host {
			return true
		}
		// 支持 ".example.com" 形式的后缀匹配（任意子域）。
		if strings.HasPrefix(item, ".") && strings.HasSuffix(u.Host, item) {
			return true
		}
	}
	return false
}

// debugAuditShouldWrite 审计降噪：决定本次请求是否落盘。
//
//	绝不记录：查看/导出审计自身（/api/debug/audit、/api/debug/audit/*）——否则每点一次"查看审计"就自刷一条。
//	必记：所有失败/拒绝（401/403）；调试令牌(owner=false)对数据端点的每次实际访问；owner 的写操作（令牌生成/吊销/开关等非 GET）。
//	默认不记：owner（本机普通 access-token）的只读 GET 轮询（/overview、/stats、/sessions、/errors 等）。
func debugAuditShouldWrite(r *http.Request, owner bool, result string) bool {
	path := r.URL.Path
	// 1) 审计自身的查看/导出：绝不记录。
	if path == "/api/debug/audit" || strings.HasPrefix(path, "/api/debug/audit/") {
		return false
	}
	// 2) 所有失败/拒绝必记。
	if result != "200_ok" {
		return true
	}
	// 3) 成功：外部调试令牌每次实际访问都记（"谁调了什么"）。
	if !owner {
		return true
	}
	// 4) 成功：owner 的写操作记。
	if r.Method != http.MethodGet {
		return true
	}
	// 5) owner 本机只读 GET 轮询：不记。
	return false
}

// debugAuditWrite 按降噪规则追加一条审计记录到 audit/debug-audit.jsonl（失败仅记日志，不阻断请求）。
func (a *App) debugAuditWrite(r *http.Request, owner bool, tokenFP, result string) {
	if !debugAuditShouldWrite(r, owner, result) {
		return
	}
	entry := debugAuditEntry{
		Time:    time.Now().UTC().Format(time.RFC3339Nano),
		IP:      r.RemoteAddr,
		UA:      r.UserAgent(),
		Method:  r.Method,
		Path:    r.URL.Path,
		Owner:   owner,
		TokenFP: tokenFP,
		Result:  result,
	}
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	a.debugMu.Lock()
	f, err := os.OpenFile(DebugAuditPath(a.dataPath), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err == nil {
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}
	a.debugMu.Unlock()
	if err != nil {
		log.Printf("debug-audit 写入失败: %v", err)
	}
}

// readDebugAudit 读取并解析全部审计记录（文件不存在返回空切片）。
func (a *App) readDebugAudit() ([]debugAuditEntry, error) {
	b, err := os.ReadFile(DebugAuditPath(a.dataPath))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []debugAuditEntry{}, nil
		}
		return nil, err
	}
	out := []debugAuditEntry{}
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var e debugAuditEntry
		if json.Unmarshal([]byte(line), &e) == nil {
			out = append(out, e)
		}
	}
	return out, nil
}

// ──────────────────────────── 只读端点 ────────────────────────────

func fsFreeBytes(path string) uint64 {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0
	}
	return st.Bavail * uint64(st.Bsize)
}

// mountInfo 单个挂载点的脱敏摘要。
type mountInfo struct {
	Path      string `json:"path"`
	Writable  bool   `json:"writable"`
	FreeBytes uint64 `json:"freeBytes"`
}
