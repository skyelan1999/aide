# Aide 连续工作与知识能力目标

用户于 2026-10-09 授权全部执行。总目标处于进行中；以下不是已经完成的功能列表。

截至2026-10-17的逐项证据、操作步骤、镜像身份、未验边界与下一步统一维护在[详细交接](../continuity-handoff.md)。本路线图保留实现机制和历史批次，不能将早期“待验”或一次专项通过直接当成当前整体状态。


当前状态以[主任务账本](../tasks/aide-continuity-knowledge-20261009.json)及其最新关联子任务为准。[Luna交接](../reviews/luna-acceptance-handoff-20261010.md)和[2026-10-10验收审计](../reviews/continuity-acceptance-audit-20261010.md)保留历史范围；下文历史阶段的“待开发／待验收”不代表当前源码。测试、实际页面、模型和外部设备验收分别记录，不能互相替代。

## 工作现场恢复

会话草稿与附件、文件草稿、目录、光标、滚动、星图镜头，按工作区隔离；刷新/重启恢复，不自动发送。

会话切换先捕获离开会话的输入快照，再将会话归属切换到目标，最后渲染附件和缓存目标输入。已捕获的快照继续写入原会话，不因导航取消；锁屏、恢复代际或工作区变化仍使写入失效。新建会话立即记录空会话场景，刷新保持在新会话入口。修复前附件渲染可能把目标的空输入缓存到离开会话，导致旧正文只能从“其他恢复草稿”寻找，并出现取消写入提示。修复后的实际 Safari 输入、跨会话切换及刷新恢复见[草稿导航验收](../tasks/chat-draft-navigation-20261015.json)。这不替代浏览器进程崩溃或配额耗尽验收。

工作台场景记录当前打开文件的根目录、引用来源与相对路径。刷新后重新从服务器读取文件；未保存正文仍由独立本地草稿恢复流程展示，用户选择恢复后才放回编辑区，不自动覆盖服务器版本。关闭文件清除打开位置。光标、选区和编辑滚动沿用文件恢复记录；服务器哈希不匹配时不应用旧位置。浏览器崩溃/重启完整恢复与真实 SSH 目录场景仍需验收。

候选提供同源共享恢复记录统计、JSON导出、导入预览和原子撤销；按工作区/类型列出序列化大小，浏览器使用/配额另列。导出不含其他打开标签页独有的即时快照，导入不替换正在编辑的标签页。统计、下载、导入冲突和撤销已有原生Safari证据；配额清理、保留期、真实容量/崩溃及跨设备消费者仍待完成。

锁定生效时会使当前恢复写入代际失效，并取消尚未提交的 IndexedDB 恢复事务；同标签页已同步写入的快照仍保留，避免锁前草稿丢失。VM 回归覆盖事务中途锁定和锁后陈旧调用。系统 Safari 的新源码交互复验仍待实际解锁后进行。

## 保存状态与冲突

区分本地记录和服务器保存；断网保留、409暂停、对比合并、重试、不静默覆盖。

## Markdown 历史闭环

正文+嵌入资源整版恢复；外部编辑检测、无实际变更不追加、存储与备份管理。

单文档历史统计和完整归档ZIP导出已提供，含全部版本与去重对象，导出校验摘要；原生Safari下载与独立解包已验证。当前已有完整历史ZIP导入、保留策略及对象清理接口和管理界面。2026-10-15指定入口的本机Safari已验收ZIP预览与合并、当前文件字节保留、去重及后续资源变更，保留/清理预览与取消；不可逆执行和完整服务数据备份仍未验收。具体边界见[Markdown历史](../plugins/markdown-history.md)及[当前验收](../tasks/markdown-history-storage-ui-20261015.json)。

## 真实环境验收

本地及可用SSH：创建/修改/保存/重开/恢复、跨会话审批、锁屏、Windows输入与长时间打开。

## 任务成果舱

目标、文件变化、执行、验证、证据、缺口、发布状态统一成果卡。

插件不确定节点新增[人工核查记录](../tasks/plugin-effect-checks-20261015.json)：保存操作者依据、结论和历史修订，成果舱只显示归属摘要和指纹。节点仍保留缺失执行回执的事实，不据此自动重放或恢复依赖；核查后的显式继续入口见[恢复继续验收](../tasks/plugin-recovery-continuation-20261015.json)：快照与会话／工作区绑定，旧图保留历史，不自动重放未知效果；后续操作仍受当前策略和任务 Hook 约束。真实提供商与外部效果联调仍待完成。

## 审批与授权管理

解释自动通过和人工原因，作用范围、有效期、撤销和全局同步。

## 连接能力仪表

SSH连接/目录/权限、解析器、插件工具可用性、模型连接及实际检查。

## 渐进索引

项目/目录范围、索引覆盖和预算状态、重点优先、不虚报全库。本地目录超过首轮目录容量后会保留枚举游标并逐步扩容到20,000项；本地续扫检查点采用 gzip 后 AES-GCM 加密并兼容读取旧格式。硬上限触发时仍报告部分覆盖。专项 Go 回归已通过；指定 start.command 启动后的 Safari 已观察真实引用目录持续增长及待复核状态，见[分批材料复核](../tasks/starmap-material-batches-20261015.json)。这些节点数不代表完整目录或正文均可读，云盘正文缺口、单次系统调用阻塞和端到端延迟仍待继续验收。

## 混合检索

关键词+可配置向量检索、原文精确检索、来源定位和内容指纹。

## 代码关系可信度

确定引用/候选调用/未解析显式区分，可选语言服务。

## 星图路径探索

节点间证据路径、按钮到服务和报告到来源，跳转行号或段落。

## 知识时光

按时间比较真实节点增改移除、历史依据与结论演变。

## 首批实现与边界

新增 `continuity.js` 使用同源 IndexedDB 保存工作区内的会话文字、附件与目录状态，以及文件未保存正文、读取hash、光标和滚动位置。设置“工作现场与本地草稿恢复”可关闭读写恢复；关闭不删除既有记录。单条恢复记录限 2 MiB，超限和存储失败明确提示。记录只在当前浏览器，不是远端备份；当前尚无配额清理面板、保留期或跨设备恢复。

会话重开按当前服务器配置的 workspaceId 隔离，文件恢复提示不会直接覆盖服务器。文件保存冲突暂停自动保存，读取服务器最新正文，提供当前正文、本地正文及合并编辑区；只有采用合并内容后更新保存hash。取消不放宽保存校验。保存成功仅清理正文相同的恢复记录，事务内检查，避免误删其他标签页的新草稿。同一文件在多个标签页中的不同草稿按分支独立保存；恢复相同正文时保留原分支所有者，后续编辑不会清掉另一个标签页的草稿。每个文件最多保存32个分支、合计8 MiB，超限时拒绝新记录并保留现有分支；标签页内光标和滚动快照仍各自独立。

忽略一个文件恢复分支时，共享的 last-writer 回退记录和当前标签页快照都按正文、读取hash、选区与水平/垂直滚动位置匹配。这样忽略旧视图不会清掉另一标签页后来写入的相同正文/基线快照。隔离回归覆盖同正文同基线但不同光标与滚动位置的两个标签页，并验证新标签仍能恢复幸存视图；该测试使用 VM/IndexedDB fixture，尚未替代 Safari 真实 IndexedDB 验收。

聊天草稿分支身份比较包含附件的根目录、引用来源、路径和目录标记。恢复后的附件标签同时显示引用来源名称与路径；来源配置已移除时回退显示稳定来源 ID，避免同路径的不同引用被误认成同一附件。该显示仅帮助辨认已保存的附件引用，不验证来源当前可访问性；发送时仍由服务端按现有来源和 AI 可见性规则校验。

