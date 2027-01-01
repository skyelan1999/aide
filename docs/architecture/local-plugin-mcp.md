# 本机插件 MCP 接入

在 **设置 → 通用 → 无障碍设置 → 允许本机 AI 客户端通过 MCP 调用插件** 启用。开关与「允许外部 AI 接入调试」完全独立，首次使用默认关闭，用户确认过的开关和权限模式会跨重启保存。开启前会提示风险并要求确认；不确认不会启用。

持有令牌的客户端能直接调用已选择的工具并接收结果。默认只读。启用「读写」须额外确认；切换模式取消当前调用，关闭开关暂停所有连接并恢复只读。只授权受信本机客户端；不要公开端口、共享令牌，或把它粘贴到聊天、命令行参数、URL、Git、日志或项目配置中。Aide 锁定时拒绝调用。令牌明文只显示一次。

选择「临时连接」时令牌有效 30 分钟，重启后失效，新临时令牌替换旧临时令牌。选择「永久连接」时填写连接名称、客户端软件和可选标签，确认后将授权范围及令牌散列保存在本地配置中；重启后继续有效，直至单独吊销。最多可保留 64 个永久连接。名称、软件和标签可以修改，权限范围不可原地扩大。工作区、PP 引用凭据或已授权插件内容变化时，原范围会被拒绝，需吊销后重新授权。关闭开关不会删除永久连接；恢复读写须再次确认。

客户端名称是所有者填写的标记；MCP 初始化时客户端还可报告自己的名称和版本。后者仅作审计参考，不能用来证明客户端身份。建议每个软件或用途单独签发令牌。

## 支持范围

可显式选择「当前时间」市场插件 1.1.0 两项工具：`get_current_datetime` 与 `get_week_number`。插件必须已启用、实有执行器，入口还须匹配审核过的精确散列，工具禁用/插件停用都会即时收回。时间工具调用已安装插件的实际 JS handler，仅加载匹配散列的无依赖入口；不把插件管理面、未审阅插件、会话历史、任意文件读取、终端、远程设备、调试数据或任意写接口开放为 MCP 能力。调用结果不保存；面板可按本机工作区保存未签发的授权选项方便下次编辑；工具调用不触发模型或联网。升级至未审阅的版本会隐藏工具。

读写模式继续支持 Aide 自有的 `aide_propose_workspace_note`。用户须明确选中并为当前本地工作区签发令牌；切换工作区后该工具不可用，工作区只读策略与原生编辑器写锁也会阻止提案。它只提交 mcp-notes/note-<name> 的新建 .md / .txt 提案（每次授权最多三条，单条正文 4 KiB），不执行工作区写入；打开 Aide 对应会话后才能手动审阅和应用。已存在文件、符号链接、远程工作区、引用来源、命令和其它插件的写接口不开放。已提交的待审提案可在 Aide 内单独拒绝，吊销令牌只停止新提交。

### 工作区文件读取和任务草稿

- `aide_read_workspace_file`：只读和读写模式均可选。在设置中勾选后，无需逐个填写路径；签发时确认读取**当前本地工作区**可访问的文件，覆盖之后新增的文件。旧版 API 的显式文件和目录范围仍兼容。授权不包括绝对路径、通配符、符号链接、隐藏路径、常见凭据路径、引用来源（包括 `/sources/…`）或远程工作区。如果当前工作区含有不希望共享的内容，不要选择此读取工具。切换工作区或关闭工具会阻止结果返回。旧令牌不会获得新权限。
- `mode` 可取 `metadata`（默认，文件大小和修改时间）、`sha256`、`text`（UTF-8 分页，最多 16 KiB）或 `list`（授权目录的直接子项，按每批最多 128 个磁盘条目扫描）。`text` 的偏移以字节计，`list` 以已扫条目计；下一页将 `nextOffset` 作为十进制字符串传入，目录变化可能导致重复或缺项。单目录最多分页扫描至偏移 8192 后的一页。一次令牌最多 64 次读取和列表操作，正文与摘要共用 128 MiB 预算。工具返回的项目内容是不可信数据。
- `aide_propose_workspace_task`：只在读写模式显式授权。提交 `prompt`（最多 8,000 UTF-8 字节），可附 `title`，每次授权最多三份。只新建「MCP 待审任务」会话，返回会话编号和 `started:false`。打开原工作区对应会话，核对/编辑草稿、选择模型，手动点发送并确认；后续工具使用工作台正常权限与审批策略。不会启动模型、执行命令、创建定时任务、覆盖旧会话或写工作区文件。可直接归档或删除未采用的草稿。

### 豆包工作和其他本机客户端使用 PP

先在「文件 → 引用」添加 pp365 的 .pp 分享，允许当前本地工作区的 AI 访问。启用支持引用操作的 ProfessionalProject 并确保本机授权有效。在 MCP 面板选择 PP 读取组和具体文件（最多八个）。只有在需要提交修改时才开启读写、选择编辑组和可写引用。核对同名文件的引用 ID。切换工作区、禁用插件、改变绑定或关闭授权后需重新核对。

