# 连续工作与知识能力：验收审计 · 2026-10-12

### 2026-10-14 后台关闭竞态与当前工作树回归

- race 检查首次捕获助手消息测试在 `App.Close()` 等待期间，`execute()` 仍注册标题总结后台任务：`WaitGroup.Add` 与 `Wait` 竞争，导致 race report、`WaitGroup` panic，并留下临时会话目录清理失败。
- 关闭流程现通过生命周期互斥门拒绝新后台任务，取消登记中的任务，并等待已跟踪的执行与后台 goroutine；任务重试、恢复、子代理和新会话启动都纳入跟踪。`TestAssistantMessageGateLockedUnlockedClear` 与分页/插件用例共5项定向 `-race -parallel=1` PASS 8.647秒；完整 `internal/server` 非 race 回归 PASS 195.109秒。
- 插件测试改为检查拒绝归档不改变已有完整注册表，以及一个插件失败不阻断另一个插件，不依赖部署包中内置插件的固定数量。星图原文分页在单文件100条命中时按40/40/20续取。
- 完整 `internal/server -race` 在当前容器2 GiB cgroup内两次因 `signal: killed` 失败，`memory.events` 记录 OOM kill；本批完整 race 不记通过。当前 quick 门禁、英文文案、前端定向回归和文档检查结果以任务账本及本次门禁收据为准。
- 原生 Safari 当前停留在 `https://localhost:18545/starmap.html` 的本机证书警告。即使用户授权代理长期代点，电脑控制安全规则要求证书警告由用户接管；本批未访问页面、未完成系统浏览器验收，也未推送。
- 2026-10-14 继续用 `GOGC=20 GOMAXPROCS=1 -race -parallel=1` 尝试压低完整服务端 race 峰值，仍在9.4秒后收到 `signal: killed`；低 GC 目标没有绕过当前容器资源上限，不重试相同全包命令。星图近景验收仍需用户在 Safari 当前警告页接管后进行。
- 2026-10-14 双 SSH/SFTP 隔离服务器真实联调非 race 版本通过，覆盖工作区、独立引用服务器、嵌入资源历史/冲突、远端记忆、搜索、时间线、分批续传及命令取消；测试前后源码指纹一致，临时 Docker 容器和网络已清理。race 版本在 `remote_progressive_coverage` 尾段被 2 GiB 容器 `signal: killed`，不计为测试通过。
- 同日重跑星图透镜、引力、星门和场景专项回归均通过。Safari 当前切到新候选 `https://localhost:18545/starmap.html` 后仍显示原生证书告警；按浏览器安全策略需用户亲自在该页面处理，长期授权不能替代警告页的手动接管。详见星图任务账本与总任务 followup43。
- `TestPluginBundleRejectsTraversalWithoutPartialInstall` 的路径拒绝检查原本因 `nil` 注册表与空注册表做 `reflect.DeepEqual` 产生误报；规范化 before/after 切片后仍确认拒绝路径且无部分注册。匹配运行时 Go+Node+Python+Office 依赖的隔离容器中，定向续查/插件测试 PASS 3.666秒，完整 `internal/server` 非 race PASS 177.637秒；只读挂载当前源码。
- 当前工作树仓库 quick 门禁再次通过，指纹 `efba1ace90f47ead254f74707111f7655abe4b8dec579d8e324270a5c87753c1`，HEAD `72eba539eafc82aec62e77fb8f245914f7209025`。完整服务端 race 仍受2 GiB容器限制而未通过；Safari 18545证书拦截未由代理绕过，因此浏览器门禁与推送仍待办。

## 当前交接索引：按总目标核对源码

