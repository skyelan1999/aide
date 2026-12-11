# P2-1 前端资产瘦身：drawio / markdown-export / avatars 的引用面与 lean 构建剔除方案

- 性质：**只读实测 + 可落地方案**。本文不改 `.go`/`.ts`/资产，不提交、不跑测试；所有体积数字为当前工作树的字节统计，二进制收益按 `go:embed` 载荷推算（本机无 Go 工具链，未做二进制 diff，见第七节复现命令）。
- 基线：`main`，HEAD `a1476ae1`（2026-12-11）。`internal/server/web` 实测 **272.0 MB / 4189 文件**；其中被 `go:embed` 收进二进制的 **269.2 MB / 4078 文件**。
- 上游：`proposals/lean-core-20261210.md` §P2-1（本文把它从"提案动作"细化为可实施切面）；口径沿用 `proposals/p0-1-interface-inventory.md`（先量引用面，再谈改法）。

---

## 一、结论（先看这七条）

1. **三组资产占嵌入载荷的 94.5%**：drawio 143.4 MB、avatars 包 72.4 MB、markdown-export 38.7 MB，合计 254.5 MB；剔除后嵌入区只剩 **14.8 MB**。默认构建保持全量，lean 构建（`-tags lean`）二进制约缩小 **254 MB**。
2. **Go 侧只有一个消费点**：`server.go:1141` 的 `fs.Sub(assets,"web")` → `staticAssetServer(web)` → `mux.Handle("/", …)`。没有第二处代码按路径读这三组文件，也没有针对它们的业务分支。CSP 只有 `server.go:1158` 一处按 `/vendor/drawio/` 前缀特判。**这决定了 lean 化是"改一条 embed 指令 + 一个挂载函数 + 一个能力旗标"，不是重构。**
3. **drawio 是整块 iframe，主页面零预加载**：唯一入口是 `app.ts:9959` 的 `/vendor/drawio/?embed=1&proto=json&spin=1`（另有 `app.ts:4297`、`app.ts:12204`、`markdown-media.ts:197` 三处调用点）。整组剔除不会破坏任何首屏加载顺序，**唯一要处理的是 15 秒超时提示与"插入 draw.io 图"按钮**。
4. **markdown-export 只承担 PDF/PNG 导出**：`markdown-export.ts` 的 `md`/`zip` 两种导出只用 `vendor/jszip.min.js`（核心区），不碰这 38.7 MB。剔除后保留 md/zip，隐藏 `pdf`/`png`/`appearance` 三项即可，功能不是"全丢"。
5. **avatars 可以再分层**：73.7 MB 里 72.4 MB 是两套内置小鲸鱼素材包（`xiaomi-enhanced` 31.4 MB + `xiaomi-original` 41.0 MB），另外 1.35 MB 是 `aide.svg`/`xiaomi.svg`/`xiaomi-rig.svg`/`xiaomi-character.png` 这类旧版清单仍在引用的兜底资源。**只剔两套包，保留根目录小文件**，旧设置里的 rig 头像不会坏。
6. **测试面很窄但要显式处理**：`web_assets_test.go` 会遍历 `web/` 断言"每个运行期文件都嵌入"，剔除后必红；它必须按"被剔除前缀"跳过，默认构建跳过集为空、行为逐字不变。其余 Go 测试只读 `web/starmap.html` 等核心文件（`knowledge_conclusions_test.go:1333/1405`），`scripts/` 下 99 个 drawio 脚本读的是源码树，不受构建标签影响。
7. **头像 webp 再压缩不是好杠杆**：原图用 sharp `quality:91 / alphaQuality:100` 编码，用 Chromium 画布按同分辨率 q=0.85 重编码只省 **3.4 MB（9%）**，且有 34 个文件反而变大；降到 1024（每帧 170 px）才省 14.5 MB（38%），代价是相对当前 256 px/帧明显变软。另有 80 个动画 WebP（34.2 MB）画布编码会直接把它压成单帧，**不能碰**。而且任何重编码都会打破 `art-audit.json` 的文件哈希校验，必须走产出管线重算。

---

## 二、现状度量

### 2.1 三组资产的体量

