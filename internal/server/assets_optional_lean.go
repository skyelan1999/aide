//go:build lean

package server

import "net/http"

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
}

// optionalAssetFeatures tells the frontend which capabilities this build does
// not ship. The field is absent in the default build.
func optionalAssetFeatures() []string {
	return []string{"drawio", "markdown-pdf", "avatar-packs"}
}
