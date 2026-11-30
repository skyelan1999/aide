#pragma once
#include <array>
#include <cstdio>
#include <string_view>
#include <dwmapi.h>
#include "computer_bridge.hpp"
#include "modifier_gesture.hpp"

namespace aide_desktop {
class DesktopCapture {
    inline static DesktopCapture* instance = nullptr;
    HHOOK keyboardHook = nullptr, mouseHook = nullptr;
    HWND destination = nullptr;
    fs::path settings;
    // Only live down/up state in memory (to detect chords); never log key values.
    std::array<bool, 256> held{};
    DoubleModifierGesture gesture;
    bool enabled = false;
    std::string modifier = "shift";
    unsigned revision = 0, modifierEvents = 0, triggerCount = 0;

    static LRESULT CALLBACK keyboardEvent(int code, WPARAM message, LPARAM value) {
        if (code == HC_ACTION && instance) {
            const auto& event = *reinterpret_cast<const KBDLLHOOKSTRUCT*>(value);
            instance->keyboard(event, message == WM_KEYDOWN || message == WM_SYSKEYDOWN);
        }
        return CallNextHookEx(nullptr, code, message, value);
    }
    static LRESULT CALLBACK mouseEvent(int code, WPARAM message, LPARAM value) {
        if (code == HC_ACTION && instance && message != WM_MOUSEMOVE) instance->gesture.cancel();
        return CallNextHookEx(nullptr, code, message, value);
    }
    static bool identifiable(HWND target, DWORD pid) {
        if (!target || !pid || pid == GetCurrentProcessId() || !IsWindowVisible(target) ||
            IsIconic(target) || target == GetShellWindow() || target == GetDesktopWindow()) return false;
        wchar_t name[80]{};
        if (GetClassNameW(target, name, 80) && std::wstring_view(name).rfind(L"AideDesktop_", 0) == 0) return false;
        DWORD cloaked = 0, affinity = WDA_NONE;
        if (SUCCEEDED(DwmGetWindowAttribute(target, DWMWA_CLOAKED, &cloaked, sizeof(cloaked))) && cloaked)
            return false;
        return !GetWindowDisplayAffinity(target, &affinity) || affinity == WDA_NONE;
    }
    void keyboard(const KBDLLHOOKSTRUCT& event, bool down) {
        const auto v = unsigned(event.vkCode);
        if (v >= held.size() || (event.flags & LLKHF_INJECTED)) { gesture.cancel(); return; }
        held[v] = down;
        const bool target = modifier == "control" ? (v == VK_LCONTROL || v == VK_RCONTROL || v == VK_CONTROL)
                                                   : (v == VK_LSHIFT || v == VK_RSHIFT || v == VK_SHIFT);
        if (!target) { gesture.cancel(); return; }
        ++modifierEvents;
        bool otherHeld = false;
        for (unsigned candidate = VK_BACK; candidate < held.size(); ++candidate)
            if (candidate != v && held[candidate]) { otherHeld = true; break; }
        const auto foreground = GetForegroundWindow();
        DWORD pid = 0;
        if (foreground) GetWindowThreadProcessId(foreground, &pid);
        const auto id = pid && pid != GetCurrentProcessId() ? reinterpret_cast<std::uintptr_t>(foreground) : 0;
        if (gesture.key(v, true, down, otherHeld, id, GetTickCount64())) {
            ++triggerCount;
            PostMessageW(destination, triggerMessage, WPARAM(pid), reinterpret_cast<LPARAM>(foreground));
        }
    }
    void startHooks() {
        stop();
        if (!enabled) return;
        // Don't treat GetAsyncKeyState's generic modifier aliases as additional keys.
        for (unsigned v = VK_BACK; v < held.size(); ++v)
            if (v != VK_SHIFT && v != VK_CONTROL && v != VK_MENU)
                held[v] = (GetAsyncKeyState(int(v)) & 0x8000) != 0;
        instance = this;
        keyboardHook = SetWindowsHookExW(WH_KEYBOARD_LL, keyboardEvent, GetModuleHandleW(nullptr), 0);
        mouseHook = SetWindowsHookExW(WH_MOUSE_LL, mouseEvent, GetModuleHandleW(nullptr), 0);
        if (!keyboardHook || !mouseHook) { stop(); lastResult = "Windows could not register the global capture gesture."; }
    }
    static std::string timestamp() {
        SYSTEMTIME now{}; GetSystemTime(&now);
        char stamp[32]{};
        std::snprintf(stamp, sizeof(stamp), "%04u-%02u-%02uT%02u:%02u:%02uZ",
                      unsigned(now.wYear), unsigned(now.wMonth), unsigned(now.wDay),
                      unsigned(now.wHour), unsigned(now.wMinute), unsigned(now.wSecond));
        return stamp;
    }

public:
    static constexpr UINT triggerMessage = WM_APP + 4;
    std::string lastResult;
    ~DesktopCapture() { stop(); }
    bool isEnabled() const { return enabled; }
    unsigned configurationRevision() const { return revision; }
    void open(HWND window, const fs::path& profile) {
        destination = window;
        settings = profile / L"desktop-capture.json";
        try {
            auto saved = json::parse(read(settings, 4096), nullptr, false);
            if (saved.is_object() && saved.value("version", 0) == 1) {
                auto mode = saved.value("modifier", std::string{});
                if (mode == "control" || mode == "shift") {
                    enabled = saved.value("enabled", false);
                    modifier = mode;
                }
            }
        } catch (...) {} // Missing/malformed settings leave capture disabled.
        startHooks();
    }
    void stop() {
        if (keyboardHook) UnhookWindowsHookEx(keyboardHook);
        if (mouseHook) UnhookWindowsHookEx(mouseHook);
        keyboardHook = mouseHook = nullptr;
        if (instance == this) instance = nullptr;
        held.fill(false); gesture.cancel();
    }
    json status() const {
        return {{"platform", "windows"}, {"supported", true}, {"enabled", enabled},
                {"modifier", modifier}, {"accessibility", true}, {"screenRecording", true},
                {"listening", keyboardHook && mouseHook}, {"lastResult", lastResult},
                {"modifierEvents", modifierEvents}, {"triggerCount", triggerCount}};
    }
    json request(const json& options) {
        if (!options.contains("action") || !options["action"].is_string())
            return {{"error", "Capture action rejected"}};
        const auto action = options["action"].get<std::string>();
        if ((action == "status" || action == "permissions") && options.size() == 1) return status();
        if (action != "configure" || options.size() != 3 || !options.contains("enabled") ||
            !options["enabled"].is_boolean() || !options.contains("modifier") || !options["modifier"].is_string())
            return {{"error", "Capture action rejected"}};
        const auto value = options["modifier"].get<std::string>();
        const auto nextEnabled = options["enabled"].get<bool>();
        if (value != "shift" && value != "control") return {{"error", "Capture modifier rejected"}};
        try {
            write(settings, json{{"version", 1}, {"enabled", nextEnabled}, {"modifier", value}}.dump());
        } catch (...) { return {{"error", "Windows could not save capture settings."}}; }
        ++revision; enabled = nextEnabled; modifier = value; lastResult.clear();
        startHooks();
        return status();
    }
    static bool sameForeground(HWND window, DWORD pid) {
        DWORD actual = 0;
        return window == GetForegroundWindow() && GetWindowThreadProcessId(window, &actual) &&
               actual == pid && identifiable(window, pid);
    }
    static json capture(HWND window, DWORD pid) {
        if (!sameForeground(window, pid)) throw std::runtime_error("Foreground window changed or cannot be captured.");
        const auto target = ComputerBridge::frontmost();
        if (target.window != window || target.pid != pid || !sameForeground(window, pid))
            throw std::runtime_error("Foreground window changed; screenshot cancelled.");
        // Keep encoder lifetime independent from whether the computer-control service is enabled.
        struct Encoder {
            ULONG_PTR token = 0;
            Encoder() {
                Gdiplus::GdiplusStartupInput input;
                if (Gdiplus::GdiplusStartup(&token, &input, nullptr) != Gdiplus::Ok)
                    throw std::runtime_error("Windows screenshot encoder is unavailable.");
            }
            ~Encoder() { Gdiplus::GdiplusShutdown(token); }
        } encoder;
        const auto time = timestamp();
        int width = 0, height = 0;
        auto bytes = ComputerBridge::screenshot(target, &width, &height, 16000000, 8192, 16*1024*1024);
        if (!sameForeground(window, pid)) throw std::runtime_error("Foreground window changed; screenshot cancelled.");
        auto title = target.title.substr(0, 500);
        if (!title.empty() && title.back() >= 0xd800 && title.back() <= 0xdbff) title.pop_back();
        return {{"imageBase64", ComputerBridge::base64(bytes)}, {"app", utf8(target.process)},
                {"bundleId", ""}, {"windowTitle", utf8(title)}, {"capturedAt", time},
                {"pixelWidth", width}, {"pixelHeight", height}};
    }
};
}
