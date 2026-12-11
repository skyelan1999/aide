# 文档索引

本页由 `python3 scripts/measure/docs-index.py` 从 `docs/` 全量生成，请勿手工编辑；新增、改名或删除文档后重新生成。

共 568 篇；带一级标题 562 篇（可检索率 98%）。`images/`、`archive/` 不参与索引，历史证据保留在原处。

人工维护的入口页见 [文档中心](README.md) 与 [文档分层规则](documentation-map.md)。

## 目录

- [根目录](#根目录)（36）
- [agent](#agent)（2）
- [architecture](#architecture)（62）
- [design](#design)（4）
- [designs](#designs)（5）
- [en](#en)（42）
- [plugins](#plugins)（16）
- [prd](#prd)（20）
- [proposals](#proposals)（2）
- [releases](#releases)（17）
- [requirements](#requirements)（4）
- [reviews](#reviews)（343）
- [security](#security)（11）
- [testing](#testing)（4）

## 根目录

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [PRD.md](PRD.md) | aide 产品需求文档（PRD） | aide = **AI + IDE**，面向**可信单用户**的本地 AI 开发工作台。它把项目文件、AI 对话、修改提案、工具调用、运行轨迹与命令执行放进同一个浏览器工作空… |
| [README.md](README.md) | Aide 文档中心 | 维护日期：2026-11-28；当前源码基线为 `be525318`。[v0.1.19.0-RC2 预发布](https://github.com/skyelan1999/a… |
| [agent-core.md](agent-core.md) | Agent 内核：项目指令、权限、CLI 与工作区差异 | 本文描述当前源码中的运行时能力。仓库根目录用于维护 Aide 的 `AGENTS.md` 开发路由，与任务执行时读取用户工作区项目指令不是同一套机制。 |
| [architecture.md](architecture.md) | aide 架构与接口索引 | 项目引用的下载脚本远程目录及 SFTP 中继实现、读写边界与部署步骤见 [远程目录中继](reference-relay.md)（Issue #644，源码功能，发行状态见任… |
| [assistant-voice-call.md](assistant-voice-call.md) | 原生实时语音通话 | 助理页面「语音通话」使用 Qwen3.8 Omni Flash Realtime 的原生音频会话。浏览器连续采集麦克风，AudioWorklet 转为 16 kHz 单声道 … |
| [builtin-background.md](builtin-background.md) | 工作台外观与背景 | 设置 → 通用 → 外观提供配色、明暗主题与工作台背景；快捷键在对应设置页配置。 |
| [continuity-handoff.md](continuity-handoff.md) | 连续工作、历史、成果与知识星图交接 | 历史专项交接：以下目录、406 候选包和未完成项是 2026-10-18 当时状态，保留以便追溯；本文不是当前开发目录或发布状态入口，也不自动恢复已停止的专项工作。当前版本从… |
| [continuity-operations.md](continuity-operations.md) | 连续工作操作、排障与交付手册 | 历史专项手册：以下目录、Windows PowerShell 入口及验收状态对应 2026-10-18。当前 start/build 职责、Windows 原生 BAT/EX… |
| [customization.md](customization.md) | 按专业场景扩展 aide | aide = AI + IDE，主旨是让人更专注于专业工作。本文介绍需要扩展时的开发方法，不是产品的使用前提。开发 AI 可以复用已有能力，按明确的场景和验收标准完成二次开发… |
| [debug-api.md](debug-api.md) | 外部 AI 机器可读诊断接口（/api/debug） | 面向**外部 AI / 脚本 / SDK** 的只读诊断接口。默认关闭；开启后通过一条**独立调试令牌**访问，全程审计、白名单脱敏。 |
| [demo-guide.md](demo-guide.md) | 实际界面演示手册 | 本手册按真实操作截图编排，基线 `0fef6411`（2026-10-17）。环境、示例数据和原图校验和见[截图证据](ui-evidence.md)。演示不使用虚构的 AI… |
| [docker-maintenance.md](docker-maintenance.md) | Aide 停止与 Docker 清理 | Windows 标准入口直接调用原生 C++ EXE，无 PowerShell 回退。源码包使用 `build.bat` 在 Docker 内编译当前原生启动器，已有旧 EX… |
| [documentation-map.md](documentation-map.md) | 文档分层与维护规则 | 维护日期：2026-11-28；核对源码 `be525318`。本页管理文档职责和有效范围，不汇总为一次“全仓功能验收”；本次已复核现行入口，历史计划、任务、审阅、发行与截图… |
| [doubao-handoff-20261018.md](doubao-handoff-20261018.md) | AIDE 给豆包的目标与开发交接 | 编写日期：2026-10-18。本文按用户要求编写，接手方为豆包。**本轮源码修复与验收已完成，并已交付main；本文作为豆包接手文档定稿。** 本轮确认的源码交付提交为`9… |
| [features.md](features.md) | 当前功能说明与使用入口 | 维护日期：2026-11-28；当前源码基线 `be525318`，覆盖 main 后续源码说明。公开程序仍以 [Releases](https://github.com/s… |
| [industrial-long-conversation-support.md](industrial-long-conversation-support.md) | aide 超长对话与工业复杂任务支持说明 | 日期：2026-10-12；现行说明复核：2026-11-28（main `be525318`） |
| [installation.md](installation.md) | 安装、升级与首次启动 | 包名中的架构指 **Linux Docker 引擎架构**，不是浏览器架构。完整包包含各宿主的启动文件及对应镜像；仅使用同一 Release 实际存在的附件。历史轻量启动包不… |
| [local-dependency-image.md](local-dependency-image.md) | 本地依赖镜像与启动恢复 | 本文保留 2026-10-15 的依赖镜像与桌面验收记录，涉及 dependencies-v1、自动构建与旧开关的内容是历史实现，不是现行操作入口。当前依赖基线为 depen… |
| [mimo-tts.md](mimo-tts.md) | 助理朗读与通话 | 在「设置 → 助理与语音 → 语音助理」选择一个模型提供商。朗读与通话复用该连接在「模型设置」中的活动密钥。打开页面、切换提供商或保存模型设置时自动检索。朗读也可以选择当前可… |
| [plugin-checkout-migration.md](plugin-checkout-migration.md) | 插件运行文件与源码分离 | 插件源码、安装包与 Release 仅在各自 `aide-pkg-*` 仓库维护，市场登记分发。Aide 主仓库不再携带插件副本，Docker 镜像不预装插件，首次启动也不自… |
| [plugin-protocol.md](plugin-protocol.md) | aide 插件协议标准（v1.2 + v1.3 工作台候选扩展） | 当前模块职责见[软件模块说明](architecture/modules.md)；插件工坊入口；不是新插件功能验收。 |
| [plugin-usage.md](plugin-usage.md) | 插件从哪里开始用 | 在右侧打开 **插件 → 已安装**，找到插件后点 **怎么使用**。每个安装包都有这个入口；插件停用或载入失败时也能查看说明。插件卡片按字母分组，可搜索名称、简介或包 ID… |
| [project-goals-knowledge.md](project-goals-knowledge.md) | 项目目标、验收与知识决策记录 | 本页描述 2026-11-13 的源码增补，基于既有任务规划、执行/交付回执和项目 token 记忆。**v0.1.19.0-RC2 安装包不包含本次增补**；源码、安装包与… |
| [project-impact-workflows.md](project-impact-workflows.md) | 变更影响与分阶段业务流程 | 这是 2026-11-13 的源码能力，基于现有知识星图、任务规划、插件工具、文件审批和[目标验收](project-goals-knowledge.md)。**已发布的 v… |
| [qwen-token-plan.md](qwen-token-plan.md) | 通义千问 Token Plan 接入 | 1. 打开“模型设置”，添加“通义千问 Token Plan（个人版 / 团队版）”提供商。 |
| [reference-relay.md](reference-relay.md) | 远程目录中继（源码功能，Issue #644） | 项目文件的“引用”支持 **远程中继目录**。先离线保存远程设备地址与共享目录，再下载配置好的 Python 脚本，在保存文件的设备上手动运行。Aide 通过中继读写该固定目… |
| [release-guide-0.1.19.md](release-guide-0.1.19.md) | 0.1.19.0 RC2 使用与迁移说明 | RC1 仅保留失败候选的源码标签，没有公开程序 Release。RC2 补齐 Docker 测试阶段的冻结市场清单输入后重新验收；市场所标最低宿主 RC1 可由 RC2 或更… |
| [render-test.md](render-test.md) | 渲染测试文档 | 这是**加粗**、*斜体*、~~删除线~~、`inline code`。 |
| [runtime-bundle.md](runtime-bundle.md) | 运行包、显式构建与恢复 | 按 2026-11-28 main 源码 `be525318` 核对。[English](en/runtime-bundle.md) · [安装](installation.… |
| [system-integration-20261205.md](system-integration-20261205.md) | 全量业务系统性联调与优化记录 | 日期：2026-12-05 |
| [system-overview.md](system-overview.md) | aide 系统方案、状态机与运行机制 | 现行专题：[模块与调用链](architecture/modules.md) · [实际截图演示](demo-guide.md) · [管理权限与功能边界](features… |
| [ui-evidence.md](ui-evidence.md) | 实际使用截图与证据范围 | 2026-10-17 对照源码 `0fef6411`。下列图片全部由实际运行的 Aide 浏览器界面直接采集，未使用设计稿、AI 生成图片、拼接或改字。当前正文插图统一引用本… |
| [user-guide.md](user-guide.md) | aide 使用指南 | 按图操作见[演示手册](demo-guide.md)；完整新增能力见[功能说明](features.md)。 |
| [verification.md](verification.md) | aide 验证记录 | 用户指定后续实际桌面验收从仓库根 `start.command` 打开，当前以 `aide/start.command` 为准。保留启动日志并核对实际容器、端口和浏览器；测试… |
| [website.md](website.md) | aide 产品主页 | 独立静态站点源文件位于 `site/`，用于 GitHub Pages 产品展示；应用工作台仍由 Go 服务提供。主页不依赖 npm、CDN、外部字体或后端接口。 |
| [workspace-paths.md](workspace-paths.md) | macOS 工作目录选择 / Workspace selection | 工作目录与 Docker 可访问范围是两项不同配置。浏览器可以选择已挂载范围内的任意目录；保存工作目录不会自动添加新的 Docker 挂载。 |

## agent

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [agent/ADAPTERS.md](agent/ADAPTERS.md) | 客户端接入 | 打开项目时以 aide 为工作目录。先读对应入口，再使用同一个任务 JSON。 |
| [agent/WORKFLOW.md](agent/WORKFLOW.md) | aide 统一开发工作流 · v1 | aide = AI + IDE，产品主旨是让人更专注于专业工作。本路由用于开发与维护 aide，并支持按专业场景扩展；先复用已有能力，再实现必要改动，交付可验证的源码、文档和… |

## architecture

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [architecture/2026-09-21-model-profiles.md](architecture/2026-09-21-model-profiles.md) | 模型参数 Profile 与策略路由 · 系统设计（增量） | `startTask` 请求体新增可选字段：`{"strategy":"auto"\|"manual","profile":"<id>"}`（缺省 = manual + def… |
| [architecture/2026-09-21-multi-model-context.md](architecture/2026-09-21-multi-model-context.md) | 多模型管理与上下文统计 · 系统设计（增量） |  |
| [architecture/2026-09-21-settings-panel.md](architecture/2026-09-21-settings-panel.md) | 设置中心 · 系统设计（增量） | 约束：动画只依赖 transition + 类切换；thumb 位置由 JS 测量并写 CSSOM（CSP `style-src 'self'` 禁 style 属性，CSS… |
| [architecture/2026-09-21-theme-switching.md](architecture/2026-09-21-theme-switching.md) | 主题与配色系统 · 系统设计（增量） | 1. `style.css` 与 `index.html` 中**颜色字面量归零**；字面量只允许出现在 `themes/**`（FR-49 / A1）。 |
| [architecture/2026-09-21-version-management.md](architecture/2026-09-21-version-management.md) | 版本号管理与自动流程托管 · 系统设计（增量） |  |
| [architecture/2026-09-25-touchid-webauthn-unlock.md](architecture/2026-09-25-touchid-webauthn-unlock.md) | Touch ID / WebAuthn 解锁 · 技术方案（任务6 调研产出） | `reason='use-localhost'` 时按钮旁提示「请用 http://localhost:8097 打开本页以启用触控 ID」。 |
| [architecture/adaptive-parallel.md](architecture/adaptive-parallel.md) | 兼容路径：执行中的并行机会评估 | 现行说明复核：2026-11-28，main `be525318`。本页仅描述旧 `ParallelProgress` 检查点和分析路径；新聊天默认使用[异步执行环境](..… |
| [architecture/aide-cicd.md](architecture/aide-cicd.md) | Aide 本体 CI/CD | 构建产物只包含 Aide 主仓库。公开插件以既有发布包单独下载安装验收，不进入运行包/SDK；不收集用户工作区、用户安装的插件、商业源码或私有安装包。仓库内 `plugins… |
| [architecture/aide-technical-whitepaper.md](architecture/aide-technical-whitepaper.md) | Aide 技术白皮书：面向项目的可审阅 AI 工程执行系统 | 作者：**Skye Lan** |
| [architecture/artifact-execution.md](architecture/artifact-execution.md) | 制品任务执行与独立验收 | 用户通过自然语言提出资料整理、CAD 建模或其他制品任务后，由 Aide 自行盘点来源、实现、实际执行、处理错误和自测。外部开发者负责补齐通用能力及独立验收。不能把外部开发者… |
| [architecture/assistant-live.md](architecture/assistant-live.md) | Page-owned work coordinator | 当前模块职责见[软件模块说明](modules.md)；工作统筹和模型设置入口；没有执行真实语音或模型任务。 |
| [architecture/assistant-openai-speech.md](architecture/assistant-openai-speech.md) | 助理 OpenAI 朗读 | 本功能让助理回复、导览与已有朗读队列选择 OpenAI 语音，保留千问和自动／本地／Edge／浏览器引擎。最初实现基线为 `0e1b02fa`，后续增加独立通话与模型绑定；本… |
| [architecture/cad-preview.md](architecture/cad-preview.md) | STEP/STP optional preview | STEP preview is provided by the public [STEP Viewer plugin](https://github.com/skyelan1… |
| [architecture/capability-dashboard.md](architecture/capability-dashboard.md) | 连接与插件能力仪表（源码候选） | 设置 → 连接与能力。页面将启用配置、最近的插件宿主登记、守护进程状态及具体检查结果分开显示。打开页面和“重读能力状态”仅读取状态；每30秒在当前可见设置页重读，不自动连接远… |
| [architecture/code-layout.md](architecture/code-layout.md) | 代码目录导航 | 当前模块职责见[软件模块说明](modules.md)；软件模块的实际工作台入口。 |
| [architecture/codex-plugin-host.md](architecture/codex-plugin-host.md) | Codex Bridge host lifecycle in the plugin | Issue: https://github.com/skyelan1999/aide/issues/615 |
| [architecture/context-recovery.md](architecture/context-recovery.md) | Context recovery and incomplete output | Issue: [#580](https://github.com/skyelan1999/aide/issues/580). Applies to normal execut… |
| [architecture/continuity-roadmap.md](architecture/continuity-roadmap.md) | Aide 连续工作与知识能力目标 | 用户于 2026-10-09 授权全部执行。总目标处于进行中；以下不是已经完成的功能列表。 |
| [architecture/crash-diagnostics.md](architecture/crash-diagnostics.md) | 崩溃与异常诊断 | 工作台和知识星图在设置脚本之前同步加载独立监测模块，能记录初始化阶段的脚本异常。异常提示只显示一次，手动打开详情后可查看错误代码、事件编号、源文件位置和已遮蔽常见凭据的堆栈。… |
| [architecture/data-layout.md](architecture/data-layout.md) | 数据目录分层与完整性自愈 | aide 把数据分为三类边界：**程序（镜像只读）/ 项目（绑定挂载，用户所有）/ 状态（启动目录私有绑定挂载）**。 |
| [architecture/decentralized-messages.md](architecture/decentralized-messages.md) | 去中心化消息中心 | 当前模块职责见[软件模块说明](modules.md)；消息设置与账户名启用门槛；没有开启跨设备通信。 |
| [architecture/development-toolbox.md](architecture/development-toolbox.md) | 精简运行镜像与可选开发工具 | 默认 `Dockerfile` 最终阶段从 Python slim 基础镜像重新开始，不继承 Go 工具链层。运行镜像保留 Python 3.12、Node 24、Git/S… |
| [architecture/diagnostics.md](architecture/diagnostics.md) | 模块与插件异常定位 | 此功能用于回答“哪个模块、哪个插件版本、哪次任务、在哪一阶段失败”。它复用系统日志和已有诊断包，并增加有界的结构化事件记录；不改变授权、重试、任务结果、沙箱或插件返回值。 |
| [architecture/dwg-preview.md](architecture/dwg-preview.md) | DWG 二维预览 | 在项目文件或引用来源中点击 `.dwg` 即可查看二维图纸。滚轮和 ± 缩放、拖动平移、“适应”恢复全图；触屏可拖动。工具栏保留“下载原文件”；错误可重试。图纸不会因打开而发… |
| [architecture/execution-contract-prototype.md](architecture/execution-contract-prototype.md) | 执行契约研究原型 v1 | 第一阶段任务：`execution-contract-prototype-20261129`；第二阶段任务：`execution-contract-go-20261129`。… |
| [architecture/execution-policy.md](architecture/execution-policy.md) | 可配置执行策略 | 当前模块职责见[软件模块说明](modules.md)；管理权限是独立授权层，不代替执行策略。 |
| [architecture/harness-integration.md](architecture/harness-integration.md) | Harness 机制集成（源码与隔离候选已验收） | 任务：`harness-integration-20261007`。用户要求集成 Codex、Claude Code、DSH 可借鉴机制；“加密”为笔误，不增加数据加密。 |
| [architecture/knowledge-map.md](architecture/knowledge-map.md) | 星图 | 现行说明复核：2026-11-28 · main `be525318`；功能验收及发布状态以对应任务账本和发布记录为准，文中的历史增量记录保留原日期。 |
| [architecture/launcher-contract.md](architecture/launcher-contract.md) | 标准启动器接口（#640） | 本规范落实 [issue #640](https://github.com/skyelan1999/aide/issues/640)，取代旧的“start 自动比较源码并编译… |
| [architecture/launcher-storage.md](architecture/launcher-storage.md) | 启动目录持久化 | 通过 `start.command`、`start.sh`、`start.bat → aide-launcher.exe` 或开发启动脚本启动时，应用数据保存在启动器所在目录… |
| [architecture/linux-desktop.md](architecture/linux-desktop.md) | Linux 独立工作台 | 源码目录、Ubuntu 启动包和全量安装包提供 `bash desktop.sh`。Linux 上首选 Debian 12、Ubuntu 24.04 或提供 GTK 3 与 … |
| [architecture/linux-settings-parity.md](architecture/linux-settings-parity.md) | Aide 设置 · Linux 实现对照 | 基线 main `299157c3`。设置有 28 个一级入口、56 个 schema 控件，消息和通知另由消息组件渲染。表中“共享”是源码层确认走同一 Web 和后端，不是… |
| [architecture/local-plugin-mcp.md](architecture/local-plugin-mcp.md) | 本机插件 MCP：Codex 接入 | 在 **设置 → 通用 → 无障碍设置 → 允许本机 Codex 通过 MCP 调用插件** 启用。开关与「允许外部 AI 接入调试」完全独立，首次使用默认关闭，用户确认过的… |
| [architecture/macos-desktop.md](architecture/macos-desktop.md) | macOS 独立工作台窗口 | 对应需求 [#746](https://github.com/skyelan1999/aide/issues/746)。AppKit 与 WKWebView 承载原有工作台，… |
| [architecture/markdown-editing-export.md](architecture/markdown-editing-export.md) | Markdown 编辑布局、导出与文件历史 | Markdown 编辑工具栏使用单行紧凑布局。图片、文件、链接、draw.io 和每种常用 Markdown 模板都以同一层级的图标按钮呈现，不再放进下拉菜单；窄屏时可在整行… |
| [architecture/memory-access.md](architecture/memory-access.md) | 记忆单向可见与流式输出桥接 | 当前模块职责见[软件模块说明](modules.md)；来源可见/可写状态；不证明模型已读到内容。 |
| [architecture/memory-neural.md](architecture/memory-neural.md) | 记忆神经：已撤下 | 2026-10-10 用户反馈效果未达预期，移除产品入口、独立页面、绘图和 API。源码与历史设计已保存为[备用提案](../proposals/memory-neural-… |
| [architecture/mixsoul.md](architecture/mixsoul.md) | MIXSoul assistant memory | MIXSoul is an optional built-in assistant engine. Set `AIDE_ASSISTANT_ENGINE=mixsoul` i… |
| [architecture/mobile-capture.md](architecture/mobile-capture.md) | Opt-in mobile collection bridge (source change) | A generic, bounded collection service for installed workbenches. It does not implement … |
| [architecture/model-led-agent.md](architecture/model-led-agent.md) | 模型驱动的执行循环 | 自动策略下的自动 AI 工作流改为 `agent` 工具循环，模型选择步骤与顺序。手动策略、明确指定的阶段、已经开始固定三阶段的旧暂停任务仍保留原流程。重试保留 `workf… |
| [architecture/modules.md](architecture/modules.md) | 软件模块与职责说明 | 基线：2026-11-28，`be525318`。本页是实现职责索引；原理、状态和设计取舍见 [技术白皮书](aide-technical-whitepaper.md)。旧截… |
| [architecture/native-editor-session-v1-proposal.md](architecture/native-editor-session-v1-proposal.md) | 原生编辑器会话 v1 · 最小宿主契约提案 | 状态：供BrdPlan最终准确契约接续的设计建议，未实现/未部署，不是现有插件能力。响应用户在BrdPlan中手画、微调、保存重开的要求。保留TestBench当前运行挂载、… |
| [architecture/office-viewer.md](architecture/office-viewer.md) | Office 文档内联查看方案（docx / xlsx / pptx） | 纯 JS 保真渲染 pptx 非常困难（版式/母版/动画）。可选： |
| [architecture/orchestration-observability.md](architecture/orchestration-observability.md) | Core orchestration: timing and result receipts | The two parallel paths remain separate: `conversation_parallel.go` runs model-only anal… |
| [architecture/personality-evolution.md](architecture/personality-evolution.md) | 可演化性格系统：触发持久化与安全微调 | 小秘的默认性格强调收听和澄清、协作交接、何时提醒以及自然口语；不会因交互次数而后台重写。手动优化只补充已有设置，不是声音画像。显式启动的声音画像仍是独立功能，按原有解锁与样本… |
| [architecture/plugin-file-handlers.md](architecture/plugin-file-handlers.md) | 插件优先的文件预览与修改 | 用户启用插件后，工作区及受支持文件引用优先使用关联插件预览/编辑。宿主只增加一次通用接口，后续扩展名由独立插件声明，不需要逐格式修改原生分支，没有新增默认捆绑插件。 |
| [architecture/plugin-market.md](architecture/plugin-market.md) | 官方插件市场 · 第一版 | 核对日期：2026-10-18。市场目录/网站仓库：[aide-pkg-shop](https://github.com/skyelan1999/aide-pkg-shop)… |
| [architecture/plugin-routing.md](architecture/plugin-routing.md) | 商店插件路由与按需安装 | 商店维护能力索引，Aide 宿主负责匹配、工具加载和安装权限。无需安装额外路由插件，也不将独立插件重新捆绑进宿主。 |
| [architecture/plugin-task-scheduling.md](architecture/plugin-task-scheduling.md) | 插件任务依赖与资源调度 | 状态：统一插件入口已接入资源预约；显式插件任务图正在候选分支接入，见本文末尾。候选的部署和验收状态以[任务图账本](../tasks/plugin-dependency-pl… |
| [architecture/propeller-aero.md](architecture/propeller-aero.md) | Propeller CAD & BEMT capability | Source: `plugins/propeller-aero/{index.js,worker.py,manifest.json,README.md}`. Protocol… |
| [architecture/release-cadence.md](architecture/release-cadence.md) | 主线每周发布 | 从正在收尾的 RC7 之后，Aide 主线公开 Release 降为每周一次。公开预发布（RC）也计入，避免通过增加 RC 频率绕开政策。门禁按相邻公开版本至少间隔 7×24… |
| [architecture/reminder-schedules.md](architecture/reminder-schedules.md) | 提醒中心的单次定时执行 | 消息 → 提醒 → 新建提醒，在「到点操作」选择「执行任务」，填写未来的执行时间、执行指令与目标。默认依然是「仅提醒」。目标可以是小秘，或现有普通会话的编号（例如 12 对应… |
| [architecture/research-evidence.md](architecture/research-evidence.md) | 来源驱动的调查与工程交付流程 | Aide 按当前任务调查来源、保存参数依据，再决定是否具备近似建模条件。不同模型可给出相似的受约束结论；流程不保证逐字或数值一致，也不内置某个厂商的参数作为调查结果。 |
| [architecture/resumable-file-transfers.md](architecture/resumable-file-transfers.md) | 文件管理的大文件传输 | 文件面板的「复制到」「移动到」「下载」以及拖放/选择上传使用传输中心（工具栏 ⇅）。本地文件、local/skill 引用、SSH 工作区、独立 SFTP 和 workspa… |
| [architecture/session-approval.md](architecture/session-approval.md) | 会话级自动审批与防篡改审计 | 原有“手动审批 / 辅助审批”继续由 `ApprovalPolicy` 全局管理。新增的 `Session.ApprovalMode` 只覆盖所属会话，不写全局策略，也不影响… |
| [architecture/software-updates.md](architecture/software-updates.md) | 软件升级与 A/B 槽 | 当前行为以[标准启动器接口](launcher-contract.md)、[安装说明](../installation.md)和[运行包与恢复](../runtime-bun… |
| [architecture/ssh-storage.md](architecture/ssh-storage.md) | SSH 与存储配置 | 本页描述0.1.17.0 RC1发行线源码；当前发布与完整门禁状态见[发行记录](../reviews/release-0.1.17.0-RC1-2026-10-08.md)… |
| [architecture/starmap-file-preview.md](architecture/starmap-file-preview.md) | 星图文件预览与原文位置 | 普通点击文件预览复用当前标签，通过既有只读文件页展示支持的格式，并提供返回星图入口。返回地址只接受同源星图路径及 channel、code 参数。星图离开前保存现场，不请求浏… |
| [architecture/task-artifact-delivery.md](architecture/task-artifact-delivery.md) | 任务产物的交付验证 | 生成文件的任务要有本任务的新建、修改或实际写入证据，才能标记`delivered`。模型说“已完成”或链接一个原有文件，不足以证明交付。原有路径、内存权限、非空文件及类型检查… |
| [architecture/terminal-session-features.md](architecture/terminal-session-features.md) | Terminal 会话复制、Telnet 与 X11 的宿主配套 | Paired release: Terminal 1.6.0 requires Aide 0.1.18.0 RC2 or newer. See [plugin PR #3](… |
| [architecture/windows-desktop.md](architecture/windows-desktop.md) | Windows 独立工作台窗口 | 对应 [#751](https://github.com/skyelan1999/aide/issues/751)；构建关闭竞态修复跟踪于 [#812](https://gi… |
| [architecture/workflow-file-bindings.md](architecture/workflow-file-bindings.md) | 工作流文件绑定的宿主访问边界 | 文件绑定节点只允许 `read_file`、`list_files` 和 `write_file`，按节点声明的文件或目录路径与读写权限检查；不能使用未绑定引用来源、命令、M… |

## design

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [design/current-workbench.md](design/current-workbench.md) | 当前工作台交互设计 | 2026-10-17 历史界面快照，源码 `0fef6411`。本页描述当时已经可见的交互布局，配图全部来自[实际运行截图](../ui-evidence.md)，不据此声称… |
| [design/macos-ui.md](design/macos-ui.md) | aide · macOS 界面优化 | 日期：2026-09-23。分支：`feat/macos-ui`。此次由 Codex 直接设计、修改和浏览器目视检查，DSH 的 UI 任务已停止。 |
| [design/ui-calm-2026-10-02.md](design/ui-calm-2026-10-02.md) | UI 克制化与长时间工作体验记录 | 日期：2026-10-02 |
| [design/virtual-avatar-original-art.md](design/virtual-avatar-original-art.md) | 小鲸：统一虚拟形象与动画素材 | 2026-10-01，按用户最新要求，aide 与小秘共用一个虚拟形象、一套素材包和显示设置。角色沿用用户参考图里的蓝发、鲸尾、圆脸、蓝眼睛、白色头饰与深蓝金边女仆裙。聊天框… |

## designs

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [designs/DESIGN-001-辅助审批执行意图数据与审批卡片设计.md](designs/DESIGN-001-辅助审批执行意图数据与审批卡片设计.md) | DESIGN-001 · 辅助审批执行意图数据与审批卡片设计 | 1. 保持审批请求/操作本体不变，以 pending shell command、Task.AgentRoot 与当前 Change 列表为唯一摘要来源。 |
| [designs/DESIGN-002-辅助审批风险分层与Git工作区保护设计.md](designs/DESIGN-002-辅助审批风险分层与Git工作区保护设计.md) | DESIGN-002 · 辅助审批风险分层与Git工作区保护设计 | 1. 保持既有工作树改动不覆盖；新增纯函数确定性门禁与 `.git` 路径保护，辅助审核继续只对具体待审对象做一次性判断。 |
| [designs/designs-index.md](designs/designs-index.md) | 设计索引 | 共 2 个文档 |
| [designs/execution-environments-20261101.md](designs/execution-environments-20261101.md) | 按需执行环境设计（2026-11-01） | 环境收尾先以固定缓冲区流式计算文件摘要；未修改文件不加载到提案内存，也不复制为变更产物。变更文件流式保存到产物目录，再以跨块 UTF-8／无 NUL 校验识别文本；二进制只保… |
| [designs/parallel-file-drafts-20261101.md](designs/parallel-file-drafts-20261101.md) | 独立文件草稿并行候选 | 将明确独立的既有文件修改从“多个分析草稿，再由主模型重新生成全部内容”改为“工作者生成限定文件的完整内容，主执行器通过普通 write_file 登记提案，再作最终说明”。写… |

## en

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [en/PRD.md](en/PRD.md) | Product requirements and acceptance boundaries | Aide is a single-user, local-first AI development workbench with controlled file source… |
| [en/README.md](en/README.md) | Aide documentation | The maintained English guides below describe the public application. They distinguish s… |
| [en/architecture/data-layout.md](en/architecture/data-layout.md) | Data Directory Layering & Integrity Self-Healing | aide separates storage into three boundaries: **program (read-only image) / projects (b… |
| [en/architecture/memory-access.md](en/architecture/memory-access.md) | One-Way Memory Visibility and Live-Output Bridge | aide (the AI workbench) and 小秘 (the voice secretary) share one process, but their memor… |
| [en/architecture/personality-evolution.md](en/architecture/personality-evolution.md) | Evolvable Personality: Persisted Triggers & Safe Fine-tuning | Aide's persona affects regular chat only. Existing prompts and enabled states survive u… |
| [en/architecture.md](en/architecture.md) | Architecture and API guide | Maintained core baseline: `be525318`, 2026-11-28. The detailed [technical whitepaper (C… |
| [en/assistant-voice-call.md](en/assistant-voice-call.md) | Native realtime voice calls | The assistant's Voice call entry uses a Qwen native realtime audio session. AudioWorkle… |
| [en/customization.md](en/customization.md) | Customize Aide for a professional workflow | Aide combines AI with an IDE-style workbench. Customization is optional: start with an … |
| [en/debug-api.md](en/debug-api.md) | External AI Machine-Readable Diagnostics API (/api/debug) | A **read-only** diagnostics surface for **external AI agents, scripts and SDKs**. Off b… |
| [en/development-workflow.md](en/development-workflow.md) | Development workflow and AI clients | Read `AGENTS.md`, `docs/agent/WORKFLOW.md` and `docs/agent/router.json` before changing… |
| [en/docker-maintenance.md](en/docker-maintenance.md) | Stop Aide and clean Docker build cache | Run maintenance launchers from the relevant source checkout or offline installation. St… |
| [en/documentation-map.md](en/documentation-map.md) | English documentation coverage and historical evidence | English product documentation is maintained by topic against main source `be525318` (20… |
| [en/features.md](en/features.md) | Features and operating boundaries | Core update: 2026-11-28, main source `be525318`. New multi-X chat has an active main ru… |
| [en/installation.md](en/installation.md) | Installation, updates and first launch | Architecture names refer to the Docker engine, not the browser. A full package contains… |
| [en/knowledge-map.md](en/knowledge-map.md) | Knowledge map: search, history and evidence | Open the knowledge-map action from the file panel to connect the current conversation/w… |
| [en/localization.md](en/localization.md) | Interface localization | Settings → Language offers two immediate-action buttons: 中文 and English. Preferences ar… |
| [en/operations.md](en/operations.md) | Operations, verification and release handoff | Use the repository's `AGENTS.md`, `docs/agent/WORKFLOW.md` and `docs/agent/router.json`… |
| [en/plugin-protocol.md](en/plugin-protocol.md) | Plugin protocol and extension contracts | A plugin is trusted JavaScript loaded by `internal/server/plugin_host.js` in the Aide c… |
| [en/plugin-usage.md](en/plugin-usage.md) | Where to start with plugins | Open **Plugins → Installed**, find a plugin and select **How to use**. This entry remai… |
| [en/plugins/comm-serial.md](en/plugins/comm-serial.md) | Serial Port Plugin (comm-serial) | A **resident daemon plugin** built on [serialport](https://serialport.io/) (`@serialpor… |
| [en/plugins/comm-ssh.md](en/plugins/comm-ssh.md) | SSH Communication Plugin (comm-ssh) | A **resident daemon plugin** built on [`ssh2`](https://www.npmjs.com/package/ssh2). It … |
| [en/plugins/comm-tcp.md](en/plugins/comm-tcp.md) | TCP Communication Plugin (comm-tcp) | A **long-running daemon plugin** with zero third-party dependencies, built on Node's bu… |
| [en/plugins/comm-udp.md](en/plugins/comm-udp.md) | UDP Communication Plugin (comm-udp) | A **long-running daemon plugin** with zero third-party dependencies, built on Node's bu… |
| [en/plugins/daemon-protocol.md](en/plugins/daemon-protocol.md) | aide Plugin Protocol v1.2 · Resident Daemon Host Framework | v1.1 `call` is a **short-lived process**: every tool call spawns a fresh `node` process… |
| [en/plugins/pjplan.md](en/plugins/pjplan.md) | PjPlan project document plugin | PjPlan provides decimal-class lookup, filename generation, and starter templates for co… |
| [en/plugins/sqlite.md](en/plugins/sqlite.md) | SQLite database plugin | SQLite is independently distributed under MIT in [aide-pkg-sqlite](https://github.com/s… |
| [en/project-goals-knowledge.md](en/project-goals-knowledge.md) | Project goals, acceptance and decision records | These are source additions dated 2026-11-13, extending existing plans, execution/delive… |
| [en/project-impact-workflows.md](en/project-impact-workflows.md) | Change impact and staged business workflows | These source additions dated 2026-11-13 reuse the existing knowledge map, plans, plugin… |
| [en/release-guide-0.1.19.md](en/release-guide-0.1.19.md) | 0.1.19.0 RC2 usage and migration | RC1 remains an unpublished candidate source tag. RC2 restores the frozen marketplace lo… |
| [en/runtime-bundle.md](en/runtime-bundle.md) | Runtime packages, explicit builds and recovery | Use start.command on macOS, start.bat on Windows or bash start.sh on Linux. Start reuse… |
| [en/security/config-backup.md](en/security/config-backup.md) | Security: config backup & cross-version compatibility | Config backup (`POST /api/config/export` / `POST /api/config/import`) packs all aide se… |
| [en/security/dpia-template.md](en/security/dpia-template.md) | aide Data Protection Impact Assessment (DPIA) Template · GDPR Art.35 | Version: 0.1.11.0-RC1 |
| [en/security/eu-compliance.md](en/security/eu-compliance.md) | eu-compliance |  |
| [en/security/password-hashing.md](en/security/password-hashing.md) | Security: Password Hashing & Key Derivation (KDF) | Before 0.1.11, a bare **SHA-256** did two jobs at once: |
| [en/security/privacy-policy-template.md](en/security/privacy-policy-template.md) | aide Privacy Policy Template | Effective date: [2026-__-__] |
| [en/security/secret-vault.md](en/security/secret-vault.md) | Security: Unified Secret Vault | Previously the workspace SSH login password and private key were stored in plaintext at… |
| [en/security/security-audit.md](en/security/security-audit.md) | aide Security Audit Report | aide is a **local-first** AI workbench: the backend runs as a single container, bound b… |
| [en/security/tls.md](en/security/tls.md) | Security: HTTPS/TLS entry hardening | Before 0.1.11 the main port was **plain HTTP**. Tokens (access-token, Bearer credential… |
| [en/security/tts-local.md](en/security/tts-local.md) | Local Offline TTS (sherpa-onnx) | Local offline TTS lets the assistant speak entirely on-device: text never leaves the ne… |
| [en/security/voice-cloning.md](en/security/voice-cloning.md) | Voice Cloning & Personalized Voice (#36) | Let 小秘 (the life persona) speak in the user's (or an authorized person's) timbre instea… |
| [en/user-guide.md](en/user-guide.md) | User guide | Messages now contains Chats, Contacts, Transfers and Reminders. Communication settings … |
| [en/workspace-paths.md](en/workspace-paths.md) | Workspaces, references and document destinations | A workspace is the identity and execution scope of a project. Its working directory, au… |

## plugins

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [plugins/autonomous-confirmation.md](plugins/autonomous-confirmation.md) | 自主执行与必要询问 | 每轮聊天和工作流的最新指令携带统一执行策略。用户在任务范围内的既有授权持续有效；可逆的常规步骤、只读查询和沿来源链接查证按合理默认值继续，不以阶段完成为理由再次确认。 |
| [plugins/comm-serial.md](plugins/comm-serial.md) | 串口通讯插件（comm-serial） | 基于 [serialport](https://serialport.io/)（`@serialport/bindings-cpp`）的**常驻守护（daemon）插件**，… |
| [plugins/comm-ssh.md](plugins/comm-ssh.md) | SSH 通讯插件（comm-ssh） | 基于 [`ssh2`](https://www.npmjs.com/package/ssh2) 的**常驻守护（daemon）插件**，把 aide 变成一个可脚本化的 SS… |
| [plugins/comm-tcp.md](plugins/comm-tcp.md) | TCP 通讯插件（comm-tcp） | 零第三方依赖的**常驻守护（daemon）插件**，基于 Node 内置 **`net`** 模块，用于在回环网络上做 TCP 通讯的探测、录制、回放与模拟。面向协议调试、设… |
| [plugins/comm-udp.md](plugins/comm-udp.md) | UDP 通讯插件（comm-udp） | 零第三方依赖的**常驻守护（daemon）插件**，基于 Node 内置 **`dgram`** 模块，用于在回环网络上收发 UDP 数据报、做规则模拟应答与组播加入/离开。… |
| [plugins/computer-browser-control.md](plugins/computer-browser-control.md) | 浏览器与电脑控制 | 现行说明复核：2026-11-28，main `be525318`。电脑控制已是 Aide 内置能力，不再以独立 `computer-control` 插件作为当前安装方式；… |
| [plugins/current-time.md](plugins/current-time.md) | 当前日期时间插件 | `current-time` 是 aide 默认启用的轻量插件，提供 `get_current_datetime` 和 `get_week_number` 两个工具。它直接读… |
| [plugins/daemon-protocol.md](plugins/daemon-protocol.md) | aide 插件协议 v1.2 · 常驻守护（Daemon）宿主框架 | v1.1 的 `call` 是**短命进程**：每次工具调用都新起一个 `node` 进程，执行完即退出，进程结束即释放它占用的 socket / 端口。这对一次性工具（读写… |
| [plugins/docker-mcp.md](plugins/docker-mcp.md) | Docker MCP 接入 | 引用来源支持本地程序（stdio）和 HTTP 网关（Streamable HTTP）。模型接口与 MCP 服务使用独立配置；配置 MCP 不会把模型密钥交给该服务。 |
| [plugins/lunar-calendar.md](plugins/lunar-calendar.md) | 农历日历插件 | `lunar-calendar` 默认启用，向模型提供只读工具 `get_lunar_date`。省略 `date` 时查询中国标准时间（Asia/Shanghai）的今天；… |
| [plugins/markdown-history.md](plugins/markdown-history.md) | Markdown 历史版本 | `markdown-history` 为原生保存服务支持的插件。新版镜像内置安装，首次注册默认启用；已保存的启用／停用状态及设置保持不变。设置 → 文件查看与渲染中的“Mar… |
| [plugins/office.md](plugins/office.md) | Aide 内置 Office 文档 | 在文件面板直接打开 DOC、DOCX、ODT、XLS、XLSX、ODS、PPT、PPTX 或 ODP。Aide 使用内置 LibreOffice Writer、Calc 和 … |
| [plugins/pjplan.md](plugins/pjplan.md) | PjPlan 项目文档插件 | PjPlan 按随包十进制分类目录提供分类查询、规范文件名和常用项目管理文档模板。配置位于“设置 → 插件 → PjPlan 项目文档”。 |
| [plugins/python-tool-package.md](plugins/python-tool-package.md) | aide Python 工具包 | Python 工具以 ZIP 插件包导入，JS 入口负责向 aide 注册工具，再调用包内 Python 脚本。普通 `.js` 插件仍按原来的单文件方式上传。 |
| [plugins/sqlite.md](plugins/sqlite.md) | SQLite 数据库插件（sqlite） | 零第三方依赖的普通插件，基于 Node 内置 **`node:sqlite`**（`DatabaseSync`），可离线运行、免原生编译。用于在授权的挂载根内读写 SQLit… |
| [plugins/web-research-workflow.md](plugins/web-research-workflow.md) | Aide 网页研究流程 | 每次上下文构造从 `contextToolsFor` 取得经过插件加载状态和 DisabledTools 过滤的工具 schema。在最新任务指令中注入当前能力和执行事实要求… |

## prd

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [prd/2026-09-21-model-profiles.md](prd/2026-09-21-model-profiles.md) | 模型参数 Profile 与策略路由 · 增量 PRD | 系统配置： |
| [prd/2026-09-21-multi-model-context.md](prd/2026-09-21-multi-model-context.md) | 多模型管理与上下文统计 · 增量 PRD |  |
| [prd/2026-09-21-settings-panel.md](prd/2026-09-21-settings-panel.md) | 设置中心（品牌入口 + JSON 管理 + 主题收纳）· 增量 PRD |  |
| [prd/2026-09-21-theme-switching.md](prd/2026-09-21-theme-switching.md) | 增量 PRD：主题与配色系统（light / dark / system） | 1. **无法支持明色**：颜色散落在几十处字面量中，改 `:root` 变量对绝大多数元素无效。要支持明色主题，**必须先把所有颜色令牌化**——这是本次改造的核心工作量，… |
| [prd/2026-09-21-version-management.md](prd/2026-09-21-version-management.md) | 版本号管理与自动流程托管 · 增量 PRD |  |
| [prd/2026-10-15-session-run-interaction.md](prd/2026-10-15-session-run-interaction.md) | 会话运行控制与流式输出 | 任务：[session-run-interaction-20261015](../tasks/session-run-interaction-20261015.json)。用… |
| [prd/2026-10-16-knowledge-conclusion-evolution.md](prd/2026-10-16-knowledge-conclusion-evolution.md) | 知识时光：结论与依据演变 | 承接原任务“按时间比较真实节点增改移除、历史依据与结论演变”。本次重点偏好尚未收到回复，先同时覆盖AI和文档两类；这是实现假设，不是用户新增授权或回答。基线 main `dc… |
| [prd/2026-10-16-knowledge-http-evidence.md](prd/2026-10-16-knowledge-http-evidence.md) | 按钮到服务的静态证据链 | 对应原连续工作目标的“星图路径探索”，不是新增运行时追踪功能。基线 main `584aa9b`。现有 HTML、事件注册、HTTP 请求和 Go 路由之间缺少桥接，仅有函数… |
| [prd/2026-10-16-workbench-harmony.md](prd/2026-10-16-workbench-harmony.md) | 工作台协调性补充打磨 | 用户要求整体界面更协调，微调图标、边框、高宽与渲染，并支持动态背景。本轮沿用已有[工作台背景](2026-10-16-workbench-polish.md)，不重做会话运行… |
| [prd/2026-10-16-workbench-polish.md](prd/2026-10-16-workbench-polish.md) | 工作台协调与动态背景 | 用户要求整体打磨图标、边框、尺寸与渲染，支持加载动态背景。 |
| [prd/2026-10-19-lock-sync-recovery.md](prd/2026-10-19-lock-sync-recovery.md) | 锁屏跨页同步与解锁恢复 | 用户报告：多个页面锁屏状态不同步，解锁后会话／请求恢复异常。任务 [lock-sync-recovery-20261019](../tasks/lock-sync-recov… |
| [prd/2026-10-19-message-notifications.md](prd/2026-10-19-message-notifications.md) | 消息未读、未完成事项与免打扰机制（设计稿） | 状态：已进入实现候选；详见任务中的实际验收证据。任务：[message-notifications-20261019](../tasks/message-notificati… |
| [prd/2026-10-19-urdf-preview.md](prd/2026-10-19-urdf-preview.md) | 项目文件 URDF 机器人预览 | 任务：[urdf-preview-20261019](../tasks/urdf-preview-20261019.json)。需求：在项目文件中支持 URDF 预览。实现与… |
| [prd/2026-10-19-workbench-response-latency.md](prd/2026-10-19-workbench-response-latency.md) | 工作台交互响应优化 | 用户反馈使用反应有延迟。先处理已能复现的 UI 等待链路，不把接口、模型生成、渲染、宿主挂载混为一个指标。 |
| [prd/2026-10-22-auto-ai-model-router.md](prd/2026-10-22-auto-ai-model-router.md) | AutoAiModelRouter · MIT 插件与宿主扩展 | 用户需求：安装启用插件后模型栏顶部出现 Auto；多倍率按独立子任务选择已配置的不同厂家/API/模型并发；1X 按编排阶段切换；能力档案依据官方资料预置，运行期不联网更新，… |
| [prd/2026-10-22-multiple-local-directories.md](prd/2026-10-22-multiple-local-directories.md) | 多个本地目录挂载 | 状态：实现与隔离验收；不代表生产部署或 Windows 实机验收。 |
| [prd/2026-10-22-provider-supporter.md](prd/2026-10-22-provider-supporter.md) | 服务商计价与余额支持插件 | 用户授权：将 DeepSeek 计价与余额从 Aide 内置逻辑拆为插件；增加阿里百炼同等插件。费用支持按提供商、密钥、模型分别设置与归属。两个用户指定公开仓库保留独立源码，… |
| [prd/2026-10-22-pw-binary-host-boundary.md](prd/2026-10-22-pw-binary-host-boundary.md) | ProfessionalWorkflow binary host boundary | Aide supplies the manual session, approval, model and scoped tool bridges. The separate… |
| [prd/2026-11-16-office-collabora.md](prd/2026-11-16-office-collabora.md) | Office 插件：Collabora Online 与 Aide AI 集成 | 用户明确要求将 Collabora Online 接入 Office 插件，提供 Office 文件的编辑、预览及 Aide AI 能力；补充要求是人工仅预览或不活跃时，不能… |
| [prd/2026-11-16-office-offline.md](prd/2026-11-16-office-offline.md) | Built-in offline Office | The user requires document viewing, editing and saving directly inside Aide, without a … |

## proposals

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [proposals/memory-neural-20261010/DESIGN.md](proposals/memory-neural-20261010/DESIGN.md) | 记忆神经：独立 token 图 | 项目文件标题栏中，记忆神经图标位于知识星图左侧。打开 `/memory-neural.html` 独立页面。`GET /api/memory-neural` 使用现有 Bea… |
| [proposals/memory-neural-20261010/README.md](proposals/memory-neural-20261010/README.md) | 记忆神经备用提案 | 状态：2026-10-10 已撤下；用户认为视觉与组织效果未达到预期。 |

## releases

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [releases/0.1.7.0-RC1.md](releases/0.1.7.0-RC1.md) | 0.1.7.0 RC1 delivery record |  |
| [releases/next.md](releases/next.md) | aide 下一次周更草稿（尚未发布） | 正式周更时，使用 scripts/version.sh 升版后，将本文件整理为对应的 `docs/releases/<准确tag>.md`，标题改成准确的 `# aide <… |
| [releases/v0.1.17.5-RC10.md](releases/v0.1.17.5-RC10.md) | aide v0.1.17.5-RC10 | 为支持项目邮件简报的插件提供显式声明的 `project.messages` 只读能力。按当前工作区、项目编号/名称或项目文件引用匹配相关任务，并返回指定北京时间日期范围内的… |
| [releases/v0.1.17.5-RC11.md](releases/v0.1.17.5-RC11.md) | aide v0.1.17.5-RC11 | English coverage now includes the workbench, knowledge map, mobile capture, recovery/ex… |
| [releases/v0.1.17.5-RC12.md](releases/v0.1.17.5-RC12.md) | aide v0.1.17.5-RC12 | Built-in market discovery is available to main chat and the assistant before any plugin… |
| [releases/v0.1.17.5-RC8.md](releases/v0.1.17.5-RC8.md) | aide v0.1.17.5-RC8 | 工作区、会话及数据挂载保持原位置。需要 Go/C/C++/npm 编译能力时安装同版本可选开发工具包；助理不会自动把命令转发到工具包。私有插件独立安装，不进入公共源码、镜像和… |
| [releases/v0.1.17.5-RC9.md](releases/v0.1.17.5-RC9.md) | aide v0.1.17.5-RC9 | 正常镜像升级后自动维护程序完整性基线，保留上一份基线以便恢复。完整包同时适用于首次安装和升级，用户数据继续使用原有数据卷。 |
| [releases/v0.1.17.6-RC1.md](releases/v0.1.17.6-RC1.md) | aide v0.1.17.6-RC1 | The optional Codex Bridge host manager now integrates with Aide on macOS, Windows and L… |
| [releases/v0.1.18.0-RC1.md](releases/v0.1.18.0-RC1.md) | aide v0.1.18.0-RC1 | 精确构建提交、双架构源码指纹、包摘要与实际验收结果以发行附件为准；是否已经发布，以对应 GitHub Release 的公开状态为准。 |
| [releases/v0.1.18.0-RC2.md](releases/v0.1.18.0-RC2.md) | aide v0.1.18.0-RC2 | Publication state and exact immutable assets are determined by the corresponding GitHub… |
| [releases/v0.1.18.0-RC3.md](releases/v0.1.18.0-RC3.md) | aide v0.1.18.0-RC3 | 精确源码、构建提交和安装包身份以本次发行附件为准；发布状态以对应 GitHub Release 为准。 |
| [releases/v0.1.19.0-RC1.md](releases/v0.1.19.0-RC1.md) | aide v0.1.19.0-RC1 | 使用与迁移：docs/release-guide-0.1.19.md（含英文入口）。精确运行包与开发SDK身份、发行时点和附件以对应 GitHub Release 为准。 |
| [releases/v0.1.19.0-RC2.md](releases/v0.1.19.0-RC2.md) | aide v0.1.19.0-RC2 | 使用与迁移：docs/release-guide-0.1.19.md（含英文入口）。精确运行包与开发SDK身份、发行时点和附件以对应 GitHub Release 为准。 |
| [releases/v0.1.19.0-RC3.md](releases/v0.1.19.0-RC3.md) | aide v0.1.19.0-RC3 | 本版本以正式 GitHub Release 交付，沿用项目的 RC 编号。与 v0.1.19.0-RC2 相比： |
| [releases/v0.1.19.0-RC4.md](releases/v0.1.19.0-RC4.md) | aide v0.1.19.0-RC4 | 本版本以正式 GitHub Release 交付，沿用项目的 RC 编号。与 v0.1.19.0-RC2 相比： |
| [releases/v0.1.19.0-RC5.md](releases/v0.1.19.0-RC5.md) | aide v0.1.19.0-RC5 | 本版本以正式 GitHub Release 交付，沿用项目的 RC 编号。与 v0.1.19.0-RC2 相比： |
| [releases/v0.1.19.0-RC6.md](releases/v0.1.19.0-RC6.md) | aide v0.1.19.0-RC6 | 本版本以正式 GitHub Release 交付，沿用项目的 RC 编号。与 v0.1.19.0-RC2 相比： |

## requirements

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [requirements/REQ-001-辅助审批展示执行意图并绑定具体待执行内容.md](requirements/REQ-001-辅助审批展示执行意图并绑定具体待执行内容.md) | REQ-001 · 辅助审批展示执行意图并绑定具体待执行内容 | 修复辅助审批信息不足的问题，在待审批的 shell 命令和文件提案卡片中展示可核对的执行意图，明确动作、目标/工作目录、影响及无法静态确认的部分。意图必须根据实际待执行命令或… |
| [requirements/REQ-002-完善辅助审批的风险分级与工作区安全边界.md](requirements/REQ-002-完善辅助审批的风险分级与工作区安全边界.md) | REQ-002 · 完善辅助审批的风险分级与工作区安全边界 | 完善 aide 辅助审批能力，减少安全、任务相关操作被无差别转为手动审批的情况，尤其支持 Git 管理项目中的常见构建、测试、代码生成与受版本保护的文件修改；同时明确区分沙箱… |
| [requirements/execution-environments-20261101.md](requirements/execution-environments-20261101.md) | 按需执行环境需求（2026-11-01） | 用户确认：X 表示资源容量，10X 包含一个主环境和最多九个临时环境；调度自行分工，不固定角色，不强制占满。保留已有上下文恢复、读取优化、版本化提案能力，不影响其他项目的正常… |
| [requirements/requirements-index.md](requirements/requirements-index.md) | 需求索引 | 共 2 个需求 |

## reviews

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [reviews/2026-09-23/documentation-review.md](reviews/2026-09-23/documentation-review.md) | 文档核对与目录整理 | 日期：2026-09-23。范围：仓库自有 Markdown、设计图、文档引用及开发入口。基线 `c2dd38a`，当前分支 `feat/macos-ui`；不是发布报告。 |
| [reviews/2026-09-23/english-support-verification.md](reviews/2026-09-23/english-support-verification.md) | Language and local-path integration verification | Date: 2026-09-23. Baseline: 7ff083a. Branch: feat/english-support. |
| [reviews/2026-09-23/model-discovery-verification.md](reviews/2026-09-23/model-discovery-verification.md) | 模型自动获取修复验收 | 日期：2026-09-23。修复提交：`1fb7cfd`。 |
| [reviews/2026-09-23/release-0.1.6.0.md](reviews/2026-09-23/release-0.1.6.0.md) | 0.1.6.0 RC4 发布验收 | 本次合并此前由用户逐项确认的 macOS 界面、专业/经典主题、关于、Agent 路由、文档目录合并与正式文档；补充 AI 场景定制定位、安装脚本与版本化 Docker 镜像… |
| [reviews/2026-09-23/remediation-status.md](reviews/2026-09-23/remediation-status.md) | 整改状态（Remediation Status） | 审查基线：`6a4e441`（0.1.5.0 RC4）。整改分支：`remediate/r01-r07`。**最终候选提交：`adf0fa0`**（race/vet/gofm… |
| [reviews/2026-09-23/source-protocol-verification.md](reviews/2026-09-23/source-protocol-verification.md) | 辅助资料真实协议与 AI 读取验收 | 2026-09-23。执行 `bash scripts/test-source-protocols.sh`，七个子测试全部 PASS（Go race，2.52 秒测试逻辑）。… |
| [reviews/2026-09-23/系统功能分析与整改建议.md](reviews/2026-09-23/系统功能分析与整改建议.md) | aide 系统功能分析与整改建议 | 审查日期：2026-09-23。源码基线：`6a4e441`，分支 `main`；审查开始时工作树干净。`version.md` 标示版本 `0.1.5.0 RC4`。这是审… |
| [reviews/2026-09-26/workspace-semantics-design.md](reviews/2026-09-26/workspace-semantics-design.md) | #61 工作目录语义不一致 · 只读调研与设计方案（待用户确认，未改任何代码） | 分支 `feature/permission-panel`。本文件仅为调研结论与设计建议，**未改动任何 Go / 前端 / 配置**，未 commit、未 push。 |
| [reviews/2026-09-28-code-review/FINDINGS-SPEC.md](reviews/2026-09-28-code-review/FINDINGS-SPEC.md) | 全局代码审查 · 缺陷记录规范（2026-09-28） | 本文件是所有审查 / 复核 / 修复 agent 必须遵守的统一输出契约，确保多源结果可机械合并。 |
| [reviews/2026-09-28-code-review/README.md](reviews/2026-09-28-code-review/README.md) | Aide 全局代码分析报告（2026-09-28） | 本轮按“静态全量审查 → 专家团交叉复核 → Playwright 全功能走查 → 渲染专项验证 → 深度 UI 走查 → 分级修复 → Docker 内验证 → 重建回归”… |
| [reviews/2026-09-28-code-review/evidence/render/render-checklist.md](reviews/2026-09-28-code-review/evidence/render/render-checklist.md) | 渲染/查看器/代码高亮 验证清单（2026-09-28，v65 · 最终） | 应用 https://127.0.0.1:8097 ｜ 工作区 /workspace ｜ 样例目录 render_samples/ |
| [reviews/2026-09-28-code-review/evidence/runtime/walkthrough.md](reviews/2026-09-28-code-review/evidence/runtime/walkthrough.md) | aide 运行时端到端走查清单（runtime walkthrough） | 01-login-dialog, 01b-authenticated, 02-chat-streamed, 02b-streaming-mid, 02c-streaming-… |
| [reviews/2026-09-28-code-review/master-findings-table.md](reviews/2026-09-28-code-review/master-findings-table.md) | master-findings-table |  |
| [reviews/2026-09-28-code-review/ui-checklist.md](reviews/2026-09-28-code-review/ui-checklist.md) | UI 深度走查 Checklist（2026-09-28 · aide v65 · 127.0.0.1:8097 · 最终版） | 走查方式：Playwright 真实界面截图；宽屏 1440×900 / 窄屏 900×700 / 很窄 600×800；空闲态 + 流式进行中；light / dark /… |
| [reviews/2026-09-28-release-verification/README.md](reviews/2026-09-28-release-verification/README.md) | 发布前全量验证（2026-09-28） | 本目录保存 `0.1.12.0` 合并 main 前的全量验证与回归证据。验证在 Docker 内进行，验证过程不改动源码、不提交代码。 |
| [reviews/2026-09-28-release-verification/REVERIFY-REPORT.md](reviews/2026-09-28-release-verification/REVERIFY-REPORT.md) | aide 两项缺陷修复后复核报告 | 实测 `.run`（消息流）与 `.composer`（输入区）getBoundingClientRect： |
| [reviews/2026-09-28-release-verification/VALIDATION-REPORT.md](reviews/2026-09-28-release-verification/VALIDATION-REPORT.md) | aide 合并前全量验证与回归报告 | 门槛 3 细节： |
| [reviews/2026-09-28-requirements-alignment/README.md](reviews/2026-09-28-requirements-alignment/README.md) | 需求对齐报告（2026-09-28） | 经代码核实，**111 点中没有任何一个处于「未动工」状态**。PRD §6.1 原列的两个「待开始/待排查」： |
| [reviews/2026-09-28-requirements-alignment/evidence/code-locations.md](reviews/2026-09-28-requirements-alignment/evidence/code-locations.md) | 关键代码定位清单（静态阅读证据） | `list_sources, list_files, read_file, mcp_call, docx_structure, docx_list_comments, doc… |
| [reviews/2026-09-28-requirements-alignment/traceability.md](reviews/2026-09-28-requirements-alignment/traceability.md) | 需求追踪对照表（traceability） |  |
| [reviews/2026-09-29-personality-length-repair.md](reviews/2026-09-29-personality-length-repair.md) | 性格演化超长反馈修复 | 任务：personality-length-repair；基线：0b3f8be；版本基线：0.1.12.0 RC1（未升版）。 |
| [reviews/2026-09-29-personality-toolbar.md](reviews/2026-09-29-personality-toolbar.md) | 文件预览工具栏与性格演化修复 | 日期：2026-09-29。基线：`ccec6367e498d815991c589b30e4e523b04c5728`。 |
| [reviews/2026-09-29-rca-upload-gate.md](reviews/2026-09-29-rca-upload-gate.md) | RCA 问题解决 UI 与文件夹批量上传门禁验证 | 日期：2026-09-29；分支：`feature/rca-ui-upload-gate`；基线 `e119fa9..d6c3786`（6 个功能提交）。 |
| [reviews/2026-09-29-release-preparation.md](reviews/2026-09-29-release-preparation.md) | 2026-09-29 整合与发布验收记录 | 任务：`consolidate-release-20260929`；客户端：Codex desktop。用户授权整理文档、文件、升版并进入 main；不包含替换生产 8097… |
| [reviews/2026-09-29-workspace-consolidation.md](reviews/2026-09-29-workspace-consolidation.md) | 剩余改动整理与源码推送 | 日期：2026-09-29；客户端：Codex desktop；任务：consolidate-workspace。 |
| [reviews/2026-09-30-consolidation.md](reviews/2026-09-30-consolidation.md) | 2026-09-30 功能整合记录 | 任务：`consolidate-push-20260930`。用户授权整理本轮文档与目录、合入 `main` 并推送 `origin/main`。本次不包含升版/tag、Gi… |
| [reviews/2026-10-01-v0.1.14.0-RC1.md](reviews/2026-10-01-v0.1.14.0-RC1.md) | aide 0.1.14.0 RC1 源码版本记录 | 日期：2026-10-01 |
| [reviews/2026-10-01-v0.1.14.0-RC2.md](reviews/2026-10-01-v0.1.14.0-RC2.md) | 0.1.14.0 RC2 源码发布记录 | 日期：2026-10-01 |
| [reviews/2026-10-02-agent-harness-architecture-review.md](reviews/2026-10-02-agent-harness-architecture-review.md) | Aide Agent Harness 架构审阅与演进建议 | 审阅日期：2026-10-02 |
| [reviews/2026-10-02-verification-report.md](reviews/2026-10-02-verification-report.md) | Aide 代码整理、Skill 路由与 UI 更新验证报告 | 日期：2026-10-02（Asia/Shanghai） |
| [reviews/2026-10-03-harness-p0-policy.md](reviews/2026-10-03-harness-p0-policy.md) | Harness P0 policy slice · 2026-10-03 | Implemented a narrow backend consistency fix on `test/harness-p0-capability-policy-2026… |
| [reviews/2026-10-03-runtime-port-integration-audit.md](reviews/2026-10-03-runtime-port-integration-audit.md) | Runtime Port Integration Audit — 2026-10-03 | This pass followed the host-port value through the browser origin, WebAuthn, saved sett… |
| [reviews/2026-10-06-codex-capability-gap.md](reviews/2026-10-06-codex-capability-gap.md) | Aide 对照 Codex 的能力差距评估 | 评估日期：2026-10-06 |
| [reviews/2026-10-06-control-capability-acceptance.md](reviews/2026-10-06-control-capability-acceptance.md) | 浏览器与电脑控制能力验收 · 2026-10-06 | 任务：`computer-browser-control-20261006`。范围是 Aide 控制插件、宿主桥接、工具结果及确认流程；不代表具备全部 Codex 能力。 |
| [reviews/2026-10-07-model-led-acceptance.md](reviews/2026-10-07-model-led-acceptance.md) | 模型自主执行验收 · 2026-10-07 | 任务：model-led-agent-20261007。用户授权：验收、更新文档并发布。 |
| [reviews/2026-10-08-assisted-approval/README.md](reviews/2026-10-08-assisted-approval/README.md) | 辅助审批实际环境复现与修复 | 日期：2026-10-08。基线：8bd2bb9c3961e35f711d982ee4ce40be475feb13。 |
| [reviews/2026-10-08-release-integration.md](reviews/2026-10-08-release-integration.md) | 2026-10-08 发布联调：SSH 与星图多来源 | 任务：`release-20261008`。用户明确授权“运行完整验收并发布”。本记录只描述本轮实际执行的协议与 API 验收；完整发布门禁、浏览器回调和发行附件由发布总账另… |
| [reviews/2026-10-08-release-ui.md](reviews/2026-10-08-release-ui.md) | 2026-10-08 发布浏览器验收 | 任务：[release-20261008](../tasks/release-20261008.json)。本记录整理发布者本轮实际浏览器操作、截图及读数，不复用旧候选截图判… |
| [reviews/2026-10-08-ssh-storage-audit.md](reviews/2026-10-08-ssh-storage-audit.md) | SSH 目录访问与存储配置检查 | 日期：2026-10-08。任务：`ssh-storage-audit-20261008`。起始源码：`912cc06f49167f6789f1007547fc0b128f7… |
| [reviews/2026-10-08-starmap-source-sync.md](reviews/2026-10-08-starmap-source-sync.md) | 2026-10-08 星图与界面源码交接 | 本轮用户要求“整理，更新文档并推送”，随后追加“那个星图的入场动画还是删了吧”。整理本线程累计的审批菜单、界面、知识星图、代码分析和文档检索改动，普通提交推送到 `origi… |
| [reviews/2026-10-08-starmap-sources.md](reviews/2026-10-08-starmap-sources.md) | 知识星图：多引用来源候选 | 日期：2026-10-08。任务：`starmap-sources-20261008`。起始提交：`912cc06f49167f6789f1007547fc0b128f7db… |
| [reviews/2026-10-09/lock-screen-review.md](reviews/2026-10-09/lock-screen-review.md) | 锁屏复核 — 2026-10-09 | 用户报告解锁后再次锁住、刷新状态不一致、知识星图未同步锁屏。本轮修正源代码，未更新运行中的 9999 服务，也未推送或发布。 |
| [reviews/2026-10-14-assisted-basic-commands-rollout.md](reviews/2026-10-14-assisted-basic-commands-rollout.md) | 基础命令审批改进与8097更新 · 2026-10-14 | 用户反馈“一些很基本的命令辅助审批根本就不管用”。本轮未得到具体命令样例，也没有在本机数据中找到既有审批回执，不能确定用户当次失败的唯一根因或真实模型的放行率。源码确认：只读… |
| [reviews/2026-10-14-local8097-parallel-rollout.md](reviews/2026-10-14-local8097-parallel-rollout.md) | 本机 8097 更新回执 · 2026-10-14 | 本次仅更新 `aideMacMini/aide` 的 AIDE Compose 服务。旧容器此前返回退出事件故障，本轮重新检查时已是 exited/137，8097拒绝连接，… |
| [reviews/2026-10-14-pause-session-isolation-rollout.md](reviews/2026-10-14-pause-session-isolation-rollout.md) | 暂停任务会话隔离 · 2026-10-14 | 用户报告点击回复右上角“暂停任务”后所有会话崩溃。本轮检查时 AIDE 进程运行、restart count 为0，没有看到对应 panic/restart 日志；没有复现真… |
| [reviews/2026-10-14-reasoning-default-settings-rollout.md](reviews/2026-10-14-reasoning-default-settings-rollout.md) | 2026-10-14 默认推理强度与连续目标检查点 | 主目标仍为 `aide-continuity-knowledge-20261009`，12条工作流保持in_progress。Windows由用户验收，真实向量测试继续暂缓；… |
| [reviews/2026-10-14-sandbox-enforcement-rollout.md](reviews/2026-10-14-sandbox-enforcement-rollout.md) | 沙箱执行接入与本机8097更新 · 2026-10-14 | 用户反馈“沙箱配置好像基本上没用”。确认了三个具体问题：命令面板没有检查沙箱模式；工作区可写仅有文本/路径粗筛；无模型配置时保存沙箱偏好被模型必填校验挡住。只读文件提案应用及… |
| [reviews/2026-10-14-session-model-selection-rollout.md](reviews/2026-10-14-session-model-selection-rollout.md) | 会话配置与本机 8097 更新回执 · 2026-10-14 | 普通会话分别保存策略、参数模板、模型和推理强度，切换会话恢复各自选择。新任务保存配置快照；运行中更改菜单只影响后续发送，插话仍进入原任务，重试和恢复沿用原任务配置。模型目录、… |
| [reviews/2026-10-14-ssh-git-history-rollout.md](reviews/2026-10-14-ssh-git-history-rollout.md) | 2026-10-14 SSH Git 比较与 Docker 更新 | 用户要求 SSH 工作区支持 Git 比较，并提醒每批源码推送同步更新 Docker 镜像，避免另一端重拉依赖、构建等待。源码附件和历史文档只作为背景，交付按当前请求执行。 |
| [reviews/2026-10-14-staged-conclusions-rollout.md](reviews/2026-10-14-staged-conclusions-rollout.md) | 2026-10-14 会话分段结论验收与本机更新 | 用户要求“会话做分段式结论，不需要等全做完在覆盖”，并要求分批测试、推送和更新文档。实现范围为普通会话主执行器，工作流结构化步骤沿用原行为。 |
| [reviews/2026-10-15/browser-memory-incident.md](reviews/2026-10-15/browser-memory-incident.md) | 浏览器验收内存事故排查 | 2026-10-15；任务：`browser-memory-incident-20261015`。本轮没有启动浏览器、容器构建或压力测试，没有清空用户数据、调整虚拟机资源或强… |
| [reviews/2026-10-15/cancelled-output-context.md](reviews/2026-10-15/cancelled-output-context.md) | 停止正文、会话上下文与暂停恢复验收 | 任务 `cancelled-output-context-20261015`。前轮真实长文被验收脚本取消后，新请求只有原用户要求，没有已输出正文；本轮修复并复验这一连续性缺口。 |
| [reviews/2026-10-15/code-relation-live.md](reviews/2026-10-15/code-relation-live.md) | 代码关系词法绑定与真实 SFTP 验收 | 任务：[code-relation-live-20261015](../../tasks/code-relation-live-20261015.json)。基线 main … |
| [reviews/2026-10-15/completion-review-delivery.md](reviews/2026-10-15/completion-review-delivery.md) | 收尾重复读取与正文交付检查 | 任务：`completion-review-delivery-20261015`。沿用用户授权的千问接口和加密密钥，仅使用自建样本及 ROS2 文档请求；不在记录中写密钥或登… |
| [reviews/2026-10-15/external-workspace-cleanup.md](reviews/2026-10-15/external-workspace-cleanup.md) | 移动硬盘开发目录切换与产物清理 | 任务：[external-workspace-cleanup-20261015](../../tasks/external-workspace-cleanup-2026101… |
| [reviews/2026-10-15/ftps-index-latency.md](reviews/2026-10-15/ftps-index-latency.md) | FTPS 星图扫描连接延迟 | 任务：[ftps-index-latency-20261015](../../tasks/ftps-index-latency-20261015.json)。上一轮实际二进制… |
| [reviews/2026-10-15/history-object-integrity.md](reviews/2026-10-15/history-object-integrity.md) | 历史对象复用完整性与原文保护 | 任务：[history-object-integrity-20261015](../../tasks/history-object-integrity-20261015.js… |
| [reviews/2026-10-15/history-partial-save.md](reviews/2026-10-15/history-partial-save.md) | 正文保存与历史归档部分成功的编辑器状态修复 | 任务：[history-partial-save-20261015](../../tasks/history-partial-save-20261015.json)。基线 `… |
| [reviews/2026-10-15/http-mcp-index-live.md](reviews/2026-10-15/http-mcp-index-live.md) | HTTP单资源与MCP能力说明的实际索引验收 | 任务：[http-mcp-index-live-20261015](../../tasks/http-mcp-index-live-20261015.json)。继续原12工… |
| [reviews/2026-10-15/markdown-pdf-mixed-layout.md](reviews/2026-10-15/markdown-pdf-mixed-layout.md) | 长混合 Markdown PDF 重叠修复 | 任务：[markdown-pdf-mixed-layout-20261015](../../tasks/markdown-pdf-mixed-layout-20261015.… |
| [reviews/2026-10-15/outcome-browser-pagination.md](reviews/2026-10-15/outcome-browser-pagination.md) | 成果快照分页浏览器复验 | 2026-10-15，源码 `8221669`，任务 `outcome-request-ownership-20261015`。本轮只开一个 Codex 内置浏览器组件页，没… |
| [reviews/2026-10-15/outcome-hidden-active-live.md](reviews/2026-10-15/outcome-hidden-active-live.md) | 隐藏运行任务、旧任务重试上下文与成果记录验收 | 任务：[outcome-hidden-active-live-20261015](../../tasks/outcome-hidden-active-live-2026101… |
| [reviews/2026-10-15/outcome-live-reasoning-audit.md](reviews/2026-10-15/outcome-live-reasoning-audit.md) | 当前推理写回与真实任务成果分页复核 | 任务：[outcome-live-reasoning-audit-20261015](../../tasks/outcome-live-reasoning-audit-202… |
| [reviews/2026-10-15/parallel-10x-levels.md](reviews/2026-10-15/parallel-10x-levels.md) | 并行等级、10X与实际调试 | 用户原话：倍速2x后面改成轻度、3x中度、4x高、5x极高，新增10x极致，并继续调试。本轮在移动硬盘活动仓库开发；原目录不修改、不重建产物。 |
| [reviews/2026-10-15/parallel-context-accounting.md](reviews/2026-10-15/parallel-context-accounting.md) | 并行上下文显示与逐请求对账 | 用户原话：并行时上下文显示不太正常，不确定是分别运行还是合并公用。本轮在移动硬盘活动目录开发，原目录不改动。 |
| [reviews/2026-10-15/provider-output-interruption.md](reviews/2026-10-15/provider-output-interruption.md) | 真实兼容接口与重复状态卡片验收 | 任务 `provider-output-interruption-20261015`。用户授权提供的端点与密钥用于后续测试，并明确重复区域为“工具调用／思考状态卡片”。本记录… |
| [reviews/2026-10-15/session-run-interaction.md](reviews/2026-10-15/session-run-interaction.md) | 会话运行交互验收 | 任务：[session-run-interaction-20261015](../../tasks/session-run-interaction-20261015.json… |
| [reviews/2026-10-15/smb-index-live.md](reviews/2026-10-15/smb-index-live.md) | 真实SMB单资源索引与凭据恢复验收 | 任务：[smb-index-live-20261015](../../tasks/smb-index-live-20261015.json)。在移动硬盘开发目录继续原12工作… |
| [reviews/2026-10-15/source-capability-live.md](reviews/2026-10-15/source-capability-live.md) | 真实独立 SFTP 能力仪表补验 | 本轮在 [FTPS 延迟任务](../../tasks/ftps-index-latency-20261015.json)的完整回归等待期间，为连续目标第7项补充实际能力仪表… |
| [reviews/2026-10-15/source-index-live.md](reviews/2026-10-15/source-index-live.md) | 真实 FTP／FTPS 渐进索引与原文检索 | 任务：[source-index-live-20261015](../../tasks/source-index-live-20261015.json)，属于连续工作总目标中… |
| [reviews/2026-10-15/ssh-approval-lifecycle.md](reviews/2026-10-15/ssh-approval-lifecycle.md) | 真实隔离 SSH 授权生命周期 | 任务：[ssh-approval-lifecycle-20261015](../../tasks/ssh-approval-lifecycle-20261015.json)。… |
| [reviews/2026-10-15/starmap-ai-exploration.md](reviews/2026-10-15/starmap-ai-exploration.md) | 知识星图 AI 辅助探索修复 | 任务：[starmap-ai-exploration-20261015](../../tasks/starmap-ai-exploration-20261015.json)。… |
| [reviews/2026-10-15/starmap-file-preview.md](reviews/2026-10-15/starmap-file-preview.md) | 星图引用快速预览 | 任务：[starmap-file-preview-20261015](../../tasks/starmap-file-preview-20261015.json)。用户明确… |
| [reviews/2026-10-15/storage-fault-live.md](reviews/2026-10-15/storage-fault-live.md) | 保存、整版恢复与知识时光的真实存储故障验收 | 任务：[storage-fault-live-20261015](../../tasks/storage-fault-live-20261015.json)。基线 main … |
| [reviews/2026-10-16/adaptive-parallel.md](reviews/2026-10-16/adaptive-parallel.md) | 执行中并行机会评估验收 | 基线main17779287，开发分支feat/adaptive-parallel-20261016。用户指出多倍并行经常规划失败，要求随执行中的新信息不断识别并行机会。 |
| [reviews/2026-10-16/aurora-motion.md](reviews/2026-10-16/aurora-motion.md) | Dynamic aurora background | Task: [aurora-motion-20261016](../../tasks/aurora-motion-20261016.json). The user reque… |
| [reviews/2026-10-16/cad-complex-step-recovery.md](reviews/2026-10-16/cad-complex-step-recovery.md) | 复杂 STEP 装配预览修复验收 | 用户提供的私有约 173 MiB 装配文件在旧 551eff 运行镜像中约 35.5 秒失败，无 OOM。根因是有效窄曲面网格化失败会中断整模、混合线点零件被当作无面失败，以… |
| [reviews/2026-10-16/capability-plugin-lifecycle.md](reviews/2026-10-16/capability-plugin-lifecycle.md) | 插件执行与能力仪表生命周期验收 | 任务：[capability-plugin-lifecycle-20261016](../../tasks/capability-plugin-lifecycle-20261… |
| [reviews/2026-10-16/capability-workbench.md](reviews/2026-10-16/capability-workbench.md) | Authenticated workbench capability dashboard | Native Safari on the existing localhost9999 workbench, production image ebf9e382. Opene… |
| [reviews/2026-10-16/continuity-current-audit.md](reviews/2026-10-16/continuity-current-audit.md) | 连续工作目标：当前证据与剩余项审计 | 任务：[continuity-evidence-audit-20261016](../../tasks/continuity-evidence-audit-20261016.… |
| [reviews/2026-10-16/continuity-history-current.md](reviews/2026-10-16/continuity-history-current.md) | 当前工作台推理写回与混合资源历史验收 | 本批继续[原连续工作目标](../../tasks/aide-continuity-knowledge-20261009.json)，不缩减原12条工作流。任务为[当前验收]… |
| [reviews/2026-10-16/crash-diagnostics.md](reviews/2026-10-16/crash-diagnostics.md) | Crash detection and diagnostic codes | Task: [crash-diagnostics-20261016](../../tasks/crash-diagnostics-20261016.json). User r… |
| [reviews/2026-10-16/file-recovery-async.md](reviews/2026-10-16/file-recovery-async.md) | 文件恢复与保存回执的异步归属修复 | 任务：[file-recovery-async-ownership-20261016](../../tasks/file-recovery-async-ownership-2… |
| [reviews/2026-10-16/file-save-status.md](reviews/2026-10-16/file-save-status.md) | 编辑后的保存状态一致性 | 任务：[file-save-status-20261016](../../tasks/file-save-status-20261016.json)。实际Safari前轮发现… |
| [reviews/2026-10-16/knowledge-conclusion-body.md](reviews/2026-10-16/knowledge-conclusion-body.md) | 知识历史正文保存与分段选择 | 任务 `knowledge-conclusion-evolution-20261016`，基线 `b241447`。开发仅在移动硬盘 `aide_ws/aide`，原目录、生… |
| [reviews/2026-10-16/knowledge-conclusion-coverage.md](reviews/2026-10-16/knowledge-conclusion-coverage.md) | 结论与依据演变覆盖审计 | 任务 `knowledge-conclusion-evolution-20261016`，本轮基线 `0201b82`。完整连续工作目标仍含原12条工作流；此表审计结论／依据… |
| [reviews/2026-10-16/knowledge-conclusion-evolution.md](reviews/2026-10-16/knowledge-conclusion-evolution.md) | 结论与依据演变：阶段验收 | 任务：`knowledge-conclusion-evolution-20261016`；基线 main `dc0cf72`。AI与文档仍共同属于完整任务，本检查点不将其缩为… |
| [reviews/2026-10-16/knowledge-conclusion-references.md](reviews/2026-10-16/knowledge-conclusion-references.md) | 知识历史：片段外引用定义 | 任务 `knowledge-conclusion-evolution-20261016`，基线 `1ca4cfc`。本阶段接入同一次历史观察中、同一文档／归属任务AI原文的引… |
| [reviews/2026-10-16/knowledge-conclusion-topics.md](reviews/2026-10-16/knowledge-conclusion-topics.md) | 结论演变：人工主题与选定原话 | 任务 `knowledge-conclusion-evolution-20261016`，本阶段基线 `6478e86`，继续原12项知识时光。开发仅在移动硬盘任务分支，原i… |
| [reviews/2026-10-16/knowledge-context-dedup.md](reviews/2026-10-16/knowledge-context-dedup.md) | 星图内置引用去重与运行验收 | 任务：[knowledge-context-dedup-20261016](../../tasks/knowledge-context-dedup-20261016.json… |
| [reviews/2026-10-16/knowledge-current-project-native.md](reviews/2026-10-16/knowledge-current-project-native.md) | Current project progressive indexing and native retrieval | The authenticated Safari 9999 map showed about 20,052 existing nodes. Its old reference… |
| [reviews/2026-10-16/knowledge-explicit-references.md](reviews/2026-10-16/knowledge-explicit-references.md) | 报告到来源的显式引用修复 | 任务：`knowledge-explicit-references-20261016`。基线 main `8442dcabd94b783186d669084b9a809721… |
| [reviews/2026-10-16/knowledge-http-evidence.md](reviews/2026-10-16/knowledge-http-evidence.md) | 按钮到服务证据链：开发检查点 | 任务：`knowledge-http-evidence-20261016`；基线 main `584aa9b9182dd091a3265b0f62f5a22e510d6a9a… |
| [reviews/2026-10-16/launcher-data-persistence.md](reviews/2026-10-16/launcher-data-persistence.md) | 启动目录持久化验收 · 2026-10-16 | 本批将 Docker 命名卷中的核心配置、会话、凭证、索引及工具用户目录迁至启动目录 `.aide-data/storage/`。项目 `.cache` 保持原归属。基线 `… |
| [reviews/2026-10-16/launcher-legacy-container-selection.md](reviews/2026-10-16/launcher-legacy-container-selection.md) | 启动被多个旧容器阻止 | 用户另一台 Mac 的日志已确认：镜像与源码指纹一致，跳过编译后在 launcher_data_prepare 退出，因此还没进入浏览器打开逻辑。原检查按工作目录和服务名枚举… |
| [reviews/2026-10-16/lock-unlock-sync.md](reviews/2026-10-16/lock-unlock-sync.md) | 锁屏解锁回执与跨页同步 | 任务 `lock-unlock-sync-20261016`，基线 `1885b424`。用户报告密码提交后提示锁屏状态已变化。当前本机9999为未配置密码的实例（locke… |
| [reviews/2026-10-16/lock-windows-hotfix.md](reviews/2026-10-16/lock-windows-hotfix.md) | 锁屏与 Windows 启动紧急修复 | 用户报告密码正确仍提示“锁屏状态已变化，请重新解锁”，并要求尽快发布。Windows 照片显示 Dockerfile CAD 阶段 `sh /cad-install.sh` … |
| [reviews/2026-10-16/mermaid-black.md](reviews/2026-10-16/mermaid-black.md) | Markdown Mermaid 黑色渲染修复 | 工作台 `style-src self` 禁止内联样式，而 Mermaid 生成的 SVG 用内嵌样式定义节点、文字和连线。Safari 在同策略页面上复现修复前节点为 `r… |
| [reviews/2026-10-16/outcome-native-controls.md](reviews/2026-10-16/outcome-native-controls.md) | Current authenticated outcome controls | Native Safari reused the existing trusted 9999 workbench tab on runtime `ab8df956177b`.… |
| [reviews/2026-10-16/plugin-online-upgrade.md](reviews/2026-10-16/plugin-online-upgrade.md) | 插件在线升级与替换 | 插件面板增加“升级”。已有更新来源直接下载替换，自定义插件首次填写 HTTPS ZIP 链接，成功后记住；设置中的“升级来源”可以调整。内置 ID 默认使用 AIDE 官方 … |
| [reviews/2026-10-16/prebuilt-runtime-delivery.md](reviews/2026-10-16/prebuilt-runtime-delivery.md) | Prebuilt runtime delivery | Ordinary source and release launchers now use complete prebuilt runtimes. A source chec… |
| [reviews/2026-10-16/queue-default.md](reviews/2026-10-16/queue-default.md) | 默认排队追加 | 任务：[queue-default-20261016](../../tasks/queue-default-20261016.json)，基线6eddffa，开发目录为外置盘… |
| [reviews/2026-10-16/reasoning-live-preview.md](reviews/2026-10-16/reasoning-live-preview.md) | 思考过程最新预览与折叠交互 | 任务：`reasoning-live-preview-20261016`。基线 `ac8e1dcc`，外置盘开发分支 `feat/reasoning-live-preview… |
| [reviews/2026-10-16/source-fingerprint-locale.md](reviews/2026-10-16/source-fingerprint-locale.md) | 启动源码摘要的区域设置一致性 | 任务：[source-fingerprint-locale-20261016](../../tasks/source-fingerprint-locale-20261016.… |
| [reviews/2026-10-16/starmap-background-progress.md](reviews/2026-10-16/starmap-background-progress.md) | 星图后台续扫与连线性能 | 任务：[starmap-background-progress-20261016](../../tasks/starmap-background-progress-20261… |
| [reviews/2026-10-16/starmap-live-preview.md](reviews/2026-10-16/starmap-live-preview.md) | 实际Safari星图文件预览及大图观察 | 任务：[starmap-live-preview-20261016](../../tasks/starmap-live-preview-20261016.json)。复用用户… |
| [reviews/2026-10-16/starmap-preview-integration.md](reviews/2026-10-16/starmap-preview-integration.md) | 星图原文定位与后台扫描整合 | 任务：[starmap-native-preview-20261016](../../tasks/starmap-native-preview-20261016.json)。… |
| [reviews/2026-10-16/step-measure-large.md](reviews/2026-10-16/step-measure-large.md) | 大型 STEP 完整曲面、测量与坐标标定 | 用户要求大型 STP 正常预览，支持测量和坐标标定，并明确要求按专业 CAD 的完整模型效果处理。线框不作为最终替代。代码分批实现：`22bad28b` 的原生转换与测量，以… |
| [reviews/2026-10-16/workbench-file-continuity.md](reviews/2026-10-16/workbench-file-continuity.md) | 实际工作台：文件保存、历史恢复与冲突合并 | 任务：[workbench-file-continuity-20261016](../../tasks/workbench-file-continuity-20261016.… |
| [reviews/2026-10-16/workbench-file-position.md](reviews/2026-10-16/workbench-file-position.md) | 实际文件光标与滚动恢复：修复及验收 | 任务：[workbench-file-position-20261016](../../tasks/workbench-file-position-20261016.json… |
| [reviews/2026-10-16/workbench-harmony.md](reviews/2026-10-16/workbench-harmony.md) | 工作台协调性补充验收 | 任务 `workbench-harmony-20261016`，基线 `ed954042351c40535282e3feda08d1f7546af489`。开发位于移动硬盘；… |
| [reviews/2026-10-16/workbench-live-reasoning.md](reviews/2026-10-16/workbench-live-reasoning.md) | 完整Safari工作台：推理强度写回验收 | 任务：[workbench-live-reasoning-20261016](../../tasks/workbench-live-reasoning-20261016.js… |
| [reviews/2026-10-16/workbench-polish.md](reviews/2026-10-16/workbench-polish.md) | 工作台协调与动态背景验收 | 任务：`workbench-polish-20261016`。基线 main `0f691833766d3fa71640f0501132dafd07bbe803`，开发目录为… |
| [reviews/2026-10-16/workbench-runtime-delivery.md](reviews/2026-10-16/workbench-runtime-delivery.md) | 工作台与知识历史运行交付 | 当前实例已由后续[文件恢复异步修复](file-recovery-async.md)更新为8a351653镜像；下列8d636fd记录是上一轮交付的历史收据，旧镜像与离线包仍… |
| [reviews/2026-10-17/approval-cross-session-native.md](reviews/2026-10-17/approval-cross-session-native.md) | 跨会话授权、并发撤销与原生拒绝验收 | 任务 `approval-cross-session-native-20261017`。当前产品提交 `492489ea`、源码 `ce0c9e871e4c`、ARM镜像 `… |
| [reviews/2026-10-17/approval-expiry-synced-main.md](reviews/2026-10-17/approval-expiry-synced-main.md) | 同步 main 后的授权有效期修复 | 基线 `db8a09a2`。继续原始授权管理目标时，核对发现当前 main 源码缺少先前仅保存在其他分支中的授权到期刷新。旧分支的通过记录不能直接证明当前源码正确。 |
| [reviews/2026-10-17/capability-native.md](reviews/2026-10-17/capability-native.md) | 完整工作台能力仪表验收 | 任务：[capability-native-20261017](../../tasks/capability-native-20261017.json)。继续原目标第7项，使… |
| [reviews/2026-10-17/continuity-main-recheck.md](reviews/2026-10-17/continuity-main-recheck.md) | main 同步后的连续性复核 | 本轮基线为 `ceb824814034860d1881ded6d27394ebd12fef9d`。用户要求撤销本地额外合并、只同步 main；已执行并核对 HEAD 与 or… |
| [reviews/2026-10-17/continuity-offline-delivery.md](reviews/2026-10-17/continuity-offline-delivery.md) | 当前完整离线包公开交付 · 2026-10-17 | 任务 `continuity-offline-delivery-20261017`，基于本轮[运行候选验收](continuity-runtime-candidate.md)… |
| [reviews/2026-10-17/continuity-plugin-main.md](reviews/2026-10-17/continuity-plugin-main.md) | 插件工坊与连续工作交付复核 · 2026-10-17 | 从已同步远端main `6a8927ae` 继续连续工作、授权与完整离线运行交付。上一轮full125和6ba镜像只覆盖冻结的662源码，不证明随后合入的插件工坊已具备完整发… |
| [reviews/2026-10-17/continuity-runtime-406.md](reviews/2026-10-17/continuity-runtime-406.md) | 406源码双架构完整离线包与公开上传记录 | 本轮产品提交 `75278e2fcb43ac116176e3510949112bfc0350b2`、源码 `406b1984556fdfd416b3d1e5755aeac18… |
| [reviews/2026-10-17/continuity-runtime-6eb.md](reviews/2026-10-17/continuity-runtime-6eb.md) | 当前 6eb 源码离线候选 · 2026-10-17 | 当前修复的 ARM64、AMD64 完整离线候选均已串行构建、导出、校验并实际导入。ARM64 通过原始 start.command 启动和进程重启；AMD64 通过 ARM… |
| [reviews/2026-10-17/continuity-runtime-candidate.md](reviews/2026-10-17/continuity-runtime-candidate.md) | 当前 ARM 运行候选验收 · 2026-10-17 | 当前候选通过原始 `start.command` 启动，以及原始 `stop.command` / `start.command` 的实际进程重启。它未替换生产实例，未发布。 |
| [reviews/2026-10-17/continuity-runtime-ce0c.md](reviews/2026-10-17/continuity-runtime-ce0c.md) | ce0c 双架构完整离线包验收与待发布记录 | 本轮完成本地 ARM64、AMD64 完整离线包的制作、实际 Docker 导入和分范围验收。GitHub Safari 上传两次失败，公开附件校验拒绝新包；没有提升默认清单… |
| [reviews/2026-10-17/continuity-runtime-main.md](reviews/2026-10-17/continuity-runtime-main.md) | 合并后 main 完整运行候选 · 2026-10-17 | 本任务继续用户要求的完整离线镜像与快速启动交付。源码冻结自已经推送的 main `662cffa6142800def86d41db8880b2055d640482`，运行源码… |
| [reviews/2026-10-17/docker-resource-guard-synced-main.md](reviews/2026-10-17/docker-resource-guard-synced-main.md) | 同步 main 后恢复 Docker 资源保护 | 基线 `619f6995`；分支 `fix/docker-resource-guard-synced-main-20261017`。只恢复备份中自己已授权的 `66b0a89… |
| [reviews/2026-10-17/knowledge-path-native.md](reviews/2026-10-17/knowledge-path-native.md) | 完整工作台路径验收与源位置指纹 | 任务：[knowledge-path-native-20261017](../../tasks/knowledge-path-native-20261017.json)。延续… |
| [reviews/2026-10-17/knowledge-real-repo.md](reviews/2026-10-17/knowledge-real-repo.md) | 真实 aide 目录后台星图验收 · 2026-10-17 | 移动硬盘真实项目的只读引用验收通过：初次接口约 25.7 毫秒返回 13 个节点；随后 100.518 秒没有浏览器或应用 API 请求，恢复读取时得到 1,289 个节点。… |
| [reviews/2026-10-17/knowledge-timeline-native.md](reviews/2026-10-17/knowledge-timeline-native.md) | 知识时光：当前完整 Safari 本地验收 | 当前产品提交 `492489ea`、源码 `ce0c9e871e4c`、ARM镜像 `79a0f157a686` 的完整工作台，通过知识星图按钮进入真实页面，补齐本地历史结论… |
| [reviews/2026-10-17/knowledge-timeline-ssh-native.md](reviews/2026-10-17/knowledge-timeline-ssh-native.md) | 知识时光：完整 Safari 的 SSH 工作区验收 | 任务 `knowledge-timeline-ssh-native-20261017`，产品提交 `492489ea`、源码 `ce0c9e871e4c`、ARM镜像 `79… |
| [reviews/2026-10-17/launcher-readiness.md](reviews/2026-10-17/launcher-readiness.md) | Bash 启动器宿主就绪修复 · 2026-10-17 | 修复容器健康但宿主端口未发布时错误提示“已就绪”及 `https://invalid IP:0` 的问题。实际失败来自上一轮自定义全 internal 网络的 SSH 工作区… |
| [reviews/2026-10-17/markdown-restore-feedback.md](reviews/2026-10-17/markdown-restore-feedback.md) | 历史恢复失败反馈修复 · 2026-10-17 | 断连恢复失败时，历史窗口原来只显示短暂提示；没有journal的失败不留错误说明。现在窗口在确认按钮之前持续显示失败原因，手动重试替换原提示；保留操作记录和实际已应用的文件列… |
| [reviews/2026-10-17/mcp-http-synced-main-audit.md](reviews/2026-10-17/mcp-http-synced-main-audit.md) | 当前 main 的 Docker MCP 兼容性核对 | 核对时源码 `690b7624`；生产工作台仍为原 MCP 镜像。本轮没有修改来源或凭据。 |
| [reviews/2026-10-17/merge-continuity-main.md](reviews/2026-10-17/merge-continuity-main.md) | 连续工作修改合并 main · 2026-10-17 | 用户明确要求“和一下，和到main上”，本次执行源码整合及 main 推送。该指令允许本次合并，不代表已有审批、成果卡原生验收或新版镜像发布检查已经通过；这些范围继续保留待验… |
| [reviews/2026-10-17/native-candidate-6eb.md](reviews/2026-10-17/native-candidate-6eb.md) | 当前 6eb 候选的原生入口复核 · 2026-10-17 | 当前完整 ARM 候选经包内原始 start.command 启动成功，容器健康、挂载仅自有目录；但正常打开 Safari 的 `https://localhost:5016… |
| [reviews/2026-10-17/native-plugin-candidate.md](reviews/2026-10-17/native-plugin-candidate.md) | 当前插件候选的工作台原生验收 · 2026-10-17 | 当前ARM候选 `fe80b2eb483d`，运行源码身份 `236499a59200641e50a6ddf4838bbf8d753d1b8a2cf262ad4a209c65… |
| [reviews/2026-10-17/outcome-absolute-rounds.md](reviews/2026-10-17/outcome-absolute-rounds.md) | 成果分页绝对轮次编号 | 状态：实现、聚焦与quick通过；用户重启前已停止本次隔离full，修复保留独立分支，未合main、未构建镜像或原生验收。实际收据见[proof](outcome-absol… |
| [reviews/2026-10-17/outcome-external-events.md](reviews/2026-10-17/outcome-external-events.md) | 成果总览外部活动同步修复 | 任务 `outcome-external-events-20261017`，承接[上轮原生失败](outcome-live-receipt-native.md)。最终修复提交… |
| [reviews/2026-10-17/outcome-live-receipt-native.md](reviews/2026-10-17/outcome-live-receipt-native.md) | 发布回执导入、运行快照与总览新增活动缺口 | 任务 `outcome-live-receipt-native-20261017`，产品提交 `492489ea`、源码 `ce0c9e871e4c`、镜像 `79a0f15… |
| [reviews/2026-10-17/outcome-native.md](reviews/2026-10-17/outcome-native.md) | 成果舱原生页面、分页与证据验收 | 任务：[outcome-native-20261017](../../tasks/outcome-native-20261017.json)。继续原目标第5项；现有认证 Sa… |
| [reviews/2026-10-17/outcome-release-source-link.md](reviews/2026-10-17/outcome-release-source-link.md) | 已保存发布记录的来源入口 | 基线 `dd20b1b5`，分支 `fix/outcome-release-source-link-20261017`。原目标中的成果卡应能追溯发布来源；实际 Safari … |
| [reviews/2026-10-17/prebuilt-publication-gate.md](reviews/2026-10-17/prebuilt-publication-gate.md) | 镜像导出与公开默认清单门禁 | 基线 `a44a2f68`；分支 `fix/prebuilt-publication-gate-20261017`。用户要求仓库和发行包均能快速导入启动。本轮先修复造成未发布… |
| [reviews/2026-10-17/ssh-trusted-native.md](reviews/2026-10-17/ssh-trusted-native.md) | 可信工作台上的真实 SFTP 原生验收 | 继续连续工作目标，使用当前本机 9999 工作台、现有隔离 OpenSSH 服务和专用目录，不切换用户工作空间，也不绕过浏览器证书提示。本记录覆盖独立 SFTP 来源，不能替… |
| [reviews/2026-10-17/ssh-workspace-current.md](reviews/2026-10-17/ssh-workspace-current.md) | 当前镜像 SSH 工作区模式验收 · 2026-10-17 | 当前 ARM 镜像的真实 SSH 工作区协议/API 验收通过。它区别于此前独立 SFTP 引用来源：主工作区实际切换到 SSH，文档与缓存位置均配置为远端工作区目录。完整原… |
| [reviews/2026-10-17/ssh-workspace-native.md](reviews/2026-10-17/ssh-workspace-native.md) | SSH 工作区原生验收 · 2026-10-17 | 本轮使用包内原始start.command启动已验证的ARM镜像 `fe80b2eb483d`，源码身份 `236499a59200641e50a6ddf4838bbf8d7… |
| [reviews/2026-10-17/startup-inputs-notice-synced-main.md](reviews/2026-10-17/startup-inputs-notice-synced-main.md) | 同步 main 后恢复启动输入隔离及提示布局 | 基线 `b063c874`；分支 `fix/startup-inputs-notice-synced-main-20261017`。仅恢复自己已授权的 `a331b6f8` … |
| [reviews/2026-10-17/timeline-retention-synced-main.md](reviews/2026-10-17/timeline-retention-synced-main.md) | 同步 main 后的知识时光留存与兼容修复 | 本轮继续原始知识时光目标，基线 `4e3bb289`，分支 `fix/timeline-retention-synced-main-20261017`。先在无网络、无用户数据… |
| [reviews/2026-10-18/docker-message-lan.md](reviews/2026-10-18/docker-message-lan.md) | Docker 消息局域网桥验证 | 任务：`docker-message-lan-20261018`。源码基线 `97c2554a`，最终受测输入指纹 `eccc44d0dd13ece293a2f1214eef… |
| [reviews/2026-10-18/outcome-staged.md](reviews/2026-10-18/outcome-staged.md) | 已保存阶段输出与绝对轮次验收 | 当前阶段：集成版本实现、聚焦回归、quick125/full128及核心原生操作通过；干净main门禁通过，源码936696c2已push并独立核对；未部署或发布新镜像包。机… |
| [reviews/2026-10-18/plugin-current-workspace.md](reviews/2026-10-18/plugin-current-workspace.md) | 插件当前工作区绑定修复 | 终端使用a.workspace对应的当前授权项目，但插件readFile/listFiles及runPython写死/workspace；资源调度又以a.workPath（安… |
| [reviews/2026-10-18/skill-reference-plugin.md](reviews/2026-10-18/skill-reference-plugin.md) | Skill 引用插件验证 · 2026-10-18 | 任务：`skill-reference-plugin-20261018`，源码基线 `19e7c94d`。用户确认公开 GitHub 范围，默认 OpenAI/Anthrop… |
| [reviews/2026-10-18/source-offline-recovery.md](reviews/2026-10-18/source-offline-recovery.md) | 源码启动器的本地完整包依赖恢复 | 状态：实现、聚焦、quick、真实隔离恢复及精确full127通过，已交付main d1373533并独立核对远端；不更新用户服务。收据见[proof](source-off… |
| [reviews/2026-10-18/startup-runtime-recovery.md](reviews/2026-10-18/startup-runtime-recovery.md) | Docker清理后启动恢复与main重新编译 | 状态：本机运行恢复通过，文档已推送main398e72b7且独立远端核对一致；不代表当前新镜像已公开发布。时间为2026-10-18北京时间，底层收据使用UTC。详见[机器收… |
| [reviews/2026-10-18-paid-plugin.md](reviews/2026-10-18-paid-plugin.md) | 私有付费插件交付准备 · 2026-10-18 | 本次同时调整 Aide、aide-pkg-shop 和 aide-pkg-PjPlan。付费安装包不进入公开市场仓库；当前 PjPlan 只是筹备展示，价格、购买入口、发行公… |
| [reviews/2026-10-18-pjplan-protected-core.md](reviews/2026-10-18-pjplan-protected-core.md) | PjPlan 独立核心候选验证 · 2026-10-18 | 本轮完成技术实现与本地提交，不是正式商业发行。生产 Aide 未替换；原有 plugins/registry.json 修改保留。私有核心在同级独立本地仓库，无远端，不把源码… |
| [reviews/2026-10-18-rf-toolbox-mvp.md](reviews/2026-10-18-rf-toolbox-mvp.md) | RfToolBox 0.1.0 与插件工作台候选 | 用户要求先汇总并实现初版。私有独立仓库aide-pkg-RfToolBox保存计划与源码；不导入企业知识库或标准全文。宿主新增可选manifest.workbench与全屏独… |
| [reviews/2026-10-18-workbench-bridge.md](reviews/2026-10-18-workbench-bridge.md) | Optional plugin workbench port · source candidate | Continuous RfToolBox work needs a controlled path for future knowledge/report operation… |
| [reviews/2026-10-19/git-lfs-runtime-bundle.md](reviews/2026-10-19/git-lfs-runtime-bundle.md) | Complete runtime Git LFS delivery | Task: [git-lfs-runtime-bundle-20261019](../../tasks/git-lfs-runtime-bundle-20261019.jso… |
| [reviews/2026-10-19/local-first-release-fallback.md](reviews/2026-10-19/local-first-release-fallback.md) | 本地优先启动与撤下 LFS | 任务：[local-first-release-fallback-20261019](../../tasks/local-first-release-fallback-202… |
| [reviews/2026-10-19/lock-sync-recovery.md](reviews/2026-10-19/lock-sync-recovery.md) | 锁屏状态机：跨页同步与恢复 | 任务 [lock-sync-recovery-20261019](../../tasks/lock-sync-recovery-20261019.json)。用户明确回复“2… |
| [reviews/2026-10-19/message-buttons-ui.md](reviews/2026-10-19/message-buttons-ui.md) | 消息按钮布局与遮挡修复 | 任务：[message-buttons-ui-20261019](../../tasks/message-buttons-ui-20261019.json)。基线 main … |
| [reviews/2026-10-19/message-notifications.md](reviews/2026-10-19/message-notifications.md) | 消息角标与免打扰实现验收 | 任务：[message-notifications-20261019](../../tasks/message-notifications-20261019.json)；需求… |
| [reviews/2026-10-19/starmap-file-new-tab.md](reviews/2026-10-19/starmap-file-new-tab.md) | 星图文件预览使用独立选项卡 | 任务：[starmap-file-new-tab-20261019](../../tasks/starmap-file-new-tab-20261019.json)。基线 m… |
| [reviews/2026-10-19/urdf-axis-validation.md](reviews/2026-10-19/urdf-axis-validation.md) | URDF 固定关节零轴兼容修复 | 用户报告“预览不可用，关节轴不能为零”。旧校验对所有 joint 类型无差别拒绝零轴，因此固定关节的合法导出数据被误拒。只对 revolute/continuous/pris… |
| [reviews/2026-10-19/urdf-callouts.md](reviews/2026-10-19/urdf-callouts.md) | URDF 图上引线标注与模块高亮 | 用户明确要求坐标和弧度显示在图上，用引线连接对应模块，标注不互相覆盖，点击高亮模块。替代上一轮侧栏读数和靠近原点的浮动名称：侧栏现在只保留节点、参考系等选择；数值在模型画布的… |
| [reviews/2026-10-19/urdf-compact-callouts.md](reviews/2026-10-19/urdf-compact-callouts.md) | URDF 标注轻量化 · 2026-10-19 | 任务 [urdf-compact-callouts-20261019](../../tasks/urdf-compact-callouts-20261019.json)，基线… |
| [reviews/2026-10-19/urdf-coordinates.md](reviews/2026-10-19/urdf-coordinates.md) | URDF 坐标、姿态与模块名称 | 新增工具栏“坐标与角度”“名称标注”开关。坐标面板选择连杆或关节原点，支持机器人根坐标系与直接父节点坐标系；显示 XYZ（m）及固定轴 XYZ 的 RPY（rad）。姿态使用… |
| [reviews/2026-10-19/urdf-preview.md](reviews/2026-10-19/urdf-preview.md) | URDF 预览实现与验收 | 任务：[urdf-preview-20261019](../../tasks/urdf-preview-20261019.json)；使用与范围：[URDF 预览](../.… |
| [reviews/2026-10-19/workbench-response-latency.md](reviews/2026-10-19/workbench-response-latency.md) | 工作台响应延迟排查与修复 · 2026-10-19 | 任务 [workbench-response-latency-20261019](../../tasks/workbench-response-latency-2026101… |
| [reviews/2026-10-19-light-index.md](reviews/2026-10-19-light-index.md) | 轻量标题与函数索引：实现与同目录实测 | 2026-10-19，本地候选已通过 `start.command` 加载到 HTTPS9999。Aide 核心和 StarLink 均有修改，没有提交、推送或发布；未调用付… |
| [reviews/2026-10-19-light-release.md](reviews/2026-10-19-light-release.md) | Lightweight knowledge index release | Published [Aide v0.1.17.2-RC1](https://github.com/skyelan1999/aide/releases/tag/v0.1.17… |
| [reviews/2026-10-19-starlink-fulltext-comparison.md](reviews/2026-10-19-starlink-fulltext-comparison.md) | 同一目录：StarLink 与全文搜索定位原文实测 | 实测日期：2026-10-19。Aide `7774f424`，StarLink `fbaa170`（0.1.2）。本轮仅测量、记录；没有修改产品、调用付费模型或发布。 |
| [reviews/2026-10-20-button-feedback/README.md](reviews/2026-10-20-button-feedback/README.md) | 按钮等待反馈检查 · 2026-10-20 | 用户报告：部分 Aide 按钮需要反复点击，感觉没有响应。范围为 Aide 主界面及内建面板；独立插件 iframe 内部按钮不在本轮逐项验收范围。 |
| [reviews/2026-10-20-command-ssh/README.md](reviews/2026-10-20-command-ssh/README.md) | 命令底栏 SSH 限制与交互修复 | 用户报告底栏命令显示工作区受限。根因不是缺少 SSH 传输：服务端 `shellSandboxPolicy` 目前在受限模式拒绝远程 shell；另外权限页的通用 segme… |
| [reviews/2026-10-20-compare-workbench-tabs.md](reviews/2026-10-20-compare-workbench-tabs.md) | Plugin workbench separate tabs — 2026-10-20 | Plugin cards and embedded workbench headers now expose a separate-tab action. The new t… |
| [reviews/2026-10-20-large-transfers/README.md](reviews/2026-10-20-large-transfers/README.md) | 大文件传输验收 · 2026-10-20 | 源码提交 `dfc772336984ada3b905cd0ad19a2598abc34fc9` 已推送 origin/main。基线 `bb25bdf3fbe34ac4482… |
| [reviews/2026-10-20-reminder-schedules/verification.md](reviews/2026-10-20-reminder-schedules/verification.md) | 提醒定时执行验收 | 基线 `7b8dd80a554b73ddbf6b5d5a976912581e76a22e`，源码内容指纹和实际命令见 [verification.json](verifica… |
| [reviews/2026-10-20-step-assembly/README.md](reviews/2026-10-20-step-assembly/README.md) | STEP爆炸与零件拆装 · 2026-10-20 | 任务`step-assembly-explode-20261020`，基线`a2c6d5c9c0611848e8036c7ba682c2e00074aaa2`。路由因“安装”… |
| [reviews/2026-10-20-terminal-console-polish/README.md](reviews/2026-10-20-terminal-console-polish/README.md) | 设备终端控制台布局 · 2026-10-20 | 此次迭代把连接导航、终端操作和连接详情分开： |
| [reviews/2026-10-20-terminal-market-update/README.md](reviews/2026-10-20-terminal-market-update/README.md) | Terminal 市场1.1.1登记 | 用户授权“更新一下，然后列一下阻塞原因”。市场public listing更新到1.1.1预发布，ZIP沿用公开Release的104320字节与SHA256 f70d53d… |
| [reviews/2026-10-20-terminal-merge-main/README.md](reviews/2026-10-20-terminal-merge-main/README.md) | Terminal 源码合并 main | 用户明确要求“直接合并到main”，并表示将在其他环境测试。本次只执行源码整合与合并，不创建宿主新版本/tag/正式镜像、不替换运行实例。用户本次源码合并授权不被描述为完整发… |
| [reviews/2026-10-20-terminal-release/README.md](reviews/2026-10-20-terminal-release/README.md) | Terminal 1.1.0 预发布交付 | 用户授权：“可以，推上去吧，做好release”（2026-10-20）。本次交付包括常驻本地/SSH工作台、日志与新标签页入口。 |
| [reviews/2026-10-20-terminal-ui-release/README.md](reviews/2026-10-20-terminal-ui-release/README.md) | Terminal v1.1.1 发布交付 | 用户授权：“push release”。本轮发布专业三栏终端工作台、连接搜索/筛选/历史分组、活动标签、连接与日志详情；配套宿主使独立标签页铺满窗口。 |
| [reviews/2026-10-20-terminal-workbench/README.md](reviews/2026-10-20-terminal-workbench/README.md) | Terminal 设备工作台 · 开发候选验收 | 在原命令提案插件上增加常驻设备终端工作台。支持本地 Bash PTY、真实 OpenSSH 交互、多会话隔离、标签切换、Ctrl+C、窗口尺寸适配、输出查找和磁盘日志。关闭或… |
| [reviews/2026-10-20-terminal-workbench-tab/README.md](reviews/2026-10-20-terminal-workbench-tab/README.md) | 工作台新标签页按钮验收 | 插件卡片及工作台标题栏新增“新标签页打开”，保留原页入口。新页面通过同源深链接自动创建独立沙箱和桥接；URL 仅携带插件 ID，使用同源登录存储，不携带令牌/票据，不依赖原页… |
| [reviews/2026-10-20-terminal-workbench-ui/README.md](reviews/2026-10-20-terminal-workbench-ui/README.md) | 终端工作台界面重排 · 2026-10-20 | 双栏工作台：左侧搜索会话名称、主机、用户名或目录，按全部、运行中、SSH筛选；右侧显示当前连接、分组操作、会话标签和终端。选中状态、后台连接与日志状态使用真实数据。手机使用抽… |
| [reviews/2026-10-20-urdf-lightweight/README.md](reviews/2026-10-20-urdf-lightweight/README.md) | URDF标注轻量化 · 2026-10-20 | 任务：`urdf-lightweight-callouts-20261020`，基线`b97dc2aa76685ed70f2971caba45bbc1a6f472f7`。采用… |
| [reviews/2026-10-21-calendar-audit/delivery.md](reviews/2026-10-21-calendar-audit/delivery.md) | 历法增强与两个独立工作台交付 | 2026-10-21完成，用户在原有黄历/农历审计需求上追加「农历和现在时间也做个工作台」。原始宿主基线ce15b170；验收前同步远端main到a0ffa35a，保留其余1… |
| [reviews/2026-10-21-plugin-file-preview/verification.md](reviews/2026-10-21-plugin-file-preview/verification.md) | 插件文件预览验收 | 基线 `ef45559081726cf5229691ce67ec7c00a0622bb6`。本任务实现宿主通用接口，未安装到用户实际工作区、未发布宿主镜像。日期采用客户端 A… |
| [reviews/2026-10-21-plugin-routing/verification.md](reviews/2026-10-21-plugin-routing/verification.md) | 商店插件路由验收 | 任务 `plugin-router-20261021`，基线 `80542984d28e1d260126ae14ce867c403e9bb861`。客户端日期2026-10-… |
| [reviews/2026-10-21-professional-project-release.md](reviews/2026-10-21-professional-project-release.md) | Aide 与 ProfessionalProject 发布准备 — 2026-10-21 | 用户授权 push、release 和新版插件包上传，私有插件独立分发。 |
| [reviews/2026-10-22-multiple-local-directories.md](reviews/2026-10-22-multiple-local-directories.md) | 多目录与市场修复验收 | 源码起点 86d7617c；独立工作树、隔离 Docker 容器 `aide-mount-acceptance-20261022`，全部目录和认证数据均为临时 fixture… |
| [reviews/2026-10-22-plugin-context-menu/review.md](reviews/2026-10-22-plugin-context-menu/review.md) | 插件文件右键菜单按需显示 · 2026-10-22 | 基线Aide `e1691cc401bd495d5013552c83dcfef77c584450`；Compare私有仓库基线`f7902a7`，其0.3.2仍为未发行候选。… |
| [reviews/2026-10-26-open-issue-review/GOAL.md](reviews/2026-10-26-open-issue-review/GOAL.md) | 持续目标：处理剩余83项 Aide issues | 2026-10-29用户明确要求继续剩余83项。上批修复已由PR595合入main `d1a77ac9`，426项已关闭，83项仍open；最终逐项状态见[合并与关闭审计](… |
| [reviews/2026-10-26-open-issue-review/HANDOFF-2026-10-28.md](reviews/2026-10-26-open-issue-review/HANDOFF-2026-10-28.md) | Aide bug 修复交接 — 2026-10-28 | 更新时间：2026-10-28T23:36:39.762686+00:00（UTC）。当前用户要求汇报状态并编写交接文件；全部剩余issue目标继续保留，未宣称完成。 |
| [reviews/2026-10-26-open-issue-review/evidence/issue-104-comment.md](reviews/2026-10-26-open-issue-review/evidence/issue-104-comment.md) | issue-104-comment |  |
| [reviews/2026-10-26-open-issue-review/evidence/issue-112-comment.md](reviews/2026-10-26-open-issue-review/evidence/issue-112-comment.md) | issue-112-comment |  |
| [reviews/2026-10-26-open-issue-review/hundred-20261028-04.md](reviews/2026-10-26-open-issue-review/hundred-20261028-04.md) | hundred-20261028-04 |  |
| [reviews/2026-10-26-open-issue-review/integration-2026-10-29.md](reviews/2026-10-26-open-issue-review/integration-2026-10-29.md) | 修复分支集成与回归 · 2026-10-29 | 本轮按用户明确授权，将 `codex/open-issue-review-20261026` 与最新 main 集成，回归后通过现有保护流程合入 main，并仅在远端包含修复… |
| [reviews/2026-10-26-open-issue-review/ordered-review.md](reviews/2026-10-26-open-issue-review/ordered-review.md) | 272 项 open issue 按编号逐条审查 | 审查对象是原清单中 272 个 `pending-review` 条目，固定范围从 #28 到 #358，按编号升序逐项核对，全部完成。编号间隔来自该固定集合，不代表跳过条目… |
| [reviews/2026-10-26-open-issue-review/review.md](reviews/2026-10-26-open-issue-review/review.md) | Open issues 首轮审查 · 2026-10-26 | 后续状态：首轮历史记录如下；第2轮修复#124后，第3轮已将原剩余272项按编号全部核对，详见[完整逐项审查](ordered-review.md)。历史待审数字仅表示当时状… |
| [reviews/2026-10-29/attachment-context-budget.md](reviews/2026-10-29/attachment-context-budget.md) | Attachment context budget · 2026-10-29 | Issue: [Aide #601](https://github.com/skyelan1999/aide/issues/601). Baseline `d1a77ac93… |
| [reviews/2026-10-29-plugin-release-market/README.md](reviews/2026-10-29-plugin-release-market/README.md) | README |  |
| [reviews/2026-10-30-launcher-stop-privacy.md](reviews/2026-10-30-launcher-stop-privacy.md) | #640 Safari 停止隐私验收（2026-10-30） | 代码提交：`43e80b45`，本地 quick 内容指纹：`6bdbc2800e6c365d6c1df7993b271a3dfedc4810da69a67961f162d0… |
| [reviews/2026-10-30-reference-relay.md](reviews/2026-10-30-reference-relay.md) | 项目文件引用中继验收记录 | 关联：Issue [#644](https://github.com/skyelan1999/aide/issues/644)。基线 `d012e0928d095cbbfa3… |
| [reviews/2026-10-30-windows-build-proxy-649.md](reviews/2026-10-30-windows-build-proxy-649.md) | Windows 构建代理修复验收（#649） | 问题：[issue #649](https://github.com/skyelan1999/aide/issues/649)。实现：[PR #650](https://gi… |
| [reviews/2026-10-30-windows-entrypoints.md](reviews/2026-10-30-windows-entrypoints.md) | Windows Git BAT 入口修复验收（#646） | 用户确认故障发生在 Git 源码目录。基线 `820c18d8`，实现 PR [#647](https://github.com/skyelan1999/aide/pull/… |
| [reviews/2026-10-31-browser-account-balance-667.md](reviews/2026-10-31-browser-account-balance-667.md) | Issue 667: Safari prepaid balance acceptance | OpenAISupporter remains a data-only provider catalog. It declares the HTTPS page, |
| [reviews/2026-10-31-launcher-clean-acceptance-654.md](reviews/2026-10-31-launcher-clean-acceptance-654.md) | 启动器七接口：干净环境验收（#654） | 本记录对应 [issue #654](https://github.com/skyelan1999/aide/issues/654) 和 [PR #650](https://… |
| [reviews/2026-10-31-openai-supporter-compat-661.md](reviews/2026-10-31-openai-supporter-compat-661.md) | OpenAISupporter 源码兼容验收 · Issue #661 | 问题：源码构建已包含 USD 支持，但版本身份仍为 0.1.17.6 RC1。市场为避免不含 USD 的已发布 RC1 安装该插件，将最低发行版本设为 RC2，因此也拦截了具… |
| [reviews/2026-10-31-plugin-account-quota-664.md](reviews/2026-10-31-plugin-account-quota-664.md) | Plugin account quota - issue664 | The account pool previously consumed monetary provider-support balances only. A local C… |
| [reviews/2026-10-31-sftp-reference-relay-655.md](reviews/2026-10-31-sftp-reference-relay-655.md) | SFTP 下载脚本中继验收（#655） | 用户确认：脚本部署在能访问 SFTP 服务的远程设备上，Aide 经脚本访问原 SFTP，保留用户名、密码/私钥及 SSH 主机校验。基线 main `7a1e4b6766f… |
| [reviews/2026-11-01/async-collaboration-push.md](reviews/2026-11-01/async-collaboration-push.md) | 异步协同默认与功能分支整理（2026-11-01） | 用户要求：先切换到异步协同，把代码 push，保持工作区干净。目标分支为 `feat/selfdev-ab-proposals`，本次不合并 main、不升版、不替换运行服务。 |
| [reviews/2026-11-01/execution-environments.md](reviews/2026-11-01/execution-environments.md) | 按需执行环境验收（2026-11-01） | 已在功能分支实现并验证。当前运行的 Aide 服务未重启，未部署、未提交或推送本轮改动。 |
| [reviews/2026-11-01/luna-large-engineering-benchmark.md](reviews/2026-11-01/luna-large-engineering-benchmark.md) | Luna 工程实现与验证对比（2026-11-01） | 结果：首批顺序运行的合成工程没有取得并行速度收益。1X本身仅3–5分钟，不能代表约10/30分钟档位；另设[真实源码静态审查组](luna-static-audit-benc… |
| [reviews/2026-11-01/luna-random-queue-1x5x-retest.md](reviews/2026-11-01/luna-random-queue-1x5x-retest.md) | 当前默认随机队列 1X / 5X 重测（2026-11-01） | 用户要求“再测一下1x和5x”。本轮测试当前源码的默认调度，不开启强制18项微任务或显式all-slots实验提示。相同20模块工程、high参数、独立干净会话及工作区，同时… |
| [reviews/2026-11-01/luna-random-queue-repeat.md](reviews/2026-11-01/luna-random-queue-repeat.md) | Luna默认随机队列 1X / 5X 同条件重复（2026-11-01） | 用户在[上一轮重测](luna-random-queue-1x5x-retest.md)后要求“再测下”。本轮复用完全相同的源码快照、Linux ARM64测试二进制、20模… |
| [reviews/2026-11-01/luna-random-queue-third.md](reviews/2026-11-01/luna-random-queue-third.md) | Luna默认随机队列第三轮同条件测试（2026-11-01） | 用户再次要求“再测下”。沿用[第二轮重复测试](luna-random-queue-repeat.md)的同一5981文件快照和ARM64测试二进制，不混入工作区之后的开发，… |
| [reviews/2026-11-01/luna-stage-time-breakdown.md](reviews/2026-11-01/luna-stage-time-breakdown.md) | Luna 1X / 5X 分阶段计时（2026-11-01） | 本轮同一20模块工程：1X用时213.384秒，5X用时165.835秒，减少47.549秒（22.28%），加速比1.287倍。各一条有效样本，不能视为稳定加速比或5倍提速… |
| [reviews/2026-11-01/luna-static-audit-benchmark.md](reviews/2026-11-01/luna-static-audit-benchmark.md) | Luna 真实源码静态审查对比（2026-11-01） | 状态：真实付费实测进行中，尚无最终速度或准确性结论。与[工程实现对比](luna-large-engineering-benchmark.md)分开，不把Node语法检查当作… |
| [reviews/2026-11-01/parallelism-cost-benchmark.md](reviews/2026-11-01/parallelism-cost-benchmark.md) | 1x / 10x task time and token benchmark | Date: 2026-11-01 |
| [reviews/2026-11-01/parallelism-cost-luna-benchmark.md](reviews/2026-11-01/parallelism-cost-luna-benchmark.md) | GPT-6 Luna 1x / 10x task benchmark | Date: 2026-11-01 |
| [reviews/2026-11-01/virtual-work-queue.md](reviews/2026-11-01/virtual-work-queue.md) | 小任务队列与自动补位（2026-11-01） | 根据用户“50个小任务、完成一个后拉新任务到坑位”的建议，保留按需临时环境架构，增加批量注册、依赖就绪队列、空闲槽位自动补位、队列分页查询和完成者优先收集。没有固定拆分数量；… |
| [reviews/2026-11-01/work-queue-all-slots.md](reviews/2026-11-01/work-queue-all-slots.md) | 随机就绪队列与全部工作槽位（2026-11-01） | 用户纠正“不必有一个倍速管理”。实现采用按需拆分/验收与代码调度分阶段运行：同步environment_run_queue期间主模型暂停自身推理，原本预留的一个名额借给工作池… |
| [reviews/2026-11-02/relay-deadline-ordering.md](reviews/2026-11-02/relay-deadline-ordering.md) | 中继截止时间通知顺序 | 问题：[722](https://github.com/skyelan1999/aide/issues/722)。在 ac3db919 的双 worker 全量 race 中… |
| [reviews/2026-11-02/release-readiness.md](reviews/2026-11-02/release-readiness.md) | Release 与异常定位验收进度 · 2026-11-02 | 最新状态：**[v0.1.18.0-RC1 已正式公开并标为 Latest](https://github.com/skyelan1999/aide/releases/tag… |
| [reviews/2026-11-02/release-review-remediation.md](reviews/2026-11-02/release-review-remediation.md) | 近期提交审阅修复：执行环境与插件门禁 | 审阅基线为 `f7f3a6156ac66ef083acf323a466ea1154065415`，范围为最近十个包含源码、脚本或 CI 配置的非合并提交。用户随后要求修复。三… |
| [reviews/2026-11-02/runtime-test-image-selection.md](reviews/2026-11-02/runtime-test-image-selection.md) | 本地资产验收镜像选择 | 问题：[719](https://github.com/skyelan1999/aide/issues/719)。main `8b9f73fa` 的完整 Go 验收已通过：1… |
| [reviews/2026-11-02/static-audit-seed-remediation.md](reviews/2026-11-02/static-audit-seed-remediation.md) | 静态审阅基准注入点适配 | 修复对象：[715](https://github.com/skyelan1999/aide/issues/715)。在 main `418a6ce0` 的完整 race 套… |
| [reviews/2026-11-02/terminal-release-summary.md](reviews/2026-11-02/terminal-release-summary.md) | Terminal 会话复制、Telnet、X11 发行验收 | 已正式发布并标记 Latest：[Aide v0.1.18.0-RC3](https://github.com/skyelan1999/aide/releases/tag/v… |
| [reviews/2026-11-03/lan-access/README.md](reviews/2026-11-03/lan-access/README.md) | 局域网密码访问验收 | 任务：[remote-access-20261103](../../../tasks/remote-access-20261103.json)；集中问题：[Aide #753… |
| [reviews/2026-11-03/windows-compact-tabs/README.md](reviews/2026-11-03/windows-compact-tabs/README.md) | Windows compact app tabs and icon — #757 | The strip uses 32 DIP instead of the former fixed 48 px allocation (48→32 physical pixe… |
| [reviews/2026-11-03/windows-native-tabs/README.md](reviews/2026-11-03/windows-native-tabs/README.md) | Windows 原生选项卡外观 | 任务：[windows-native-tabs-20261103](../../../tasks/windows-native-tabs-20261103.json)；问题：… |
| [reviews/2026-11-03-windows-stop-recovery-755.md](reviews/2026-11-03-windows-stop-recovery-755.md) | Windows stop recovery — Issue #755 | Implementation repository: `skyelan1999/aide`; [issue #755](https://github.com/skyelan1… |
| [reviews/2026-11-04-ssh-workspace-compatibility-audit.md](reviews/2026-11-04-ssh-workspace-compatibility-audit.md) | Aide 插件与 SSH 权限兼容性审计（2026-11-04） | 连接身份必须独立： |
| [reviews/2026-11-07-copyright-license-audit/proposed-diff.md](reviews/2026-11-07-copyright-license-audit/proposed-diff.md) | Proposed repair diff, after read-only audit | The following is a reviewable change list, not evidence that a rebuild or release passe… |
| [reviews/2026-11-07-copyright-license-audit/report.md](reviews/2026-11-07-copyright-license-audit/report.md) | Aide copyright and third-party license audit — 2026-11-07 | Scope: checked-out `main` at `9aef74ff7ae525a636d5f6fd6d62b42982655585`, with pre-exist… |
| [reviews/2026-11-08-computer-control-gap.md](reviews/2026-11-08-computer-control-gap.md) | 电脑控制链路检查与候选修复 | 关联任务：`assisted-ui-actions-20261108`、`computer-virtual-pointer-20261108`。基线 `3edafef7`，继… |
| [reviews/2026-11-08-nonplugin-issue-audit.md](reviews/2026-11-08-nonplugin-issue-audit.md) | Aide 非插件、非 Windows Issue 核查（2026-11-08） | 基线：`origin/main` `b82120e599bfaefa56bf01b132822d8510c180ae`。审计在独立工作树执行；原 `main` 工作树的已修改… |
| [reviews/2026-11-09-computer-actions.md](reviews/2026-11-09-computer-actions.md) | 电脑控制动作补齐与当前实例验收 | 任务：`computer-actions-20261108`；集中跟踪：[Aide #835](https://github.com/skyelan1999/aide/iss… |
| [reviews/2026-11-09-large-markdown-attachments.md](reviews/2026-11-09-large-markdown-attachments.md) | 大 Markdown 附件发送修复 | 任务 `large-markdown-attachment-20261109`；[集中跟踪 #836](https://github.com/skyelan1999/aide… |
| [reviews/2026-11-11-aide-docs.md](reviews/2026-11-11-aide-docs.md) | Aide 文档与首页维护核对 | 日期：2026-11-11；任务 `aide-docs-whitepaper-20261111`。作者署名按用户提供的 **Skye Lan**，未推定单位。 |
| [reviews/2026-11-11-mapcanvas-0.2.0.md](reviews/2026-11-11-mapcanvas-0.2.0.md) | MapCanvas 0.2.0：路径收起、灰色画笔和 AI 工具 | 任务mapcanvas-ai-tools-20261111；集中Issue [#843](https://github.com/skyelan1999/aide/issues… |
| [reviews/2026-11-11-mapcanvas-gray-ui.md](reviews/2026-11-11-mapcanvas-gray-ui.md) | MapCanvas 0.2.1：原图灰度一致与界面打磨 | 任务mapcanvas-gray-ui-20261111，集中Issue[#845](https://github.com/skyelan1999/aide/issues/8… |
| [reviews/2026-11-11-mapcanvas.md](reviews/2026-11-11-mapcanvas.md) | 栅图 MapCanvas 公用版集成与发布 | 任务 mapcanvas-public-plugin-20261111；集中跟踪 [#841](https://github.com/skyelan1999/aide/iss… |
| [reviews/2026-11-11-terminal-relay-performance.md](reviews/2026-11-11-terminal-relay-performance.md) | Terminal 中继回显优化与本机验收 | 日期：2026-11-11；跟踪：[Aide #848](https://github.com/skyelan1999/aide/issues/848)。用户反馈为SSH/T… |
| [reviews/2026-11-12-directory-object-bridge/README.md](reviews/2026-11-12-directory-object-bridge/README.md) | Directory object bridge - 2026-11-12 | Addresses Aide #773, preserving selected-directory functionality as explicitly requeste… |
| [reviews/2026-11-12-final-native/README.md](reviews/2026-11-12-final-native/README.md) | Final native decoder and PDF checks — 2026-11-12 | Baseline: `7fbb1961abac0d8d4ac1a80d022214433f3df57c`. This source change covers 14 reta… |
| [reviews/2026-11-12-final-ssh/README.md](reviews/2026-11-12-final-ssh/README.md) | SSH/plugin completion checks — 2026-11-12 | Scope: #790 on main baseline `ccec15d2bc015f41b492ebe39eef6a9830a16206`. This is source… |
| [reviews/2026-11-12-remaining-issues/README.md](reviews/2026-11-12-remaining-issues/README.md) | Remaining Aide issues — 2026-11-12 | Baseline `24a28199`; 67 initially open issues reviewed individually. Source outcomes ar… |
| [reviews/2026-11-12-repo-triage/README.md](reviews/2026-11-12-repo-triage/README.md) | 2026-11-12 Aide Issue / PR 核查 | 初始清单为 **111 个开放 Issue、10 个开放 PR**；操作账号 `skyelan1999`。 |
| [reviews/2026-11-12-repo-triage/actions.md](reviews/2026-11-12-repo-triage/actions.md) | Reviewed workflow upgrades | Consolidates the useful dependency-only changes from #826–#830 onto current main. |
| [reviews/2026-11-12-repo-triage/pr670.md](reviews/2026-11-12-repo-triage/pr670.md) | PR #670 current-main review | The opt-in browser balance capability is still absent from main and remains useful. |
| [reviews/2026-11-12-repo-triage/pr671.md](reviews/2026-11-12-repo-triage/pr671.md) | PR #671 current-main review | Reviewed against `6047b69c` and refreshed after main merged #852 as `85b172ed`. |
| [reviews/2026-11-13-aide-usability/README.md](reviews/2026-11-13-aide-usability/README.md) | Aide 与插件可用性排查 | 范围：市场 `7a7aa3d8912471ee53391d307b8c88ac74146726` 的 32 个公开安装包，以及 11 个独立本地插件身份。公开包逐个核对 SH… |
| [reviews/2026-11-13-project-goals-knowledge/README.md](reviews/2026-11-13-project-goals-knowledge/README.md) | 目标验收与项目知识：源码验收 | 日期：2026-11-13。任务：[project-goals-knowledge-20261113](../../tasks/project-goals-knowledge… |
| [reviews/2026-11-13-runtime-plugin-update.md](reviews/2026-11-13-runtime-plugin-update.md) | 2026-11-13 运行环境与插件更新验收 | 本次明确授权更新既有运行实例、插件发行与市场，明确排除 Aide Release。没有升 Aide 版本号、创建 Aide tag、触发 Delivery 或发布 Aide … |
| [reviews/2026-11-13-source-integrity.md](reviews/2026-11-13-source-integrity.md) | 源码构建完整性告警修复与运行验收 | 关联 [Issue #888](https://github.com/skyelan1999/aide/issues/888) 和 [修复 PR #889](https://… |
| [reviews/2026-11-14-common-workflow-acceptance.md](reviews/2026-11-14-common-workflow-acceptance.md) | Aide 与已安装插件常用流程验收 · 2026-11-14 | 任务：`common-workflow-acceptance-20261114`。范围为本机 Aide 和原有 35 个插件；保留原布局、配置、会话、待审批任务、草稿和业务数… |
| [reviews/2026-11-14-dwg-preview.md](reviews/2026-11-14-dwg-preview.md) | DWG 预览验收记录（#899） | 本记录区分源码、隔离测试、运行实例与发行状态；Aide 无新版本号、标签或 Release。用户会话、审批、草稿、设置及安装插件必须保留。 |
| [reviews/2026-11-14-go-full-timeout.md](reviews/2026-11-14-go-full-timeout.md) | 全量 Go 超时排查（#903） | 此前两次命令分别给整个 `internal/server` 测试包设置 5 分钟、15 分钟累计限时。panic 栈中 Harness / Reminder 当前测试仅运行约… |
| [reviews/2026-11-15-cad-all-entities.md](reviews/2026-11-15-cad-all-entities.md) | CAD 实体完整性与 main 集成验收 | 任务 `cad-all-entities-20261115`，关联 #913。用户要求解决此前 89 份部分显示问题，完整测试后合并 main 并推送；没有要求升版、打 ta… |
| [reviews/2026-11-15-cad-font-fidelity.md](reviews/2026-11-15-cad-font-fidelity.md) | CAD/PDF font fidelity follow-up · 2026-11-15 | The preview previously replaced every CAD typeface with one CJK font. Unembedded |
| [reviews/2026-11-15-cad-remaining-pdf.md](reviews/2026-11-15-cad-remaining-pdf.md) | 六份 CAD 恢复与 PDF 全量复测 | 任务：`cad-remaining-pdf-20261115`；关联已有问题 #913。此记录仅含脱敏结论，用户图纸和逐文件名称留在本机报告，不上传公开仓库。 |
| [reviews/2026-11-15-cad-shx-restoration.md](reviews/2026-11-15-cad-shx-restoration.md) | CAD SHX font recovery follow-up | This follow-up extends the [font fidelity work](2026-11-15-cad-font-fidelity.md) from m… |
| [reviews/2026-11-15-dwg-completeness.md](reviews/2026-11-15-dwg-completeness.md) | DWG 详细预览完整性改进（#913） | 继续处理同一份真实 DWG。浏览器解析器原先只保留 6,841 个模型实体，静默跳过 HATCH、LEADER、ATTRIB 和 ACAD_PROXY_ENTITY；旧画法还… |
| [reviews/2026-11-15-dwg-native-controls-idle.md](reviews/2026-11-15-dwg-native-controls-idle.md) | 图纸直接测量按钮与操作期间误锁屏修复 | 任务 `dwg-native-controls-idle-20261115`，继承 `dwg-spline-recovery-measure-20261115`。原始图纸及归… |
| [reviews/2026-11-15-dwg-preview-failure.md](reviews/2026-11-15-dwg-preview-failure.md) | DWG 展开与异常样条预览修复验收（#913） | 用户报告的真实只读引用图纸为 959,630 字节（AC1032）。固定 LibreDWG 0.14 转为 ASCII DXF 后为 6,685,450 字节、804,847… |
| [reviews/2026-11-15-dwg-spline-measure-archive.md](reviews/2026-11-15-dwg-spline-measure-archive.md) | DWG 样条恢复、测量、主题及归档检查 | 关联任务：`dwg-spline-recovery-measure-20261115`；关联问题：[aide #913](https://github.com/skyelan… |
| [reviews/2026-11-16-cad-final-fonts.md](reviews/2026-11-16-cad-final-fonts.md) | Remaining font recovery and preview checks | This follow-up starts from main `4737cb97`, with 123 CAD entries retaining substitution… |
| [reviews/2026-11-16-cad-remaining-shx.md](reviews/2026-11-16-cad-remaining-shx.md) | Remaining CAD SHX recovery | This follows the [first SHX recovery](2026-11-15-cad-shx-restoration.md), starting from… |
| [reviews/2026-11-16-office-collabora.md](reviews/2026-11-16-office-collabora.md) | Collabora Online Office 插件集成验收 | 任务：office-collabora-20261116。用户要求集成 Collabora Online，使 Office 文件可预览、编辑，并向 Aide AI 开放；补充… |
| [reviews/2026-11-16-office-native-preview.md](reviews/2026-11-16-office-native-preview.md) | Office layout and presentation preview | The user requests complete XLSX merged-cell/style/image/multiline rendering, native PPT… |
| [reviews/2026-11-16-office-offline.md](reviews/2026-11-16-office-offline.md) | Built-in offline Office acceptance | Requirement: Office preview/edit/save directly in Aide, entirely offline, with |
| [reviews/2026-11-16-office-publication.md](reviews/2026-11-16-office-publication.md) | Office 1.2.0 publication | The user explicitly authorized pushing and publishing to the marketplace after |
| [reviews/2026-11-16-terminal-persistence.md](reviews/2026-11-16-terminal-persistence.md) | Terminal 会话持久化修复（2026-11-16） | 任务：[terminal-persistence-20261116](../tasks/terminal-persistence-20261116.json)。实现位于 Ai… |
| [reviews/2026-11-17-cad-file-click-window.md](reviews/2026-11-17-cad-file-click-window.md) | CAD 文件双击打开窗口 | 原生 Aide 在连续验收 STEP 文件时，双击文件行会先打开当前页预览，再打开文件标签。两个预览可能同时申请 STEP 解析，触发忙碌提示；重载后可以显示。相同零件按单击… |
| [reviews/2026-11-22-assistant-autonomy-weather.md](reviews/2026-11-22-assistant-autonomy-weather.md) | 助理自动交办与 Weather 验收 | 2026-11-22，本地 Aide `0.1.19.0 RC2`。任务：`assistant-autonomy-weather-20261122`。主程序已有较多未提交工作… |
| [reviews/2026-11-22-main-worktree-integration.md](reviews/2026-11-22-main-worktree-integration.md) | 当前工作区整合到 main | 用户要求把未提交内容整合到 main，随后明确范围为“当前工作区的全部有效改动”。不合入历史分支，不修改其他工作树，不推送或发布 Release。基线为 `ab2fecf59… |
| [reviews/2026-11-22-sip-call-disconnect.md](reviews/2026-11-22-sip-call-disconnect.md) | 普通 SIP 来电断线与历史开场 | 用户明确要求：接通后“先说一句根据历史推演的引导话”，避免固定自报名字；查询工具后可以继续对话。保留原有待审事项，不批准、拒绝、恢复或修改它们。本次只做本地构建，未推送或发布。 |
| [reviews/2026-11-22-sip-task-callback.md](reviews/2026-11-22-sip-task-callback.md) | SIP 任务完成回拨 | 本地任务：`sip-task-callback-20261122`。不发布 Aide 新版本，不改变现有待审任务。 |
| [reviews/2026-11-22-sip-user-hangup.md](reviews/2026-11-22-sip-user-hangup.md) | 用户语音主动挂断 SIP 电话 | 用户确认，本轮重点是“小绵不能主动挂断”。上一通实际电话中，用户说“挂了吧，挂了吧，你给挂了吧”，助理只说告别语；网关没有主动挂断事件，最终是话机发送 SIP BYE。本次只… |
| [reviews/2026-11-23-main-push-integration.md](reviews/2026-11-23-main-push-integration.md) | 本地工作区提交与远端 main 整合 | 用户在本地工作区全部有效改动提交后要求“推送”。推送前发现原仓库没有远端配置，旧 Git 对象读取异常导致常规拉取失败，因此使用不在 iCloud 中的干净临时克隆导入本地已… |
| [reviews/2026-11-28/issue-986-static-boundaries.md](reviews/2026-11-28/issue-986-static-boundaries.md) | #986：Compose 选择与音频值域静态复核 | 日期：2026-11-28（Asia/Shanghai）。操作账号：skyelan1999。 |
| [reviews/2026-11-28-openjpeg-native-header-911.md](reviews/2026-11-28-openjpeg-native-header-911.md) | OpenJPEG JP2 Header source defense — Issue #911 | Date: 2026-11-28 (Asia/Shanghai). Source-only handoff; native build blocked. |
| [reviews/2026-11-29-execution-contract/README.md](reviews/2026-11-29-execution-contract/README.md) | 执行契约原型第一阶段验收 | 日期：2026-11-29。任务：`execution-contract-prototype-20261129`。本阶段完成契约 v1、三类独立适配器、保守依赖图和持久调用方… |
| [reviews/2026-11-29-execution-contract-go/README.md](reviews/2026-11-29-execution-contract-go/README.md) | Aide Go 上下文来源与文件契约接入验收 | 日期：2026-11-29，Asia/Shanghai。任务：`execution-contract-go-20261129`。 |
| [reviews/2026-12-10-lean-core-baseline.md](reviews/2026-12-10-lean-core-baseline.md) | lean-core 度量基线 | 单文件行数 Top 10： |
| [reviews/20261023/auto-media-routing.md](reviews/20261023/auto-media-routing.md) | Auto media routing and TTS Tools — 2026-10-23 | Refs #40. Previous Auto catalog contained only text task-role scores. The reported repe… |
| [reviews/20261023/qwen-adapters.md](reviews/20261023/qwen-adapters.md) | Qwen adapters — local acceptance, 2026-10-23 | Fixes #38. Local deployment only; this record does not claim a merged release or market… |
| [reviews/20261023/slim-runtime-sdk/README.md](reviews/20261023/slim-runtime-sdk/README.md) | 运行镜像 / 开发工具拆分验收 | 基线：`ba11253683d9383c3356387f32e46f4e5c35a3a5`；独立分支 `feat/slim-runtime-sdk-20261023`。本记录… |
| [reviews/20261023/slim-runtime-sdk/release-notes-draft.md](reviews/20261023/slim-runtime-sdk/release-notes-draft.md) | 精简运行环境与独立开发工具包（发布说明草稿，未发布） | 默认运行镜像移除 Go SDK、C/C++ 编译器、make 和 npm/npx，保留 Python、Node、Git/SSH、Office/DXF 与离线语音运行依赖。日常… |
| [reviews/20261023/step-plugin-extraction.md](reviews/20261023/step-plugin-extraction.md) | Optional STEP preview extraction · 2026-10-23 | User goal: faster default deployment and smaller releases, with DXF preview retained. |
| [reviews/20261102/build-recycle-745.md](reviews/20261102/build-recycle-745.md) | Build recycling and disk recovery — issue 745 | Source acceptance head: `2d3da8d0f3dc45851c979e7fd7c7bc16263d5158`. |
| [reviews/20261102/codex-host-source-cache-743.md](reviews/20261102/codex-host-source-cache-743.md) | Codex host source cache — issue 743 acceptance | Implementation commit: `92e95b842981cce06c8641d39a6330eabbd1d520`. |
| [reviews/20261102/experience-runtime-744.md](reviews/20261102/experience-runtime-744.md) | Experience runtime initialization — issue 744 | Source fix: `e70300c326e0fb3272c9d4f5e91b97ae4828aa4a`. |
| [reviews/approval-checkpoint-20261009.md](reviews/approval-checkpoint-20261009.md) | 审批管理与证据：源码检查点 · 2026-10-09 | 用户授权：“先把现有的push一版，更新下文档”。本次从 `8b5d926735402f037a959ee991024aaa607dc09c` 整理现有审批改动，提交推送至 … |
| [reviews/approval-cross-session-20261010.md](reviews/approval-cross-session-20261010.md) | 实际环境跨会话审批验收 · 2026-10-10 | 源码基线：`53c98f9eca090ec4c970f787b251a65f1ff7baab`。实际实例 `https://localhost:9999`，原生 Safari… |
| [reviews/auto-model-router-delivery-20261022.md](reviews/auto-model-router-delivery-20261022.md) | AutoAiModelRouter host delivery · 2026-10-22 | Baseline `86d7617c470a0505b9bcf2bdf5c0e044a22f5b98`. Issue [#12](https://github.com/sky… |
| [reviews/builtin-avatar-pack-name-2026-10-01.md](reviews/builtin-avatar-pack-name-2026-10-01.md) | 内置虚拟形象包名称调整 | 日期：2026-10-01 |
| [reviews/capability-write-probe-20261012.md](reviews/capability-write-probe-20261012.md) | Connection capability write probe · 2026-10-12 | The capability dashboard now keeps read checks and write checks as separate, five-minut… |
| [reviews/continuity-acceptance-audit-20261010.md](reviews/continuity-acceptance-audit-20261010.md) | 连续工作与知识能力：验收审计 · 2026-10-12 | 本节于 2026-10-12 按当前工作树及其未提交差异复核；以下源码入口存在且接入，不等于完整行为已验收。用户已将验收从 Luna 改为由 Codex 继续；旧 Luna … |
| [reviews/continuity-acceptance-resumed-20261011.md](reviews/continuity-acceptance-resumed-20261011.md) | Aide 恢复完整验收 · 2026-10-11 | 当前源码候选及缺口总览见[验收审计](continuity-acceptance-audit-20261010.md#当前复核检查点--2026-10-12)。本日更新了用户… |
| [reviews/continuity-checkpoint-20261009.md](reviews/continuity-checkpoint-20261009.md) | 连续工作与知识能力：源码检查点 · 2026-10-09 | 用户授权：“先把现有的push一版，更新下文档”。从 `68af962a8498767628e99d403ab10b4bc4308dfe` 整理现有实现，提交至 `main`… |
| [reviews/function-batch-20261010.md](reviews/function-batch-20261010.md) | Aide 功能批次交接 · 2026-10-10 | 用户要求：“先实现所有功能推上去，剩下的在继续”。本次提交收录持续任务的现有实现、测试与文档；逐项产品验收继续，正式 Release 不在本批完成声明中。 |
| [reviews/luna-acceptance-handoff-20261010.md](reviews/luna-acceptance-handoff-20261010.md) | Aide 验收交接 · Luna · 2026-10-10 | 用户已改为由 Codex 继续完整验收，向量测试仍暂缓。新结果见[恢复验收收据](continuity-acceptance-resumed-20261011.md)；下文 … |
| [reviews/release-0.1.14.0-RC10-2026-10-02.md](reviews/release-0.1.14.0-RC10-2026-10-02.md) | aide 0.1.14.0 RC10 | RC10 首次提供 Release 镜像模式的 A/B 应用内升级：升级包校验后写入非活动槽，用户可从设置页手动激活；启动代理负责导入镜像、重建服务，并在健康检查失败时回滚。… |
| [reviews/release-0.1.14.0-RC11-2026-10-02.md](reviews/release-0.1.14.0-RC11-2026-10-02.md) | aide 0.1.14.0 RC11 | RC11 是 RC10 的升级测试目标，软件升级界面会把应用包暂存到非活动槽，供用户手动激活。激活流程由宿主启动器代理执行，并复用原会话、配置和工作区数据。 |
| [reviews/release-0.1.14.0-RC12-2026-10-02.md](reviews/release-0.1.14.0-RC12-2026-10-02.md) | aide 0.1.14.0 RC12 | RC12 修复了 macOS Release 启动器上的 A/B 升级失败。macOS 系统 Bash 3.2 不支持此前使用的大小写参数展开，导致宿主升级代理在处理手动激活… |
| [reviews/release-0.1.14.0-RC13-2026-10-02.md](reviews/release-0.1.14.0-RC13-2026-10-02.md) | aide 0.1.14.0 RC13 | RC13 发布统一的完整运行与应用内升级包。macOS、Windows 和 Ubuntu 启动文件与一个 Linux ARM64 镜像归档打在同一个 ZIP 中；可用该包首次… |
| [reviews/release-0.1.14.0-RC14-2026-10-02.md](reviews/release-0.1.14.0-RC14-2026-10-02.md) | aide 0.1.14.0 RC14 | The lightweight macOS launcher now retries and resumes interrupted GitHub Release image… |
| [reviews/release-0.1.14.0-RC15-2026-10-03.md](reviews/release-0.1.14.0-RC15-2026-10-03.md) | aide v0.1.14.0 RC15 | RC15 bundles the assistant harness policy fixes, assistant settings and trajectory fixe… |
| [reviews/release-0.1.14.0-RC8-2026-10-01.md](reviews/release-0.1.14.0-RC8-2026-10-01.md) | aide 0.1.14.0 RC8 Release notes | RC8 fixes the launcher package handoff identified in RC7. Platform ZIPs no longer requi… |
| [reviews/release-0.1.14.0-RC9-2026-10-01.md](reviews/release-0.1.14.0-RC9-2026-10-01.md) | aide 0.1.14.0 RC9 | The macOS launcher ZIP now explains the Gatekeeper first-run approval steps and a narro… |
| [reviews/release-0.1.15.0-RC1-2026-10-07.md](reviews/release-0.1.15.0-RC1-2026-10-07.md) | aide 0.1.15.0 RC1 | 新增模型计划校验、入口兼容、HTTP 工具反馈、自检次数、保存/恢复回归；实际 deepseek-chat 在 Safari 完成只读目录任务（3次工具调用、无询问/写入）。… |
| [reviews/release-0.1.15.0-RC2-2026-10-07.md](reviews/release-0.1.15.0-RC2-2026-10-07.md) | aide 0.1.15.0 RC2 | 新增模型计划校验、入口兼容、HTTP 工具反馈、自检次数、保存/恢复回归；实际 deepseek-chat 在 Safari 完成只读目录任务（3次工具调用、无询问/写入）。… |
| [reviews/release-0.1.15.0-RC3-2026-10-07.md](reviews/release-0.1.15.0-RC3-2026-10-07.md) | aide 0.1.15.0 RC3 | 新增模型计划校验、入口兼容、HTTP 工具反馈、自检次数、保存/恢复回归；实际 deepseek-chat 在 Safari 完成只读目录任务（3次工具调用、无询问/写入）。… |
| [reviews/release-0.1.16.0-RC1-2026-10-08.md](reviews/release-0.1.16.0-RC1-2026-10-08.md) | Aide 0.1.16.0 RC1 发布记录 | 用户授权：2026-10-07“整理一下，release吧”。GitHub prerelease published; all eight remote asset size… |
| [reviews/release-0.1.17.0-RC1-2026-10-08.md](reviews/release-0.1.17.0-RC1-2026-10-08.md) | Aide 0.1.17.0 RC1 发布记录 | 状态：**已发布 GitHub prerelease；本地完整验收、实际发行包启动及八项远端附件核对通过**。标签 `v0.1.17.0-RC1` 已推送；版本提交与发行镜像… |
| [reviews/release-0.1.17.0-RC2-2026-10-08.md](reviews/release-0.1.17.0-RC2-2026-10-08.md) | Aide 0.1.17.0 RC2 发布记录 | 状态：已发布 GitHub prerelease；完整代码门禁、实际发行包启动及八项远端附件逐项核对通过。用户授权：“所有的内容都推上去，然后release”。 |
| [reviews/release-0.1.17.1-RC1-2026-10-19.md](reviews/release-0.1.17.1-RC1-2026-10-19.md) | aide v0.1.17.1-RC1 | 本版本将 Docker 发行内容从 Git LFS 移回 GitHub Release，减少普通源码拉取的体积，并调整启动恢复顺序。 |
| [reviews/release-0.1.17.2-RC1-2026-10-19.md](reviews/release-0.1.17.2-RC1-2026-10-19.md) | Aide 0.1.17.2 RC1 | 知识星图新增本地标题和函数声明候选索引；StarLink 0.1.3 可返回命中片段与原文行号，页面搜索在源指纹校验后定位。 |
| [reviews/release-0.1.17.3-RC1-2026-10-20.md](reviews/release-0.1.17.3-RC1-2026-10-20.md) | Aide 0.1.17.3 RC1 | 插件卡片和内嵌工作台增加“在新标签页打开”。独立标签页沿用普通 Aide 鉴权，为当前工作区建立新的隔离工具连接，保留报告保存入口；启动 URL 只包含插件 ID。刷新和关闭… |
| [reviews/release-0.1.17.4-RC2-2026-10-21.md](reviews/release-0.1.17.4-RC2-2026-10-21.md) | aide 0.1.17.4 RC2 | 修复从独立项目文件页查看插件保存提案时，审批界面被文件视图遮挡的问题；点击查看待审批提案后进入对应会话。 |
| [reviews/release-0.1.17.5-RC1-2026-10-22.md](reviews/release-0.1.17.5-RC1-2026-10-22.md) | aide 0.1.17.5 RC1 | 插件自动安装开关移至「设置 → AI 与权限 → AI 管理权限 → 插件路由」。市场页保留搜索、分类与按需求匹配，沿用现有实例策略和权限规则。 |
| [reviews/release-0.1.17.5-RC2-2026-10-22.md](reviews/release-0.1.17.5-RC2-2026-10-22.md) | aide 0.1.17.5 RC2 | 插件自动安装开关移至「设置 → AI 与权限 → AI 管理权限 → 插件路由」。市场页保留搜索、分类与按需求匹配，沿用现有实例策略和权限规则。 |
| [reviews/release-0.1.17.5-RC3-2026-10-22.md](reviews/release-0.1.17.5-RC3-2026-10-22.md) | aide 0.1.17.5 RC3 | 修复 Windows Docker Desktop 使用 containerd 镜像存储时，离线镜像导入后的本机 ID 与包内 ID 不同，导致启动报“无法初始化 A/B 活… |
| [reviews/release-0.1.17.5-RC4-2026-10-23.md](reviews/release-0.1.17.5-RC4-2026-10-23.md) | Aide 0.1.17.5 RC4 release record — 2026-10-23 | The user requested “push release”, selected the main application plus BailianSupporter … |
| [reviews/release-0.1.17.5-RC8-2026-10-24.md](reviews/release-0.1.17.5-RC8-2026-10-24.md) | aide v0.1.17.5-RC8 | 工作区、会话及数据挂载保持原位置。需要 Go/C/C++/npm 编译能力时安装同版本可选开发工具包；助理不会自动把命令转发到工具包。私有插件独立安装，不进入公共源码、镜像和… |
| [reviews/release-assets-2026-10-01-RC9.md](reviews/release-assets-2026-10-01-RC9.md) | aide v0.1.14.0 RC9 Release Asset Report | Directory: `.agent-state/release-assets/v0.1.14.0-RC9/`. |
| [reviews/release-assets-2026-10-01.md](reviews/release-assets-2026-10-01.md) | aide v0.1.14.0 RC6 跨平台 Release 资产记录 | 状态：修复资产脚本的相对输出路径与 Release notes 选择；RC6 tag、镜像构建、资产打包与远端发布待执行。 |
| [reviews/release-assets-2026-10-02-RC10.md](reviews/release-assets-2026-10-02-RC10.md) | aide v0.1.14.0 RC10 Release Asset Report | Directory: `.agent-state/release-assets/v0.1.14.0-RC10/`. |
| [reviews/release-assets-2026-10-02-RC11.md](reviews/release-assets-2026-10-02-RC11.md) | aide v0.1.14.0 RC11 Release Asset Report | Directory: `.agent-state/release-assets/v0.1.14.0-RC11/`. |
| [reviews/release-assets-2026-10-02-RC12.md](reviews/release-assets-2026-10-02-RC12.md) | aide 0.1.14.0 RC12 Release Asset Report | Directory: `.agent-state/release-assets/v0.1.14.0-RC12/`. |
| [reviews/release-assets-2026-10-02-RC13.md](reviews/release-assets-2026-10-02-RC13.md) | aide v0.1.14.0-RC13 资产与验收记录 | 发布包含 macOS、Windows、Ubuntu 启动脚本和 Linux ARM64 镜像的完整统一包。该 ZIP 同时支持全新安装与升级页暂存；macOS 自动解压时，可… |
| [reviews/release-assets-2026-10-02-RC14.md](reviews/release-assets-2026-10-02-RC14.md) | RC14 release asset report | The GitHub release contains the macOS, Ubuntu, and Windows ARM64 launcher ZIPs, the ful… |
| [reviews/release-assets-2026-10-03-RC15.md](reviews/release-assets-2026-10-03-RC15.md) | RC15 release assets and verification report | The asset directory's `SHA256SUMS` is authoritative. Hashes below are copied from that … |
| [reviews/release-rc7-2026-10-01.md](reviews/release-rc7-2026-10-01.md) | aide 0.1.14.0 RC7 发布记录 | 日期：2026-10-01 |
| [reviews/release-receipts-20261010.md](reviews/release-receipts-20261010.md) | 任务发布记录：操作与验收边界 | 记录某轮任务关联的发布观察，放在轨迹的“输入与输出 → 此轮详情 → 缺口与发布”。操作者选择 JSON，检查预览后确认导入。服务器持久化任务记录、时间和摘要；不访问导入 U… |
| [reviews/starmap-controls-20261008.md](reviews/starmap-controls-20261008.md) | 星图按钮视觉修整 · 2026-10-08 | 基线：efa098a。任务：starmap-controls-20261008。 |
| [reviews/starmap-drift-20261008.md](reviews/starmap-drift-20261008.md) | 星图整体缓慢漂移 · 2026-10-08 | 继承上一轮按钮精修；基线 efa098a，未提交工作树。 |
| [reviews/voice-assistant-display-name-2026-10-01.md](reviews/voice-assistant-display-name-2026-10-01.md) | 语音助理名称同步修正 | 日期：2026-10-01 |
| [reviews/windows-release-image-slot-20261022.md](reviews/windows-release-image-slot-20261022.md) | Windows offline image identity fix | The RC2 AMD64 package records `sha256:a6c4f7031025a1f0f111b0fa265dd6a889ac25643e34f8972… |

## security

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [security/config-backup.md](security/config-backup.md) | 安全：配置备份与跨版本兼容 | 配置备份（`POST /api/config/export` / `POST /api/config/import`）把 aide 的全部设置打包成一个 JSON 信封。本文… |
| [security/dpia-template.md](security/dpia-template.md) | aide 数据保护影响评估（DPIA）模板 · GDPR Art.35 | 版本：0.1.11.0-RC1 |
| [security/eu-compliance.md](security/eu-compliance.md) | aide 欧盟合规说明（GDPR / ePrivacy / OWASP / ENISA / NIST / eIDAS） | 1. **APIKey 明文落 settings.json**：未纳入 AES vault，卷被只读取证时可读（security-audit.md #1）。 |
| [security/lan-access.md](security/lan-access.md) | 局域网访问授权 | 设置入口：**数据与账户 → 账户 → 局域网访问授权**。此功能默认关闭；需要已设置账户密码。开启时验证账户密码并立即保存，锁屏时间原为 0 时自动设为 300 秒；开启期… |
| [security/password-hashing.md](security/password-hashing.md) | 安全：密码哈希与密钥派生（KDF） | 旧版（0.1.10 及以前）用裸 **SHA-256** 同时做两件事： |
| [security/privacy-policy-template.md](security/privacy-policy-template.md) | aide 隐私政策模板 | 生效日期：[2026-__-__] |
| [security/secret-vault.md](security/secret-vault.md) | 安全：统一凭证保险库（Secret Vault） | 旧版把工作空间 SSH 的登录密码与私钥明文写入 `/data/workspace-secrets.json`（权限 0600，但内容可被直接读取）。一旦 `/data` 数… |
| [security/security-audit.md](security/security-audit.md) | aide 安全审计报告 | aide 是**本地优先（local-first）**的 AI 工作台：后端以单容器运行，默认绑定 `127.0.0.1:8097`（`internal/server/ser… |
| [security/tls.md](security/tls.md) | 安全：HTTPS/TLS 入口加固 | 0.1.10 及以前，aide 主端口是**纯明文 HTTP**。令牌（access-token、Bearer 凭据）、会话内容、文件读写都在网络上裸奔。即便只绑定 `127… |
| [security/tts-local.md](security/tts-local.md) | 本地离线 TTS（sherpa-onnx） | 本地方案让「小秘」朗读完全在本机完成：文本不出内网、不依赖微软 edge-tts、不需要 GPU。 |
| [security/voice-cloning.md](security/voice-cloning.md) | 声音克隆与个性化音色（#36） | 样本上传、删除和清空按 profile 串行更新加密文件与索引，其他 profile 独立进行；请求取消后，排队的操作不会修改样本。此保护是单个 Aide 实例内的并发顺序，… |

## testing

| 文档 | 标题 | 摘要 |
| --- | --- | --- |
| [testing/large-workspace-drill.md](testing/large-workspace-drill.md) | 大工作区回归演练 | 目标是在同一个可复现语料上区分**服务启动、打开大历史、切换工作区、流式滚动**。合成测试不需要用户历史、远程设备或真实提供商。记录版本和耗时，不把测试用语料规模当产品限制。 |
| [testing/release-validation.md](testing/release-validation.md) | 日常 CI 与完整 Release 验收 | 日常提交保留快速反馈；正式发行使用显式的 **Aide Delivery**，全部必需检查和证据校验通过后才允许公开 Release。安装包、测试结果和镜像必须绑定同一源码提… |
| [testing/starlink-ab.md](testing/starlink-ab.md) | StarLink 工程任务 A/B | 两类测试分开报告：离线检索对照验证工具返回的证据、耗时和工具次数；真实 Aide 模型对照才检验路由、答案质量和 token 消耗。 |
| [testing/test-cases.md](testing/test-cases.md) | 测试用例源码目录 | 此目录由 `python3 scripts/ci/test_inventory.py --write` 生成。它描述现有用例入口，执行结果必须看本次 Release 的证据，… |
