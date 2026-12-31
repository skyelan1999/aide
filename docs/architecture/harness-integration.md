# Harness 机制集成（源码与隔离候选已验收）

任务：`harness-integration-20261007`。用户要求集成 Codex、Claude Code、DSH 可借鉴机制；“加密”为笔误，不增加数据加密。

当前集成目标已完成源码与隔离候选验收。Safari 设置保存/重载/导入导出/重启保留、工作树创建/选择/归档、人工审批、辅助审批及 768/390 像素布局均已实际操作。用户确认后开启辅助审批，本机模拟审核器只批准确切验收命令，任务完成、命令 exit0、文件与审核记录均已落盘；随后输入区切回手动审批。原始 `start.command` 启动候选18189 exit0，正式服务未替换。后文早期阶段/阻塞状态为历史记录，以此段及最新验收 JSON 为准。

本次只增加 `.execution-policy-field` 的路径/提交文本换行样式。quick 18 项通过，当前指纹 `7c0ba932987f7d255c03c85147ed4f7b5037e6cbb1be446fe2775885c5e00820`，候选二进制 SHA-256 为 `c6b49514cdd84c624d537cc1e51e67b807e60cab355e24608f493b6860c7e7a2`。此前完整分批 Go race 收据属于 CSS 修复前指纹，不冒充当前全量回归；本次未重跑 Go 回归。截图位于 `/private/tmp/aide-harness-ui-evidence/narrow-worktrees-768-fixed.png` 与 `narrow-worktrees-390-fixed.png`。

## 集成范围与阶段

1. 持久化检查点、追加事件日志、结果未知恢复（源码完成，隔离回归通过）。
2. 默认/全局/工作区配置与任务快照（后端接口和设置编辑器源码完成；页面保存、重载、导入导出及重启保留已验收）。
3. 显式启用的 Hooks、Skills、自定义子代理（第一版源码完成）；插件同步服务装配（源码完成，隔离回归通过）。
4. 复用现有独立审批，统一工具权限与审批结果；任务工作树管理（第一版源码完成，隔离回归通过）。
5. 后端隔离验收、主要页面操作、辅助审批开关和窄窗口实看已完成；发布交付单独记录。

阶段完成不等于整个目标完成。不能以同名接口、存在插件或编译成功声称行为与其他产品等价。

## 执行检查点

`toolLoop` 在模型请求、重试、截断参数续写请求，以及工具执行前调用 `checkpointExecution`。
它先保存所属会话快照，再追加并同步 `execution-events/<task-id>.jsonl`。两步任何一步失败，该动作不进入执行。
工具结果在继续下一动作前保存；保存失败终止本轮。

事件包含版本、任务 ID、递增序号、阶段、类型、工具及调用 ID、参数或结果的 SHA-256 和时间。日志目录0700、文件0600。事件不复制参数/结果原文；原始会话数据仍按已有存储方式保留。

会话快照是恢复依据，事件日志用于审计，不是自动重放队列。续跑创建的新任务沿用序号并通过 `resumedFrom` 关联原任务。

重启时 running 和 awaiting_clarification 均转 interrupted。恢复为未配对工具调用补充消息：

- `TOOL_NOT_DISPATCHED`：新格式检查点中没有执行入口标记，可按当前任务和权限重新决策。
- `TOOL_OUTCOME_UNKNOWN`：已进入执行入口但无持久化结果，不能声称成功或未执行。先核查状态，无法核实的副作用重试需人工确认。
- 旧格式没有执行标记，缺失结果一律保守归为未知。

运行时不会自动重放这些工具。恢复提示不新增授权；原有审批与权限仍适用。

### 边界

不是 exactly-once：崩溃可发生在产生外部副作用后、结果保存前。没有远端幂等键时必须核查状态。
这次覆盖中央任务工具循环，不覆盖所有独立模型请求、文件应用接口或任意外部程序。
进行中的流式帧未逐帧持久化。不承诺断电/磁盘损坏容错。
日志读取、会话删除清理和坏记录提示已实现并有隔离回归覆盖；没有断电或磁盘损坏实验。

## 配置层级

优先级：内置默认 → 全局执行策略 → 当前工作区覆盖 → 已创建任务快照。
工作区以现有工作区身份（mode/path/host）的SHA-256隔离，覆盖文件位于数据目录 `config/workspace-policies/<hash>.json`。
不会自动读取或执行仓库提交的配置，避免不可信仓库获得 Hook/权限授权。

保留原 `GET/PUT /api/execution-policy` 为全局配置；GET 增加 effectivePolicy/workspaceId。

新增（沿用既有鉴权和origin约束）：

