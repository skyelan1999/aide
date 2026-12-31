# 在 Harbor 中测试 AIDE 会话

本适配器以 AIDE 普通对话为被测对象。Harbor 管理任务容器和评分，AIDE 使用本机选定模型并按会话执行辅助审批。每个 trial 使用独立会话和单次 run。AIDE 任务完成仅表示对话结束，成绩以 Harbor 验证器为准。

若模型声称未调用的工具返回错误，AIDE 会要求依据真实调用记录纠正。每次运行最多纠正三次，没有新调用时最多连续纠正两次。第二次图像提示说明结构化调用参数，图像工具仍通过已授权的试次桥执行。继续重复声明会停止。

原生试次的 `benchMetrics` 记录 AIDE 配置窗口 `configuredContextWindow` 和模型最近一次有效上报的 `modelContextWindow`。推理 Token 仅统计有明确计数的模型回复，已包含在输出 Token 内。缺失计数的请求采用既有估算流程。预检的 1024 是本地构造的探针预算。正式请求上限看 `requestProfiles`，Codex Bridge 会转交推理强度，Codex app-server 没有每轮输出 Token 上限参数。

## 环境和准备

在仓库根目录执行以下命令。需要 Python 3.12、Harbor 0.28.0、本机 Docker，以及 Go 1.26 或已缓存的 `golang:1.26` 镜像。这里的主机环境为 macOS 与 Docker Desktop。任务侧支持 Linux arm64 和 amd64，要求可执行的临时目录、`sha256sum` 和 `renameat2`。文件桥优先使用 `openat2`；若容器策略将该系统调用过滤为 `ENOSYS`，则逐级使用 `openat` 和 `O_NOFOLLOW`。可用时检查挂载 ID，否则仅检查设备 ID，无法识别同设备绑定挂载。

```sh
bash scripts/benchmarks/harbor/build_helpers.sh
AIDE_TERMINAL_BENCH=1 ./build.command
```

桥接默认关闭。启动包含该开关的服务后，适配器仅使用本地 HTTPS 接口和本机数据目录内的 TLS 证书。默认地址为 `https://127.0.0.1:8097`，数据目录为 `.aide-data/storage/data`。可通过 `AIDE_API_URL` 和 `AIDE_DATA_DIR` 指定该实例。不要把令牌、密码、私钥或运行结果写入 Git。

在 macOS 原生 AIDE 服务上运行时，可同时设置 `AIDE_TERMINAL_BENCH=1` 和 `AIDE_TERMINAL_BENCH_LOCALHOST=1`。在 Harbor 的代理环境配置中设置 `AIDE_TERMINAL_BENCH_BRIDGE_HOST=127.0.0.1`。服务仅在 macOS 接受该显式启用的回环地址，桥接仍要求逐会话授权。默认的容器地址 `host.docker.internal` 保持不变。测试结束后移除两个服务端开关并重新启动该测试实例。

## 离线验证

以下命令对接模拟模型与临时无网络容器，不启动正式跑分。Python 命令在已安装 Harbor 的虚拟环境内运行。

```sh
go test -mod=vendor -run '^TestBench' ./internal/server
AIDE_OFFLINE_DOCKER=1 python3 scripts/benchmarks/harbor/test_bridge.py -v
python3 -m unittest discover -s scripts/benchmarks/harbor -p 'test_*.py'
python3 -m unittest discover -s scripts/benchmarks/harbor -p test_image_provenance.py
```

Linux 上也可执行 `go test -mod=vendor ./scripts/benchmarks/harbor/filebridge` 检查文件操作。

已有本地任务目录时，可在 Harbor 0.28.0 虚拟环境执行以下检查。脚本只读取各任务的 `task.toml`，按默认作业配置核对双方代理能力、Aide 服务声明和代理阶段网络策略。可选的 `--docker` 额外读取 Docker 引擎容量，不拉镜像、不启动容器。退出码 0 表示声明检查和指定的题数匹配，资源超配会单独列出。该检查不能证明实际服务可达、GPU 型号正确、镜像可用或取得任何分数。

