import Speech
import AppKit
import AVFoundation
import CryptoKit
import Foundation
import IOKit
import Security
import WebKit
import ApplicationServices
import Network
import ScreenCaptureKit

// Aggregate counters only. No processes, paths, volume names or hardware IDs
// leave the desktop. The settings page calculates rates between observations.
private enum DesktopResources {
    static func snapshot() -> [String: Double] {
        let host = mach_host_self()
        defer { mach_port_deallocate(mach_task_self_, host) }
        var sample = ["atMs": ProcessInfo.processInfo.systemUptime * 1000,
                      "cpuCores": Double(ProcessInfo.processInfo.activeProcessorCount),
                      "memoryTotal": Double(ProcessInfo.processInfo.physicalMemory)]
        var cpu = host_cpu_load_info_data_t()
        var cpuCount = mach_msg_type_number_t(MemoryLayout.size(ofValue: cpu) / MemoryLayout<integer_t>.size)
        let cpuStatus = withUnsafeMutablePointer(to: &cpu) { ptr in
            ptr.withMemoryRebound(to: integer_t.self, capacity: Int(cpuCount)) {
                host_statistics(host, HOST_CPU_LOAD_INFO, $0, &cpuCount)
            }
        }
        if cpuStatus == KERN_SUCCESS {
            let (user, system, idle, nice) = cpu.cpu_ticks
            let busy = Double(user) + Double(system) + Double(nice)
            sample["cpuBusy"] = busy
            sample["cpuTotal"] = busy + Double(idle)
        }
        var vm = vm_statistics64_data_t()
        var vmCount = mach_msg_type_number_t(MemoryLayout.size(ofValue: vm) / MemoryLayout<integer_t>.size)
        let vmStatus = withUnsafeMutablePointer(to: &vm) { ptr in
            ptr.withMemoryRebound(to: integer_t.self, capacity: Int(vmCount)) {
                host_statistics64(host, HOST_VM_INFO64, $0, &vmCount)
            }
        }
        if vmStatus == KERN_SUCCESS {
            // Anonymous, wired and compressed resident pages, less purgeable pages.
            let pages = Double(vm.internal_page_count) + Double(vm.wire_count)
                + Double(vm.compressor_page_count) - Double(vm.purgeable_count)
            sample["memoryUsed"] = max(0, pages) * Double(vm_kernel_page_size)
        }
        var iterator: io_iterator_t = 0
        guard IOServiceGetMatchingServices(kIOMainPortDefault, IOServiceMatching("IOBlockStorageDriver"), &iterator) == KERN_SUCCESS else { return sample }
        defer { IOObjectRelease(iterator) }
        var read = 0.0, written = 0.0, disks = 0
        while true {
            let driver = IOIteratorNext(iterator)
            if driver == 0 { break }
            defer { IOObjectRelease(driver) }
            // Exclude mounted disk images to avoid counting physical I/O twice.
            var parent: io_registry_entry_t = 0
            guard IORegistryEntryGetParentEntry(driver, kIOServicePlane, &parent) == KERN_SUCCESS else { continue }
            defer { IOObjectRelease(parent) }
            let transport = IORegistryEntryCreateCFProperty(parent, "Protocol Characteristics" as CFString, kCFAllocatorDefault, 0)?.takeRetainedValue() as? [String: Any]
            if transport?["Physical Interconnect"] as? String == "Virtual Interface" ||
                transport?["Physical Interconnect Location"] as? String == "File" { continue }
            guard let stats = IORegistryEntryCreateCFProperty(driver, "Statistics" as CFString, kCFAllocatorDefault, 0)?.takeRetainedValue() as? [String: Any],
                  let r = stats["Bytes (Read)"] as? NSNumber,
                  let w = stats["Bytes (Write)"] as? NSNumber else { continue }
            read += r.doubleValue
            written += w.doubleValue
            disks += 1
        }
        if disks > 0 {
            sample["readBytes"] = read
            sample["writeBytes"] = written
            sample["diskCount"] = Double(disks)
        }
        return sample
    }
}

struct DesktopSpeechTranscript {
    private var finalized: [Double: String] = [:]
    mutating func update(start: Double, isFinal: Bool, value: String) -> String {
        if isFinal { finalized[start] = value }
        return String((finalized.keys.sorted().compactMap { finalized[$0] }.joined() + (isFinal ? "" : value)).prefix(60000))
    }
}

// Microphone audio remains in memory and is never sent to a remote recognizer.
@MainActor
final class DesktopLocalSpeech {
    private let engine = AVAudioEngine()
    private var request: SFSpeechAudioBufferRecognitionRequest?
    private var task: SFSpeechRecognitionTask?
    private var modernStop: (() -> Void)?
    private var tapped = false
    private(set) var session = ""
    private(set) var text = ""
    private(set) var state = "stopped"
    private(set) var failure = ""
    func snapshot() -> [String: Any] { ["state": state, "text": text, "message": failure.isEmpty ? (state == "recording" ? "本机录音中" : "录音已停止，请核对逐字稿") : failure] }
    func stop() {
        state = "stopped"
        engine.stop()
        modernStop?(); modernStop = nil
        if tapped { engine.inputNode.removeTap(onBus: 0); tapped = false }
        request?.endAudio(); request = nil
        task?.cancel(); task = nil
        state = "stopped"
    }
    @available(macOS 27.0, *)
    private func startModern(_ key: String, completion: @escaping ([String: Any]) -> Void) {
        AVCaptureDevice.requestAccess(for: .audio) { allowed in
            Task { @MainActor in
                guard self.session == key, self.state == "starting", allowed else { completion(["error": "未获得麦克风权限或请求已撤销"]); return }
                do {
                    guard SpeechTranscriber.isAvailable, let locale = await SpeechTranscriber.supportedLocale(equivalentTo: Locale(identifier: "zh-CN")) else { completion(["error": "本机中文离线识别不可用"]); return }
                    guard await SpeechTranscriber.installedLocales.contains(where: { $0.identifier == locale.identifier }) else { completion(["error": "请先在系统中安装中文离线语音资源，再开始录音"]); return }
                    let transcriber = SpeechTranscriber(locale: locale, preset: .progressiveTranscription)
                    let analyzer = SpeechAnalyzer(modules: [transcriber])
                    let converter = try await AnalyzerInputConverter.converter(compatibleWith: [transcriber])
                    let (stream, continuation) = AsyncStream<AnalyzerInput>.makeStream(bufferingPolicy: .bufferingNewest(8))
                    try await analyzer.prepareToAnalyze(in: nil)
                    guard self.session == key, self.state == "starting" else { await analyzer.cancelAndFinishNow(); completion(["error": "录音已取消"]); return }
                    let results = Task { @MainActor in
                        var transcript = DesktopSpeechTranscript()
                        do { for try await result in transcriber.results {
                            guard self.session == key, self.state != "stopped" else { return }
                            self.text = transcript.update(start: result.range.start.seconds, isFinal: result.isFinal, value: String(result.text.characters))
                        }} catch { if self.state != "stopped" { self.failure = error.localizedDescription; self.stop() } }
                    }
                    let analysis = Task { do { try await analyzer.start(inputSequence: stream) } catch { await MainActor.run { if self.session == key && self.state != "stopped" { self.failure = error.localizedDescription; self.stop() } } } }
                    self.modernStop = { continuation.finish(); results.cancel(); analysis.cancel(); Task { await analyzer.cancelAndFinishNow() } }
                    let input = self.engine.inputNode, format = input.outputFormat(forBus: 0)
                    guard format.sampleRate > 0, format.channelCount > 0 else { self.stop(); completion(["error": "没有可用麦克风"]); return }
                    input.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, time in
                        do { for value in try converter.convert(buffer, at: time) { continuation.yield(value) } }
                        catch { Task { @MainActor in
                            guard self.session == key, self.state != "stopped" else { return }
                            self.failure = "音频转换失败"; self.stop()
                        } }
                    }
                    self.tapped = true; self.engine.prepare(); try self.engine.start(); self.state = "recording"; completion(self.snapshot())
                } catch { self.stop(); completion(["error": "本机识别无法启动：\(error.localizedDescription)"]) }
            }
        }
    }

    func start(_ key: String, completion: @escaping ([String: Any]) -> Void) {
        stop(); session = key; text = ""; failure = ""; state = "starting"
        guard let recognizer = SFSpeechRecognizer(locale: Locale(identifier: "zh-CN")), recognizer.supportsOnDeviceRecognition else {
            completion(["error": "此设备的中文离线语音识别不可用，请安装中文语言资源或使用手动记录。"]); return
        }
        let alert = NSAlert(); alert.messageText = "开始本机录音与转写？"
        alert.informativeText = "请确认参与者已同意录音和本机转写。声音仅供本机识别，不保存原始音频。点击停止或切换窗口将结束采集。"
        alert.addButton(withTitle: "开始录音"); alert.addButton(withTitle: "取消")
        guard alert.runModal() == .alertFirstButtonReturn else { completion(["error": "录音已取消"]); return }
        if #available(macOS 27.0, *) { startModern(key, completion: completion); return }
        SFSpeechRecognizer.requestAuthorization { authorization in
            DispatchQueue.main.async {
                guard self.session == key, self.state == "starting" else { completion(["error": "录音请求已撤销"]); return }
                guard authorization == .authorized else { completion(["error": "未获得语音识别权限，请在系统隐私设置中允许 Aide。"]); return }
                AVCaptureDevice.requestAccess(for: .audio) { allowed in
                    DispatchQueue.main.async {
                        guard self.session == key, self.state == "starting", allowed else { completion(["error": "未获得麦克风权限或请求已撤销。"]); return }
                        let request = SFSpeechAudioBufferRecognitionRequest()
                        request.requiresOnDeviceRecognition = true; request.shouldReportPartialResults = true
                        self.request = request
                        let input = self.engine.inputNode, format = input.outputFormat(forBus: 0)
                        guard format.sampleRate > 0, format.channelCount > 0 else { completion(["error": "没有可用的麦克风输入设备"]); return }
                        input.installTap(onBus: 0, bufferSize: 1024, format: format) { buffer, _ in request.append(buffer) }; self.tapped = true
                        self.task = recognizer.recognitionTask(with: request) { result, error in
                            DispatchQueue.main.async {
                                guard self.session == key, self.state != "stopped" else { return }
                                if let result = result { self.text = String(result.bestTranscription.formattedString.prefix(60000)) }
                                if result?.isFinal == true || error != nil { self.stop(); if let error = error { self.failure = error.localizedDescription } }
                            }
                        }
                        do { self.engine.prepare(); try self.engine.start(); self.state = "recording"; completion(self.snapshot()) }
                        catch { self.stop(); completion(["error": "无法启动麦克风：\(error.localizedDescription)"]) }
                    }
                }
            }
        }
    }
}

