# Agent 内核：项目指令、权限、CLI 与工作区差异

本文描述当前源码中的运行时能力。仓库根目录用于维护 Aide 的 `AGENTS.md` 开发路由，与任务执行时读取用户工作区项目指令不是同一套机制。

## 分层项目指令

普通任务从工作区根目录读取项目指令；在工具成功 `read_file` 后，还会按文件所在目录补充从根目录到该目录的规则。每个目录优先使用 `AIDE.md`，不存在时才读取 `AGENTS.md`。相同路径和相同正文不会重复注入，根目录规则随任务快照保留。

可以在指令中用独占一行的相对导入组合文档：

```text
@docs/project-rules.md
```

只接受不含空格的整行 `@relative/path`。行内提及、绝对路径和反斜杠不会被当成导入；`..` 越界、循环、缺失文件、非 UTF-8、读取错误和超限都会显式失败，不会静默丢弃规则。单文件最多 48 KiB，合计最多 192 KiB、24 个文件，导入深度最多 8 层。

这些文件是项目作者提供的模型指令，不会获得额外文件、Shell 或插件权限。权限仍在服务端工具执行点判断。

## 声明式权限

权限来源及位置：

- 用户级：数据目录 `config/permissions.json`。
- 管理级：数据目录 `config/managed-permissions.json`。
- 项目级：工作区 `.aide/permissions.json`。

文件格式示例：

```json
{
  "version": 1,
  "revision": 1,
  "rules": [
    {
      "id": "read-source",
      "decision": "allow",
      "tool": "read_file",
      "paths": ["src/**"]
    },
    {
      "id": "check-tests",
      "decision": "allow",
      "tool": "run_shell",
      "commands": ["go test"]
    },
    {
      "id": "protect-secrets",
      "decision": "deny",
      "tool": "read_file",
      "paths": [".env", "secrets/**"]
    }
  ]
}
```

规则字段：

- `decision`：`allow`、`ask` 或 `deny`。
- `tool`：一个精确工具名，不支持 `*` 或正则。
- `workspace`：可选的精确工作区 ID。
- `paths`：相对工作区的文件 glob，支持分段 `**`；不接受绝对路径或 `..`。
- `commands`：简单命令的逐词前缀，不接受管道、重定向、替换或复合命令。
- `expiresAt`：可选 RFC 3339 时间；到期规则不参与匹配。

任意来源的 `deny` 优先；其后按管理级、项目级、用户级判断，同一来源中 `ask` 优先于 `allow`。`run_shell allow` 必须限定命令前缀，`write_file allow` 必须限定文件 glob，宽泛 shell 授权和无路径写入授权会被拒绝。拒绝结果以 `PERMISSION_DENIED` 类型化工具结果返回模型，不伪装成命令执行成功。

文件自动批准不是一次永久授权。提案应用时逐文件重新核对路径、工作区、任务、提案和规则版本；条件未变化才写审批回执并应用，否则回退原人工审核。权限 API 使用 revision 避免旧页面覆盖新配置。管理级文件用于本机管理策略，不提供远程集中下发或防管理员篡改保证。

## Headless CLI

`aide run` 与界面任务复用同一 `RunDriver` 和任务启动路径，不另建简化工具循环：

```bash
aide run --workspace . --context context --data .data \
  --output-format stream-json \
  --allowedTools read_file \
  --max-turns 8 --timeout 300 --max-tokens 20000 \
  --output-schema @answer-schema.json \
  '阅读项目并回答'
```

输出格式：

- `print`：只输出最终正文。
- `json`：输出会话、任务、状态、正文、用量、工具回执、文件提案和错误。
- `stream-json`：逐行输出 `run_started`、`tool_result`、`file_proposal`、`run_completed` 等事件。

`--resume SESSION_ID` 在原会话继续，`--fork-session SESSION_ID` 复制历史后创建新会话。恢复历史不会绕过新的工具白名单和预算。`--output-schema` 接受 JSON Schema 字符串或 `@文件`，也可使用 `--output-schema-file`；最终结构化输出只接受一个完整 JSON 值，数值 enum 按数学值比较。

正常完成退出码为 0；任务等待审批、等待澄清、失败、取消、暂停或预算耗尽时不会伪报成功。工具自动批准仍受声明式权限和原有提案机制约束。

任务设置总 Token 预算时，Aide 在每次模型响应及重试响应记入用量（可能为估算）后检查预算；若已超出，保留用量并在执行该响应的工具前停止。提供方可能在单次请求中返回超过所请求上限的用量，Aide 无法撤回已经发生的上游消耗。

## 统一 Provider Event Stream

`ProviderEvent` / `ProviderEventStream` 是协议中立的内部流契约。Chat Completions、Responses、Gemini 归一后的 OpenAI 风格流和 Realtime 流都映射为文本、推理、工具调用、用量、完成及错误事件，再由共用聚合器生成原有模型步骤。

统一事件不改变对外提供商协议，也不扩大模型能力。原有 SSE 空闲超时、wire/decoded 大小限制、finish reason、DeepSeek reasoning、工具参数聚合、usage 和速率统计继续生效。真实 Realtime 服务需要单独验收，确定性事件单测不等于上游连接测试。

## 插件能力包预算

模型先看到核心工具和 `route_plugins`，命中后按启用插件加载完整能力包。核心工具和路由工具不占插件 schema 预算；同名工具去重，禁用工具仍被过滤。

