# Linux 独立工作台

源码目录、Ubuntu 启动包和全量安装包提供 `bash desktop.sh`。Linux 上首选 Debian 12、Ubuntu 24.04 或提供 GTK 3 与 WebKitGTK 4.1 的发行版。Docker/Compose 沿用原安装和数据；无需重建 Aide 镜像。图形宿主需预先安装系统 Python 3、PyGObject、GTK 3、WebKitGTK 4.1、curl 和 xdg-open。Debian/Ubuntu 的依赖示例：

```sh
sudo apt install python3-gi gir1.2-gtk-3.0 gir1.2-webkit2-4.1 curl xdg-utils
bash desktop.sh
```

- 与 macOS 桌面共享本地服务引导：按安装目录核对容器归属、实际端口、HTTPS 证书和服务身份，只有本安装的 `https://localhost:<port>` 可在窗口内导航。不修改系统证书，不关闭 TLS 校验。关闭窗口不会停止 Aide。
- GTK 客户端标题栏高 32 个逻辑像素，左侧三个圆形按钮直径 14 个逻辑像素。红色关闭整个窗口，黄色最小化，绿色进入全屏。窗口管理器未占用 Alt 加单击时，可按住 Alt 点击绿色按钮最大化或还原。Openbox 等桌面可能已将此手势分配给窗口移动，可双击标题栏操作，具体行为遵循 GTK 的窗口管理设置。F11 切换全屏，Esc 退出全屏。
- 标题栏和标签跟随活动页的明暗模式，失焦时按钮转灰。启用桌面合成且支持透明窗口时使用圆角，最大化、平铺、全屏时取消内容裁切。高对比度主题在启动时使用系统装饰。非合成桌面、不同窗口管理器的阴影和边缘可能不同。
- 单个标签时工作台占满窗口内容区。用 `Ctrl+T` 打开新工作台，也可以通过工作台点击本地插件或文档链接打开新标签。同一窗口最多 16 个标签，多页时显示随当前主题变化的原生标签栏。使用 `Ctrl+Tab` / `Ctrl+Shift+Tab` 切换，`Ctrl+W` 关闭当前页，`Ctrl+R` / `F5` 刷新，`Ctrl+,` 打开设置。用 `Ctrl++` / `Ctrl+-` 缩放当前标签，用 `Ctrl+0` 还原。
- 关闭窗口前检查所有标签。输入草稿、未保存的插件或文档修改、无法确认的页面会阻止关闭并定位到相关标签。请保存或处理修改后重试。多个标签共享窗口内的临时会话，系统通知授权仍按来源核验。
- Linux 中文显示建议安装 `fonts-noto-cjk`，以获得稳定的简体中文字体回退。初始尺寸和缩放规则见[启动器约定](launcher-contract.md)。
- 原生窗口使用隔离 WebKit 会话，不借用系统浏览器登录。外部 HTTP(S) 链接要由用户主动点击，并交由系统浏览器打开。窗口关闭后不保留浏览器缓存和登录；仅保留白名单内的外观、语言、工作台快捷键和文件渲染偏好。服务端的工作区和对话不受影响。
- OpenAI 官方余额在 Linux 由系统浏览器打开账单页，不采集页面或后台冒充同步。macOS 仍使用原生 Safari。
- X11 电脑桥接保持原状；原生 Wayland 截图/控件树、系统生物识别、macOS 原生证件及文件集成不属于此桌面入口。当前 Aide 来源的下载使用本机保存对话框；复杂插件场景仍可用 `bash start.sh`。无图形会话继续用浏览器或远程访问原有服务。
- 消息 → 通知与角标 → 系统桌面通知，确认原生授权后投递到当前 Linux 会话的通知服务（D-Bus），需要 WebKitGTK 2.40 或更新版。规则仍由 Aide 的开关、会话免打扰和锁屏控制；无通知服务时仍可用应用内提示。不提供系统角标或关闭 Aide 后的后台推送。
- 回退不涉及迁移：运行 `bash start.sh` 即可。

设置页各功能与 Linux 的支持边界见 [设置对照](linux-settings-parity.md)。

## 验证

在安装 Xvfb、D-Bus、xdotool 和上述桌面依赖的 Linux 环境运行原生标签回归。夹具使用本地合成 HTTPS 页面，检查单页视口、弹出标签、主题、缩放、后台草稿和关闭行为。

```sh
dbus-run-session -- xvfb-run -a -s "-screen 0 1600x1050x24" /usr/bin/python3 scripts/test_linux_desktop_native.py tabs
GDK_SCALE=2 dbus-run-session -- xvfb-run -a -s "-screen 0 2880x2100x24" /usr/bin/python3 scripts/test_linux_desktop_native.py tabs
```

外框回归还需要 Openbox 和 xcompmgr。它在 Xvfb 内检查真实按钮坐标、标题、明暗和焦点状态，并点击窗口控件。2 倍缩放时设置 `GDK_SCALE=2`，同时将屏幕改为 `3360x2160x24`。

```sh
dbus-run-session -- xvfb-run -a -s "-screen 0 1680x1080x24" sh -c '
  openbox --sm-disable & xcompmgr -n & sleep 1
  /usr/bin/python3 scripts/test_linux_desktop_native.py frame'
```

运行 `python3 scripts/test_linux_desktop.py` 和 `node --test scripts/account-balance-pool.test.cjs`。窗口的端到端验收须在 Linux 图形会话或 Linux Xvfb 上运行；通过常规浏览器或 macOS 单测不代表通过 Linux 桌面验收。

原生通知验收：在带 WebKitGTK 4.1、Xvfb、D-Bus 和 xdotool 的隔离 Linux 环境运行 `dbus-run-session -- xvfb-run -a /usr/bin/python3 scripts/test_linux_desktop_native.py notifications`。夹具使用真实页面点击和 GTK 弹窗，验证拒绝、允许、重开恢复和端口变更时重新申请；接收端为隔离的模拟通知服务，未验证具体桌面环境的视觉样式。
