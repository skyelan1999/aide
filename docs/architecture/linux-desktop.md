# Linux 独立工作台

源码目录、Ubuntu 启动包和全量安装包提供 `bash desktop.sh`。Linux 上首选 Debian 12、Ubuntu 24.04 或提供 GTK 3 与 WebKitGTK 4.1 的发行版。Docker/Compose 沿用原安装和数据；无需重建 Aide 镜像。图形宿主需预先安装系统 Python 3、PyGObject、GTK 3、WebKitGTK 4.1、curl 和 xdg-open。Debian/Ubuntu 的依赖示例：

```sh
sudo apt install python3-gi gir1.2-gtk-3.0 gir1.2-webkit2-4.1 curl xdg-utils
bash desktop.sh
```

- 与 macOS 桌面共享本地服务引导：按安装目录核对容器归属、实际端口、HTTPS 证书和服务身份，只有本安装的 `https://localhost:<port>` 可在窗口内导航。不修改系统证书，不关闭 TLS 校验。关闭窗口不会停止 Aide。
- 原生窗口使用隔离 WebKit 会话，不借用系统浏览器登录。外部 HTTP(S) 链接要由用户主动点击，并交由系统浏览器打开。窗口关闭后不保留浏览器缓存和登录；仅保留白名单内的外观、语言、工作台快捷键和文件渲染偏好。服务端的工作区和对话不受影响。
- OpenAI 官方余额在 Linux 由系统浏览器打开账单页，不采集页面或后台冒充同步。macOS 仍使用原生 Safari。
- X11 电脑桥接保持原状；原生 Wayland 截图/控件树、系统生物识别、macOS 原生证件及文件集成不属于此桌面入口。当前 Aide 来源的下载使用本机保存对话框；复杂插件场景仍可用 `bash start.sh`。无图形会话继续用浏览器或远程访问原有服务。
- 消息 → 通知与角标 → 系统桌面通知，确认原生授权后投递到当前 Linux 会话的通知服务（D-Bus），需要 WebKitGTK 2.40 或更新版。规则仍由 Aide 的开关、会话免打扰和锁屏控制；无通知服务时仍可用应用内提示。不提供系统角标或关闭 Aide 后的后台推送。
- 回退不涉及迁移：运行 `bash start.sh` 即可。

设置页各功能与 Linux 的支持边界见 [设置对照](linux-settings-parity.md)。

## 验证

运行 `python3 scripts/test_linux_desktop.py` 和 `node --test scripts/account-balance-pool.test.cjs`。窗口的端到端验收须在 Linux 图形会话或 Linux Xvfb 上运行；通过常规浏览器或 macOS 单测不代表通过 Linux 桌面验收。

原生通知验收：在带 WebKitGTK 4.1、Xvfb、D-Bus 和 xdotool 的隔离 Linux 环境运行 `dbus-run-session -- xvfb-run -a /usr/bin/python3 scripts/test_linux_desktop_native.py notifications`。夹具使用真实页面点击和 GTK 弹窗，验证拒绝、允许、重开恢复和端口变更时重新申请；接收端为隔离的模拟通知服务，未验证具体桌面环境的视觉样式。
