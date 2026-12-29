# aide 架构与接口索引

> 核对日期：2026-11-28；实现基线 `be525318`。本页是模块和接口导航，任务、上下文、权限、并行、文件与原生控制原理见署名 Skye Lan 的 [Aide 技术白皮书](architecture/aide-technical-whitepaper.md)。旧截图只说明当时界面，不是当前运行验收。

[软件模块说明](architecture/modules.md)列出管理提案、文档绑定、页面助理、消息和 TTS 的依赖；[功能说明](features.md)与[演示](demo-guide.md)对应真实入口。

> 第一次浏览仓库可先看[代码目录导航](architecture/code-layout.md)，再按下方模块职责进入具体实现。

项目引用的下载脚本远程目录及 SFTP 中继实现、读写边界与部署步骤见 [远程目录中继](reference-relay.md)（Issue #644，源码功能，发行状态见任务账本）。

> **启动配置以 `.env` 为准**：`start.command` → `scripts/aide.sh` → Docker Compose，统一读取 `AIDE_PORT`（默认 8097）和 `COMPOSE_FILE`。临时验收端口不是用户启动入口。目录范围和 macOS 共享根模式见 [工作目录配置](workspace-paths.md)。

Aide 由 Go 服务、嵌入式浏览器 UI、工具运行时及按平台配置的原生桥接组成。浏览器和桌面壳共享后端，模型回答、工具执行、文件应用和实际验收分别留痕。本页描述 main 当前源码；实际安装包与验证身份以 [Releases](https://github.com/skyelan1999/aide/releases) 为准，不能把主干能力视为 v0.1.19.0-RC2 安装包已有功能。发行与运行身份见 [HANDOVER](../HANDOVER.md)，历史验收见 [验证记录](verification.md)。

超长会话、摘要压缩、项目记忆及工业使用边界见[超长对话与工业复杂任务支持说明](industrial-long-conversation-support.md)。分层项目指令、声明式权限、headless CLI、统一 Provider 事件、插件 schema 预算与工作区差异见[Agent 内核](agent-core.md)。

## 系统结构

```mermaid
flowchart TB
    Browser[浏览器：会话 / 文件 / 设置 / 轨迹] --> API[Go HTTP API：令牌与同源校验]
    API --> Runs[任务与上下文构造器]
    API --> Workspace[工作区身份 / 本地与 SSH 驱动]
    API --> Storage[会话 / 设置 / 来源 / 统计]
    Runs --> Provider[Responses / Chat Completions 适配器]
    Runs --> Tools[内置工具 / Node 插件宿主]
    Tools --> Proposals[待批准文件与命令提案]
    Proposals --> Approval[人工或辅助审批及执行前重查]
    Approval --> Workspace
    Workspace --> Mounts[/workspace · /context · /local]
    Storage --> Data[/data 持久卷]
```

Go 标准库 HTTP 单体；模型步骤在 goroutine 中执行，文本 token 通过 SSE（`GET /api/sessions/{id}/runs/{run}/events`）增量推送到浏览器，最终任务状态仍由 `GET /sessions/{id}` 持久化兜底。前端使用原生 TypeScript/CSS、无框架和 bundler，使用本地 vendor Markdown 库；`npm run build:ts` 从 TS 统一生成浏览器与宿主桥接运行 JS，`./build.command` 在本地构建前自动执行该步骤，生成 JS 由 `go:embed` 编入二进制。运行 JS 是构建产物，不再手工双写；CI 会重建并阻止生成物漂移。Node 插件宿主是可信代码执行器，不是权限沙箱。

## 模块职责

OpenAI 官方端点（`api.openai.com`）在手动和自动模型选择下均自动适配请求格式，不发送其他提供商的 `thinking` 扩展。Chat Completions 路径使用 `reasoning_effort` 和 `max_completion_tokens`；“自动”省略推理强度，“低/中/高”对应 `low/medium/high`。GPT-6.1 Sol 与 GPT-6 Astra 的界面选项为自动、低、中、高、超高（`xhigh`）、最高（`max`），不显示关闭；GPT-6 Sol/Luna 还支持关闭。`/api/config` 的模型条目通过 `reasoningEfforts` 提供档位，界面按所选模型显示，切换模型保留仍支持的档位，否则回到自动（模型默认强度）。历史直接请求关闭时，Sol/Astra 仍兜底为 `low`。显式标记不支持推理的模型不发送推理参数；其他提供商继续使用既有协议。官方 GPT-6 系列请求自动使用 Responses API（`reasoning.effort`、`max_output_tokens`），以支持推理与工具调用共存；流式输出、工具结果和用量统一映射回现有内部协议。请求设 `store:false`，工具轮次保留并重放加密推理输出；其他 Chat Completions 提供商不接收这些协议元数据。

自定义 OpenAI Chat Completions 提供商默认保留原有参数格式。明确支持 `reasoning_effort` 的端点可在模型设置中选择 OpenAI 或 Codex Bridge 格式；两者的 `auto` 均省略字段，`minimal/low/medium/high/xhigh/max/ultra` 原样传递。OpenAI 格式把 `off` 编码为 `none`；Codex Bridge 格式保留 `off`，让桥接服务查询模型能力并选择最低可用档（上游未报告能力时回退到 `low`）。两种显式格式均使用 `max_completion_tokens`。显式标记不支持推理的模型仍不发送该字段。

| 文件 | 责任 |
| --- | --- |
| `cmd/aide/main.go` | 启动与退出 |
| `internal/server/server.go` | 路由、鉴权、配置、会话存储、统计与费率、构建身份 |
| `workflow.go` | 任务状态、工具循环、提案、应用、摘要压缩 |
| `python_dependencies.go` | 工作区 Python 依赖在线安装、上传包离线安装、参数与路径校验、断网补包指引 |
| `context.go` | 上下文预览、预算拦截、请求快照 |
| `provider.go` / `provider_responses.go` / `provider_deepseek.go` | 提供商协议适配、请求、参数、usage、超时及流式输出 |
| `profiles.go` | 内置/用户 Profile、策略文件、参数校验 |
| `workspace_config.go` / `ssh_session.go` | 工作区身份、本地映射、SSH/SFTP 生命周期 |
| `files.go` / `sources.go` / `mcp_source.go` | 路径/内容策略、读写冲突、引用来源与受限 stdio / Streamable HTTP MCP 驱动 |
| `knowledge_map.go` / `knowledge_updates.go` / `knowledge_sources.go` | 多来源有界知识索引、来源身份重查、版本差量与文件／代码缓存 |
| `knowledge_code.go` / `code_analysis/` | Go／JavaScript／TypeScript（含 TSX/JSX）／Python 静态分析与调用候选；Go 可选类型服务与 TypeScript 静态解析分别说明 |
| `knowledge_documents.go` / `document_analysis/` | 文档原文提取、本地TF-IDF RAG与原文指纹回填 |
| `goal_acceptance.go` / `project_knowledge.go` / `web/project-records.ts` | 交付物、逐项用户验收与有来源的项目知识；执行完成不等于用户验收 |
| `native_capabilities.go` / `native_capability_migration.go` / `skill_library.go` | 目标、任务、执行计划、反馈、子代理与工作流的原生工具适配；本地反馈、真实独立 run、原生技能库设置及旧插件一次性迁移。原 `goal`、`todo`、`plan`、`feedback`、`subagent`、`workflow`、`environment-guide`、`skill` 不再加载或分发为插件，旧工具名只由原生执行器处理 |
| `change_impact.go` / `business_flow*.go` / `web/project-workflows.ts` | 变更影响证据、阶段流程、前置成果与依赖失效 |
| `web/starmap*.ts`（生成 `.js`） | 独立知识星图、自然尺度、代码探索和自动增量绘制；直接进入，无入场过场 |
| `command.go` | 本地/SSH 命令、NDJSON 输出、超时与取消；SSH 交互 PTY 输入透传原始按键字节 |
| `persona.go` / `settings_persona_persist` | 性格系统：多人格（activePersona）、AES-256-GCM 密文（personaCiphers）、可演化 personalities、解锁/保存/重置 |
| `config_backup.go` | 配置备份信封 `aide-config-backup`：导出/导入设置快照、来源与工作区密钥、小秘历史 |
| `voice_agent.go` | 语音小秘：send/ignore/standby 研判、VoiceHistoryEntry 记录、AES-256-GCM 历史加解密、双向朗读 |
| `generated_documents.go` / `document_proposals.go` | 配置驱动的自动系统文档、来源绑定提案和发布前重查 |
| `management.go` / `web/management.ts`（生成 `management.js`） | 四项管理权限、插件预检与引用变更人工队列 |
| `assistant_watch.go` / `assistant_agent.go` | 页面统筹的任务跟进、动作与授权代审 |
| `message_center.go` / `internal/messaging/` | 联系人、群组/通话邀请、消息与文件分块恢复 |
| `tts_catalog.go` / `tts/` | 百炼目录、合成适配与提供商边界 |
| `environment_guide.go` | 系统文档自动挂载与环境引导 |
| `plugins.go` / `plugin_host.js` / `management.go` | 插件登记、加载、schema 和 handler；在线替换见[插件协议](plugin-protocol.md#在线升级与恢复) |
| `web/settings-init.ts`（生成 `settings-init.js`） | 同步首帧外观、`aide.ui`、系统外观响应与跨标签同步 |
| `resource_usage.go` / `web/resource-monitor.ts` / `native/macos-desktop/main.swift` | 设置页按需读取容器 cgroup v2 或 macOS Mach、IOKit 汇总计数。仅在前台页面计算短期趋势，不持久化采样。 |
| `web/settings-schema.json` / `app.ts`（生成 `app.js`） | 设置导航、控件与应用交互；SSE 流式渲染（rAF 批量、live 文本/光标/工具行、会话快照去重）；排队/插话/暂停（运行时输入框旁固定显示暂停控制，发送键保留停止操作） |
| `web/themes/**` / `style.css` / `macos.css` | 颜色变量、既有样式与新版表现层 |

文件名省略前缀时均位于 `internal/server/`。不维护容易过时的文件行数/测试数量，查当前源码与本次测试输出。

## 两种路由不能混淆

- 产品模型路由：`profiles.json` + `routing-policy.json`，选择模型参数 Profile。
- 开发 Agent 路由：`AGENTS.md` → `docs/agent/WORKFLOW.md` + `router.json`，管理需求到发布的开发过程，不参与用户模型任务执行。

## 数据与权限

会话写入 `/data/sessions/` 下的 active、archived 或 assistant 桶；模型连接配置、令牌、Token 统计/费率等也在数据卷。`profiles.json` 与模型策略位于工程目录。来源登记在 `/data/config/sources.json`，秘密在数据卷；UI 外观在浏览器 `localStorage['aide.ui']`。

Compose 将工作区可写挂载 `/workspace`，参考资料只读挂载 `/context`；`/local` 映射由宿主浏览配置决定，可能包含较广的宿主目录。`os.Root` 和路径检查约束文件 API，但手动命令/Node 插件仍具有容器用户可访问的目录权限。插件 helper 当前读取 `/workspace`，不能把它等同于所有远程工作区的统一文件驱动。

任务快照记录工作区身份；旧提案、编辑器保存需要通过身份和哈希检查。文件应用为逐文件原子替换，可能部分成功。成功落盘可启动最多 32 段的连续核验续接；每段只沿已验证应用血缘继承最初用户目标、近期有界进度及原模型 Profile，新的文件提案和命令仍逐次经过审批，续接提示本身不构成授权。Python 脚本审批分别解析最初授权 run 与直接文件应用 run：入口正文及哈希只取直接应用证据；内部校验加载器只在绑定原始命令完全一致时沿用原命令沙箱策略，篡改或拼接命令仍按实际内容拦截。压缩用结构化摘要与近期历史构造后续请求，不保证删除 Runs 或缩小磁盘。

单个 PP 附件可以确定项目目标，编辑意图来自用户请求。项目只建立了方案分支且用户仍要求简报、节点或正文时，首次应用记为待续接。系统从批准的项目回执绑定工作区、来源、文件、摘要和草稿，核对本轮 `pp_open` 读到的文件摘要。远程项目写入使用刚读到的 `pp365.hash`，本地项目使用 `contentSHA256`。同一附件的上一轮答复仅作为有长度限制的参考资料。

项目续接仅保留路由和项目回读能力。用户明确要求补齐内容、原任务已经提交了同一目标的更新且当前仍有权限时，才可用 `pp_update` 为原草稿提出新的内容变更。新提案独立审批，应用后再次回读。无法核验版本或仍有内容未写且没有有效提案时，系统保留检查点并报告未完成。路由检索会标明任务权限排除的工具，不能借检索放宽权限。

工作流节点的文件绑定还在实际文件打开与审批替换阶段固定目录句柄、复核文件身份，约束随提案保存；边界与验证范围见[工作流文件绑定](architecture/workflow-file-bindings.md)。

文件管理的本地/SSH大文件操作使用持久分块传输中心；分块校验、恢复、磁盘与浏览器兼容边界见[文件传输架构](architecture/resumable-file-transfers.md)。

上下文完整计量、工具交换边界、运行中整理与流中断恢复见 [上下文恢复](architecture/context-recovery.md)。

上下文预检按模型窗口与输出预留计算预算。历史接近动态阈值时会在任务结束后压缩；自动与手动压缩都通过会话级进度状态向侧栏上下文卡报告待整理条数、摘要 map/reduce 当前批次、稳定开始时间、持续耗时、折叠保存阶段及压缩前后活动上下文估算。自动压缩将每个摘要批次同步写入当前任务 SSE 与会话进度接口；手动压缩在请求期间轮询同一状态接口。前端按会话 ID 缓存该状态，用户切换会话时只显示当前会话进度，切回仍在进行的会话可恢复动画和耗时；完成、失败、取消都作为独立终态短暂展示后清除。取消信号会在每个 map/reduce 批次边界检查；提供方请求遵循请求上下文取消，任何结果只会在完整摘要生成且快照校验通过后原子写入，因此取消不会折叠原历史。摘要提取单独关闭隐藏推理，并使用有界输入、输出预算，把生成额度留给结构化摘要；摘要条目数量和长度也受提示约束。若新请求预检仍超限，则先对旧消息生成摘要、保留近期原文并重算预算，再决定是否接受。摘要调用失败、会话在压缩期间变化或压缩后仍超限都会返回错误，不会发送超预算请求。模型 SSE 流在连续 3 分钟没有有效 JSON 数据事件时会取消请求并给出可重试错误；纯传输层注释心跳不会刷新此计时。此空闲限制与单请求 2 小时总上限、聊天任务活动预算分开。项目记忆和工作流建档使用配置的项目缓存目录；SSH 工作空间选择远端缓存时，经 SFTP 拉取与写回，并在数据卷保留工作副本。默认缓存仍是本机缓存；应用会话、凭据及文档提取缓存不会随项目缓存设置一起迁移。完整配置边界见 [SSH 与存储配置](architecture/ssh-storage.md)。

工作台对思考事件仅保留有界文本，超出 131,072 个字符时保留开头和末尾片段。思考区默认折叠；折叠时只更新一行预览，不向隐藏正文节点逐 token 累积文本，展开后才装载已保留记录。最终回答沿用增量 Markdown 扫描与稳定块渲染。超长未闭合块以纯文本显示，活动区记录起始偏移并只复制新到达的尾部；稳定区同样仅复制新闭合范围，避免逐帧复制累计前缀或活动尾部。活动区偏移改变、文本回退时重建节点以保持内容正确。该路径减少长流期间的重复 DOM/Markdown 工作，但最终回答仍须进入浏览器 DOM，不能视为无上限或跨设备性能保证。

活跃运行状态与思考面板位于本轮回答、工具记录和错误信息之后；缓存复用活动 run 时也只移动既有面板，不重建流式正文。持久化思考证据跟在对应回答之后，保留折叠预览、展开后完整正文、内部滚动跟随和手动上翻不吸回行为。审批与澄清卡独立于紧凑运行状态条，通过绝对定位悬浮在整个输入区上方，不再增加 composer 的文档流高度；卡片限高并内部滚动，原有审批接口、按钮、焦点定位和键盘顺序不变。审批出现/消失及思考展开/收起使用短促的透明度与位移动画，遵循全局及系统减少动态效果设置。辅助审核中与已放行状态复用同一悬浮槽位和卡片外观，在普通工作台浮层中置于最上方，不展示人工按钮；转人工后恢复原审批层级与操作入口。锁屏、登录和系统模态对话框仍保持浏览器 top layer，不被业务审批覆盖。

“设置 → 模型参数 → 低流量传输”提供两个默认关闭的 `networkSaver` 选项，均不降低推理强度或改写提示、工具和本机续接状态。`disableReasoning` 过滤发往界面的 `reasoning` SSE，并在会话响应副本中省略步骤思考、DeepSeek 思考、Responses 续接项和 opaque reason；持久化记录及后续模型请求仍使用原始状态。Gemini 已显式配置思考档位时仅把 `includeThoughts` 设为 false，保留原 `thinkingLevel` / `thinkingBudget`；OpenAI 兼容请求不变。`coalesceDeltas` 将既有流式合帧从 4ms / 16KiB 调整为 40ms / 64KiB，首段仍立即发送，后续仅合并相邻同类分片，正文、顺序和工具事件不变。实际节省取决于提供商、思考长度和分片数量，不承诺固定比例。


会话持久化最近一次历史压缩的统计 `lastCompaction`，随摘要一起保存折叠条数、保留条数和活动历史前后估算。只有成功写盘才更新这份记录，旧数据仍可根据 `compactedMessages` 与 `compactedAt` 展示。运行中临时整理只影响该次请求。新的主请求锚点保存发送时的配置窗口，用于解释历史用量。侧栏圆环按已记录的主请求锚点显示各环境实际占用；草稿预检只用于发送前安全检查，不替代会话实测。

上下文卡按工作区与会话隔离缓存，只在成功响应后提交缓存键。切换期间先清空旧值，过期响应不得覆盖当前会话；同键请求合并，失败后可重试。草稿预算不会复用为会话基线，清空输入后重新获取基线。

The context card scopes its cache to the workspace and session and commits cache keys only after successful responses. Switching clears stale values; late responses cannot overwrite the current session. Pending requests are deduplicated and failures can retry. Draft budgets are invalidated before returning to the session baseline.


运行中插话使用与初始输入一致的用户气泡，按保存顺序显示在该任务输出、工具记录和错误信息之后，避免长回复将插话留在任务顶部。仍在排队的输入只出现在队列条，提升为插话后才显示气泡；重复文字按独立输入保留。会话刷新指纹显式包含所有可见任务的插话内容与排队状态，不依赖 updated 或消息数量改变。用户插话仍按原始保存顺序展示，正文阶段不推断插话的精确相对位置。

Accepted in-run interjections use the same user bubble as the original prompt and appear at the tail of their run's rendered output. Queued items remain in the queue until promoted. Repeated text remains separate input. Session snapshots include interjection content and queue flags so promotion or edits trigger rendering even without timestamp/count changes. Interjections keep their saved order; response segments do not invent exact interjection timing.

Git 文件比较接口见 [Markdown 编辑与文件历史](architecture/markdown-editing-export.md#git-文件历史比较--git-file-history-comparison)。本地仓库按所选文件读取提交／暂存／磁盘版本，不修改仓库；历史窗口可切换快照与Git比较，草稿／磁盘口径明确区分；实际8097部署验收仍独立记录。

会话引用由 `web/session-quotes.ts` 负责编码和解析。引用摘录随普通任务文本使用现有草稿、队列、发送和历史持久化路径；源锚点在已授权的同一会话内用 run/阶段输出 ID，或以原文和保存时间计算的指纹来定位。引用卡片只按纯文本渲染，不通过 Markdown 执行或读取其他来源。

## 多来源知识与独立产品主页

知识星图、原文检索、本地TF-IDF RAG及编号查看共用有界只读来源适配层；本地／Skill、SSH工作区、自动系统文档、独立SFTP、HTTP／HTTPS、FTP／FTPS、SMB按来源分区，MCP只索引已发现的工具说明。节点、检索结果和回填保留来源编号、名称、类型及当前身份；改配、停用和移除后拒绝旧引用。远端来源约30秒缓存、最多3个并发扫描，默认800文件／200目录预算按启用区域分配；截断、不可用及未核实状态与真实节点数量分开。HTTP／SMB单资源，不递归爬取；格式、读取、查看和插件的详细边界见[知识星图架构](architecture/knowledge-map.md)。

`site/` 是独立产品主页，仅静态 HTML/CSS/JavaScript 与本地素材，不读取会话、调用模型或接入应用 API；不经 Go `embed` 的工作台路由提供。`.github/workflows/pages.yml` 仅手动发布 `site/`，提交或推送不触发部署。主页预览、来源素材及发布操作见[主页说明](website.md)。

## API 索引

除静态资源、`/healthz` 外，`/api/` 路由需要 Bearer token；以 `server.go: Handler` 为完整注册表。

| 方法 | 路由 | 用途 |
| --- | --- | --- |
| GET | `/api/knowledge-map`、`/api/knowledge-map/updates` | 知识／代码快照、稳定编号与版本差量同步；详见[知识星图](architecture/knowledge-map.md) |
| POST | `/api/knowledge-map/assist` | 带编号和片段证据的知识／代码／RAG辅助理解 |
| POST | `/api/knowledge-map/documents/search`、`/api/knowledge-map/documents/reference` | 原文或RAG检索、回填前重查文件指纹与定位 |
| GET / PUT | `/api/knowledge-map/embedding-policy` | 工作区向量检索配置；密钥保存在保险库，默认关闭；配置版本冲突返回409 |
| GET | `/api/config` | 脱敏配置、version/revision/buildCommit |
| PUT | `/api/settings` | 模型连接与模型列表 |
| GET | `/api/models`、`/api/balance` | 提供商代理；支持程度依赖上游 |
| GET / PUT | `/api/profiles` | Profile 与当前策略 |
| GET / PUT | `/api/workspace-config` | 工作目录、文档、缓存、远程连接 |
| GET / POST | `/api/capabilities`、`/api/capabilities/check` | 能力元数据与显式范围检查，见[能力仪表](architecture/capability-dashboard.md) |
| GET | `/api/approval-policy/rules` | 审批授权清单、精确身份与有效期 |
| PUT / DELETE | `/api/approval-policy/rules/{rule}` | revision 校验下更新有效期或单条撤销 |
| GET / PUT | `/api/sources` | 引用来源注册表 |
| PUT | `/api/sources/ai-visibility` | 按工作区保存来源 AI 可见性；保留手动浏览，不替代操作系统权限 |
| POST | `/api/sources/{id}/test` | 初始化 stdio MCP 并发现工具（仅保存安全摘要） |
| GET | `/api/files`、`/api/file` | 目录/文本读取 |
| GET | `/api/file/git-history` | 本地文件 Git 探测／最近提交／HEAD、提交、暂存区和磁盘的只读比较；参见[文件历史](architecture/markdown-editing-export.md#git-文件历史比较--git-file-history-comparison) |
| GET | `/api/workspace/diff` | 工作区相对 HEAD、默认分支或会话起点的只读差异；见[Agent 内核](agent-core.md#工作区差异比较) |
| PUT | `/api/file` | 保存；包含路径、正文、哈希和工作区身份 |
| GET / POST | `/api/sessions` | 会话列表/创建 |
| GET | `/api/sessions/{id}` | 会话、消息与任务 |
| POST | `/api/sessions/{id}/runs` | 启动对话或工作流 |
| POST | `/api/sessions/{id}/runs/{run}/cancel`、`/apply` | 取消/应用 |
| GET | `/api/sessions/{id}/runs/{run}/requests` | 请求快照 |
| GET | `/api/sessions/{id}/runs/{run}/events` | SSE 实时事件（step/delta/tool/status/done）；EventSource 经 `?access_token=` 鉴权 |
| POST | `/api/context-preview` | 与运行请求共用构造器的预算预览 |
| GET | `/api/search` | 会话全文搜索 |
| POST | `/api/sessions/{id}/compact` | 手动摘要压缩 |
| GET | `/api/token-stats` | 用量与费用汇总；逐调用缓存命中/未命中、币种与价格快照；`costByCurrency` 分币种汇总，兼容字段 `cost` 只计 CNY |
| GET / PUT | `/api/token-pricing` | 官方 DeepSeek/OpenAI 费率预览；可编辑自定义费率与 CNY/USD 币种 |
| GET / POST | `/api/plugins` | 插件列表/上传 |
| PUT / DELETE | `/api/plugins/{id}` | 启停/删除 |
| GET | `/api/plugin-surface` | 插件能力清单 |
| POST | `/api/command` | 命令执行，NDJSON 输出 |
| POST | `/api/config/export`、`/api/config/import` | 配置备份导出/导入（信封 `aide-config-backup`，可选含密钥/语音历史） |
| POST | `/api/sessions/{id}/runs/{run}/retry`、`/answer`、`/queue/{index}` | 重试/回答澄清问题/排队项改删升级 |
| GET / POST | `/api/file/raw`、`/api/file/download`、`/api/file/archive`、`/api/file/extract`、`/api/file/rename` | 原始文件查看、文件/目录下载与 ZIP 导出、创建 ZIP/TAR/TAR.GZ/TAR.BZ2/TAR.XZ、解压受支持归档到同级新目录、重命名；归档创建拒绝覆盖同名文件，解压限 1,000 条与 64 MiB 并拒绝危险路径、链接和特殊文件；download/raw 允许 `access_token` 供浏览器资源请求使用 |
| PATCH / DELETE | `/api/sessions/{id}`、`/api/sessions/archived/all` | 改 pinned/archived/删除/清空归档 |
| POST | `/api/persona/*`（unlock/save/reset/GET）、`/api/personas/*`（GET/active）、`/api/personality/*`（GET/PUT/reset/evolve） | 性格加解密、多人格切换、性格演化 |
| POST | `/api/voice-filter`、`/api/voice-narrate` | 小秘研判 send/ignore/standby、双向朗读 |
| GET/DELETE/POST | `/api/voice-history`（list/clear/enable/unlock/lock/change-password/disable） | 小秘工作历史与加锁 |
| POST | `/api/account/verify-password` | 账户密码校验（Argon2id，兼容旧密码摘要；可提交锁屏解锁） |

这里是导航索引，不代替每个 handler 中的完整请求结构、验证与错误码。完整注册表以 `server.go` mux 注册为准。

会话窗口 `GET /api/sessions/{id}?limit=N&snapshotMode=metadata` 仅省略运行请求快照中的 `messages`、`tools` 和 `body`，同时移除会在序列化时重新展开正文的压缩块，保留时间线需要的时间、结果与哈希元数据；响应只修改副本，不改持久化会话。省略 `snapshotMode` 时保持完整快照兼容行为，专用请求证据接口仍用于读取完整 Provider 请求。前端会复用同一会话、相同历史窗口的进行中的 GET，避免事件刷新与轮询重复传输和解析大型 JSON。

同会话轮询使用 `view=sync` 获取同步清单，响应携带 `syncRevision`、逐 run 的 `runRevisions` 和小秘消息的 `messageRevisions`，不携带 run 或消息正文。revision 使用 SHA-256 覆盖可见状态、审批、文件、用量以及正文、推理、输出分段、工具参数和结果等内容，不能依赖不完整的更新时间戳。无变化时前端保留原会话对象；只有 run revision 变化时才以 `runIds=id1,id2` 读取这些 run 并按当前顺序合并，元数据单独变化不读取 run 正文。run 顺序、小秘消息、清单与增量之间的竞态或缺失数据会回退完整窗口；首次打开、跨会话导航及旧客户端仍使用原完整响应。该机制减少网络传输和浏览器解析，但服务端仍需读取并摘要当前窗口内容，不等同于存储层增量查询。

`getSession` 在全局会话锁内构造一致响应并完成 JSON marshal，解锁后再执行网络写出，避免慢客户端发送期间阻塞其他会话请求；marshal 并未移出锁外。前端优先使用服务端 `syncRevision` 跳过浏览器全量指纹，已完成 run 直接使用对应 revision 和本地视图状态计算渲染签名，活动 chat 保留 SSE live 渲染边界。普通时间线按现有 DOM 游标复用 revision 未变的 run 节点，仅插入新节点、移动必要节点并删除失效节点，不再整体 `replaceChildren()`；历史向前加载、滚动锚点、展开详情、审批和小秘独立时间线保持原路径。

普通会话列表项的鼠标悬停意图延迟 200ms 后预取同一元数据窗口，移开且尚未触发时取消；小秘密码门入口不参与悬停预取。成功响应进入一次性导航缓存，点击后立即可用于首屏，同时在 250ms 后发起后台对账，普通轮询与非预加载读取仍强制访问服务端。缓存 TTL 为 12 秒，最多 3 项，按对象字段估算的总量上限为 48 MiB，采用 LRU 回收且不保留单项超限响应；估算过程不调用 `JSON.stringify`，避免为大会话临时再分配一份完整字符串。任何 `sessions-changed` 事件都会使缓存及跨越失效点的进行中预取结果失效，页面隐藏或 `pagehide` 会取消待触发悬停、清空会话预取缓存和既有 2 MiB 稳定 Markdown 缓存。该缓存不是持久化副本，也不保证预取必然命中。

普通会话时间线由 `session-summary-rail.ts`（生成 `.js`）提供逐轮摘要导航。模块仅根据当前窗口中的 `run.prompt` 和最新 `outputSegments` / `step.content` 在浏览器本地截取纯文本，不调用模型、新增 API 或保存持久化摘要；没有文字回答时显示工具调用次数或空输出状态。左侧横条在轨道内居中并按各轮在时间线中的位置排列，当前轮次颜色最深，其余标记按与当前轮次的距离渐变变浅，悬停或聚焦时临时加深。悬停或键盘聚焦显示标题、摘要、时间和状态，点击后关闭自动回底、直接定位到对应 run 并短暂高亮。导航最多保留 80 个均匀采样的标记，标题最多 72 字符、摘要最多 360 字符，正文只进入文本节点；`ResizeObserver` 跟随时间线尺寸更新，页面隐藏或 `pagehide` 释放模块状态，窄屏不显示横条。小秘不启用该导航。

普通会话的计划状态由 `session-plan-rail.ts`（生成 `.js`）在时间线右侧提供逐任务导航。贴右边的浅色弧形轨道读取显式任务和带 `runId` 且没有 `parentId` 的普通运行根步骤。默认显示最后一轮运行关联的全部步骤，包含已完成的步骤。新一轮还没有计划时只保留历史入口。没有运行关联的手动任务列表沿用按进度折叠的方式。点击轨道顶部的三个点切换历史，悬停提示和无障碍名称包含历史数量。同轮刷新保持展开状态，新一轮或切换会话自动收起。待执行为空心圆，当前执行步骤轻微呼吸，完成与失败用粗线勾叉标识，受阻或待验收显示叹号。状态变化时短暂过渡，遵从减少动态效果设置。悬停或键盘聚焦显示任务标题、详情、时间和状态，点击圆点打开原“任务与规划”面板并定位对应任务。面板按运行分组显示有序执行步骤，运行标题从显式标题或提示词首个非空行提取、清理 Markdown 并限制为 72 个 Unicode 字符；完整提示词不会被当作大标题渲染。轨道可独立滚动，窄屏不显示，小秘不启用。

输入框上方的无边框操作行显示运行状态、“停止本轮”和“更多操作”，暂停入口在“更多操作”中。可继续时，发送键原位切换为播放键。输入区不插入当前步骤卡片。任务完整步骤在“轨迹 → 任务与规划”面板查看。两侧可调整宽度的侧栏分隔标记在静止时保持细微可见，悬停、键盘聚焦和拖动时突出显示。

当前会话有其他可恢复的草稿时，输入栏在排队键旁显示草稿数量。展开后可查看每条草稿的内容摘要、保存时间和附件数。长列表在浮层内滚动，按 Esc 或点击外部可收起。恢复前先保存当前输入，随后还原选中草稿的文字、附件和光标位置，不自动发送。忽略只移除所选草稿。

“运行轨迹”的活动时间分布保留输入、模型、工具三条分类线，并从既有 `approvalReviews` 投影第四条“审批”分类线，不新增审批事件或改变审批决定。审批标记按已记录时间排列，无时间的历史记录明确标为未记录；点击标记会展开所属轮次及对应审批详情并滚动到可见位置。插件任务图不再作为会话正文中的独立卡片，改在“任务与规划”的对应轮次详情上方展示，原依赖、节点状态、证据和人工核查边界不变。

## 任务、工具与执行环境

任务由 `workflow.go` 驱动模型/工具往返。文件读取在允许范围内执行；文件修改形成提案，命令按沙箱和审批规则执行。已有文件可通过附件或任务内完整读取形成一致基线，不能把只读节选当作完整版本。 Debian 的 `dpkg-query` 查询无匹配时，失败反馈说明包数据库中未找到对应记录，并引导核对实际路径和安装来源。查询的权限错误和命令缺失沿用各自的诊断。

本地工作区的 `install_python_dependencies` 默认创建或复用 `.cache/aide/venv`，任务子目录可通过 `venvDir` 使用其下同名环境。在线 `packages` 或离线 `localPaths` 都安装进该 venv，后续普通 `python3`/`python` 由服务端注入 `PATH`、`VIRTUAL_ENV` 并清空旧 `PYTHONPATH`，不改系统 Python 或镜像。`pythonVersion=3.x` 优先使用已有解释器或 uv；缺失时通过临时 venv 在工作区 `.cache/aide/uv-bootstrap` 引导 uv，独立解释器与缓存分别位于 `.cache/aide/python-runtimes`、`.cache/aide/uv-cache`。已有环境复用且核对版本，不静默删除；`pythonRuntime=pinned` 继续使用独立隔离解释器，不进入普通 venv。旧 `targetDir` 保留 `pip --target + PYTHONPATH` 兼容行为，与 `venvDir` 互斥。

在线包规格和本地路径分别校验，两种输入互斥；本地包必须为工作区内普通文件，拒绝路径逃逸、符号链接、目录和空包，单次数量与体积有上限。聊天上传产生的 `chat-<UUID>-` 文件名前缀不会交给 pip：工具在 `.cache/aide/python-install` 下创建随机临时目录，以硬链接恢复原始包名，安装结束后删除暂存链接并保留上传原件。安装命令仍走 `run_shell` 的沙箱、逐次审批和辅助审核；只有该工具生成的在线安装命令通过内部 context 获得网络例外，普通 Shell 的 `NetworkAccess` 不变，离线命令强制 `--no-index` 且不引导下载解释器。专用安装超时为 60–3600 秒，默认 900 秒，不影响普通 Shell 上限。安装成功后才保存 `PythonVenvDir` 或旧 `PythonDependencyDir`，模型须立即做实际 import、版本或最小运行验证。网络、DNS、代理和软件源错误保留原始输出，先检查恢复情况，再考虑通过聊天附件补传适配当前 Python/平台的安装包及传递依赖并用 `localPaths` 重试。当前不支持 SSH 工作区；运行环境没有 pip 时明确失败，不把上传包当作 pip 本身的替代。文件提案批准后的自动续接同样保留 `install_python_dependencies`，继承上一任务的 `PythonVenvDir`/`PythonDependencyDir`，并继续受原任务工具白名单约束，避免首轮可安装、续接轮次反而丢失依赖自救入口或重复安装。普通 Shell 的动态执行检查仍拦截真正的 `eval`/`exec`，但 `math-eval-grader` 这类由连字符连接的普通路径不再误判为关键字。Docker Desktop `fakeowner` 挂载已实测会错误拒绝工作区文件读取、写入和二进制执行，仅移除 Landlock 的 `EXECUTE` 处理位经真实部署验证仍不足。该文件系统上的受限子进程因此跳过 Landlock，保留服务端路径检查、命令审批、`NO_NEW_PRIVS` 和可选 seccomp 网络隔离，并明确报告 `AIDE_SANDBOX=degraded-fakeowner`、`AIDE_FILESYSTEM_SANDBOX=disabled` 和 `filesystemEnforced=false`；普通文件系统继续使用完整 Landlock，报告 `AIDE_FILESYSTEM_SANDBOX=enforced`。

普通新聊天按需使用异步执行环境：X 包含主环境和最多 X−1 个私有运行态。工作者可在私有源码目录执行工具、插件和测试；主环境继续有用工作，用 `environment_collect_ready` 收集先完成者，冲突和版本检查后登记普通待审批候选。1X 不建立子运行态；SSH 等不适合私有快照的场景保留主路径。[执行环境设计](designs/execution-environments-20261101.md)说明批量入队、依赖、流式收尾、幂等收集和共享资源租约。

旧 `ParallelProgress` 分析检查点仍有无工具工作者和每用户范围三轮规划预算；这是[兼容分析路径](architecture/adaptive-parallel.md)，不是新环境调度的统一限制。子环境完成、候选已登记、文件已应用与集成已验证是四种状态。

任务保存停止/暂停意图、检查点与工具结果。用户插话、排队、审批等待和显式恢复不应互相替代；暂停收尾会把已接收但尚未进入普通轮次的插话按到达顺序固化到检查点，恢复后的真实模型请求必须包含它，不能只保留界面展示记录。中断后不自动重放结果不明的外部动作。轨迹记录输入、模型请求、工具和审批，用实际事件表达顺序，不从墙钟跨度推算执行时间。

## 上下文、文件与应用

`context.go` 共用于预览与运行请求构造；每个模型请求有自己的窗口和输出预留，累计 Token 不是一次上下文。摘要降低活动历史，不能保证磁盘历史缩小或细节无损。大 Markdown 共享 16 KiB 内联预算；超出后使用来源、路径、长度、SHA-256 与有限节选，由 `read_file` 分段获取正文。详见[上下文恢复](architecture/context-recovery.md)及[大附件机制与验收](reviews/2026-11-09-large-markdown-attachments.md)。

`write_file`、编辑器和插件文档绑定的版本通道区分当前内容与目标身份。单文件替换不代表整个多文件/命令/远端任务的事务；部分成功应按实际回执与读回核对。[工作流文件绑定](architecture/workflow-file-bindings.md) · [文件处理插件](architecture/plugin-file-handlers.md)。

## 审批、浏览器与电脑控制

辅助审批覆盖符合条件的文件、命令、网页与电脑单次操作；审核结果计入用量并留痕。对于单条受限 Python 调用，入口正文既可来自已核验落盘的文件提案，也可来自当前任务 `read_file` 形成的服务端完整读取哈希；会话级和全局辅助审批使用同一证据规则。后一种情况会重新读回当前文件并逐字节比对，仍由原摘要校验加载器执行同一版本。文件变化、路径或工作区身份漂移均退回人工，导入依赖和命令副作用继续独立审查。辅助审批不扩充持久应用/站点授权，不替代工作区权限和操作系统授权；执行前还要检查目标、版本、取消及环境状态。管理插件/引用等独立管理队列继续按各自规则确认。会话中的辅助审批以自然语言呈现审核状态、结论和需要用户决定的动作；默认显示最近三条结论，完整命令、用途、来源、授权规则及更早记录均保留在可展开的审计详情中，展示精简不改变审批决策或执行边界。人工与辅助卡片默认仅保留操作目的、目标和必要动作；缺少模型目的说明时不再显示占位提示，较长的风险与执行说明默认折叠，完整命令和审计记录仍可展开。

续接任务可能携带与当前会话审批模式不一致的旧 `AutoReview` 标记。进入待审状态以及命令、界面操作、文件提案的辅助审核入口时，以会话模式同步该标记，保证“辅助通过/全部通过”在审核返回 approve 后进入原有放行路径；界面状态同步为审核中。该同步只修正模式传递，不跳过密码授权、高风险人工确认、审批代次、目标内容核验或审计持久化。

电脑控制内置于设置，支持应用定向检查、窗口截图、视觉定位、点击、拖拽、滚动和组合键。图像定位引用绑定任务、目标和窗口，当前有效期两分钟。平台支持时可后台操作；共享实体输入仍有前台与资源调度约束，虚拟焦点不是独立桌面。[控制架构与平台边界](plugins/computer-browser-control.md)。

## 界面、原生壳与语音

Go 嵌入前端；浏览器与原生壳共享会话和任务。设置支持现代、专业、舒适与经典配色、明暗主题、背景及快捷键绑定。背景偏好为 `off | studio | modern | eye-comfort | local`，动态效果跟随系统减少动态效果，背景遮罩强度为独立偏好。旧 `aurora`（流光）背景已移除，已保存的该偏好升级后回退为 `off`。护眼背景支持可选的本地远眺休息提醒。[外观说明](builtin-background.md)。

macOS 的 `modifier_gesture.swift`、`app_capture.swift` 实现可选双修饰键捕获前台窗口。PNG 和应用上下文经一次性票据绑定草稿，不自动发送。它依赖原生系统权限，浏览器页面不提供同等全局监听。

朗读、转写、双向语音通话、助理意图与消息邀请是不同流程。提供商连接、设备权限、播放与打断各有状态，设置可选不等于实际声音已经验证。[语音架构](architecture/assistant-openai-speech.md) · [消息架构](architecture/decentralized-messages.md)。

## 专题导航

| 主题 | 说明 |
| --- | --- |
| 技术全貌 | [技术白皮书](architecture/aide-technical-whitepaper.md)、[模块索引](architecture/modules.md)、[代码目录](architecture/code-layout.md) |
| 执行与恢复 | [执行策略](architecture/execution-policy.md)、[上下文恢复](architecture/context-recovery.md)、[任务成果核验](architecture/task-artifact-delivery.md) |
| 文件与数据 | [数据布局](architecture/data-layout.md)、[分块传输](architecture/resumable-file-transfers.md)、[Markdown 编辑导出](architecture/markdown-editing-export.md)、[SSH 存储](architecture/ssh-storage.md) |
| 插件与工具 | [协议](plugin-protocol.md)、[市场](architecture/plugin-market.md)、[文件查看与编辑](architecture/plugin-file-handlers.md)、[能力仪表](architecture/capability-dashboard.md) |
| 知识 | [多来源、静态代码与文档检索](architecture/knowledge-map.md) |
| 定时与统筹 | [提醒定时执行](architecture/reminder-schedules.md) |
| 运行与交付 | [启动器契约](architecture/launcher-contract.md)、[诊断](architecture/diagnostics.md)、[更新](architecture/software-updates.md)、[Release 验收](testing/release-validation.md) |

## 维护与历史

本次删除了本索引中重复的旧 UI 微调说明、旧运行实例故障播报、相互冲突的并行时间限制及“源码候选未部署”等过期当前状态。对应按日期的 [reviews](reviews/) 和 [tasks](tasks/) 保留原始结论；它们不因本次整理升级为新的测试通过记录。

本次是文档核对，不重建或另起服务；当前实例、真实模型、远端/跨平台与发布验收分别记录。详细清单见[文档维护报告](reviews/2026-11-11-aide-docs.md)。

### MapCanvas public map workbench

MapCanvas imports YAML + PGM/PNG through visible source APIs and binds only the original raster to the versioned document channel. Its specific workbench method and source-argument exception are restricted to the canonical mapcanvas ID/tool names; read-only sources may be edited/exported but not overwritten. The trusted host Save action retains scope/version/permission/atomic replacement checks. Marketplace clients require map-image-document-v1, separating the new source host from older RC3 binaries. Current public plugin is 0.2.1; its AI preview/edit and gray-pixel checks are recorded in `docs/tasks/mapcanvas-ai-tools-20261111.json` and `docs/tasks/mapcanvas-gray-ui-20261111.json`. Preview returns PNG evidence: visual judgment requires image-input support from the selected model/provider; metadata alone is not visual acceptance. Use the current controls “导入地图”, “灰色画笔”, “平移”, and “保存原图”; final writes still require the host Save receipt. See [historical 0.1.0 acceptance](reviews/2026-11-11-mapcanvas.md) and the [current plugin guide](https://github.com/skyelan1999/aide-pkg-MapCanvas/blob/main/README.md).


[0.1.19 架构变更与边界](release-guide-0.1.19.md)。


目标/验收与项目知识源码增补（2026-11-13）：[接口与存储说明](project-goals-knowledge.md)。`goal_acceptance.go` 扩展 `PlanItem`，以持久执行/文件/工具快照约束复核；`project_knowledge.go` 扩展 `memoryTokenStore`，复用项目缓存和上下文链路。执行状态、签收状态、模型提议与用户确认分别保存。

变更影响与业务阶段：`change_impact.go` 将现有星图文件/符号关系归并成有界候选并扩展 Session JSON；`business_flow.go` 将可复用场景展开为 PlanItem/GoalContract，绑定插件身份和已验收 FlowInput，沿用原执行、审批和恢复。接口与限额见[说明](project-impact-workflows.md)。