- `GET /api/execution-policy/workspace`：覆盖项、合并结果、工作区标识、优先级。
- `PUT /api/execution-policy/workspace`：替换该工作区的覆盖项；允许只提供部分字段，未给字段继承全局。未知字段、null、类型/范围错误、非单个对象、超128KiB拒绝。
- `DELETE /api/execution-policy/workspace`：清除覆盖，恢复全局继承。

新任务/重试及上下文预览使用合并结果，续跑保留旧策略快照。子任务继承既有父任务策略快照。
工作区层现在仅覆盖 ExecutionPolicy 字段，不改变沙箱、模型Provider、插件权限或独立审批策略。设置界面已增加工作区 JSON 覆盖编辑器、导出和合并结果查看。功能与浏览器验收待进行。

## 当前证据

已在已有开发容器执行 gofmt 和 `go build -buildvcs=false -o /tmp/aide-harness-integration ./cmd/aide`，退出码0；`git diff --check`通过。
新增隔离回归已运行；未调用付费模型，未替换运行服务或发布镜像。
正式交付必须补齐目标其余范围并分别记录行为验收和发布状态。

## 扩展配置与运行连接（第二阶段源码）

内置默认 → 数据目录全局 `config/harness.json` → 工作区 `config/workspace-harness/<hash>.json` → 任务快照。
`GET/PUT/DELETE /api/harness-config` 与 `/api/harness-config/workspace` 使用现有接口鉴权。PUT 替换该层 JSON 覆盖，数组整组替换，未知字段/null/类型错误/越界拒绝；最大128KiB。
设置内提供全局和工作区 JSON 编辑器、保存、重新加载、清除覆盖、导出、合并结果查看。工作区编辑器提交身份，切换工作区后拒绝旧草稿保存。

字段示例（不表示已部署此配置）：

```json
{
  "version": 1,
  "skills": [{"name":"source-check","description":"核对资料来源", "instruction":"只报告实际返回的页码与内容。"}],
  "agents": [{"name":"reader","description":"资料阅读", "instruction":"记录来源和缺口", "tools":["read_file","read_skill"]}],
  "hooks": [{"name":"inspect","event":"before_tool","tool":"write_file","command":"pwd","enabled":false,"timeoutSec":10}],
  "denyTools": [],
  "maxAgentDepth": 3
}
```

Skills 由操作者显式配置，说明可内联或读取工作区相对文本路径（二选一），64KiB上限。目录摘要在上下文计数前注入，`read_skill` 按需读取。说明不新增工具权限；不会自动扫描不可信仓库执行内容。
子代理可以指定角色、同一Provider内模型ID、现有采样Profile和工具范围；继承父任务策略/扩展快照。工具列表未设置/null表示继承，显式空数组表示禁用全部工具；指定列表只能缩小父任务范围。深度默认3、可配0–6，0禁用子代理。没有新增多Provider路由或无限并发承诺。
Hooks 支持 `before_tool`/`after_tool` 和精确工具名或 `*`，默认无Hook。命令走同一run_shell审批与沙箱，超时1–120秒从审批结束后计算。失败停止当前循环；Hook本身不递归触发Hooks。Hook执行前/后保存独立intent/result摘要。中断后结果未知的Hook设置恢复拦截，续跑不能再次执行匹配Hook；须先检查外部状态，再明确重试任务。

当前构建证据：第二阶段在已有开发容器执行gofmt与 `go build -buildvcs=false -o /tmp/aide-harness-integration ./cmd/aide` 退出0；两个JS文件 `node --check` 与 `git diff --check` 退出0。相关隔离回归已通过；子代理使用本地模拟模型验证模型ID和工具范围。浏览器布局的实际验收仍未完成。

第三阶段继续补齐插件装配、任务工作树、授权追溯与日志管理源码（见下）。各机制的运行验收及正式交付尚未完成，目标仍在进行中。

## 授权、插件与日志管理（第三阶段源码）

子代理记录 parentTaskId，独立审批沿父会话/任务链查找真实用户消息和插话；子代理生成的user-role任务文本只作为delegatedTask待审数据。缺失父任务、已删除父会话或循环归属转人工。历史子任务无parentTaskId时不猜授权。审批仍仅针对确切shell命令，浏览器/电脑控制仍保留原有逐动作确认。
所有插件调用均在入口检查当前启用状态和全局工具禁用状态，覆盖普通与daemon插件。同步插件新增provides/requires契约和ctx.consume真值装配；详见 `docs/plugin-protocol.md`。工具权限仍独立于服务依赖，不新增模型自行安装/启用权限。

