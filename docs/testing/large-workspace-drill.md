# 大工作区回归演练

目标是在同一个可复现语料上区分**服务启动、打开大历史、切换工作区、流式滚动**。合成测试不需要用户历史、远程设备或真实提供商。记录版本和耗时，不把测试用语料规模当产品限制。

## 准备夹具

从 Aide 源码根目录执行，指定不存在的临时子目录。脚本拒绝使用现有目录，不修改应用配置。保留 `fixture.json` 的指纹、运行环境、源码 SHA、平台、尺寸和版本；不把语料或原始日志提交到 Git。

```sh
test_root=$(mktemp -d)
python3 scripts/benchmarks/prepare-workspace-drill.py "$test_root/fixture"
# 更大规模另起目录，由磁盘与设备负载决定参数，先跑小样。
# python3 scripts/benchmarks/prepare-workspace-drill.py "$test_root/scale" --sessions 189 --turns 64 --message-bytes 515000
```

默认 24 个会话，每会话 64 个已完成对话轮次，约 24 MiB 正文。带 A/B 两个不同文件标记的工作区、最早和最新的历史标记、按文件名与原文计算的语料摘要。需自备同候选版本的隔离 Aide 二进制，不在现用实例执行。将 `AIDE_WORKSPACE` 指向 `fixture/workspace`（其两个子目录用于切换），`AIDE_CONTEXT` 指向 `fixture/reference`、`AIDE_DATA` 指向 `fixture/data`，`AIDE_HOST_LOCAL` 指向夹具根，`AIDE_ADDR` 绑定空闲回环端口，设置 `AIDE_LAZY_SESSIONS=1`。如用容器，把路径换成相应挂载路径。客户端校验该隔离实例的本机证书。令牌只通过本机客户端读取，不能进报告。

## 可复跑的 API 演练

构建与候选提交对应的本地 Aide 二进制，然后执行：

```sh
python3 scripts/benchmarks/run-workspace-drill-api.py /path/to/candidate-aide --runs 3
```

运行器自己生成 24×64 的合成语料、使用独立数据目录和回环端口校验 HTTPS，不继承现用配置。逐轮验证最新/最旧历史标记、A/B/A 文件隔离和原始历史摘要；结束时停止自己的进程。它只验 API，不打开界面、调用提供商或测流式滚动。首轮使用新数据目录，后两轮复用该演练数据；结果不等于冷磁盘测量。

[2026-12-02 的 3 轮集成样本](../reviews/2026-12-02/workspace-drill-api.json)：约 25 MiB 历史。首次进程就绪 911.1 ms，后两次 518.2/513.9 ms；12 条历史首屏 API 4.7–20.5 ms；9 次切换 API 加文件树与目标文件读取 32.1–55.1 ms，原始摘要未变。这是单机隔离观察，不设性能门槛，也不等同浏览器 UI 耗时。

## 浏览器流式滚动冒烟

在准备好 Playwright、Chromium 和 OpenSSL 的开发环境执行：

```sh
python3 scripts/benchmarks/run-workspace-drill-stream.py /path/to/candidate-aide
```

可用 `AIDE_PLAYWRIGHT_MODULE` 和 `AIDE_CHROMIUM_PATH` 指定已有依赖。运行器启动自有的回环 Aide 和确定性模拟提供商，浏览器只访问该实例。它验证 EventSource 真实流、滚回历史不跳位、回底后跟随和最终正文落盘；不测真实提供商、帧延迟或 1X/10X。[本次样本](../reviews/2026-12-02/workspace-drill-stream.json)中流式期间位置保持 9040 px，回底距底部 0 px，最终正文完整落盘。此坐标是单次正确性证据，不是速度基准。

## 四个检查