插件 schema 合计最多 24 KiB。无法完整放入剩余预算的插件整包省略，不暴露半套相互依赖的 API。普通主路由与执行环境分支共用这一规则。插件元数据只用于检索，不会变成系统指令或安装、启用、提权授权。

## 工作区差异比较

文件面板标题区的差异入口调用只读接口：

```text
GET /api/workspace/diff?baseline=head
GET /api/workspace/diff?baseline=default
GET /api/workspace/diff?baseline=session
```

- `head`：请求时解析当前 HEAD。
- `default`：优先 `origin/HEAD`，再依次尝试远端/本地 `main`、`master`；不访问网络。
- `session`：使用普通会话创建时保存的 HEAD、工作区 ID 和仓库目录。

差异包含已跟踪修改、暂存变化和未跟踪文本文件，最多 200 个文件和 8 MiB patch。通过本机路径挂载的 linked Git worktree 会把 `.git` 指针中的宿主绝对路径映射到容器内已授权根，再以显式 `--git-dir/--work-tree` 只读访问；不会改写指针或复制仓库元数据。元数据不在可访问本机目录内时明确返回不可比较。

旧会话、特殊会话、SSH 工作区或无法确定起点时会明确返回不可比较，不伪造基线。工作区切换后不会复用旧会话基线。

刷新采用单 flight、最多一次尾随刷新；切换基线、关闭对话框或页面隐藏会取消/作废旧请求，重新可见后刷新。旧响应不能覆盖新状态。所有 Git 操作只读，禁用 hooks、外部 diff 和 textconv，不提交、合并、拉取或推送。

## 工作区信任与 CoreEvent

项目 `.aide/permissions.json` 的 `deny` 和 `ask` 始终有效；只有显式信任当前工作区身份后，项目自己的 `allow` 才可参与自动放行。信任保存在应用数据目录 `config/workspace-trust.json`，不进入项目仓库。工作区路径、模式或 SSH 身份变化会得到不同信任摘要。

```text
GET /api/workspace/trust
PUT /api/workspace/trust
```

SSE 与 headless 共用 CoreEvent v1。事件带 `schemaVersion`、`runId`、`seq`、`itemEvent` 和 `item`，旧字段继续保留。JSONL 日志位于应用数据目录 `events/`，支持游标重放和截断信号：

```text
GET /api/core/schema
GET /api/core/events?runId=RUN_ID&afterSeq=0&limit=100
aide core schema
```

## 网络与冻结执行快照

`read-only` 和 `workspace-write` 下的用户 Shell 默认禁网；任务输入可用 `networkAccess: "enabled"` 显式放开，headless 对应 `--network enabled`。Linux 在真实子进程中使用 seccomp 阻断网络系统调用，策略安装失败会使命令失败。`danger-full-access` 保持明确全权限语义，不能与禁网声明组合。

任务启动时冻结 `TaskSpec`，子 Agent 从父快照派生并应用自己的角色、模型和工具裁剪。恢复任务重算策略后会重新冻结，避免子 Agent 继承恢复前预算。沙箱只约束其声明的执行边界，不等于对任意插件、SSH 或外部服务副作用的统一隔离。

## 历史、分叉与断线补发

```text
GET /api/sessions/{id}/history?limit=20&cursor=CURSOR
POST /api/sessions/{id}/fork
```

分叉请求必须且只能提供一个 `turnId` 或 `checkpointId`。turn 分叉保留到目标 run 的最后一条消息；checkpoint 分叉使用持久化的检查点消息，并把目标 run 转为可恢复 paused 状态。副本记录来源，不修改源会话。

run SSE 使用 `id: SEQ`，重连可携带 `Last-Event-ID` 或 `afterSeq`。服务先订阅再回放，按序号去重并在缺口及 channel close 时从日志补齐。游标早于保留窗口会返回明确截断错误；无日志的旧终态任务仍由权威 status/done 快照兜底。

## 复合命令、Hook 与按 turn 撤销

字面 Shell 解析器逐段分析 `&&`、`||`、`;` 和管道，审批意图包含每段命令、连接符与只读结果。变量/命令替换、重定向、后台执行及无法确定的语法继续进入保守审批，不通过字符串拆分自动放行。

Hook 协议在原有生命周期上增加 `session_end`、`notification` 和 `permission_request`，同时接受对应 PascalCase 别名。PermissionRequest 可阻断待审批 Shell；Hook 自身若需要新权限请求会 fail-closed，避免递归审批。终态 Hook 失败记录恢复标记，不回滚或伪报已发生的外部状态。

```text
POST /api/sessions/{id}/runs/{run}/undo
```

按 turn 撤销只覆盖本地工作区已通过文件提案接口完整应用的变更。独立快照记录应用前内容、应用后哈希和工作区身份；预检发现任一文件被后续修改或删除时整批不写。新建文件撤销时删除，已有文件恢复原内容。Shell、SSH、外部引用源和其他外部副作用不在覆盖范围内。

## 验证边界

Go 单测、CLI fixture、浏览器测试和原生界面验收是不同证据层。真实外部模型、真实 Realtime 上游、真实 SSH 目录规则与权限、生产数据迁移仍须在对应环境单独核验，不能由确定性 fixture 或编译成功替代。

## 并发代码自检

工作人格的系统提示要求在修改并发代码时确定可观察的不变量，并在适用时用屏障、通道等同步方式强制关键交错。仅靠随机压测或休眠可能错过竞态；提示要求运行已应用改动上的测试并报告未验证项。该提示不替代工具审批，也不保证模型一定执行测试。