| 资产组 | 字节 | 文件数 | `du` | 嵌入方式 | 当前 URL 前缀 |
| --- | ---: | ---: | ---: | --- | --- |
| `web/vendor/drawio` | 143.4 MB | 3381 | 150.8 MB | `web/vendor` 递归 | `/vendor/drawio/` |
| `web/vendor/markdown-export` | 38.7 MB | 20 | 38.8 MB | 同上 | `/vendor/markdown-export/` |
| `web/avatars` | 73.7 MB | 245 | 74.1 MB | `web/avatars` | `/avatars/` |
| ├ `xiaomi-enhanced` | 31.4 MB | 116 | — | | `/avatars/xiaomi-enhanced/` |
| ├ `xiaomi-original` | 41.0 MB | 125 | — | | `/avatars/xiaomi-original/` |
| └ 根目录兜底（`aide.svg`/`xiaomi.svg`/`xiaomi-rig.svg`/`xiaomi-character.png`） | 1.35 MB | 4 | — | | `/avatars/*.svg`、`/avatars/xiaomi-character.png` |
| **三组合计** | **255.8 MB** | 3646 | — | | |
| 其他嵌入资产（pdfjs 4.5、mermaid 3.2、three 0.6、locales 0.5…） | 13.4 MB | 432 | — | | |
| **嵌入总量** | **269.2 MB** | **4078** | — | | |

> 合计 255.8 MB 含方案保留的 1.35 MB 头像兜底；lean 实际剔除 **254.4 MB**，保留约 14.8 MB / 436 个文件。

### 2.2 drawio 内部构成（决定"能不能再切"）

| 子目录 | 字节 | 文件数 | 说明 |
| --- | ---: | ---: | --- |
| `js/` | 68.7 MB | 214 | `integrate.min.js` 21 MB、`app.min.js` 9 MB、`stencils.min.js` 7.3 MB、`viewer-static.min.js` 4.2 MB、`extensions.min.js` 3.8 MB、`viewer.min.js` 2.8 MB… |
| `stencils/` | 41.3 MB | 206 | 形状库 XML，`aws4.xml` 6.3 MB、`hpe_aruba/switches.xml` 3.7 MB |
| `resources/` | 6.7 MB | 61 | 编辑器 UI 资源 |
| `img/` | 6.5 MB | 2095 | 图标（平均 3 KB，文件数最多） |
| `images/` | 6.1 MB | 173 | 品牌/欢迎页图 |
| `templates/` | 4.9 MB | 312 | 模板库 |
| `math4/` | 3.1 MB | 79 | LaTeX 排版 |
| `mxgraph/` | 3.0 MB | 152 | 上游核心源码 |
| `shapes/` | 2.3 MB | 49 | |
| 其余（plugins/styles/connect/shortcuts.svg/LICENSE） | 1.0 MB | — | |

### 2.3 markdown-export 内部构成（20 个文件，38.7 MB）

| 文件 | 字节 | 用途 |
| --- | ---: | --- |
| `NotoSansSC-Regular.ttf` / `NotoSansSC-SemiBold.ttf` | 10.0 + 10.0 MB | 矢量 PDF 默认中文字体（`markdown-export.ts:270`） |
| `NotoSerifSC-Regular.woff` / `NotoSerifSC-Bold.woff` | 8.2 + 8.3 MB | PDF 版式设置选"思源宋体"时加载（`markdown-export.ts:280`） |
| `pdfmake.min.js` / `pdf-lib.min.js` / `html-to-pdfmake.js` | 813 + 513 + 24 KB | 矢量 PDF |
| `html2canvas.min.js` | 197 KB | PNG 长图（`markdown-export.ts:392/841`） |
| `Courier.js`/`Helvetica.js`/`Times.js`/`jspdf.umd.min.js`/LICENSE/OFL | 约 0.5 MB | |

### 2.4 avatars 构成（237 个 webp，两个互斥子集）

| 分类 | 数量 | 字节 | 说明 |
| --- | ---: | ---: | --- |
| 静态图（sprite atlas + poster） | 157 | 37.8 MB | 77 个 atlas 36.3 MB（多为 1536×1536 / 1536×1280，6×6=36 帧，每帧 256 px），80 个 poster（256×256） |
| 动画 WebP（含 `ANIM` 块） | 80 | 34.2 MB | 供 `avatar-player` 备用路径，画布重编码会丢动画 |
| `xiaomi-character.png` | 1 | 1.3 MB | 旧版静态形象 |
| `aide.svg`/`xiaomi.svg`/`xiaomi-rig.svg` | 3 | 12 KB | `xiaomi-rig.svg` 仍被旧清单迁移路径引用（`scripts/test_avatar_settings.cjs:94`） |

### 2.5 全站嵌入量

`web/` 运行期文件 269.2 MB / 4078 个；`web/` 全量 272.0 MB / 4189 个（差值是 111 个 `.ts`、`tsconfig*.json`、`TYPESCRIPT.md` 等构建期输入，`web_assets_test.go:11` 的 `buildOnly` 已排除它们）。

---

## 三、引用面盘点

### 3.1 Go embed（唯一收口）

```go
// internal/server/server.go:40-44
//go:embed web/*.js web/*.css web/*.html web/*.svg web/settings-schema.json web/motorola-voip-guide.md web/locales/*.js web/themes web/avatars web/vendor
var assets embed.FS
```

