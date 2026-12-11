//go:build !lean

package server

import (
	"embed"
	"io/fs"
	"net/http"
)

// Optional asset trees, excluded by the lean build tag. Each tree is embedded
// separately so it can be mounted on its own URL prefix without merging
// directory listings.
//
//go:embed web/vendor/drawio
var drawioAssets embed.FS

//go:embed web/vendor/markdown-export
var markdownExportAssets embed.FS

//go:embed web/avatars/xiaomi-enhanced web/avatars/xiaomi-original
var avatarPackAssets embed.FS

// 星图资产只嵌入运行时文件（不嵌入同目录的 .ts 构建输入）。
//
//go:embed web/starmap/starmap.html web/starmap/starmap.css web/starmap/starmap-icon.svg web/starmap/starmap.js web/starmap/starmap-*.js
var starmapAssets embed.FS

// leanBuild 让跨构建共享的测试在 lean 下自行跳过完整构建才有的断言。
const leanBuild = false

// mountOptionalAssets registers the optional trees on their historical URL
// prefixes. The root "/" handler still serves the core tree.
func mountOptionalAssets(mux *http.ServeMux) {
	mountOptionalTree(mux, "/vendor/drawio", drawioAssets, "web/vendor/drawio")
	mountOptionalTree(mux, "/vendor/markdown-export", markdownExportAssets, "web/vendor/markdown-export")
	mountOptionalTree(mux, "/avatars/xiaomi-enhanced", avatarPackAssets, "web/avatars/xiaomi-enhanced")
	mountOptionalTree(mux, "/avatars/xiaomi-original", avatarPackAssets, "web/avatars/xiaomi-original")
	mountStarmapAssets(mux)
}

// mountStarmapAssets 把星图资产挂回历史扁平 URL。星图是单页 + 扁平脚本，
// 没有子目录，所以逐条注册精确路径即可，不引入新的 URL 前缀。
func mountStarmapAssets(mux *http.ServeMux) {
	sub, err := fs.Sub(starmapAssets, "web/starmap")
	if err != nil {
		return
	}
	server := staticAssetServer(sub)
	for _, name := range starmapAssetFiles {
		mux.Handle("/"+name, server)
	}
}

// serveFeatureBootstrap 在默认构建不介入 HTML，保持 index.html 原样。
func serveFeatureBootstrap(w http.ResponseWriter, r *http.Request) bool { return false }

func mountOptionalTree(mux *http.ServeMux, urlPrefix string, set embed.FS, fsPath string) {
	sub, err := fs.Sub(set, fsPath)
	if err != nil {
		return
	}
	mux.Handle(urlPrefix+"/", http.StripPrefix(urlPrefix, staticAssetServer(sub)))
}

// optionalAssetFeatures is empty in the default build: /api/config stays
// byte-compatible with releases that embedded everything.
func optionalAssetFeatures() []string { return nil }
