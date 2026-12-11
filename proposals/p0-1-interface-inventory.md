# P0-1 接口调用面清单（internal/server 单包 → 窄接口）

- 性质：**只读实测 + 接口草案**。本文不含代码改动；未跑 `go build` / `go test`（调研机无 Go 工具链），所有"体积/收益"均为访问点与文件级统计，不含运行时指标。
- 基线：`aide` 分支 `main`，HEAD `6919e4cf`；`internal/server` 429 个非测试 `.go` 文件、1301 个 `func (a *App)` 方法（另有 465 个测试文件、8 个测试内 `*App` 方法）。
- 上游：`proposals/lean-core-package-split-plan-20261210.md`（该文第三节给出 5 个接口的假设形态，本文用实测数据校正它）。

---

## 零、怎么量出来的

`*App` 是唯一的功能载体：1301 个方法直接读写 App 的未导出字段。要判断"哪些方法属于同一个接口"，先量出每个方法对目标字段/门面方法的访问点。

- **扫描**：单遍词法器逐字符剔除行注释、块注释、解释型字符串、raw string、rune，保留行号；再按 `^func\s+\(\s*\w+\s+\*App\s*\)` 定位方法体并用**大括号配对**切分，统计方法体内 `a.<sel>` 单层选择器。落在 `internal/server` 429 个非测试文件上。
- **口径**：`a.x.y` 记为 `x`（字段/门面方法名）；不计经参数、局部变量、结构体内的间接访问；不计测试文件。
- **结果**：**9227** 个访问点，覆盖 **1270** 个方法（1301 个方法中 31 个没有任何 `a.` 访问）、**296** 个文件、**1409** 个不同选择器。
- **已知修正**：第一版扫描器先剥行注释再剥字符串，含 `//` 的 URL/正则字符串会把该行后半段抹掉并导致大括号漂移，少计 383 个访问点（8844 → 9227，`approvalGrace`、`approvalSessionLocked` 等被低估）。本文全部数字基于修正版；修正前后的小差异不影响任何定性结论。
- 计数三件套：**调用点**（`a.sel` 出现次数）、**触达方法**（去重 `file+func`）、**涉及文件**（去重 `file`）。复现命令见第七节。

---

## 一、结论（先看这七条）

1. **五个候选切面加起来只占 20.5%**（109 个成员 / 1887 访问点 / 529 方法 / 205 文件）。剩下 79.5% 主要压在 `a.mu`（1856 点，20.1%）、`a.settings`（467）、`a.dataPath`（184）、`a.pluginRegistry`（123）上。**抽完五个接口不会让 `internal/server` 变薄**，它买到的是"feature 包不再依赖 `*server.App`"这条边界，P0-1 的价值必须按"可拆包"而不是"减行数"来验收。
2. **没有一层现成的补全抽象**：计划文档假设的 `Provider.Complete/Stream/Capability` 在 App 上**不存在**——补全已是包级函数 `complete` / `completeStream`（`provider_complete.go:20/25/215/219`），不持有 `*App`。App 侧真实调用面是**凭证 + 选路**，且 `vault` 有 66.5%（151/227）的用途与模型无关。**Provider 不能按原计划抽。**
3. **`*Locked` 语义是抽接口的第一硬约束**：1301 个方法里 210 个（16.1%）以 `Locked` 结尾、隐含"调用方已持 `a.mu`"，`sync.Mutex` 不可重入且存在 Locked→Locked 链式调用。任何跨包接口都必须是"实现侧自持锁 + 内部 locked 路径"两层，否则二次加锁即死锁。
4. **每个切面都卡在一个未导出类型/字段上**：Session 卡 `Session.historyDeferred`（1 个布尔，9 处外部读、3 处写）、Events 卡 `streamEvent`（36 字段，`workflow.go:2733`）、Approval 卡 `Decision`/`ApprovalRequest`（**代码里根本不存在**，需新建）、Workspace 卡 SSH 后端不返回 `*os.Root`、Provider 卡 `TokenUsage` 的 4 个未导出运行时字段。**"抽接口"= 同时交付 1–3 个导出值类型，不是只写 `type X interface`。**
5. **先抽的三个接口**（理由见第五节）：`WorkspaceFS`（504 点 / 192 方法 / 101 文件）→ `Events`（182 点 / 77 方法 / 45 文件，锁内仅 4.0%）→ `SessionStore`（364 点 / 170 方法 / 84 文件）。
6. **本轮不抽的两个**：`ApprovalGate`（审批正确性是硬约束，19.2% 调用点在持锁路径内，`Decision`/`ApprovalRequest` 不存在，grant 消费需原子性——先抽会把最高风险提前）；`Provider`（假设不成立，应先拆出独立的 Secrets/Routing 切面，且不与补全绑定）。
7. **锁序是既成事实，不是设计选择**：`workspaceConfigMu` 外层 → `mu` 内层（`change_impact.go:329-330`、`workspace_trust.go:135-136`）；`a.mu` → `liveTaskMu`（`workflow_stream.go:96-98`）；发布路径只取 `eventMu` 且不回采 `a.mu`。接口实现必须沿这三条顺序，迁包时不得引入反向嵌套。

---

## 二、总量分布

| 切面 | 核心成员数 | 调用点 | 触达方法 | 涉及文件 | 占 9227 | 在 `*Locked` 方法内 | 同方法也碰 `a.mu` | 仅触达本切面的方法 |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| SessionStore | 14 | 364 | 170 | 84 | 3.94% | 15.7% | 79.4% | 67 |
| Workspace（FS+身份） | 32 | 906 | 325 | 158 | 9.82% | 14.8% | 66.2% | 214 |
| ├ 纯 FS/配置层 | — | 504 | 192 | 101 | 5.46% | — | — | — |
| └ 身份层 `wsID`/`wsRevision` | — | 402 | 212 | 120 | 4.36% | — | — | — |
| Events | 10 | 182 | 77 | 45 | 1.97% | 4.0% | 72.3% | 21 |
| ApprovalGate | 17（扩展 37） | 110（153） | 60（75） | 28（35） | 1.19%（1.66%） | 19.2% | 74.7% | 18 |
| Provider（凭证+选路） | 8（扩展 29） | 282（360） | 69（90） | 30（40） | 3.06%（3.90%） | 24.0% | 54.6% | 49 |
| **五切面并集** | **109** | **1887** | **529** | **205** | **20.5%** | — | — | — |

（锁列由"该切面调用点是否落在 `*Locked` 方法内 / 同方法是否另有 `a.mu` 访问"统计，反映迁包后的死锁面，不反映当前正确性；锁列与"仅触达本切面"按统一成员清单计算，与左侧各切面自报的调用点在成员取舍上略有出入。Workspace 拆两层后的锁指标未细分。并集为五份切面报告中出现过的成员名去重（109 个），不是各核心集相加。）

未归类的最大宗（合计 7340 点 / 79.5%）：

| 选择器 | 点数 | 性质 |
| --- | ---: | --- |
| `mu` | 1856 | 全局互斥锁：会话表、配置、审批、插件、执行的唯一锁 |
| `settings` | 467 | 巨型聚合 `Settings`（`server.go:83`），含模型、沙箱、语音、界面、审批记忆 |
| `dataPath` | 184 | 应用数据卷根（会话/设置/vault/缓存/证书），不随工作区切换 |
| `pluginRegistry` / `pluginsPath` | 123 / 67 | 插件域 |
| `filesMu` | 99 | 文件读写串行化 |
| `webAuthn` | 88 | 本机认证 |
| `loadLockStateLocked` / `readLockState` | 72 / 23 | 应用锁 |
| `lan` / `localMCP` / `daemons` | 64 / 60 / 36 | 局域网、本地 MCP、常驻守护 |