本节于 2026-10-12 按当前工作树及其未提交差异复核；以下源码入口存在且接入，不等于完整行为已验收。用户已将验收从 Luna 改为由 Codex 继续；旧 Luna 交接仅作历史记录。真实向量验收按用户要求暂缓，Windows 暂无环境。此前 18214 证书与 Docker 不可用是用户处理及后续启动前的历史阻塞，当前证据见 [续验记录](continuity-acceptance-resumed-20261011.md#续验更新--2026-10-12)。

| 总目标 | 当前源码入口 | 仍需取得的完成证据 |
| --- | --- | --- |
| 文件、光标、滚动恢复 | [continuity.js](../../internal/server/web/continuity.js)、[file-autosave.js](../../internal/server/web/file-autosave.js) | 重开、跨标签分支、同名不同来源、配额/崩溃、陈旧回调隔离；恢复后的正文与位置读回 |
| 会话草稿、附件、目录现场 | [app.js](../../internal/server/web/app.js)、[continuity.js](../../internal/server/web/continuity.js) | 关闭所有标签后恢复，附件身份与来源正确；恢复不发送；工作区切换互不覆盖 |
| 星图镜头与来源状态 | [starmap.js](../../internal/server/web/starmap/starmap.js) | 跨标签/锁屏/来源更新后镜头与选择稳定，隐藏来源不泄露；动画开关有效 |
| 自动保存、断网、冲突 | [file-autosave.js](../../internal/server/web/file-autosave.js) | 实际保存、断网保留、409暂停与合并、切文件延迟响应、长时编辑；服务器与本地状态分开核对 |
| Markdown正文与资源版本 | [markdown_history.go](../../internal/server/markdown_history.go)、[markdown_restore.go](../../internal/server/markdown_restore.go) | 正文/资源变化归档、无变更去重、恢复预览与409、外部修改检测、SSH资源独立读回 |
| 历史导入、保留与清理 | [markdown_manage.go](../../internal/server/markdown_manage.go)、[markdown-history-manager.js](../../internal/server/web/markdown-history-manager.js) | ZIP摘要与拒绝路径、当前基线不被旧备份覆盖、编号不复用、策略竞争与保护引用对象；先备份 |
| 恢复存储管理 | [recovery-transfer.js](../../internal/server/web/recovery-transfer.js)、[recovery-manager.js](../../internal/server/web/recovery-manager.js) | 预览/归档/撤销/显式永久清除，事务竞争；撤销备份保留期只清理该类记录 |
| 本地/SSH真实联调 | [ssh_continuity_live_test.go](../../internal/server/ssh_continuity_live_test.go)、[sources.go](../../internal/server/sources.go) | 在明确临时目录执行与独立SFTP读回；SSH浏览、权限、断网及工作区/文档/缓存不同服务器路径 |
| 输入与输出、成果和证据 | [task_outcome.go](../../internal/server/task_outcome.go)、[task-outcome.js](../../internal/server/web/task-outcome.js) | 有真实附件/插话/回复/成果的会话，运行中分页快照一致，证据来源与下载可追溯 |
| 发布记录 | [task_release_receipts.go](../../internal/server/task_release_receipts.go) | 导入预览、重复摘要、陈旧快照、持久化失败；操作者记录不能冒充远端核验 |
| 审批解释、范围、到期、撤销、同步 | [approval_policy.go](../../internal/server/approval_policy.go)、[approval_rules.go](../../internal/server/approval_policy.go)、[approval_receipts.go](../../internal/server/approval_receipts.go) | 精确授权匹配、作用域隔离、过期/撤销/并发、跨会话与标签即时切模式；结束撤销临时规则并恢复原模式 |
| 连接与插件能力 | [capabilities.go](../../internal/server/capabilities.go)、[capabilities.js](../../internal/server/web/capabilities.js) | 人工执行真实能力检查、插件实际调用；锁定停读/解锁重读，发现能力不等于执行成功 |
| 渐进索引与覆盖 | [knowledge_progressive.go](../../internal/server/knowledge_index_policy.go)、[knowledge_remote_progressive.go](../../internal/server/knowledge_remote.go)、[knowledge_index_policy.go](../../internal/server/knowledge_index_policy.go) | 大目录分批续扫、进程重启、来源变更/禁用/权限失败；部分覆盖不能标完整，增量更新不能重排全图 |
| 原文、关键词与向量混合检索 | [knowledge_documents.go](../../internal/server/knowledge_documents.go)、[knowledge_hybrid.go](../../internal/server/knowledge_documents.go)、[knowledge_embeddings.go](../../internal/server/knowledge_vectors.go) | 原文定位/内容指纹/远程续查；真实embedding按用户要求暂缓，不以关键词降级或夹具证明向量完成 |
| 代码关系可信度、可选语言服务 | [knowledge_code.go](../../internal/server/knowledge_code.go)、[knowledge_go_types.go](../../internal/server/knowledge_go_types.go) | AST候选、未解析与类型绑定明确区别；可选服务当前仅go-types，失败保留候选，不是通用LSP或运行调用证明 |
| 节点间证据路径 | [knowledge_paths.go](../../internal/server/knowledge_map.go)、[starmap.js](../../internal/server/web/starmap/starmap.js) | 同快照/模式/工作区、方向与反向、结构边规则、深度/节点限制、来源跳转；未找到不等于无真实联系 |
| 知识变化时间线 | [knowledge_timeline.go](../../internal/server/knowledge_timeline.go)、[starmap-timeline.js](../../internal/server/web/starmap/starmap-timeline.js) | 两个历史索引与覆盖证据、容量淘汰后选择/对比一致、存储失败；索引移除不等于文件删除，不推断语义演变 |
| 配色、动效、文档与发布 | [任务账本](../tasks/aide-continuity-knowledge-20261009.json)、[Codex续验记录](continuity-acceptance-resumed-20261011.md) | 系统 Safari 明暗主题/窄屏/键盘/性能、最新 SHA full 及逐项证据、release-check 和部署/回滚/资产摘要 |

### 2026-10-13 手动压缩进度补记

- 复核发现手动“压缩”此前只在前端显示开始提示，后端分批摘要过程只有自动压缩会持续发布。现手动与自动流程共用会话级压缩进度记录；手动路径逐批报告 map/reduce 当前批次，随后报告折叠保存、失败或完成前后估算。模型密钥读取失败会在建立压缩锁之前返回，避免遗留“压缩中”状态。
- 网络隔离 Go 定向回归 PASS：`TestManualCompactionPublishesLiveProgressAndTokenEstimates` 在第一批模型请求暂停时读回进度接口，再校验保存完成后的 token 估算；同批自动生命周期与分批摘要回归亦 PASS（1.254s）。`node --check internal/server/web/app.js`、`git diff --check` PASS。
- 隔离候选 18219 已同步当前 28 个变更并由 `start.command` 重建，指纹 `bda1ad77c3a7bad747c217307cdbb832b094860e7dfb17d2ab4ca82bebca6258`；容器 healthy，healthz `status=ok`，首页与静态资源引用可读。完整性状态为 `degraded`，只读比较确认是该候选持久卷内保留的旧二进制基线与新构建不一致；未重置基线或清理卷。
- Safari 仍停在系统 localhost 证书拦截页。按电脑控制规则该拦截必须由用户亲自处理，代理不能继续越过；当前手动压缩 UI 验收与 push 未完成。

### 2026-10-13 当前复核补记

- 在当前工作树运行代码关系、路径探索及知识时间线 10 项定向 Go race 回归：`PASS`（5.356s，Docker `--network none`）。证据分别追加至 `knowledge-code-confidence-20261009.json`、`knowledge-path-exploration-20261009.json` 与 `knowledge-timeline-20261009.json`。这只证明本机代码回归，不覆盖 SSH、当前系统浏览器产品页或大规模索引性能。
- 2026-10-13 当前工作树重新运行隔离双服务器 SSH/SFTP 连续性验收：`AIDE_SSH_REPEAT=1 ... bash scripts/test-ssh-workspace.sh` 在 race 模式下通过（14.508s），覆盖 workspace、自动系统文档与独立 Server B 的读写、Markdown 正文和嵌入资源历史去重/冲突拒绝/恢复读回、token 记忆远端往返、来源目录操作、原文检索、时间线与进程重启后的渐进覆盖续扫。测试输入哈希前后相同；临时容器和 internal 网络由脚本清理。收据及SHA见[SSH任务记录](../tasks/ssh-continuity-integration-20261009.json)。这缩小了 fixture 双服务器实现回归缺口，不替代实际用户SSH主机和系统Safari联调。
- Safari AX 复核 `https://localhost:18219` 仍停留在 Safari 自身的“此连接非私人连接”拦截页，UI 测试尚未开始。用户曾授权代理处理证书，但电脑控制规则不允许代理绕过安全警告；需要用户在系统 Safari 手动处理后才能继续该候选交互验收。
- Markdown 模板图标候选已包含在同一 18219 实例，`start.command` vet/build 与容器 health 通过；工具栏 26 项、悬浮说明、选区插入、预览渲染及窄屏滚动的系统 Safari 证据仍缺，尚未 push。

### 2026-10-13 后续检查点校正

- 上两条记录的是其写入时状态。之后手动压缩观测、长输出渐进渲染及 Markdown 模板图标实现已分别推送至 `origin/main`；相关检查点包括 `c4cda426`、`df780ce`、`456643b`、`42f7f47` 与 `20f1208`。当前 Safari 交互验收仍未完成。
- 当前系统 Safari 地址为 `https://localhost:18220`，显示系统生成的“此连接非私人连接”告警。用户已授权代理处理本机候选证书，但当前电脑控制安全规则仍要求证书例外由用户在系统浏览器处理；本轮未点击绕过。18220 的模板工具栏画面、插入、预览和窄屏操作尚未验收。
- 当前 `main` 与 `origin/main` 同步；本轮剩余工作树差异限于文档和任务账本，尚需经过文档门禁后另行提交。全仓 race 15 分钟超时仍是失败状态，不受上述阶段推送影响。

### 2026-10-13 大目录预算性能量测

- 将本地目录索引边界回归扩大到预算上限附近：单来源、预算 4,000 时完整索引 3,800 个平坦目录文件，race 测试记录扫描 1.385 秒（约 2,744 文件/秒）；物理目录含 10,000 个文件时，索引到 4,000 后在 1.739 秒结束（约 2,300 个已索引文件/秒），来源保持 `partial` 且 `directory_entries` 明确说明受目录枚举预算截断。两个测试在禁网 `aide:local` Docker 内以 `-race` 通过（7.238 秒）。
- 这是当前 Go 本地快照路径、单个隔离 workspace、少量内容的重复性基准，不代表生产多来源预算拆分、浏览器星图绘制性能、持续增量扫描或网络来源性能。Safari 中大目录覆盖状态仍待验收；真实 SSH/FTP 服务端和更大库仍是独立缺口。
- 系统 Safari 当前 9999 新标签显示 Aide 的“已锁屏”界面，未改动锁态、现有会话或 Markdown 草稿；因此本轮没有把手动压缩动效或大目录星图 UI 记为通过。

### 2026-10-14 本地索引预算上调后的进程重启续扫

- 修复本地索引游标身份：仅调整文件／目录预算不再使已加密保存的游标失效；新进程恢复后扩大目录容量并沿现有目录偏移继续扫描。索引范围、深度、优先路径、来源身份或代码视图仍改变发现语义，继续要求新游标。
- Docker Go 定向测试 `TestKnowledgeLocalRestartAPI` PASS（1.116s）：从50文件预算生成部分检查点，创建新 `App` 进程，将预算提高到200后读回索引节点数确实增加且未超120个夹具；随后缩窄为单文件范围，确认旧范围节点未泄漏。此前本轮 `TestKnowledge` 全组 PASS（18.987s），但早于本补充的进程重启预算场景。
- 本条是本地服务持久游标回归，不是 Safari UI 证据。新隔离候选在 Safari 触发证书警告；没有绕过警告，浏览器预算设置流程仍待验收。相关代码推送状态应以远端 `main` 和后续提交为准。

**明确边界**：跨设备恢复是显式JSON导入且需匹配工作区身份，未实现任意路径自动映射；单文档ZIP不是服务数据卷灾备；Go类型绑定不是所有语言的语言服务器；真实向量检索和Windows目前未验收。源码交付不能将这些项勾成全目标完成。

### 当前复核检查点 · 2026-10-12

- 用户指南、架构、Markdown、插件协议、密钥安全、星图与工业长对话说明已按当前源码候选更新；英文目录覆盖运行时翻译调用、HTML 国际化属性和插件 `settingsSchema` 标签。`node scripts/test_i18n.cjs`、`python3 scripts/check_docs.py`（187 Markdown / 536 本地链接）及 `git diff --check` 通过。该结果只证明文档/静态国际化检查。
- 当前工作树已于 2026-10-12 通过完整门禁（38 项，含 Go race/vet），源码指纹 `cacbf4495fb88d3a68494290f4e122d99341e0adc460b54bf78398cde93b0e5b`；系统 Safari 在重建后的 localhost:9999 桌面页完成 Markdown 单行工具栏及表格插入/实时预览检查。证据和边界见续验记录。
- Safari 当前候选未取得窄屏、精确 caret 和媒体插入证据；长输出折叠行为也不等同于长会话连续运行验收。工作树仍有多个未提交功能批次，基线提交 `f5c298d` 与 `origin/main` 一致。推送和 Release 状态另行记录。
- 用户切换由 Codex 继续验收。真实向量保持暂缓；Windows 保持 NOT_RUN。静态检查、full 回归和局部 Safari 交互均不等于所有工作流完成。

## 开发交接检查点（2026-10-10）

用户将后续验收交给 Luna，要求本批开发和文档推送。新增 Markdown 历史导入、保留策略、未引用对象清理、恢复范围归档/撤销及永久清除撤销备份，代码和交互入口已写入。JS语法和Docker Go编译通过；新功能真实行为、系统Safari、SSH和full均未验收。上一轮归档full的Go race/vet超出600秒，保留失败日志，不按PASS处理。详细步骤、源代码与仍存在的开发边界见[Luna交接](luna-acceptance-handoff-20261010.md)。本批未部署9999、未release。下文是此前提交的历史证据。

## 前一批检查点（2026-10-10）

- 已推送并核对远端 `main`：`5db4e6672399a01c3972ff2c5b8c235b671990c1`。包含关闭页面后的会话草稿分支、轨迹中的“输入与输出”总览及设置顺序；生产9999未部署此批，未release。
- 本批 full：38项命令全部exit0，含Docker Go race/vet；指纹 `873f169db42ef5733c20e079f85b74f804d1fe522e371f4786ffa566e49dc465`，收据 `20261010T053253364772Z`。此前运行期间源码变化的失败收据不用于此结论。
- 原生Safari18211已验证关闭所有候选页后保留两个会话文字分支、显式恢复不发送、附件恢复及正文中间光标恢复。“输入与输出”总览/详情切换使用历史接口夹具，未冒称真实模型回复验收。
- 恢复导入、默认跳过冲突、显式替换与原子撤销已实现，Safari证据见本文后续章节。下文“尚无导入”为早期检查点；当前仍缺保留期、可恢复清理、真实配额/崩溃和跨设备消费者验收。
- 文件草稿恢复相同内容后继续编辑丢失旧分支已由源回归复现并修复；当前候选已通过start.command启动18211，定向回归通过。其新一轮full仍运行，系统Safari因Mac锁定待验收。
- 按用户要求每完成一步更新账本，分别记录实现、回归、系统浏览器、推送、部署与发布。整体约80%仅是工程工作量粗估，不是12项工作流通过率；这些工作流均仍有明确未验收范围。

## 本地恢复记录整体统计与导出候选

设置 → 文件查看与渲染新增本地恢复存储：同源IndexedDB记录数量、按工作区/类型的序列化占用及浏览器使用/配额估算。关闭恢复开关仍可查看既有记录。只读JSON导出标记格式与schema，记录最多64MiB，失败不删除或部分导出。可能含未发送文字及文件草稿，不发送服务器或第三方；不读取模型配置或配置凭据，不含其他打开标签页独有即时sessionStorage；用户草稿若自行包含敏感文字，仍会被导出。尚无导入、保留期、跨设备恢复或自动清理。

定向continuity-isolation回归实际PASS：分组统计、关闭恢复时导出、事务前后记录不变、坏键拒绝并保留、配额接口不可用、直接下载、锁定中返回不下载、设置内容移除后不下载。VM/内存IndexedDB测试不代替Safari或真实浏览器配额验收。

隔离start.command已启动18211，进程与候选二进制摘要均为e703f1ad215dfafbbd848e4dc4a40db24f4c82aa9871a8487398a0edf69977a7；保留aide.before-recovery-manager回滚备份；生产9999未替换。此前Mac锁定阻碍已在本轮解锁后解除。原生Safari实际统计35条共享记录、9个分组，序列化大小0.02MiB；浏览器同源使用/配额估算另列为0.35/78643.20MiB。直接下载JSON独立校验格式aide-local-recovery、schema 1、35个唯一记录键及分组数量一致，文件23080字节，SHA-256 d56320f616d6b3e04b52cabd9d5ae5d6f9bf82d998984ae5f6ac26900131f879。专业配色浅/深色及390×844窄屏检查通过；恢复专业配色跟随系统、退出响应式模式，关闭本轮临时标签页，原6个标签页保留，候选原草稿及附件仍在。截图、下载校验收据位于.agent-state/continuity-runtime/recovery-storage-*。首轮full因沙箱无法访问Docker失败，失败日志保留；重跑37项PASS，含Go race/vet。此批按既有授权准备提交并推送，正式发布及余下验收仍待完成。

总目标仍进行中，12项工作流均不能按完整范围标记完成。当前证据优先于任务账本中较早的阶段摘要；历史失败及修复记录保留。

## 当前基线

新增实际模型跨会话审批验收见 [跨会话审批记录](approval-cross-session-20261010.md)：精确记忆匹配和原策略恢复已确认，范围限制单独记录。

- 接手基线：`78bbf406ce2403e9c6093f74fe5182f10c3d08c0`。用户随后要求先推送功能批次，源码/测试/归档提案和文档已通过提交8070c0c推送origin/main；推送结果见[功能批次交接](function-batch-20261010.md)，正式发布与其余验收继续。
- 星图最终修复 full：36项 PASS，Go race/vet通过；收据 `20261010T011324648367Z`，源码指纹 `7f2a30689e7d906b930d0733f3ef1a323290772e17eb9e2bfdf0226842e09da9`。随后提交范围格式检查修复了测试脚本行尾空格，并为jsPDF官方原包许可证注释设置单文件空格检查豁免；推送前全量重跑36项PASS、Go race/vet退出0，收据20261010T012418170337Z，指纹783ed132f9fa5e1a9dbc7d6ba944076fbec28c9dc992c77d4d261aa7dc26123b。历史收据保留于下文。
- 服务：隔离18211保留；按用户明确要求运行项目start.command，实际9999已重建为当前已通过full的源码。保留镜像aide:before-live-acceptance-20261010用于回退。UI证据采用系统Safari。
- 原始日志和截图位于忽略目录；逐项结果保存在[总任务账本](../tasks/aide-continuity-knowledge-20261009.json)的 `current_checkpoint_20261010`。

类型绑定旧AST诊断修复已通过定向race、重建候选（start.command）API及系统Safari日志复验；最新 full 已覆盖星图来源覆盖状态 JS/CSS 及新增检查；该界面同时通过重建和系统 Safari 验收。回归不替代未完成的逐项产品验收。

## 逐项覆盖与缺口

| 原始工作流 | 当前证据定位 | 尚未满足的范围 |
| --- | --- | --- |
| 工作现场恢复 | chat_refresh_browser, workspace_scene_fix, file_scroll_recovery, file_workspace_isolation_browser, sky_workspace_default_fix, ssh_workspace_recovery_browser | 本地与隔离SSH草稿/目录恢复已有Safari证据；精确星图镜头与相位、标签页隔离和首次503恢复已有Safari证据（sky_recovery）；隔离SSH同文件关闭标签后的双草稿选择和精确光标/滚动已补验（ssh_closed_file_branches_system_browser_20261010）；浏览器强制退出、容量管理与Windows仍缺验收。 |
| 保存状态与冲突 | autosave_conflict_browser, offline_save_browser, ssh_browser_save_conflict, ssh_autosave_assets_browser, history_autosave_lifecycle_fix | 本地合并、服务中断重试与SSH保存已验证；修复后的SSH历史恢复及立即自动保存已由Safari和远端读回复验（ssh_history_postfix_system_browser）；物理网络中断仍未测。 |
| Markdown 历史闭环 | history_assets_browser, ssh_autosave_assets_browser, history_autosave_lifecycle_fix | 本地/SSH SVG外部变更与整版恢复有读回证据；本地CSV、draw.io源文件和ZIP附件外部更新/整版恢复/去重已通过Safari与SHA256读回；本地draw.io实际插入/再次编辑/SVG嵌入XML/资源独立变更/历史恢复渲染及SHA256读回通过（drawio_embed_system_browser）；SSH图表编辑、其他类型和备份管理未全部覆盖。 |
| 真实环境验收 | lock_browser, lock_entry_fix, ssh_workspace_recovery_browser, windows_acceptance, approval_cross_session_real_20261010 | Safari锁态同步与点击解锁、隔离SSH及实际9999跨会话精确命令审批已有证据；键盘锁入口、长时间使用和其余远程边界未完整验证；Windows not_run。 |
| 任务成果舱 | outcome_system_browser_download | 真实模型本地文件任务的系统应用回执、S编号原文和JSON下载已通过Safari（outcome_system_receipts）；运行中跨页快照一致性和发布成果卡未验收。 |
| 审批与授权管理 | approval_management_browser, approval_cross_session_real_20261010 | 实际9999真实模型精确命令记住、跨会话匹配、单条撤销及手动→辅助跨标签同步通过；SSH作用域、执行中到期/并发变化和反向同步仍待实际验收。 |
| 连接能力仪表 | capabilities_browser | 本地目录及解析器导入已查；当前时间插件宿主实际执行及SSH根目录通过/中断失败/恢复通过已有证据；Go模型派发、其他插件、写权限与真实提供商连接仍未闭环。 |
| 渐进索引 | local_cursor_persistence, shared_catalogue_checkpoint, progressive_over1000_browser | 本地进程重启续扫及Safari超过1000节点增量加载已验证；来源按钮覆盖状态可见性及自动扫描完成切换已通过Safari（coverage_visible_system_browser）；大库性能、远程大目录及真实FTP/FTPS/HTTP/SMB/MCP来源语义仍需验收。 |
| 混合检索 | document_continuation_checkpoint, knowledge-hybrid-retrieval-20261009 | Safari原文和关键词RAG续查通过；向量真实提供商及远程全文检索未完整验证。 |
| 代码关系可信度 | code_path_browser, knowledge-language-service-20261009 | Safari完整两包Go样例4条类型绑定、2条动态未解析及L12跳转通过；旧AST诊断修复定向race通过，候选Safari/API复验及当前full通过；第三方依赖工程、SSH和其他语言仍缺证据。 |
| 星图路径探索 | code_path_browser, knowledge-path-exploration-20261009 | Safari单跳与本地两跳代码候选路径、方向标识、L4源码跳转及外部修改失效已查；完整业务链、报告到来源段落、SSH和主题/响应式尚未全部验收。 |
| 知识时光 | knowledge-timeline-20261009, ssh-continuity-integration-20261009 | API及旧组件增改比较有证据；系统Safari本地新增/修改/移除与前后原文、32条保留和淘汰显示已通过；SSH浏览器、主题/窄屏、存储故障及性能仍缺证据；不把索引观察冒称语义结论变化。 |

## 验收边界与后续顺序

1. 本轮已完成系统Safari本地知识历史新增、修改、移除及前后原文比较，记录与截图见总账本 `timeline_system_browser`；SSH及其他边界继续验收。
2. SSH历史恢复自动保存开关已补验；继续精确星图镜头恢复、键盘锁入口及响应式/主题。
3. 有可用授权模型配置后验证真实审批、向量检索和成果证据。用户在2026-10-10改为授权直接在实际运行环境验收；不再复制模型配置到18211。真实模型审批初验与发现问题见下文，向量及完整编排仍待验收。
4. 测量大库滚动/输入与持续打开，补来源适配和完整工程代码路径验证。用户确认没有Windows环境，真实Windows验收保持 `not_run`。
5. 范围内文件归属/diff审阅及文档完成后，按仓库门禁提交、全量检查、发布和部署。回归通过、源码推送、Release附件与生产激活分别记录。

记忆神经可视化按用户要求已归档为备用提案，普通项目记忆和已有数据保留；见[归档说明](../proposals/memory-neural-20261010/README.md)。

完整门禁句柄82161已终止，exit0；输出 `.agent-state/coverage-full-output-20261010.txt` 与 full 收据均确认36项 PASS。

## 插件宿主实际执行补充

在隔离18211容器的 Node24.21.0 中，以仓库实际 `plugin_host.js` call 协议调用随候选挂载的 `current-time/get_current_datetime`：Asia/Shanghai 返回真实时间及ISO周；无效时区返回 `ok:false`。临时结果文件已移除，无模型和凭据调用。收据 `.agent-state/continuity-runtime/plugin-current-time-execution-20261010.json`。此项验证插件宿主与该工具，不覆盖模型编排、Go派发入口或所有插件；能力仪表的入口读取检查仍维持原范围。

## 多跳路径系统 Safari 补充

隔离18211实际新增 Go 三层样例：Entry→Middle→Leaf 查询返回两步，逐条显示静态名称候选及L3:37/L4:38；第二关系源链接打开只读文件并选中L4。默认反向未找到，勾选逆向后返回两条“逆向探索”证据。外部编辑移除Middle→Leaf后，自动同步连接259→258并清空旧路径，提示重新查询。截图与收据 `.agent-state/continuity-runtime/path-multihop-receipt-20261010.json`；样例归档到索引外，临时标签关闭，原草稿附件保留。此证据补齐本地候选多跳/方向/行跳转/失效，不覆盖SSH、完整业务链或性能。关闭类型分析时跨包main→Build未找到；保留该范围限制。

## SSH 能力检查系统 Safari 补充（2026-10-10）

隔离18211配置内部网络中的真实OpenSSH测试来源。系统Safari点击检查：根目录读取通过196ms；停止测试服务器后重新检查失败213ms，旧通过结果被替换；同一服务器恢复后检查通过255ms，无需刷新。三次界面均明确配置可写不代表写权限已验证。收据 `.agent-state/continuity-runtime/capabilities-ssh-receipt-20261010.json`，截图 `capabilities-ssh-pass-safari-20261010.png`、`capabilities-ssh-failed-safari-20261010.png`、`capabilities-ssh-recovered-safari-20261010.png` 均在同目录。临时来源和凭据已移除并核对，原来源身份保留，内部测试服务器及网络已清理。此项不覆盖WAN、物理丢包、所有子目录权限或写操作。

## 实际运行环境真实模型审批补充（2026-10-10）

用户授权直接在实际环境运行，未复制模型配置、会话或SSH凭据。系统Safari在9999（0.1.17.0-RC2）新建验收会话#39：一次`pwd`实际执行exit0，无人工按钮；新建`.cache/aide/approval-live-20261010.txt`经独立模型审核批准、`applied:true`，未点击人工审批。原容器读回28字节，SHA-256 `b8c95b6f886c9614ca7f7a1125b5111fa77364525e8bf0bd3bfc90864637dd9d`，精确匹配样例。测试会话和文件保留作证据，未调整生产设置。收据 `.agent-state/continuity-runtime/production-approval-receipt-20261010.json`，截图 `production-approval-applied-safari-20261010.png`。

发现两个未闭环问题：模型在提案批准之前反复读回并保留“未落盘”的过时结论；界面在后端已完成之后仍显示“辅助审批中”，刷新才修正。当前源码`app.js`轮询已增加审核中及批准待应用状态，相关VM覆盖批准、手动交接、临时读取失败，均通过；修复后系统Safari复验仍待完成。已构建并以start.command启动隔离候选，但模拟审核记录启动后会被正常降级为手动确认，不能作为审核中自动同步通过证据。当前9999未升级；旧36项full收据不能用于这次新增源码修复的发布。跨会话、记忆规则、向量模型和真实成果舱仍未完成验收。

### 待审批读回和系统应用回执修复

- 新文件提案未应用时，`read_file` 返回明确的待审批状态，不伪装成真实文件读取，也不返回提案内容冒充磁盘字节；提示本轮结束后审批，避免重复读取和绕过审批。
- 独立审核结束后追加 `file_application_receipt` 步骤，保留模型原回复和执行时间顺序。仅在绑定工作区仍相同且为本地环境时实际读回、比较完整内容并记录字节数及 SHA-256；发生外部变更或读回错误则回执失败。待人工审批、工作区切换和远程环境不声明本地验证成功。
- `TestAssistedApprovalNewFiles|TestReviewedFileResult` 定向 Go race PASS（已缓存官方 Go 容器、`--pull never --network none`）。涵盖待审批、应用成功、内容变化、工作区切换及回执去重。
- 系统 Safari /18211：本机无凭据模拟 provider 延迟独立审核16秒，页面显示“辅助审批中，无需操作”，之后不刷新、不点击审批自动完成；系统回执实际读回18字节，SHA-256 `2ae92ac843de4b23ba5d3a9d9040f4c2004d1219136771f4e7ce002a02d35f5f`。
- 模拟会话44：`ed4ed33ee0bb0dbe4108500ed217c091`，run `50c913255426cf7d7f6d5b38c70b3d49`。两个模拟会话43/44已可恢复归档；模拟器随候选停止，候选原模型配置与原先不存在的审批配置已恢复，通过 `start.command` 重启。原会话42草稿仍保留。
- 收据 `.agent-state/continuity-runtime/review-receipt-browser-20261010.json`、等待/完成 Safari 截图保存。本次仅证明候选前后端衔接，不替代生产真实 provider 修复后验收。生产9999仍未替换，向量真实 provider 验收尚缺。
- 新 full 已启动（handle74612），未结束前不记录 PASS；此前 full 不覆盖本次新增后端回执及工具语义变化。

复验结果：新 full 已结束，36项全部PASS，Go race/vet退出0；收据时间 `20261010T000112159183Z`，指纹 `9c6ef98e704c88bc665fb38134a84ebef40ab11f279a36a04b267b62deb7dd2f`，日志 `.agent-state/verify-20261010T000112159183Z.log`。仍不替代真实模型修复后验收与其他逐项缺口。

清理复核：初次恢复的是旧 `data/settings.json`，API确认模拟模型仍在，因此随后修正到实际 `data/config/settings.json` 的模型字段；再次通过 `start.command` 重启并确认 API 为 `baseURL=http://127.0.0.1:1`、model为空、审批enabled=false。模拟器进程已随容器停止退出137，三个临时Safari标签页关闭，原会话42草稿及note-037附件恢复。浏览器刷新曾恢复共享记录中的模拟会话44，已重新选择原会话42；此观察不证明跨标签页工作现场隔离已完成。

## 标签页工作现场隔离修复与复验

共享 IndexedDB 的 scene/workbench 会被其他标签页最后一次选择覆盖。现在聊天草稿和会话/目录现场先写入当前浏览上下文的 sessionStorage，刷新优先恢复本页快照；首次打开新页才使用共享 IndexedDB 兜底。空快照也固定到本页；异步兜底读取不得覆盖途中产生的新编辑。文件自动保存与服务器保存流程保持原有接口。

- VM：工作区隔离、双页不同草稿及附件结构、刷新、opener 初始副本、空现场、读取竞态、关闭恢复开关和2 MiB上限均通过。
- 原生 Safari /18211：A会话45未发送草稿与index-resume-acceptance目录，B会话46另一草稿与recovery-isolation-b目录；先刷新B再切回刷新A，两页各自保持会话、草稿和目录。无模型请求。两页已关闭，测试会话可恢复归档，原42草稿及note-037附件仍在。
- 收据 `.agent-state/continuity-runtime/tab-recovery-browser-20261010.json`，截图 `tab-recovery-A-safari-20261010.png`、`tab-recovery-B-safari-20261010.png`。
- 此次浏览器测试没有为测试草稿新增附件；附件结构仅VM覆盖。关闭全部标签页后多分支恢复、容量淘汰、Windows和长时稳定性未验收。首开新页依然从共享记录恢复最近现场，不把本次修复称为完整多分支草稿管理。
- 候选以start.command启动；生产9999未替换。本次新增源码后旧full指纹失效，新full正在运行。

实际环境只读核对：9999 的 embedding-policy 返回200，enabled=false、model为空、hasKey=false。未读取输出密钥、未复制配置或修改设置。真实向量provider验收为NOT_RUN，等待用户在Aide配置服务及模型；收据 `.agent-state/continuity-runtime/production-embedding-config-20261010.json`。

标签页修复后的full已完成：36项全部PASS，Go race/vet退出0，收据时间20261010T001752317315Z，指纹91a364ad912b6bdfa014d7ad35586a7215afeaa04fa30c845ce4c3f1211a1050。此历史收据覆盖当时源码，不替代后续改动及其余产品范围。

## 项目 start.command 实际环境复验

按用户2026-10-10要求运行项目根目录start.command，源码标签59fd0da04b69233b41c8e79f2f7a321fbaf4920b33643aee09696679214c4014，镜像sha256:1d07a5dd064623e8f8f7edec60f77e8c86fec1ae8d063192c377352a588c233e，启动退出0。旧镜像保留为aide:before-live-acceptance-20261010，数据、模型保险库与审批配置没有复制或重置。此为用户要求的实际环境启动，不代表正式发布门禁完成。

系统Safari在9999创建真实模型会话40，run eb35b2ef2a9aa828276844d337cff705：write_file提案后read_file返回待审批元信息，模型不再反复读取；独立模型批准后，页面无需刷新自动completed，并显示系统应用回执。独立磁盘读回30字节，内容精确为AIDE_POSTREVIEW_REAL_20261010加换行，SHA-256 86f1af7d059bfdf3d0a65de42d66d770ccc35aa9f128f2a437febb3e113aeb6a。未点任何人工审批按钮。仅覆盖一次本地文件，跨会话记忆规则、SSH及全局切换仍缺验收。收据production-postfix-approval-20261010.json及production-postfix-receipt-safari-20261010.png位于.agent-state/continuity-runtime。

同一真实任务成果舱：原始工具参数/返回、模型审批依据和应用记录可见；导出JSON真实下载4023字节，SHA-256 6a78683afbae9289cc03a45b84c4c9dd702560396b1be0956f1010f9d05dedb2。exportScope明确不含原始证据。发现系统应用回执未纳入成果舱独立证据/导出，继续修复；不能将本次真实任务验收等同整个成果舱完成。收据production-real-outcome-20261010.json和production-outcome-evidence-safari-20261010.png同目录。

启动后API再次确认对话模型deepseek-flash及辅助审批enabled=true；embedding-policy仍enabled=false/model为空/hasKey=false。已有对话模型设置并不等于已配置embedding。真实向量provider尚未运行。临时实际验收标签关闭，原18211会话42草稿与附件仍在；实际会话40和测试文件保留作为可追溯证据。

## 成果舱最终应用证据补齐

源码已加入系统回执投影和S编号原始证据，snapshot复制Steps，摘要与模型报告分别计数；task-outcome.js独立区及JSON导出收录回执。TestTaskOutcome定向Go race通过4.007秒，JS语法及i18n回归通过。使用项目start.command重建实际9999退出0，未改模型/审批设置或凭据。

原生Safari打开既有真实模型任务40：S0002展开显示30字节实际读回，原始证据标明Aide/file_application_receipt；导出JSON4708字节，摘要systemReceipts=1、verificationReports=0，SHA-256 b7686477fa9bc92399f469213fd312456270448ec47216ab412d145aa24f8003。收据.agent-state/continuity-runtime/outcome-system-receipt-20261010.json，截图outcome-system-receipt-safari-20261010.png。临时标签关闭、原18211草稿保留。此处只复验已有持久化真实任务，失败/待人工/远程状态为Go覆盖而非Safari证据；运行中多分页快照及发布记录继续未验收。新full已完成：36项全部PASS，Go race/vet退出0；时间20261010T003711950608Z，指纹ac7642295583c89f9f0ac6c8e709607b497fb6cb920441bb6db1497a7b0064ee，日志.agent-state/verify-20261010T003711950608Z.log。仍不替代上述未验收范围。

## 星图恢复与瞬时失败补充（2026-10-10）

星图改用AideContinuity.readTab/writeTab，保留新页共享回退并隔离已有标签的镜头。现有starmap-workspace-scene回归增加动画目标/滚轮目标、精确镜头/相位/面板滚动、消失星域上级回退与初次失败重试，均为source VM PASS；continuity-isolation PASS。

首候选实际9999原生Safari：刷新前后yaw=0.14368155211480363、pitch=0.1670673076923077、zoom=0.5、skyTime=7337077、driftTime=7289471、搜索面板scrollTop=102完全一致，动效关闭。随后双标签试验真实复现首次updates请求503，自动增量同步绕过恢复、recoveryScopeLoaded为空和默认镜头。已修复pollLive在未恢复工作区时重试load，而不直接应用增量。

最终候选经start.command重建exit0，source_sha=9cee0caa93096bfe33e523334f543f23ca3c983abf66b6ef5ef912d6982f123d，image=sha256:7fd1027ac8676e51dfa670f81e1f65ab42621a02b1d21ce6e834c334bb9e5e56。解锁后原生Safari完成复验：B归位后A刷新，yaw=0.1510574018126888、pitch=0.2153846153846154、zoom=1.2712491503214047、skyTime/driftTime=104470完全匹配A刷新前；动效与红外均关闭。B随后刷新真实出现首次updates请求503，自动重试后显示已恢复，镜头为自身归位值0/0.1/1，skyTime=7337077、driftTime=7289471、搜索滚动102、动效/红外关闭，recoveryScopeLoaded=F59ba0de58edd。此次未建立红外开启持久化的独立数值断言，不能据此声称该项完成。

收据.agent-state/continuity-runtime/sky-recovery-20261010.json，AX记录sky-final-before/after及sky-final-b-after-safari-20261010.txt，截图sky-final-after-safari-20261010.png。两个临时实际环境星图标签已关闭，原18211会话42草稿及note-037附件保留。非零详情滚动、嵌套路径、关闭标签后的多分支恢复与容量淘汰仍待浏览器验收，Windows无设备。全量进程4373的36项命令均退出0，但因期间源码指纹变化，门禁最终exit1；最终代码全量重跑76976已完成exit0：36项全部PASS，Go race/vet退出0，源码指纹前后一致；时间20261010T011324648367Z，指纹7f2a30689e7d906b930d0733f3ef1a323290772e17eb9e2bfdf0226842e09da9，日志.agent-state/verify-20261010T011324648367Z.log。这只证明本次全量代码检查，不替代仍缺失的产品验收或正式发布。

## 星图详情正文滚动缺口（2026-10-10）

实际9999、原生Safari：红外开启、动效关闭，选择CONTEXT.md并滚动详情正文。刷新前正文scrollTop=870、外层详情scrollTop=0、搜索面板scrollTop=337；刷新后红外仍开启、选择和搜索保留，但正文scrollTop=0。原因是详情正文独立滚动，已有现场仅保存外层面板。

源码现在额外记录并恢复scroll.detailText；旧现场缺少此字段时回退0，保持version1兼容。starmap-workspace-scene source VM覆盖非零正文滚动及旧快照，已通过。经项目start.command重建实际9999退出0，source_sha=741103c2746475e1e073d5b565c688d0ed31bbce92cb7f60c393c3ab59093a4b。用户解锁后原生Safari实际复验通过：刷新前后详情正文scrollTop=870、外层0、搜索337、infrared=true、animate=false及selected=F00fd3f918b5c完全一致。收据sky-detail-fixed-before/after-safari-20261010.txt与sky-detail-fixed-after-safari-20261010.png位于.agent-state/continuity-runtime。覆盖本次本地详情正文和红外开启刷新恢复，不覆盖嵌套路径。

本次full结束exit0，36项全部PASS，含Go race/vet；时间20261010T015338938460Z，指纹1222cfa1f70dee6bbf92586f9279816e5f032edd0c3cabcd81431fcec2f5e4f7，日志.agent-state/verify-20261010T015338938460Z.log。嵌套路径、关闭全部标签后的多分支恢复、容量淘汰及Windows实际设备仍未验收；本次仅源码推送，不进入正式release。

## 嵌套调用星域刷新恢复（2026-10-10）

用户解锁后，在实际9999、原生Safari通过代码层级结果选择 Commands.cmd_help（C072c217f8209），进入真实调用关系形成的8节点恒星系统；随后使用Safari刷新。刷新前后读取现有页面状态，路径完全一致：全部已索引知识（depth0）→ Commands（depth5，owner Cd2b740afd9b6）→ Commands.cmd_help · 调用单元（depth6，calls C072c217f8209）。codeView=true、selected=C072c217f8209、yaw=0、pitch=0.1、zoom=1、infrared=true、animate=false均一致。页面显示“已恢复上次星图视角与筛选；未自动执行检索或 AI”。

本次无源码修改，验证运行源码741103c2746475e1e073d5b565c688d0ed31bbce92cb7f60c393c3ab59093a4b（提交012194b）。证据为.agent-state/continuity-runtime/sky-nested-recovery-20261010.json、sky-nested-before/after-safari-20261010.txt及sky-nested-after-safari-20261010.png。临时星图标签关闭，原用户工作台标签保留。

此PASS仅覆盖同一标签页中上述真实嵌套路径刷新恢复，镜头为该场景归位数值；非默认镜头已有前次独立验收。关闭全部标签后的多分支恢复、容量淘汰及Windows实机仍未验收。此次仅更新验收文档并推送；沿用源码指纹1222cfa1f70dee6bbf92586f9279816e5f032edd0c3cabcd81431fcec2f5e4f7的36项full PASS，不将文档更新称为正式release。

## 同文件多标签草稿隔离（2026-10-10）

源码复核发现文件编辑器仍使用共享file/file-view恢复记录，与聊天/星图标签页隔离机制不一致。现在文件草稿和光标/滚动位置使用readTab/writeTab；保存或忽略草稿使用removeMatchingTab，仅清除当前页正文匹配的快照，共享记录正文不一致时保留另一页草稿。既有IndexedDB记录继续作为新页首次读取的兼容回退，没有删除用户原有记录。

VM通过同文件A/B不同草稿和位置、过期清理、清理A后B及共享回退仍在。项目start.command重建实际9999退出0，source_sha=20d83db7588f55e1b1f327732a54331725c2976ae17b9810909ebbfdc85235a6。原生Safari打开独立.cache/aide/tab-file-isolation-20261010.txt，自动保存原为关闭且保持不变；A/B分别编辑不同未保存正文，先刷新恢复B再刷新恢复A，各自保持对应正文。随后保存A，刷新B显示“服务器已更新，本地草稿等待合并”；对比窗口同时展示服务器A与本地B，没有静默覆盖。取消对比并仅忽略测试B草稿，两个临时文件标签关闭；原用户标签保留。

证据位于.agent-state/continuity-runtime/file-tab-A-after-safari-20261010.txt、file-tab-B-after-safari-20261010.txt和file-tab-conflict-safari-20261010.txt/.png。验收文件保留在实际工作区.cache/aide中作为独立记录，未修改其他用户文件。此次是本地TXT同文件浏览器链路证据；同文件SSH及Windows仍缺实机验证，关闭全部标签后的分支选择和容量管理尚未完成。新full正在运行，最终状态另行追加。

补充独立磁盘读回：实际绑定工作区测试文件28字节，SHA-256 7c1798266274ae6a17d35a4524a0db15afa2875af7ecc204a6449226d2c5005b，正文精确匹配保存的A。full最终exit0，36项全部PASS（含Go race/vet），时间20261010T021726769602Z，指纹664255c581f8b326651a585492853fb35fd74bc375c56552e3b8033a21038f58，日志.agent-state/verify-20261010T021726769602Z.log。仅源码推送，本次不进入正式release。

## 关闭文件标签后的草稿分支（2026-10-10）

新增工作区/文件隔离的持久分支，不再只保留共享最后写入。恢复提示中多份草稿通过选择器切换；本页快照优先；保存只清除正文匹配的分支，忽略只清除选择项。单份2 MiB、每文件32份/8 MiB序列化预算，超限拒绝新持久写入并提示，不自动淘汰未保存稿。旧记录兼容，开始输入后收起过期恢复提示。

原生Safari实际9999：专用.cache/aide/closed-drafts-20261010.txt分别编辑Alpha与Beta，关闭两页并在新页看到两份选择项；明确选择并恢复Alpha，保存后刷新，Beta仍可对比。对比中服务器为Alpha、本地为Beta。取消并关闭临时页，保留Beta恢复分支，用户原标签未关闭。自动保存保持关闭；未调用模型。磁盘29字节，SHA-256 0c315ee704023feb777ff3fba192845630020099ff44bbeaecf00912f2fc75bb，精确匹配Alpha。证据.agent-state/continuity-runtime/closed-file-branches-safari-20261010.txt/.png。

容量拒绝、工作区隔离、匹配保存和逐项忽略通过VM；不等同于实际浏览器配额耗尽、SSH、Windows或强制退出验收。全局恢复容量管理和聊天/星图关闭标签后的分支管理仍待完成。本轮full和最后提示修复Safari复验状态随后追加。

最后提示修复经start.command再次重建，运行source_sha=0f550e24940bb3e6fdd6c81d2cd2c990d35e59899fefb772b6b1a45d38da6156。Safari明确看到恢复提示后开始输入新标记，旧提示与按钮即时消失，新正文保留；记录file-recovery-banner-input-safari-20261010.txt/.png。临时页关闭，新增测试草稿保留，原有用户页面未关闭。

最终运行源码的新页再次列出Beta及新输入两份分支；切换Beta后按钮从恢复变为对比，正文准确显示Alpha/Beta。截图closed-file-branches-final-safari-20261010.png。前次full时间20261010T023042725408Z的36条命令均exit0，但运行期间源码指纹改变，收据判FAIL；不作为最终门禁证据，已重跑。

最终稳定源码full结束exit0，36项全部PASS，含Go race/vet；时间20261010T023837755925Z，指纹a192f80d44bc3e85c59e5033a5630968dc2848b438d1b1a3bae25d608cc5fd8e，日志.agent-state/verify-20261010T023837755925Z.log。本次只更新实现/文档并推送，不进入正式release，持续目标仍active。


## 成果记录分页一致性补强

本批以 `4403146355153f52f258bf76b1ee39a052b798a2` 为基线，修复运行中任务每次分页重新取快照而混合不同版本的问题。新增完整成果投影指纹和 HTTP 409 校验；前端发现变化时保留已读页，停止追加及导出，并提供显式重新加载。导出分开记录版本一致性与是否全部页加载，保持摘要/原始证据的边界。

- Go 新增 `TestTaskOutcomePaginationSnapshot`：不变版本分页、原有返回变化且日志序号未递增、文件内容变化、任务状态变化、会话改名，以及旧客户端兼容。
- `node scripts/outcome-pagination.test.cjs` 实际 PASS：稳定版本两页导出、HTTP 409、服务返回不同指纹、防止旧新页追加、禁用失效导出、显式重载后清空旧页。该测试使用 VM 模拟 DOM/API。
- 经 `bash start.command` 重建并启动实际 9999。容器健康；源码哈希 `49147a1c8f6d5b58dd90a9094235b9793c5ebda14f9e0852b9c4d567661ad61d`，镜像 `sha256:2dca4d2ce5cee5cefd5c63d398457ebaf9c8f6756f7fa87bc8914f760d509c13`。
- 原生 Safari 实际任务 #41：轨迹 → 成果舱 → 导出；下载文件解析得到 1 条真实执行记录、64 位 snapshot、`consistentSnapshot=true`、`allPagesLoaded=true`。文件 SHA-256 `38138a9e2bb8f1a9e8ca1015d5be0261e46d37f475ddcb2f9178cab82d57eed3`。这是单页真实记录，不能代替运行中多页联调。
- 原生 Safari 专用本机 18213 模拟接口：第一页后推进记录版本，再点击加载更多；实际出现更新提示及禁用的导出按钮；重载后继续分页取得 E0001/E0002，下载解析版本均为 2、两页完整。SHA-256 `5c22887d6d70b47ae5694755891b743ffeb436e116e467c9e6603f2939559a40`。使用真实成果组件和网络 409，但任务/接口为模拟；专用标签页已关闭、服务器已停止，没有修改生产任务。截图/AX/下载收据存 `.agent-state/continuity-runtime/outcome-pagination-*` 与 `outcome-snapshot-production-*`。

本批没有调用付费模型、切换审批保护或复制凭据。真实持续运行的多页长任务、大记录量指纹成本、结构化发布回执仍未验收；总目标保持 active。

先启动的全量收据 `20261010T025405088815Z` 为 FAIL：Go server 测试运行 484.122 秒后返回 `signal: killed`，不能视为通过；该轮过程中还发生格式化/新增测试，不能用于最终指纹门禁。随后针对稳定源码的独立收据另行记录，保留失败日志而不删除。

最终稳定收据 `20261010T025532050610Z`：full PASS，37 个命令全部退出 0，包含 Go race/vet。内容指纹 `9bf65131ae85b602506506afff9366f90e74cb732197dd779c174d0e7402cc74`，日志 `.agent-state/verify-20261010T025532050610Z.log`；验证时基线 HEAD 为 4403146，代码内容以此指纹绑定。该收据不补足上文的真实长任务分页、Windows、向量 provider 或其他剩余产品验收。


## SSH 同文件关闭标签后的草稿分支与位置（2026-10-10）

候选源码 `105089d61c4e0b315313e476cc7fba6bda7f6028` 经隔离实例 `start.command` 重建；运行进程与候选二进制 SHA-256 一致，为 `7827d551dede2bd71148d6d3420392594c95dc927eb54e8033c451849f758905`。18211 连接真实 OpenSSH/SFTP 测试服务，仅 Docker 内部网络可达、无宿主端口；文件路径包含中文和空格。生产9999未调整。

原生 Safari 两个标签分别编辑 Alpha/Beta，自动保存始终关闭；关闭两页后，新页实际提供两份恢复选项。分别明确恢复后，以 Safari 检查器只读读取 textarea：Alpha 光标起止 `101/101`、滚动 `701/0`、3663字符；Beta 为 `191/191`、`1402/0`、3662字符，与关闭前记录一致。恢复两份草稿后服务器仍为原始3629字节，SHA-256 `3209ebad5295b9f8420d107775fa097f52a4280fdb4cb8b776f2925d711ac981`。

显式保存 Beta 后界面显示服务器已保存；独立服务器读回3662字节，SHA-256 `074aa79238412cca8dcd1b1e9b9c6c6e38ac0e7052eed4bdc62449c206388259`，Beta标记存在、Alpha标记不存在。重开仍保留Alpha，提示服务器更新等待合并；对比两侧实际为服务器Beta/本地Alpha，未采用合并或再次保存。

收据 `.agent-state/continuity-runtime/ssh-branches-receipt-20261010.json`；截图为同目录 `ssh-branches-two-options-20261010.png`、`ssh-alpha-position-restored-20261010.png`、`ssh-beta-position-restored-20261010.png`、`ssh-branches-conflict-20261010.png`。测试文件已归档；临时来源、一次性凭据、容器和内部网络已清理，原4个来源逐字段核对不变，原工作台草稿与附件保留。隔离候选保留最新二进制及原备份。

此为SSH同文件双分支/精确位置/显式保存与冲突的系统浏览器证据，不覆盖WAN丢包、Windows、强制浏览器崩溃或真实配额耗尽。本轮无产品源码变动，沿用前节37条稳定源码full收据；文档另行检查。检查器中还观察到页面内联样式CSP拒绝及docx-preview sourcemap 404，未将其归因为草稿故障或声称已修复。

## Markdown 历史备份管理补充（2026-10-10）

新增单文档历史统计及ZIP导出，包含全部索引版本、清单和去重对象，下载前逐项摘要校验；超64MiB拒绝，不删除历史。定向 `TestMarkdownBackup` Go race PASS 4.887秒，覆盖201版本、完整ZIP解包、共享资源去重、未知来源/越界/工作区切换拒绝、损坏对象和容量限制。前端VM补充下载、失败释放按钮、工作区切换和锁定不下载；JS语法及i18n检查通过。

经隔离 `start.command` 重建18211，候选二进制SHA-256 `d869d7fb781aef7383e14d5ecfa9b00a65450c080fe695b7f1a07dcd28a3e0b1`。原生Safari打开notes.md历史窗口，实际显示7版本/6去重对象并点击下载；浏览器下载路径中的ZIP独立解包，所有清单引用对象齐全且每项SHA-256匹配，ZIP摘要 `d99c6d7ee2fcb069c2a9ec52aa48ef2290607a6227b562b5a7ae042e4b045618`。收据 `.agent-state/continuity-runtime/markdown-backup-download-receipt-20261010.json`，截图同目录 `markdown-history-backup-safari-20261010.png`。未编辑源文件、未复制模型凭据、生产9999未替换。

不等同于服务灾备或备份导入验收；恢复操作记录、未引用旧对象不在此单文档包中；64MiB真实浏览器下载、SSH该入口及跨设备导入尚未验收。本轮稳定full收据 `20261010T033647298786Z` PASS，37条命令全部exit0（Go race/vet在内），指纹 `d65ff441584ea813b85a9ca46f4fda785c7f6e57563d77ae7a8cef5e802f52dd`；日志 `.agent-state/verify-20261010T033647298786Z.log`。本轮文件页及start.command产生的临时工作台标签已关闭，Safari恢复原6个工作台标签。此收据不补足以上未验收边界。

Recovery-storage stable full receipt: PASS, 37 commands, Go race/vet included. Time 20261010T035153222023Z, fingerprint 781c1683bd88e17ba58bac461dfb114a3eff0642fdc9b878aae4fb661a34ce6a, log .agent-state/verify-20261010T035153222023Z.log. System Safari inventory, direct download, light/dark and narrow layout acceptance passed after unlock; this batch is prepared for the authorized push. Import, cleanup, quota/crash and Windows acceptance remain incomplete.


## Recovery import and atomic undo (2026-10-10)

Baseline 8ac4af7. The recovery-transfer module reuses the records store without a schema upgrade. VM tests cover default conflict skip, explicit replacement, undo, preview races, cancellation, rollback on failed writes and rejection of undo after subsequent edits. Syntax, recovery isolation and i18n checks passed; fixtures do not prove browser quota or crash behavior.

The isolated 18211 candidate was rebuilt through start.command. The running /proc/1/exe SHA-256 matches the candidate: de5a7333878729839d9ac504c41f6e774b241491e7b97f037bd60fe035f09356. Production 9999 was not replaced; no model invocation or credential copy occurred. Native Safari imported test record A, identified same-key B as one conflict with replacement unchecked, explicitly replaced it, then downloaded B. Undo downloaded A again; undoing the initial addition restored the original 35-record count. B download SHA-256: 840414ed53929f60315bd3be5d2e971e61629a44b9456fe1b7eb5a2138dc0d12. Restored A download SHA-256: b6690efa1cc17d86585aad318265f564200a9e3d53ce04b7a0498f3b630972e0. Receipts are .agent-state/continuity-runtime/recovery-import-B-download-receipt.json and recovery-import-A-download-receipt.json. The prior 35-record export previewed 0 new / 35 identical / 0 conflicts; applying it wrote zero records and created no undo archive. Existing chat draft and attachment remained. Two owned startup tabs were closed; the original six tabs remain.

This batch exercised professional light desktop core actions only. New controls have not been rechecked in classic/dark/narrow layouts or through the complete keyboard path. recovery-import-preview-safari-20261010.png shows the upper inventory rather than the lower preview, so it is not preview visual evidence. Long-inventory layout, cross-device consumer actions, actual quota/crash and Windows acceptance remain open.

Initial full failed because sandbox Docker access was unavailable (20261010T042649210796Z). The authorized stable rerun passed all 38 commands, including Go race/vet: 20261010T042715333380Z; fingerprint a6f9cd02d9ae08e13472e982b24fd9221a80a246752ccd6022a82134876a18f2; log .agent-state/verify-20261010T042715333380Z.log. Source push is separate from formal release. The full goal remains active.


## Recovery management layout and envelope boundary follow-up

Baseline12ca84e. Preview/undo containers moved before the inventory; DOM fixture checks their ordering. Export now applies the 64MiB limit to the whole JSON envelope. The directed continuity fixture verified a below-limit record aggregate with an oversized envelope is rejected without modifying stored records. Existing recovery-transfer fixtures remain PASS.

Native Safari18211 loaded nine inventory groups /35 records, selected the prior36-record A backup, and visibly showed preview1 new/35 identical/0 conflicts before the inventory. Confirming imported one record and placed its undo near the toolbar; undo succeeded, and inspecting again showed35. Actual screenshot recovery-layout-preview-safari-20261010.png now includes the preview and both action buttons, correcting the earlier missing visual evidence. Professional dark inventory action and layout were also observed, screenshot recovery-layout-dark-safari-20261010.png. Professional follow-system restored; one owned startup tab closed and original six retained. Classic, narrow and complete keyboard paths are still NOT_RUN for these new controls.

The isolated candidate was rebuilt and started through start.command. Production9999 was not replaced. The completed full regression receipt is recorded below.

Runtime process SHA-256 verified: 561e80964a7429c82a4b7f4e73ef1b5180695808ca551cedacf0d8c0958ff3bc. Candidate backup: .agent-state/continuity-runtime/aide.before-recovery-layout.

### Recovery layout full regression receipt

- `python3 scripts/agent-route.py verify full`: PASS, 38 commands returned exit 0, including Docker Go race/vet. Receipt time `20261010T044132161590Z`; source fingerprint `c2ef00fadeb299274bd090f1958be0f1f85f26840d441b752bb37730264e17cd`. Log: `.agent-state/verify-20261010T044132161590Z.log`.
- This receipt covers the current recovery layout and export envelope capacity changes. The native Safari interaction evidence and remaining UI/environment limits above still apply; it does not close the full product goal or authorize a release claim.


## 2026-10-11 继续验收记录

全局辅助审批切换的后端状态修复和完整自动门禁已通过（38/38，Docker Go race/vet 包含在内），但完整 12 项产品验收仍未整体闭环。此次实际 Safari 只读检查发现并定位了普通暂停聊天被错误标作“审核中”的问题；实现见 `internal/server/approval_policy.go`，新增回归见 `internal/server/approval_policy_test.go`。候选已按 `start.command` 重建；Safari 完成辅助审批→手动→辅助往返、确认普通暂停任务没有幽灵审核状态，并在第二个浏览器标签读回全局辅助审批。独立子任务验证收据见[恢复验收续记](continuity-acceptance-resumed-20261011.md)和[审批子任务](../tasks/approval-paused-ghost-state-20261011.json)。

向量检索测试遵照用户要求暂缓；Windows 缺少环境，记为 NOT_RUN。其他工作流的历史缺口仍以各自收据为准，本次 38 项源码门禁不等同于完整端到端验收或正式 Release。

## 2026-10-13 后续：摘要预算与 Markdown 模板核对

摘要压缩曾在真实 Safari 会话中进入“整理早期消息”，但 provider 以 `finish_reason=length` 返回空正文；界面报告失败，原历史保留。修复让摘要请求单独关闭隐藏推理、使用 1,280 token 输出预算，并约束摘要条目数量与长度。定向 Go race 回归 4 项通过（5.175 秒）。原生 Safari 9999 的专用长会话 #46 随后成功折叠 8 条早期消息，活动上下文估算由 13.6K 降至 5.4K，减少 8.1K。自动压缩动画的浏览器端到端触发和长时间稳定性仍待验证。

同次对 Safari 9999 做了只读 Markdown 编辑器检查：段落、H1–H6、文本强调、代码、Mermaid、表格、链接/图片语法、引用、列表、分隔线、脚注、提示块、折叠块、公式及文档元数据共 26 个模板均为与图片、文件、链接、draw.io 同级的图标按钮，辅助标签含名称和使用说明。用户截图中的 18217 页面显示旧下拉菜单，与当前 9999 不一致；未对该页面执行修改。

这一批不是完整产品验收或正式发布。真实向量检索仍按用户要求暂缓，Windows 验收已由用户说明完成；其他开放项见 `docs/tasks/aide-continuity-knowledge-20261009.json` 的 followup4。

## 2026-10-13 后续：运行中成果刷新

源码 `e3f5ac6` 已推送到 `origin/main`：成果面板打开期间每 2.5 秒刷新首页，结束或关闭时停止；已展开后续分页时，新快照会标为过期，避免混合快照。定向成果分页/运行刷新和 Markdown 模板回归、JS 语法、i18n、文档链接检查均通过。隔离候选由该提交构建；健康接口正常，用户处理本机 Safari 证书交接后，原生 Safari 成功载入工作台。没有向候选配置模型或发送凭据。

因候选无模型配置，未能从 Safari 产生正在运行的任务，因此“生成中刷新、完成后停止轮询”仍未完成浏览器端验收；定向测试不替代该项。Docker 全量 `go test -race ./...` 与 `go vet ./...` 仍在运行，结果待记。真实向量检索按用户要求暂缓，Windows 按用户反馈移出范围；全局目标和 release gate 保持未完成。

全量 race/vet 最终结果：PASS。隔离 `aide:local` 容器中执行 `go test -race -count=1 -timeout=15m ./... && go vet ./...`，整体 exit 0；`internal/server` 691.463 秒，`internal/server/tts` 1.520 秒。该门禁绑定候选源码 `e3f5ac6`，随后仅提交了本审计/账本文档。Safari 实时运行中任务的刷新验收仍待真实运行态任务；本次全量回归不替代该浏览器验收。

## 2026-10-13 后续：当前服务真实模型与成果舱浏览器观察

按用户授权使用 `start.command` 将当前工作树源码重建并启动在实际本机 `localhost:9999`，保留既有数据卷；未复制凭据或更改模型配置。原生 Safari 显示 `deepseek-flash · API 已配置`。会话 #47 第一轮由真实模型完成，输入与输出视图展示了逐字任务、完整助手回复、完成状态和 0 个文件成果/0 个写入目标线索。

第二轮用于成果刷新观察：提交后的中文内容在本次电脑输入中变成标点和数字，故不把其模型内容作为有效任务验收。Safari 曾在任务仍为 `running` 时打开轨迹输入与输出面板，显示 2/2 轮、当前轮输入以及“正在生成回复”；紧接的下一次 Safari 观察显示该轮已 `completed`，并展示了助手回复。它只证明运行中面板可打开，且随后观察到终态；期间约不足 2.5 秒，不能据此证明面板的 2.5 秒定时轮询实际触发、输出增长被轮询更新或终态停止轮询。后几项仍为部分/未验证，源码定向测试不替代此浏览器验收。

当前服务不等于正式发布。自动压缩健康生命周期、跨标签长时恢复、远端用户主机工作流、大型资料库实际渲染、其余按需求逐项审计和发布/回滚门禁仍未完成；真实向量检索继续按用户要求暂缓，Windows 按用户说明移出本代理验收范围。

## 2026-10-13 后续：审批回归与暂停会话现态

在当前 HEAD `74ad5e5` 的健康 Aide 容器中，11 项审批范围/期限/撤销、跨会话模式、SSH 根隔离、暂停状态、回执持久化及精确命令拒绝定向 race 测试通过（15.314 秒），命令与子项列于 `docs/tasks/approval-focus-performance-20261013.json`。系统 Safari 只读打开现有专用会话 #48 时，长输出已处于 `completed`，故未能观察运行态暂停按钮；没有点击暂停或发送任务。审批待决卡拒绝按钮的真实 Safari 交互、辅助模型审核耗时和窄屏仍待验收，测试通过不替代这些产品验证。

## 2026-10-13 后续：文件保存失败重试入口

Markdown/TXT/代码文件保存失败后现在显示“重试保存”，重试走既有串行保存队列并使用编辑器当前内容；遇到 409 且无法读取服务器新版本时显示“重试读取服务器版本”，该动作仅重新读取并打开比较/合并界面，不会自动覆盖。英语界面字符串已补齐。保存恢复脚本新增定向断言，`node --check`、草稿滚动恢复、恢复隔离回归及 `git diff --check` 均通过。

按授权在验收会话 #45–#48 结束后运行 `start.command`，Safari 的 9999 工作台重新载入且可访问。尚未在 Safari 的临时文件上注入保存失败或 409 读取失败，因此两个重试按钮的可见性与点击流程仍是 NOT_RUN；完整仓库门禁也未因该小补丁重跑。具体检查点见任务账本 `progress_checkpoint_20261013_followup30`。

### 重试流程交互夹具补证

新增 `scripts/file-autosave-retry.test.cjs`，在 VM DOM 夹具中实际绑定文件自动保存模块并调用控件：普通临时保存失败后按钮可见，点击重试执行第二次保存且成功后按钮收起；409 后服务器版本首次读取失败，点击重试会再次读取并打开合并对话框，确认前写入与冲突回调均未发生，明确采用合并内容后才应用。该定向夹具及草稿恢复/隔离回归通过。它补强模块交互逻辑证据，但仍不替代 Safari 对真实网络故障的端到端验收。

标准 `quick` 验证配置已收录该夹具，42 项快速门禁全通过；当前输入指纹 `5211cd7a62798b2dc3c17e3c5fa1c7c36e3e5c0abca3e9cc54b49177038626c2`，收据 `.agent-state/verify-20261013T122833649946Z.log`。这不是全量 Go race/vet 或发布收据。

## 2026-10-13 后续：Markdown 历史外部变更提示

历史列表请求现在会检查磁盘上的当前 Markdown 与引用资源，并记录已向用户提示到哪个版本。若同步路径先行归档了外部改动，列表仍会发现尚未提示的新版本；面板会显示版本号及正文/资源变化，并自动选中该版本以查看差异。旧索引首次升级时以当前最新版本建立观察基线，避免把既有历史误报为外部新改动。

针对性 Go 测试覆盖引用资源与正文变更已由其他同步路径先行捕获的情况，以及提示只出现一次。Docker 内 `gofmt` 与 `go test -mod=vendor ./internal/server -run TestMarkdownHistoryObservedAssetsAndDedup -count=1` 通过。系统 Safari 在 `localhost:9999` 用一次性 Markdown 文件建立 `000001` 基线，再从容器外写入正文变化；面板显示“本次检查发现新版本 000002：正文有变化”，自动选中 `000002`，并呈现正文差异及自动同步滚动提示。验收临时文件已删除。仓库 `quick` 门禁 42/42 通过，文档检查为 188 个 Markdown 文件及 542 个本地链接，英语国际化检查通过。具体收据见任务账本 `progress_checkpoint_20261013_followup31`。

## 2026-10-13 后续：当前源码双服务器 SSH/SFTP 联调复验

在当前工作树提交 `cfa9989` 上运行 `AIDE_SSH_REPEAT=1 ./scripts/test-ssh-workspace.sh`。双 OpenSSH/SFTP fixture 的 `TestSSHLiveWorkspaceAndIndependentSource` 启用 Go race 后通过：测试 14.33 秒，包 15.447 秒。覆盖工作区 SFTP 中文/空格路径、独立引用服务器 B、断开主连接后的恢复、连续性与 Markdown 历史、远端知识检索/时间线、渐进覆盖从进程检查点续扫以及取消后远程进程组停止。测试脚本确认源文件前后快照未变化；临时容器和内部网络在退出时清理，Docker 筛选复核为空。日志 `.agent-state/ssh-storage-audit/live/aide-ssh-test-20261013222406-53364.log`，SHA-256 `4d9ff1494e978de034f7f5b0d1d20ae38d60a52850754fae7ce30b8b959b65b5`。

同一时段系统 Safari 只读打开当前 `localhost:9999`，确认工作台与轨迹界面可用；本次没有把 Safari 接到 fixture SSH 主机。以上证明当前源码与隔离 OpenSSH 服务的后端联调，不证明用户自己的 SSH 主机、Safari SSH 文件浏览/保存/恢复、WAN 故障或全目标完成。向量真实服务仍按用户要求暂缓，Windows 按用户说明不在本代理验收范围。

## 2026-10-14 后续：系统 Safari 本地 Markdown 草稿恢复

在隔离候选 `https://localhost:18544/` 的临时工作区文件 `continuity-check/restore.md` 上完成原生 Safari 验收。先写入已保存基线 `BASE-20261014`，再在编辑器加入未保存草稿与末尾光标标记并刷新页面。Safari 显示“发现未保存的本地草稿”；选择“恢复草稿”后，编辑器恢复完整正文。未移动光标直接输入探针，探针紧接此前的末尾标记，确认该路径恢复了光标位置。独立读取候选挂载目录中的文件，正文仍只有已保存基线和固定说明，没有未保存内容；任务未发送。验收后删除临时文件。

此证据只覆盖隔离候选中的本地 Markdown 刷新恢复、正文、光标及未写盘边界。跨标签分支、不同来源同名文件隔离、滚动位置、配额/崩溃、SSH 文件和工作区切换仍需分别验收；不代表总体目标完成。详细记录见 `progress_checkpoint_20261014_followup36`。

## 2026-10-14 后续：星图渐进更新与索引预算边界（系统 Safari）

在隔离候选 `https://localhost:18542/starmap.html` 的原生 Safari 中，基线知识视图显示 1,711 颗星和 3,121 条连接，渲染数量已超过 1,000。切到代码层级时首次返回“资料更新扫描繁忙；尚无可用的完整快照”；数秒后页面载入，显示 1,867 颗星 / 3,960 条连接，80 份源码、730 个声明与 734 条调用候选。随后自动轮询继续更新到 2,441 颗星 / 3,991 条连接；引用来源的累计索引从 480 文件 / 33 目录增至 760 文件 / 40 目录。

来源继续显示 188 个待处理目录，但达到候选当前的 800 条目录容量，并将覆盖状态标记为“范围受限”；再轮询后来源仍停在该容量边界，而其他来源周期计数继续变化。因此可确认本次星图画布本身不受 1,000 点限制；本次实际截断来自该候选的索引目录预算。此实例在代码视图首轮没有已发布完整快照，所以它没有验证“并发慢扫描时复用旧代码图”。另尝试连接同一 OpenHands 来源的 `vercel.json` 与 `README.md`，当前部分索引未找到路径，界面明确提示“索引不完整，不代表没有真实联系”；不能据此判断二者无关。

详细状态和未验收边界见 `progress_checkpoint_20261014_followup37`。真实用户 SSH 来源、大库绘图性能、强制并发慢扫描下的代码图旧快照回退，以及完整索引后的成功证据路径仍待验证。

## 2026-10-14 后续：后台任务关闭生命周期

将 `RunPeriodicIntegrity` 巡检纳入 App 后台任务登记。`App.Close()` 现在以一次性关闭门阻止新任务、取消当前任务上下文、取消执行任务并等待已登记后台任务退出，然后关闭工作区与引用目录句柄。新增 `TestAppCloseWaitsForTrackedBackgroundWork` 验证关闭等待、关闭后拒绝新任务和重复关闭。

隔离 `aide:local` 定向 race 用例 PASS（2.778 秒）；`go test -mod=vendor -count=1 -timeout=8m ./internal/server` PASS（171.878 秒），`go vet -mod=vendor ./internal/server` PASS；仓库 quick 44 项 PASS，指纹 `9db222391b93e60e2dc76065301b483f21c35285fdc1324369d8e2f4f6dd42d5`，日志 `.agent-state/verify-20261013T193600180741Z.log`；文档检查 PASS（188 Markdown、542 本地链接、JPEG 签名、FR-01..100）。仓库全量 `bash scripts/aide.sh test` 的 race 包在 `internal/server` 运行 182.112 秒后被容器 `signal: killed`，因此全量 race/vet profile 未通过；后续独立 server vet 已通过。系统 Safari 仍处于 `https://localhost:18545/starmap.html` 的原生证书告警页，星图候选视觉验收尚缺。此项只证明源码与服务端包，不能替代系统浏览器或长时运行验收。