编辑器正文与光标/选区/滚动状态的标签页应急快照采用 120ms 合并写入，减少长文档下每个键击都同步序列化全文造成的主线程开销；共享 IndexedDB 分支继续按 180ms 防抖更新。页面离开时取消待执行计时器，并立即把最新状态交给恢复层继续持久化。附件变化同样经过恢复调度更新快照。浏览器在强制终止前未能触发页面离开事件时，最多可能缺少最后一个 120ms 窗口的变更；浏览器存储故障或操作系统断电不构成持久性保证。该路径受恢复开关与 2 MiB 单条上限约束；超限会明确报错，既有 IndexedDB 草稿不被清除。定向回归验证 20 次滚动加一次输入合并为单份正文和视图快照，并验证 pagehide 使用最新正文。完整系统 Safari、崩溃恢复和长时间大文档性能验收仍待完成。

恢复读取发现损坏的标签页 JSON 快照时，会继续读取工作区隔离的 IndexedDB 记录；若持久分支可用，则用其修复该标签页快照。若没有持久记录，会保留损坏快照以避免伪装成已初始化的空恢复状态。发送或忽略会话草稿时，对损坏的标签页快照采用容错解析；清理 IndexedDB 分支不会因快照 JSON 无效而报错，也不会据无法解析的内容清除本地快照。定向 VM 回归验证恢复回退、发送/忽略后的分支清理；这不覆盖浏览器真实存储损坏或配额故障。

标签页快照的 `sessionStorage` 读取或写入遇到浏览器策略拒绝、配额不足等异常时，恢复层会将其视为不可用，并继续执行 IndexedDB 的持久化、恢复与分支清理；只有编辑器显式请求同步应急快照时才向调用方报告缓存失败，避免把瞬时快照误报为已写入。VM 回归通过抛错的存储实现覆盖会话/文件草稿写入和恢复、星图现场写入及发送后的清理。该结果不代表真实 Safari 配额或强制终止验收；若同步快照不可用且浏览器在 IndexedDB 防抖事务完成前强制终止，最后一段编辑仍可能丢失。

工作台轮询发现单条任务更新时，会对当前展示字段计算双 32-bit 内容指纹。未变化的历史任务卡片直接复用，保留已解析的 Markdown 与详情展开状态；只有字段实际变化的任务才重新创建卡片。指纹覆盖正文、推理、文件差异、审批、工具调用、模型名称和状态；界面语言及本地“忽略提案”状态也作为视图输入参与指纹，避免切换语言或忽略提案后复用旧卡片。任务卡片指纹现在逐项遍历已展示字段，不先把大型回答或补丁串行化成另一份同等大小的临时 JSON 字符串。会话轮询快照为最后一轮正文和推理计算内容指纹，并为可见任务的审批状态、决定记录、待确认问题及操作状态计算轻量状态指纹；等长答案替换和状态不变时的审批决定变化都会触发渲染。专项回归验证稳定内容复用、字段边界、对象键顺序、1 MiB 正文、模型/语言/忽略状态失效、等长正文与推理变化，以及最新和较早可见任务的审批变化。系统 Safari 长会话实测与大规模 DOM 性能数据仍待完成。

主工作台打开文件时，读取请求绑定发起时的根目录、引用来源、工作区恢复作用域、锁定代次、认证状态和当前文件引用。只有最新选择仍拥有编辑器时才能应用成功响应并保存打开现场；过期错误也不再干扰新页面。选择图片等独立查看器、新建文件或关闭编辑器会使旧文本响应失效。正常请求错误继续提示，登录表单内初始化恢复现场仍可完成。该修复针对主工作台 `openFile`，不代表独立文件页、查看器内部加载、真实 SSH 或完整工作台的全部竞态已验收。

普通对话运行中的最后一步思考由状态面板独占展示；该面板可以从实时流或已持久化思考恢复，避免轮询与 SSE 各插入一张相同卡片。已结束工具只进入持久化工具历史，实时列表仅显示尚在执行的调用；实际发生的多次调用不会按工具名或参数被隐藏。终态和无实时面板时仍展示持久化思考。发送区与超时提示使用同一停止入口，捕获会话/工作区/导航身份，避免重复提交；失败显示具体错误，成功后立即触发状态对账，不以请求确认冒充任务已停止。

## 第二批：历史读取与外部变更

打开历史列表时重新观察 Markdown 正文及直接引用资源，只有指纹变化才追加快照；当前文件不可读时仍提供已有历史并报告检查失败。正文与资源读取验证对象 SHA-256，工作区读取固定本地路径或 SSH 会话代际。历史窗口跟随锁定关闭并阻止锁定期间重开。

实际临时文件和 API 的三个 Go 回归（含 race）通过，浏览器组件锁定／解锁检查通过。本批当时尚未实现整版恢复，后续第三批已补充；后台持续检测、历史管理和真实 SSH 恢复验收仍待完成。

## 第三批：Markdown 整版恢复

可显式预览并恢复正文与已归档的直接引用资源；使用来源身份和每个文件当前摘要校验，恢复前备份，资源先写正文最后写，每项写后读回确认，保存操作记录。未保存草稿先处理，恢复时暂时只读，错误显示操作编号，不自动重复远端写入。多文件操作不保证跨进程原子性；异常中断记录管理与撤销界面、完整工作台与 SSH 真实恢复仍待验收。

真实临时文件/API 的恢复与冲突回归通过，浏览器组件对比范围／显式恢复并更新编辑器通过；剩余目标仍按原范围推进。

## 第四批：星图与会话光标恢复

星图按知识工作区身份保存浏览器本地视角、来源筛选、节点查询、知识/代码视图、关系视角与深度、选中节点、星域层级、动效开关、持续漂移相位与面板滚动。刷新或解锁重新加载后核对来源和节点身份；失效星域退回仍存在的上级。恢复不触发原文/RAG检索或模型请求；载入期间有新操作时不覆盖该操作。锁定前保存状态，锁定期间不写恢复记录。会话草稿另保存光标范围和滚动位置。

组件浏览器使用真实 IndexedDB：拖动、选中节点、来源筛选、关闭动效后刷新，星点位置和详情保持一致；代码视图、调用候选和向外2跳选项刷新后恢复。截图位于 `.agent-state/starmap-session-preview/recovery-before-final.png` 与 `recovery-after-final.png`。该预览仅含模拟图接口，未验证真实代码分析、工作区切换、锁屏联动或完整工作台会话光标。后续使用 `start.command` 隔离实例验收。

## 第五批：已保存文件位置与真实 API 验收

文件位置记录单独存储，不重复保存已提交正文。相同文件指纹且载入期间没有新输入/选区操作时恢复光标和滚动；指纹变化跳过旧位置。组件浏览器实际刷新保留选区3068–3119与滚动1351.5px；模拟外部指纹变化后保持默认位置，未应用旧记录。2026-10-14 系统 Safari 在隔离候选18544的项目文件 Markdown 编辑器中保存90段临时文档、把光标移至第50行附近并刷新；重新进入编辑态后，视口仍在第40至49行附近，光标仍在第50行附近。该实测证明本地编辑器刷新路径；SSH、浏览器崩溃、跨工作区与外部文件变化仍待验收。验收文档 `continuity-check/caret-recovery.md` 仍在18544临时工作区；应用提示删除为永久且不可撤销，故等待用户确认后清理。