- 消费点只有 `server.go:1141`：`web, _ := fs.Sub(assets, "web")`，随后交给 `staticAssetServer`（`static_assets.go:61`）。
- `assets` 的其他读取全在测试：`web_assets_test.go:28`（`assets.Open`）、`knowledge_conclusions_test.go:1333/1405`（`assets.ReadFile("web/starmap.html")` 与静态清单）。**只要 `assets` 仍保持 `embed.FS` 类型且保留核心文件，这两处测试无需改动。**
- 没有任何 Go 逻辑判断"drawio/字体/头像包是否存在"；没有服务端生成或改写这些文件的代码。

### 3.2 路由与 CSP

| 位置 | 内容 | 影响 |
| --- | --- | --- |
| `server.go:1143-1152` | `mux.Handle("/", …)` 兜底静态；`.mjs` 补 `text/javascript` | 所有静态资源（含三组）都走这里 |
| `server.go:1158-1159` | `if strings.HasPrefix(r.URL.Path, "/vendor/drawio/")` → 专用 CSP（`script-src 'self' 'unsafe-eval'`、`style-src 'unsafe-inline'`、`frame-ancestors 'self'`） | 剔除后该分支变成死代码，但**保留无成本**，且回滚时不必再改 |
| `static_assets.go:111-121` | 启动时只预压 `index.html` 里 `src/href="/…"` 引用的可压缩资源 | 三组均不在首屏引用列表，**启动开销不受影响** |
| `static_assets.go:123` | `allowed` 含 `.webp/.woff/.ttf`… 但 `useGzip` 仅对 js/mjs/css/svg/json/wasm 生效 | 头像与字体不做 gzip，走 ETag 直出 |

### 3.3 前端 URL 与调用点

**drawio（4 处调用，1 处 iframe 源）**

| 位置 | 内容 |
| --- | --- |
| `app.ts:9959` | `setupDrawioFrame` 里 `iframe.src='/vendor/drawio/?embed=1&proto=json&spin=1'`，15 s 超时兜底文案 |
| `app.ts:4297` | 编辑区预览 `.drawio` 挂 iframe |
| `app.ts:12204` | 文件查看模式挂 iframe |
| `markdown-media.ts:197` | 「插入 draw.io 图」对话框 iframe |
| `vendor/drawio/index.html:26-29`、`:60` | 反向依赖两个**核心**脚本 `/drawio-preview-safety.js`、`/drawio-layout-fixes.js`，再加载 `js/re2js-safe.min.js`、`js/bootstrap.js`、`js/main.js`（两个核心脚本不在本组内，剔除 drawio 不影响它们） |

**markdown-export（6 处加载 + 1 处菜单 + 1 份 CSS）**

| 位置 | 内容 |
| --- | --- |
| `markdown-export.ts:258` | `fetch('/vendor/markdown-export/'+name)` 取字体转 base64 |
| `markdown-export.ts:267-269` | `pdfmake.min.js?v=2`、`html-to-pdfmake.js`、`pdf-lib.min.js` |
| `markdown-export.ts:277` | `'/vendor/markdown-export/'+family+'.js?v=1'`（Helvetica/Courier/Times） |
| `markdown-export.ts:392/841` | `html2canvas.min.js?v=2`（PNG 导出两处） |
| `markdown-pdf-header.css:29/34/39/44` | `@font-face` 指向 4 个 Noto 字体 |
| `markdown-export.ts:857` | 菜单 `pdf`/`md`/`zip`/`png` + `appearance`；其中 `md`/`zip` 只依赖核心 `vendor/jszip.min.js` |

**avatars（2 处内置包定义 + 1 处容器）**

| 位置 | 内容 |
| --- | --- |
| `app.ts:5357-5358` | `builtinPack()` / `builtinOriginalPack()` 写死 `/avatars/xiaomi-enhanced/…`、`/avatars/xiaomi-original/…` 的 src/poster/manifest |
| `index.html:88` / `style.css:740-742` / `app.ts:5513` | `#lock-avatars` 容器；`.lock-avatar-actor` 172×172（输入框内 148×148，预览 204×204） |
| `avatar-player.ts:268-271` | 画布按 slot 尺寸绘制，`Math.min(2048, …)` |
| `avatar-player.ts:303-327` | 失败兜底：先退 poster `<img>`，再退 `data-avatar-status="error"` |
| 用户素材包 | 上传后由 `FileReader.readAsDataURL` 转成 data URL 存进设置 JSON（`app.ts:5560` 附近），**不写 `web/avatars`**，剔除内置包不影响用户包 |

### 3.4 测试与脚本断言