struct DesktopSession: Decodable {
    let origin: String
    let token: String
    let certificateSHA256: String
    let instanceId: String

    func validate() throws -> URL {
        guard let url = URL(string: origin), url.scheme == "https", url.host == "localhost",
              let port = url.port, (1...65535).contains(port), url.user == nil, url.password == nil,
              url.query == nil, url.fragment == nil, ["", "/"].contains(url.path),
              token.range(of: "^[A-Za-z0-9_.-]{16,512}$", options: .regularExpression) != nil,
              certificateSHA256.range(of: "^[a-f0-9]{64}$", options: .regularExpression) != nil,
              !instanceId.isEmpty else { throw desktopError("本地会话校验未通过。") }
        return url
    }
}

func desktopError(_ message: String) -> NSError {
    NSError(domain: "AideDesktop", code: 1, userInfo: [NSLocalizedDescriptionKey: message])
}

enum DesktopPolicy {
    static func local(_ url: URL, origin: URL) -> Bool {
        if url.scheme == "blob", let embedded = URL(string: String(url.absoluteString.dropFirst(5))) {
            return embedded.scheme != "blob" && local(embedded, origin: origin)
        }
        return url.scheme == origin.scheme && url.host?.lowercased() == origin.host?.lowercased()
            && (url.port ?? 443) == (origin.port ?? 443) && url.user == nil && url.password == nil
    }

    static func external(_ url: URL) -> Bool {
        if url.scheme == "mailto" { return true }
        return ["http", "https"].contains(url.scheme ?? "") && url.host != nil
            && url.user == nil && url.password == nil
    }

    static func referenceLink(_ url: URL) -> Bool {
        // Match the envelope literally. Leave the fragment encoded for the shared intake parser.
        let raw = url.absoluteString, prefix = "aide://reference/add#"
        return raw.utf8.count <= 8192 && raw.hasPrefix(prefix) && raw != prefix
            && !raw.dropFirst(prefix.count).contains("#")
    }

    static func referenceTarget(_ url: URL, origin: URL) -> Bool {
        guard biometric(url, origin: origin), let parts = URLComponents(url: url, resolvingAgainstBaseURL: false),
              parts.percentEncodedPath == "/" else { return false }
        let items = URLComponents(string: "?" + (parts.percentEncodedFragment ?? ""))?.queryItems ?? []
        return !items.contains(where: { $0.name == "file" || $0.name == "pluginWorkbench" })
    }

    static func pluginURL(_ url: URL, origin: URL) -> Bool {
        local(url, origin: origin) && url.path.range(of: "^/plugin-workbench/[a-f0-9]{64}$", options: .regularExpression) != nil
    }

    static func detachedWindowURL(_ url: URL, origin: URL) -> Bool {
        local(url, origin: origin) && url.scheme == "https" && url.query == nil && url.fragment == nil
            && url.path.range(of: "^/(plugin-window/[a-f0-9]{64}|plugin-viewer/[a-f0-9]{64}/window)$", options: .regularExpression) != nil
    }

    static func pluginViewerWindow(_ url: URL, origin: URL) -> Bool {
        local(url, origin: origin) && url.query == nil && url.fragment == nil
            && url.path(percentEncoded: true).range(of: #"^/plugin-viewer/[a-f0-9]{64}/window$"#, options: .regularExpression) != nil
    }

    static func terminalWorkbench(_ url: URL, origin: URL) -> Bool {
        guard local(url, origin: origin), url.path == "/", url.query == nil,
              let fragment = URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedFragment,
              let items = URLComponents(string: "?" + fragment)?.queryItems else { return false }
        return items.first(where: { $0.name == "pluginWorkbench" })?.value == "terminal"
            && items.first(where: { $0.name == "workspace" })?.value?.isEmpty == false
    }

    static func uiFrame(_ frame: WKFrameInfo, expected: URL) -> Bool {
        media(frame.securityOrigin, expected: expected)
            || frame.request.url.map { pluginURL($0, origin: expected) } == true
    }

    static func media(_ securityOrigin: WKSecurityOrigin, expected: URL) -> Bool {
        securityOrigin.protocol == expected.scheme && securityOrigin.host.lowercased() == expected.host?.lowercased()
            && securityOrigin.port == (expected.port ?? 443)
    }

    static func biometric(_ url: URL, origin: URL) -> Bool {
        guard local(url, origin: origin), url.scheme == "https", url.path == "/", url.query == nil else { return false }
        let parameters = URLComponents(string: "?" + (url.fragment ?? ""))?.queryItems ?? []
        return !parameters.contains(where: { $0.name == "pluginWorkbench" })
    }
}

struct DesktopViewerFrames {
    static let minSize = NSSize(width: 360, height: 260)
    let core: NSRect
    let viewer: NSRect

    static func beside(_ original: NSRect, coreMin: NSSize, visible: NSRect) -> Self {
        let margin: CGFloat = 8
        let gap: CGFloat = 12
        let compactViewerWidth: CGFloat = 260
        let bounds = visible.insetBy(dx: margin, dy: margin)
        let height = min(bounds.height, max(original.height, minSize.height))
        let bottom = max(bounds.minY, min(original.maxY - height, bounds.maxY - height))
        let left = original.minX - bounds.minX - gap
        let right = bounds.maxX - original.maxX - gap

        if bounds.contains(original), max(left, right) >= minSize.width {
            let width = min(max(left, right), 640)
            let x = right >= left ? original.maxX + gap : original.minX - gap - width
            return Self(core: original, viewer: NSRect(x: x, y: bottom, width: width, height: height))
        }

        let available = bounds.width - gap
        if available < coreMin.width + compactViewerWidth,
           bounds.width >= coreMin.width, bounds.height >= coreMin.height + minSize.height + gap {
            let coreHeight = max(coreMin.height, min(original.height, bounds.height - minSize.height - gap))
            let viewerHeight = bounds.height - coreHeight - gap
            return Self(core: NSRect(x: bounds.minX, y: bounds.maxY - coreHeight, width: bounds.width, height: coreHeight),
                        viewer: NSRect(x: bounds.minX, y: bounds.minY, width: bounds.width, height: viewerHeight))
        }

        let coreWidth = min(available - min(compactViewerWidth, floor(available * 0.4)),
                            max(coreMin.width, floor(available * 0.60)))
        let core = NSRect(x: bounds.minX, y: bottom, width: coreWidth, height: height)
        let viewer = NSRect(x: core.maxX + gap, y: bottom, width: available - coreWidth, height: height)
        return Self(core: core, viewer: viewer)
    }
}

final class DesktopApp: NSObject, NSApplicationDelegate, NSWindowDelegate,
    WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate, WKScriptMessageHandler, WKScriptMessageHandlerWithReply {
    private var readingResources = false
    private struct ViewerReservation {
        weak var opener: NSWindow?
        let hidden: Bool
    }

    private final class ViewerPlacement {
        weak var core: NSWindow?
        weak var tabGroup: NSWindowTabGroup?
        var restore: (original: NSRect, applied: NSRect)?

        init(core: NSWindow) {
            self.core = core
            tabGroup = core.tabGroup
        }

        func matches(_ window: NSWindow) -> Bool {
            core === window || (tabGroup != nil && tabGroup === window.tabGroup)
        }
    }

    let localSpeech = DesktopLocalSpeech()
    let appCapture = DesktopAppCapture()
    var appCaptureBusy = false
    weak var captureDestination: WKWebView?
    let root: URL
    let smokeOutput: URL?
    var mainWindow: NSWindow!
    var views: [NSWindow: WKWebView] = [:]
    private var pendingReferences: [String] = []
    private var sendingReference = false
    var session: DesktopSession?
    var origin: URL?
    var startup: Process?
    var computerControlHost: AideComputerControlHost?
    var statusLabel: NSTextField?
    var startupProgress: NSProgressIndicator?
    var retryButton: NSButton?
    var pageErrors = 0
    var smokeAttempts = 0
    var smokeTabsChecked = false
    var smokePluginTabsChecked = false
    var smokeTabResults: [String: Any] = [:]
    weak var smokeComponentWeb: WKWebView?
    var smokeComponents: [String: Bool] = [:]
    var smokePluginFrames: [ObjectIdentifier: WKFrameInfo] = [:]
    var downloads: [ObjectIdentifier: WKDownload] = [:]
    var configuredControllers = Set<ObjectIdentifier>()
    var titleObservers: [ObjectIdentifier: NSKeyValueObservation] = [:]
    var approvedCloses = Set<ObjectIdentifier>()
    private var detachedWindows: [String: (window: NSWindow, owner: NSWindow, web: WKWebView, url: URL)] = [:]
    private var detachedLayouts: [NSWindow: (original: NSRect, fitted: NSRect)] = [:]
    private var viewerReservations: [ObjectIdentifier: ViewerReservation] = [:]
    private var viewerPlacements: [ObjectIdentifier: ViewerPlacement] = [:]
    lazy var biometrics = DesktopBiometrics(namespace: Bundle.main.bundleIdentifier ?? "local.aide.desktop.invalid")

    init(root: URL, smokeOutput: URL?) {
        self.root = root.resolvingSymlinksInPath()
        self.smokeOutput = smokeOutput
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.regular)
        NSWindow.allowsAutomaticWindowTabbing = true
        appCapture.onTrigger = { [weak self] in self?.captureForegroundWindow() }
        appCapture.start()
        makeMenus()
        mainWindow = makeWindow()
        showLoading("正在连接本地工作台…")
        mainWindow.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        connect()
    }

    func application(_ application: NSApplication, open urls: [URL]) {
        for url in urls where DesktopPolicy.referenceLink(url) {
            if pendingReferences.count >= 8 { break }
            if !pendingReferences.contains(url.absoluteString) { pendingReferences.append(url.absoluteString) }
        }
        // Launch Services can deliver the URL before applicationDidFinishLaunching.
        guard !pendingReferences.isEmpty, let window = mainWindow else { return }
        if window.isMiniaturized { window.deminiaturize(nil) }
        window.tabGroup?.selectedWindow = window
        reopen()
        if startup == nil && views[window] == nil {
            showLoading("正在连接本地工作台…")
            connect()
        } else if views[window]?.isLoading == false {
            deliverReference()
        }
    }