通过 `start.command` 启动隔离真实实例 https://localhost:18211/，工作区和运行数据分别为 `.agent-state/continuity-runtime/workspace` 与 `data`。实际鉴权API通过文件保存、历史观察与去重、外部图片变更、正文和图片一起恢复；过期图片摘要返回409且正文未写入。结果为 `.agent-state/continuity-runtime/api-receipt.json`。该批 API 收据对应当时二进制，不覆盖后续实现。18211 已在后续批次重建，当前包含文件位置恢复、成果舱、引用文件操作、目录附件与来源 AI 可见性；完整界面验收仍待完成。新实例证书提示阻止浏览器访问，已请求用户亲自处理，未绕过。SSH未执行。18211暂保留供验收；生产9999未替换。

## 第六批：任务成果舱与原始执行证据

任务卡新增“成果舱”入口，将目标、工作区身份、模型计划、文件提案/应用记录、工具返回、验证报告、研究来源、未知调用及发布缺口集中显示。文件应用标记只说明历史记录，未读取当前文件复核；模型计划和验证报告保留为声明，不能推导独立验收通过。完成状态同样不代表发布成功。

接口 `GET /api/sessions/{id}/runs/{run}/outcome` 分页返回文件及执行摘要（默认100，上限500）；`GET /api/sessions/{id}/runs/{run}/outcome/evidence/E0001?digest=…` 返回对应工具完整参数/结果，编号按已有工具列表1起计数。摘要与原文指纹不一致返回409，必须重新打开；会话与任务归属检查、全局鉴权沿用现有服务。仅未完成的调用意图计入未知结果。执行日志入口保留，尚未在成果舱内展示日志时间线。

JSON导出为成果摘要：标注分页是否全部载入、文本是否截断及未包含完整原始证据，不称完整证据包。当前导出不冻结运行中任务的跨页快照；再次请求可能看到新增记录。浏览器内的数据仅按文本显示。关闭、会话切换和锁定会终止旧窗口更新。结构化发布回执尚未接入，因此发布状态明确为未记录；它不分析聊天或命令文本猜测发布成功。

后续输入与输出视图为 `run_shell` 中明确的 `>` / `>>` 目标增加独立线索，标记为 `command_redirection_unverified`，关联执行编号及证据摘要，并提供直达原始参数/返回的入口。线索不计入文件成果，不证明命令成功、文件存在或正文正确；只识别简单显式重定向，不尝试解析 shell 变量、子命令或复杂语法。定向 Go 回归覆盖引号内 `>`、连续重定向与 `2>&1`。系统 Safari 完整工作台可见验收尚待处理隔离候选的证书告警。

3项成果舱 Go race 回归通过，覆盖历史/声明边界、稳定编号与分页、完整证据/摘要冲突、归属/鉴权、非法参数、快照不共享可变计划，以及已完成意图不计入未知结果。最新候选二进制由 `start.command` 重启18211隔离实例，使用明确合成会话记录（未调用模型、无生产数据），真实鉴权API验证上述主要读接口；结果位于 `.agent-state/outcome-preview/api-receipt.json`。该二进制已包含文件位置恢复与成果舱。

组件浏览器实际打开、展开并读取原始参数与返回；390px窄屏内容宽354px，无横向溢出。截图 `.agent-state/outcome-preview/original-evidence.png` 与 `narrow.png`。组件API为模拟记录，不能替代完整工作台。点击JSON导出后，浏览器下载事件15秒超时，下载验收未通过，仍待修复或实际浏览器复核；深色主题、运行中分页变化、完整工作台锁态与SSH尚未验收。18211证书提示等待用户亲自处理，未绕过。

### 2026-10-09 引用来源 AI 作用域补充

引用来源增加“对工作区可见”眼睛开关，按工作区身份持久化，控制后续 AI 工具、附件和星图/RAG上下文，保留手动浏览。实现与实际验收边界见[来源AI可见性任务](../tasks/source-ai-visibility-20261009.json)。目录附件及右键入口见[附件任务](../tasks/file-task-attachment-20261009.json)。整体目标仍未完成，未进入发布。

## 审批授权管理首批

策略中的“管理审批授权”列出当前实例记住的规则：类型、工作区、根目录、精确载荷摘要、创建与到期时间。现有规则默认永久，与已有“永远记住”保持兼容。可将单条规则设为未来一年内的到期时间或永久，或显式撤销；服务使用 revision 校验，陈旧修改返回409。只匹配同一工作区、根目录及完整命令或文件提案，执行前检查到期，无法解析的有效期不放行。已到期的规则在用户再次显式记住后重新建立，不扩大权限。

撤销与有效期变更持久化并广播全局审批事件；不取消已经执行的操作。原有全部清空入口保留。管理UI已完成后述模拟接口组件检查，完整工作台尚未验收，也未部署到18211或生产9999；首次审批卡已在后续补充期限选择；审批依据解释和运行中变更的完整联调仍在本目标范围内。

本批实际验证：Docker `aide:local` 执行 `go test -race -buildvcs=false ./internal/server -run "TestApprovalRuleManagement|TestRunShellRequiresExactConfirmationForWrites" -count=1 -timeout=90s` 通过（3.671秒），包含规则清单、revision冲突、到期拒绝、显式重新记住、单条撤销和持久化，以及原有命令确认回归；JS语法与文档链接检查通过。此结果不证明浏览器管理界面或真实模型审批已验收。

### 首次审批期限与组件检查

命令确认及文件提案卡保留“仅本次”，记住操作可选择永久、1小时、1天或30天，提交时计算到期时间；服务在明确当前审批应答内验证并持久化。现有接口省略 expiresAt 仍按永久处理。已存在相同规则再次明确审批时可修改期限，不扩大匹配范围。独立审核记录增加时间及“审批通过不证明执行成功”说明；后续批次已将规则匹配依据写入运行证据；完整工作台和真实模型联调仍待验收。

实际 Docker Go race：`TestApprovalRuleManagement|TestApprovalRememberExpiryFromAnswer|TestRunShellRequiresExactConfirmationForWrites` 通过（4.301秒），包括无效期限不消耗应答、明确应答保存期限和重复应答409。组件预览抽取实际 app.js 管理窗口与期限选择函数，接口为模拟：浏览器选择1小时后按钮切换、到期时间修改后重读、单条撤销后显示无授权、关闭后焦点回到入口已观察。截图 `.agent-state/approval-management-preview/theme.png`（补齐实际深色主题令牌）。撤销点击观察曾超时，后续页面及模拟DELETE回执确认操作已完成，未重复执行。完整工作台、跨窗口广播、真实锁屏、首次文件提案期限和真实模型审批尚未验收；18211和生产9999仍未部署本批。

### 审批决策来源与成果舱证据

新审批记录区分人工确认、模型独立审核及记住的授权匹配，带工作区、根目录、载荷指纹；授权匹配记录额外带规则编号和当时期限。首次人工确认记录的是批准或未批准，文件提案批准仍需经过路径、工作区与版本检查。记住的命令／文件提案在放行前持久化决策记录，保存失败不放行；记录证明当时决策，不证明实际执行成功，不取消在途操作。

成果舱读取任务审批记录的独立快照，展示来源、原因、具体操作、范围及摘要。最多保留最近50条；旧记录未补造来源，明确显示历史来源缺失。完整审计长期归档、只读免审批路径依据和跨窗口规则撤销的实际联调仍需完成。审批策略不是操作系统沙箱。

实际相关 Go race 回归通过（6.273秒），覆盖匹配指纹、记忆来源、成果舱快照不共享可变审批记录、未知会话和保存失败不放行、人工确认保存期限及重复应答拒绝。浏览器组件使用模拟接口，实际打开成果舱并展开授权匹配记录，看到了规则编号、期限、范围及摘要；截图 `.agent-state/approval-receipts-preview/evidence.png`。完整工作台和真实模型尚未验收；本批未部署；源码推送记录见[审批检查点](../reviews/approval-checkpoint-20261009.md)。

