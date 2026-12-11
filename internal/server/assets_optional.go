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

// mountOptionalAssets registers the optional trees on their historical URL
// prefixes. The root "/" handler still serves the core tree.
func mountOptionalAssets(mux *http.ServeMux) {
	mountOptionalTree(mux, "/vendor/drawio", drawioAssets, "web/vendor/drawio")
	mountOptionalTree(mux, "/vendor/markdown-export", markdownExportAssets, "web/vendor/markdown-export")
	mountOptionalTree(mux, "/avatars/xiaomi-enhanced", avatarPackAssets, "web/avatars/xiaomi-enhanced")
	mountOptionalTree(mux, "/avatars/xiaomi-original", avatarPackAssets, "web/avatars/xiaomi-original")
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