**读法**：`mu` + `settings` + `dataPath` 三项 2507 点（27.2%）不属于任何业务域，是"App 作为进程容器"的底座。拆包真正要先决定的是这三样怎么留在 `server`，而不是把它们塞进接口。

---

## 三、逐切面调用面

### 3.1 SessionStore（会话与运行存储）

实现内聚在 `lazy_sessions.go`（377 行）+ `save`（`server.go:901`）+ 路径助手（`paths.go:227/244`），但消费面横跨 84 个文件。

| 成员 | 类 | 调用点 | 方法 | 文件 | 示例 file:line |
| --- | --- | ---: | ---: | ---: | --- |
| `sessions` | 字段 `map[string]*Session` | 79 | 56 | 38 | `assistant_components.go:57`；`assistant_followup.go:61` |
| `save` | 门面（原子落盘 + catalogue） | 134 | 87 | 52 | `approval_policy.go:175`；`:314` |
| `sessionLocked` | Locked（同步惰性加载） | 98 | 91 | 51 | `approval_policy.go:302`；`assistant_agent.go:501` |
| `sessionBodiesLocked` | Locked（全量 hydration 视图） | 7 | 7 | 7 | `assistant_retrieval.go:73`；`cross_session_tools.go:84` |
| `pendingSessionBodiesLocked` | Locked（待运行任务视图） | 3 | 3 | 3 | `approval_policy.go:147`；`assistant_delegation.go:26` |
| `lazySessions` | 字段 `map[string]*lazySessionRecord` | 8 | 6 | 4 | `conversation_insights.go:268`；`factory_reset.go:240` |
| `ensureSessionHistory` | 门面（锁外 I/O + ctx） | 3 | 2 | 2 | `assistant_agent.go:357`；`lazy_sessions.go:358` |
| `readHistoryFile` | 内部（I/O seam 包装） | 2 | 2 | 1 | `lazy_sessions.go:241`；`:286` |
| `sessionHistoryReader` | 字段（测试 seam） | 2 | 1 | 1 | `lazy_sessions.go:226`；`:227` |
| `assignSessionNumber` | Locked（`#N` 编号 + 计数器持久化） | 11 | 11 | 10 | `assistant_history.go:543`；`history.go:192` |
| `resolveSessionRef` | Locked（`#N`/ID 解析并 hydration） | 10 | 10 | 8 | `assistant_agent.go:504`；`assistant_components.go:165` |
| `resolveSessionRefMetadata` | Locked（只解析不 hydration） | 2 | 2 | 2 | `assistant_agent.go:350`；`cross_session_tools.go:42` |
| `removeSessionFiles` | 门面（三桶删除 + catalogue 清理） | 2 | 2 | 1 | `server.go:1703`；`:1732` |
| `forgetLiveSessionLocked` | Locked（实时桥接回调，邻域） | 3 | 3 | 2 | `factory_reset.go:237`；`server.go:1690` |
| `startupSessions` | 字段（启动解码缓存） | 3 | 1 | 1 | `integrity_upgrade.go:159`；`:166` |
| `lazySessionMode` | 字段（catalogue 模式） | 1 | 1 | 1 | `integrity_upgrade.go:187` |

**跨包不可见项**
- `sessions` / `lazySessions` / `sessionHistoryReader` / `startupSessions` / `lazySessionMode` 全部未导出（声明在 `server_session_view.go:102/234/235/236/237`），且统一由未导出的 `a.mu`（`:84`）保护。
- **`Session.historyDeferred bool`**（`server_settings.go:303`）是 `Session` 唯一的未导出字段，语义是"catalogue-only，禁止把部分对象落盘"：`save` 见到即拒绝（`server.go:908-910`），catalogue 记录跳过（`lazy_sessions.go:137`）。**跨包后即便拿到 `*Session` 也读不到它**，而现有 9 处在业务层读（`assistant_followup.go:65`、`tool_calls.go:78`、`server.go:1018/1068` 等）、3 处写（`lazy_sessions.go:96`、`session_derivation.go:133`、`session_sync.go:251`）。
- `lazySessionRecord{path,loading}`（`lazy_sessions.go:33`）、`lazySessionStore`（`:32`）、`sessionCatalogueEntry`（`:23`）可留在新包内部；`SessionPath`（`paths.go:227`）、`sessionBucketFor`（`server.go:888`）、`atomicJSONBytes`（`server.go:378`）必须随迁。

**风险**
- `save` 是单点签名耦合：134 个调用点全部传 `*Session`，任何签名变化（比如改为 DTO）会同时改 52 个文件。
- 57% 的调用点在 `a.mu` 内做"读-改-写"（读 `sessions[id]` → 改字段 → `save`），接口若在内部加锁，**无法覆盖调用方读改写之间的原子性**；必须先决定"单写者模型"（App 主循环串行）还是 `Update(fn)` 事务式 API，这决定了改造量差一个量级。
- 编号计数器存在 `settings.NextSessionSeq`（`server.go:983-985`），Store 不能反向依赖巨型 `Settings`。
- `save` 尾部对 `FollowedByAssistant` 会话投递 `assistantResultsWake`（`server.go:933-939`）——Store 不得持有该通道。

### 3.2 Workspace（工作区文件系统）

双后端：本地 `*os.Root` + 远程 SFTP 网关。FS 面收敛在 `workspace_api.go` 一组门面里，越界校验单点（`safePath`，`files.go:228-237`）；身份/epoch 扩散到 202 个方法。

