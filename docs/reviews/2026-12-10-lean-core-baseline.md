# lean-core 度量基线

- 采集时间：2026-12-10 19:54:30 +0800
- 仓库：aide
- 分支 / 提交：main / 7145dac2
- 未提交条目：36

## 一、Go 规模

| 指标 | 数值 |
| --- | --- |
| Go 文件总数 | 1001 |
| Go 总行数 | 235340 |
| 其中测试文件 / 行数 | 541 / 102101 |
| 非测试文件 / 行数 | 460 / 133239 |

## 二、包与集中度

- Go 包（目录）数：12
- internal/server 文件数：909（其中测试 506）
- internal/server 非测试行数：123210

单文件行数 Top 10：

| 文件 | 行数 |
| --- | --- |
| internal/server/workflow.go | 8790 |
| internal/server/server.go | 4031 |
| internal/server/files.go | 2101 |
| internal/server/assistant_realtime.go | 1417 |
| internal/server/plugins.go | 1322 |
| internal/server/updates.go | 1272 |
| internal/server/execution_environments.go | 1261 |
| internal/server/ssh_session.go | 1230 |
| internal/server/knowledge_sources.go | 1213 |
| internal/server/context_recovery_test.go | 1188 |

## 三、前端与静态资产

- internal/server/web 体积：281M
- TS 行数：40467

| vendor 子目录 | 体积 |
| --- | --- |
| internal/server/web/vendor/drawio | 151M |
| internal/server/web/vendor/markdown-export | 39M |
| internal/server/web/vendor/pdfjs | 5.1M |
| internal/server/web/vendor/mermaid.min.js | 3.2M |
| internal/server/web/vendor/three.min.js | 592K |
| internal/server/web/vendor/mobile-capture | 460K |
| internal/server/web/vendor/highlight.js | 424K |
| internal/server/web/vendor/jszip.min.js | 96K |

## 四、文档与脚本

- docs Markdown 篇数 / 行数：572 / 44957
- scripts 根目录条目：636
- scripts 测试脚本（*.test.cjs）：154

## 五、仓库体积

- 工作副本：40G
- .git：414M
- 已跟踪文件数：9649

> 运行时指标（首 token、墙钟、重试率、压缩耗时、空闲请求数）需要启动实例与真实会话，
> 由 scripts/measure/runtime-baseline.md 的口径单独采集；本脚本只覆盖结构与资产。

---

## 说明与首片对照

本基线采集于 2026-12-10 19:54，**已包含 P0-2 首片（路由拆分 + files.go 拆分）落地后的状态**，因此
Go 文件数比改动前多 15 个，`server.go` 行数比改动前少 348 行。

| 项 | 首片前 | 首片后 |
| --- | --- | --- |
| `internal/server/server.go` | 4,370 行 | 4,022 行 |
| `internal/server/files.go` | 2,101 行 | 505 行（另拆 4 个文件，最大 593 行） |
| `internal/server` 路由注册 | 1 个函数 339 条 | 11 个 `routes_*.go`，`buildHandler` 仅保留创建与包装 |
| 单文件最大行数 | 8,790（workflow.go） | 8,790（workflow.go，未动） |

改动前口径可用 `git show HEAD:internal/server/server.go | wc -l` 与 `git show HEAD:internal/server/files.go | wc -l` 复核。

---

## 第二轮（批量拆分）后

2026-12-10 20:10 采集。文件级拆分共新增 50 个同包文件，`go build ./internal/server` 全绿，所有被拆文件的顶层函数集合与拆分前逐一比对一致。

| 项 | 拆分前 | 首片后 | 批量拆分后 |
| --- | --- | --- | --- |
| `internal/server` 非测试文件 | 392 | 407 | 442 |
| `internal/server` 文件总数 | 898 | 909 | 948 |
| 非测试代码行数 | 125,200 | 123,088* | 123,717 |
| 最大文件 | workflow.go 8,790 | 同 | 同（未动，含未提交修改） |
| 第二大文件 | server.go 4,370 | server.go 4,022 | server.go 4,031 |
| 超过 900 行的业务文件 | 15 个 | 13 个 | 3 个（workflow.go、server.go、assistant_realtime.go） |

\* 首片统计含导入收敛导致的少量减少；批量拆分本身只移动代码，不改变总量。