| 项目 | 统一计时端点 | 验收与证据 |
| --- | --- | --- |
| 冷启动 | 进程启动到首次 `/healthz` 就绪；另记首页到列表可操作 | 第一次无元数据目录和第二次已有有效元数据分组。每轮启动前已停上一个本演练进程；记录各 `startup: stage=` 耗时、会话列表请求大小、进程峰值 RSS、历史原件无意外写入。不主动清操作系统缓存；这不是同一机器的冷磁盘测量。 |
| 打开大历史 | 首次点击/发请求到最新历史标记可见；另记后续一页 | 同一会话 `drill000001` 先以 `?limit=12` 请求，核对最新标记存在、最旧标记不在第一页且 `hasOlder` 为真。展开历史时最早标记最终可达，原文件摘要不变。分别记录进程刚启动的首次与已加载后的同页访问，不混算。 |
| 切换工作区 | 点选 A/B 到目标文件树稳定且可打开目标标记 | 成对切换 A→B、B→A。文件面板只显示对应的 `only-workspace-a.txt` 或 `only-workspace-b.txt`；如上一个工作区的索引响应较晚，仍不能覆盖当前工作区。界面版本、视口、来源配置一致。 |
| 流式滚动 | 本地模拟 SSE 首段到最终渲染；滚动输入到下一次绘制 | 仅配置本仓库 [mock_provider.py](../../scripts/fixtures/mocks/mock_provider.py) 的隔离服务（用 `QA_DELAY` 放慢输出）。输出中分别固定视口在旧消息、回底部、展开历史；旧位置不得跳走，回到底部后新输出应继续可见、最终无漏字。不使用真实提供商的延迟做浏览器基线。 |

先以同一条件多轮记录原始样本和中位数；样本不足时不报 p95，失败和超时不能剔除。必要时记录浏览器 Performance 中滚动时最大帧间隔和位移，不把人工「看起来顺滑」换算成数值。已有可复用入口：

- 后端：`go test -mod=vendor ./internal/server -run 'TestLazySession|TestStartupUnchangedSession|TestWorkspaceStartup' -count=1`，证明延迟加载、历史完整性与启动配置校验，不代表大规模耗时合格。
- 无浏览器层：`node scripts/session-history-window.test.cjs`、`node scripts/session-render-cache.test.cjs`，证明分页和卡片复用逻辑。按仓库正常开发步骤准备 TypeScript 依赖。
- 浏览器层：[启动阶段](../../scripts/browser-startup-progress.cjs)、[索引身份竞态](../../scripts/browser-starmap-identity-race.cjs)、[工作台滚动锚点](../../scripts/browser-workbench-stability.cjs)为独立组件测试；[流式真实工作台](../../scripts/ui_stream_check.cjs)检查 SSE、光标和最终持久化，不完整覆盖四组演练，不能把这些分散结果合并报作端到端通过。
- 清理仅处理本演练浏览器、模拟服务、实例及其临时目录。生产数据、账户或模型配置不参与。

## 模型路由与 1X–10X：下一组配对

[编排事件](../architecture/orchestration-observability.md)已记录 `model_request`、`context_fit`、规划、工具、审批等待、`queue_wait`、`snapshot_copy`、worker/collect 等阶段。单轮 [dataflow](../architecture/diagnostics.md) 有 provider 成功/失败和 TTFT/TPOT、轮次/模型；同时有运行累计 token、`estimated`、缓存命中/未命中字段。快照和事件有截断信息；轮次耗时可重叠，不相加算总耗时；worker 返回也不等于实际验证。自动路由决策与调用量分开记录：路由为何选某个模型，实际用的是哪个，是否降级或失败。模型请求耗时含网络/上游排队，不等于纯推理时间。

先让同一确定性模拟提供商跑 1X/10X：A 为一个小任务；B 是有独立子项且有确定性验收的合成项目。固定工作区、审批与模型设置，分别交替先后次序，比较 wall time、首正确证据、验收覆盖率、实际 worker 数、排队/拷贝/整合耗时；模拟 usage 只验传递，**不算真实 token**。真实模型获准后再同条件比较提供商实报的 input/output 与缓存；先固定模型测并行，之后固定 1X 对照手动模型与 Auto。既有 [1X/10X 单样本](../reviews/2026-11-01/parallelism-cost-benchmark.md)不是新基线：复杂题在 10X 时覆盖通过、1X 未通过，不可当成质量等价的线速度对比。
