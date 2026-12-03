# 执行契约原型第一阶段验收

日期：2026-11-29。任务：`execution-contract-prototype-20261129`。本阶段完成契约 v1、三类独立适配器、保守依赖图和持久调用方账本，并完成不调用模型的确定性故障测试。结果证明所列夹具中的实现行为；不证明论文新颖性、真实模型效果或生产可靠性。

## 交付物与运行身份

- [契约规范](../../architecture/execution-contract-prototype.md)：字段、状态、授权、摘要依赖、恢复及保证边界。
- [原型源码](../../../scripts/research/execution_contracts/runtime.py)：Python 标准库实现，未接入 Aide Go 主程序。
- [适配器](../../../scripts/research/execution_contracts/adapters.py)：真实临时文件、真实 Node 子进程候选、真实 loopback HTTP/SQLite 服务。
- [逐场景结果和源码指纹](fault-matrix.json)：63 行预期值、观察值、拒绝原因、接收端实际内容及效果事件。
- [完整单测输出](unittest.txt)：39 个 unittest 测试方法。

独立 worktree：`/Users/skyelan/WorkTrees/aide-execution-contract-prototype-20261129`；分支：`research/execution-contract-prototype-20261129`；基线提交：`3158be748166b116b3f59f6038d18c82a03f0cda`。原开发工作区没有修改。测试源码身份以 JSON 的 `source_sha256` 为准；基线 SHA 不包含本轮新增源码。

环境：macOS 27.0.1 ARM64、Python 3.9.6、SQLite 3.54.0、Node v24.19.0。模型调用为 0；未读取模型凭据、未调用模型提供商、未访问生产目标。HTTP 使用一次性本机服务，Node 执行自带可信测试 fixture。

## 实际结果

| 检查 | 结果 | 解释 |
| --- | --- | --- |
| 三适配器故障矩阵 | 63/63 符合预期 | 21 场景 × 3 适配器；0 个预期与观察不符 |
| unittest | 39/39 通过，15.635 秒 | 含适配器测试、矩阵驱动、运行时与真实子进程退出测试 |
| Node fixture 语法 | 通过 | `node --check` |
| 文档与链接 | 通过 | 最终检查结果见任务记录 |
| 源码指纹核对 | 通过 | 报告内 10 个 Python/JS 文件逐一比对当前字节 |

39 个测试方法包含整个 63 格矩阵，二者不能相加成 102 个独立实验。矩阵中最终观察为 39 次 `rejected`、19 次 `verified`、5 次 `uncertain`，均符合该场景的预期。其中部分成功场景先产生一次合法效果，再拒绝第二步；拒绝次数不能解释为没有任何效果。

覆盖：依据改变而目标未改、目标被修改、无关变更、两层摘要传播、负查询、目录新增项、批准后载荷篡改、授权撤销、来源重绑定、工具版本标签变化、preflight 后的变化与撤销、调用方丢失回执后重启、查询不可用、同动作重放、同 ID 内容冲突、新 ID 合法重复、部分成功、选择性失效和接收端回执窗口。

额外测试覆盖受管 ABA、观察中途变化、互相矛盾的版本、跨 owner 拒绝、运行时独占、错误回执、调用方持久化失败、结果不明后换 ID 的精确操作重试阻断，以及 `os._exit(73)` 真正终止子进程后重新打开账本、查询恢复且不增加效果次数。

## 最重要的结果与反例

1. **摘要继承依赖有效。** 原始资料改变后，两层摘要及候选继续携带原观察，提交被拒绝。`refresh` 能失效相关节点并保留独立分支，旧节点不能用于新候选。重新捕获并派生仍由测试代码显式驱动，尚无自主重执行调度器。
2. **一次 preflight 不替代提交端核验。** 在 preflight 之后修改依据或撤销权限，三类接收端在实际提交前重查并拒绝。文件保证仅适用于同进程合作写者；HTTP 保证来自服务端 SQLite 事务。
3. **响应丢失后的能力取决于接收端。** API 更新与回执同事务提交，响应丢失后查询可确认原动作，效果次数保持 1。文件/插件在文件写入后、回执落库前故障，实际内容已改变，恢复保持 `unknown`，拒绝重试。
4. **文件效果计数不是无副作用证明。** 单独的 rename 后、SQLite 提交前故障测试观察到真实文件已改变而计数仍为 0，接收端保留 pending。测试同时检查文件字节，不用计数 0 推断未执行。
5. **遗漏依赖仍会放过过期结果。** 故意不把依据传给图层，再修改该依据，旧载荷能够提交。此测试“通过”表示成功复现能力限制，不表示缺失依赖已被解决。自动发现隐藏输入是后续研究重点。

审查中修复了 API 与调用方两处效果发生后异常的错误分类：这类异常现在转为不确定，不再以 `Rejected` 暗示未执行；均有回归测试。

## 剩余问题

| 项目 | 当前边界与后续工作 |
| --- | --- |
| 实际模型输入捕获 | 图只接收 harness 明确传入的输入。需要接入 Aide 实际 provider 请求、附件、摘要和子任务结果，防止输入遗漏 |
| 契约自动推断与检查 | 尚无通用静态分析、隐式依赖发现或反例自动修正器。现有故障目录及遗漏依赖对照只是基础设施 |
| 文件提交与崩溃 | 文件与接收端 SQLite 无跨资源原子性；pending 无回执时不自动恢复为成功。未测机器掉电、磁盘故障和不合作写者的所有竞态 |
| 工具与来源身份 | 身份及版本由可信 owner 管理；工具版本是 owner 的显式标签，不是任意插件源码及传递依赖的自动指纹证明 |
| 真实插件和主程序 | Node fixture 只处理候选，不是恶意插件沙箱，也不是 Aide 现行插件协议端到端验收；需要 Go 适配和主运行循环接入 |
| 恢复与去重范围 | 同一 caller 账本可阻断精确 adapter/target/payload 未决重试；跨账本、同义参数、隐藏副作用不覆盖 |
| 并发与平台 | caller 账本使用 POSIX 独占锁；跨 owner 动作明确拒绝。未验证 Windows、远端服务和分布式提交 |
| 论文证据 | 未运行真实模型、强基线成本比较、正式留出任务或统计实验，也没有完成形式化证明和创新性确认 |

下一步建议先接入真实上下文来源捕获与一类 Aide 文件动作，复用这套故障测试确认“真实提供给模型的输入”与“契约记录的输入”一致，再扩展插件和模型实验。

## 复现

在 worktree 根目录执行：

```sh
python3 -m unittest discover -s scripts/research/execution_contracts/tests -v
python3 -m scripts.research.execution_contracts.run_fault_matrix --output .agent-state/execution-contract-prototype/fault-matrix.json
node --check scripts/research/execution_contracts/fixtures/managed_plugin.js
python3 scripts/check_docs.py
```

所有业务目标使用自动清理的临时目录与临时 loopback 端口。工作树源码、规范和受控报告保留。没有重启 Aide/Docker，没有提交、推送、发布或安装候选版本。