`GET /api/sessions/{id}/runs/{run}/journal?after=0&limit=100` 为已鉴权的追加事件读取接口，要求任务属于指定会话，默认100/最多1000条，使用next序号翻页，读取普通文件上限64MiB。遇到坏记录或未完整写入记录给warning，未将其冒充结果。删除单会话或清空归档会话会删除所属日志；活跃/中断任务不按年龄自动清除。操作系统删除失败会记录服务日志，不承诺磁盘损坏恢复。

## 任务工作树（第三阶段源码）

设置提供名称/起始版本输入、创建、选择和归档入口。`GET/POST /api/worktrees` 与 `POST /api/worktrees/{id}/archive` 使用现有鉴权；仅支持本地Git仓库根，读取工作区身份防止旧草稿错项目，read-only模式拒绝修改。工作树放在该仓库已忽略的 `.cache/aide/worktrees/<随机ID>`，路径组件禁止符号链接。最多64个登记，保存在数据目录config/worktrees.json。
创建先解析固定commit，先持久化creating记录，再用参数化Git调用创建detached HEAD。禁用Git hooks/fsmonitor；有checkout过滤器时拒绝自动checkout，需要操作者在终端审阅处理。不会复制原工作区未提交修改、不自动提交、合并或推送。失败标outcome_unknown并保留文件/登记，不自动重试或清理未知副作用。
选择按钮将路径填入既有工作区设置，保存后才生效；新任务记录worktreeId并使用既有WorkspaceID/AgentRoot快照。子任务继承，续跑保留旧任务；原任务不会因切换目录被重定向。归档只改登记状态、保留全部文件，不创建快照提交或删除checkout；当前活动工作树需先切回原目录再归档。

构建结果：第三阶段Go构建退出0；插件宿主、页面JS语法检查和diff检查通过。源码已实现不等于工作树、依赖装配、授权追溯或恢复的运行验收通过。正式服务仍未替换，未发布。


## 隔离验收更新（2026-10-07）

新增 `internal/server/harness_integration_test.go` 验证配置API/严格字段/重启快照、执行前保存失败停止、日志0600/摘要/归属/翻页/删除、未知工具与Hook恢复拦截、Skills读取、父授权链、子代理实际模型ID与父工具交集、插件服务真值传递/停用/循环/重名、本地Git隔离创建和保留文件归档。

人工审批请求先保存才显示，答复先持久化才唤醒；保存失败不放行，新增答复保存失败回归。插件拒绝覆盖内置工具名，重启留下的creating工作树登记归为outcome_unknown。

新增Harness和审批回归通过（4.147s）；最新race检查通过（11.988s），候选构建退出0。扩展工具/工作流回归通过（10.827s）。完整Go回归未全通过：旧模型测试仅更新计划却期望收尾检查，现改为实际读文件后验收；daemon测试启动未启用插件，现显式启用以保持停用约束；Office测试缺开发容器Python依赖。全量结果在任务记录单列，不把局部通过当作全量通过。

开发容器仅补齐Node；候选 `/tmp/aide-harness-integration` 未替换生产、未提交推送、未发布镜像。Mac仍锁定，配置保存/重载、审批卡片和工作树选择/归档浏览器验收NOT_RUN。目标保持进行中，不声称与其他产品完全等价。


## 配置使用与生效方式

设置中的「执行策略」调整预算、工具轮次、自主执行/资料调查/收尾提示词，支持JSON导入导出。相应「当前工作区执行策略覆盖」只填写项目需要覆盖的字段，例如：

```json
{"chatBudgetSec": 900, "toolMaxRounds": 80, "completionReviews": 2}
```

「扩展机制配置」分别编辑全局和项目层的Skills、Hooks与子代理。填写JSON后点击保存，重新加载确认持久化；合并结果可查看。项目层数组整体替换全局同名数组，显式空数组清除该项目配置，清除覆盖恢复继承。插件服务在插件面板安装/启用后按依赖装配。上述配置变更无需编译、重新导入或重启产品。已有运行/续跑任务保留创建时快照；新任务/重试取当前合并配置。

只读资料角色示例：

```json
{"agents":[{"name":"reader","description":"只读核实资料","instruction":"只报告实际工具返回的来源、页码和缺口。","tools":["read_file","read_skill"]}],"maxAgentDepth":2}
```

模型通过 `spawn_subagent` 的agent参数选择reader角色。未填写model使用父任务模型；指定model仅选择同一Provider中的模型，非跨Provider路由。工具列表只能缩小父任务权限。运行Hooks需显式enabled，命令仍接受run_shell同一审批和沙箱约束。

聊天审批提供任务级独立审核开关；关闭可随时转人工。审核仅对该次确切命令生效，不是永久授权。回归以本地模拟审批模型验证：批准后实际生成文件；在read-only沙箱中，同一批准无法写文件。真实模型判断质量仍未验收，不把模拟服务输出当成真实模型表现。