| 断言 | 文件 | 与三组的关系 |
| --- | --- | --- |
| "每个运行期文件都必须被嵌入" | `web_assets_test.go:10-45` | **直接遍历 `web/`**，剔除后必红 → 需按剔除前缀跳过 |
| 核心静态资源清单 | `knowledge_conclusions_test.go:1402` | 只列 `settings-init.js`、`themes/*`、`starmap*`，不受影响 |
| 静态服务器行为 | `static_assets_test.go:15` | 用 `fstest.MapFS` 构造，不受影响 |
| drawio 源码/行为（99 个脚本） | `scripts/test_drawio_*.cjs`、`drawio-*-browser-cases.cjs` | 读 `internal/server/web/vendor/drawio/js/…` 源码树，**构建标签不影响仓库文件** |
| 导出行为（5 个脚本） | `scripts/markdown-pdf-layout.test.cjs`、`browser-markdown-vector-pdf.cjs`、`browser-markdown-export-cancel.cjs`、`markdown-download-export.test.{js,ts}` | 同上；仅当用 lean 二进制跑浏览器验收才会失败 |
| 头像路径/审计（8 个脚本） | `scripts/test_avatar_pack_paths.cjs:12`、`avatar_asset_audit.cjs`、`pack_avatar_*.cjs` | 读写 `web/avatars/xiaomi-*`，只在 source 树内运行，不受构建标签影响；但**审计会校验文件 sha256**（见 §5.3） |
| `/api/config` 断言（67 处） | `internal/server/*_test.go` | 均为按字段断言，无整表 key 集合断言；新增字段须在默认构建里**不出现**（见 §4.4） |

---

## 四、方案：默认构建不变，lean 标签剔除

### 4.1 不变式（可验收的五条）

1. 默认构建（无标签）**行为与响应等价**：同一批文件、同样的 MIME/ETag/CSP/Cache-Control、同样的目录跳转；`/api/config` JSON 不新增字段（外加二进制内容因 embed 布局变化不可能逐字节相同，但载荷与功能一致）。
2. lean 构建只影响三组资产的**可服务性**，不影响任何 API、会话、插件、文件读写路径。
3. 剔除的 URL 在 lean 下返回 404，且**不落到 SPA/其他兜底**。
4. 前端在 lean 下不出现"转圈 15 秒"或"静默失败"，而是明确说明"该构建未包含"。
5. 仓库、`.git`、构建上下文不变——本方案只减二进制/镜像，不减仓库（仓库瘦身属 P2-2）。

### 4.2 embed 拆分

把 `server.go:43` 的一条指令拆成"核心一条 + 每组一条（带标签）"，`assets` 的类型和名字保持不变：

```go
// internal/server/assets.go（无标签，替换 server.go:40-44）
// 注意：go:embed 不支持反斜杠续行，多行只能写成多条指令、累加到同一个变量。
//go:embed web/*.js web/*.css web/*.html web/*.svg web/settings-schema.json web/motorola-voip-guide.md
//go:embed web/locales/*.js web/themes
//go:embed web/vendor/*.js web/vendor/*.md web/vendor/*.txt
//go:embed web/vendor/dxf-parser web/vendor/docx-preview web/vendor/urdf-loader
//go:embed web/vendor/highlight.js web/vendor/mobile-capture web/vendor/pdfjs
//go:embed web/avatars/*.svg web/avatars/*.png
var assets embed.FS
```

要点：
- `web/vendor/*` 不能用——它会递归收进 drawio 与 markdown-export。必须**逐个子目录点名**（`dxf-parser`、`docx-preview`、`urdf-loader`、`highlight.js`、`mobile-capture`、`pdfjs`）+ 顶层 `*.js/*.md/*.txt`。
- 头像只收根目录 `*.svg`、`*.png`（1.35 MB），两套包目录留给 lean 决定。
- 新增"防漂移"测试：遍历 `web/vendor` 与 `web/avatars` 的**顶层条目**，断言每一项要么被核心模式覆盖、要么在可选前缀名单里；新增一个 vendor 子目录却忘了归类时 CI 直接红。这是本方案唯一新增的硬约束。

```go
// internal/server/assets_optional.go   //go:build !lean

//go:embed web/vendor/drawio
var drawioAssets embed.FS

//go:embed web/vendor/markdown-export
var markdownExportAssets embed.FS

//go:embed web/avatars/xiaomi-enhanced web/avatars/xiaomi-original
var avatarPackAssets embed.FS

//go:build lean 时：不声明任何 embed，改为 404 挂载（见 4.3）
```

### 4.3 fs.FS 组合与 404 兜底

**推荐做法：在 handler 层组合，而不是造一个覆盖式 FS。**

