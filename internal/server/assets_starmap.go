package server

// 星图（starmap）是一套独立视觉页面：页面、样式、图标与 14 个页面脚本都不参与
// 工作台首屏，因此整体放在 web/starmap/ 子目录，由 assets_optional.go（默认构建）
// 与 assets_optional_lean.go（lean 构建）分别挂载或拒绝。
//
// 放在子目录而不是留在 web/ 根，是为了让 assets_core.go 的 web/*.js|css|html|svg
// 通配符自然排除它们：go:embed 不支持排除语法，只有目录边界能表达"不属于核心"。
//
// 对外 URL 保持历史路径（/starmap.html、/starmap.css、/starmap-*.js），
// 因此 app.ts、workbench-background.ts、file-route.ts、lock-cluster.ts 以及
// starmap.html 自身的绝对引用都不需要改。
var starmapAssetFiles = []string{
	"starmap.html",
	"starmap.css",
	"starmap-icon.svg",
	"starmap.js",
	"starmap-assist.js",
	"starmap-cache.js",
	"starmap-cosmos.js",
	"starmap-gravity.js",
	"starmap-infrared.js",
	"starmap-lensing.js",
	"starmap-logbook.js",
	"starmap-optics.js",
	"starmap-physics.js",
	"starmap-preview.js",
	"starmap-structure.js",
	"starmap-timeline.js",
	"starmap-topics.js",
}
