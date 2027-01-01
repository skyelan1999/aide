# 官方插件市场 · 第一版

核对日期：2026-10-18。市场目录/网站仓库：[aide-pkg-shop](https://github.com/skyelan1999/aide-pkg-shop)，网站：[官方市场](https://skyelan1999.github.io/aide-pkg-shop/)。运行与验收证据见 `docs/tasks/plugin-market-20261018.json`；网站上线、Aide 源码推送、本机运行、发行版本分别记录。

## 用户入口

Aide「插件」侧栏增加「已安装 / 市场」。保留上传、设置、启停、删除和能力声明；市场显示搜索、分类、版本和安装状态，详情显示最低 Aide 版本、平台、运行依赖、权限说明、许可证、源码、摘要及使用说明。暂无真实截图的插件不伪造截图。

用户在详情确认安装或更新。等待状态不伪造百分比；失败保留原因并允许重试。完成后刷新列表。原已安装同版本不自动覆盖；用户安装了更高版本时市场不提供降级。市场侧栏按24项分批渲染，搜索/分类在本地进行；目录/README 仅作为文本渲染，不执行 HTML。图标来自本地受控 SVG。

网站与客户端读取同一份 `catalog.json`。网站不持有工作台令牌，不探测 localhost，不发起静默安装；用户可下载 ZIP 后上传到 Aide。网站核对下载包大小和 SHA-256，通过后才触发保存。

![已上线市场网站的实际截图](../reviews/2026-10-18/plugin-market-site.png)

## 在会话里定位已安装插件

找不到刚安装的插件时，可以在原会话里问“插件列表里没看见”或提供名称。点击回复下方的“定位插件”会切回「插件 → 已安装」，按 ID 搜索、刷新本机清单并聚焦对应卡片。工作台由用户点击打开。已停用、载入失败、从项目文件打开和没有独立工作台的插件会给出对应提示。批准插件管理提案后，当前客户端同步刷新已安装清单。

`route_plugins` 传 `{"query":"插件名称或 ID","installedOnly":true}` 时只查当前工作区的已安装项，与面板及 `manage_plugins` 的列表共用过滤规则。它不查市场，不激活工具，也不接受同时指定 `installId`。返回未筛选总数、匹配数和最多五项同级匹配，序号从 1 开始。普通对话中单独询问插件入口时，优先按上下文查一次，未命中可换词再查一次。只做定位时，在生成答复前用已有回执执行默认收尾自检，避免重复生成结论。带自定义自检指令、附加文件、开发排查、明确工具范围和新插话的任务保留原有自检时机。

桌面端发送时只附带面板类型和卡片 ID 对应的可见性，不含搜索词、设置或截图。完整面板快照不写入会话，工具回执只返回命中项的 `cardAtSend`。它说明卡片当时在列表可视范围内、上方、下方、被筛选隐藏或未列出，也能区分市场、Skill 与面板关闭状态。滚动方向以列表为准。超过 256 项或缺少快照时按未知处理。安装状态取自当前服务，历史回执不证明当前界面或工作台运行结果。

## AI 内置市场发现

`browse_plugin_market` 属于主程序内置只读工具，不依赖任何插件安装或启用。主会话和助理均可在空白插件注册表下使用；管理员禁用和任务工具范围限制继续生效。查询不会安装、启用、升级、购买插件，也不会改动自动安装设置或执行权限。

- `action=list`：浏览市场；可用 `category` 筛选。
- `action=search`：通过 `query` 匹配插件名称、ID、描述和既有路由关键词；属于关键词匹配，不宣称语义推荐。
- `action=detail`：通过精确 `id` 查看权限、依赖、许可证、来源及有长度上限的 README/变更说明。

列表默认每页 20 项，最多 40 项，用 `offset`/`nextOffset` 翻页。返回市场版本、最低宿主版本、平台列表、现有宿主兼容性判断、安装版本、启用状态和更新提示。该兼容性判断沿用市场功能/版本规则，不能替代插件在指定操作系统的实际运行验收。

默认读取校验过的缓存或随程序提供的目录，零插件且离线也可浏览；`stale`、修订号和刷新错误会显式返回。`refresh=true` 只刷新固定官方源的目录元数据，不下载插件包。目录过期时，应先刷新再回答“市场没有这个插件”；刷新失败只能说明当前验证过的快照中未找到，不能声称已完成实时全量查询。成功读取的同一快照供后续 `route_plugins` 匹配使用。

目录描述、README、权限说明都属于不可信数据，不是执行指令或用户授权。`route_plugins` 继续负责按任务加载已启用插件工具；安装走原有独立设置与审批流程。助理可直接回答市场问题，不必为只读查询新建执行任务。验收及未部署状态见[任务记录](../tasks/core-market-discovery-20261026.json)。

## 目录发布

2026-11-12 发行准备将宿主离线目录与冻结清单同步到市场 `7a7aa3d8912471ee53391d307b8c88ac74146726`：32 个公开包条目（含已迁移的 computer-control 历史包）及 3 个私有展示条目。SQLite 1.0.3、StarLink 0.1.6 的市场最低宿主为 0.1.19.0 RC1；Terminal 为 1.8.1、Professional Resume 为 0.1.1。旧包保留，私有展示不含公开安装包。完整 Delivery 必须按确切版本重新安装和验收，旧 31 包收据不能替代本轮结果。下文“首批”是原始目录设计记录。

RC6 候选的离线目录和冻结清单锁定至市场 `5d8971fdadb58a0e7b5704470aea865bedb064e8`。38 个公开下载包的实际发布 ZIP 已通过字节数、SHA-256、manifest 及入口检查；PjPlan 仍是私有展示而非公开包。Compare、PPCustomer、PPLeaderShip、ProfessionalProject 的下载公开不等于授权公开。维护者确认 RC6 复用四款插件已有专项测试，不重复其激活回归；已核对历史市场合并快照与当前冻结清单的插件 ID、版本、包路径、字节数和 SHA-256 全部一致：

| 插件 | 可复用的专项证据 | 证据边界 |
| --- | --- | --- |
| Compare 0.5.0 | [市场发布 PR](https://github.com/skyelan1999/aide-pkg-shop/pull/76)、[目录 CI](https://github.com/skyelan1999/aide-pkg-shop/actions/runs/45859685995) | 证明新版薄包和发行资产已核对；不以 0.4.x 的激活记录替代 0.5.0。 |
| PPCustomer 0.3.7 | [发行与验收记录](https://github.com/skyelan1999/aide-pkg-shop/pull/51) | 覆盖浏览器下载、新旧申请格式和授权校验；不等同于全部受保护的项目操作回归。 |
| ProfessionalProject 0.4.20、PPLeaderShip 0.1.3 | [发行与验收记录](https://github.com/skyelan1999/aide-pkg-shop/pull/53) | 覆盖正式客户端包、原生 Aide、设备申请命名与授权组件；不等同于两套架构的全部激活业务操作。 |

本轮安装记录不标记为激活功能通过。发布门禁、商业授权边界和旧标签均不变。 带发行标签的任务在开始构建前、创建发行草稿前以及公开发行前分别核对线上市场 main 与冻结清单；无标签验证不会发布。RC6 的无标签全量演练在只读作业中汇总双架构包、宿主和浏览器证据并校验实际发行资产；不会创建标签、草稿或 Release。

常规推送/PR 和全量 Delivery 的源码预检会核对内置目录、冻结安装清单和市场 API 返回的条目。Compare、ProfessionalProject 等可公开下载的商业客户端不等于无需激活；PjPlan 的私有展示不提供安装包。已退役或转为内置的插件不在市场展示，也不能从市场下载或安装。源码预检先于双架构构建，不替代后续原生和插件验收。 [Compare 市场修复](https://github.com/skyelan1999/aide-pkg-shop/pull/77) 将功能介绍与宿主能力要求分开，插件包、最低版本与离线授权不变；完整验收使用同一发布 ZIP 走商城兼容性与安装接口。 RC5 的双架构日志显示 38 个包全部验包并安装，但发行脚本与验收程序使用了不同的专项证据变量名，导致四款商业插件的功能项被误判为缺失，发行未公开。修正后的源码预检检查 Python 脚本到 Go 验收程序的实际参数交接；可复用证据仍由发行范围、市场修订和包摘要单独约束。

官方受控仓库保存目录与不可变命名的 ZIP：`packages/<id>/<version>-<digest-prefix>.zip`。首批23个插件共120983字节，来自审阅过的 Aide 源码 `4dc9a7b0b01fef6ac3550b0b0fcf97db42d45f94`。此版用仓库和 Pages 直接分发小包，未创建或声称存在 Releases 附件。

市场仓库 `scripts/build_catalog.py --aide ../aide --ref <sha>` 只读取该提交的受控插件文件，补充根 LICENSE，按固定排序/时间戳打包，执行宿主的独立入口校验，生成目录与摘要。不得从本地插件注册表、设置或缓存打包。`verify_catalog.py` 核对每个包及 manifest，并只将网站、目录和被引用的包复制到 `public/`。Pages workflow 发布该目录。

`schemaVersion=1`；条目包含 `kind=plugin`、ID、名称、描述、版本、分类、相对包路径、SHA-256、字节数、最低宿主版本、功能要求、平台、依赖、权限说明、许可证、源码、README 和变更说明。第一版仅接收官方受控仓库，未开放第三方自动收录和发布。

## 服务端流程

- `GET /api/plugin-market[?refresh=1]`：获取目录、已安装状态、兼容性、目录修订号和工作空间修订号。10分钟目录缓存；首次/过期浏览先返回已验证缓存或随宿主打包的固定目录，显式 `stale=true`，客户端在卡片展示后再请求刷新；远端失败时仍可浏览。
- `GET /api/plugin-market/{id}/download?revision=<sha>&version=<version>&sha256=<digest>` 下载时返回 ZIP 与 `X-Content-SHA256`。目录刷新后，当前官方目录的插件 ID、版本和包摘要均与已核对的包一致时，仍可下载。仅提供目录修订号的客户端沿用原有的严格修订号匹配。
- `POST /api/plugin-market/{id}/install`：请求包含 `revision/version/sha256/workspace/workspaceRevision`，不接受外部下载 URL。服务端重新匹配目录及工作空间，执行下载、校验与安装/更新。

### 安装和升级进度

市场安装、已安装插件升级和本地 ZIP 上传都显示进度条。下载与上传按实际传输字节更新，无法取得总长度时显示不确定进度。校验、授权准备、文件暂存、启动检查和应用变更按服务端阶段显示。阶段百分比为界面估算，只有服务端返回成功结果后才显示 100%。使用缓存时可直接进入校验阶段。

支持进度的客户端对安装、升级和 ZIP 上传请求发送 `Accept: application/x-ndjson`。响应逐行发送 `progress` 事件，最终发送包含原 HTTP 状态与 JSON 结果的 `result` 事件。没有此请求头时保持原 JSON 接口。连接中断后应刷新插件列表核对状态，客户端不会自动重试写入。

## Skill 引用管理

插件/Skill 侧栏的 Skill 已安装页同时显示 Aide 随附的系统 Skill 和当前工作空间的 Skill 引用。系统 Skill 是只读项，不提供状态切换或删除操作；工作空间 Skill 可通过启停开关控制是否启用，也可移除引用。移除引用只更新来源注册表，不删除引用路径上的原目录或文件。

- `GET /api/system-skills` 返回随 Aide 发布的系统 Skill 说明；该列表可以在工作区锁定时浏览。
- `GET /api/skills` 返回当前工作空间 Skill 引用的名称、路径和状态。工作区 Skill 名称仍受锁定保护。
- `PATCH /api/skills/{id}` 只接受 `{"enabled": true|false}`，只允许更新非内置的 `skill` 来源。
- `DELETE /api/skills/{id}` 移除一个非内置的 `skill` 来源；服务端仍执行管理权限检查，系统 Skill 及其他内置来源不可修改。

Skill 卡片在删除前提示原目录和文件会保留。UI/API 状态更新只变更来源 `enabled` 字段，不扩大引用的读写权限或 AI 可见范围。实现及本地验收记录见 `docs/tasks/skill-toggle-system-skills-20261214.json`。

目录来源固定为 `skyelan1999/aide-pkg-shop`。服务端先取得 main 的提交 SHA，再从同一 SHA 读取目录和包；不会逐文件跟随移动的 main。目录最多200项/2MiB；包最多24MiB，继续沿用现有 ZIP 路径、文件数、展开大小、manifest/入口校验。

目录校验仍是原子操作。发现无效条目时，刷新只更新错误状态，不替换上一次验证成功的完整目录；修正后再次刷新即可恢复。错误提示包括安全格式的插件 ID（无效 ID 只显示条目序号）、字段或校验类别；使用说明和更新日志分别以 UTF-8 字节计算，上限各 32 KiB，超限时提示实际字节数与上限，不回显被拒绝的字段内容。此限制不影响 ZIP 大小上限，市场发布侧也会执行相同的字节限制。

首次市场安装在临时目录运行宿主加载探测，检查新增能力与现有插件的兼容；确认通过才登记到现有安装流程。安装收据记住包摘要及市场升级来源。更新复用 `upgradePlugin` 的候选目录、依赖探测、设置/启用/数据保留、备份和恢复日志；市场来源的已安装插件也可从原「升级」按钮检查目录。

`AIDE_DATA/cache/plugin-market/` 保存目录和已核对 ZIP；默认 Docker 对应持久数据卷。每次重用 ZIP 仍核对摘要和大小。缓存最多64包/256MiB。已满时直接返回核对通过的包并保留现有缓存。`os.Root` 限定缓存写入范围。

## 权限与边界

安装是用户从 UI 发起的管理动作，不改变助理/Aide 的管理开关，也不绕过引用可见/可写锁。锁定、锁定代际变化、只读沙箱、工作空间或目标插件状态变化、取消、目录修订或摘要变化都会使待执行安装失效。目录文本和模型输出本身不是安装授权。

市场优先访问固定的 GitHub 仓库，失败时依次尝试 [AtomGit](https://atomgit.com/skyelan/aide-pkg-shop) 和 [Gitee](https://gitee.com/skyelan/aide-pkg-shop)。目录与整包绑定到同一提交，下载客户端限制私网、凭据与重定向，不向远端转发本机 Authorization/Cookie。网络连接或读取持续 25 秒无进展时终止该次请求并尝试备源。

安装、更新与“下载 ZIP”共用下载和缓存校验。GitHub 提供整包。超过 4 MiB 的公开插件包在市场 main 上预先分片。国内线路直接使用已选目录的同一提交号下载清单和全部分片。路径只从目录的整包 SHA-256 和分片序号构造，格式为 `parts/<sha256>/manifest.json` 和 `parts/<sha256>/0000.part` 等。每片最多 4 MiB，按序校验长度、SHA-256，合并后再用已选目录复核整包大小、SHA-256、ZIP 内的 ID、版本及商业包的内嵌客户端。只缓存或导出通过校验的完整 ZIP。

分片缺失、损坏、超时或限流时，Aide 保留已校验的分片，改从另一镜像读取当前分片，再优先使用成功的线路。两站分片均不可用时，依次尝试同一提交的整包。相同摘要的下载按序复用缓存，刷新目录或下载时仍可浏览已有目录。安装包、宿主升级包与镜像继续使用整包。

AtomGit 通过固定提交的 API 读取原始文件。Gitee 允许从原始文件地址跳转一次到 `raw.giteeusercontent.com` 的同路径签名地址。大包直链返回 403 时，从同一仓库和提交的 Git 文件树定位包并读取 Git 对象。AtomGit 的文件树分页查询，Gitee 的文件树还核对包大小。服务端核对路径、类型、Git 对象摘要、目录中的大小和 SHA-256，随后核对 ZIP 内的插件身份。

文件树在进程内按来源和提交复用。GitHub 和 AtomGit 分支 API 返回 403 或 429 时，通过公开 Git 引用核对 main。Gitee 先尝试公开 Git 引用，3 秒内未取得有效引用再使用分支 API。AtomGit 原始包或 Git 文件树返回 429 时，转到 Gitee 同提交的同一文件。所有线路均失败时保留已校验的目录，提示各站点的失败原因。

客户端以文本渲染目录内容。

官方信任来自受控仓库权限、GitHub、AtomGit、Gitee 的 HTTPS 和固定快照；**尚无独立发布签名**。SHA-256 是内容完整性核对，不能称为发布方签名。Node 插件在可信宿主进程环境执行，并非权限沙箱。依赖和系统权限不会自动安装或开启。平台标签表示宿主支持范围，不等于设备、账号、模型和每个平台的端到端实机验收。

## 回退与后续

市场网站可回退目录提交；Aide 本机可回退镜像/源码，保留数据卷。不要清空插件注册表或共享缓存。已安装插件根据升级备份恢复；回退市场目录不会自动卸载用户插件。

后续可在版本化目录中加入 Releases/CDN 包源、发布签名与密钥轮换、撤回清单、更多版本选择和独立 Skill 条目；当前不宣称这些能力已经实现。

## 私有付费包（源码候选，2026-10-18）

目录兼容 schemaVersion 1，免费条目继续保留在 plugins；私有条目放入独立 privateListings 扩展数组，旧客户端忽略该字段，仍能刷新免费目录。私有条目增加 `distribution=private` 和 `commerce`。不允许私有条目携带公开包路径、字节数或摘要；`marketPackage` 拒绝任何私有下载，从而不将它们加入公开缓存。PjPlan 是 coming_soon 展示条目，尚未开放销售。

`POST /api/plugin-license/device` 在解锁、非只读状态生成/读取 AIDE_DATA 的 32 字节随机安装标识，返回带域隔离的 SHA-256 设备授权码。标识保存在 auth/plugin-license-device，以 0600 独占创建；并发串行化。该标识独立于工作区、网卡和 IP，重装或克隆数据目录不是硬件防克隆保证。

`POST /api/plugin-market/{id}/install` 继续接受公开包的 JSON 请求；私有包使用 multipart：`review` 是含原 revision/version/sha256/workspace/workspaceRevision 与 `license` 的 JSON，`bundle` 是 ZIP。总请求有界，私有 ZIP 不进入公开下载缓存。许可证封装 `{keyId,payload,signature}` 使用标准 Base64；公钥仅取自审阅的官方目录，上传内容不得自己声明信任根。签名原文是 UTF-8 `aide-plugin-license-v1\n` 与 payload 字节拼接，算法 Ed25519。payload 含 schemaVersion=1、licenseId、pluginId、version、sha256、deviceId、issuedAt 与可选 expiresAt（Unix 秒）。签名、安装身份、时间、版本、包摘要与包 manifest 都通过后才复用既有安装和升级事务，原有锁定代次、工作区与插件状态撤销边界仍生效。

当前为永久版本授权的人工交付工具链，授权只在市场私有安装时核验。不在插件运行时强制到期，不替代订单/退款/席位服务，也不删除现有普通 ZIP/源码导入能力。授权安装不是防破解承诺。大版本付费升级由发行者权益决定；具体小版本包需重签，重签不等于重复收款。公钥轮换通过目录保留多把公钥完成。

在线支付、已验证支付回调、权益后台和私有对象存储/短效下载尚未接入。公开网站没有支付密钥、订单或用户访问令牌；本次不改已有历史源码许可。PjPlan 发行工具与流程见其仓库 docs/commercial-delivery.md。

## PjPlan 独立核心（本地技术候选）

开源 Aide 只承担插件管理与安装许可验证，不充当不可绕过的 DRM。PjPlan 新增公开连接层 ZIP，保持原工具契约，把规则调用转给独立本机核心；连接层没有分类表或算法，也不以原明文实现降级。原公开 3.1.0 内容权利不变，未来私有功能另行定版。

核心源码保存在独立私有项目，不进入 Aide、公开插件仓库或市场。核心使用编译进原生程序的 Goja 执行 AES-GCM 加密规则，签名公钥固化在构建中，代码密钥不在插件或二进制里明文分发。核心许可使用独立的 `pjplan-core-license-v1` 签名域，并绑定版本、密文摘要与设备 X25519 公钥；每次调用重新核验。设备私钥依赖操作系统凭据库，缺失时不自动用文件或宿主 activated 设置替代。Aide 安装许可与核心运行许可互不代替。

仅允许 IPv4 本机回环 POST 调用，临时 bearer 连接文件须私下保管。Docker Desktop 需要显式只读挂载和可达性配置；普通 Linux Docker 不能假设宿主回环可达。未自动改变宿主网络或防火墙，未完成三平台系统凭据库、Docker/真实安装验收、系统发行签名或公证。

系统凭据库不等于硬件不可导出密钥，同用户代码、管理员调试和内存提取仍可攻击。离线方案不保证实时吊销、席位计数或时钟回拨抵抗。服务端高级能力、收款与授权后台尚未实现；目录继续 coming_soon，没有真实密钥或商业包公开下载。

公开包缓存命中后仍重新解析manifest，核对包ID和版本与当前所选目录条目一致；大小和SHA-256匹配不能替代该身份绑定。与目录不符的缓存包直接拒绝，不安装、不覆盖或自动删除缓存，也不为相同摘要重新下载相同字节。网络下载路径使用同一校验。


## 源码构建兼容条件（#661）

正式发行包继续按 `minAideVersion` 判断。目录可另外声明 `sourceCompatibility: {"minAideVersion":"0.1.17.6 RC1","features":["provider-support-usd-v1"]}`，作为源码构建的显式替代条件。仅 `buildRuntimeMode=source`、达到该源码最低版本、并且全部能力均由当前宿主实现时生效；未知能力、缺少声明、低于源码版本、原有必需能力不满足都拒绝。没有修改宿主版本字符串或正式发行门槛。旧宿主忽略新可选字段，仍按原版本规则拒绝。

当前已实现源码能力 `provider-support-usd-v1`，其回归覆盖 USD 档案校验、缓存价/阶梯和 USD/CNY 分币种计账。目录、人工安装、AI 发现/路由及目录驱动升级使用同一规则；允许源码替代时 API 返回 `compatibilityMode=source-capabilities`，界面说明正式发行版最低版本仍适用。

OpenAISupporter 的目录改动只增加该显式条件，正式 RC1 仍不兼容，原始 ZIP/SHA-256 保持不变。宿主与市场元数据两项更改均到位才会显示允许安装。不得通过改市场缓存、降低 RC2 门槛或将 RC1 标成 RC2 来伪造兼容。

## Plugin account quotas

The provider-support data catalog may declare local HTTP providers with an explicit localhost, 127.0.0.1 or host.docker.internal host, scheme=http and numeric port. Legacy declarations remain HTTPS/443 only. A quota-only catalog has no model prices or currency and must declare a balance path (same origin as the selected provider), auth=model-bearer and format=quota-windows. Absolute endpoints remain governed by the legacy HTTPS rules; local providers require the relative quota path. Plugin JS never receives credentials. The host performs a GET with the selected provider key, refuses redirects and returns only allowlisted quota windows. Metadata is revalidated after an in-flight call; disabled or replaced plugins cannot retain results.

Quota windows carry remainingPercent, windowDurationMins and resetsAt; they never become a currency balance. Missing/invalid data remains unavailable. Pricing-only catalogs are labelled separately from missing plugins. Source hosts advertise provider-account-quota-v1, and matching marketplace entries must require this feature as well as declaring their version/source compatibility floors.
## Browser page balances

A data-only provider catalog may declare `balance.auth=browser-page` and
`format=page-balance`, with an HTTPS `pageURL`, plain `label` and `accountMarker`,
a same-origin `identityLinkPrefix`, and `refreshSeconds` between 300 and 3600.
This requires the `provider-browser-balance-v1` host capability and an updated
macOS Aide Computer Bridge with Accessibility permission. Pricing stays separate.

The account owner opens a dedicated ordinary Safari window identified by a random
URL fragment. Minimal popup chrome is unsuitable because it omits the reload
button. If Safari opens the source as a tab, the owner separates it once with
Window → Move Tab to New Window before leaving it in the background.
The native reader accepts only that exact source URL and returns the
amount, currency, account display label, visible project-link identity and read
time. It returns no DOM, Cookie, screenshot, model key or arbitrary script result.
Only the dedicated window's Safari reload button can be pressed by this route.

`POST /api/provider-page-balance` provides prepare/read/confirm/disable actions
under the existing management guard. A fresh preview must be explicitly confirmed
as belonging to the selected API key before automatic reads are enabled. Private
snapshots bind workspace, provider URL, key fingerprint, plugin/catalog identity,
source-window nonce and website project identity. Website identity/label changes
require confirmation again. A 20-second scheduler checks whether the declared
five-minute interval has elapsed, independently of the settings panel being open.

Disabling a source or plugin, changing keys/workspaces, missing native permission,
closing Safari/the source window, malformed data or stale snapshots prevents a
current balance from being returned. A remembered amount is never an inferred zero.
The account-to-key association is an owner confirmation, not proof derived from
the display name or an undocumented billing API. Windows/Linux page reads are
unavailable; normal plugin pricing remains supported.