另外运行现有 `TestAssistedApprovalNewFiles|TestWorkflowApprovalConflictAndPersistence|TestHarnessManualApprovalSaveFailureDoesNotRelease|TestSSHApply` 的 Go race 回归通过（13.011秒）。SSH 提案测试使用测试夹具，不能替代真实远端目录／写入联调；辅助模型为本地模拟服务，未调用付费提供商。

## 连接与插件能力仪表首批

设置新增连接与能力栏，将配置、工具登记与具体检查分开，按工作区/配置/凭据绑定结果；五分钟失效、重启清空，并发检查与配置中途变化不误采纳。支持本地/SSH根目录、来源列表、MCP发现、插件入口、文档依赖及模型列表。源码行为、实际回归和未验证项见[能力仪表](capability-dashboard.md)。本批尚未在完整工作台、真实SSH和提供商上验收，不能称连接诊断目标完成。


## 轨迹内的成果舱（2026-10-09）

- 轨迹一级入口统一为「历史 / 调用记录 / 成果舱」，移除任务卡上的独立成果弹窗入口。
- 成果舱默认选最新任务，可切换同会话其他任务；原始证据、分页、审批依据、缺口和摘要 JSON 导出沿用原接口。小秘会话仅提供对话历史，成果页显示无任务成果提示。
- 历史格式和压缩按钮只在历史页显示；成果摘要使用成果页自身导出按钮。切换页签、关闭轨迹及锁定会使旧请求失效，避免延迟返回覆盖新视图。
- 浏览器组件夹具验收覆盖三页签、历史任务选择、原始证据展开、快速切换和 390px 窄屏；使用真实前端源码与模拟 API，不代表生产会话完整联调。未部署、未发布。


## 索引配置首批

当前工作区可保存本地文件/目录/深度预算与重点相对路径，更新使星图缓存失效。优先处理已发现的重点目录，不把预算内结果当全库。配置API与实际扫描回归通过，组件UI保存及重读已操作；本地目录范围与续扫队列已接入，远端SSH续扫与大库性能仍待验收。详情见[知识星图](knowledge-map.md)。整体目标继续进行中。

## 混合检索缓存检查点

工作区可配置兼容 embedding 接口、模型和融合权重，默认关闭；密钥保存在 SecretVault。原文检索不请求模型。文档向量按工作区/提供商/模型/配置代次和片段内容身份加密缓存，查询向量实时生成；旧维度缓存失效后降级并重建。后端本机HTTP夹具已验证重复查询、冷启动、内容变化与模型变化；真实提供商、完整鉴权工作台与SSH联调仍待完成，生产尚未部署。

## Go 快照类型解析检查点

可选 Go 类型服务已接入当前工作区索引配置与代码图；只提升成功检查的已索引包具体绑定，接口/函数变量保持未确认。当前本机隔离鉴权工作台已实际保存重读配置、查看类型标签、点击源文件并选中对应行。完整项目依赖、SSH、Windows和其他语言的可选类型服务仍待验收或扩展。详情见[知识星图](knowledge-map.md)。总目标保持进行中。

## 系统浏览器成果导出补验（2026-10-09）

在 `start.command` 启动的 18211 隔离候选中，系统 Safari 从会话 #42 的轨迹切换到成果舱并点击“导出成果 JSON”。文件实际写入浏览器下载目录，4311 字节；解析后包含 2 份文件提案和 2 条执行记录，明确标注摘要导出、全部页已载入、文本有截断及未包含原始证据。SHA-256 为 `3add73be880aa438127142e9342e20a9f5cafc70bba16209b03473fa8a5ed79a`。收据为 `.agent-state/continuity-runtime/outcome-safari-download-20261009.json`，截图为同目录 `outcome-safari-20261009.png`。此前组件下载等待超时保留为历史失败，本次真实浏览器下载通过。会话为持久化合成验收数据，不代表模型执行；运行中任务跨页一致性与真实任务全链仍需单独验收。

## 当前源码 SSH/SFTP 复验（2026-10-10）

撤下记忆神经可视化并保留普通记忆兼容层后，运行双服务器隔离验收，`-race -count=2` 通过（28.223 秒）。覆盖远端记忆回读、工作区/自动系统文档/独立 SFTP 的 Markdown 整版恢复与冲突拒绝、来源文件操作、原文检索与时间线、渐进索引及独立进程续扫。测试前后源码 SHA-256 一致。收据见 [SSH 联调任务](../tasks/ssh-continuity-integration-20261009.json)。

这是容器内真实 SSH/SFTP 服务及 API 验收，未替代系统浏览器 SSH 工作现场恢复、物理断网、Windows 或真实模型/向量提供商验收。生产实例未更新；总目标保持进行中。

当前源码指纹 `1c117eae047bc3f424c8689c60fe33700959b91fb66b4656462225a30d6ede2f` 的完整门禁通过：server Go race 398.779 秒、TTS 2.861 秒、go vet 通过。日志 `.agent-state/verify-20261009T161646006596Z.log`。系统 Safari 的本地能力仪表检查见[能力仪表验收](capability-dashboard.md)。完整门禁与局部浏览器检查仍不代表总目标全部验收或已发布。

### 2026-10-10 Safari 锁屏同步验收

在隔离实例 18211 临时配置测试密码，实际验证后端锁态同步、工作台密码解锁、解锁后刷新不保持锁屏，以及原工作台解锁后原星图自动恢复。锁态代际依次为 1、3；这证明该次后端驱动路径，不能替代所有入口或长时间空闲验收。

左下角运行卡片的锁定入口点击未改变锁态，原因尚未确认，该项仍未通过。测试结束恢复原设置并移除本次创建的锁态文件；生产 9999 未改。实际记录见 `.agent-state/continuity-runtime/lock-browser-receipt-20261010.json`。

### 2026-10-10 锁定入口修复

锁定蒙版原先仅在悬停时启用命中；已配置密码时改为持续可点击，悬停仍只控制视觉呈现。增加 Enter/空格操作及未配置密码时的禁用和焦点状态。`node scripts/lock-entry.test.cjs` 覆盖真实绑定源码的鼠标、键盘、重复绑定与禁用状态；系统 Safari 在 18211 连续两次点击显示密码锁屏，一次密码解锁成功。键盘实际 Tab 导航仍未验收。临时配置已恢复，生产实例未改。此前无响应项由这次证据补齐；不代表全部锁屏场景完成。

### 2026-10-10 星图刷新恢复

系统 Safari 在隔离实例 18211 改变未执行搜索文字、工作区来源筛选和动效状态后刷新，三项状态恢复，页面提示未自动执行检索或 AI。拖动和滚轮操作已执行，但暗背景截图不足以证明精确镜头坐标一致，镜头精确一致性与跨工作区隔离仍待验收。测试后恢复原搜索文字、全部来源及动效，镜头归位。

### 2026-10-10 Safari code-path acceptance

Current full gate: 30 checks PASS; fingerprint `f1dd7d2f07601035d85d5804e9b0253de5db57ac9203448a786868e94808a2d4`; log `.agent-state/verify-20261009T173108678885Z.log`. Native Safari on isolated 18211 verified the one-step static candidate path entryPoint to collectEvidence at L8:9. Opening the relation source selected `return collectEvidence()` in the read-only viewer at L8. Evidence screenshots: `.agent-state/continuity-runtime/code-path-safari-20261010.png` and `code-path-source-safari-20261010.png`. This proves local candidate-path navigation, not runtime execution or type binding. Search and knowledge view restored; fixture retained. Production 9999 unchanged; SSH/theme/performance and release acceptance remain.

### 2026-10-10 File draft scroll recovery fix