| 成员 | 类 | 调用点 | 方法 | 文件 | 示例 file:line |
| --- | --- | ---: | ---: | ---: | --- |
| `workspace` | 字段 `*os.Root`（主根，切换替换） | 92 | 64 | 47 | `artifact_prepare.go:96`；`files_edit.go:268` |
| `reference` | 字段 `*os.Root`（`/context` 常驻根） | 26 | 17 | 13 | `attachment_source.go:22`；`environment_guide.go:32` |
| `workPath` | 字段 string（默认 `/workspace`） | 18 | 14 | 12 | `debug_views.go:72`；`workspace_config.go:83` |
| `root` | 门面 `root(which) (*os.Root, error)` | 17 | 15 | 10 | `files_browse.go:20`；`attachments.go:138` |
| `wsConfig` | 字段 `WorkspaceConfig` | 105 | 49 | 32 | `capabilities.go:59`；`workspace_api.go:53` |
| `wsID` | 门面 `wsID() string`（`mode\|path\|host`） | 278 | 202 | 116 | `approval_policy.go:218`；`workflow.go:716` |
| `wsRevision` | 字段 `uint64`（进程内切换 epoch） | 124 | 86 | 62 | `artifact_prepare.go:92`；`workspace_paths.go:33` |
| `workspaceMode` | 门面 `workspaceMode() string` | 72 | 68 | 50 | `workspace_api.go:315`；`approval_receipts.go:213` |
| `workspaceConfigMu` | 字段 `sync.RWMutex` | 32 | 16 | 10 | `workspace_api.go:15`；`business_flow.go:140` |
| `containerAbs` | 字段 string（容器内绝对路径/CWD） | 22 | 15 | 11 | `workspace_paths.go:70`；`assisted_approval.go:142` |
| `saveWorkspaceConfig` | 门面（配置落盘） | 2 | 2 | 2 | `workspace_config.go:143`；`workspace_api.go:305` |
| `workspaceStatExists` | 门面（本地 Stat / 远程 sftpExists） | 3 | 3 | 2 | `workspace_api.go:390`；`file_upload_batch.go:155` |
| `writeWorkspaceText` | 门面（写 + markdown 历史） | 5 | 4 | 4 | `files_edit.go:272`；`file_upload_batch.go:177` |
| `writeWorkspaceTextRaw` | 门面（裸写） | 1 | 1 | 1 | `workspace_api.go:384` |
| `workspaceRemotePath` | 门面（远程基准拼相对路径） | 14 | 11 | 7 | `workspace_api.go:316`；`file_transfer.go:84` |
| `workspaceRemoteSourcePath` | 门面（来源目录拼路径） | 9 | 9 | 7 | `workspace_api.go:341`；`capabilities.go:317` |
| `readWorkspaceText` | 门面（本地/远程读） | 4 | 4 | 3 | `workspace_api.go:370`；`files_edit.go:125` |
| `listWorkspaceDir` | 门面（本地/远程列目录） | 5 | 5 | 5 | `workspace_api.go:364`；`attachments.go:315` |
| `workspaceFileProperties` | 门面（文件属性） | 5 | 5 | 3 | `files_browse.go:278` |
| `workspaceRemoteCachePath` | 门面（远程命令缓存目录） | 6 | 6 | 4 | `workspace_api.go:347` |
| `workspaceRemoteConfiguredDir` | 门面（已配置目录） | 4 | 4 | 3 | `workspace_api.go:331` |
| `wsConfigPath` / `refPath` | 字段 string（配置/参考目录绝对路径） | 3 / 1 | 2 / 1 | 1 / 1 | `workspace_config.go:83`；`server.go:443` |
| `workspaceDisplay` / `cacheContainer` | 字段 string（展示路径/缓存容器） | 10 / 13 | 10 / 10 | 8 / 8 | `workspace_paths.go:65`；`:102` |
| `wsRoots` / `retiredRoots` | 字段（身份→根；延后关闭的旧根） | 8 / 3 | 7 / 2 | 7 / 2 | `workspace_paths.go:64`；`:60` |
| `wsStartupConfig` / `wsStartupWarning` / `wsStartupUnavailableRoot` | 字段（启动回退态） | 4 / 3 / 3 | 3 / 3 / 3 | 2 / 2 / 1 | `workspace_config.go:121`；`:125`、`:123` |
| `wsSecrets` / `wsSecretsPath` | 字段（旧明文 SSH 凭证 / 路径） | 9 / 5 | 4 / 2 | 3 / 1 | `workspace_config.go:101`；`:84` |

**剔除项**：`dataPath`（184 点 / 132 方法 / 74 文件）是应用数据卷，不随工作区切换，不属本切面；三处耦合需说清——交付快照打包 `deliveryWorkspace`（`task_delivery.go:74-83`）、远程项目缓存落 `dataPath/cache/remote-projects`（`workspace_paths.go:85-93`）、`wsSecretsPath`/`workspaceTrust` 由 `dataPath` 派生（`workspace_config.go:84`、`workspace_trust.go:29`）。

**跨包不可见项**
- `workspace` / `reference`（`server_session_view.go:93`）、`wsConfig`（`:143`）、`workPath`/`refPath`（`:94`、`:213`）、`workspaceConfigMu`、`wsRoots`/`retiredRoots`、`wsStartup*`、`wsSecrets*`、`wsConfigPath`、`workspaceDisplay`、`cacheContainer` 全部未导出。
- `WorkspaceConfig` 已导出（`workspace_config.go`），`*os.Root` 是标准库类型——**这是五个切面里唯一不需要新建值类型的**。
- `safePath`（`files.go:228-237`）、`joinWithin`（`workspace_config.go:204-213`）、`validateWorkspaceRemotePath`（`workspace_paths.go:188-193`）是越界防线，必须随包迁移，不能留在调用方。

**风险**
- **远程后端不返回 `*os.Root`**：`ssh` 模式下读/写/列/存在性分别走 `sftpRead`/`sftpWrite`/`sftpList`/`sftpExists`（`ssh_sftp_ops.go:92/108/169/159`），依赖 `ensureSSHSession`（`ssh_session.go:240`）+ vault 凭据。接口必须显式设计成"本地根 + 远程通道"双后端，**不要承诺 `Root()` 在远程也返回句柄**。
- **锁序**：既成事实 `workspaceConfigMu` → `mu`（`change_impact.go:329-330`、`workspace_trust.go:135-136`），`applyWorkspaceConfig`（`workspace_api.go:288`）在 configMu 内替换根、登记 `wsRoots`、清理旧 SSH 会话（`workspace_paths.go:56-64/114`）。迁包后不得反向嵌套。
- **审批旁路**：agent 落地走提案 + 快照根 + 基线哈希（`document_proposals.go:175-203`）；直接调 `writeWorkspaceText(Raw)` 的现存入口都是用户触发的 UI/HTTP（`files_edit.go:261/272`、`file_upload_batch.go:177`、`office_artifact.go:237`、`workspace_diagram.go:179`）。**`WriteRaw` 不得被 agent 工具路径复用**，接口文档要写明"Write 不含审批门禁，门禁留在提案切面"。
- **身份层不能一起迁**：`wsID` 278 点 / `wsRevision` 124 点散布在审批规则、提案绑定、知识缓存 epoch、插件桥接、MCP 门禁、能力指纹里；先给只读 `ID()`/`Epoch()`，实现留 App。

### 3.3 Events（事件发布 / 流式分发）

两条性质不同的扇出通道被同一把 `eventMu` 拼在一起：run 维度类型化流事件（`eventSubs` + 持久化日志 `coreEvents`）与全局字符串通知（`globalSubs`）。

| 成员 | 类 | 调用点 | 方法 | 文件 | 示例 file:line |
| --- | --- | ---: | ---: | ---: | --- |
| `publishStream` | 门面（run 流发布，先写日志取 seq 再扇出） | 56 | 16 | 14 | `context_recovery.go:248`；`parallel_edit_drafts.go:206` |
| `broadcastSessionsChanged` | 门面（全局列表变更） | 64 | 49 | 30 | `approval_policy.go:182`；`server.go:1609` |
| `subscribeStream` | 门面（订阅注册，返回取消函数） | 1 | 1 | 1 | `workflow.go:4282` |
| `finishStream` | 门面（终态广播 + 关订阅） | 3 | 2 | 2 | `professional_workflow.go:595`；`workflow.go:1264` |
| `broadcastApprovalPolicy` | 门面（策略变更通知，全仓唯一跨切面成员） | 5 | 4 | 1 | `approval_policy.go:181`；`:207` |
| `broadcastFileApplyFollowup` | 门面（文件跟进通知） | 1 | 1 | 1 | `file_apply_followup.go:302` |
| `publishLiveDelta` | 邻通道（liveBroker 增量桥接） | 1 | 1 | 1 | `workflow_tool_loop.go:246` |
| `eventMu` | 字段 `sync.RWMutex`（两通道共用） | 26 | 9 | 3 | `approval_policy.go:91`；`global_events.go:20` |
| `eventSubs` | 字段 `map[taskID]map[chan streamEvent]` | 9 | 4 | 2 | `workflow_stream.go:14`；`global_events.go:54` |
| `globalSubs` | 字段 `map[chan string]` | 12 | 6 | 2 | `global_events.go:26`；`approval_policy.go:93` |
| `coreEvents` | 字段 `*coreEventJournal`（按 run 持久化） | 5 | 4 | 3 | `workflow_stream.go:37`；`workflow.go:4287` |