```sh
python3 scripts/benchmarks/harbor/trial_preflight.py "$TB41_TASK_ROOT" --expect-count 66 --docker
```

## 试次内 MCP 与并发边界

仅当 Harbor 任务的 `environment.mcp_servers` 声明了服务，且与传给代理的配置一致时，代理才申请绑定 `trial_mcp`。当前支持 Docker Compose 任务的 Playwright SSE 文本交互子集。要求主容器提供 Python 3.9+，服务地址使用同一 Compose 项目内的服务名和显式端口。仅接受无认证的 HTTP SSE，拒绝作业额外注入的服务、宿主地址、外部域名、认证头、重定向、stdio 和 Streamable HTTP。网络关闭或白名单未放行时不能连接。真实环境仍须按任务要求配置网络、挂载及容器隔离。

只传 `server` 可发现允许使用的工具与输入结构，再传 `server`、`tool` 和 `arguments` 逐次申请审核。可用操作包括快照、导航、点击、输入和等待。显式导航仅允许同一项目内运行的服务名。任意脚本、文件传输及二进制回执不开放。客户端在主容器内运行，使用同一试次侧车容器的私网地址，跨调用保留 SSE 会话。中断或结果未知时停止，不自动重放。桥接撤销时关闭连接。离线测试使用模拟 SSE 服务，不代表真实题目通过。

同一桥接内仅允许受限的只读操作并行。写入、Shell 和 MCP 请求都要等待已有读取结束，排队后的新读取也必须等这些请求完成。每次获得执行机会后会再次检查会话和运行绑定。

## 运行前核对

