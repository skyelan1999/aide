# StarLink 工程任务 A/B

两类测试分开报告：离线检索对照验证工具返回的证据、耗时和工具次数；真实 Aide 模型对照才检验路由、答案质量和 token 消耗。

## 离线检索

在仓库根目录，使用已核验 SHA-256 的 [StarLink v0.1.7](https://github.com/skyelan1999/aide-pkg-StarLink/releases/tag/v0.1.7) 发行 ZIP 解压目录。需要 Node.js 和 ripgrep，不需要启动 Aide。

```sh
node scripts/benchmarks/starlink-retrieval.cjs /path/to/unpacked/starlink 10
AIDE_TEST_STARLINK_PACKAGE=/path/to/unpacked/starlink node --test scripts/benchmarks/test-starlink-retrieval.cjs
```

脚本只用合成 AMR 风格工作区，交替执行 `baseline`（rg/已知文件直读）和 `starlink`（实际插件搜索实现，候选回读；零命中用 rg，已知文件直接读）。记录运行次序、条目和行号、精确证据覆盖、首次正确证据耗时、整轮耗时、工具次数及顺序。复核候选后才算命中，额外/错误证据计入失败。报告记录插件入口 SHA-256，保留原始每轮结果和中位数。插件目录是外部可执行代码，只能使用可信已校验版本。

此对照是**预建索引上的检索算法微基准**：不用 Aide 宿主索引器、桥接、模型或网络。每轮给插件一个新图对象（不测查询结果缓存）；rg 时间包含进程启动，两侧都回读源文件。不能拿这里的比值当整任务加速比；工具次数只是固定脚本策略，不是模型决策次数。token 输出为 `not_run`，不会用字节数或猜测填充。

## 真实 Aide 任务（授权后，另行运行）

用命令生成一个新的隔离工作区（拒绝覆盖现有目录）：

```sh
node scripts/benchmarks/starlink-retrieval.cjs --prepare-workspace /path/to/new-synthetic-workspace
```

在含 [#1060](https://github.com/skyelan1999/aide/pull/1060) 的同一 Aide 构建和已核验 StarLink 0.1.7 上，使用固定模型、提供商、参数、1X 与审批设置。以同一工作区启动新会话，各组交替先后顺序。只改变 StarLink 工具是否可用：A 禁用，B 启用且等索引就绪；记录版本/摘要、索引修订和冷暖状态，不把构建索引时间偷偷并进一侧。若需衡量冷启动，另测索引初始化。不要在真实用户工作区打开调试或发送资料给提供商；付费调用须另行获准。

三个会话用以下问题；两组发送相同文字，末尾统一要求「只做检索，不修改文件；给出文件和行号」：

1. 找定位逻辑在哪里检查地图就绪，以及这个判断函数在哪里定义。
2. 找到精确字符串 `LIVE_ODOM_RESET` 的文件和行号。
3. 读取 `config/launch.yaml`，报告扫描频率和对应行号。

按实际源码核对答案：① `navigation/localize.go:4` 和 `mapping/readiness.go:3`；② `diagnostics/odom.log:2`；③ `config/launch.yaml:2`，15 Hz。对精确字面量和已知文件，主动走 rg 或直接读文件均可；不要为提高 StarLink 调用率强行改提示词。另记跨文件组是否实际调用 StarLink、失败和错引，不剔除失败样本。

从「会话轨迹 / 会话评审」或已授权的单轮 dataflow 导出中核对工具序列和用量。首条**经源码核对**的证据完成时间从发送起计；只有开始/结束记录缺失时填不可测，不以首 token 代替。报告 A/B 各轮命中正确率、耗时、实际工具数、提供商实际输入/输出 token（缓存用量单列）。仅当对应完整任务的用量来自上游、非估算且可与提供商用量账单/回执核对才标为实际；无用量、估算或混合来源时保留未测/不可用。数据流的 `bodyBytes` 和 `resultBytes` 不是 token。保留超时和错误，先比较质量等价的轮次再讨论节省多少。