**移出本切面**（名字像事件、实为他域）：`pushError`（事故/错误环形缓冲，`debug.go:62`）、`pushProjectCacheFiles`（SFTP 缓存推送，`project_cache.go:73`）、`publishAssistantResults`（小秘投递，`assistant_result_trigger.go:55`）、`recordOrchestrationEvent`/`appendOrchestrationEventLocked`（编排观测持久化）、`humanApprovalEventsLocked`（审批快照读取）。SSE/JSON 端点（`runEvents`/`globalEvents`/`coreEventsAPI`/`debugRunEvents`）属订阅侧。

**跨包不可见项**
- `eventMu` / `eventSubs` / `globalSubs` / `coreEvents` 未导出（`server_session_view.go:188-192`）。
- **`streamEvent` 未导出、36 个字段**（`workflow.go:2733-2770`，含 `SchemaVersion/RunID/Seq/ItemEvent/Item/Segment/Event/SessionID/EnvironmentID/AvatarCue/Step/Status/Text/Tool/Preview/Error/Round/StreamID/OutputTokens/Question/Reasoning/Args/CallID/OK/Phase/StartedAt/UpdatedAt/Preflight/BatchStage/Batch/Batches/RetryAttempt/RetryDelayMs/BeforeTokens/AfterTokens/Folded`）；嵌套类型 `CoreItem`/`OutputSegment`/`AvatarCue` 已导出，但 `coreEventJournal`（`core_events.go:46`）、`coreEventStream`（`:40`）未导出。它同时是日志 JSONL 的反序列化目标（`core_events.go:152`）。
- 通道元素类型：run 通道 `chan streamEvent`（缓冲 64，`workflow_stream.go:12`）、全局通道 `chan string`（缓冲 32，`global_events.go:123`）——全局通道的后缀协议（`sessions:`/`approval:`/`file-apply-followup:`/`output-rate:`/`runtime-stopping:`，`global_events.go:25-70`）是裸字符串拼接，接口化时必须类型化。

**风险**
- **`Publish(ev any)` 不可行**：`streamEvent` 跨包不可构造，类型断言必失败；推荐导出值对象 `RunEvent` + 构造函数，`Seq/RunID/SchemaVersion` 由实现内部回填（`core_events.go:122-132`）。代价是 56 个发布点一次性改名。
- **锁内发布**：5 处 `*Locked` 路径在持 `a.mu` 时调发布（`setContextCompactionProgressLocked`（`workflow_compaction.go:69`）、`rememberApprovalUntilLocked`（`approval_policy.go:240/253`）、`refreshAssistantReviewsLocked`（`assistant_delegation.go:60`）、`dispatchToAideLocked`（`assistant_history.go:549`）、`captureNativeFeedbackLocked`（`native_capabilities.go:374/397`））。现状安全靠"`eventMu` 持有者不回采 `a.mu`"，接口契约必须写死这一条，并把审批广播挪到锁外。
- **seq 单调与回放竞态**：SSE 先订阅后回放、靠 seq 去重、二次回放消除竞态（`workflow.go:4280-4291`）；若把 run 流与 `coreEvents` 日志拆开，seq 生成必须与日志同实现。
- **订阅泄漏**：run 通道靠取消函数摘除（`workflow_stream.go:19-28`），`finishStream` 关 channel；全局通道靠请求结束 defer 摘除（`global_events.go:140-144`）。接口必须显式暴露 Unsubscribe 语义。
- 语义底线：增量可丢（`select default`）、终态可靠（持久化快照兜底，`workflow.go:2731-2732`）。

### 3.4 ApprovalGate（审批闸门）

判定链：全局 `ApprovalPolicy.Enabled` + 助手自动复核 → 会话 `ApprovalMode`（`server_settings.go:338`，四值）→ 记忆规则指纹 → 一次性 grant → Protected 硬闸 → 独立审核/人工。核心 17 成员 110 点，扩展域（含规则链/HTTP/审查循环）37 成员 153 点。

| 成员 | 类 | 调用点 | 方法 | 文件 | 示例 file:line |
| --- | --- | ---: | ---: | ---: | --- |
| `approvalSessionLocked` | Locked（按 task 反查会话） | 36 | 29 | 23 | `approval_policy.go:290`；`approval_receipts.go:55` |
| `approvalPolicy` | 字段（全局策略） | 16 | 11 | 3 | `approval_policy.go:60`；`:72` |
| `approvalAudit` | 字段（审计日志句柄） | 14 | 12 | 7 | `assisted_approval.go:254`；`assisted_approval_files.go:434` |
| `approvalGrants` | 字段（一次性授权表） | 7 | 2 | 1 | `session_approval.go:101`；`:102` |
| `approvalAuthorizationLocked` | Locked（授权来源追溯） | 3 | 3 | 3 | `assisted_approval.go:139`；`assisted_approval_files.go:309` |
| `saveApprovalPolicyLocked` | Locked（策略持久化） | 5 | 4 | 1 | `approval_policy.go:140`；`:201` |
| `persistApprovalReceiptLocked` | Locked（回执落盘） | 7 | 7 | 6 | `approval_policy.go:308`；`approval_receipts.go:83` |
| `matchApprovalRuleLocked` | Locked（记忆规则匹配） | 5 | 5 | 3 | `approval_policy.go:257`；`:305` |
| `humanApprovalEventsLocked` | Locked（待审事件快照） | 5 | 5 | 5 | `assistant_components.go:99`；`assistant_native_approval.go:129` |
| `broadcastApprovalPolicy` | 事件广播 | 5 | 4 | 1 | `approval_policy.go:181`；`:207` |
| `rememberedApprovalLocked` | Locked（记忆命中查询） | 3 | 2 | 1 | `approval_policy.go:281`；`:292` |
| `rememberApprovalUntilLocked` | Locked（写记忆规则） | 3 | 3 | 2 | `approval_policy.go:211`；`workflow.go:2037` |
| `taskSessionApprovalModeLocked` | Locked（读会话模式） | 3 | 3 | 3 | `approval_policy.go:261`；`assisted_approval_files.go:277` |
| `autoAnswerFullApproval` | 门面（full_auto 自动确认） | 3 | 3 | 3 | `assistant_delegation.go:52`；`session_approval.go:221` |
| `reviewPendingCommand` / `reviewPendingFiles` / `reviewPendingSurfaceAction` | 循环（异步审查入口） | 4 / 4 / 4 | 4 / 4 / 4 | 4 / 4 / 4 | `approval_policy.go:185`；`assistant_delegation.go:53-55` |
| `recordSessionDenialLocked` | Locked（拒绝回执 + 审计） | 2 | 2 | 1 | `session_approval_rejection.go:53`；`:105` |
| `issueSessionApprovalGrant` / `consumeSessionApprovalGrantLocked` | 门面 / Locked（grant 签发/消费） | 1 / 1 | 1 / 1 | 1 / 1 | `session_approval.go:68`；`:157` |
| `nativeApprovalForSession` / `nativeReadOnlyApprovalQuery` / `submitNativeApproval` / `recoverAssistantApprovalQuery` | 门面（语音/原生通道） | 1 / 2 / 1 / 2 | 各 1–2 | — | `assistant_realtime.go:707`、`:700`、`:690`；`assistant_agent.go:245` |
| `rejectAssistedAutoApproval` / `browserReadApproval` / `approveRememberedShell` | 门面 | 2 / 1 / 1 | 2 / 1 / 1 | 2 / 1 / 1 | `assisted_approval.go:279`；`workflow_execute_tool_call.go:925`；`harness_runtime.go:168` |
| `changeGlobalApprovalMode` / `updateApprovalPolicy` / `updateApprovalRule` / `clearApprovalRules` / `listApprovalRules` / `getApprovalPolicy` / `setSessionApprovalMode` / `setApprovalMode` / `verifySessionApprovalAudit` | HTTP 入口 | 各 1–2 | 各 1 | — | `routes_agent.go:28-34`；`routes_sessions.go:51-53` |
| `approvalGrace` | 字段（宽限时长） | 1 | 1 | 1 | `assisted_approval_files.go:510`（经门面 `approvalGracePeriod()`） |