「任务工作树」填写名称和已有版本，创建后选择并保存工作区才切换。创建不复制原工作区未提交修改；归档保留文件，活动工作树需先切回父目录。creating中断登记转结果未知，先检查目录与Git状态，不自动checkout重试。

## 全量回归结果更新

2026-10-07，开发容器使用临时PYTHONPATH补齐python-docx/openpyxl/python-pptx，Office脚本路径显式指向/src/scripts/office。`go test ./... -json -count=1 -timeout=300s` 退出0：server 211.676s，tts 2.475s，553个测试/子测试PASS。外部实时协议、真实TTS差异、PDF外部工具、密钥生成环境等6个测试SKIP；另cmd/aide无测试，不表示实际外部服务已验收。Go vet退出0。

新增独立审批实际执行/只读沙箱回归PASS 0.946s。完整race回归正在另行记录，不以普通回归替代。浏览器尝试打开隔离开发地址https://localhost:18188失败，ERR_CERT_AUTHORITY_INVALID；未绕过证书校验。Mac锁定亦未解除。页面验收仍NOT_RUN。


## 验收对应表

| 目标机制 | 当前入口 | 行为证据 | 未完成边界 |
| --- | --- | --- | --- |
| 自主执行与独立审批 | toolLoop、approvedShell、approval-mode API | TestHarnessIndependentReviewerReleaseAndSandbox实际文件生成/只读拒绝；TestHarnessApprovalUsesRootAuthorization父任务授权追溯；真实聊天人工审批及辅助审批写出验收文件，辅助审核记录 approved、任务 completed、命令 exit0 | 真实审批模型判断质量未验收；辅助开关的本地模拟交互已通过 |
| 全局/项目分层配置 | execution-policy、harness-config API及设置编辑器 | TestHarnessConfigLayersAndStrictValidation、TestHarnessTaskSnapshotSurvivesRestart；页面保存/重载、策略JSON实际导出导入、候选重启后保留；768/390像素实看 | 新任务生效，进行中任务保留快照 |
| Hooks、Skills | runHarnessHooks、read_skill | TestHarnessSkillsToolsAndHookExecution、TestHarnessCheckpointRecoveryAndJournalOwnership | 不支持Cordis完整事件总线；Hook仍同权限 |
| 自定义子代理 | spawn_subagent agent/model/tools | TestHarnessChildUsesConfiguredModelAndNarrowTools实际模拟模型请求；继承父工具范围 | 真实Provider表现待验收 |
| 插件装配 | provides/requires、ctx.consume | TestHarnessPluginServiceAssembly真值调用；TestHarnessPluginContractsRejectInvalidAssembly循环/歧义/重名拒绝 | 同步受信模块，非跨daemon服务注入 |
| 持久化与结果未知恢复 | checkpointExecution、JSONL、restart/resume | 保存失败停止、unknown/not-dispatched判定、Hook拦截、重启快照、日志权限与归属测试 | 非exactly-once，未做断电/磁盘损坏容错实验 |
| 任务工作树 | /api/worktrees及工作区选择 | TestHarnessManagedWorktreeCreateArchive真实Git创建/隔离/保留文件归档；页面创建/选择/保存切换/切回/归档实看；768/390像素长路径换行复查 | 归档保留文件、不删除checkout |

只读命令判定新增参数约束：find删除/执行/输出文件选项、rg预处理程序、git分支/remote修改、go env写配置、file编译magic均不能按只读前缀放行；含引号等不确定shell语法保守进入常规审批。TestHarnessReadOnlyCommandOptions覆盖这些选项，read-only模式无法用独立审核放宽它们。

该模式仍复用Aide既有容器/SSH部署和命令策略，不是新增与Codex等价的内核级沙箱；workspace-write模式的关键词拦截不能证明任意脚本绝不会写到容器内其他可访问路径。可信插件也沿用现有容器用户权限。不能据本次测试宣称任意代码已经获得操作系统级路径隔离。

独立审批放行前再次核对原会话仍存在、未删除且仍实际拥有任务，审核期间归属变化转aborted、不发送确认。模拟审批增加会话移除竞态，确认没有写出文件。

完整race首轮在2GiB开发容器触发OOM，263.601s终止，不记通过；同一容器下一轮以GOMEMLIMIT=640MiB、GOGC=50、GORACE=history_size=0及-p1运行，未删除测试或修改2GiB限制。该轮编译后增加的审批归属检查须另绑定当前源码验收。

低内存整包race第二轮仍OOM（cgroup oom_kill增加至2），不记通过。下一轮按Go列出的完整顶层Test清单分25项批次，每批独立race进程、检查每个顶层测试都有PASS/FAIL/SKIP终态，再另跑tts及vet。分批覆盖与单进程整包是不同证据，不能把分批运行伪称整包PASS；清单、缺项和终态汇总保留。


