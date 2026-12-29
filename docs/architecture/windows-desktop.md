# Windows 独立工作台窗口

对应 [#751](https://github.com/skyelan1999/aide/issues/751)；构建关闭竞态修复跟踪于 [#812](https://github.com/skyelan1999/aide/issues/812)。用户确认 `a6728b16` 的 Windows 浏览器主工作台和插件均能正常打开；这次适配补充独立应用呈现，不重新引入 Concept03 布局。

## 源码安装与窗口

Git 源码目录运行 `build.bat` 编译当前单 EXE 宿主与后端镜像，成功后启动；后续 `start.bat` 复用已安装的版本，不隐式编译。已有后台服务、Docker 项目、端口及数据迁移流程保持。Mac 的 AppKit 宿主不参与 Windows 构建。

首次引导激活启动器时会在同一文件系统内替换目标。Windows 暂时拒绝文件移动或报告共享冲突时，引导最多重试 12 次。超过次数或遇到其他错误时构建停止，保留原启动器。相关验收见 [#1213](https://github.com/skyelan1999/aide/issues/1213)。

Windows 窗口使用 Microsoft Edge WebView2 Runtime；窗口、标签和系统面板由原生 C++ 宿主管理，不显示浏览器地址栏。需要系统已经安装兼容的 WebView2 Runtime。缺少或初始化失败会报告错误，不静默打开普通浏览器，也不自动下载/安装 Runtime。SDK 只在显式构建时从官方 NuGet 下载，固定版本与 SHA256，Loader DLL 和许可声明嵌入原有单 EXE；启动时只释放并校验本安装私有缓存中的 Loader，不在线编译或下载 SDK。

默认启动进入独立 Aide 窗口。同安装再次启动激活已有窗口，不启动第二份后台服务。单页时用 `Ctrl+T` 或窗口系统菜单的「New tab」新建标签，多页时也可点击 `+`。用 `Ctrl+W` 关闭当前标签，或点击标签上的 `×`、中键点按标签。关闭非活动标签会保留当前标签，关闭活动标签则选择相邻标签。`Ctrl+Tab` 和 `Ctrl+Shift+Tab` 前后切换标签，`Ctrl+R` / `F5` 刷新，`Ctrl+,` 打开既有设置。`Ctrl++` / `Ctrl+-` 每次调整当前标签 10%（50% 至 200%），`Ctrl+0` 还原。原生标签共用该安装的 WebView2 profile，保留原有工作台内容、布局与插件沙箱；本地 `window.open` 由带 deferral 的 NewWindowRequested 接入应用内新标签，外部网页仅在用户操作时交系统浏览器。并发标签最多 16 个。

系统文件选择和网页脚本对话框由 WebView2 承载。下载先显示原生保存对话框，取消不写文件；权限与下载事件先取得 COM deferral，再调度原生面板，避免事件内嵌套消息循环。麦克风/摄像头仅本机主工作台可申请，需用户确认。检测到输入草稿、插件、Markdown 或文件编辑器有未保存的修改，或无法确认页面状态时，关闭会询问，取消保留标签；关闭最后标签只退出 GUI，保留后台任务。桌面子进程启动时先取得本安装单实例锁，并在私有状态目录登记 PID 与进程创建时间，然后才初始化服务和窗口。显式构建请求正常关闭后等待桌面进程确实退出；如果旧进程仍在初始化、窗口尚未出现，也会等窗口出现后再关闭。超时会保留旧程序并提示处理未保存确认，不强制杀 GUI。

## OpenAI 官网余额

装有提供官网账单入口的 OpenAISupporter 时，余额卡提供「手动打开官网」。点击后复用 WebView2 已有的外部链接处理，由 Windows 默认浏览器打开官方账单页。不会发起 Safari 关联，也不把已有的官网余额快照当成 Windows 上的实时余额。登录留在浏览器内；不读取浏览器 Cookie，不同步余额。macOS 的原生 Safari 关联流程不变。

## 原生标题栏、标签和图标

对应 [#757](https://github.com/skyelan1999/aide/issues/757) 与 [#779](https://github.com/skyelan1999/aide/issues/779)。Windows 原生宿主在普通模式绘制 32 DIP 高的标题栏，左侧三个圆形按钮的直径为 14 DIP，圆心从左到右位于 16、39、62 DIP，标题从 84 DIP 开始。窗口激活时显示红、黄、绿，悬停时显示操作图标。失去焦点后改用灰色。高对比度模式保留系统标题栏和系统颜色。

- 红色按钮关闭窗口，沿用所有标签的未保存内容检查。黄色按钮最小化，绿色按钮切换全屏，按住 Alt 点击绿色按钮可最大化或还原。
- 拖动标题栏移动窗口，双击切换最大化，右键打开系统菜单。用 F11 切换全屏，Esc 退出全屏。窗口边缘支持缩放，保留系统拖动贴靠。绿色按钮悬停显示全屏图标，Windows 的贴靠布局可用 Win+Z 调出。
- 支持 DWM 圆角和边框颜色的系统使用系统合成效果，旧系统按其窗口管理器能力显示。当前标签的明暗模式和窗口激活状态共同决定标题栏配色。独立星图与 Markdown 页面只能更新外观，不能调用主工作台的身份验证接口。

单页时 WebView2 填满客户区，隐藏原生标签栏与新建按钮。多页时在标题栏下方显示 36 DIP 原生标签栏，右侧固定新建按钮，工作台内保留原有字标。标签外的空白区可以拖动窗口，标签、关闭按钮和溢出箭头保持独立点击区域。

标签宽度随窗口和数量收紧，原生溢出箭头保留独立区域，不新增内部网页滚动条。使用 Segoe UI 与系统字体平滑偏好，不强制 ClearType；文本对比不足时换用可读色，保留键盘焦点。主页面配色继续通过既有受限 appearance 消息同步；插件不能修改原生身份验证桥。

EXE 嵌入现有 Aide 蓝底白色 a 标志，含 16/20/24/32/40/48/64/96/128/256 像素图标；窗口大小图标和任务栏使用内置资源，启动不下载图标。构建链接资源同时声明 Common Controls v6 和 PerMonitorV2；收到 DPI 变化后更新字体、几何和图标，再使用系统建议的窗口矩形。资源对 AMD64/ARM64 共用，普通 Windows/Linux 构建直接消费已提交的 ICO。维护者在 macOS 可运行 `python3 scripts/build-windows-icon.py`，复用原有原生图标渲染器生成 ICO；无需安装第三方图形包，不参与 Windows 启动。

Windows runner 的窄窗口和合成 WM_DPICHANGED 截图用于验证宿主响应；不代表已在实体廉价显示器或多显示器硬件上测试。

多页时标签平分可用宽度，标题使用 12 DIP 常规字重居中显示。浅色和深色下，选中标签都比底栏更亮，圆角半径为 12 DIP。悬停或键盘焦点到达时，左侧显示关闭图标，标题保持原位。按住关闭图标后拖出再释放会取消关闭。Windows 高对比度使用系统高亮配对颜色并始终显示关闭图标。每个标签无法保持最小点击宽度时仍使用原生溢出滚动。

工作台在首屏按 Windows 平台选择中英文混排字体。常规配色下，WebView2 的会话、文件和设置区使用无端部箭头的圆角滚动条，高对比度下保留系统滚动条。引用列表过长时可以独立滚动，下方保留添加入口和文件操作区。引用行宽度不超过 350 CSS 像素时，中继和 MCP 操作换到第二行。刷新列表保留当前工作空间的滚动位置和按钮焦点，新增中继仅展示配置，连接仍需手动触发。

## 会话、证书与身份验证

桌面子进程仅通过参数接收安装路径；它自行校验现有实例并经私有 Docker 管道读取 transport token 和当前服务证书。Token 不出现在子进程命令行、桌面日志或插件新页链接中。TLS 仅对精确 localhost 原点、端口及一致叶证书作例外，同时检查证书有效期和 localhost 名称；没有全局忽略证书错误或写入系统信任根。

profile 位于当前用户 LocalAppData 的 `Aide/Desktop/<安装摘要>/`，与浏览器普通 profile 分离，按安装隔离并设置当前用户 DACL。Windows Hello 使用系统 WebAuthn API；私钥由 Windows 认证器管理，系统处理指纹、面容或 PIN，应用不保存账户密码。首次用账户密码进入「设置 → 数据与账户 → 账户 → 绑定 Windows Hello」完成单独绑定；浏览器凭据保留。系统不可用或取消时仍可用账户密码。

原生桥仅公开 status/create/get，接收有界 JSON，限制当前可见主工作台顶层文档；插件页、iframe、其他原点/端口不能调用身份验证。API 返回标准 WebAuthn 注册和签名响应，继续由服务端执行挑战、原点、公钥、UV、一次性、过期和锁代际检查，原生布尔值不能解锁。切换/隐藏/关闭窗口会取消进行中的系统认证，导航代际变化后不交付旧结果。Hello 不代替重启后用密码派生保险库主密钥的既有规则。

## 验证范围

```text
python scripts/test_windows_desktop.py
node scripts/plugin-workbench-tabs.test.cjs
node scripts/native-touchid.test.cjs
python scripts/agent-route.py verify quick
```

`Windows Desktop Check` 只做验证，不调用 Delivery 或发布 Release：Linux 分别交叉编译 AMD64/ARM64；Windows runner 用单独测试 EXE 和合成 localhost TLS 服务，实际检查 WebView2 窗口、应用内新标签、共享存储、沙箱 MessagePort、插件页原生桥隔离、未保存关闭取消及下载取消。测试 EXE 不编译进产品；测试不读真实账户、启动 Docker 或发起真实 Hello 注册/签名。合成界面不等于 Compare/ProfessionalProject 真正功能或用户设备验收。

精确通过/未执行项、源码与构建证据见 [任务记录](../tasks/windows-desktop-20261103.json)。Windows Hello 硬件签名、用户环境完整 build/start 和实际插件操作仍须在对应 Windows 设备验证，不能用跨编译或隔离窗口测试替代。


### Windows/macOS 电脑控制能力矩阵

Windows 电脑控制入口位于 `native/windows-launcher/computer_bridge.hpp`。它遵循同一组批准应用和工作台调用约定，并按 Windows 前台输入与 UI Automation 能力返回平台结果。

| macOS 路由或能力 | Windows 行为 | 状态与边界 |
|---|---|---|
| `/v1/resolve-app`、`/v1/foreground-app` | 枚举可见窗口并返回进程、PID、窗口标题和应用规则；操作前再次核对批准的 PID/规则 | 支持；锁定或不可交互桌面拒绝发现与控制 |
| `/v1/snapshot` | 返回前台窗口 PNG、HWND、物理像素和屏幕坐标；附带最多 160 条 UI Automation 可访问名称及其矩形 | 支持 Windows 原生替代；位置来源标为 `uia`，不是 OCR。UIA 不可用时截图仍可用，`textLocations` 为空。不会把编辑框值带入位置列表 |
| `/v1/inspect` | 有界只读 UI Automation 树：深度 10、最多 320 个访问节点/160 个返回控件、8 秒截止；跳过密码控件 | 支持；敏感控件不返回，目标变化会丢弃结果 |
| `/v1/click`、`/v1/type`、`/v1/key`、`/v1/drag`、`/v1/scroll` | 对当前获批前台窗口输入；复核进程和窗口身份，限制坐标、拖拽时间与滚动幅度；全局串行化。拖拽失败时释放鼠标键 | 支持前台操作；不在后台向窗口注入输入 |
| `/v1/open-browser` | 打开所选的 Windows 浏览器并返回应用身份 | 支持；应用选择由 Windows 窗口和进程规则完成 |
| `/v1/browser-page-balance` | 无 Safari 专属页面均衡路由 | 有意不提供；Windows 用户按应用发现结果选择目标窗口 |
| 后台可访问性读取/操作 | `backgroundRead=false`、`backgroundControl=false`；UIA 检查仍要求当前获批前台窗口 | 有意限制为前台，避免对非当前窗口执行隐式输入 |
| `/v1/permissions/screen-recording`、`/v1/permissions/accessibility` | 无 macOS TCC 设置页路由；`/healthz` 报告 Windows 会话和可用能力，锁屏/安全桌面拒绝读取和操作 | 使用 Windows 会话安全与 Aide 逐次批准；不是 macOS 权限提示的复制 |
| 虚拟控制指针与操作串行化 | 非激活、可点击穿透的指针提示；输入与截图操作共用串行通道，并自动消失 | 支持 Windows 原生替代 |

Windows 截图里的 `textLocations` 只包含 UI Automation 暴露的可访问名称，不承诺对无障碍节点的像素 OCR；调用方可依据 `source: "uia"` 判断来源。这个差异与锁屏拒绝策略均保留在能力矩阵中，不能当作 macOS 行为完全相同。

UI Automation 的 Document 控件只有在提供方明确报告可写时才返回 `AXTextArea`；只读或无法确认的文档返回 `AXDocument`。`nativeControlType` 保留 Windows 控件类型编号，便于识别未映射的控件。密码控件仍被排除。

自动审批携带的控件角色、标签、值和位置会在操作前重新核对；可读取的编辑内容附带 SHA256 摘要，超过 65,536 个 UTF-16 单元或无法读取时不允许自动执行编辑操作。Windows 使用前台输入，`focusOnly` 请求后台虚拟焦点时会明确拒绝；需要输入时先使用普通点击聚焦。

2026-12-18 旧版 Windows 原生标签栏的历史截图已按 96、144、192 DPI、明暗主题、窗口宽度和标签数量逐组复核：[96](../testing/evidence/windows-chrome-before-after-96-20261218.png)、[144](../testing/evidence/windows-chrome-before-after-144-20261218.png)、[192](../testing/evidence/windows-chrome-before-after-192-20261218.png)。截图来自托管 Windows 的原生窗口，DPI 通过 `WM_DPICHANGED` 模拟；物理多显示器切换需另行验证。

### 前台操作、控件读取与离线听写

Windows 原生电脑控制可以对已批准的前台窗口执行拖拽、滚动等操作，验证进程和窗口身份，输入串行执行，不允许后台控制。只读 UI Automation 检查受前台窗口、授权范围及节点数限制，不返回密码控件的内容。虚拟指针仅提示已批准操作，不授予额外权限。

Windows Desktop Check 会从独立的合成前台窗口保存经过像素和上下文核对的 PNG 载荷到 CI 产物，供活动草稿集成验收使用。载荷仅来自测试窗口，不采集用户桌面内容。

活动草稿验收使用 `scripts/ci/windows_desktop_capture_draft.py`、Windows Desktop Check 产物中的 `desktop-smoke.exe`、`WebView2Loader.dll` 和 `capture-fixture.json`，以及独立的 Aide 测试服务。脚本通过原生 WebView2 消息传递同一载荷，检查实际上传的 PNG 摘要和上下文、重复票据、切换会话与未发送状态。需要 Python Playwright；运行 `--help` 查看参数。`--isolated` 表示服务可丢弃，脚本会创建测试会话及附件。

Windows 本机听写须在活动工作台发起，并且每次会话明确确认后才开启麦克风。识别由系统 SAPI 及本机语言组件处理；Aide 不上传音频、不回退到云服务。切换、隐藏、最小化或关闭窗口会取消。自动化包含隔离原生夹具、截图延迟预算和拖拽失败释放注入。`scripts/test_windows_desktop_capture.py` 另以真实 Win32 前台测试窗调用原生截图路径，检查 PNG 头、像素尺寸、应用/窗口/时间上下文，以及前台 HWND 变化后的拒绝；它不代替截图送达活动 Aide 草稿的实机验收。真实桌面工作流、真实麦克风及代表性应用仍需在 Windows 上验收。

Windows 从已安装的 Microsoft SAPI 识别器中选择简体中文引擎，系统默认识别语言可以不同。安装了简体中文语音和识别组件的 Windows 可运行 `pwsh -File scripts/test_windows_speech_offline.ps1`，使用本地合成 WAV 验证离线中文听写。缺少组件时退出码为 77；该测试不打开麦克风，真实设备和 WebView2 的授权流程仍需单独验收。

插件工作台在独立的顶层 WebView2 页面中打开时，Windows 宿主会为该页面注入仅用于语音的桥接。宿主核对工作台路由和活动窗口，每次开始录音都显示本机确认框。其他原生操作仍受各自的页面权限约束，插件沙箱只通过工作台消息通道请求语音能力。

停止听写时，宿主先清除专用进程内识别器缓冲的音频，再释放语法和输入设备。`python scripts/test_windows_speech_bridge.py` 使用合成静音验证此关闭路径，不开启麦克风。

Windows 桌面提供单独的现场验收脚本。构建 Windows 桌面检查产物后，可在支持的 Windows 设备上运行：

```powershell
python scripts/ci/windows_desktop_speech_live.py --allow-microphone --artifacts .agent-state/windows-desktop --expect 项目 --expect 文件 --seconds 15
```

脚本会自动回答隔离测试窗口的拒绝和允许确认框，检查 Windows 记录的麦克风使用状态，并验证听写和停止后的会话撤销。录音期间需有包含预期词语的真实语音输入。可用 `--sample` 播放本地 WAV，设备的回声消除可能过滤回放，因此回放失败不能证明识别器故障。报告只记录匹配数量和状态，不保存音频或听写原文。该测试默认不在 CI 中启动。

Windows 源码检出会保留第一方 Web TypeScript 和 JavaScript 的 LF，避免生成结果及文本检查受 Git 自动换行影响。第三方资源继续保留上游字节。可运行 `python scripts/test_windows_checkout_line_endings.py` 验证启用 `core.autocrlf` 的实际检出。

无扩展名的 `scripts/tts-setup` 和提交钩子也固定使用 LF，确保 Windows 检出的脚本可在 Linux 容器中运行。