**跨包不可见项**
- `approvalPolicy`（`server_session_view.go:97`）、`approvalGrants`（`:98`）、`approvalAudit`（`:99`）、`approvalGrace`（`:85`）均未导出。
- 未导出类型：`sessionApprovalGrant`（`session_approval.go:24`，字段已导出）、`approvalAuditLog`/`approvalAuditEntry`（`:41`/`:25`，自带 mu + HMAC 链）、`approvalVerdict`（`approval_receipts.go:91`）、`approvalPurpose`/`approvalFilePurpose`（`approval_intent.go:203/210`）、`nativeApprovalOffer`（`assistant_native_approval.go:24`）。
- **`Decision` / `ApprovalRequest` / `ApprovalReceipt` 在代码中都不存在**：计划文档的 `Check(ctx, req) (Decision, error)` 需要从零新建三个类型，且 req 必须带 `SessionID/RunID/Kind/Tool/Args/Files/WorkspaceID/Root/Tier`——模式按 sessionID 查（`session_approval.go:51`）、grant 绑 sessionID+mode（`:122`）、规则按 workspace+root+payload 指纹（`approval_policy.go:269`）、审计要 SessionID/RunID（`session_approval_audit.go:29-30`）。

**风险**
- **11/37 成员带 `Locked`，且存在 Locked→Locked 链**：`persistApprovalReceiptLocked` → `approvalSessionLocked`（`approval_receipts.go:55`）、`matchApprovalRuleLocked` → `taskSessionApprovalModeLocked` → `approvalSessionLocked`（`approval_policy.go:261`）。跨包后必须"实现自持锁 + 内部 locked 路径"，否则二次加锁死锁。
- **审计 fail-closed**：回执与审计必须先落盘再放行（`approval_receipts.go:53-69`、`session_approval.go:297-311`），写失败保持 manual/失败，不得转放行。
- **grant 原子性**：查表→删除→比对过期/会话/模式必须在同一临界区（`session_approval.go:119-125`），拆开即出现并发复用窗口。
- **与 events / proposal 的边界**：广播不得在审批锁内；`Change`/`ChangeImpact`/`PlanItem` 属会话与执行域，审批只看提案指纹，不持有这些状态。

### 3.5 Provider（模型供应）

**校正计划假设**：App 上没有 `Complete/Stream/Capability`。补全是包级函数（`provider_complete.go:20/25/215/219`，自行构造 `http.Client`，只收 `cfg Settings`），各厂商归一化也是包级纯函数；`provider_*.go` 18 个非测试文件里只有 23 个 `*App` 方法（22 个被 `a.` 调用），都是选路/余额/媒体/支持目录门面。

| 成员 | 类 | 调用点 | 方法 | 文件 | 示例 file:line |
| --- | --- | ---: | ---: | ---: | --- |
| `vault` | 字段 `*SecretVault` | 227 | 50 | 22 | `apikey_vault.go:90`；`:94` |
| `profileState` | 字段 `ProfilesState`（人格/参数，**非凭证**） | 21 | 8 | 3 | `professional_workflow_inference.go:53`；`profiles.go:119` |
| `vaultIsUnlocked` | 门面（主密钥是否驻留内存） | 15 | 14 | 10 | `apikey_vault.go:163`；`:177` |
| `pageBalances` | 字段（页面余额缓存） | 11 | 6 | 1 | `provider_page_balance.go:88`；`:91` |
| `activeModelProviderLocked` | Locked（模型→provider 选路） | 3 | 3 | 2 | `apikey_vault.go:143`；`provider_support.go:405` |
| `hasProviderKeyLocked` | Locked（凭证存在性） | 2 | 2 | 1 | `apikey_vault.go:144`；`:352` |
| `storeModelAPIKeyPlaintextLocked` | Locked（明文入库/未解锁暂存） | 2 | 2 | 2 | `config_backup.go:236`；`server_settings_update.go:135` |
| `modelProvidersOut` | 门面（只读 DTO，仅回显 hasKey） | 1 | 1 | 1 | `server.go:1251` |

**`vault` 用途拆分（227 点）**：模型/embedding/计费 76（33.5%）、Agent custody 32、来源凭据 38、SSH/工作区 29、消息/设备种子 21、保险库生命周期 31。**非模型 151 点（66.5%）**——`vault` 不能被 Provider 独占。

**跨包不可见项**
- `vault`（`server_session_view.go:149`）、`pageBalances`（`:116`）、`pageBalanceClient`（`:117`）、`pendingLegacyAPIKey`（`:153`，未解锁内存明文）、`wsSecrets`（`:148`）未导出；选路还直读 `settings.Model/Models/ModelProviders`（`apikey_vault.go:224`）。
- 计划草案的 `Request/Response/Delta/Capability` 四个类型**均不存在**；流式回调是裸字符串 `func(string)`（`provider_complete.go:215/219`）。
- 阻塞 DTO 化的未导出项：`TokenUsage` 的 4 个运行时字段（`responseOutput/deepSeekReasoning/firstOutputAt/lastOutputAt`，`provider.go:75`）、`providerUsage`（`:116`）、`deepSeekReasoning`（`provider_deepseek.go:27`）、`openAIResponse`（`provider_responses.go:100`）、`geminiResponse`（`provider_gemini.go:331`）。中立流边界已存在：`ProviderEvent`/`ProviderToolCallDelta`/`ProviderEventStream`（`provider_events.go:15/27/43`），但 `Usage *providerUsage` 挂着未导出类型。

**风险**
- **选路与取钥不可拆**：`modelAPIKeyForConfigLocked`（`session_model_selection.go:146-169`）在同一临界区完成"模型→providerID→provider→ActiveKeyID→vaultID→取钥"；拆成 Secrets 与 Routing 两个各自加锁的接口，会在"选路完成、取钥之前"留出并发改选路的窗口。
- **解锁状态**：未解锁取钥必须返回 `errVaultLocked`（`apikey_vault.go:45`），不能静默降级为无 Authorization 请求；后台 `pageBalanceLoop`/`syncDuePageBalances`（`provider_page_balance.go:439/451`）锁定态应跳过。
- **明文只在内存**：`pendingLegacyAPIKey` 暂存、`stageLegacyAPIKeyMigration` 启动即清 `settings.APIKey`（`apikey_vault.go:232`）、入库失败回滚旧条目（`:278-289`）、删除失败保留内存可用凭据（`:295-310`）、`shredFile` 尽力覆写（`:314`）。这些回滚/擦除语义不能因接口化变薄。

