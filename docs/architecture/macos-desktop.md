# macOS 独立工作台窗口

对应需求 [#746](https://github.com/skyelan1999/aide/issues/746)。AppKit 与 WKWebView 承载原有工作台，复用本安装的 Go/Docker 服务。Mac 宿主不打包另一份服务、模型或 API 密钥，Windows 入口保持原有行为。

## 使用与更新

macOS 14+ 的源码安装可双击根目录 `desktop.command`，或运行：

```sh
python3 scripts/build-macos-desktop.py --install --open
```

首次编译需要 Python 3.9+、Apple Command Line Tools（`xcrun swiftc`）和已安装的 Docker Desktop。`build.command` 在启动协调器前检查工具链；缺少 Command Line Tools 时会打开 Apple 安装器，安装完成后重新运行。Docker Desktop 已安装但未启动时会自动打开并等待引擎就绪。宿主无需安装 Node.js/npm，TypeScript 会在选定的 Node 24 Docker 镜像中编译。编译产物保存在安装专属的 `~/Library/Caches/local.aide.desktop.<目录摘要>/builds/`，避免 iCloud 给应用包附加属性而破坏签名校验；连接日志和当前构建收据仍在安装的 `.aide-data/desktop/`。生成本机架构的应用，安装到 `~/Applications/Aide.app`，可放入 Dock。应用绑定当前安装目录；移动源码目录后重新运行 `desktop.command`。若目标已有其他安装的同名应用，安装器保留它并报告冲突；可用 `--destination` 指定另一应用路径。

`build.command` 成功验证 Docker 镜像后编译安装 Mac 宿主，随后更新启动配置并启动本安装；Swift 编译失败时不切换服务配置。桌面代码更新通过正常退出请求替换旧应用，未保存插件内容由原生确认保护；用户取消或应用未退出时停止替换，不强制杀进程。相同桌面构建直接复用。`start.command` 只打开已经编译的宿主，尚无宿主时继续打开浏览器。常规启动不会调用 Swift 或 Docker 编译。源码构建后的回收仅删除本安装可确认的旧宿主 bundle，保留当前版本、仍运行的旧 bundle、共享 Swift 模块缓存与未知文件。

本地应用以稳定的安装专属 identifier 作 ad-hoc 签名。它不是已公证的公共发行包；本次没有发布新的 macOS Release 附件。

## 本地 HTTPS 证书与连接恢复

每个安装目录在首次启动时生成自己的 localhost 自签证书和私钥。服务启动时校验证书日期、有效期、localhost 和 127.0.0.1 名称、服务端用途以及证书与私钥是否匹配。有效的证书继续复用。Aide 生成的证书过期、即将到期或不兼容时会重新生成，旧文件保存在同一 certs 目录下的 `local-tls-backup-*` 私有目录。备份包含私钥，应仅由本机用户访问。自定义证书不兼容时保留原文件并报告错误。

Mac 窗口从本安装的证书读取指纹，校验实际连接的证书、主机名和日期。服务重新启动后重新获取指纹。证书校验、网页导航或 WebKit 网页进程失败时，主窗口显示错误与重试入口。Safari 等系统浏览器仍按各自的证书信任规则处理本地 HTTPS。应用不会修改系统钥匙串的全局信任设置。


## 窗口和标签

- 会话仍在工作台现有侧栏内管理；`⌘T` 新建工作台标签，页面打开的本地新页也进入 AppKit 原生标签。
- 标签共用该应用的数据存储和同一个后台服务；Safari 的标签、浏览器存储与应用窗口分别管理。
- 插件列表“打开工作台”、Compare 右键入口及工程工作台每次打开新页，路由携带工作区身份和经过校验的文件选择，不带 token。新页重查插件启用与当前工作区后复用原有沙箱 iframe/MessagePort；文件预览的插件渲染器仍遵循原有文件预览生命周期。
- 新页的工作区身份采用服务器 `mode|path|host` 不透明标识，允许本地空格、Unicode 和 SSH 主机信息，经 URLSearchParams 编码并限制长度/控制字符；目的页仍严格对比当前工作区后才创建桥。标识不作为文件选择路径使用。
- 用户激活的外部网页链接交给系统浏览器；不在本地宿主中加载外部顶层网站或执行自定义 URL 命令。
- `⌘,` 打开原有设置，锁屏时聚焦解锁输入；`⌘R` 刷新、`⌘W` 关闭当前页、`⌘Q` 退出应用。
- 关闭主窗口保留窗口并停止语音，点击 Dock 图标恢复；退出应用保留共享后台任务。菜单“停止本地服务并退出…”先确认中断影响，再调用原有停止流程。
- 文件选择、下载位置、打印与网页 alert/confirm/prompt 使用系统面板。

## 连接、身份与权限

应用启动调用原有 `scripts/aide.sh start`，设置 `AIDE_OPEN_BROWSER=0` 避免递归。健康实例复用；启动不会变成编译。私有子进程管道校验 Compose 容器归属、端口、内外服务实例 ID 和本机证书后返回 transport token；token 仅经既有 `#token` 启动流程交给页面，启动日志脱敏，不包含模型密钥。

WKWebView 仅对已验证 localhost 原点处理精确叶证书 pin，同时检查证书有效期和主机名。其他 HTTPS 请求遵循系统正常校验，没有全局关闭 TLS 检查或修改系统根证书库。文件面板、媒体授权和诊断计数也受本地原点约束，没有向网页暴露通用原生命令桥。

独立应用不复制 Safari 的密码、指纹凭据或已解锁状态。现有账户密码与工作台锁屏继续生效；原生设置菜单不能绕过锁屏。WKWebView 的浏览器平台认证器探测可能返回 false，因此桌面通过独立原生 Touch ID 接入，浏览器仍使用原有 WebAuthn。

### 原生 Touch ID

首次使用：用账户密码解锁，在「设置 → 数据与账户 → 账户 → 绑定本机 Touch ID」验证原密码，再完成系统指纹确认。之后锁屏可用 Touch ID 解锁，管理授权也复用同一凭据。Safari 已绑定的凭据保留，桌面需要单独绑定一次。没有 Touch ID、被锁定、取消验证或系统新增/删除指纹后，可继续用账户密码；指纹集合变化会使旧桌面私钥失效，需要重新绑定。

私钥是 Secure Enclave 的不可导出 P-256 密钥，以 `WhenUnlockedThisDeviceOnly` 和 `privateKeyUsage + biometryCurrentSet` 保护，并按安装 identifier 隔离。源码本地构建采用 ad-hoc 签名，没有 provisioned Keychain access groups；旧版永久 Keychain 注册会返回 `errSecMissingEntitlement (-34018)`，不能只添加未经授权的 entitlement 解决。现在使用 CryptoKit `SecureEnclave.P256.Signing.PrivateKey.dataRepresentation` 保存由本机 Secure Enclave 封装的表示，位置为 `~/Library/Application Support/<bundle-id>.touch-id/<credential-id>.sealed`。该表示不是明文私钥，仍须由原设备 Secure Enclave 在指纹 ACL 下使用；不使用软件私钥或把 LocalAuthentication 成功布尔值当作断言。

目录限当前 UID、0700，文件限当前 UID、0600、普通文件且单硬链接，文件读取上限 16 KiB；使用 `O_NOFOLLOW`、`O_EXCL` 和目录描述符拒绝符号链接、覆盖及路径穿越。原有永久 Keychain 凭据继续只读枚举和签名，不自动删除或迁移；Safari 凭据由 Safari 继续管理，不能复制成独立应用私钥。失败的旧版注册没有写入成功，需要在修复后的应用中重新绑定。每次签名使用新的 LocalAuthentication 上下文，禁用复用和系统密码回退。账户密码只提交既有服务端密码验证，不进入原生桥或本地凭据文件。

参考：[Apple CryptoKit Secure Enclave signing key](https://developer.apple.com/documentation/cryptokit/secureenclave/p256/signing/privatekey)、[TN3125 provisioning profiles](https://developer.apple.com/documentation/technotes/tn3125-inside-code-signing-provisioning-profiles)。

原生桥只提供 status/create/get，仅已验证 localhost HTTPS 顶层工作台可调用；插件 iframe、独立插件工作台、外部页面与其他端口均不授权。原生返回标准 WebAuthn none 注册响应和 ES256 断言，继续由既有服务端校验公钥、UV、挑战过期/一次性、精确原点及锁代际。原生成功布尔值不能解锁。服务端删除凭据后，残留的本机硬件密钥也无法解锁。此实现使用显式凭据列表及零计数器，不提供跨设备同步或可发现通行密钥。

麦克风首次使用由系统和 WebKit 请求授权。代码包含麦克风、摄像头与语音识别的用途说明。存在 WebSocket/getUserMedia/AudioContext/SpeechRecognition API 仅代表可用性探测，不等于真实采集、实时模型通话或厂商连接验收。未授权时不自动采音或替用户点击允许。

插件工作台本机转写另有宿主桥接：只为顶层 Aide 工作台页面注入 `AideNativeSpeech`，通过 `aideLocalSpeech` 消息处理器核对页面与会话；sandbox iframe 不获得此对象或麦克风权限。插件必须声明 `microphone` 与 `onDeviceSpeech`，并经 MessageChannel 请求准备。宿主按钮的真实用户点击和原生确认框之后才启动录音。macOS 27+ 优先使用本机 `SpeechTranscriber`，较早系统使用 `SFSpeechRecognizer` 并强制 `requiresOnDeviceRecognition`；中文本机资源或权限不可用时返回错误。录音最长 15 分钟，关闭/隐藏/锁屏停止，音频只在内存中处理，转写文本由插件按事件接收。源码实现和编译通过不等于本机麦克风真机验收。

## 验证

```sh
python3 scripts/test_macos_desktop.py
python3 scripts/test_launcher_contract.py
python3 scripts/test_source_fingerprint.py
node scripts/native-touchid.test.cjs
# macOS：在临时目录测试存储与真实 enclave；不触发指纹提示，不接触生产凭据
xcrun swiftc native/macos-desktop/biometrics.swift scripts/native-touchid-store-test.swift -o /tmp/aide-touchid-store-test
/tmp/aide-touchid-store-test
# 用户主动硬件验收时可加 --interactive，测试后删除这个可再生二进制
"$HOME/Applications/Aide.app/Contents/MacOS/AideDesktop" --policy-test
python3 scripts/agent-route.py verify quick
```

开发时可通过 `open -a <本安装 Aide.app> --args --smoke-output <本地 JSON 路径>` 启用固定的原生冒烟。它统计页面异常、验证 AppKit 标签/共享 WebKit 存储、关闭恢复、系统对话框及文件选择/下载的取消路径，解锁后检查设置页，并打开 Compare 与 ProfessionalProject 的独立插件标签后关闭测试标签。工作台和插件沙箱分别记录检查结果。插件沙箱抑制 JavaScript 对话框，文件导出通过工作台的保存按钮触发系统下载面板，冒烟检查会验证这两条路径。测试只操作自己的临时标签，不选择、上传或保存文件，不记录正文或凭据；不会绕过锁屏、申请媒体权限或调用付费模型。默认启动没有这套冒烟操作。

精确本地验收与限制见 `docs/tasks/macos-desktop-20261103.json`。回退时退出桌面应用，在 Safari 打开现有 localhost 地址即可；删除或保留 `~/Applications/Aide.app` 均不删除后台数据。无需为回退停止 Docker 服务。

原生 Touch ID 的软件跨实现签名向量位于 `internal/server/testdata/native-touchid-webauthn.json`，由测试专用临时软件密钥生成，不含私钥。Swift wire 测试与 Go 验签覆盖正常注册/解锁及拒绝路径；这些测试不替代本机真实指纹绑定、取消和解锁。实际硬件验收状态见 `docs/tasks/native-touchid-20261103.json`，关联 [#749](https://github.com/skyelan1999/aide/issues/749)。

2026-11-03 修复后，本机真实 Secure Enclave 的创建、封装持久化/恢复及无交互签名拒绝通过；用户确认新绑定和锁屏 Touch ID 解锁均成功。见 `docs/tasks/macos-touchid-repair-20261103.json`。当前硬件验收不代表其他 Mac 或 Windows Hello 的真机验收。
