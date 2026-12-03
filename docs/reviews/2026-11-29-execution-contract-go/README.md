# Aide Go 上下文来源与文件契约接入验收

日期：2026-11-29，Asia/Shanghai。任务：`execution-contract-go-20261129`。

本轮已把有限的真实输入来源捕获和本地文件契约接入 Aide Go 请求、工具、提案及审批落盘路径。代码在独立工作树 `research/execution-contract-prototype-20261129`，基线 `3158be748166b116b3f59f6038d18c82a03f0cda`，尚未提交、推送或发布；日常运行服务未更新。完整协议和可信边界见[规范第 11 节](../../architecture/execution-contract-prototype.md#11-第二阶段go-执行循环中的有限接入)。

## 已实现的链路

1. `startTask` 在初始检查点保存前启用持久证据，文本附件绑定组装时的字节哈希；`read_file` 绑定实际读取哈希及文件不存在事实，分段读取仍记录完整文件哈希。
2. `toolLoop` 的实际 provider recorder 捕获最终请求体、消息、工具和来源集合的摘要。候选绑定产生它的请求，后续请求不能覆盖旧契约。摘要与会话恢复保守继承来源并集，覆盖不明的输入明确拒绝受管提交。
3. 文件契约绑定精确内容、目标基线、工作区及根路径、审批用途、请求与来源。模型 JSON 不能自行提供宿主契约或已应用状态；参数篡改会改变审批指纹。
4. 宿主在提案注册、应用预检和真正 writer 内校验依据。writer 在持锁状态下重验审批代次、权限、任务与工作区；写前保存 `dispatched`，写入成功且读回一致后记录 `verified`，确认失败保留不确定状态。
5. 未决契约不能在原任务中直接重放、覆盖或撤回；独立批量文件可以提交，前项改变后项旧依据时保留部分结果并拒绝后项。

研究开关为 `AIDE_EXECUTION_CONTRACTS=1`，默认关闭；已启用任务持久保存该状态，重启后取消环境变量不会自动解除约束。本轮没有为日常服务打开开关。

## 测试结果

所有 Go 测试在现有本地 SDK 镜像创建的独立容器执行，`--network none`，源码复制到容器本地目录；没有挂载真实数据或传入模型凭据。使用 Go 1.26.11、Linux arm64、race 测试二进制。假 provider 只在 loopback 返回固定协议数据，不运行模型。

| 检查 | 实际结果 | 证据 |
| --- | --- | --- |
| 新增 Go 来源、契约及集成测试 | 18 个顶层测试、42 个叶用例通过；无 race 报告 | [Go 定向日志](go-contract-tests.txt) |
| 受影响的既有 Go 回归 | 108 个不同顶层测试均取得通过结果；排除真实模型测试 | [首轮日志](go-regression-tests.txt)、[附件复测](go-attachment-retest.txt)、[选择清单](go-regression-selected.json) |
| 第一阶段 Python 完整测试 | 39/39 通过，内含 63 格矩阵 | [Python 日志](python-unittest.txt) |
| 第一阶段矩阵独立 CLI 复跑 | 21 场景 × 3 适配器，63/63 通过 | [矩阵 JSON](python-fault-matrix.json) |
| 仓库 quick | 360/360 命令通过 | [quick 收据](quick-summary.json) |
| Go vet | `go vet -mod=vendor ./internal/server` 通过 | [最终收据](verification.json) |
| 格式、diff 与文档 | 通过 | [文档检查](docs-check.txt)、[最终收据](verification.json) |

测试方法、用例和重复运行不是同一种计数，不把上述数字相加作为独立实验样本。测试耗时只是运行日志，不作为性能或成本收益。

实际入口测试通过 loopback HTTP 创建会话、启动任务，经过正常 context builder、`execute`、`toolLoop` 和 `write_file`。附件不变时生成保护提案；假 provider 收到真实请求之后才改变附件时拒绝候选，目标仍未落盘。夹具使用干净新会话、无插件上下文、禁用人格提示，没有替换产品默认配置。

工具循环矩阵覆盖正常应用、请求处理期间依据变化、目标变化、无关文件变化、缺失文件后来出现、载荷篡改、关闭开关兼容、重开 App 后待审批应用、重开后依据变化以及同一回复先读后写。实际 HTTP 接收字节与请求回执逐条比较；效果判断独立读取目标文件。

文件单测另覆盖宿主契约伪造、契约字段删除、未决状态序列化、相同字节不能证明已完成、替换/撤回屏障、部分提交、权限与工作区变化。借助真实 Markdown history 锁暂停应用，在预检后、writer 前改变依据、审批代次和写工具权限，验证最终落盘检查拒绝且原文件不变。

初轮诊断与闭环：

- 集成夹具最初固定期待 2/3 个请求，而 Aide 交付检查会补充一轮。测试改为核对实际请求与回执完整一一对应，保留最少必要轮数；没有放松文件安全断言。
- 新工作树未安装 TypeScript，第一次 quick 有 59 条依赖相关失败。已执行 `npm ci --offline --ignore-scripts --no-audit --no-fund`，全量 quick 重跑 360/360 通过，没有修改锁文件。
- 既有回归第一轮 106/108 通过，两项 XLSX/大附件测试遇到 OpenBLAS 内存分配失败。固定 `OPENBLAS_NUM_THREADS=1`、`OMP_NUM_THREADS=1`，并显式指定当前源码的 `AIDE_OFFICE_SCRIPTS=/src/scripts/office`，全部 13 项附件测试复跑通过。保留第一轮失败日志，不把它改写成一次全绿运行。

## 尚未解决或验证的部分

- **来源范围有限。** 这是整个任务/会话的保守依赖并集，不是精确因果图。目录查询、动态记忆、插件经验、规划、SSH/MCP、子任务和其他未覆盖来源会降级拒绝；旧依赖可能使合法后续动作也被拒绝，尚无自动失效裁剪或局部重执行。
- **文件与回执不构成事务。** App 锁不约束外部进程，无法消除外部写者检查与写入之间的竞态；文件哈希检测不到外部 ABA。多文件可能部分成功。Go 路径没有独立 owner 回执、跨任务去重账本、自动调和或可直接操作的人工调和接口。
- **恢复保证有限。** 本轮验证 JSON 恢复和重开同一 App 数据目录；没有对 Go writer 做真实进程强杀、断电或跨构建升级实验。UI 续跑会创建新任务 ID，旧契约须重新生成。第一阶段的真实进程退出结果不能转记为 Go 已验收。
- **论文实验尚未完成。** 未调用真实模型，未评测摘要质量、提示注入、真实任务正确率、执行开销或对照方法；不能据此宣称已证明创新性或优于现有工作。
- **交付边界。** 未运行仓库完整 Go 全量分片套件、浏览器人工审批或日常服务验收；未构建发布镜像、提交、推送、发布或替换服务。

## 复跑

有 Go 工具链的源码环境中，定向检查可用：

```sh
go test -mod=vendor -race ./internal/server -run '^TestExecution(Evidence|Contract|FileContract)' -count=1 -timeout=3m
OPENBLAS_NUM_THREADS=1 OMP_NUM_THREADS=1 AIDE_OFFICE_SCRIPTS="$PWD/scripts/office" go test -mod=vendor -race ./internal/server -run '^TestAttachment' -count=1 -timeout=3m
go vet -mod=vendor ./internal/server
python3 -m unittest discover -s scripts/research/execution_contracts/tests -v
python3 -m scripts.research.execution_contracts.run_fault_matrix --output .agent-state/execution-contract-go/fault-matrix.json
python3 scripts/agent-route.py verify quick
python3 scripts/check_docs.py
```

本次真实执行使用隔离容器，镜像身份、13 个变更 Go 文件的源码指纹与容器一致性核对、最终检查状态见[验收收据](verification.json)。详细临时日志仍在本工作树 `.agent-state/execution-contract-go/`，不会混入发布包。
