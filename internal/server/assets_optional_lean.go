//go:build lean

package server

import (
	"bytes"
	"io/fs"
	"net/http"
	"strings"
)

// mountOptionalAssets keeps the historical optional URL prefixes resolvable but
// empty: a lean build must return an explicit 404 instead of falling through to
// the SPA/core handler, so a future root fallback cannot mask the missing asset.
func mountOptionalAssets(mux *http.ServeMux) {
	missing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		http.NotFound(w, r)
	})
	// draw.io opens inside an iframe; a bare 404 leaves the editor blank and the
	// caller waiting for its "ready" handshake. Serve a short explanation instead.
	drawioMissing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<!doctype html><meta charset=utf-8><body style=\"font:14px/1.6 system-ui;padding:24px;color:#555\">此构建未包含 draw.io 编辑器（lean 构建）。原始 .drawio 文件仍可下载或作为文本查看。</body>"))
	})
	mux.Handle("/vendor/drawio/", drawioMissing)
	mux.Handle("/vendor/markdown-export/", missing)
	mux.Handle("/avatars/xiaomi-enhanced/", missing)
	mux.Handle("/avatars/xiaomi-original/", missing)
	mountStarmapAssets(mux)
}

// 星图在 lean 构建下不嵌入。逐条占住历史 URL，避免根 handler 把请求当作
// 普通静态文件 404 后，前端仍以为页面存在（也让后台 backdrop / 空白页症状可读）。
func mountStarmapAssets(mux *http.ServeMux) {
	missing := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"该功能在精简构建中不可用","feature":"starmap","lean":true}`))
	})
	for _, name := range starmapAssetFiles {
		if name == "starmap.html" {
			continue
		}
		mux.Handle("/"+name, missing)
	}
	// 页面本身给出可读说明：工作台背景（backdrop=1）也在这一条上。
	mux.Handle("/starmap.html", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("<!doctype html><html lang=\"zh-CN\"><meta charset=\"utf-8\"><title>星图不可用</title><body style=\"font:15px/1.6 system-ui;padding:2rem;color:#4a4a4a\"><h1 style=\"font-size:1.05rem\">星图在精简构建中不可用</h1><p>当前 aide 为 lean 构建，未编入星图页面与后台星链背景。请改用完整构建。</p>"))
	}))
}

// leanBuild 让跨构建共享的测试在 lean 下自行跳过完整构建才有的断言。
const leanBuild = true

// serveFeatureBootstrap 把缺失能力同步注入 HTML 的 meta：前端在首屏脚本执行时
// 就能读到，而不必等异步的 /api/config。默认构建不注入，index.html 逐字节不变。
func serveFeatureBootstrap(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return false
	}
	if r.URL.Path != "/" {
		return false
	}
	page, err := fs.ReadFile(assets, "web/index.html")
	if err != nil {
		return false
	}
	features := append(append([]string{}, optionalAssetFeatures()...), optionalFeatureNames()...)
	meta := []byte(`<meta name="aide-build-features" content="` + strings.Join(features, ",") + `">`)
	page = bytes.Replace(page, []byte("</head>"), append(meta, []byte("</head>")...), 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return true
	}
	_, _ = w.Write(page)
	return true
}

// optionalAssetFeatures tells the frontend which capabilities this build does
// not ship. The field is absent in the default build.
func optionalAssetFeatures() []string {
	return []string{"drawio", "markdown-pdf", "avatar-packs", "starmap"}
}
