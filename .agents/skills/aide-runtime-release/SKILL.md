---
name: aide-runtime-release
description: Change Aide startup, Docker/Compose, port selection, bundled commercial plugin licensing, installation, packaging, software upgrades, or release assets. Load for host/runtime and distribution work.
---

# Aide runtime and release

- Trace the actual path through `start.command`, `scripts/aide.sh`, install/host scripts, Compose, and image metadata. Source checkout and release-image modes may have different upgrade capabilities; preserve both when applicable.
- Keep workspace/session/settings data mounts stable across image switches. Treat port, health check, token bootstrap, architecture, rollback, and update-slot state as one lifecycle.
- Use only the version/build/release machinery already documented in `AGENTS.md`, `HANDOVER.md`, and the relevant `docs/architecture/` page. Do not invent tags or claim an asset exists before checking it.
- Run syntax and focused lifecycle checks first. Build, push, publish, or restart only within the user's authorization; record each as a separate outcome.

## 商业插件授权组件

- 先区分内置客户运行时、按产品交付的加密核心和用户设备许可。Git 检出必须自带 macOS、Windows、Linux 各自的 amd64 和 arm64 客户端。核对 `scripts/components/` 和 `scripts/license_component.py` 中的摘要。禁用 LFS 指针、安装缓存回填和构建后下载组件。
- 检查 Mac 应用内的 `Contents/Helpers`、Windows 启动器内嵌 PE、Linux 用户会话与 Docker 网桥。离线包按目标平台挑选文件。组件缺失或摘要不符应阻止产出。
- 签发工具、私钥、设备数据、授权文件和商业产品核心不得随 Aide 提交。旧分发仓库已转私有，不依赖匿名下载，不在客户端内置仓库凭据。涉及可见性变更时先核对依赖的安装及更新地址。
- 查阅 `docs/architecture/launcher-contract.md`。运行 `python3 scripts/license_component.py verify-all` 和 `python3 scripts/test_license_component_control.py`。用日用原生 Aide 的“插件 → 授权中心 → 重新检测”核验连接和已有授权。分列静态校验、跨平台构建与各系统真机结果。
