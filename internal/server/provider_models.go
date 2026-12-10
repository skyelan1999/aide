package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ===== 模型列表接口（自 provider.go 拆出，内容与顺序不变）=====

// listModels 代理 GET {baseURL}/models 拉取可用模型 id 列表（FR-68 / LIM-25）。
// 返回 OpenAI 兼容格式 {models:[id,…]}；上游失败或格式不符时给出友好错误。
func (a *App) listModels(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	baseURL := a.settings.BaseURL
	protocol := a.settings.Protocol
	key, _ := a.modelAPIKeyLocked() // 存储的 key 从加密 vault 取；未配置/未解锁时为空，由显式入参覆盖
	a.mu.Unlock()
	if r.Method == http.MethodPost {
		var in struct {
			BaseURL    string `json:"baseURL"`
			APIKey     string `json:"apiKey"`
			ClearKey   bool   `json:"clearKey"`
			ProviderID string `json:"providerId"`
			Protocol   string `json:"protocol"`
		}
		if err := decode(w, r, &in); err != nil {
			fail(w, 400, err)
			return
		}
		requested := strings.TrimRight(strings.TrimSpace(in.BaseURL), "/")
		if strings.TrimSpace(in.Protocol) != "" {
			protocol = strings.TrimSpace(in.Protocol)
		}
		if in.ProviderID != "" {
			a.mu.Lock()
			providerFound := false
			key = "" // Never reuse another provider's credential for an unsaved provider ID.
			var keyErr error
			for _, provider := range a.settings.ModelProviders {
				if provider.ID != in.ProviderID {
					continue
				}
				providerFound = true
				if strings.TrimSpace(in.Protocol) == "" {
					protocol = provider.Protocol
				}
				if requested == "" {
					requested = provider.BaseURL
				}
				if provider.ActiveKeyID != "" {
					key, keyErr = a.vaultKeyByIDLocked(modelProviderVaultID(provider.ID, provider.ActiveKeyID))
				}
				break
			}
			a.mu.Unlock()
			if !providerFound && requested == "" {
				fail(w, 400, errors.New("模型提供商不存在或 API 地址为空"))
				return
			}
			if keyErr != nil {
				fail(w, 423, keyErr)
				return
			}
			baseURL = requested
		} else {
			if requested != strings.TrimRight(baseURL, "/") || in.ClearKey {
				key = ""
			}
			baseURL = requested
		}
		if in.ClearKey {
			key = ""
		}
		if !in.ClearKey && strings.TrimSpace(in.APIKey) != "" {
			key = strings.TrimSpace(in.APIKey)
		}
	}
	u, parseErr := url.Parse(baseURL)
	if parseErr != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		fail(w, 400, errors.New("请输入有效的 HTTP(S) API Base URL"))
		return
	}
	if baseURL == "" {
		fail(w, 400, errors.New("请先在模型设置中填写 API Base URL"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	if strings.EqualFold(strings.TrimSpace(protocol), providerProtocolGemini) {
		ids, err := fetchGeminiModels(ctx, baseURL, key)
		if err != nil {
			fail(w, http.StatusBadRequest, fmt.Errorf("获取模型列表失败: %w", err))
			return
		}
		jsonOut(w, http.StatusOK, map[string]any{"models": ids})
		return
	}
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := &http.Client{Timeout: 30 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		fail(w, 400, fmt.Errorf("获取模型列表失败: %w", err))
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		if err := providerAuthenticationError(baseURL, resp.StatusCode); err != nil {
			fail(w, 400, err)
			return
		}
		fail(w, 400, fmt.Errorf("模型列表接口返回 HTTP %d（该服务可能不支持模型列表）", resp.StatusCode))
		return
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		fail(w, 400, err)
		return
	}
	ids := []string{}
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		fail(w, 400, errors.New("模型列表返回格式无法解析"))
		return
	}
	for _, model := range out.Data {
		if model.ID != "" {
			ids = append(ids, model.ID)
		}
	}
	if len(ids) == 0 {
		fail(w, 400, errors.New("未获取到模型列表"))
		return
	}
	jsonOut(w, 200, map[string]any{"models": ids})
}
