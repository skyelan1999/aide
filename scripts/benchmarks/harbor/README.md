# 在 Harbor 中测试 AIDE 会话

本适配器以 AIDE 普通对话为被测对象。Harbor 管理任务容器和评分，AIDE 使用本机选定模型并按会话执行辅助审批。每个 trial 使用独立会话和单次 run。AIDE 任务完成仅表示对话结束，成绩以 Harbor 验证器为准。

若模型声称未调用的工具返回错误，AIDE 会要求依据真实调用记录纠正。每次运行最多纠正三次，没有新调用时最多连续纠正两次。第二次图像提示说明结构化调用参数，图像工具仍通过已授权的试次桥执行。继续重复声明会停止。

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
python3 -m unittest discover -s scripts/benchmarks/harbor -p test_image_provenance.py
```

Linux 上也可执行 `go test -mod=vendor ./scripts/benchmarks/harbor/filebridge` 检查文件操作。

## 使用

在本地 Harbor 作业配置里选用以下代理，并指定自己的数据集与输出目录。将不同轮次分开保存。通过 `python3 scripts/benchmarks/harbor/harbor_local_runner.py run --config <本地配置文件>` 启动。操作者在本机交互输入会话授权密码。适配器在当前进程内复用该输入，为每个新会话单独申请授权。

```json
{
  "n_concurrent_trials": 1,
  "agents": [
    {
      "name": "aide-terminal-bench",
      "import_path": "aide_terminal_bench:TerminalBenchAideAgent",
      "skip_model_parsing": true
    }
  ]
}
```

- 仅在信任本机 Harbor 进程且核对了任务镜像、挂载和网络策略后运行。桥接按会话和 run 校验请求。容器命令使用 Harbor 的执行用户与网络、挂载权限，文件工具的路径限制仅适用于对应的文件操作。
- 对单条字面 Python 脚本调用及严格匹配 `-I -S -B -c` 的内联调用，辅助审批会额外读取当前试次的静态运行时证据：入口或内联源码哈希、有限的导入名称、候选模块路径及权限、启动文件和相关环境变量是否存在。还会附有限长度且不可信的系统包初始化和启动文件片段，按摘要核对并标记是否完整。内联调用不把任务目录列为候选；候选路径不等于实际 `sys.path` 顺序，静态匹配可能包含字符串中的文本。用户目录、动态导入、扩展模块和完整启动过程仍未核验。采集不运行解释器或模块，失败时保留原有独立审批。详见 [#1261](https://github.com/skyelan1999/aide/issues/1261)、[#1310](https://github.com/skyelan1999/aide/issues/1310)。
- `read_file` 和 `write_file` 处理 `/app`、`/output`、`/workspace`、`/results` 下最多 32 KiB 的普通 UTF-8 文件。已有文件先读取，写入需独立审核、版本校验和回读。拒绝链接、隐藏路径、检测到的跨挂载点和未创建的父目录。文件桥向审核提供与原文哈希绑定的文件类型、链接数及路径保护方式。设备 ID 回退无法排除同设备绑定挂载，审核中会明确标记。后续执行命令单独审批。
- 试次文件审核保留原始授权和完整前后版本，序列化载荷上限为 160000 字节。发送前核对审核模型的上下文预算，超限时保持待人工确认。
- 对单条字面命令中明确指定的 uv CPython，审核可查询解释器和父目录的权限、属主、文件类型，以及普通 ELF 文件的有界摘要。只匹配 `/opt/uv/python/cpython-<版本>-linux-<架构>-<ABI>/bin/python3.<次版本>`，主次版本须一致，参数须为 `-I -S -B /app/…py` 后接可选字面参数。该检查拒绝链接和已知挂载边界，不扩展 PATH 搜索或 Python 包读取范围。命令仍需独立审核。
- 限定用户工具链的普通 ELF 文件可提供有界 SHA-256 摘要。Docker 桥在可用时与当前试次固定本地镜像的同一路径比较，只读取未启动、无网络且无挂载的临时容器。匹配仅说明当时字节一致，无法证明发布者、依赖或后续状态可信。证据缺失时继续独立审核，无法核实时保持人工确认。
- 辅助审核保留只读路径检查之前的源码回执。经过可能修改文件的命令后，旧文件回执须通过当前试次的只读桥接重新核验；内容或分段版本变化、读取失败时不再使用该回执。每条命令仍独立审核。
- 对可识别的单文件 Coq 编译调用，审核可查看候选产物和辅助文件的类型与链接数。隐藏辅助文件仅在与请求中的可见 .v 源文件匹配时提供元数据，文件内容仍不可读取。候选列表不能证明全部副作用，执行继续独立审核。
- 生成和修改产物前核对目标、链接和挂载边界。已有文本通过 read_file 与 write_file 更新并回读。任务授权范围内必要的替换、清理或构建产物生成须在授权范围内独立审核；仅在任务要求不覆盖时排他创建。
- `view_image` 可发送不超过 4 MiB 的 PNG 或 JPEG，模型端需要支持图片输入。`run_shell` 对长输出和疑似二进制内容做限制。
- Harbor 完成前核对明确的工具失败声明。声明中的工具名与结果之间可以有简短的操作说明。缺少实际调用回执时，AIDE 提示使用结构化调用；重复声明仍受现有纠正次数限制。引用、假设和普通说明不触发该检查。
- 每个 trial 默认累计预算为 8,000,000 tokens，最多 240 轮，最长运行 28,700 秒。可在 Agent 环境配置中用 `AIDE_TERMINAL_BENCH_TOKEN_BUDGET` 和 `AIDE_TERMINAL_BENCH_MAX_TURNS` 调整。累计预算设为 0 时不限制累计 tokens，轮数和运行时限仍生效。实际消耗以结果记录为准。长任务提示要求复用已验证结果、按需读取大文件，并在辅助审核无法消除不确定性时停止。
- 退出时释放本机桥接。已绑定的历史会话禁止再次启动、重试或续接。服务重启后仍保留隔离标记。关停实验后，去掉 `AIDE_TERMINAL_BENCH` 开关并重新创建服务即可关闭新绑定。