    private func deliverReference(attempt: Int = 0) {
        guard !sendingReference, let link = pendingReferences.first,
              let web = views[mainWindow],
              let origin = origin, let source = web.url, DesktopPolicy.referenceTarget(source, origin: origin) else { return }
        sendingReference = true
        // Recheck the page at execution time, without navigating or exposing the link in browser history.
        web.callAsyncJavaScript("""
        const route = new URLSearchParams(location.hash.slice(1));
        if (window !== top || location.origin !== new URL(expectedOrigin).origin || location.pathname !== '/' ||
            location.search || route.has('file') || route.has('pluginWorkbench')) return false;
        if (typeof window.AideReferenceIntake?.open !== 'function') return 'waiting';
        return window.AideReferenceIntake.open(url);
        """, arguments: ["url": link, "expectedOrigin": origin.absoluteString], in: nil, in: .page) { [weak self] result in
            guard let self else { return }
            if case .success(let value) = result, value as? String == "waiting", attempt < 20 {
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.25) {
                    self.sendingReference = false
                    self.deliverReference(attempt: attempt + 1)
                }
                return
            }
            self.pendingReferences.removeFirst()
            self.sendingReference = false
            self.deliverReference()
        }
    }

    func startComputerControlHost() {
        // connect() also runs after a service restart; retain the existing listener.
        guard computerControlHost == nil else { return }
        let envFile = root.appendingPathComponent(".env")
        guard let contents = try? String(contentsOf: envFile, encoding: .utf8),
              let line = contents.split(whereSeparator: \.isNewline).first(where: { $0.hasPrefix("AIDE_COMPUTER_BRIDGE_TOKEN=") }) else {
            fputs("Aide computer control is unavailable: local token is not configured.\n", stderr)
            return
        }
        let token = String(line.dropFirst("AIDE_COMPUTER_BRIDGE_TOKEN=".count)).trimmingCharacters(in: CharacterSet(charactersIn: " \"'"))
        guard token.count >= 32 else { fputs("Aide computer control is unavailable: invalid local token.\n", stderr); return }
        let host = AideComputerControlHost(token: token)
        do { try host.start(); computerControlHost = host }
        catch { fputs("Aide computer control failed to start: \(error.localizedDescription)\n", stderr) }
    }

    func makeWindow() -> NSWindow {
        let screen = NSScreen.main?.visibleFrame ?? NSRect(x: 0, y: 0, width: 1440, height: 1000)
        let size = NSSize(width: min(1440, screen.width - 60), height: min(960, screen.height - 70))
        let window = NSWindow(contentRect: NSRect(origin: .zero, size: size),
                              styleMask: [.titled, .closable, .miniaturizable, .resizable],
                              backing: .buffered, defer: false)
        window.title = "Aide"
        window.minSize = NSSize(width: 720, height: 540)
        window.center()
        window.isReleasedWhenClosed = false
        window.delegate = self
        window.tabbingMode = .preferred
        window.tabbingIdentifier = Bundle.main.bundleIdentifier ?? "local.aide.desktop"
        return window
    }

    func makeMenus() {
        let menu = NSMenu()
        func section(_ title: String) -> NSMenu {
            let item = NSMenuItem()
            let submenu = NSMenu(title: title)
            item.submenu = submenu
            menu.addItem(item)
            return submenu
        }
        func item(_ menu: NSMenu, _ title: String, _ action: Selector?, _ key: String = "") {
            let entry = NSMenuItem(title: title, action: action, keyEquivalent: key)
            entry.target = self
            menu.addItem(entry)
        }
        let app = section("Aide")
        item(app, "关于 Aide", #selector(about))
        item(app, "设置…", #selector(settings), ",")
        app.addItem(.separator())
        item(app, "隐藏 Aide", #selector(hideApp), "h")
        app.addItem(.separator())
        item(app, "停止本地服务并退出…", #selector(stopAndQuit))
        item(app, "退出 Aide", #selector(quit), "q")
        let file = section("文件")
        item(file, "新建工作台标签页", #selector(newTab), "t")
        item(file, "关闭窗口", #selector(closeWindow), "w")
        item(file, "打印…", #selector(printPage), "p")
        let edit = section("编辑")
        for (title, action, key) in [("撤销", "undo:", "z"), ("剪切", "cut:", "x"),
                                     ("拷贝", "copy:", "c"), ("粘贴", "paste:", "v"),
                                     ("全选", "selectAll:", "a")] {
            edit.addItem(withTitle: title, action: NSSelectorFromString(action), keyEquivalent: key)
        }
        let view = section("显示")
        item(view, "重新加载", #selector(reload), "r")
        item(view, "放大", #selector(zoomIn), "+")
        item(view, "缩小", #selector(zoomOut), "-")
        item(view, "实际大小", #selector(actualSize), "0")
        item(view, "在浏览器打开工作台", #selector(openBrowser))
        let windows = section("窗口")
        item(windows, "显示工作台", #selector(reopen))
        windows.addItem(withTitle: "最小化", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        NSApp.windowsMenu = windows
        NSApp.mainMenu = menu
    }

    func showLoading(_ message: String) {
        let container = NSView()
        let label = NSTextField(labelWithString: message)
        label.font = .systemFont(ofSize: 17, weight: .medium)
        let note = NSTextField(labelWithString: "Aide")
        note.font = .systemFont(ofSize: 36, weight: .bold)
        let retry = NSButton(title: "重试连接", target: self, action: #selector(retryConnect))
        retry.isHidden = true
        let progress = NSProgressIndicator()
        progress.style = .bar
        progress.isIndeterminate = true
        progress.setAccessibilityLabel("正在连接本地工作台")
        progress.widthAnchor.constraint(equalToConstant: 220).isActive = true
        progress.isHidden = NSWorkspace.shared.accessibilityDisplayShouldReduceMotion
        if !progress.isHidden { progress.startAnimation(nil) }
        startupProgress?.stopAnimation(nil)
        startupProgress = progress
        let stack = NSStackView(views: [note, label, progress, retry])
        stack.orientation = .vertical
        stack.spacing = 20
        stack.translatesAutoresizingMaskIntoConstraints = false
        container.addSubview(stack)
        NSLayoutConstraint.activate([stack.centerXAnchor.constraint(equalTo: container.centerXAnchor),
                                     stack.centerYAnchor.constraint(equalTo: container.centerYAnchor)])
        statusLabel = label
        retryButton = retry
        mainWindow.contentView = container
    }

    @objc func retryConnect() {
        guard startup == nil else { return }
        showLoading("正在连接本地工作台…")
        connect()
    }

    func connect() {
        guard let helper = Bundle.main.url(forResource: "desktop-session", withExtension: "py") else {
            connectionFailed("桌面组件不完整，请重新构建 Aide.app。")
            return
        }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/env")
        process.arguments = ["python3", helper.path, "--root", root.path, "--start", "--private-stdio"]
        var environment = ProcessInfo.processInfo.environment
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        environment["PATH"] = [home + "/.docker/bin", "/opt/homebrew/bin", "/usr/local/bin",
                               "/usr/bin", "/bin", "/usr/sbin", "/sbin"].joined(separator: ":")
        environment["AIDE_OPEN_BROWSER"] = "0"
        environment["PYTHONIOENCODING"] = "utf-8"
        process.environment = environment
        process.currentDirectoryURL = root
        let output = Pipe(), errors = Pipe()
        process.standardOutput = output
        process.standardError = errors
        process.standardInput = FileHandle.nullDevice
        startup = process
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                try process.run()
                let data = output.fileHandleForReading.readDataToEndOfFile()
                let diagnostic = errors.fileHandleForReading.readDataToEndOfFile()
                process.waitUntilExit()
                guard process.terminationStatus == 0 else {
                    // Python's error boundary emits a short redacted message, not subprocess output.
                    let message = String(data: diagnostic.prefix(1024), encoding: .utf8) ?? "本地服务连接失败。"
                    throw desktopError(message)
                }
                let session = try JSONDecoder().decode(DesktopSession.self, from: data)
                let origin = try session.validate()
                DispatchQueue.main.async {
                    self.startup = nil
                    self.session = session
                    self.origin = origin
                    self.startComputerControlHost()
                    self.startupProgress?.stopAnimation(nil)
                    self.startupProgress = nil
                    let web = self.makeWebView(configuration: WKWebViewConfiguration(), window: self.mainWindow)
                    var url = URLComponents(url: origin, resolvingAgainstBaseURL: false)!
                    url.fragment = "token=" + session.token
                    web.load(URLRequest(url: url.url!))
                }
            } catch {
                DispatchQueue.main.async {
                    self.startup = nil
                    self.connectionFailed(error.localizedDescription)
                }
            }
        }
    }

    func connectionFailed(_ message: String) {
        startupProgress?.stopAnimation(nil)
        startupProgress?.isHidden = true
        statusLabel?.stringValue = String(message.prefix(500))
        retryButton?.isHidden = false
        if smokeOutput != nil { writeSmoke(["ok": false, "stage": "connect", "message": "Local startup failed"]) }
    }

    func makeWebView(configuration: WKWebViewConfiguration, window: NSWindow) -> WKWebView {
        configuration.preferences.javaScriptCanOpenWindowsAutomatically = true
        configuration.mediaTypesRequiringUserActionForPlayback = []
        // No generic native-command bridge is exposed to website JavaScript.
        let controller = configuration.userContentController
        let script = """
        if (window === top) {
          window.addEventListener('error', () => window.webkit.messageHandlers.aideDesktopDiagnostics.postMessage('runtime-error'));
          window.addEventListener('unhandledrejection', () => window.webkit.messageHandlers.aideDesktopDiagnostics.postMessage('promise-error'));
        } else { window.webkit.messageHandlers.aideDesktopDiagnostics.postMessage('plugin-frame-ready'); }
        """
        if configuredControllers.insert(ObjectIdentifier(controller)).inserted {
            controller.add(self, name: "aideDesktopDiagnostics")
            controller.addScriptMessageHandler(self, contentWorld: .page, name: "aideBiometrics")
            controller.addScriptMessageHandler(self, contentWorld: .page, name: "aideLocalSpeech")
            controller.addScriptMessageHandler(self, contentWorld: .page, name: "aideAppCapture")
            controller.addScriptMessageHandler(self, contentWorld: .page, name: "aideResourceUsage")
            controller.addScriptMessageHandler(self, contentWorld: .page, name: "aideWorkbenchWindow")
            controller.addUserScript(WKUserScript(source: """
            if (window === top) Object.defineProperty(window, "AideNativeWorkbenchWindow", {value:Object.freeze({
              open: path => window.webkit.messageHandlers.aideWorkbenchWindow.postMessage({action:"open",path}),
              close: id => window.webkit.messageHandlers.aideWorkbenchWindow.postMessage({action:"close",id})
            })});
            """, injectionTime: .atDocumentStart, forMainFrameOnly: true))
            controller.addUserScript(WKUserScript(source: "if(window===top)Object.defineProperty(window,'AideNativeCapture',{value:args=>window.webkit.messageHandlers.aideAppCapture.postMessage(args)});", injectionTime: .atDocumentStart, forMainFrameOnly: true))
            controller.addUserScript(WKUserScript(source: "if(window===top)Object.defineProperty(window, 'AideNativeSpeech', {value:args=>window.webkit.messageHandlers.aideLocalSpeech.postMessage(args)});", injectionTime: .atDocumentStart, forMainFrameOnly: true))
            controller.addUserScript(WKUserScript(source: """
            if (window === top) {
              const request = (operation, options) => window.webkit.messageHandlers.aideBiometrics.postMessage({operation, options:options || {}}).then(result => {
                if (result.error) throw new DOMException(result.error.message, result.error.name);
                return result;
              });
              Object.defineProperty(window, 'AideNativeBiometrics', {value:Object.freeze({
                status:()=>request('status'), create:options=>request('create',options), get:options=>request('get',options)
              }), writable:false, configurable:false});
            }
            """, injectionTime: .atDocumentStart, forMainFrameOnly: true))
            controller.addUserScript(WKUserScript(source: script, injectionTime: .atDocumentStart,
                                                  forMainFrameOnly: smokeOutput == nil))
        }
        let web = WKWebView(frame: .zero, configuration: configuration)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.allowsBackForwardNavigationGestures = true
        web.isInspectable = smokeOutput != nil
        window.contentView = web
        views[window] = web
        titleObservers[ObjectIdentifier(web)] = web.observe(\.title, options: [.new]) { [weak window] view, _ in
            window?.title = String((view.title?.isEmpty == false ? view.title! : "Aide").prefix(120))
        }
        window.makeFirstResponder(web)
        return web
    }

    var activeWeb: WKWebView? { views[NSApp.keyWindow ?? mainWindow] ?? views[mainWindow] }

    private func createDetachedWorkbenchWindow(_ url: URL, beside owner: NSWindow) -> String? {
        guard let screen = owner.screen, detachedWindows.count < 16 else { return nil }
        let available = screen.visibleFrame
        let gap: CGFloat = 12
        let ownerWidth = max(owner.minSize.width, (available.width * 0.60).rounded(.down))
        let viewWidth = available.width - ownerWidth - gap
        guard viewWidth >= 320, available.height >= owner.minSize.height else { return nil }
        let original = detachedLayouts[owner]?.original ?? owner.frame
        let fitted = NSRect(x: available.minX, y: available.minY, width: ownerWidth, height: available.height)
        let viewFrame = NSRect(x: fitted.maxX + gap, y: fitted.minY, width: viewWidth, height: fitted.height)
        owner.setFrame(fitted, display: true)
        detachedLayouts[owner] = (original, owner.frame)
        let window = makeWindow()
        window.tabbingMode = .disallowed
        window.minSize = NSSize(width: 320, height: 240)
        window.setFrame(viewFrame, display: false)
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        if url.path.hasPrefix("/plugin-viewer/") {
            let controller = configuration.userContentController
            controller.addScriptMessageHandler(self, contentWorld: .defaultClient, name: "aideDetachedWindowClose")
            controller.addUserScript(WKUserScript(source: """
            addEventListener('click', event => {
              if (event.isTrusted && event.target instanceof Element && event.target.closest('#viewer-close')) {
                event.stopImmediatePropagation();
                void window.webkit.messageHandlers.aideDetachedWindowClose.postMessage('close');
              }
            }, true);
            """, injectionTime: .atDocumentStart, forMainFrameOnly: true, in: .defaultClient))
        }
        let web = WKWebView(frame: .zero, configuration: configuration)
        web.navigationDelegate = self
        window.contentView = web
        window.makeFirstResponder(web)
        let id = UUID().uuidString.lowercased()
        detachedWindows[id] = (window, owner, web, url)
        titleObservers[ObjectIdentifier(web)] = web.observe(\.title, options: [.new]) { [weak window] view, _ in
            window?.title = String((view.title?.isEmpty == false ? view.title! : "Aide").prefix(120))
        }
        web.load(URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData))
        window.makeKeyAndOrderFront(nil)
        return id
    }

    private func closeDetachedWindows(ownedBy owner: NSWindow) {
        let windows = detachedWindows.values.filter { $0.owner === owner }.map { $0.window }
        for window in windows { window.performClose(nil) }
    }

    @objc func newTab() {
        guard let origin = origin else { return }
        let child = makeWindow()
        let web = makeWebView(configuration: WKWebViewConfiguration(), window: child)
        mainWindow.addTabbedWindow(child, ordered: .above)
        child.makeKeyAndOrderFront(nil)
        web.load(URLRequest(url: origin))
    }

    private func showChildTab(_ child: NSWindow, from opener: NSWindow) {
        let tabHost: NSWindow = opener.tabbingMode == .disallowed ? mainWindow : opener
        tabHost.addTabbedWindow(child, ordered: .above)
        child.makeKeyAndOrderFront(nil)
    }

    private func showViewer(_ child: NSWindow, from opener: NSWindow) {
        if let group = child.tabGroup, group.windows.count > 1 {
            group.removeWindow(child)
        }
        child.tabbingMode = .disallowed

        let core = opener.tabGroup?.selectedWindow ?? opener
        if let screen = core.screen ?? NSScreen.main {
            let coreFrame = core.frame
            var viewerFrame: NSRect
            if core.styleMask.contains(.fullScreen) {
                let separateScreen = NSScreen.screens.first(where: { $0.frame != screen.frame }) ?? screen
                let bounds = separateScreen.visibleFrame.insetBy(dx: 8, dy: 8)
                viewerFrame = NSRect(x: bounds.midX, y: bounds.minY, width: bounds.width / 2, height: bounds.height)
            } else {
                let placement = viewerPlacements.values.first(where: { $0.matches(core) }) ?? ViewerPlacement(core: core)
                let frames = DesktopViewerFrames.beside(coreFrame, coreMin: core.minSize, visible: screen.visibleFrame)
                if frames.core != coreFrame {
                    let original = placement.restore.flatMap { $0.applied == coreFrame ? $0.original : nil } ?? coreFrame
                    core.setFrame(frames.core, display: true)
                    placement.restore = (original, core.frame)
                }
                viewerPlacements[ObjectIdentifier(child)] = placement
                viewerFrame = frames.viewer
            }
            child.minSize = NSSize(width: min(DesktopViewerFrames.minSize.width, viewerFrame.width),
                                   height: min(DesktopViewerFrames.minSize.height, viewerFrame.height))
            child.setFrame(viewerFrame, display: true)
        }
        child.orderFront(nil)
    }

    private func restoreViewerPlacement(_ child: ObjectIdentifier) {
        guard let placement = viewerPlacements.removeValue(forKey: child),
              !viewerPlacements.values.contains(where: { $0 === placement }),
              let restore = placement.restore, let core = placement.tabGroup?.selectedWindow ?? placement.core,
              views[core] != nil, core.frame == restore.applied else { return }
        core.setFrame(restore.original, display: true)
    }

    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration,
                 for navigationAction: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        guard let origin = origin, let url = navigationAction.request.url, let mainWindow = mainWindow else { return nil }
        if DesktopPolicy.local(url, origin: origin) || url.absoluteString == "about:blank" {
            let child = makeWindow()
            let web = makeWebView(configuration: configuration, window: child)
            let opener = webView.window ?? mainWindow
            if url.absoluteString == "about:blank", navigationAction.sourceFrame.isMainFrame,
               DesktopPolicy.media(navigationAction.sourceFrame.securityOrigin, expected: origin) {
                // WKWindowFeatures does not expose the bare JavaScript `popup` feature.
                let hide = webView.url.map { DesktopPolicy.terminalWorkbench($0, origin: origin) } == true
                viewerReservations[ObjectIdentifier(child)] = ViewerReservation(opener: opener, hidden: hide)
                if hide { return web }
            }
            showChildTab(child, from: opener)
            return web
        }
        if navigationAction.navigationType == .linkActivated && DesktopPolicy.external(url) {
            NSWorkspace.shared.open(url)
        }
        return nil
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationAction: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if let detached = detachedWindows.values.first(where: { $0.web === webView }) {
            let mainView = navigationAction.targetFrame?.isMainFrame == true && navigationAction.request.url == detached.url
            let packagedFrame = detached.url.path.hasPrefix("/plugin-window/") &&
                navigationAction.targetFrame?.isMainFrame == false && navigationAction.request.url?.absoluteString == "about:srcdoc"
            decisionHandler((mainView || packagedFrame) && !navigationAction.shouldPerformDownload ? .allow : .cancel)
            return
        }
        guard let origin = origin, let url = navigationAction.request.url else {
            decisionHandler(.cancel); return
        }
        if navigationAction.targetFrame?.isMainFrame == true, url.absoluteString != "about:blank", let child = webView.window,
           let reservation = viewerReservations.removeValue(forKey: ObjectIdentifier(child)) {
            let opener: NSWindow = reservation.opener.flatMap { views[$0] == nil ? nil : $0 } ?? mainWindow
            if !navigationAction.shouldPerformDownload, DesktopPolicy.pluginViewerWindow(url, origin: origin) {
                showViewer(child, from: opener)
            } else if reservation.hidden {
                showChildTab(child, from: opener)
            }
        }
        if navigationAction.shouldPerformDownload && url.absoluteString.hasPrefix("blob:null/")
            && DesktopPolicy.uiFrame(navigationAction.sourceFrame, expected: origin) {
            decisionHandler(.download)
        } else if DesktopPolicy.local(url, origin: origin) || url.absoluteString == "about:blank" {
            decisionHandler(navigationAction.shouldPerformDownload ? .download : .allow)
        } else {
            // Embedded remote subframes are ordinary web content with no local media grant.
            if navigationAction.targetFrame?.isMainFrame == false
                && (["http", "https"].contains(url.scheme ?? "")
                    || url.scheme == "data" && DesktopPolicy.media(navigationAction.sourceFrame.securityOrigin, expected: origin)) {
                decisionHandler(.allow)
            } else {
                if navigationAction.navigationType == .linkActivated && DesktopPolicy.external(url) {
                    NSWorkspace.shared.open(url)
                }
                decisionHandler(.cancel)
            }
        }
    }

    func webView(_ webView: WKWebView, decidePolicyFor navigationResponse: WKNavigationResponse,
                 decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        if detachedWindows.values.contains(where: { $0.web === webView }) {
            decisionHandler(navigationResponse.canShowMIMEType ? .allow : .cancel)
            return
        }
        decisionHandler(navigationResponse.canShowMIMEType ? .allow : .download)
    }

    func webView(_ webView: WKWebView, didReceive challenge: URLAuthenticationChallenge,
                 completionHandler: @escaping (URLSession.AuthChallengeDisposition, URLCredential?) -> Void) {
        guard let origin = origin, let session = session,
              challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              challenge.protectionSpace.host == origin.host,
              challenge.protectionSpace.port == origin.port else {
            completionHandler(.performDefaultHandling, nil); return
        }
        func rejectCertificate() {
            completionHandler(.cancelAuthenticationChallenge, nil)
            // WebKit can report a cancelled navigation after a rejected challenge.
            // Show recovery immediately so the main window cannot remain blank.
            DispatchQueue.main.async { [weak self, weak webView] in
                guard let self = self, let webView = webView else { return }
                self.recoverMainWebView(webView, message: "本地 HTTPS 证书校验失败，请重试连接或检查本地服务。")
            }
        }
        guard let trust = challenge.protectionSpace.serverTrust,
              let chain = SecTrustCopyCertificateChain(trust) as? [SecCertificate],
              let certificate = chain.first else { rejectCertificate(); return }
        let digest = SHA256.hash(data: SecCertificateCopyData(certificate) as Data).map { String(format: "%02x", $0) }.joined()
        guard digest == session.certificateSHA256 else { rejectCertificate(); return }
        // Exact installation certificate pin, hostname and date validation; no global trust change.
        SecTrustSetAnchorCertificates(trust, [certificate] as CFArray)
        SecTrustSetAnchorCertificatesOnly(trust, true)
        SecTrustSetPolicies(trust, SecPolicyCreateSSL(true, "localhost" as CFString))
        if SecTrustEvaluateWithError(trust, nil) {
            completionHandler(.useCredential, URLCredential(trust: trust))
        } else { rejectCertificate() }
    }

    func webView(_ webView: WKWebView, requestMediaCapturePermissionFor securityOrigin: WKSecurityOrigin,
                 initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType,
                 decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        guard let origin = origin, DesktopPolicy.media(securityOrigin, expected: origin),
              DesktopPolicy.media(frame.securityOrigin, expected: origin) else {
            decisionHandler(.deny); return
        }
        decisionHandler(.prompt)
    }

    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        guard let origin = origin, DesktopPolicy.uiFrame(frame, expected: origin) else {
            completionHandler(nil); return
        }
        let panel = NSOpenPanel()
        panel.canChooseDirectories = parameters.allowsDirectories
        panel.canChooseFiles = true
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.beginSheetModal(for: webView.window ?? mainWindow) { response in
            completionHandler(response == .OK ? panel.urls : nil)
        }
        if webView === smokeComponentWeb {
            smokeComponents["upload"] = true
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) { panel.cancel(nil) }
        }
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        guard let origin = origin, DesktopPolicy.media(frame.securityOrigin, expected: origin) else {
            completionHandler(); return
        }
        let alert = NSAlert()
        alert.messageText = "Aide"
        alert.informativeText = String(message.prefix(8000))
        alert.addButton(withTitle: "好")
        alert.beginSheetModal(for: webView.window ?? mainWindow) { _ in completionHandler() }
        if webView === smokeComponentWeb {
            smokeComponents["alert"] = true
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) { alert.buttons[0].performClick(nil) }
        }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        guard let origin = origin, DesktopPolicy.media(frame.securityOrigin, expected: origin) else {
            completionHandler(false); return
        }
        let alert = NSAlert()
        alert.messageText = "Aide"
        alert.informativeText = String(message.prefix(8000))
        alert.addButton(withTitle: "确认"); alert.addButton(withTitle: "取消")
        alert.beginSheetModal(for: webView.window ?? mainWindow) { response in completionHandler(response == .alertFirstButtonReturn) }
        if webView === smokeComponentWeb {
            smokeComponents["confirm"] = true
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) { alert.buttons[1].performClick(nil) }
        }
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String,
                 defaultText: String?, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (String?) -> Void) {
        guard let origin = origin, DesktopPolicy.media(frame.securityOrigin, expected: origin) else {
            completionHandler(nil); return
        }
        let alert = NSAlert()
        alert.messageText = String(prompt.prefix(2000))
        let input = NSTextField(string: defaultText ?? "")
        input.frame = NSRect(x: 0, y: 0, width: 320, height: 24)
        alert.accessoryView = input
        alert.addButton(withTitle: "确认"); alert.addButton(withTitle: "取消")
        alert.beginSheetModal(for: webView.window ?? mainWindow) { response in
            completionHandler(response == .alertFirstButtonReturn ? input.stringValue : nil)
        }
        if webView === smokeComponentWeb {
            smokeComponents["prompt"] = true
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) { alert.buttons[1].performClick(nil) }
        }
    }

    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) {
        track(download)
    }
    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) {
        track(download)
    }
    func track(_ download: WKDownload) {
        downloads[ObjectIdentifier(download)] = download
        download.delegate = self
    }
    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse,
                  suggestedFilename: String, completionHandler: @escaping (URL?) -> Void) {
        let panel = NSSavePanel()
        panel.nameFieldStringValue = URL(fileURLWithPath: suggestedFilename).lastPathComponent
        panel.directoryURL = FileManager.default.urls(for: .downloadsDirectory, in: .userDomainMask).first
        panel.beginSheetModal(for: download.webView?.window ?? mainWindow) { result in
            completionHandler(result == .OK ? panel.url : nil)
        }
        if download.webView === smokeComponentWeb {
            smokeComponents["download"] = true
            DispatchQueue.main.asyncAfter(deadline: .now() + 0.15) { panel.cancel(nil) }
        }
    }
    func downloadDidFinish(_ download: WKDownload) { downloads.removeValue(forKey: ObjectIdentifier(download)) }
    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        downloads.removeValue(forKey: ObjectIdentifier(download))
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage) {
        if smokeOutput != nil, let origin = origin, let web = message.webView,
           message.body as? String == "plugin-frame-ready", let url = message.frameInfo.request.url,
           DesktopPolicy.pluginURL(url, origin: origin) {
            smokePluginFrames[ObjectIdentifier(web)] = message.frameInfo
            return
        }
        guard let origin = origin, message.frameInfo.isMainFrame,
              DesktopPolicy.media(message.frameInfo.securityOrigin, expected: origin) else { return }
        if let kind = message.body as? String, ["runtime-error", "promise-error"].contains(kind) { pageErrors += 1 }
    }

    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage,
                               replyHandler: @escaping (Any?, String?) -> Void) {
        if message.name == "aideDetachedWindowClose" {
            if message.frameInfo.isMainFrame, message.body as? String == "close",
               let detached = detachedWindows.values.first(where: { $0.web === message.webView }),
               detached.url.path.hasPrefix("/plugin-viewer/"), message.frameInfo.request.url == detached.url {
                detached.window.performClose(nil)
            }
            replyHandler(nil, nil)
            return
        }
        func reject(_ error: BiometricFailure, name: String = "NotAllowedError") {
            replyHandler(["error": ["name": name, "message": error.message]], nil)
        }
        if message.name == "aideResourceUsage" {
            guard let origin = origin, message.frameInfo.isMainFrame, message.body as? String == "sample",
                  DesktopPolicy.media(message.frameInfo.securityOrigin, expected: origin),
                  let web = message.webView, let source = web.url, source.path == "/",
                  DesktopPolicy.local(source, origin: origin), web === activeWeb,
                  web.window?.isVisible == true, !readingResources else {
                replyHandler(nil, "Resource sampling unavailable"); return
            }
            readingResources = true
            DispatchQueue.global(qos: .utility).async {
                let sample = DesktopResources.snapshot()
                DispatchQueue.main.async {
                    self.readingResources = false
                    guard web === self.activeWeb, web.url == source, web.window?.isVisible == true else {
                        replyHandler(nil, "Inactive workbench"); return
                    }
                    replyHandler(sample, nil)
                }
            }
            return
        }
        if message.name == "aideWorkbenchWindow" {
            guard let origin = origin, message.frameInfo.isMainFrame,
                  DesktopPolicy.media(message.frameInfo.securityOrigin, expected: origin),
                  let web = message.webView, let source = web.url, let owner = web.window,
                  views[owner] === web, DesktopPolicy.local(source, origin: origin), source.path == "/",
                  let body = message.body as? [String: Any], body.count == 2, let action = body["action"] as? String else {
                replyHandler([String: String](), nil); return
            }
            if action == "close", let id = body["id"] as? String, let detached = detachedWindows[id], detached.owner === owner {
                detached.window.performClose(nil)
            } else if action == "open", owner.isVisible, let path = body["path"] as? String,
                      let url = URL(string: path, relativeTo: origin)?.absoluteURL,
                      DesktopPolicy.detachedWindowURL(url, origin: origin),
                      let id = createDetachedWorkbenchWindow(url, beside: owner) {
                replyHandler(["id": id], nil); return
            }
            replyHandler([String: String](), nil); return
        }
        if message.name == "aideAppCapture" {
            guard let origin = origin, message.frameInfo.isMainFrame,
                  DesktopPolicy.media(message.frameInfo.securityOrigin, expected: origin),
                  let web = message.webView, let url = web.url, DesktopPolicy.biometric(url, origin: origin),
                  let body = message.body as? [String: Any], body.count <= 3, let action = body["action"] as? String else { replyHandler(["error": "Capture scope rejected"], nil); return }
            if action == "status" { replyHandler(appCapture.status(), nil); return }
            guard web === activeWeb, web.window?.isVisible == true else { replyHandler(["error": "Capture settings window is inactive"], nil); return }
            if action == "configure", let enabled = body["enabled"] as? Bool, let modifier = body["modifier"] as? String, ["shift", "command"].contains(modifier) { appCapture.configure(enabled: enabled, modifier: modifier); replyHandler(appCapture.status(), nil); return }
            if action == "permissions" { appCapture.requestPermissions(); replyHandler(appCapture.status(), nil); return }
            replyHandler(["error": "Capture action rejected"], nil); return
        }
        if message.name == "aideLocalSpeech" {
            guard let origin = origin, message.frameInfo.isMainFrame,
                  DesktopPolicy.media(message.frameInfo.securityOrigin, expected: origin),
                  let web = message.webView, let url = web.url, DesktopPolicy.local(url, origin: origin), url.path == "/",
                  let body = message.body as? [String: Any], body.count <= 2,
                  let action = body["action"] as? String, ["start", "stop", "status"].contains(action),
                  let key = body["session"] as? String, key.count == 36 else { replyHandler(["error": "Speech scope rejected"], nil); return }
            if action == "stop", localSpeech.session == key { localSpeech.stop(); replyHandler(localSpeech.snapshot(), nil); return }
            guard web === activeWeb, web.window?.isVisible == true else { localSpeech.stop(); replyHandler(["error": "语音窗口已切换，录音已停止"], nil); return }
            if action == "status" { guard localSpeech.session == key else { replyHandler(["error": "Speech session revoked"], nil); return }; replyHandler(localSpeech.snapshot(), nil); return }
            if action == "start" { localSpeech.start(key) { value in
                guard web === self.activeWeb, web.url == url else { self.localSpeech.stop(); replyHandler(["error": "Speech scope revoked"], nil); return }
                replyHandler(value, nil)
            }; return }
            replyHandler(["error": "Speech session rejected"], nil); return
        }
        guard message.name == "aideBiometrics", let origin = origin, message.frameInfo.isMainFrame,
              DesktopPolicy.media(message.frameInfo.securityOrigin, expected: origin),
              let web = message.webView, let source = web.url, DesktopPolicy.biometric(source, origin: origin),
              let body = message.body as? [String: Any], body.count <= 2,
              let encoded = try? JSONSerialization.data(withJSONObject: body), encoded.count <= 65536,
              let operation = body["operation"] as? String, ["status", "create", "get"].contains(operation),
              let options = body["options"] as? [String: Any], options.count <= 16 else {
            reject(.invalidOptions, name: "SecurityError"); return
        }
        if operation == "status" { replyHandler(biometrics.status(), nil); return }
        guard web.window?.isVisible == true, web === activeWeb else { reject(.cancelled); return }
        let port = origin.port ?? 443
        let ceremonyOrigin = "https://localhost" + (port == 443 ? "" : ":\(port)")
        biometrics.perform(operation: operation, options: options, origin: ceremonyOrigin) { result in
            guard web.url == source, web.window?.isVisible == true, web === self.activeWeb else { reject(.cancelled); return }
            switch result {
            case .success(let value): replyHandler(value, nil)
            case .failure(let error): reject(error, name: error == .cancelled ? "NotAllowedError" : "OperationError")
            }
        }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if webView === views[mainWindow] { deliverReference() }
        if smokeOutput != nil && webView == views[mainWindow] { smokeProbe(webView) }
    }

    private func recoverMainWebView(_ webView: WKWebView, message: String) {
        guard views[mainWindow] === webView else { return }
        views.removeValue(forKey: mainWindow)
        titleObservers.removeValue(forKey: ObjectIdentifier(webView))
        webView.navigationDelegate = nil
        showLoading(message)
        startupProgress?.stopAnimation(nil)
        startupProgress?.isHidden = true
        retryButton?.isHidden = false
        if smokeOutput != nil { writeSmoke(["ok": false, "stage": "navigation", "message": "Local workbench connection failed"]) }
    }

    private func navigationFailed(_ webView: WKWebView, error: Error) {
        let failure = error as NSError
        if failure.domain == NSURLErrorDomain && failure.code == NSURLErrorCancelled { return }
        recoverMainWebView(webView, message: "工作台连接失败，请检查本地服务后重试（错误 \(failure.code)）。")
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        navigationFailed(webView, error: error)
    }

    func webView(_ webView: WKWebView, didFail navigation: WKNavigation!, withError error: Error) {
        navigationFailed(webView, error: error)
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        recoverMainWebView(webView, message: "工作台网页进程已停止，请重试连接。")
    }

    func smokeProbe(_ web: WKWebView) {
        smokeAttempts += 1
        if !smokeTabsChecked {
            smokeTabsChecked = true
            checkNativeTabs(web)
            return
        }
        let script = """
        const ready = typeof state !== 'undefined' && Boolean(state.config) && !document.getElementById('login-dialog')?.open;
        if (!ready) return {ready:false};
        const locked = !document.getElementById('lock-screen')?.hidden || window.LockCluster?.effectiveLocked?.() === true;
        if (locked) return {ready:false, needsUnlock:true};
        if (!document.getElementById('settings-sheet')?.classList.contains('open')) document.getElementById('brand-mini')?.click();
        await new Promise(r=>setTimeout(r,700));
        return {
          ready:true, title:document.title, motion:document.documentElement.dataset.motionLayer,
          settings:document.getElementById('settings-sheet')?.classList.contains('open'),
          width:innerWidth, scrollWidth:document.documentElement.scrollWidth,
          media:typeof navigator.mediaDevices?.getUserMedia === 'function',
          webSocket:typeof WebSocket === 'function', audio:typeof AudioContext === 'function',
          speechRecognition:typeof (window.SpeechRecognition||window.webkitSpeechRecognition) === 'function',
          webAuthn:typeof PublicKeyCredential === 'function',
          platformAuthenticator:await (window.PublicKeyCredential?.isUserVerifyingPlatformAuthenticatorAvailable?.().catch(()=>false)??false)
        };
        """
        web.callAsyncJavaScript(script, arguments: [:], in: nil, in: .page) { result in
            if case .success(let raw) = result, var record = raw as? [String: Any], record["ready"] as? Bool == true {
                if !self.smokePluginTabsChecked {
                    self.smokePluginTabsChecked = true
                    self.checkPluginPages(web) { self.smokeProbe(web) }
                    return
                }
                record.merge(self.smokeTabResults) { _, new in new }
                record["pageErrors"] = self.pageErrors
                record["microphoneAuthorization"] = AVCaptureDevice.authorizationStatus(for: .audio).rawValue
                record["ok"] = self.pageErrors == 0 && record["settings"] as? Bool == true && record["nativeTabs"] as? Bool == true && record["closeReopen"] as? Bool == true && record["nativePanels"] as? Bool == true && record["pluginPages"] as? Bool == true && record["sandboxPanels"] as? Bool == true
                record["nativeApp"] = Bundle.main.bundleIdentifier ?? ""
                self.writeSmoke(record)
                if let destination = self.smokeOutput?.deletingLastPathComponent().appendingPathComponent("native-workbench.png") {
                    web.takeSnapshot(with: nil) { image, _ in
                        if let data = image?.tiffRepresentation, let bitmap = NSBitmapImageRep(data: data),
                           let png = bitmap.representation(using: .png, properties: [:]) {
                            try? png.write(to: destination, options: .atomic)
                        }
                    }
                }
            } else if self.smokeAttempts < 300 {
                var record = (try? result.get()) as? [String: Any] ?? [:]
                record["ok"] = false
                record["stage"] = record["needsUnlock"] as? Bool == true ? "awaiting-user-unlock" : "page-ready"
                record.merge(self.smokeTabResults) { _, new in new }
                self.writeSmoke(record)
                DispatchQueue.main.asyncAfter(deadline: .now() + 2) { self.smokeProbe(web) }
            } else { self.writeSmoke(["ok": false, "stage": "page-ready", "pageErrors": self.pageErrors]) }
        }
    }

    // Exercise actual AppKit tabs and close/reopen without inspecting private page data.
    func checkNativeTabs(_ web: WKWebView) {
        web.evaluateJavaScript("window.open(location.origin + '/', '_blank');") { _, _ in
            DispatchQueue.main.asyncAfter(deadline: .now() + 3) {
                let children = self.views.keys.filter { $0 != self.mainWindow }
                self.smokeTabResults["nativeTabs"] = children.count == 1 && self.mainWindow.tabbedWindows?.count == 2
                if let child = children.first, let childWeb = self.views[child] {
                    self.smokeTabResults["sharedWebStore"] = childWeb.configuration.websiteDataStore === web.configuration.websiteDataStore
                    self.checkNativePanels(childWeb) {
                        child.performClose(nil)
                        self.finishTabCheck(web)
                    }
                } else { self.finishTabCheck(web) }
            }
        }
    }

    func checkPluginPages(_ web: WKWebView, completion: @escaping () -> Void) {
        let script = """
        if (!window.AidePluginWorkbenchTabs) return false;
        await loadPluginsPanel();
        const plugins=['compare','professional-project'].map(id=>state.plugins.find(p=>p.id===id&&p.enabled&&p.workbench?.protocol===1));
        if (plugins.some(p=>!p)) return false;
        for (const plugin of plugins) if (!await window.AidePluginWorkbench.open(plugin,pluginWorkbenchServices())) return false;
        return true;
        """
        web.callAsyncJavaScript(script, arguments: [:], in: nil, in: .page) { result in
            guard (try? result.get()) as? Bool == true else {
                self.smokeTabResults["pluginPages"] = false; completion(); return
            }
            self.waitForPluginPages(attempt: 0, completion: completion)
        }
    }

    func waitForPluginPages(attempt: Int, completion: @escaping () -> Void) {
        let children = views.keys.filter { $0 != mainWindow }
        let group = DispatchGroup()
        var ready = 0
        for child in children {
            guard let web = views[child] else { continue }
            group.enter()
            web.evaluateJavaScript("Boolean(document.querySelector('.plugin-workbench-page iframe')?.getAttribute('src')?.startsWith('/plugin-workbench/'))") { value, _ in
                if value as? Bool == true {
                    ready += 1
                    if let output = self.smokeOutput {
                        let plugin = URLComponents(url: web.url ?? self.origin!, resolvingAgainstBaseURL: false)?.fragment
                            .flatMap { URLComponents(string: "?" + $0)?.queryItems?.first(where: { $0.name == "pluginWorkbench" })?.value }
                        if ["compare", "professional-project"].contains(plugin ?? "") {
                            web.takeSnapshot(with: nil) { image, _ in
                                if let data = image?.tiffRepresentation, let bitmap = NSBitmapImageRep(data: data),
                                   let png = bitmap.representation(using: .png, properties: [:]) {
                                    try? png.write(to: output.deletingLastPathComponent().appendingPathComponent("native-plugin-" + plugin! + ".png"), options: .atomic)
                                }
                            }
                        }
                    }
                }
                group.leave()
            }
        }
        group.notify(queue: .main) {
            if ready == 2 || attempt >= 20 {
                self.smokeTabResults["pluginPages"] = ready == 2 && self.mainWindow.tabbedWindows?.count == 3
                let finish = {
                    for child in children { child.performClose(nil) }
                    self.reopen()
                    completion()
                }
                if let child = children.first, let childWeb = self.views[child],
                   let frame = self.smokePluginFrames[ObjectIdentifier(childWeb)] {
                    self.checkSandboxPanels(childWeb, frame: frame) {
                        finish()
                    }
                } else { self.smokeTabResults["sandboxPanels"] = false; finish() }
            } else {
                DispatchQueue.main.asyncAfter(deadline: .now() + 1) { self.waitForPluginPages(attempt: attempt + 1, completion: completion) }
            }
        }
    }

    func finishTabCheck(_ web: WKWebView) {
        mainWindow.performClose(nil)
        let hidden = !mainWindow.isVisible
        reopen()
        smokeTabResults["closeReopen"] = hidden && mainWindow.isVisible && views[mainWindow] === web
        smokeProbe(web)
    }

    func checkNativePanels(_ web: WKWebView, completion: @escaping () -> Void) {
        smokeComponentWeb = web
        smokeComponents = [:]
        // Controlled local UI fixtures only; no files selected, uploaded or saved.
        let script = """
        alert('Aide native dialog check');
        const cancelled = !confirm('Aide native cancel check') && prompt('Aide native prompt check') === null;
        const input = document.createElement('input'); input.type = 'file'; document.body.append(input); input.click();
        await new Promise(r=>setTimeout(r,900)); input.remove();
        const url = URL.createObjectURL(new Blob(['Aide native download check'], {type:'text/plain'}));
        const link = document.createElement('a'); link.href=url; link.download='aide-desktop-check.txt';
        document.body.append(link); link.click();
        await new Promise(r=>setTimeout(r,1500)); link.remove(); URL.revokeObjectURL(url);
        return cancelled;
        """
        web.callAsyncJavaScript(script, arguments: [:], in: nil, in: .page) { result in
            let components = ["alert", "confirm", "prompt", "upload", "download"]
            var diagnostic: [String: Any] = [:]
            for component in components {
                diagnostic[component] = self.smokeComponents[component] == true
            }
            switch result {
            case .success(let value):
                diagnostic["cancelled"] = value as? Bool == true
            case .failure(let error):
                let failure = error as NSError
                diagnostic["errorDomain"] = failure.domain
                diagnostic["errorCode"] = failure.code
            }
            self.smokeTabResults["nativePanelDiagnostics"] = diagnostic
            self.smokeTabResults["nativePanels"] = diagnostic["cancelled"] as? Bool == true
                && components.allSatisfy { self.smokeComponents[$0] == true }
            self.smokeComponentWeb = nil
            completion()
        }
    }

    // Plugins use an opaque sandbox. Dialogs are blocked, and the workbench
    // provides the visible save button for exports.
    func checkSandboxPanels(_ web: WKWebView, frame: WKFrameInfo, completion: @escaping () -> Void) {
        guard let url = web.url,
              let fragment = URLComponents(url: url, resolvingAgainstBaseURL: false)?.fragment,
              let plugin = URLComponents(string: "?" + fragment)?.queryItems?.first(where: { $0.name == "pluginWorkbench" })?.value,
              ["compare", "professional-project"].contains(plugin) else {
            smokeTabResults["sandboxPanels"] = false
            smokeTabResults["sandboxPanelDiagnostics"] = ["fixture": false]
            completion(); return
        }
        smokeComponentWeb = web
        smokeComponents = [:]
        let frameScript = """
        alert('Aide sandbox dialog check');
        const suppressed = confirm('Aide sandbox confirm check') === false
          && prompt('Aide sandbox prompt check') === null;
        const input = document.createElement('input'); input.type = 'file'; document.body.append(input); input.click();
        await new Promise(r=>setTimeout(r,900)); input.remove();
        window.parent.postMessage({type:'aide.workbench.export', protocol:1, pluginId,
          requestId:'export_987654321', name:'aide-desktop-check.txt',
          bytes:new Uint8Array([65,105,100,101]).buffer}, '*');
        return suppressed;
        """
        web.callAsyncJavaScript(frameScript, arguments: ["pluginId": plugin], in: frame, in: .page) { result in
            let suppressed = (try? result.get()) as? Bool == true
            let parentScript = """
            const button = document.querySelector('.plugin-workbench-export');
            for (let i=0; i<40 && (!button || button.hidden || button.title !== 'aide-desktop-check.txt'); i++)
              await new Promise(r=>setTimeout(r,100));
            if (!button || button.hidden || button.title !== 'aide-desktop-check.txt') return false;
            button.click();
            await new Promise(r=>setTimeout(r,1500));
            return true;
            """
            web.callAsyncJavaScript(parentScript, arguments: [:], in: nil, in: .page) { exportResult in
                let exported = (try? exportResult.get()) as? Bool == true
                let blockedDialogs = ["alert", "confirm", "prompt"].allSatisfy { self.smokeComponents[$0] != true }
                let uploaded = self.smokeComponents["upload"] == true
                let downloaded = self.smokeComponents["download"] == true
                self.smokeTabResults["sandboxPanelDiagnostics"] = [
                    "dialogsSuppressed": suppressed && blockedDialogs,
                    "upload": uploaded, "workbenchExport": exported, "download": downloaded
                ]
                self.smokeTabResults["sandboxPanels"] = suppressed && blockedDialogs && uploaded && exported && downloaded
                self.smokeComponentWeb = nil
                completion()
            }
        }
    }

    func writeSmoke(_ record: [String: Any]) {
        guard let output = smokeOutput else { return }
        var record = record
        let biometricStatus = biometrics.status()
        record["nativeTouchIdAvailable"] = biometricStatus["available"]
        record["nativeTouchIdCredentialCount"] = (biometricStatus["credentialIds"] as? [String])?.count ?? 0
        guard let data = try? JSONSerialization.data(withJSONObject: record, options: [.prettyPrinted]) else { return }
        try? FileManager.default.createDirectory(at: output.deletingLastPathComponent(), withIntermediateDirectories: true)
        try? data.write(to: output, options: .atomic)
    }

    func stopMedia(_ web: WKWebView) {
        biometrics.cancel()
        web.evaluateJavaScript("window.aideAssistantCall?.end?.();window.aideAssistantLive?.stop?.();if(typeof voiceClose==='function')voiceClose();if(typeof ttsCancel==='function')ttsCancel();", completionHandler: nil)
    }
    func webViewDidClose(_ webView: WKWebView) { webView.window?.performClose(nil) }

    func windowShouldClose(_ sender: NSWindow) -> Bool {
        if let id = detachedWindows.first(where: { $0.value.window === sender })?.key,
           let detached = detachedWindows.removeValue(forKey: id) {
            detached.web.stopLoading()
            titleObservers.removeValue(forKey: ObjectIdentifier(detached.web))
            if !detachedWindows.values.contains(where: { $0.owner === detached.owner }),
               let layout = detachedLayouts.removeValue(forKey: detached.owner), detached.owner.frame == layout.fitted {
                detached.owner.setFrame(layout.original, display: true)
            }
            return true
        }
        if sender == mainWindow {
            closeDetachedWindows(ownedBy: sender)
            if let web = views[sender] { stopMedia(web) }
            sender.orderOut(nil)
            return false
        }
        let identity = ObjectIdentifier(sender)
        let hiddenReservation = viewerReservations[identity]?.hidden == true
        if approvedCloses.remove(identity) != nil || hiddenReservation {
            viewerReservations.removeValue(forKey: identity)
            restoreViewerPlacement(identity)
            closeDetachedWindows(ownedBy: sender)
            if let web = views[sender] {
                stopMedia(web)
                titleObservers.removeValue(forKey: ObjectIdentifier(web))
            }
            views.removeValue(forKey: sender)
            return true
        }
        guard let web = views[sender] else { return true }
        web.evaluateJavaScript("window.AidePluginWorkbench?.isDirty?.() === true") { value, error in
            let finish = {
                self.approvedCloses.insert(identity)
                sender.performClose(nil)
            }
            if value as? Bool == true || error != nil {
                let alert = NSAlert()
                alert.messageText = "关闭这个标签页？"
                alert.informativeText = "插件可能有未保存的修改。"
                alert.addButton(withTitle: "取消"); alert.addButton(withTitle: "关闭标签页")
                alert.beginSheetModal(for: sender) { response in
                    if response == .alertSecondButtonReturn { finish() }
                }
            } else { finish() }
        }
        return false
    }

    // Run only after unsaved-edit confirmation. A tab or window close is
    // not an app quit. Let launchd drain the owned job off the UI thread.
    private func finishQuit(_ sender: NSApplication) {
        let controller = root.appendingPathComponent("scripts/license_component.py")
        guard smokeOutput == nil, FileManager.default.fileExists(atPath: controller.path) else {
            sender.reply(toApplicationShouldTerminate: true)
            return
        }
        let process = Process()
        process.executableURL = URL(fileURLWithPath: "/usr/bin/env")
        process.arguments = ["python3", controller.path, "stop"]
        process.currentDirectoryURL = root
        process.standardInput = FileHandle.nullDevice
        process.standardOutput = FileHandle.nullDevice
        process.terminationHandler = { child in
            if child.terminationStatus != 0 { NSLog("Aide license service exit unconfirmed") }
            DispatchQueue.main.async { sender.reply(toApplicationShouldTerminate: true) }
        }
        do { try process.run() } catch {
            NSLog("Cannot start the Aide license controller")
            sender.reply(toApplicationShouldTerminate: true)
        }
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        let group = DispatchGroup()
        var dirty = false
        for web in views.values {
            group.enter()
            web.evaluateJavaScript("window.AidePluginWorkbench?.isDirty?.() === true || Boolean(document.querySelector('#prompt')?.value?.trim())") { value, error in
                if error != nil || value as? Bool != false { dirty = true }
                group.leave()
            }
        }
        group.notify(queue: .main) {
            guard dirty else { self.finishQuit(sender); return }
            let alert = NSAlert()
            alert.messageText = "退出 Aide？"
            alert.informativeText = "当前页面可能有未保存的内容，退出后无法恢复。"
            alert.addButton(withTitle: "取消"); alert.addButton(withTitle: "退出")
            alert.beginSheetModal(for: self.mainWindow) { response in
                if response == .alertSecondButtonReturn { self.finishQuit(sender) }
                else { sender.reply(toApplicationShouldTerminate: false) }
            }
        }
        return .terminateLater
    }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if startup == nil && (session == nil || views[mainWindow]?.url?.scheme == "about") {
            showLoading("正在重新连接本地工作台…")
            connect()
        }
        reopen(); return true
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { false }
    func applicationWillTerminate(_ notification: Notification) {
        localSpeech.stop()
        appCapture.stop()
        computerControlHost?.stop()
        for web in views.values { stopMedia(web) }
        startup?.terminate()
    }

    func windowDidBecomeKey(_ notification: Notification) {
        if let window = notification.object as? NSWindow, let web = views[window] { captureDestination = web }
    }
    func captureForegroundWindow() {
        guard !appCaptureBusy, appCapture.enabled, let target = NSWorkspace.shared.frontmostApplication,
              let web = captureDestination ?? activeWeb, views.values.contains(where: { $0 === web }),
              let origin = origin, let source = web.url, DesktopPolicy.biometric(source, origin: origin) else { appCapture.lastResult = "Capture destination is not ready"; return }
        appCapture.lastResult = "Capturing"
        appCaptureBusy = true
        let fail: (String) -> Void = { message in
            self.appCaptureBusy = false
            self.appCapture.lastResult = message
            web.window?.makeKeyAndOrderFront(nil); NSApp.activate(ignoringOtherApps: true)
            web.callAsyncJavaScript("window.AideDesktopCapture?.error(message)", arguments: ["message": message], in: nil, in: .page, completionHandler: nil)
        }
        web.evaluateJavaScript("window.AideDesktopCapture?.prepare()") { result, error in
            guard error == nil, let ticket = result as? String, !ticket.isEmpty else { fail("请先解锁 Aide 并连接工作区，再截屏。故障或弹窗关闭后可重试。"); return }
            Task { @MainActor in
                do {
                    var payload = try await self.appCapture.capture(target)
                    guard self.appCapture.enabled, web.url == source, self.views.values.contains(where: { $0 === web }) else { self.appCaptureBusy = false; return }
                    payload["ticket"] = ticket
                    if web.window?.isMiniaturized == true { web.window?.deminiaturize(nil) }
                    web.window?.makeKeyAndOrderFront(nil); NSApp.activate(ignoringOtherApps: true)
                    web.callAsyncJavaScript("return await window.AideDesktopCapture.receive(capture)", arguments: ["capture": payload], in: nil, in: .page) { result in
                        self.appCaptureBusy = false
                        switch result {
                        case .success(let accepted): self.appCapture.lastResult = (accepted as? Bool) == true ? "Attached" : "Capture draft was not accepted"
                        case .failure(let error): self.appCapture.lastResult = error.localizedDescription
                        }
                    }
                } catch { fail(error.localizedDescription) }
            }
        }
    }

    @objc func about() { NSApp.orderFrontStandardAboutPanel(nil) }
    @objc func settings() {
        activeWeb?.evaluateJavaScript("""
        if (document.getElementById('lock-screen')?.hidden && !document.getElementById('login-dialog')?.open
            && window.LockCluster?.effectiveLocked?.() !== true) document.getElementById('brand-mini')?.click();
        else document.getElementById('lock-password')?.focus();
        """, completionHandler: nil)
    }
    @objc func hideApp() { for web in views.values { stopMedia(web) }; NSApp.hide(nil) }
    @objc func reopen() { mainWindow.makeKeyAndOrderFront(nil); NSApp.activate(ignoringOtherApps: true) }
    @objc func closeWindow() { (NSApp.keyWindow ?? mainWindow).performClose(nil) }
    @objc func quit() { NSApp.terminate(nil) }
    @objc func reload() { activeWeb?.reload() }
    @objc func zoomIn() { if let web = activeWeb { web.pageZoom = min(2, web.pageZoom + 0.1) } }
    @objc func zoomOut() { if let web = activeWeb { web.pageZoom = max(0.5, web.pageZoom - 0.1) } }
    @objc func actualSize() { activeWeb?.pageZoom = 1 }
    @objc func openBrowser() { if let origin = origin { NSWorkspace.shared.open(origin) } }
    @objc func printPage() { activeWeb?.printOperation(with: .shared).run() }

    @objc func stopAndQuit() {
        let alert = NSAlert()
        alert.messageText = "停止 Aide 本地服务？"
        alert.informativeText = "正在执行的任务和通话将中断，数据会保留。"
        alert.addButton(withTitle: "取消"); alert.addButton(withTitle: "停止并退出")
        alert.beginSheetModal(for: mainWindow) { result in
            guard result == .alertSecondButtonReturn else { return }
            let process = Process()
            process.executableURL = URL(fileURLWithPath: "/bin/bash")
            process.arguments = [self.root.appendingPathComponent("scripts/aide.sh").path, "stop"]
            process.currentDirectoryURL = self.root
            process.environment = ProcessInfo.processInfo.environment.merging(
                ["PATH": FileManager.default.homeDirectoryForCurrentUser.path + "/.docker/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"]) { _, new in new }
            process.standardOutput = FileHandle.nullDevice
            process.standardError = FileHandle.nullDevice
            process.terminationHandler = { finished in
                DispatchQueue.main.async {
                    if finished.terminationStatus == 0 { NSApp.terminate(nil) }
                    else {
                        let warning = NSAlert()
                        warning.messageText = "部分本地组件未确认停止"
                        warning.informativeText = "请检查本地服务日志；数据已保留。"
                        warning.runModal()
                    }
                }
            }
            do { try process.run() } catch { NSSound.beep() }
        }
    }
}

func policyTests() {
    let origin = URL(string: "https://localhost:9999")!
    for value in ["https://localhost:9999/", "https://localhost:9999/api/files", "blob:https://localhost:9999/owned"] {
        precondition(DesktopPolicy.local(URL(string: value)!, origin: origin), value)
    }
    for value in ["https://localhost:9998/", "http://localhost:9999/", "https://localhost.evil.test:9999/",
                  "https://user:pass@localhost:9999/", "file:///etc/passwd", "javascript:alert(1)",
                  "blob:https://elsewhere.test/owned"] {
        precondition(!DesktopPolicy.local(URL(string: value)!, origin: origin), value)
    }
    precondition(DesktopPolicy.external(URL(string: "https://example.com")!))
    precondition(!DesktopPolicy.external(URL(string: "file:///etc/passwd")!))
    precondition(!DesktopPolicy.external(URL(string: "ssh://host")!))
    let prefix = "aide://reference/add#"
    precondition(DesktopPolicy.referenceLink(URL(string: prefix + String(repeating: "a", count: 8192 - prefix.utf8.count))!))
    for value in [prefix, prefix + String(repeating: "a", count: 8193 - prefix.utf8.count),
                  "aide://reference/add?type=link#data", "aide://reference:80/add#data",
                  "aide://user@reference/add#data", "aide://reference/%61dd#data", "https://reference/add#data"] {
        precondition(!DesktopPolicy.referenceLink(URL(string: value)!))
    }
    precondition(DesktopPolicy.referenceTarget(URL(string: origin.absoluteString + "/")!, origin: origin))
    for suffix in ["/#file=fixture", "/#pluginWorkbench=fixture", "/?test", "/plugin-window/fixture"] {
        precondition(!DesktopPolicy.referenceTarget(URL(string: origin.absoluteString + suffix)!, origin: origin))
    }
    precondition(DesktopPolicy.pluginURL(URL(string: "https://localhost:9999/plugin-workbench/" + String(repeating: "a", count: 64))!, origin: origin))
    let ticket = String(repeating: "a", count: 64)
    for path in ["/plugin-window/" + ticket, "/plugin-viewer/" + ticket + "/window"] {
        precondition(DesktopPolicy.detachedWindowURL(URL(string: "https://localhost:9999" + path)!, origin: origin))
        precondition(!DesktopPolicy.detachedWindowURL(URL(string: "https://localhost:9999" + path + "?data=1")!, origin: origin))
        precondition(!DesktopPolicy.detachedWindowURL(URL(string: "https://example.org" + path)!, origin: origin))
    }
    precondition(!DesktopPolicy.detachedWindowURL(URL(string: "https://localhost:9999/plugin-viewer/" + ticket + "/websockify")!, origin: origin))
    for path in ["/api/config", "/plugin-workbench/short", "/plugin-workbench/" + String(repeating: "a", count: 64) + "/extra"] {
        precondition(!DesktopPolicy.pluginURL(URL(string: "https://localhost:9999" + path)!, origin: origin))
    }
    let viewerPath = "/plugin-viewer/" + String(repeating: "a", count: 64) + "/window"
    precondition(DesktopPolicy.pluginViewerWindow(URL(string: origin.absoluteString + viewerPath)!, origin: origin))
    for value in ["https://localhost:9998" + viewerPath, "https://other.test:9999" + viewerPath,
                  origin.absoluteString + viewerPath + "?query", origin.absoluteString + viewerPath + "#fragment",
                  origin.absoluteString + "/plugin-viewer/short/window", origin.absoluteString + viewerPath + "/extra",
                  origin.absoluteString + viewerPath.replacingOccurrences(of: "/window", with: "/%77indow")] {
        precondition(!DesktopPolicy.pluginViewerWindow(URL(string: value)!, origin: origin), value)
    }
    precondition(DesktopPolicy.biometric(URL(string: "https://localhost:9999/#token=fixture")!, origin: origin))
    for value in ["https://localhost:9999/#pluginWorkbench=compare&workspace=fixture",
                  "https://localhost:9999/plugin-workbench/" + String(repeating: "a", count: 64),
                  "https://localhost:9999/?external=1", "https://localhost:9998/", "blob:https://localhost:9999/owned"] {
        precondition(!DesktopPolicy.biometric(URL(string: value)!, origin: origin), value)
    }
    print("PASS desktop origin, blob, external-scheme policy")
}

let arguments = CommandLine.arguments
if arguments.contains("--policy-test") { policyTests(); exit(0) }
if arguments.contains("--prepare-update") {
    guard let identifier = Bundle.main.bundleIdentifier else { exit(2) }
    func existingDesktops() -> [NSRunningApplication] {
        NSRunningApplication.runningApplications(withBundleIdentifier: identifier)
            .filter { $0.processIdentifier != getpid() && !$0.isTerminated }
    }
    let others = existingDesktops()
    if !others.isEmpty {
        fputs("Waiting for the previous Aide desktop to quit. Check Aide for a save prompt.\n", stderr)
    }
    for app in others {
        _ = app.activate(options: [])
        _ = app.terminate()
    }
    let deadline = Date().addingTimeInterval(90)
    while !existingDesktops().isEmpty && Date() < deadline {
        RunLoop.current.run(until: Date().addingTimeInterval(0.1))
    }
    if !existingDesktops().isEmpty {
        fputs("Previous Aide desktop is still running; the new desktop was not activated.\n", stderr)
        exit(1)
    }
    exit(0)
}

func argument(_ name: String) -> String? {
    guard let index = arguments.firstIndex(of: name), index + 1 < arguments.count else { return nil }
    return arguments[index + 1]
}
let boundRoot = Bundle.main.object(forInfoDictionaryKey: "AideProjectRoot") as? String
let rootPath = argument("--root") ?? boundRoot
if let rootPath = rootPath, let boundRoot = boundRoot,
   URL(fileURLWithPath: rootPath).resolvingSymlinksInPath() != URL(fileURLWithPath: boundRoot).resolvingSymlinksInPath() {
    fputs("This Aide.app belongs to another installation; rebuild desktop.command in the intended directory.\n", stderr); exit(2)
}
guard let rootPath = rootPath, rootPath.hasPrefix("/") else {
    fputs("Aide installation directory is missing; rebuild with desktop.command.\n", stderr); exit(2)
}
let output = argument("--smoke-output").map { URL(fileURLWithPath: $0) }
let application = NSApplication.shared
let delegate = DesktopApp(root: URL(fileURLWithPath: rootPath), smokeOutput: output)
application.delegate = delegate
application.run()