---

## 四、五切面共有的五个障碍

1. **`a.mu` 是唯一锁**（1856 点）。五个切面里三个（session 79.4%、approval 74.7%、events 72.3%）的调用点大多与 `a.mu` 同时出现。抽接口绕不开"这把锁归谁"：留在 `server`，接口实现就拿不到；交给接口实现，168 处 `a.mu` 周边的读改写要重新划分原子区。
2. **`*Locked` 语义跨包失效**（210 个方法，16.1%）。跨包调用方无法满足"调用方已持锁"，因此每个接口都要"实现自持锁 + 内部 locked 路径"两层；而 Go 互斥锁不可重入，任何 Locked→Locked 链都会被这两层结构保护，改造必须逐条确认（已确认的链见 3.1/3.4）。
3. **未导出类型/字段是硬墙**。`Session.historyDeferred`、`streamEvent`(36 字段)、`lazySessionRecord`、`sessionApprovalGrant`、`TokenUsage` 未导出字段——Go 里跨包一律不可见。每个接口必须先交付 1–3 个导出类型或构造函数，这属于"接口设计"，不属于"迁移"。
4. **`Settings` 是巨型聚合**（467 点，`server.go:83`），同时承载模型选路、沙箱、语音、界面、审批记忆、编号计数器。任何接口只要读 `Settings`，就会把整个聚合拉进依赖；`SessionStore`（编号）、`Provider`（选路）、`ApprovalGate`（沙箱/自动复核）都踩到这一点，必须走窄快照 DTO。
5. （补充）**465 个测试与被测代码同包**。接口一旦导出，测试会被迫改为外部测试包或走导出面，这是迁移的固定成本，需在第一步就把样例测试改掉验证可行性。

---

## 五、建议先抽的三个最小接口

选择标准（按优先级）：① 是否被最多目标包需要（跨包价值）；② 自身状态是否自洽（能不能只靠自己的字段实现）；③ 是否引入新值类型（引入越多，第一批越不该选）；④ 锁内调用比例（越低越安全）；⑤ 能否独立回滚。

| 接口 | 调用点 | 方法 | 文件 | 锁内比例 | 新值类型 | 排序理由 |
| --- | ---: | ---: | ---: | ---: | --- | --- |
| A. `WorkspaceFS` | 504 | 192 | 101 | 14.8%（门面自行加锁，`workspaceConfigMu` 在外层） | **0 个**（`os.Root`/`WorkspaceConfig` 已导出） | 唯一零新类型的切面，越界校验单点，knowledge/office/plugins/sources 共同底座 |
| B. `Events` | 182 | 77 | 45 | **4.0%**（最低） | 1 个（`RunEvent`，可给构造函数收口） | 状态就是订阅表，几乎无迁移成本；锁内最少；不抽它 agent 包无法迁出 |
| C. `SessionStore` | 364 | 170 | 84 | 15.7% | 0–1 个（取决于 `historyDeferred` 方案） | 几乎所有域都要读会话，是拆包的公共前置；但 `save` 134 点与锁语义要求最后落地 |
| ✗ `ApprovalGate` | 110 | 60 | 28 | **19.2%** | 3 个（`Decision`/`ApprovalRequest`/`ApprovalReceipt`，均不存在） | 正确性硬约束；先抽会把最高风险提前到最没有护栏的时候 |
| ✗ `Provider` | 282 | 69 | 30 | 24.0% | 方案 A 需 2 个 DTO；方案 B 需 4+ 个导出类型 | 计划假设不成立；`vault` 66.5% 非模型用途，应拆独立 Secrets/Routing |

### A. `WorkspaceFS`（第一批）— 504 点 / 192 方法 / 101 文件

```go
// 目标包 internal/workspacefs，实现为对现有 App 门面方法的薄适配层。
type RootKind string // "workspace"（主根，切换替换）| "context"（常驻参考根）

type WorkspaceFS interface {
    Root(kind RootKind) (*os.Root, error)   // 锚点 files_browse.go:20；SSH 模式返回错误而非假句柄
    Mode() string                            // 锚点 workspace_api.go:315；"local"|"ssh"
    Read(p string) ([]byte, error)           // 锚点 workspace_api.go:370
    Write(p string, b []byte) error          // 锚点 :403；含 markdown 历史快照
    WriteRaw(p string, b []byte) error       // 锚点 :384；禁止 agent 工具路径使用
    StatExists(p string) bool                // 锚点 :390
    ListDir(p string) ([]any, error)         // 锚点 :364
    RemotePath(p string) string              // 锚点 :316
    RemoteSourcePath(base, p string) string  // 锚点 :341
    RemoteCachePath() string                 // 锚点 :347；非远程返回 ""
}
```

- **刻意不含**：`wsID()`（278 点）、`wsRevision`（124 点）、`workspaceMode()` 之外的配置写、`containerAbs`、`wsRoots`/`retiredRoots`、`wsStartup*`。身份层用只读 `ID()/Epoch()` 过渡，实现留 App。
- **契约**：所有 `p` 为相对当前根的路径；`safePath` + `joinWithin` + `validateWorkspaceRemotePath` 三道校验随包迁移；`Write` 不含审批门禁（门禁在提案切面）。
- **风险**：远程不返回 `*os.Root`（必须双后端）；`workspaceConfigMu → mu` 锁序不得反向；`WriteRaw` 被 agent 复用即成为审批旁路。
- **验收**：`internal/workspacefs` 包可被 `knowledge`/`office`/`plugins` 目录下的调用点替换 import 而不改语义；`go build ./...` + 路由构造类测试（`TestLockStateHandlers` 一类）绿；无循环依赖（`go list -deps`）。

### B. `Events`（第二批）— 182 点 / 77 方法 / 45 文件

```go
// RunEvents：按 run 的类型化流事件（实时扇出 + 回放），实现内部先写日志拿 Seq 再扇出。
type RunEvents interface {
    Publish(taskID string, ev RunEvent)                       // 锚点 workflow_stream.go:34
    Subscribe(taskID string) (<-chan RunEvent, func())        // 锚点 :11
    Finish(taskID, status, errMsg string)                     // 锚点 :48
    Replay(taskID string, afterSeq uint64, limit int) ([]RunEvent, uint64, bool, error) // 锚点 core_events.go:211
}

// GlobalEvents：会话级 UI 缓存失效/策略通知，载荷须类型化，不用 "sessions:"+id 裸拼。
type GlobalEvents interface {
    SessionsChanged(sessionID string)      // 锚点 global_events.go:19
    ApprovalPolicyChanged()                // 锚点 approval_policy.go:90
    FileApplyFollowup(sessionID string)    // 锚点 global_events.go:35
    OutputRateFallback(sessionID, taskID, streamID string, tokens int) // 锚点 :50
    SubscribeGlobal() (<-chan GlobalNotice, func())  // 锚点 :111
}
```

- **必须同时交付**：导出 `RunEvent`（由 `streamEvent` 改造，36 字段）+ `NewRunEvent(kind, opts...)`，`Seq/RunID/SchemaVersion` 内部回填；`GlobalNotice{Kind, SessionID, Payload}`。
- **契约**：实现方在发布/订阅路径上**不得反向获取 `a.mu`**（现状靠 `eventMu` 单向）；慢订阅者 `select default` 丢弃、终态靠 channel close + 持久化快照兜底，两条语义不得改。
- **风险**：5 处锁内发布路径要先挪到锁外；seq 生成必须与 `coreEvents` 日志同实现；`broadcastApprovalPolicy` 队列满时"丢最旧再补发"（`approval_policy.go:95-108`）要保留。
- **验收**：SSE 断线重连去重（回放）行为不变；`debugRunEvents`/`coreEventsAPI` 等快照端点改走新接口后返回结构不变。