每个可选组天然是一个完整子树，`fs.Sub` 之后直接挂在自己前缀上即可，不需要合并目录项：

```go
// server.go buildHandler 内，mux.Handle("/", …) 之前
mountOptionalAssets(mux)        // 核心 web 仍由原 "/" 处理器兜底

// assets_optional.go //go:build !lean
func mountOptionalAssets(mux *http.ServeMux) {
	mountTree(mux, "/vendor/drawio", drawioAssets, "web/vendor/drawio")
	mountTree(mux, "/vendor/markdown-export", markdownExportAssets, "web/vendor/markdown-export")
	mountTree(mux, "/avatars/xiaomi-enhanced", avatarPackAssets, "web/avatars/xiaomi-enhanced")
	mountTree(mux, "/avatars/xiaomi-original", avatarPackAssets, "web/avatars/xiaomi-original")
}

func mountTree(mux *http.ServeMux, urlPrefix string, set embed.FS, fsPath string) {
	sub, err := fs.Sub(set, fsPath)
	if err != nil { return }
	mux.Handle(urlPrefix+"/", http.StripPrefix(urlPrefix, staticAssetServer(sub)))
}
```

为什么不用 `fs.FS` 覆盖/union：`http.FileServer` 依赖 `Open`→`Stat`→`ReadDir`，两棵树同名目录（`vendor/`、`avatars/`）要合并 `ReadDir` 结果、还要处理"目录存在于两层、文件只在一层"的情况；实现约 100–150 行，且任何一处漏掉就会让目录列举返回 404/403。按前缀挂载把每棵树退化成独立 `FileServer`，**代码量不到 20 行，语义与今天完全一致**（目录 → `index.html`、目录补斜杠跳转都由 `FileServer` 负责）。

lean 版本：

```go
// assets_optional_lean.go //go:build lean
func mountOptionalAssets(mux *http.ServeMux) {
	for _, p := range []string{
		"/vendor/drawio/", "/vendor/markdown-export/",
		"/avatars/xiaomi-enhanced/", "/avatars/xiaomi-original/",
	} {
		prefix := p
		mux.Handle(prefix, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			http.NotFound(w, r)
		}))
	}
}
```

- 显式 404 而不是"漏给 `/` 兜底"：将来若给 `/` 加 SPA 回退或离线缓存，lean 的缺失路径仍然确定是 404。
- 未挂载的子路径（例如以后新增的第四组）在 lean 下会落到核心 `fs.Sub(assets,"web")`，因文件不存在自然 404——这就是"兜底"，但**不依赖它做主要行为**。
- `/vendor/drawio/` 的 CSP 分支留在原处：lean 下先命中 404 handler，CSP 头照常附加，无害。

### 4.4 前端降级与能力旗标

服务端只发一个**加法式**旗标，默认构建里不出现，保证默认 `/api/config` 与今天逐字节一致：

```go
// server.go config() 里，jsonOut 之前
payload := map[string]any{ /* 现有全部字段 */ }
if flags := omittedAssetFeatures(); len(flags) > 0 { payload["assetFeatures"] = flags }
jsonOut(w, 200, payload)

// assets_optional.go（默认）
func omittedAssetFeatures() map[string]bool { return nil }
// assets_optional_lean.go
func omittedAssetFeatures() map[string]bool {
	return map[string]bool{"drawio": false, "pdfExport": false, "avatarPacks": false}
}
```

前端三处 guard（都用 `state.config?.assetFeatures`，缺省视为全量）：

| 位置 | 行为 |
| --- | --- |
| `markdown-export.ts:857` 菜单 | `pdfExport===false` 时过滤 `pdf`/`png`/`appearance`，保留 `md`/`zip`；`appearance` 入口同时不再挂 `markdown-pdf-appearance.js` 的设置项 |
| `app.ts:9959` `setupDrawioFrame` | 进入即渲染占位（"当前为精简构建，未包含内置 draw.io 编辑器；可下载 .drawio 后用外部 draw.io 打开"），不创建 iframe、不启动 15 s 计时器；`app.ts:4297/12204` 两个调用点复用同一占位 |
| `app.ts:5550` 素材包列表 | `avatarPacks===false` 时不渲染两个 `builtin*` 条目（用户上传包照常显示）；锁屏头像位沿用 `avatar-player.ts:303-327` 的兜底，最多退到 `data-avatar-status="error"`，不抛异常 |

`markdown-pdf-header.css` 的 `@font-face` 在 lean 下会 404：只在打印/导出时触发，浏览器静默回退系统字体，无控制台阻断。可接受；如需干净，可在 lean 下改由 `markdown-pdf-style.ts` 动态注入该 CSS。

### 4.5 测试影响