Native Safari exposed a focus-order defect: restoring a draft preserved selection but moved the viewport back to the caret. Recovery now focuses with preventScroll before restoring selection, applies input updates, then restores scroll and dispatches the scroll event for the line gutter. Focused source regression passes. On isolated 18211, before/after refresh and explicit draft restore both show line 60 at the top and the same selected draft text. The server fixture remains 8000 bytes without the unsaved marker. Screenshots: `.agent-state/continuity-runtime/file-recovery-fixed-before-safari-20261010.png` and `file-recovery-fixed-after-safari-20261010.png`. This is local TXT acceptance; SSH/Windows and exact pixel measurement remain. Candidate restarted through start.command; production unchanged. Full gate requires a fresh run after this fix.

### Workspace isolation checkpoint (2026-10-10)

The isolated authenticated API switched to a second local workspace and read its distinct baseline. The original workspace configuration was restored and its server file remained unchanged. `node scripts/continuity-isolation.test.cjs` passed for same-ID chat, scene, file and file-view records, including stale and matching deletion. This uses an in-memory IndexedDB fixture, not Safari storage acceptance; actual browser workspace switching remains pending.

The recovery-scroll full run completed 31 commands with exit 0, but the source fingerprint changed during the run, so the aggregate gate is FAIL. A fixed-source full rerun is required before release.

### Live workspace transition defect (2026-10-10)

Native Safari at the isolated 18211 instance saved workspace B and the authenticated API confirmed the B path. Workspace A's unsent session #42 excerpt and file attachment remained visible. Settings read back the B path, establishing that this was an actual transition rather than a failed save. The original empty path was restored through Safari. `saveWorkspaceConfig` refreshes configuration, sources and files but does not reset or restore the workspace chat scene; its in-memory draft map is keyed only by session ID. This acceptance is FAIL. A storage-key fixture cannot substitute for the live transition. The fix must preserve A before switching, suspend recovery writes during transition, reject stale asynchronous responses, clear A scene state, and recover only B records; Safari A/B/A verification remains required.

### Live workspace transition repair (2026-10-10)

The workbench now persists the old workspace before saving its replacement, scopes the in-memory draft cache by workspace and session, suspends local writes while switching, invalidates pending session selection, rejects file-list replies for an old scope/location/query, clears the old scene, and restores the destination's scene. The workspace label updates immediately.

Native Safari on isolated 18211 verified distinct B unsent text without A's attachment, restoration of A's original excerpt and attachment, repeat B recovery, and B reload recovery. Final A was restored. Earlier contaminated B records were explicitly replaced with a disposable B draft for this test; no automatic migration of legacy contaminated drafts is claimed. The source VM transition test and lock-entry regression passed. The previous 32-check full PASS predates this repair and must be superseded. SSH transitions, standalone file/camera isolation, and unavailable Windows remain outside this browser evidence.

### Same-path file workspace isolation in Safari (2026-10-10)

The disposable standalone TXT route was opened in workspace A with an existing local draft. After switching only the isolated backend to B, reloading the same route displayed B's distinct baseline without A's recovery prompt. Restoring A and reloading brought back its prompt; explicit restoration selected `AFT-RECOVERY-20261010`. A's server file remained 8000 bytes without the draft marker; B's baseline was unchanged. The temporary tab was closed and original workspace configuration restored. This proves local same-path reload isolation for an existing A draft; it does not prove live standalone workspace transitions, a B draft, SSH or Windows.

### 2026-10-10: star map workspace defaults

When changing to a workspace without a saved sky scene, the map resets search, retrieval mode, filters, camera, motion phase and selection to defaults. Old AI questions, answers and retrieval batches are cleared. A saved destination scene is restored instead; asynchronous recovery does not overwrite input made while loading.

Safari on isolated port 18211 verified a live local A → fresh C → A transition without reload: C had an empty query and node retrieval; A recovered its previous query and RAG mode. The candidate was launched with `start.command`. This does not prove SSH scene isolation, Windows behavior or real model retrieval. The previous full run passed Docker Go race/vet but failed the session-click VM test because its fixture omitted the new draft-key helper. The fixture now loads the actual helper and the focused check passes; the full gate must be rerun.

### 2026-10-10: remote autosave and asset restoration

System Safari on isolated 18211 saved a Markdown edit through a real disposable SFTP service; direct remote readback matched. An external SVG-only edit produced a new history version with identical Markdown. Safari restored the prior resource, and remote SHA256 readback confirmed both the restored SVG and unchanged body.

The autosave switch remained disabled after history restoration until reload. This is an open UI lifecycle defect, so the whole flow is only partially accepted. Original autosave settings and source registrations were restored, and the temporary SFTP container/network and test credential were removed. This local fixture does not establish WAN SSH reliability or Windows behavior.

### 2026-10-10: restore callback writable-state repair

History restore now returns the editor to its prior writable state before invoking the successful update callback. This lets autosave recompute the control state correctly. Source VM checks cover success, request failure and stale workspace guards. Safari on isolated 18211 confirmed successful restoration followed by an immediately usable autosave switch, including enabling it without a reload; the original off preference was restored. The post-fix browser check used a local history fixture; remote body and asset restore were verified earlier through SFTP, with the defect then observed. Latest full gate remains in progress.

### 2026-10-10: incremental thousand-node browser acceptance

Safari on isolated 18211 automatically grew a one-directory, 1105-file fixture from 806 total nodes to 1111 without a reload. The source log exposed per-batch quotas and a 1732-entry catalogue limit; the actual API confirmed 1105 files and one directory ready with no limiting reasons. This demonstrates rendering beyond 1000 and incremental discovery under a configured budget, not unlimited indexing or measured large-library performance. Original configuration was restored and generated fixtures were removed.

### 2026-10-10: SSH workspace scene recovery

Native Safari on isolated 18211 opened a real disposable SSH workspace without inheriting the local draft or attachment. An unsent SSH-specific chat draft and remote child directory survived refresh. A standalone remote Markdown unsaved draft also survived refresh and explicit recovery; remote readback confirmed the baseline was not overwritten. Restoring the original local configuration and refreshing returned the original local excerpt and attachment. Configuration switching used the authenticated API followed by Safari reload; this does not establish live UI switching or WAN interruption handling. Temporary SSH credentials were cleared and the container/network removed.

The latest full gate completed successfully with 35 checks, including Docker Go race/vet, against content fingerprint `a1b1cb65ed56b5e981cbe1309636134c2f483ff10c983980ce664f8babd6d7de`. Completion of that gate does not close the remaining real-provider, Windows, performance or release acceptance.

### 成果舱系统回执（2026-10-10）

成果API将服务端持久化步骤file_application_receipt投影到独立systemReceipts，编号S+步骤序号，单条预览2400字符；摘要systemReceipts不计入模型提交的verificationReports。原始证据端点同时支持S编号，以任务所有权和name白名单限制读取，digest变化返回409。现存任务无需重跑模型即可展示保存的回执。完整原文和执行状态保留，不从completed推断本地验证成功：回执也可能明确说明待人工审批、远程未读回或工作区变化。

界面独立显示系统回执及历史范围提示，支持展开原始记录；JSON导出包含回执预览、哈希与截断标志，textTruncated涵盖回执。导出仍是摘要，不包含所有原始工具证据，也不重新验证当前文件。

Go race覆盖失败/待人工状态、长回执截断、独立快照、摘要分类、编号白名单、任务身份和digest冲突。原生Safari在实际9999会话40验证S0002原文与下载JSON4708字节，SHA-256 b7686477fa9bc92399f469213fd312456270448ec47216ab412d145aa24f8003。多分页运行中快照和发布记录仍待验收。

### 星图标签页隔离与首次失败恢复（2026-10-10）