### C. `SessionStore`（第三批）— 364 点 / 170 方法 / 84 文件

```go
type SessionStore interface {
    Get(id string) (*Session, bool)            // 锚点 sessionLocked（lazy_sessions.go:232）
    Save(s *Session) error                     // 锚点 server.go:901；Deferred/Deleted 保护留在实现内
    EnsureHistory(ctx context.Context, id string) error // 锚点 lazy_sessions.go:260
    Bodies() []*Session                        // 锚点 sessionBodiesLocked :313 / pendingSessionBodiesLocked :323
    DeleteFiles(id string)                     // 锚点 removeSessionFiles server.go:944
}
```

- **刻意不含**：`assignSessionNumber`（编号计数器在 `settings.NextSessionSeq`，Store 不能反向依赖 `Settings`，第一阶段留 App）、`resolveSessionRef*`（依赖 `#N` 解析语义与会话表遍历）、`forgetLiveSessionLocked`（实时桥接，邻域）、`startupSessions`/`lazySessionMode`（构造期）。
- **必须先定的一条**：`historyDeferred` 怎么办。两个方案——① `Session` 移入共享包 + 只读 `Deferred() bool`，写路径全留 Store；② 不暴露标记，Store 提供 `IsDeferred(id)`/`Hydrated(*Session)`。**都不建议直接导出该字段**（外部可绕过"拒绝部分覆盖"把 catalogue 对象落盘）。
- **第二个必须先定的**：锁。79.4% 的切面调用点所在方法同时访问 `a.mu`，多数是"读 `sessions[id]` → 改字段 → `save`"的读改写；若接口只提供 `Get`+`Save`，原子性靠"单写者"假设；若提供 `Update(id, fn)`，改造面覆盖 87 个方法 / 134 个调用点。第一阶段建议**只迁读路径**，`Save` 保持 App 侧 `a.mu` 语义。
- **风险**：`sessionLocked` 内部有同步磁盘读 fallback（`lazy_sessions.go:223-224`），跨包后若在锁内调外部接口，会把磁盘 I/O 带进临界区；`ensureSessionHistory` 的"锁内拷 ID → 解锁读盘 → 重锁双检"时序（`:285-304`）必须原样保留；`save` 尾部的 `assistantResultsWake` 投递改为回调。
- **验收**：会话列表/历史分页返回结构不变；惰性加载并发去重（`loading chan`）行为不变；并发删除与加载的"catalogue rebuild"提示路径不变。

### 为什么 ApprovalGate 与 Provider 本轮不抽

- **ApprovalGate**：110 点看起来最小，但 19.2% 落在持锁路径、11 个成员是 `Locked`、`Decision`/`ApprovalRequest`/`ApprovalReceipt` 需要从零造、grant 消费要求同临界区、审计要求 fail-closed。这些是"改错了会放行危险操作"的地方，**最佳做法是在 WorkspaceFS/Events 落地、`*Locked` 两层结构已被验证过一轮之后再做**，并且第一批只抽"策略只读 + 纯判定函数"，审查循环与回执最后迁。
- **Provider**：计划假设被实测推翻。App 侧没有补全抽象，真实面是 `vault` 凭证 + 选路，而 `vault` 66.5% 的用途与模型无关（来源凭据、SSH、custody、消息种子）。正确做法是先立一个 **Secrets/Routing 切面**（`ActiveProvider/HasKey/APIKeyForConfig/StorePlaintext/ProvidersOut/Unlocked` 六个方法，选路与取钥同一临界区），再把 P1-1 的模型能力表接进来；不要为了贴合计划文档去造 `Complete/Stream/Capability`。

---

## 六、落地顺序（每步可独立回滚）

1. **抽接口、不动实现**：在 `server` 内定义 `WorkspaceFS`、`RunEvents`+`GlobalEvents`、`SessionStore` 三个接口，用编译期断言 `var _ WorkspaceFS = (*App)(nil)` 证明现有方法满足，确认零行为变化。
2. **只改 import 不改语义**：按切面把调用点从 `a.workspace`/`a.publishStream`/`a.sessionLocked` 改为经接口调用（同一包内先走薄适配），编译器保证无遗漏。此步不迁任何实现。
3. **迁实现**：先 `workspacefs`（无新类型）→ 再 `events`（含导出 `RunEvent`）→ 最后 `session`（含 `historyDeferred` 决策）。每迁一个域跑该域用例 + `go list -deps` 检查无环。
4. `ApprovalGate`、`Provider/Secrets` 作为第二批，等第一批的两层锁结构在真实迁移中被验证。

每步的验收门：`go build ./...` 通过；该域路由仍能构造（`TestLockStateHandlers` 类测试必须绿）；`go list ./internal/...` 包数递增且无循环；`internal/server` 单包行数不增加（接口抽取本身不减行数，减行数靠 P0-3 的可选化）。

---

## 七、复现命令

原始数据：`accesses.tsv`（制表符四列 `file/func/sel/line`，9227 行数据 + 表头）、`sel_counts.tsv`（`sel/次数`，1409 行）。两份 TSV 是一次性扫描产物，**不入库**；重建方式见第零节口径（单遍词法器剔除注释/字符串 → `^func\s+\(\s*\w+\s+\*App\s*\)` 定位方法体 → 大括号配对切分 → 方法体内正则 `(?<![\w.])a\.([A-Za-z_]\w*)`），扫描对象为 `internal/server/*.go` 中全部非 `_test.go` 文件。

```bash
# 总量
awk -F'\t' 'NR>1' accesses.tsv | wc -l                                        # 9227
awk -F'\t' 'NR>1{print $1"\t"$2}' accesses.tsv | sort -u | wc -l              # 1270 个有访问的方法
awk -F'\t' 'NR>1{print $1}' accesses.tsv | sort -u | wc -l                     # 296 个文件
awk -F'\t' 'NR>1{print $3}' accesses.tsv | sort -u | wc -l                     # 1409 个选择器

# 单成员三件套（以 save 为例）
awk -F'\t' 'NR>1 && $3=="save"' accesses.tsv | wc -l
awk -F'\t' 'NR>1 && $3=="save" {print $1"\t"$2}' accesses.tsv | sort -u | wc -l
awk -F'\t' 'NR>1 && $3=="save" {print $1}' accesses.tsv | sort -u | wc -l

# 成员集合 union（把 sel 写进 /tmp/sels.txt，每行一个）
awk -F'\t' 'NR==FNR{s[$1]=1;next} NR>1 && ($3 in s){p++;m[$1"\t"$2]=1;f[$1]=1}
  END{print "points",p; print "methods",length(m); print "files",length(f)}' /tmp/sels.txt accesses.tsv

# 锁耦合：落在 *Locked 方法内的比例（以 approvalSessionLocked 为例）
awk -F'\t' 'NR>1 && $3=="approvalSessionLocked"{n++; if($2 ~ /Locked/) l++} END{printf "%d/%d=%.1f%%\n", l, n, 100*l/n}' accesses.tsv
```