| 测试 | 需要的改动 | 默认构建是否变化 |
| --- | --- | --- |
| `web_assets_test.go` | 增加 `for _, p := range omittedAssetPrefixes() { if path==p || strings.HasPrefix(path,p+"/") { return nil } }`；`omittedAssetPrefixes()` 默认返回 `nil` | 否（走原分支） |
| `knowledge_conclusions_test.go:1333/1405` | 无（`assets` 仍是 `embed.FS`，核心文件都在） | 否 |
| `static_assets_test.go:15` | 无（`staticAssetServer` 签名不变） | 否 |
| 67 处 `/api/config` 测试 | 无（默认不返回 `assetFeatures`） | 否 |
| `scripts/*drawio*`（99）、`scripts/markdown-*export*`（5）、`scripts/*avatar*`（8） | 无（读源码树）；CI 约束：这些脚本只允许跑默认构建 | 否 |
| 新增 | ① `TestEveryVendorEntryIsClassified`；② CI 增加 `go build -tags lean ./cmd/aide` 与 `go test -tags lean -run 'TestEmbeddedWebAssets|TestEveryVendorEntryIsClassified' ./internal/server` | 否 |

注意：`web_assets_test.go` 的遍历是**唯一**会因剔除而失败的测试；不要用"改断言为选择性跳过整棵树"来绕过，保留它对核心区的全量校验。

### 4.6 体积收益（按载荷推算）

| 构建 | 嵌入载荷 | 相对默认 | 说明 |
| --- | ---: | ---: | --- |
| 默认（无标签） | 269.2 MB | — | 与今天一致 |
| lean（三组全剔） | **14.8 MB** | **−254.4 MB（−94.5%）** | drawio −143.4、avatars 包 −72.4、markdown-export −38.7 |
| lean-viewer（可选后续） | 约 85–95 MB | 约 −180 MB | 只留 `stencils`+`img`+`images`+`mxgraph`+`shapes`+`viewer*`+`styles`（清单相加约 81 MB）叠在核心 14.8 MB 上；需改 drawio 入口与 stencil 按需加载，属独立提案，本文未实测 |

补充说明：
- `go:embed` 把文件字节原样放进二进制，**没有压缩**，所以载荷减少≈二进制减少；差异只有文件路径字符串与目录元数据（3646 个文件、路径约 30 万字节量级，<0.2 MB）。
- 同时减少 3646 个文件的嵌入条目：启动时 `embed` 目录构建与 `fs.Sub` 遍历的文件数从 4078 降到约 436，属于可感知但非主导的启动收益（未实测冷启动耗时）。
- **不减**仓库（272 MB 仍在工作树、`.git` 仍 400 MB）与 Docker 构建上下文（`COPY internal` 仍要拷贝全部源码），镜像收益来自最终阶段只拷二进制。若要减仓库，走 P2-2。

### 4.7 实施顺序（每步可独立回滚）

1. 抽 `assets.go`，把 `server.go:43` 拆成核心模式；默认构建仍全带（此步不引入标签，只做等价拆分）→ 跑 `web_assets_test` 确认绿。
2. 新增 `assets_optional.go`（`!lean`）与 `mountOptionalAssets`；默认构建走"核心 + 三组子树挂载"，**仍全带**。跑全量静态与浏览器测试，确认响应头/CSP/目录跳转无差异。
3. 新增 `assets_optional_lean.go` + `omittedAssetFeatures()`；CI 加 lean 编译与最小测试。
4. 前端三处 guard + `assetFeatures` 分支（默认路径不受影响）。
5. 发布：默认产物不变；lean 产物作为显式构建变体（先只在 CI 产出，不替换发行包）。
6. 保留 `/vendor/drawio/` CSP 特判与 `drawio-preview-safety.js` 等核心脚本——回滚只需删标签文件。

---

## 五、头像 WebP 再压缩（另附实测）

### 5.1 方法

用本机 Chromium（`--headless=new --allow-file-access-from-files`）把每张 webp 载入 canvas，按多档策略导出 `image/webp` 并统计字节：同分辨率 q0.90 / q0.85 / q0.75 / q0.70，以及缩到 1024 与 768 后 q0.85 / 0.75。**测量对象是 157 个静态图**；80 个含 `ANIM` 的动画 WebP 单列（canvas 只取首帧，测出的数值不可用）。

### 5.2 结果（静态 157 个，原始 37.8 MB）

