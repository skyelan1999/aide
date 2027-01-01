package server

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
)

// browserReadApprovalKey is set only after the user answers Aide's bound
// confirmation. It is never populated from model-provided tool arguments.
type browserReadApprovalKey struct{}

func browserReadTarget(raw string) (string, string, error) {
	if len(raw) == 0 || len(raw) > 4096 {
		return "", "", errors.New("请提供有效的网页 URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u == nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Host == "" || u.Opaque != "" {
		return "", "", errors.New("仅允许不含账号信息的 HTTP/HTTPS 网页")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || strings.ContainsAny(host, " \t\r\n/\\") || strings.Contains(host, "*") {
		return "", "", errors.New("网页域名无效")
	}
	return u.String(), host, nil
}

func browserHostMayBeApproved(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback()
	}
	return true
}

func browserHostAllowed(host string, settings map[string]any) bool {
	var hosts []string
	switch list := settings["allowedHosts"].(type) {
	case []any:
		for _, item := range list {
			if value, ok := item.(string); ok {
				hosts = append(hosts, value)
			}
		}
	case []string:
		hosts = list
	}
	for _, raw := range hosts {
		rule := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(raw), "."))
		if rule == host || (strings.HasPrefix(rule, "*.") && host != rule[2:] && strings.HasSuffix(host, rule[1:])) {
			return true
		}
	}
	return false
}

func browserHostsWith(settings map[string]any, host string) map[string]any {
	copySettings := make(map[string]any, len(settings)+1)
	for key, value := range settings {
		copySettings[key] = value
	}
	hosts := make([]any, 0)
	switch list := settings["allowedHosts"].(type) {
	case []any:
		hosts = append(hosts, list...)
	case []string:
		for _, item := range list {
			hosts = append(hosts, item)
		}
	}
	if !browserHostAllowed(host, settings) {
		hosts = append(hosts, host)
	}
	copySettings["allowedHosts"] = hosts
	return copySettings
}

// Only suppress a repeated request for the same URL in this run. The most
// recent matching receipt wins. An approval is never a reusable grant.
// Caller holds a.mu.
func (a *App) browserReadDeclinedLocked(task *Task, urlText string) bool {
	if task == nil {
		return false
	}
	for i := len(task.ApprovalReviews) - 1; i >= 0; i-- {
		r := task.ApprovalReviews[i]
		if r.Kind != "browser-site" || r.Workspace != task.WorkspaceID || r.Root != task.AgentRoot {
			continue
		}
		var action struct {
			Kind string `json:"approvalKind"`
			URL  string `json:"url"`
		}
		if json.Unmarshal([]byte(r.Command), &action) != nil || action.Kind != r.Kind || action.URL != urlText {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, r.At)
		if r.Status != "declined" || err != nil || time.Until(at) > 0 {
			return false
		}
		// Resumes copy receipts, but start a new run. User amendments also
		// require a fresh decision, never automatic approval.
		newer := func(stamp string) bool {
			t, err := time.Parse(time.RFC3339Nano, stamp)
			return err != nil || t.After(at)
		}
		if task.Created != "" && newer(task.Created) {
			return false
		}
		for _, steer := range task.Steers {
			if !steer.Queued && !steer.AssistantManaged && newer(steer.At) {
				return false
			}
		}
		if n := len(task.ApprovalClarificationTimes); n > 0 && newer(task.ApprovalClarificationTimes[n-1]) {
			return false
		}
		mode := a.taskSessionApprovalModeLocked(task)
		switch r.Source {
		case "human":
			return mode == ""
		case "model":
			// Assisted-auto also records unavailable/timeout as declined.
			// Bound the cooldown rather than treating this as a user veto.
			return mode == sessionApprovalAssistedAuto && time.Since(at) < 2*time.Minute
		default:
			return sessionApprovalDenies(mode) && r.Source == "session_"+mode
		}
	}
	return false
}

func (a *App) browserReadApproval(ctx context.Context, task *Task, args map[string]any) (context.Context, string) {
	raw, _ := args["url"].(string)
	urlText, host, err := browserReadTarget(raw)
	if err != nil {
		return ctx, "错误：" + err.Error()
	}
	a.mu.Lock()
	allowed := false
	for _, plugin := range a.pluginRegistry.Plugins {
		if plugin.ID == "browser-control" {
			allowed = browserHostAllowed(host, pluginSettingsOrEmpty(plugin.Settings))
			break
		}
	}
	declined := !allowed && a.browserReadDeclinedLocked(task, urlText)
	a.mu.Unlock()
	if allowed {
		return ctx, ""
	}
	if !browserHostMayBeApproved(host) {
		return ctx, "错误：不能为本机或私有地址申请浏览器读取授权"
	}
	if declined {
		return ctx, "本轮该网址的读取申请已被拒绝，未再次申请，网页未读取。请勿重复请求该网址，请报告缺失的证据。"
	}
	question, _ := json.Marshal(map[string]any{
		"type": "confirm", "approvalKind": "browser-site", "url": urlText, "host": host,
		"question": "Aide 将使用网页读取工具访问以下网址并读取页面正文。允许访问域名「" + host + "」吗？\n" + urlText,
	})
	switch a.awaitUserAnswer(ctx, task, question) {
	case "确认", "记住并允许":
		return context.WithValue(ctx, browserReadApprovalKey{}, urlText), ""
	case "拒绝":
		return ctx, "未授权访问网站「" + host + "」，本次申请已被拒绝，网页未读取。请勿重复请求该网址，请报告缺失的证据。"
	default:
		return ctx, "未获得访问网站「" + host + "」的明确授权，网页未读取。"
	}
}

// Called with a.mu held by the answer endpoint, before the answer is delivered.
func (a *App) rememberBrowserHostLocked(rawURL string) error {
	_, host, err := browserReadTarget(rawURL)
	if err != nil {
		return err
	}
	if !browserHostMayBeApproved(host) {
		return errors.New("不能记住本机或私有地址的网站授权")
	}
	for i := range a.pluginRegistry.Plugins {
		plugin := &a.pluginRegistry.Plugins[i]
		if plugin.ID != "browser-control" || !plugin.Enabled {
			continue
		}
		if browserHostAllowed(host, pluginSettingsOrEmpty(plugin.Settings)) {
			return nil
		}
		previous := plugin.Settings
		plugin.Settings = browserHostsWith(pluginSettingsOrEmpty(previous), host)
		if err := a.savePluginRegistry(); err != nil {
			plugin.Settings = previous
			return err
		}
		return nil
	}
	return errors.New("浏览器插件未启用，未保存网站授权")
}