源码复核（非计数）：`lazy_sessions.go:33/96/137/200/232/260/313/323`、`server.go:888/901/908/933/944/969/983`、`server_settings.go:301/303/338`、`workflow.go:2733/4280-4291`、`workflow_stream.go:11/34/48/96`、`global_events.go:19/25/50/111/140`、`core_events.go:40/46/122/170/211`、`approval_policy.go:17/65/90/211/240/253/257/269`、`session_approval.go:24/39/51/68/78/118/263`、`approval_receipts.go:53/55/91`、`workspace_api.go:15/288/315/316/341/347/364/370/384/390/403`、`files.go:228`、`workspace_paths.go:26/56/64/188`、`workspace_config.go:84/121/143/204/282`、`provider_complete.go:20/25/215/219`、`apikey_vault.go:45/114/118/138/143/203/232/269`、`session_model_selection.go:146`、`provider.go:75`、`provider_events.go:15/27/43`。

---

## 附：本文边界与未验证项

- **没有构建与测试**：调研机无 Go 工具链，`go build` / `go test` 均未执行；文中"通过/不变"均为待验证的验收门，不是已验证结论。接口草案未编译过，签名以现有方法为准，落地时需按实际类型对齐（尤其 `ListDir` 的返回结构、`Bodies()` 的切片形态）。
- **只统计单层 `a.<sel>`**：`a.sessions[id].Runs` 只记 `sessions`；通过参数、局部变量、方法值、闭包捕获的访问完全不进统计。因此"某方法不触达某切面"只代表它没有直接访问，可能通过调用其他 `*App` 方法间接触达。
- **成员集合是判断，不是客观事实**：`forgetLiveSessionLocked` 归实时桥接还是 SessionStore、`profileState` 是否算 Provider、`wsID` 是否算 Workspace，都能争论。每个切面文档都给了取舍理由与 `file:line`；本文第一节的 20.5% 并集随成员取舍在 ±2 个百分点内浮动。
- **调研期间工作区有并行变更**：`git status` 显示 51 个测试文件处于删除状态（`internal/server/knowledge_*_test.go` 等），与本统计无关——统计已排除全部 `_test.go`，非测试文件无改动。
- **并发与正确性风险来自读码**：锁序、fail-closed、grant 原子性等结论依据现有注释与调用链，未经并发压测验证。

---

## 实施记录：WorkspaceFS 第一片（2026-12-11）

按第五节建议的顺序，先抽零新值类型的 `WorkspaceFS`，本轮只做**读路径**，默认行为不变、调用点签名零改动：

- 新包 `internal/workspacefs`：452 行实现 + 352 行测试，只依赖标准库，不导入 `internal/server`，不接触 `*App` / `a.mu` / `a.settings` / `a.dataPath`。
  - `paths.go`：`CleanRel`（原 `safePath` 等价）、`JoinWithin`（原 `resolveHostPath` 内闭包）、保留名表与两个哨兵错误。
  - `roots.go`：`Kind`（workspace/context/local）、`ParseKind`、`Mode`、`IsRemote`。
  - `text.go`：`ValidateTextContent` / `NormalizeJSONEncoding` / `ValidateTextFileContent`，UTF-16 处理与错误文案逐字保留。
  - `local.go`：`Reader` 接口 + `FS`（`*os.Root` 只读视图），`ReadText` / `Stat` / `Exists` / `List` / `Entries`，2000 项目录上限与排序规则不变。
  - `unix.go` + 平台分文件：`UnixMetadata`、`Permissions`、按平台实现的 `newUnixReader`（Linux 每响应缓存账号名，非 Linux 返回 nil）。
- server 侧保留同名薄封装：`safePath`、`validateText*`、`readText*`、`root`、`workspaceStatExists`、`listLocalDir`、`localDirItems`、`fileUnixPermissions` 全部转调，`resolveHostPath` 只替换 `joinWithin`。`file_unix_metadata_linux.go` / `_other.go` 成死代码后删除。
- 明确未迁：写路径（`writeWorkspaceText*`、`putText`、`files_edit.go`）、SSH/remote 语义（`workspaceMode`、`workspaceRemotePath*`、`pathJoinRemote`、`sftp*`）、`readTextLines*` / `readTextRange` / `streamTextWindow`（与 `streamedTextWindow`、hash 与行号统计耦合）、`resolveHostPath` 本体（依赖 6 个 App 字段）、`root()` 本体、`reportedFileUnixMetadata`、审批与 `wsID`/配置写。
- 验证：`go build ./internal/...` 与 `-tags lean` 均通过；`go vet` 干净；`internal/workspacefs` 22 个顶层用例全过；`internal/server` 定向 18 例全过（读窗口分页、二进制拒绝、Unix 权限、文件列表/搜索/属性、工作区配置、上下文源持久化、远程命令目录）。全包结果见提交说明。
- 净效果：`internal/server` 少 175 行，规则集中到 452 行纯逻辑；`WorkspaceFS` 的下一次迁移可直接接 `JoinWithin`，但 `resolveHostPath` 仍需先把 App 的根字段收成显式参数。

---

## 实施记录：WorkspaceFS 写路径 + Events 扇出 + resolveHostPath（2026-12-11）

第二轮仍保持默认行为不变、调用点签名不变，三片各自可编译：

- **WorkspaceFS 写路径**：新增 `internal/workspacefs/write.go`。`Hash` 成为读写共用的唯一指纹实现；`CheckVersion` / `CheckReadVersion` 接管保存前的乐观锁（文案与哨兵错误不变）；`WriteText` 负责 CleanRel→MkdirAll→保留既有权限；`WriteAtomic` 负责同目录临时文件、fsync、rename 与失败清理。server 侧 `hash`、`checkVersion`、`checkReadVersion`、`putText`、`putAtomicFile` 全部一行转调；`writeWorkspaceText*` 仍留 App（需要 wsID/历史/SSH 分派）。
- **Events 扇出内核**：新增 `internal/events`（`Fanout` / `Count` / `PriorityPush` / `CloseAll` + 最小 `RunEvent` 值类型），刻意不持锁，订阅表仍归 App + `eventMu`。`publishStream`、`finishStream`、`broadcastSessionsChanged`、`broadcastFileApplyFollowup`、`broadcastApprovalPolicy`、`beginRuntimeShutdown` 六处手写循环收敛；`RunEvent` 保留旧 map 载荷的五个键（不用 omitempty），线形状不变。`events_contract.go` 拆成 `RunEvents` / `GlobalEvents` 两个接口并加编译期断言。通道元素仍是未导出的 `streamEvent`，锁内发布点只列清单未动。
- **resolveHostPath 纯化**：新增 `internal/workspacefs/resolve.go` 的 `Roots` + `ResolveContainerPath`，把 `~/` 展开、`/workspace|/context|/local` 边界、Windows 盘符、相对/绝对宿主路径五段规则整段搬入；`resolveHostPath` 只剩 trim → `mount:` → `/mounts/` 拒绝 → 技能缓存 → 纯函数。`LocalMount` 固定传 `"/local"`，与旧实现对外返回的容器路径一致，不能用 `os.Root.Name()` 泄漏宿主路径。
- 验证：`go build ./internal/...` 与 `-tags lean` 均通过；`go vet` 干净；`internal/workspacefs` + `internal/events` 36 个用例全过；`internal/server` 定向 30 例全过（文件读写/版本冲突/上传、工作区配置、审批与运行时事件、run 事件回放、输出速率、头像终态等）。全包结果见提交说明。