| 策略 | 产出 | 相对原始 | 单帧有效像素 | 备注 |
| --- | ---: | ---: | ---: | --- |
| 同分辨率 q0.90 | 38.3 MB | 101.3% | 256 px | 反而变大，等价于"二次编码税" |
| 同分辨率 q0.85 | 34.4 MB | 91.1% | 256 px | 34 个文件变大（最多 +3%） |
| 同分辨率 q0.75 | 29.0 MB | 76.7% | 256 px | 省 8.8 MB，边缘/发丝开始出块 |
| 缩到 1024，q0.85 | 22.8 MB | 60.4% | 170 px | 省 15.0 MB，Retina 下明显变软 |
| 缩到 1024，q0.75 | 19.2 MB | 50.8% | 170 px | 省 18.6 MB，风险叠加 |
| 缩到 768，q0.85 | 15.3 MB | 40.6% | 128 px | 低于输入框 148 px 显示尺寸，不建议 |

对照原始编码参数（`scripts/pack_avatar_art.cjs:223-226`、`pack_avatar_enhanced.cjs:224-227`）：atlas `quality:91, alphaQuality:100, effort:5`，动画 `quality:87, effort:4, loop:0`，poster `quality:94`。**原图已在 q≈91，这就是同分辨率重编码几乎没有空间的原因。**

### 5.3 画质与流程风险

1. **二次编码损失不可逆**：atlas 是 36 帧拼图，重编码误差会累积到每一帧；当前每帧 256 px，而锁屏显示 172 CSS px、输入框 148 px——在 2× 屏上本来就只有 0.74× 密度，再降分辨率等于放弃 Retina。
2. **动画 WebP 不能走画布**：80 个文件 34.2 MB 含 `ANIM` 块，canvas 编码只保留首帧；必须在管线中用支持动画的编码器（sharp/libwebp anim）重做，且 `loop`/`delay` 参数要与 `manifest.json` 的 `durations` 对齐，否则动作会"卡住"或变速。
3. **审计哈希是最硬的门槛**：`scripts/avatar_asset_audit.cjs:35` 会校验 `art-audit.json` 里每个文件的 sha256（`sameFiles(record.files, fileHashes(...))`）。任何离线批量重编码都会让审计立刻失败；重压缩必须作为 `pack_avatar_*.cjs` 的**最后一步**并同步重写 `files` 哈希，或明确接受"重新生成 + 重新 review"。
4. **配额效应**：静态图全量 q0.85 只省 3.4 MB（9%），换不来一个数量级；要省 15 MB 以上必须动分辨率，而分辨率直接对应可见画质。

### 5.4 建议

- **不作为 P2-1 的主手段**。P2-1 的 254 MB 收益来自"整组可选"，头像再压缩的收益是 3–15 MB 量级，却引入画质与审计两条风险。
- 若仍要做，按此顺序：① 先把 80 个动画与 77 个 atlas 分开处理；② 动画用动画编码器重编，逐动作比对 `durations`；③ 静态图只做 q0.88–0.90 的无分辨率变化重编（按实测插值预期 −3%～5%，肉眼几乎不可见）；④ 全部产出走管线 + 审计重算 + 至少 3 个场景的人工对照（锁屏、输入框、设置预览）。
- 分辨率下调（1024）只能作为"lean/低配设备"的可选档，不能替换默认资产。

---

## 六、风险与未验证项

1. **未做二进制 diff**：本文的 −254 MB 是 `go:embed` 载荷推算，不是 `go build` 前后对比（本机无 Go 工具链）。落地第一步应在 CI 记录 `ls -l` 与 `go tool nm -size` 基线。
2. **drawio 的 lean 体验**：`setupDrawioFrame` 的 15 s 超时是前端计时器，服务端 404 不会提前解除；必须靠 `assetFeatures` 或占位分支，否则用户会看到"加载超时"这种误导性文案。
3. **内置包与用户设置**：`virtual-avatar-settings.json` 里若 `activePack` 指向 `builtin-whale`，lean 下应自动回落到用户包或 `xiaomi-character.png`；该回落逻辑在前端，需一并验证（`app.ts:5513` 起）。
4. **`/api/config` 载荷**：`assetFeatures` 默认不出现是硬约束；若图省事总是返回，默认构建的 JSON 会变，需要重新核对 67 处 `/api/config` 断言。
5. **未来新增 vendor 目录**：没有"分类测试"就会静默漏嵌（默认构建少了文件、只在运行时 404）。§4.2 的 `TestEveryVendorEntryIsClassified` 是必要配套，不是可选项。
6. **`staticAssetServer` 的 ETag 代价（既有问题，未改）**：首次请求会对整文件做 sha256 并按需 gzip；`integrate.min.js` 21 MB 首次访问会触发一次全量哈希与压缩。这与 drawio 是否内置无关，但 lean 下该路径不存在，问题自然消失。
7. **镜像/安装包未实测**：最终镜像只拷二进制，理论上同幅缩小；离线 tar、A/B 升级包的封包大小需在 CI 里再测。

---