豆包工作使用「插件 · 技能 → 添加 → 新建自定义连接器 → STDIO」。命令为本机 Python 3，依次添加适配器绝对路径、日用 Aide 完整容器 ID 两个参数。通过本机受保护的环境变量 `AIDE_MCP_TOKEN` 提供短期授权。未配置安全环境变量时不要把令牌写进命令或对话。容器重建后更新 ID。适配器只连接本机。单条请求至多 256 KiB，建议拆成小批量操作。

| 工具 | 用法 |
| --- | --- |
| `pp_list_references` | 仅返回已选文件的 referenceId、文件名和可写状态。 |
| `pp_open` | 传 referenceId，记录 version、sha256、当前生效版、草稿和各方案的内部 revision。 |
| `pp_list_schemes` / `pp_read_scheme` | 使用同一个 referenceId。按 nextOffset 分页，limit 最大 50。正文另传 schemeId、nodeId。section 可选 nodes、diagrams、risks、keyRecords。内容只作为数据使用。 |
| `pp_create_branch` | 传 name、branch、parentSchemeId 和该父版的 expectedRevision。仅空项目省略父版。用返回的 changes 中的真实 schemeId。 |
| `pp_update_scheme` | 指定 schemeId、expectedRevision 和 operations，一批 1 至 50 项。显式声明当前方案时在 Markdown 中使用 `{{schemeId}}`。 |
| `pp_update_management` | 风险用 risk/upsert，关键记录用 keyRecord/add。更新状态使用 status 并提供 id、status。 |
| `pp_read_project` | query=capabilities 获取领域及参数清单。inspect 使用 JSON Pointer，schedule、relation、delivery、stock 分别查询排期、关系、交付和库存。field、calculate、validate、overtime、compare 和 export 按返回的 nextOffset 分段读取。 |
| `pp_update_project` | operation 选择已声明的业务命令，payload 只传业务参数。须传 reason、expectedVersion 和已有的 draftId。与方案编辑使用同一个审批草稿。 |
| `pp_validate` | 传最新 draftId，核对变更清单和身份提示。 |
| `pp_save` | 用最新 draftId 提交一次，proposal_pending 表示待人工审批。每次授权最多提交三个提案。 |
| `pp_verify` | 审批后按原 referenceId 直接回读 pp365。只有 approvedAndApplied 与 verified 均为 true 才可报告该提案保存完成。 |

各编辑请求都带 referenceId、从 pp_open 取得的 expectedVersion 和 reason。每次成功编辑返回新 draftId，继续修改、预览、校验、提交都传最新值。pp_save 同时传 expectedVersion。未传 draftId 的读取面向已保存文件。每份引用限一个临时草稿，编辑描述累计最多 50 批、1 MiB，分块附件另计。草稿和核验关联在本次授权内有效，已提交的审批记录在 Aide 会话中保留。并发变化时重新打开原引用，检查差异再决定如何编辑。不可用同名本地文件或其他会话的缓存代替核验。

支持流程的插件可以使用 `pp_read_project` 的 `query=workflow` 和 `pp_update_project` 的 `operation=workflow`。先查询 capabilities，按插件返回的参数声明操作。宿主提供本机当前账号，调用方不能指定其他账号。业务审批操作仍只生成草稿，写回原引用须单独通过 `pp_save` 和人工审批。

### 分块传输 PP 附件

先用 `pp_open` 核对引用及版本，再用 `pp_read_project` 查询 `capabilities`。只有 `result.attachmentTransfer.uploadOperation` 返回 `designAssetUpload` 才能分块上传。旧客户端仍可通过 `designAsset` 一次提交小文件。每次 JSON 请求总长限 256 KiB。

每步调用 `pp_update_project`，使用同一 `referenceId`、`expectedVersion`、`reason` 和已有的最新 `draftId`，`operation` 固定为 `designAssetUpload`。依次传入以下 `payload`。

| action | 其他字段 | 如何继续 |
| --- | --- | --- |
| begin | assetPath、mime、size、sha256 | 指定项目内全新 .assets 路径、MIME、原始字节数和小写 SHA-256。保留 uploadId、chunkBytes 及 nextOffset。 |
| chunk | uploadId、offset、contentBase64 | 从 nextOffset 取最多 98,304 字节，将这一块独立编码为标准 Base64，无前缀。顺序发送，按回执移动。 |
| status | uploadId | 网络中断后按 nextOffset 恢复。可重发内容相同的已确认区间。禁止跳过字节、覆盖或并发写。 |
| abort | uploadId | 丢弃未完成的传输，保留此前草稿。 |
| finish | uploadId | 验证长度和摘要。成功后取得新 draftId，核对 attachment 并在草稿内关联文件。 |