- 在 Harbor 的 `model_name` 或 `AIDE_TERMINAL_BENCH_MODEL` 中明确填入本机已配置的模型 ID。两处同时填写必须相同。推理强度使用 `kwargs.reasoning_effort` 或 `AIDE_TERMINAL_BENCH_REASONING_EFFORT`，未指定时为 `auto`。示例 ID 仅适用于已配置该模型的安装。方舟 261214 的 Chat 档位和工具轮续接参照[火山方舟 DeepSeek V4.1 Flash 文档](https://docs.volcengine.com/docs/ark/deepseek-v4-1-flash?lang=zh)。
- 创建会话前用本机 Bearer 调用 `POST /api/terminal-bench/preflight`，提交 `model`、`reasoningEffort` 与可选的 `mcpServers`。此接口只构造一次模拟请求并返回协议、工具、上限和参数摘要。它不会启用桥接、请求模型或核实账号额度。服务关闭桥接、版本过旧、工具缺失或档位不匹配时，代理停止启动。
- 每个试次仅一个执行者。默认串行。可将 `AIDE_TERMINAL_BENCH_READ_PARALLELISM` 设为 1 到 10，仅允许独立路径的文件读取和检索并发。单条命令上限为 300 秒。总预算为正时，每次申请输出前预留输入开销，主模型、反思、压缩和审批均计入同一份余额。上游返回超额用量后拒绝继续执行。
- `bench_metrics` 记录主请求参数分布、各用途用量、是否估算、模型偏移和并发读计数。审批次数包括已移出界面最近 50 条的历史决定。失败试次保留用量，模型限流、过载和服务端错误单独上报。未得到价格或缓存信息时不得按零成本折算。正式对照还需核实供应商模型快照、资源、实际账单与所有计划试次的判分。
- 完成复核提供原始任务、文件回读版本和命令历史，标记后续改写前的旧结果，保留失败输出头尾。成功退出只说明该命令成功退出，验收条件仍需逐项验证。

## 使用

在本地 Harbor 作业配置里选用以下代理，并指定自己的数据集与输出目录。将不同轮次分开保存。通过 `python3 scripts/benchmarks/harbor/harbor_local_runner.py run --config <本地配置文件>` 启动。操作者在本机交互输入会话授权密码。适配器在当前进程内复用该输入，为每个新会话单独申请授权。

```json
{
  "n_concurrent_trials": 1,
  "agents": [
    {
      "name": "aide-terminal-bench",
      "import_path": "aide_terminal_bench:TerminalBenchAideAgent",
      "model_name": "deepseek-v4-1-flash-261214",
      "kwargs": {"reasoning_effort": "max"},
      "skip_model_parsing": true
    }
  ]
}
```

- 容器内 /shared 下的普通输入文件可通过 read_file 或 view_image 只读访问。文件桥继续拒绝凭据、隐藏路径、链接和跨挂载访问，也禁止对 /shared 写入或编辑。仅在信任本机 Harbor 进程且核对了任务镜像、挂载和网络策略后运行。桥接按会话和 run 校验请求。容器命令使用 Harbor 的执行用户与网络、挂载权限，文件工具的路径限制仅适用于对应的文件操作。
- 对严格匹配 `-I -S -B -c` 的单行 Python 字面调用，优先纳入本轮已读取且经实时复核的本地导入源码，沿导入链最多检查四层和有限数量的文件。字符串与注释中的分号不会创建导入候选。无法核验的链不会进入优先证据。该排序不授予执行或读取权限，动态导入和实际搜索路径仍需独立判断。详见 [#1430](https://github.com/skyelan1999/aide/issues/1430)。
- 对单条字面 Python 脚本调用及严格匹配 `-I -S -B -c` 的内联调用，辅助审批会额外读取当前试次的静态运行时证据：入口或内联源码哈希、有限的导入名称、候选模块路径及权限、启动文件和相关环境变量是否存在。还会附有限长度且不可信的系统包初始化和启动文件片段，按摘要核对并标记是否完整。内联调用不把任务目录列为候选；候选路径不等于实际 `sys.path` 顺序，静态匹配可能包含字符串中的文本。用户目录、动态导入、扩展模块和完整启动过程仍未核验。采集不运行解释器或模块，失败时保留原有独立审批。详见 [#1261](https://github.com/skyelan1999/aide/issues/1261)、[#1310](https://github.com/skyelan1999/aide/issues/1310)。
- `search_text` 仅在单个授权文件的前 192 KiB 中检索字面量，最多返回 12 处行号、字节位置及片段。结果标明是否截断，不能直接授权写入。
- 对 4 MiB 以内的文本做局部修改，先用 `read_file` 读取目标分段，再向 `write_file` 同时提交路径、该段 `snapshotID`、已读且全文件唯一的 `oldText`（最多 12 KiB）和替换正文 `content`（最多 32 KiB，可为空）。版本变化、锚点歧义、权限不足或复核失败时拒绝写入。成功必须有新版本的整文件摘要和回读回执。
- `run_shell` 在调用前说明命令审核上限为 16000 个 UTF-8 字节。较长脚本先检查目标，通过 `write_file` 提交完整内容，经独立审核和写入回读后再用短命令调用。超限命令仍会被拒绝。
- `read_file` 和 `write_file` 处理 `/app`、`/output`、`/workspace`、`/results` 下的普通 UTF-8 文件。全文读写上限为 32 KiB，读取较大文件时可按行或按字节分段，每段至多 12 KiB。已有文件先读取，写入需独立审核、版本校验和回读。拒绝链接、隐藏路径、检测到的跨挂载点和未创建的父目录。文件桥向审核提供与原文哈希绑定的文件类型、链接数及路径保护方式。设备 ID 回退无法排除同设备绑定挂载，审核中会明确标记。后续执行命令单独审批。
- 执行审批遇到局部编辑过的 Python 入口时，通过当前试次只读桥核对同一路径的完整内容。仅在文件满足全文读取上限且摘要与写入回执一致时向审核模型提供正文。失败的检查之后重新完整读取目标且与当前快照一致时，文件审核可参考有界的退出码、输出和读取摘要。历史输出不授予权限。
- 对明确调用的本地 shell 脚本，审核前通过只读文件桥重新核对已读全文和摘要。仅为受支持的解释器和有限的字面只读命令补充元数据，动态命令和脚本副作用仍需独立审核。
- 对明确调用的 Python 入口，独立审核可核对原任务列出的路径与已核实脚本中的字面路径，或分别声明的目录与文件名。只读元数据用于核对路径类型和链接情况，实际写入仍需审核。
- 评审局部编辑时，若文件不超过 32 KiB，文件桥可补充完整原文。只有全文摘要、大小、链接保护与预览片段均匹配时才提供；实际写入仍限于已审核的唯一替换。
- 试次文件审核保留原始授权。全文修改提供完整前后版本，局部修改提供受限片段、变更内容及修改前后整文件摘要，序列化载荷上限为 160000 字节。发送前核对审核模型的上下文预算，超限时保持待人工确认。
- 对单条字面命令中明确指定的 uv CPython，审核可查询解释器和父目录的权限、属主、文件类型，以及普通 ELF 文件的有界摘要。只匹配 `/opt/uv/python/cpython-<版本>-linux-<架构>-<ABI>/bin/python3.<次版本>`，主次版本须一致，参数须为 `-I -S -B /app/…py` 后接可选字面参数。该检查拒绝链接和已知挂载边界，不扩展 PATH 搜索或 Python 包读取范围。命令仍需独立审核。
- 限定用户工具链的普通 ELF 文件可提供有界 SHA-256 摘要。Docker 桥在可用时与当前试次固定本地镜像的同一路径比较，只读取未启动、无网络且无挂载的临时容器。匹配仅说明当时字节一致，无法证明发布者、依赖或后续状态可信。证据缺失时继续独立审核，无法核实时保持人工确认。
- 辅助审核保留只读路径检查之前的源码回执。经过可能修改文件的命令后，旧文件回执须通过当前试次的只读桥接重新核验；内容或分段版本变化、读取失败时不再使用该回执。每条命令仍独立审核。
- 对可识别的单文件 Coq 编译调用，审核可查看候选产物和辅助文件的类型与链接数。隐藏辅助文件仅在与请求中的可见 .v 源文件匹配时提供元数据，文件内容仍不可读取。候选列表不能证明全部副作用，执行继续独立审核。
- 生成和修改产物前核对目标、链接和挂载边界。已有文本通过 read_file 与 write_file 更新并回读。任务授权范围内必要的替换、清理或构建产物生成须在授权范围内独立审核；仅在任务要求不覆盖时排他创建。
- `view_image` 支持不超过 4 MiB 的 PNG 或 JPEG。支持图片的模型接收图像，文本模型接收近似像素网格和区域摘要。重复收到同一回执时，Harbor 会暂时隐藏一次图像工具，提示复用证据或请求不同裁剪。网格无法保证图像理解。
- `run_shell` 对长输出和疑似二进制内容做限制。
- Harbor 完成前核对明确的工具失败声明。声明中的工具名与结果之间可以有简短的操作说明。缺少实际调用回执时，AIDE 提示使用结构化调用；重复声明仍受现有纠正次数限制。引用、假设和普通说明不触发该检查。
- 每个 trial 默认累计预算为 8,000,000 tokens，最多 240 轮，最长运行 28,700 秒。可在 Agent 环境配置中用 `AIDE_TERMINAL_BENCH_TOKEN_BUDGET` 和 `AIDE_TERMINAL_BENCH_MAX_TURNS` 调整。累计预算设为 0 时不限制累计 tokens，轮数和运行时限仍生效。实际消耗以结果记录为准。长任务提示要求复用已验证结果、按需读取大文件，并在辅助审核无法消除不确定性时停止。
- 退出时释放本机桥接。已绑定的历史会话禁止再次启动、重试或续接。服务重启后仍保留隔离标记。关停实验后，去掉 `AIDE_TERMINAL_BENCH` 开关并重新创建服务即可关闭新绑定。