## 历史交接状态（2026-10-07，后续更新见下）

最新指纹352ecc6b478a9ad6dffbb01d31c23f83667a55ac564ac34bada720f114127f84。完整顶层清单分批race已结束：473个顶层测试全部有终态，19批退出0，540测试/子测试PASS、4个环境测试SKIP，无缺项无失败。tts race4.171s、vet与quick退出0。单进程整包race仍保留两次OOM失败，不能用分批证据覆盖该历史结果。

独立候选https://localhost:18189（aide-harness-runtime-20261007）采用临时工作区和数据，验证TLS证书、API鉴权、全局/项目配置及预算保存、实际Git工作树创建/归档保留，并重启确认持久化。候选二进制SHA256：5c10de841b46fa08aa396e5e4f5f652d4e52b5af9080942e3b483e9b3701d773。生产实例aide-aide-1保持运行。

当前目标blocked而非complete：连续多轮工具报告Mac锁定，当前候选页面亦ERR_CERT_AUTHORITY_INVALID；未绕过证书校验。请在Mac解锁且候选页面可正常访问后恢复，完成设置、审批、工作树和布局的真实交互验收。所有后台回归已终态，无须再次启动旧运行。未调用付费模型、未推送、未发布或替换正式实例。完整收据见docs/reviews/2026-10-07/harness-integration-verification.json。

## Latest UI acceptance via start.command

The original start.command started isolated compose project aide-harness-launcher-20261007 at https://localhost:18189/ and Safari logged in. The temporary compose mounts a precompiled candidate; launcher build text does not prove a new release image build. Production remains unchanged.

Actual UI checks: global budget480 persisted after restart; global Skills edit/save/reload; execution-policy.json downloaded (4776 bytes, version1, budget480), then imported through Safari file chooser, showing the save-required preview. Worktree ui-review was created/selected/saved, switched back and archived; fixture file retained. Default-root vs explicit /workspace hid entries; local BasePath visibility was repaired and verified in the rebuilt candidate. Existing related race test PASS2.275s. Old full receipts predate this fix; post-fix full inventory batches are running separately.

A candidate-only local mock Provider on127.0.0.1:18190 (host.docker.internal inside Docker, no API key) caused a real chat approval card. Confirming the displayed command produced approval-ui-fixture.txt with actual content ui-fixture and task completion. This proves the approval execution flow, not real-model judgment. English configuration/worktree labels were inspected; original chat text stayed unchanged.

Mac locked during narrow-window inspection; no narrow-layout result. Assisted-review toggle remains manual pending action-time user confirmation. Goal active; mock process93245 and full race40508 retained, no paid calls, push, release or production replacement. Current evidence supersedes earlier blocked handoff text. Screenshots:/private/tmp/aide-harness-ui-evidence/manual-approval.png and english-worktrees.png.

## Post-fix regression completed

Current fingerprint 689dec44ba3eccb8822096146d3210b8b9e3abe1580a718391723547880964b6: all473 top-level tests reached a terminal state,19 race batches exited0,540 tests/subtests passed,4 environment skips, no missing or failed tests. This is full inventory coverage through separate processes, not a monolithic race pass. TTS race2.929s and vet exit0; quick18 checks passed. Candidate binary005704f882db061d0b0cdcab26a59cb083dea340688d338bcbf01e4e3808e44e matches the running isolated container. All regression handles are terminal. Remaining: Mac unlock for narrow UI and action-time user permission for assisted-toggle simulation. Mock93245 remains live only for that pending check; production still running.


## 最终辅助审批页面验收（2026-10-07）

用户回复“可以”后，在隔离候选18189通过 Safari 将输入区开关设为“帮我审批”。本机模拟审核器仅对 `echo ui-fixture > approval-ui-fixture.txt` 返回 approve，其他命令返回 manual；没有调用付费模型。页面显示“已自动放行”，任务 `e4958818edec2f94081ab260794a6783` completed，工具结果 exit code: 0，文件内容 `ui-fixture\n`。持久化审核状态 approved，日志0600包含5条模型请求/工具派发/结果摘要事件。完成任务保留当时 autoReview=true 的快照，输入区已恢复“审批 · 手动”off。截图：`/private/tmp/aide-harness-ui-evidence/assisted-approved.png` 与 `assisted-restored-manual.png`。

此项证明开关、独立审核、派发、保存及返回手动的运行链路，不证明真实模型判断质量。全部明确的机制集成要求已按最新 JSON 逐项验收；无正式服务替换、付费模型验收、提交/推送或公开发布。隔离候选保留，本机模拟器 session88923 仅用于该候选。

## Harbor 分段读取