星图现场记录按工作区与当前标签页保存，使用同步sessionStorage快照和IndexedDB共享回退。已有页面刷新恢复自身视角；新标签首次读取最近共享现场，不提供关闭标签后的多分支选择。首次索引请求失败后，自动同步先重试完整加载与现场恢复，再进入增量更新；恢复时不自动执行AI或正文检索。数值source VM通过；最终原生Safari验证两页独立镜头和相位，真实首次HTTP 503后自动重试仍恢复本页现场。详情非零滚动、嵌套路径、关闭标签后多分支和容量淘汰尚缺浏览器证据，见当日审计。

### 同文件标签页草稿与位置隔离（2026-10-10）

文件草稿和已保存位置现在同样优先使用标签页sessionStorage，首次新页从工作区内共享IndexedDB读取回退。已有标签刷新保持自己的正文、位置；保存/忽略仅清理本页匹配正文，不删除另一页不同正文的共享草稿。原生Safari实际9999验证本地TXT的A/B不同草稿分别刷新恢复，以及保存A后B保留并提示对比合并。仍未提供关闭所有标签后的多分支选择，也没有配额清理管理；SSH同文件、Windows及浏览器强杀证据未完成。

### 2026-10-10: closed-tab file draft branches

File recovery now retains divergent loaded-document branches in IndexedDB, scoped by workspace and file identity. A new tab offers a compact draft selector with saved time and UTF-16 text length; a live tab's own snapshot stays first. The user explicitly restores or compares a branch. Saving removes only branches with the saved body; ignoring removes the selected branch. Identical body/hash snapshots consolidate. Typing dismisses the stale recovery banner to prevent accidental replacement of newly entered text. Existing single-record drafts remain a compatibility fallback.

Each serialized draft remains limited to 2 MiB; each file's serialized branch array is capped at 32 records and 8 MiB. Exceeding either branch budget aborts the persistent transaction and shows an error; existing persistent drafts are not evicted. The current edit can remain in tab-local storage if that write succeeds. Browser storage quota may fail earlier; this is not a server backup or a whole-origin storage manager. Closing immediately before an IndexedDB transaction finishes remains subject to browser unload behavior. Chat/star-map closed-tab branch selection is not provided by this file-only change.

Native Safari on actual 9999 verified two different TXT drafts, closing both tabs, selecting Alpha in a fresh tab, saving Alpha, and comparing retained Beta against Alpha after reload. Disk readback exactly matched Alpha. Capacity and workspace isolation are source-fixture checks; SSH, Windows, quota-exhaustion UI and abrupt browser termination remain unverified.

### 成果记录分页版本（2026-10-10）

成果接口返回 `snapshot` 内容指纹；客户端加载下一页时携带该指纹。指纹涵盖完整成果投影，包括文件提案、工具返回摘要及原文指纹、审批、系统回执、验证报告、状态和会话标题。即使执行日志序号未递增，修改已有工具返回也会使旧分页失效。接口返回 HTTP 409；成果舱保留已有页以便查看，但停止追加、禁用导出，提供“重新加载成果记录”，显式丢弃旧页后从第一页重新收集。

运行中的任务会每 2.5 秒读取最新成果快照。用户仍停留在第一页时，新快照会替换该页记录，让逐步生成的助手回复、工具调用和成果变化及时可见；刷新会保留成果区滚动位置和已展开的证据区域。任务结束或面板关闭后停止轮询。若用户加载过后续页，发现快照变化就停止追加并提示显式重载，避免拼接不同时间点的分页数据。短暂请求失败保留当前显示并在下个周期重试。

导出字段 `exportScope.snapshot` 和 `consistentSnapshot` 标识已加载记录属于同一版本；`allPagesLoaded` 单独表示是否已加载全部页。导出仍是摘要，原始证据按编号及其独立指纹读取。该机制不冻结服务器任务、不自动重放工具，不证明文件现状或验收成功；旧 API 客户端不传 `snapshot` 时仍可访问，但不获得分页一致性保证。计算指纹需要遍历当前成果记录；大型任务的成本尚需专项测量。


### Recovery backup import and transactional undo (2026-10-10)

Settings / file rendering now accepts schema-1 aide-local-recovery JSON backups. Preview classifies new, identical and conflicting records. Identical values do not produce writes; conflicts are skipped unless replacement is explicitly selected. Imported values and prior values are archived in one IndexedDB transaction. If any current record changed since preview, the whole import is rejected. Cancellation, lock and write failure abort rather than partially apply.

Undo requires every target to still equal the imported value. Later edits reject the whole undo and retain its archive; successful undo restores prior records or removes imported additions atomically. Operations affect shared browser records only, never live tab snapshots, server files or task submission. A first-opened new tab can consume shared fallback data.

Import and undo archives each have a 64 MiB budget; ordinary records have 2 MiB and file branch arrays 32 entries / 8 MiB limits. Undo archives are excluded from record counts and exports, but included in browser usage. Automatic cleanup and retention are not implemented. Export envelope overhead near 64 MiB may exceed the import file limit; this boundary remains to be unified. Cross-device consumption and real quota/crash evidence remain open. Preview and undo controls below a long inventory also need layout refinement.


### Recovery management follow-up (2026-10-10)

Import preview and undo operations now precede inventory groups, keeping the action controls near the toolbar even after inspecting many scopes. Export checks the complete serialized envelope against the same 64 MiB file limit used by import, in addition to the incremental record budget. The earlier envelope-overhead gap is closed; no record is removed when an oversized export is refused. The directed fixture constructs records below the aggregate limit whose complete envelope exceeds it and verifies rejection. Actual maximum-size browser transfer remains unverified.

### Closed chat draft branches (implementation candidate, 2026-10-10)

Chat writes now retain divergent text/attachment snapshots in atomic `chat-branches` records per workspace and conversation. Branch limits match file drafts (32 branches, 8 MiB aggregate, 2 MiB each); rejection preserves existing shared records. Empty composers remove their current branch without erasing other branches. Recovery choices attach to the composer and adopt the selected branch explicitly, preserving the prior composer as another branch. They do not submit a task. Successful sends remove only matching text/attachment snapshots; new edits while the request is pending remain in the composer. Schema-1 recovery transfer supports these bounded records.

Source VM and storage fixtures pass. Native Safari on isolated 18211 exposed an ownership bug: identical restored content was consolidated into the new tab, then overwritten by its next edit. The fix retains the original branch owner; after closing all owned candidate tabs, fresh reopen presents both divergent text drafts, and explicit recovery replaces the composer without submitting a task. Further native acceptance retains a workspace attachment after closing the only candidate page; a verified middle-text caret persists across close/reopen, confirmed by the next character insertion. Full regression completed with all 38 commands successful and an unchanged source fingerprint (873f169db42ef5733c20e079f85b74f804d1fe522e371f4786ffa566e49dc465). Real quota/crash and Windows remain unverified. This is an implementation checkpoint, not full product acceptance or release.

### 当前会话输入与输出（2026-10-10）

轨迹中的“成果舱”入口改为“输入与输出”，默认展示当前会话总览。按轮次列出已提交任务、附件来源和插话／排队补充；最终回复按任务模式选择（对话取 chat，自主执行取 agent，审查取 review，方案取 propose，规划取 plan），其他阶段回复与工具记录折叠在运行过程内。系统文件应用回执不作为模型回复。成果展示文件路径及提案／应用记录，并保留单轮调用、审批、验证与原始证据入口。未发送草稿不计入；历史分页显示已加载／总轮数，并可加载更早内容。应用记录仅表示当时已有记录，不证明当前磁盘状态。