## 七、复现命令

```bash
cd aide

# 1) 三组体量（字节，不含 block 对齐）
python3 - <<'PY'
import os
def tot(p):
    t=n=0
    for dp,_,fn in os.walk(p):
        for f in fn:
            if f.startswith('.'): continue
            t+=os.path.getsize(os.path.join(dp,f)); n+=1
    return t,n
for p in ['internal/server/web/vendor/drawio','internal/server/web/vendor/markdown-export',
          'internal/server/web/avatars','internal/server/web/avatars/xiaomi-enhanced',
          'internal/server/web/avatars/xiaomi-original']:
    t,n=tot(p); print(f"{p:52s}{t/1048576:8.1f} MB {n:5d}")
PY

# 2) 嵌入总量（按 server.go:43 的模式复算）
#    核心模式见 §4.2；下面按"全量模式"复算 269.2 MB

# 3) 引用面
rg -n "vendor/drawio|markdown-export|/avatars/" internal/server --glob '!internal/server/web/vendor/**' --glob '!internal/server/web/avatars/**'
rg -n "go:embed" internal/server --glob '*.go'

# 4) 头像编码参数与审计
rg -n "webp\(" scripts/pack_avatar_art.cjs scripts/pack_avatar_enhanced.cjs
rg -n "fileHashes|sameFiles" scripts/avatar_asset_audit.cjs

# 5) 二进制基线（有 Go 工具链的机器上）
go build -mod=vendor -trimpath -ldflags "-s -w" -o /tmp/aide-full ./cmd/aide && ls -l /tmp/aide-full
go build -mod=vendor -trimpath -tags lean -ldflags "-s -w" -o /tmp/aide-lean ./cmd/aide && ls -l /tmp/aide-lean
```

WebP 实测（Chromium headless + canvas）脚本的要点：`--allow-file-access-from-files` 打开本地图，`canvas.toDataURL('image/webp', q)` 取字节，按 `ANIM` 块先把动画文件排除。

---

## 附：本文边界

- 只回答三组资产的引用面、lean 剔除方案、二进制收益与头像再压缩取舍；不含 drawio 内部按需加载（viewer-only）、字体子集化、pdfjs/mermaid 延迟加载（这些是 P2-1 的另一半，需各自单独量）。
- 未运行 `go build`/`go test`/`node` 测试，未改动任何 `.go`/`.ts`/资产；文中所有代码片段是**方案示意**，不是已落地实现。
- 体积为字节统计（`os.path.getsize` 求和），`du` 数字因 block 对齐略大，正文以字节为准。

---

## 实施记录（2026-12-11，已落地服务端部分）

按 §4、§5 实施，默认构建行为不变，新增 `lean` 构建标签：

- `internal/server/assets_core.go`：核心 `assets`（vendor 逐个子目录点名，避免 `web/vendor/*` 递归吃回 drawio）。
- `internal/server/assets_optional.go`（`!lean`）：`drawioAssets` / `markdownExportAssets` / `avatarPackAssets` 三条独立 embed，`mountOptionalAssets` 按 URL 前缀各挂一个 `staticAssetServer`，不造 union FS。
- `internal/server/assets_optional_lean.go`（`lean`）：同名函数注册显式 404；drawio 前缀额外返回一段说明 HTML，避免 iframe 里空白等待 ready 握手。
- `server.go`：删除整块 embed，构造 mux 时调用 `mountOptionalAssets`；`/api/config` 改为先组装 map，仅当 `optionalAssetFeatures()` 非空才追加 `assetFeatures`（默认构建不出现该字段，响应逐字节不变）。
- 测试：`web_assets_test.go` 跳过四条可选前缀；新增 `assets_optional_test.go`（默认构建验证三条 embed 非空、四个前缀实际可服务）与 `assets_lean_test.go`（lean 下三条前缀 404、旗标非空）。
- 前端消费 `assetFeatures`（2026-12-11 补齐）：`markdown-export` 菜单在 `markdown-pdf` 缺失时只留 md/zip，drawio 帧直接给出说明，头像设置过滤两套内置鲸鱼包并在旧设置指向 404 资源时回退到可见包；默认构建五项菜单与内置包行为不变。

实测（`aide-test:go-node`，未 trimpath、未 `-s -w`）：

| 构建 | 二进制 |
| --- | --- |
| 默认 | 315,489,707 B（300.9 MiB） |
| `-tags lean` | 49,216,364 B（46.9 MiB） |

差 **266.3 MB（−84.4%）**，与 §3 的嵌入载荷推算（−254.4 MB，按文件字节求和）相差 2.9 MB（约 1%），属链接期对齐与节区布局差异。仓库工作树与 `.git` 不变，lean 只减二进制/镜像。