重复请求同一字节范围时，若原回执仍与文件版本及内容一致，且还有下一段，文件桥返回下一段。命令执行后会通过文件桥实时核验，版本与片段一致时继续分段。回执以 `requestedByteOffset` 和 `servedByteOffset` 标明请求与实际范围。后续审核按实际范围重新核验。文件变化时要求从起点重新读取。自动续读到末段后，原始请求范围可在同一实时核验版本上重新返回一次，随后继续抑制重复调用。分段读取不授予写入权限。

## Harbor 审核工具元数据

字面命令使用显式降权分隔符或简单环境包装时，审核桥同时采集明确指定的嵌套可执行文件元数据。环境包装仅解析简单选项和赋值，路径不明确时停止采集。元数据仅供独立审核，受保护操作仍须按原规则处理。

同一 Python 入口曾被拒绝时，可从最近成功诊断的字面 stat/readlink 前缀刷新路径候选，包括后接条件语句的复合命令。未解析的后续语句不贡献候选；采集仍受数量、目录和链接限制，命令须独立审核。

对单条字面命令，审核桥也可从参数提取候选路径，采集试次目录内对应对象的文件类型、权限和链接数。路径须通过现有目录、挂载和敏感文件限制，父目录和目标链接不会被跟随。结果仅代表采集时的状态，无法证明命令实际使用该路径、文件内容、隐式输出或后续写入范围。缺失或无法核实的结果不授予权限，审核仍按原规则处理。

Shell 审批请求携带 `run_shell` 工具标识，使审核器能够采集上述路径元数据和识别限定的可执行文件候选。内部依赖安装请求保留其专用工具标识。标识本身不改变独立审批和受保护操作检查。

Harbor 的标准库只读探测提示优先使用 `python3 -I -S -B`。`-B` 只禁止字节码写入；`-S` 禁用 site 初始化，也可能使已安装的第三方包不可用。需要第三方包时应核对入口、包来源和启动配置，继续接受独立审核；`-I` 本身不会禁用系统 site。 审批证据收集识别该标准参数组合，仍对实际命令独立审核。

对仅由同一 Python 入口调用组成的字面序列，审核可采集该入口的静态运行时证据。序列最多包含四次调用，可有一个前置字面导出，目录切换、展开、重定向、管道、不同入口及解释器参数变化均不采集。PATH、PYTHON、LD_、DYLD_、BASH 等启动配置的显式导出不纳入此路径。证据仅对应共同入口，审核仍须逐项核对参数、导出变量、条件与副作用。

组合命令含无法解析的条件分支时，审核可采集此前完整解析的字面诊断命令及其绝对路径的有界元数据。目录切换、包装程序、管道和展开不会被当作诊断前缀；后续语句不据此推断。元数据不跟随链接，不授予执行权限，整条命令仍须独立审核。 同一 Python 入口曾被拒绝时，可对本轮先前成功的字面 stat/readlink 路径及其父目录重新采集有界元数据；历史输出不作为当前状态证明。

Terminal-Bench 对成功 shell 调用和被抑制的文件读取保留最近 32 次工具调用，按工具、执行参数和结果识别重复。成功 shell 回执比较时忽略只用于解释的 approvalPurpose，保留命令和所有执行参数；改变审批说明不会重置重复计数。间隔较久的调用不会累计触发 8 次暂停。被抑制的读取仍受 24 次总量限制。失败命令和其他工具保留原有重复检测规则。

## Harbor 交付复核

交付前逐条核对原题验收条件。单独编写的校验器若复用生成逻辑或近似，也不能作为独立验证。含数值或边界约束时，应从规范重新推导关键边界，使用不同方法复核实际产物，修正差异后重新核验。未能核验的条件需如实说明。

## Harbor 工具失败声明

Harbor 会话中，模型明确声称已提供的工具返回错误时，Aide 检查该工具是否有实际调用记录。缺少记录时提示模型调用工具或如实说明情况，最多纠正一次。再次出现同类声明时保留已有进度并停止。引用、代码示例和假设性描述不触发纠正。此检查不会执行工具或改变审批权限。

Harbor 在 shell 命令执行后或写入其他文件后，再次请求相同文件范围时会通过试次文件桥重新核验已有回执。审批拒绝、重复审批拒绝、命令执行报错及非零退出后的完整和分段读取也会先核验。内容一致时继续字节分段或抑制重复读取。内容变化、核验失败、命令回执无法识别或写入该文件时允许重新读取。