成果 API 新增 inputs 与 outputs 投影：复制附件和补充指令，回复摘要最多8000字符，保留完整正文指纹；不暴露推理字段。原分页快照涵盖新增字段。Safari 在隔离18211验证总览、三段布局、单轮详情和返回总览；验收使用明确标记的历史接口夹具，没有产生模型调用。真实附件及回复展示另由源回归覆盖。生产9999尚未替换，窄屏、暗色及 Windows 原生验收未完成。

总览中的“助手回复”计数只统计实际记录到最终回复正文的轮次。失败轮次仍显示错误，但不会冒充一条助手回复；定向回归覆盖一条真实正文与一条无正文失败任务并存的情况。

### Shell 写入目标证据边界（2026-10-12）

当 `run_shell` 调用参数中显式声明 `>` 或 `>>` 文件重定向时，输入与输出总览及单轮成果详情可显示目标路径和工具调用编号，作为“命令写入目标线索”。它不计入已验证文件成果，也不证明 shell 执行成功、文件存在、内容持久化或当前文件仍匹配。详情保留原始执行证据入口；要确认成果，必须单独读回文件并记录验证。对话命令中的引号内容和 `2>&1` 文件描述符重定向不会被记成文件路径。该解析是有限的 shell 语法线索，不等同于通用 shell 语义分析。

### 设置选项顺序（2026-10-10）

设置导航按日常查看、模型与执行、个性与交互、数据维护排列：外观、语言、文件查看与渲染、知识索引、模型参数、执行策略、权限管理、连接与能力、aide 性格、语音助理、虚拟形象、无障碍、消耗统计、归档、配置备份、账户、系统日志、软件升级、关于、恢复出厂设置。首次打开默认外观；本次打开期间选择的页面保留。文件页先展示常用查看与编辑选项，随后历史版本、草稿恢复及存储管理；语音页先名称和模型，再输入、调度、回复和音色。仅修改 schema 顺序，配置 ID、值及保存逻辑保持兼容。

### File draft ownership follow-up (2026-10-10)

A directed restore-then-edit fixture reproduced the same ownership loss in file drafts: a fresh document restoring identical text replaced the previous owner, and the following edit removed the older draft. File writes now retain the original owner when consolidating identical snapshots; divergent edits create their own branch. Tab-local caret and scroll snapshots remain separate. Directed storage regression passes, including branch count and aggregate budget guards. Native Safari current-candidate acceptance and final full regression are pending; no production deployment or release is claimed.

### 可撤销恢复记录归档（候选，2026-10-10）

恢复存储分组新增“归档此范围”：先显示范围、记录数量与序列化大小，再显式确认。归档事务比较该范围全部记录，包括预览后新增的键；任何变化、取消或备份写入配额失败均不提交删除。归档保存同源撤销备份，原有标签页与服务器文件不变；现有标签页继续编辑可重新生成记录。恢复归档检查所有目标键仍为空，拒绝覆盖新记录。撤销备份仍占空间并单独显示大小，不将活动记录数量减少声称为释放浏览器配额。它不包含自动保留期、永久清理或跨设备归档；归档备份不含在常规恢复导出中。源/VM回归已通过；当前候选原生Safari和新完整回归待完成。


## 开发交接：历史管理与恢复空间

本批增加Markdown单文档完整历史ZIP导入（预览/校验/合并）、版本数与天数保留策略、同一历史身份目录的未引用对象预览与清理。保留默认关闭且始终保留最新版本，不自动删除源文件。恢复记录支持按范围归档、冲突校验撤销，以及单条永久清除撤销备份以释放相应存储。浏览器撤销备份后续已增加显式启用的按天保留策略，默认永久保留；可见且解锁时每分钟维护。跨设备路径自动映射仍未实现。新增实现尚未行为验收，后续按用户指定由Luna执行系统Safari、真实环境及full，并报告开发缺口；不能将语法/编译通过写成产品验收完成。详细API与边界见[Markdown历史](../plugins/markdown-history.md)。

### 结构化发布记录（2026-10-10，待运行验收）

“输入与输出 → 此轮详情 → 缺口与发布”支持选择发布记录 JSON，预览后显式确认导入。记录包括 tag、提交、观察时间、发布 URL、资产名称/字节数/本地 SHA256、部署声明；服务器补记录时间、来源和摘要，保存到对应任务。显示统一标为操作者记录，不把模型回复、工具命令或导入内容认定为独立发布验收。记录随成果 JSON 导出；任务快照覆盖记录变更，跨页旧快照不能混入新数据。

已保存的发布卡展开后显示发布来源 URL，并将不含凭据、查询参数或片段的 HTTPS 地址作为独立链接打开；禁止窗口 opener 和来源页引用信息。异常或旧记录中的不安全地址保留为普通文本，不能执行。来源入口不改变操作者记录的核验边界。

接口：`POST /api/sessions/{id}/runs/{run}/outcome/releases`，沿用鉴权，载荷为 `{snapshot, receipt}`。文件选择器分段读取并压缩 JSON 字符串以外的格式空白，不以原始文件的 64 KiB 拒绝导入。接口以资产数、字段长度及 JSON 最坏转义开销计算结构化处理预算，浏览器使用同一预算；它不是项目文件或单个发布资产的上传限额。快照不匹配 409，最多 50 条，相同摘要幂等；持久保存失败回滚内存记录。服务器来源、摘要、记录时间不能由导入者指定。字段定义和生成方式见 [发布记录说明](../reviews/release-receipts-20261010.md)。

### 自动保存的陈旧回调隔离（2026-10-10，待验收）

自动保存组件的异步成功/失败、恢复存储写入失败、恢复读取失败及忽略草稿完成回调同时检查页面代次与当前文件身份（根、来源、路径、工作区）。切换后旧错误不会改写新页面状态或打开冲突对话框。已经发出的保存请求不自动取消或重放；本地恢复操作仍针对最初捕获的文件键。新文件激活清除旧saving视觉状态。冲突正文读取的同步异常和异步拒绝均按读取失败处理；保存队列在finally释放本次占用，避免异常使busy标记残留。仅JS语法检查与源码审阅，运行验收交给Luna。

### 成果详情的持久化执行时间线（2026-10-14，待系统 Safari 验收）

单任务成果详情新增折叠式执行时间线，首次打开时才读取独立 journal API；每页最多100条，使用最后事件序号继续分页。任务仍在运行且时间线已展开时，复用成果轮询节奏增量拉取新事件；首次收到终态时仍读取最后批次，之后才停止轮询。读取失败提供显式重试。每条只显示持久化时间、序号、阶段、事件类型、工具名、调用编号及摘要指纹，不复制参数/结果正文，也不把 `tool_dispatch` 解释为成功。无效或截断日志警告由 API 原样显示。关闭面板后沿用现有 generation guard，迟到响应不会更新已关闭的 UI。

定向回归覆盖按需请求、派发/结果语义、摘要指纹显示、序号分页、终态最后一条结果排空、读取失败重试与损坏尾记录警告；`scripts/outcome-pagination.test.cjs` 通过，国际化和文档检查通过。系统 Safari 尚未检查窄屏、展开期间的实时增长和长时间日志滚动；本次不宣称浏览器验收或推送完成。

### 真实 SSH/SFTP 联调运行器（2026-10-14）

双服务器验收默认使用缓存的 Go 1.26 容器作为客户端，避免 `aide:local` 镜像缺少 Go 编译器导致测试没有启动。`AIDE_SSH_GOMAXPROCS` 与 `AIDE_SSH_GOFLAGS` 可调整资源并发；`AIDE_SSH_RACE=0` 可在受限机器内存下进行真实协议联调，默认仍开启 race。2026-10-14 当前源码在 internal-only 临时网络、只读源码挂载和自动清理下完成一次完整非 race SSH/SFTP 联调（11.031s，记录于任务台账）。race 模式运行至远程渐进覆盖时被系统 `SIGKILL`，因此只记为资源受限、未通过验收；完整 race 与真实用户主机 Safari 交互仍待验证。

