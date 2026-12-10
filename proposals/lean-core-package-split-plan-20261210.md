# aide 单包拆分（P0-1）设计与迁移方案

- 性质：**设计提案 + 迁移顺序**，本文不含代码改动
- 基线：2026-12-10，`internal/server` 948 个文件、12.37 万行非测试代码
- 前置条件：P0-2（文件级拆分）已完成 52 个新文件、全部编译通过；路由注册已按域拆为 11 个 `routes_*.go`

---

## 一、为什么不能"脚本搬目录"

`internal/server` 里所有功能都是 `func (a *App) ...` 方法，直接读写 `App` 的字段（sessions、sources、plugins、settings、transfers、knowledge…）。
把文件移到新目录后包名变化，会出现三类硬错误：

1. `*App` 类型跨包不可见其未导出字段与方法，900 多个方法全部失效；
2. 同包内隐式共享的类型（如 `Source`、`Task`、`Settings`）需要显式导出与 import；
3. 域之间已经存在双向调用（知识读会话、插件读知识、会话调插件），直接拆包会形成循环依赖。

所以拆包的本质是**先把 `App` 拆成若干窄接口，再按接口迁移实现**，不是移动文件。

---

## 二、目标包划分

| 目标包 | 迁入内容（按现有文件名前缀） | 规模（行） | 对外暴露 |
| --- | --- | --- | --- |
| `internal/agent`（保留 core） | `workflow*`、`context*`、`approval*`、`execution*`、`harness*`、`model_led*` | ~25,000 | `Runner`、`ApprovalGate`、`ContextBudget` |
| `internal/knowledge` | `knowledge*`（40 文件）、`starmap` 后端 | ~12,400 | `Index`、`Search`、`Graph` |
| `internal/plugins` | `plugin*`、`market*`、`daemon*` | ~11,000 | `Registry`、`Host`、`Market` |
| `internal/provider` | `provider*`、`tts/`、`models` | ~7,000 | `Client`、`Capability`、`Stream` |
| `internal/workspacefs` | `file*`、`files*`、`sources*`、`workspace*`、`ssh*`、`sftp*`、`local_mounts` | ~9,000 | `FS`、`SourceStore`、`Remote` |
| `internal/voice` | `voice*`、`assistant_realtime*`、`assistant_sip*`、`voip`、`tts` | ~8,000 | `Call`、`TTS`（可与插件二选一） |
| `internal/office` | `office*`、`pdf*`、`cad*`、`archive*` | ~4,500 | `Converter`、`Preview` |
| `internal/transfer` | `transfer*` | ~3,000 | `Jobs` |
| `internal/session` | `session*`、`task*`、`messages*`、`reminders*` | ~6,000 | `Store`、`Runs` |
| `internal/diagnostics` | `debug*`、`integrity*`、`migration*` | ~2,500 | `Audit`、`Report` |
| `internal/updates` | `updates*` | ~2,300 | `Checker`、`Installer` |

拆分后 `internal/server` 只保留：`App` 组装、路由注册（已拆好的 `routes_*.go`）、静态资源与鉴权中间件，目标 ≤ 25,000 行。

---

## 三、需要先定义的接口（按依赖方向，从被依赖到依赖）

```go
// 会话与运行：几乎所有域都要读
type SessionStore interface {
    Session(id string) (*Session, bool)
    Task(sessionID, runID string) (*Task, bool)
    Save(*Session) error
}

// 工作区文件：知识、插件、office 都要用
type Workspace interface {
    Root(which string) (*os.Root, error)
    Read(p string) ([]byte, error)
    Write(p string, b []byte) error   // 仍走提案/审批，不直接落盘
}

// 事件流：状态与 UI 都依赖
type Events interface{ Publish(sessionID, runID string, ev any) }

// 审批：任何写操作的前置
type ApprovalGate interface{ Check(ctx context.Context, req ApprovalRequest) (Decision, error) }

// 模型能力：provider 与 agent 的唯一边界
type Provider interface {
    Complete(ctx context.Context, req Request) (Response, error)
    Stream(ctx context.Context, req Request, onDelta func(Delta)) (Response, error)
    Capability(model string) Capability
}
```

原则：**feature 包只依赖接口，不依赖 `*server.App`**；`server` 负责把实现注入。接口数量控制在 6 个以内，避免造出新的一层神对象。

---

## 四、迁移顺序（每一步都可独立回滚）

1. **抽接口，不动实现**：在 `server` 内定义上述接口，让现有方法满足它们（编译期断言），确认无行为变化。
2. **迁 `internal/updates`、`internal/diagnostics`、`internal/transfer`**：这三个域依赖最少，只有会话读取与文件读写，先验证模式。
3. **迁 `internal/office`、`internal/voice`**：可选模块，迁完即可配合 P0-3 做"默认不带"。
4. **迁 `internal/provider`**：与模型能力表（P1-1）合并做，一次改两件事，减少重复触碰。
5. **迁 `internal/knowledge`、`internal/plugins`**：这两个域互相引用最多，放到中后段。
6. **迁 `internal/workspacefs`、`internal/session`**：被依赖最多，最后迁，迁移时只保留接口实现。
7. **收尾**：`internal/server` 只剩组装与路由；删除过渡期别名。

每步验收：
- `go build ./...` 与 `go test ./internal/...` 通过；
- 该域的路由仍能注册（`TestLockStateHandlers` 这类构造 Handler 的测试必须绿）；
- `go list ./internal/...` 包数递增，且不出现循环依赖（`go list -deps` 检查）；
- 单包行数不超过 25,000。

---

## 五、风险与约束

- **工作区脏文件**：`workflow.go`、`sandbox_policy.go` 等有未提交修改，迁 `agent` 包必须等这些改动落地或先提交，否则冲突面很大。
- **测试同包**：534 个测试文件与被测代码同包，迁包时测试要跟着迁并改为外部测试包（`package knowledge_test`），否则导出面会被测试反向绑架。
- **导出面膨胀**：每迁一个域都会被迫导出内部类型。约束是"只导出接口需要的类型"，其余保持未导出，用构造函数收口。
- **不要一次迁两个域**：任何一个域迁移失败都应能单独回滚，混在一起无法定位。

---

## 六、当前状态

| 阶段 | 状态 |
| --- | --- |
| P0-2 文件级拆分 | 已完成 50 个新文件（路由 11、files 4、插件/执行/SSH/知识/上下文/并行 14、更新/模型/KV/传输/来源/迁移/调试 14、插件升级/市场/工作区/守护 7），`go build` 全绿 |
| 接口抽取 | 已起步：`internal/searchrank` 抽出 TF-IDF 分词与排序（纯函数，server 只留别名与薄封装），作为第一步样板 |
| 下一刀 | 候选：`archive_formats.go` 的格式编解码（需一并搬 `archiveItem`/`extractedArchiveFile`），或 `knowledge_go_types.go` 的 Go 源码解析 |
| 域迁移 | 未开始 |
| `internal/server` 行数 | 123,717（拆分前 125,200，文件级拆分不减少总量，只降低单文件规模） |

> 说明：P0-2 让单文件从 8,790 行降到 4,031 行（不含 workflow.go），但**包级耦合没有变化**。
> 真正的"轻"要等接口抽取与域迁移完成，本方案给出的是可执行路径，不是已完成结果。