同一完整读取回执在最近的调用窗口中被抑制三次时，下一次模型请求暂时不提供 `read_file`，并提示复用内容进行任务操作或验证。下一轮恢复读取工具；确需其他文件时，模型可先用 `AIDE_NEEDS_FILE:` 指明路径。未声明的调用不会执行。已完成自动续读的字节范围重复被抑制三次时，仅在原始片段与当前文件版本及内容实时核验一致后，附回该片段并提供同样的一轮恢复。未完成的分段、版本变化和缺失文件不触发恢复，原有暂停及审批规则继续生效。

主动抑制的重复读取返回带有已有回执的成功空操作结果，不增加工具失败次数，也不附加本地工作区指令。重复调用保护仍生效，此类结果不会重置流式恢复次数。

Harbor 完成交付提示要求逐条核对原题的验收条件，优先使用题目提供的测试或独立于生成逻辑的检查，覆盖边界、单位和约束。生成器内部检查不能替代独立验证。任务涉及并发或持久化时，提示要求依据原题检查操作交错、状态顺序和失败恢复，顺序执行通过不能证明并发行为。无法核验的条件应如实说明。此提示不改变工具权限或评分规则。

真实 Codex Bridge 的 Harbor 读取验收可通过 `TestLiveCodexHarborRead` 显式启用。设置 `AIDE_LIVE_CODEX_HARBOR=1` 和 `AIDE_LIVE_CODEX_URL`、`AIDE_LIVE_CODEX_KEY`、`AIDE_LIVE_CODEX_MODEL` 后，在 Linux 测试环境运行 `go test ./internal/server -run '^TestLiveCodexHarborRead$' -count=1`。测试使用只读的本地试次夹具，验证实际工具调用和结果回传。模型请求会消耗所配置服务的额度，默认测试不会发起请求。

## 流式中断恢复

部分流式响应中断后，AIDE 保留已输出内容，重试期间不执行不完整的工具调用。连续中断次数有上限。记录新的成功工具结果后，恢复计数重新开始；重复回执、空结果和计划更新不会重置计数。审批和权限规则保持不变。

显式 /opt/<名称>/bin/python 虚拟环境入口可提供只读运行时证据。辅助程序核对链接链、父目录权限和系统版本化 Python ELF，存在可核验的 pyvenv.cfg 时才列出对应 site-packages 候选。包初始化和启动文件仅返回有界、禁止跟随链接的静态摘录。证据不执行解释器，也不授予命令权限。无法解析到版本化系统解释器或路径位于挂载边界时，保留原有独立审核。

Codex 工作区路由发现返回 discovery failed 或 discovery timed out 时，恢复窗口最长 45 分钟。退避逐步增加至 5 分钟并保持该上限，重试次数足以覆盖窗口。请求取消、任务时限和永久错误仍立即终止恢复。

工具失败声明的核验同时识别带字面参数的调用形式和紧随冒号的下一行错误。示例、引用和条件描述仍按普通文本处理。未记录的调用不会被当作执行证据。

## Harbor 文本模型的图像证据

显式不支持视觉的模型调用 Harbor `view_image` 后，Aide 提供有尺寸和调色板上限的近似像素网格，附带源文件摘要及裁剪坐标。网格同时提供最多 24 个连通区域的边界、格数和主要颜色，坐标以网格左上角为零点。区域以最常见颜色估算背景，使用八邻域和颜色距离阈值，因此可能合并或遗漏低对比度区域。网格只表示颜色分布，无法代替文字识别或独立验收。需要细节时可以按源像素坐标继续裁剪。支持视觉的模型仍接收图像附件。

当文本模型因重复查看进入恢复轮，恢复提示会标出模型刚提出的有效新裁剪。提示只引用同一已核验图像内、与上次不同的像素区域。模型须显式提交新的 view_image 调用，工具仍按正常流程核对权限、摘要和范围。

若模型在成功读取后声称 `view_image` 执行失败，运行时会对照最近一次主会话的有效回执提示模型使用实际证据。后续真实失败和子会话回执不会被视为主会话成功。

## Harbor 关联文件审核

Python 本地绝对导入可从入口的有限祖先目录推断候选包根，支持嵌套项目及 src 布局。候选仅用于匹配本次试次已观察并重新核验的文件，不能证明运行时导入路径。Python 入口的命令审核可优先展示本次试次已读取的本地静态导入、字面量兄弟文件路径、同根的绝对 runpy.run_path 字面量及其有限层级依赖，包括从文件起始位置读取的片段。兄弟文件仅识别简单路径拼接和 with_name 的同目录文件名；run_path 仅识别规范的同根绝对路径。候选路径只用于排序，仍受原有证据数量、字节预算和历史回执重新核验限制；无法解析的动态导入不作推断。

完整源码超过展示上限时，审核上下文可附带有限的完整读取路径和内容哈希索引。历史回执须通过实时核验；分段、失败和哈希不匹配的读取不会进入索引。索引不提供正文，也不替代依赖与副作用审核或执行授权。

