# Aide 运行维护

[标准启动器规范](architecture/launcher-contract.md)区分源码包与 Release 包。停止和清理均按安装目录归属处理，不按端口猜测，不清空 Docker Desktop。

在 Aide 设置 → 系统 → 运行维护中，可以停止 Aide、清理本安装的 Docker 环境、清理构建缓存、清理并重新构建源码安装，或检查环境。停止和清理操作会在本机窗口确认。环境检查只读取状态，结果会显示在设置页。

清理并重新构建会先清理本安装的 Docker 环境，再构建并启动当前源码。此操作仅在源码安装中启用，可能耗时较长。完整 Release 包可通过 start 重新导入保留的离线镜像。命令行仍可调用内部启动器，POSIX 使用 `bash scripts/aide.sh ACTION`，Windows 使用 `aide-launcher.exe ACTION`。可用操作包括 `stop`、`docker_clean`、`clean-cache`、`clean` 和 `verify`。

停止会中断正在执行的任务和通话，并停止本安装的 Compose 服务及登记的宿主组件。数据和镜像保留。停止标记阻止后台监视器自动重建，正常启动时会清除该标记。

Docker 环境清理先核验归属，再移除本安装容器、网络、没有其他使用者的镜像和有匹配归属收据的专用 Buildx 构建器。共享镜像保留。工作区、数据卷、配置和离线归档保留。

构建缓存清理作用于当前 Docker 引擎的默认构建器。其他项目共享的未使用缓存也会清除，后续构建可能更慢。容器、镜像和数据卷保留。Docker 不可用时操作会报告失败，不会主动启动 Docker。

维护日志位于 `.aide-data/storage/data/local-mounts/maintenance.log`，Windows 使用 `.aide-data/native/maintenance-worker.log` 和 `launcher.log`。

验收与限制见[任务记录](tasks/launcher-contract-640.json)。代码、交叉编译和模拟回归不能代替真实 Windows Docker Desktop 与浏览器验收。