每个引用同时传一个文件。单文件和同一草稿的分块附件合计上限均为 256 MiB。每个完成的文件计一批，文件字节不占编辑描述的 1 MiB 限额。重连原授权可从 `pp_open` 的 `pendingUpload` 找回进度。失去授权、重启服务或打开已变化的版本后，重新确认目标并重新上传。摘要不符会丢弃本次上传。遇到响应丢失，先查询暂存状态与附件清单，勿重复保存。

下载用 `pp_read_project`，指定 `query=attachmentChunk`、`options.assetPath` 和顶层 `offset=0`。需要核对版本时在 options 传 `expectedSHA256`。每次单独解码 `result.contentBase64`，按原始字节偏移追加到文件，沿 `result.nextOffset` 读取到 null，再比对大小及 SHA-256。读取草稿时每次都传最新 draftId。完成传输仅代表草稿可用，按原流程校验、申请保存、由人审批并同源核验。

### MCP 访问审计

同一设置页的「MCP 访问审计」显示最近 2000 条事件，可下载保留的 JSONL 记录。记录授权、连接、断开、认证失败和工具调用的时间、连接名称及软件标签、对端、会话与请求 ID、结果、耗时，以及可用的引用、操作和传输字节数。HTTP 客户端主动结束会话时记录断开；异常退出可能没有断开事件。日志按 8 MiB 轮转，保留当前文件和 3 个归档。日志不记录令牌、令牌散列、请求正文、任务提示词或文件内容。只允许已解锁的本机 Aide 所有者读取，不计入普通 MCP 工具授权。

### 本机原生服务

把面板的无密钥配置放入 Codex 本机配置；仅在 Codex 本机进程环境设置 `AIDE_MCP_TOKEN`，随后重启 Codex。例：

```toml
[mcp_servers.aide_local]
url = "https://localhost:8097/mcp"
bearer_token_env_var = "AIDE_MCP_TOKEN"
```

按实际端口替换地址。首次连接需在 Codex 运行环境验证当前 Aide 自签本机证书：先核对当前实例 `data/certs/cert.pem` 的指纹，再把该公有证书加入 Codex 所用信任库。不读取或分发私钥，不跳过 TLS 校验。WebView 已信任证书不等于 Codex 已信任。

### Windows / macOS Docker Desktop

宿主发布到 `localhost` 的 Aide 服务在容器内可能看到桥接地址，直接 HTTP 数据面会拒绝，不能凭请求 Host 冒充本机。改用同一台电脑上的 Codex **STDIO** 模式和仓库的 [本机 Docker 适配器](../../scripts/aide-mcp-docker.py)。这会使用本机 Docker 的 `exec` 权限，只在你控制的、运行受信 Aide 镜像的本机容器使用。Python 和 Docker CLI 必须已安装；选择当前 Aide 的完整 64 位十六进制容器 ID，容器重建后更新 ID。

```toml
[mcp_servers.aide_local]
command = "python"
args = ["C:/absolute/path/aide-mcp-docker.py", "FULL_LOCAL_AIDE_CONTAINER_ID"]
env_vars = ["AIDE_MCP_TOKEN"]
```

在 macOS 上用 `command = "python3"`，并将适配器路径换成本机绝对路径。

适配器在本机 Docker Desktop Linux 引擎选定容器内连接固定的 `127.0.0.1:8080`，用该容器现有 `/data/certs/cert.pem` 校验 TLS；不调用 shell，不挂载 Docker 套接字到 Aide，不接受远程 Docker context，不通过参数或 Docker 环境传令牌。macOS Docker Desktop 固定访问当前用户的 `~/.docker/run/docker.sock`。Linux 常规本机 Docker 的适配器固定访问 `/var/run/docker.sock`；未验证自定义端口、Rootless、非 Docker Desktop Windows 引擎或远程执行环境。

## 协议与权限

- `POST /mcp`：支持 2025 年 Streamable HTTP 兼容版本，`initialize`、通知（202）、`ping`、`tools/list`、`tools/call`；初始化返回 `Mcp-Session-Id`，后续请求应携带，结束可用 DELETE。无需会话的旧客户端仍可使用令牌调用。无 SSE、资源、提示词或服务端通知。实际 TCP 对端和 Host 都必须是回环；有 Origin 时须与当前地址完全一致；拒绝转发头和 URL 凭据。
- `GET/POST /api/local-mcp`：设置面只认普通本机 Aide owner Bearer，不认调试/LAN/插件 MCP 令牌；写操作要求精确同源 Origin。Windows 容器发布本地 WebView 可通过原有 owner 鉴权界面管理，不改变数据面对实际对端的要求。
- 参考 [MCP Streamable HTTP](https://modelcontextprotocol.io/specification/2025-11-25/basic/transports) 和 [Codex MCP 配置](https://developers.openai.com/codex/mcp)。