同一文件版本的字节起始片段经试次文件桥重新核验后，已被该片段完整覆盖且位置与内容匹配的行片段和字节片段不再重复占用审核预算。版本或内容不匹配、无法核验或超出核验次数限制的片段仍保留原有处理方式。

文件提案的审核可附带本次试次中已完整读取或已验证写入的关联文件。Python 的静态导入、字面量兄弟文件路径和同根 run_path 字面量也可选择已观察的本地依赖；同版本的字节片段必须从零连续覆盖全文，逐段通过试次文件桥重验后才可作为完整正文。缺段、版本变化、摘要不符或超过 12 段时不采用。直接引用可逐层收集；用户请求明确写出的绝对路径也可作为输入证据，但须有完整读取回执。最多 12 个文件且正文合计不超过 32 KiB。每个文件均通过当前试次的文件桥重新核验路径和内容。未核验、已变化或超出预算的证据不纳入。包映射和兄弟文件引用仅用于选择已有证据，不能授予读取或写入权限。审核仍须独立判断提案，证据缺失时保留人工处理路径。

Harbor 的包管理器和 Vitest 测试审核可优先展示命令中明确指定的测试文件、根目录 Vite 配置及其已观察到的本地相对导入，最多跟随四层、十二个文件。超过剩余字节预算的候选不会阻止后续较小文件进入证据；必要的截断仍标记为片段。历史回执继续通过试次文件桥核验，排序和静态导入不授予执行权限，也不能证明测试发现范围或副作用。

对于测试命令，已观察的源码起始片段可用于发现静态本地导入。同一快照的后续片段可按依赖顺序展示。片段摘要和快照标识须匹配，历史回执仍须实时核验。排序不会授予命令执行权限。

## Harbor 文件写入权限

完整读取时，试次文件桥检查当前用户对目标文件和父目录的访问权限。若存在明确的权限拒绝，后续写入会在提交独立审核前说明目标不可写，避免重复审核。文件不存在时只检查父目录。权限检查只提供当时的回执，实际写入仍执行原有的路径、版本和权限校验，权限变化时可能失败。

## Harbor 固定环境前缀的审核证据

对于以 `NODE_DISABLE_COMPILE_CACHE=1` 或 `NEXT_TELEMETRY_DISABLED=1` 开头的字面命令，Harbor 可采集后续可执行文件和路径的只读候选证据。未知赋值保持不透明。证据不授权执行，独立审核和原有路径检查保持有效。

## Harbor Next 构建审核证据

对明确的本地 Next CLI 字面量 `build` 调用，Harbor 可采集默认 `/app/.next` 的只读路径元数据。该路径仅在同一请求包含准确的 CLI 路径时允许检查，文件桥不跟随链接或跨越挂载边界。项目配置可能覆盖默认输出目录，审核仍需核对配置和实际副作用。

审核优先展示已观察的项目配置、路由及常见应用源码，并在展示前通过试次文件桥核验当前版本。证据受原有文件数和字节上限约束。候选排序及元数据不授予执行权限，独立审批继续生效。

单次字面 Python 脚本调用可携带有限的普通环境变量，审核据此采集静态入口与解释器证据。仅在显式版本的本地解释器使用 `-P -S -B` 时，接受与版本一致的标准 site-packages 路径作为 `PYTHONPATH` 候选。重复赋值、动态展开、其他启动配置和越界路径不采集此证据。所有赋值和命令仍须独立审核，环境变量的值不会发送到元数据接口。 对已识别的字面 Python 脚本调用，同时采集解释器解析路径、链接和父目录权限，供审核核对启动边界。

## Harbor Python 审核的有界源码证据

在完整源码超过审核预算时，已读取且通过回执校验的 Python 文件可优先提供最近拒绝理由点名的类或函数片段。片段标注原始回执与相对行号，单文件最多 6 KiB。入口仍优先保留，历史内容继续通过试次文件桥重新核验。片段无法证明完整文件没有副作用，审核仍逐次独立决定。

本地静态导入匹配已有源码时，未观察到的候选不占已观察文件的候选额度。匹配结果仅调整证据顺序，不授权访问或执行。

已识别的字面 Python 调用即使带有普通数据环境赋值，也会收集显式参数的只读路径元数据。敏感环境覆盖、动态展开和越界路径仍不纳入该候选，命令继续逐次独立审核。

辅助审核命令引用单个图像时，Aide 附加最近的成功查看回执，包含源摘要、渲染摘要与裁剪范围。回执在可能修改状态的工具之后失效，只描述当时返回的图像，不能证明当前文件内容、模型理解或命令权限。相同版本和裁剪被重复查看时，运行时提示复用证据，并沿用有界暂停机制。
