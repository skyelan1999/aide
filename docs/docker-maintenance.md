# Aide 停止与 Docker 清理

[标准启动器规范](architecture/launcher-contract.md)区分源码包与 Release 包。停止和清理均按安装目录归属处理，不按端口猜测，不清空 Docker Desktop。

在 Aide 设置 → 系统 → 运行维护中，可以停止 Aide、清理本安装的 Docker 环境或清理构建缓存。操作会在本机窗口确认。

源码包的构建和诊断入口仍然保留。源码清理后可执行 build。完整 Release 包可通过 start 重新导入保留的离线镜像。命令行也可调用内部启动器，POSIX 使用 `bash scripts/aide.sh stop`、`docker_clean` 或 `clean-cache`，Windows 使用 `aide-launcher.exe stop`、`docker_clean` 或 `clean-cache`。具体操作名需单独作为参数传入。

停止会中断正在执行的任务和通话，并停止本安装的 Compose 服务及登记的宿主组件。数据和镜像保留。停止标记阻止后台监视器自动重建，正常启动时会清除该标记。

Docker 环境清理先核验归属，再移除本安装容器、网络、没有其他使用者的镜像和有匹配归属收据的专用 Buildx 构建器。共享镜像保留。工作区、数据卷、配置和离线归档保留。

构建缓存清理作用于当前 Docker 引擎的默认构建器。其他项目共享的未使用缓存也会清除，后续构建可能更慢。容器、镜像和数据卷保留。Docker 不可用时操作会报告失败，不会主动启动 Docker。

维护日志位于 `.aide-data/storage/data/local-mounts/maintenance.log`，Windows 使用 `.aide-data/native/maintenance-worker.log` 和 `launcher.log`。

验收与限制见[任务记录](tasks/launcher-contract-640.json)。代码、交叉编译和模拟回归不能代替真实 Windows Docker Desktop 与浏览器验收。