### Real SSH/SFTP acceptance runner (2026-10-14)

The two-server acceptance runner now defaults to the cached Go 1.26 client image so it does not start without a compiler in `aide:local`. `AIDE_SSH_GOMAXPROCS` and `AIDE_SSH_GOFLAGS` control build concurrency; `AIDE_SSH_RACE=0` permits protocol acceptance on memory-limited hosts while race detection remains enabled by default. One full non-race run against disposable internal-only SSH/SFTP servers passed on the current source tree (11.031s; see the task ledger). The race run was terminated by `SIGKILL` during remote progressive coverage and is not counted as a pass. Full race acceptance and Safari interaction with a user-configured SSH host remain open.

### 正文交付与收尾检查

收尾检查保留实际执行计数，同时将计划中的pending/in_progress项视为需要核对的未交付工作；即使只调用过update_plan，正文任务也不会直接绕过检查。检查总数仍受任务执行策略约束，completed/blocked计划和无计划简单问答不额外触发。收尾提示带回原始目标，要求复用已有成功读取、追加未交付正文、直接面向用户回答，避免把内部自检当成新的任务。重复工具记录仍如实保留；提示约束不等于保证模型永不重复调用，真实提供商验收另记。

相对复杂需求在首轮真实执行前先形成工作计划：`update_plan.explanation`承载方案思路、关键取舍和验证方式，`plan`按顺序列出调查、实施与验证/交付步骤。执行循环识别明确的多阶段或复合动作请求；尚无计划且没有非计划工具账本时，若模型提前发起其他工具、把计划与其他工具混在同一批，或直接给执行结论，最多2次要求只调用`update_plan`，被拦截调用不进入真实工具账本。计划回执后继续推进，不新增用户确认；简单问答、已有执行账本的恢复任务，以及“第一步必须”“直接执行”等明确直接行动指令不套用该门槛。计划仍是工作意图，不是执行证据。

执行循环另设有界进度反思：普通任务连续12次工具调用后检查一次；原用户提示明确包含“第一步／下一步必须”“第一条命令”“不要重读”等直接行动约束时，连续3次调用即检查。审查输入包含原目标、当前计划和最近工具账本，重点识别更换参数的同义读取、偏离指定动作及已有证据却未实施；每个执行段与完全重复调用反思共享最多2次预算。进度反思只追加纠偏上下文，不锁死当前工具、不授予新权限，也不替代辅助审批；模型或JSON失败时使用确定性的推进实施／交付建议，不把反思器自述计为执行证据。

已批准文件落盘后的续接保留最近16条工具回执，单条参数与结果分别有界截断，并以`omittedEarlierToolResults`明确未携带的早期记录数量。续接载荷仍受26000字节上限约束，原始目标、已读回文件哈希和未完成任务分别保留；近期账本用于避免重复调查，不把历史回执提升为新的命令、目录或发布授权。

原生环境导览在普通会话中继续常驻，不随已退役插件开关消失。强执行合约尚不能证明动态目录清单的版本，因此合约请求不注入该清单，并明确提示仅依据已绑定附件和带执行证据的读取形成提案；普通会话导览不受影响，动态清单也不会被伪装成已覆盖证据。

真实千问复测另发现无计划、无工具时只回复一句将写作的承诺。对明确产出请求中的简短单段执行承诺补有界检查；不把引用、能力问答或已有多行正文一概当作失败。若达到检查或轮数上限仍只有承诺，明确返回尚未交付，保留前面的阶段记录。此判定只覆盖明确承诺形式，不是对所有正文完整性的通用判卷。

### 中断正文的会话历史

`interrupted_output.go` 从公开响应阶段收集正文，排除思考、内部计划/提案和工具数据。正常完成保留各段交付；停止、暂停或失败时带任务编号和未完成状态写入会话历史。可选`sourceRunId`仅用于本地归属与幂等，模型请求中剥离，不作为新的执行或审批证据。

旧会话中只存在于任务步骤的中断正文，在仍有明确用户轮次归属时加入只读上下文投影；重复提示按可确认顺序匹配，数量不符的歧义记录不猜测，恢复链沿`resumedFrom`查找仍保留的原用户轮次。没有保留用户轮次的已压缩历史不重新插入。新一轮收尾或压缩前才持久化补回的正文；上下文预览不写会话。压缩前保存补回内容，失败时保留原状态，再按既有预算与快照并发检查折叠。补回正文计入助手历史统计和预览指纹。

流式等待期间停止保留已经接收的正文。已产生正文的流式错误不盲目重放同一请求，保留部分结果并报告真实错误；尚未产生正文的请求维持既有重试。暂停/超时检查点追加当前半段正文与续写要求，恢复不重复前段或已完成工具；取消仍不等同暂停或自动恢复授权。真实端点及重启验收结果见对应任务，不由单元回归推定。
流式请求从发送前开始计算无数据等待，响应头到达时刷新计时，兼容性重试也受保护。超时取消当前 HTTP 请求并返回可重试的超时原因；父任务取消仍按原路径传递。
模型流空闲超时采用可识别的超时错误，进入既有的有界重试策略。max 和 xhigh 推理默认空闲上限为 16 分钟。本地进程可用 `AIDE_MAX_REASONING_STREAM_IDLE_SECONDS` 指定 60 至 7200 秒的整数，非法值回退默认值。其他推理级别仍为 3 分钟，单次请求总时限保持 2 小时。SSE 注释心跳不重置数据空闲计时。

## 旧任务重试的输入边界

重试选定历史任务时，仅重放该任务输入之前的对话，不带入后来的请求或待重生成的原回复。优先按消息的来源任务标记定位；旧记录可用明确的一一对应或原请求快照恢复边界。压缩后不能建立可靠边界时返回409并提示重新明确上下文，不静默改用当前最新话题。当前权限、Harness和附件仍正常重建，原会话记录保持。实现、初轮真实模型问题及验收进度见[重试／隐藏活动验收](../reviews/2026-10-15/outcome-hidden-active-live.md)。

## 2026-10-17 总览外部活动同步

成果总览打开时读取一次当前会话；匹配会话的全局事件及重连可刷新初始无活动视图，运行中轮询、终态仅停定时器，关闭／锁定／切换才撤销读取归属。在途事件合并一次尾随读取，重叠定时tick跳过。完整当前ARM候选和Safari已复验32→64、详情返回65、终态再启动66及重启后67；见[修复报告](../reviews/2026-10-17/outcome-external-events.md)。这不证明逐token的成果详情临时正文、绝对分页选择序号或当前二进制已公开发布。

## 2026-10-18候选：已保存阶段投影

[当前专项](../reviews/2026-10-18/outcome-staged.md)将chat步骤已持久化的`OutputSegments`纳入成果投影和快照摘要；总览和详情共享有界预览，按全文摘要避免最终正文重复。运行中先呈现已经保存的阶段，失败/暂停保留片段并显示未正常完成，完成后不保留运行提示。输出预览的完整性独立于文件/执行分页。任务快照拷贝片段切片；摘要覆盖未显示片段，避免隐藏变化沿用旧分页快照。

同批续验会话绝对轮次选择器：总轮次元数据存在时，以它减倒序偏移，不再使用已加载窗口长度。候选已完成隔离Safari核心与重启验收，集成full128与main门禁通过，源码936696c2已push并独立核对，未部署生产或发布新完整包；原12项、真实提供商外部效果、真实向量和接收设备边界没有因此关闭。早期批次的待验或失败记录仍保留为当时事实，当前状态以专项任务和最新收据为准。