具体落地文件：路由 11 个（`routes_*.go`）、文件域 4 个、插件/执行环境/SSH/知识/上下文/并行 14 个、更新/模型/KV/传输/来源/迁移/调试 14 个、插件升级/市场/工作区/守护进程 7 个。
仍保留未拆：`workflow.go`（8,667→6,618：已再拆出 stream/memory/requirements/search/compaction/compaction-summary 6 个文件；剩余主体是 `toolLoop`/`executeToolCall` 两个大函数，需人工按阶段拆函数）、`assistant_realtime.go`（单函数 1,100 行，需人工按阶段拆函数而非拆文件）、`transfer_worker.go`（单函数 390 行）。

---

## 第三轮：全量回归对照

测试镜像 `aide-test:go-node`（`golang:1.26-bookworm` + nodejs v18.20.4）。`golang:1.26-bookworm` 本身不含 Node，插件校验与守护进程用例在该镜像上必然失败，属环境缺失。

| 范围 | 结果 |
| --- | --- |
| 受拆分影响的域（plugin/daemon/market/provider/workspace/update/kv/transfer/source/migration/debug） | `ok aide/internal/server 89.1s` |
| 全量 `go test ./internal/server` | 601s；失败项与干净 HEAD 副本（`/tmp/aide-head`，`git archive HEAD`）逐条对照，除下述两处夹具问题外完全一致 |
| 夹具问题 1 | `TestStaticAuditFixture` 的两个种子写死 `execution_environments.go`，`collectPaths` 已移入 `execution_env_worker.go`，已改路径并通过 |
| 夹具问题 2 | `TestEmbeddedWebAssetsMatchRuntimeInventory` 把 macOS 的 `web/.DS_Store` 当运行时资产，已在清单遍历中跳过点文件并通过 |

干净 HEAD 上同样失败、因此判定为环境问题而非本次改动引入：`TestOffice*`（镜像缺 python3/openpyxl）、`TestReferenceRelay*`（缺 tar/gzip 与 relay 依赖）、`TestRemoteWorkspaceDispatch`、`TestSFTPRelayActualSSH`（缺 sshd）。`TestFileApplyFollowupReadsSavedBytesAndAutoAppliesUnderFullAuto` 在 HEAD 失败、在工作区通过，原因是工作区里该文件的未提交改动。

结论：文件级拆分未引入可观测回归；剩余失败全部可在干净 HEAD 复现。

---

## 四、运行效率抽样（容器内 benchmark，10 核）

`go test -bench` 采样，用于判断 P0-4 剩余项值不值得动。

| 基准 | 结果 | 解读 |
| --- | --- | --- |
| 会话启动校验：完整类型化解码 | 6.35 ms/个，181 MB/s | 全量解码是慢路径 |
| 会话启动校验：哈希复用 | 0.42 ms/个，2.7 GB/s | 增量路径已存在，启动不该走全量解码 |
| 知识发现：1,000 文件 | 1.54 ms | 线性 |
| 知识发现：10,000 文件 | 41 ms | 线性 |
| 知识发现：19,000 文件 | 146 ms | 线性，无超线性退化 |
| 历史分页 | 0.17 ms | 可忽略 |

结论：会话与知识两条 I/O 路径都已是线性且带增量分支，继续压 micro-benchmark 收益有限；P0-4 剩下真正有量级的是压缩批次的串行模型调用，但它属于"上下文压缩"保护面，需要真实长会话压测后再动，不能凭基准盲改。

### 4.1 启动会话批量并行加载（2026-12-10 追加）

`loadStartupSessions` 把读取与 JSON 解码放进有界批（16 个/批、最多 8 个 worker），缓存安装、`record`、无效 ID 跳过与会话恢复仍串行按文件顺序执行，保证重复 ID 覆盖优先级不变；每批结束即释放原始字节，峰值内存约为 16 × 单文件大小。

| 基准 | 改前（串行） | 改后（批量） | 结论 |
| --- | --- | --- | --- |
| 64 个约 420 KB 会话 | 384 ms | 113 ms | 3.4×，历史重的会话受益明显 |
| 240 个约 6 KB 会话 | 10.7 ms | 10.5 ms | 持平，瓶颈是文件数不是字节数 |

结论：启动解码阶段的剩余空间在“字节量大的会话”，并行化后已接近线性摊薄；小会话场景无需再优化。
