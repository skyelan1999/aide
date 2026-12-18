#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <winsock2.h>
#include <windows.h>
#include <objidl.h>
#include <algorithm>
#include <chrono>
#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <iterator>
#include <regex>
#include <stdexcept>
#include <string>
#include <vector>

#include "../native/windows-launcher/third_party/json.hpp"

namespace fs = std::filesystem;
using json = nlohmann::json;
std::wstring wide(const std::string& value);
std::string utf8(const std::wstring& value);
std::string read(const fs::path& path, size_t limit);
void write(const fs::path& path, const std::string& value);

#define AIDE_COMPUTER_BRIDGE_TEST
#include "../native/windows-launcher/desktop_capture.hpp"

namespace {
constexpr wchar_t kFixtureTitle[] = L"Aide capture native smoke fixture";
constexpr wchar_t kAlternateTitle[] = L"Aide capture alternate fixture";
constexpr UINT kFocusAlternate = WM_APP + 55;
HWND alternateWindow = nullptr;

void require(bool condition, const char* message) {
    if (!condition) throw std::runtime_error(message);
}

bool inputDesktopAvailable() {
    HDESK desktop = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS);
    if (!desktop) return false;
    wchar_t name[128]{};
    DWORD needed = 0;
    const bool accessible = GetUserObjectInformationW(desktop, UOI_NAME, name, sizeof(name), &needed) != FALSE;
    CloseDesktop(desktop);
    return accessible && _wcsicmp(name, L"Default") == 0;
}

LRESULT CALLBACK fixtureWindowProc(HWND window, UINT message, WPARAM w, LPARAM l) {
    if (message == kFocusAlternate && alternateWindow) {
        ShowWindow(alternateWindow, SW_SHOW);
        SetForegroundWindow(alternateWindow);
        return 0;
    }
    if (message == WM_PAINT) {
        PAINTSTRUCT paint{};
        HDC dc = BeginPaint(window, &paint);
        RECT bounds{};
        GetClientRect(window, &bounds);
        HBRUSH brush = CreateSolidBrush(RGB(32, 104, 216));
        FillRect(dc, &bounds, brush);
        DeleteObject(brush);
        SetBkMode(dc, TRANSPARENT);
        SetTextColor(dc, RGB(255, 255, 255));
        DrawTextW(dc, L"Synthetic capture target", -1, &bounds, DT_CENTER | DT_VCENTER | DT_SINGLELINE);
        EndPaint(window, &paint);
        return 0;
    }
    if (message == WM_CLOSE) {
        DestroyWindow(window);
        return 0;
    }
    if (message == WM_DESTROY) {
        if (window != alternateWindow && alternateWindow && IsWindow(alternateWindow)) {
            DestroyWindow(alternateWindow);
            alternateWindow = nullptr;
        }
        if (window != alternateWindow) PostQuitMessage(0);
        return 0;
    }
    return DefWindowProcW(window, message, w, l);
}

int fixture() {
    WNDCLASSW klass{};
    klass.lpfnWndProc = fixtureWindowProc;
    klass.hInstance = GetModuleHandleW(nullptr);
    klass.lpszClassName = L"AideDesktopCaptureFixtureClass";
    if (!RegisterClassW(&klass)) return 2;

    HWND primary = CreateWindowExW(0, klass.lpszClassName, kFixtureTitle, WS_OVERLAPPEDWINDOW,
                                   100, 100, 520, 360, nullptr, nullptr, klass.hInstance, nullptr);
    if (!primary) return 3;
    alternateWindow = CreateWindowExW(0, klass.lpszClassName, kAlternateTitle, WS_OVERLAPPEDWINDOW,
                                      180, 140, 480, 320, nullptr, nullptr, klass.hInstance, nullptr);
    if (!alternateWindow) {
        DestroyWindow(primary);
        return 4;
    }
    ShowWindow(primary, SW_SHOW);
    UpdateWindow(primary);
    SetForegroundWindow(primary);
    MSG message{};
    while (GetMessageW(&message, nullptr, 0, 0) > 0) {
        TranslateMessage(&message);
        DispatchMessageW(&message);
    }
    return 0;
}

struct WindowSearch {
    DWORD pid;
    std::wstring title;
    HWND window = nullptr;
};

BOOL CALLBACK findFixtureWindow(HWND window, LPARAM parameter) {
    auto& search = *reinterpret_cast<WindowSearch*>(parameter);
    DWORD pid = 0;
    GetWindowThreadProcessId(window, &pid);
    if (pid != search.pid || !IsWindowVisible(window)) return TRUE;
    wchar_t title[128]{};
    const int length = GetWindowTextW(window, title, 128);
    if (length > 0 && search.title == title) {
        search.window = window;
        return FALSE;
    }
    return TRUE;
}

struct ChildProcess {
    PROCESS_INFORMATION process{};
    HWND primary = nullptr;
    ~ChildProcess() {
        if (primary && IsWindow(primary)) PostMessageW(primary, WM_CLOSE, 0, 0);
        if (process.hProcess) {
            if (WaitForSingleObject(process.hProcess, 2000) == WAIT_TIMEOUT) {
                TerminateProcess(process.hProcess, 1);
                WaitForSingleObject(process.hProcess, 1000);
            }
            CloseHandle(process.hProcess);
        }
        if (process.hThread) CloseHandle(process.hThread);
    }
};

struct RestoreForeground {
    HWND original = GetForegroundWindow();
    ~RestoreForeground() {
        if (original && IsWindow(original) && IsWindowVisible(original)) SetForegroundWindow(original);
    }
};

uint32_t readBigEndian32(const BYTE* value) {
    return (uint32_t(value[0]) << 24) | (uint32_t(value[1]) << 16) |
           (uint32_t(value[2]) << 8) | uint32_t(value[3]);
}

std::vector<BYTE> decodeBase64(const std::string& value) {
    DWORD length = 0;
    require(CryptStringToBinaryA(value.c_str(), 0, CRYPT_STRING_BASE64, nullptr, &length, nullptr, nullptr) != FALSE,
            "capture PNG is not valid base64");
    std::vector<BYTE> bytes(length);
    require(CryptStringToBinaryA(value.c_str(), 0, CRYPT_STRING_BASE64, bytes.data(), &length, nullptr, nullptr) != FALSE,
            "capture PNG could not be decoded");
    bytes.resize(length);
    return bytes;
}

Gdiplus::Color sampleCapture(const std::vector<BYTE>& png, int width, int height) {
    Gdiplus::GdiplusStartupInput input;
    ULONG_PTR token = 0;
    require(Gdiplus::GdiplusStartup(&token, &input, nullptr) == Gdiplus::Ok,
            "GDI+ could not initialize the captured PNG verifier");
    struct Shutdown {
        ULONG_PTR token;
        ~Shutdown() { Gdiplus::GdiplusShutdown(token); }
    } shutdown{token};

    HGLOBAL memory = GlobalAlloc(GMEM_MOVEABLE, png.size());
    require(memory != nullptr, "cannot allocate the captured PNG verifier stream");
    void* bytes = GlobalLock(memory);
    if (!bytes) {
        GlobalFree(memory);
        throw std::runtime_error("cannot lock the captured PNG verifier stream");
    }
    std::memcpy(bytes, png.data(), png.size());
    GlobalUnlock(memory);
    IStream* stream = nullptr;
    const HRESULT created = CreateStreamOnHGlobal(memory, TRUE, &stream);
    if (FAILED(created)) {
        GlobalFree(memory);
        throw std::runtime_error("cannot open the captured PNG verifier stream");
    }
    struct StreamOwner {
        IStream* value;
        ~StreamOwner() { value->Release(); }
    } streamOwner{stream};

    Gdiplus::Bitmap image(stream, FALSE);
    require(image.GetLastStatus() == Gdiplus::Ok, "captured PNG could not be decoded by GDI+");
    Gdiplus::Color pixel;
    require(image.GetPixel(width / 2, height / 2, &pixel) == Gdiplus::Ok,
            "captured PNG did not contain a readable fixture pixel");
    return pixel;
}

void run(const fs::path& output) {
    if (!inputDesktopAvailable()) {
        require(output.empty(), "interactive Windows desktop unavailable; no capture evidence was produced");
        std::cout << "NOT_RUN: interactive Windows desktop unavailable; no window was opened" << std::endl;
        return;
    }

    RestoreForeground restore;
    std::wstring executable(32768, L'\0');
    const DWORD length = GetModuleFileNameW(nullptr, executable.data(), DWORD(executable.size()));
    require(length > 0, "cannot locate the isolated capture test executable");
    executable.resize(length);

    ChildProcess child;
    STARTUPINFOW startup{};
    startup.cb = sizeof(startup);
    std::wstring command = L"\"" + executable + L"\" --capture-fixture";
    require(CreateProcessW(executable.c_str(), command.data(), nullptr, nullptr, FALSE, CREATE_NO_WINDOW,
                           nullptr, nullptr, &startup, &child.process) != FALSE,
            "cannot start the isolated capture fixture");

    for (int attempt = 0; attempt < 100 && !child.primary; ++attempt) {
        WindowSearch search{child.process.dwProcessId, kFixtureTitle};
        EnumWindows(findFixtureWindow, reinterpret_cast<LPARAM>(&search));
        child.primary = search.window;
        if (!child.primary) Sleep(50);
    }
    require(child.primary != nullptr, "isolated capture fixture window did not appear");
    SetForegroundWindow(child.primary);
    for (int attempt = 0; attempt < 40 && GetForegroundWindow() != child.primary; ++attempt) Sleep(50);
    require(GetForegroundWindow() == child.primary, "Windows did not activate the isolated capture fixture");

    const auto captureStarted = std::chrono::steady_clock::now();
    const json payload = aide_desktop::DesktopCapture::capture(child.primary, child.process.dwProcessId);
    const auto captureMilliseconds = std::chrono::duration_cast<std::chrono::milliseconds>(
        std::chrono::steady_clock::now() - captureStarted).count();
    require(captureMilliseconds <= 10000, "native Windows capture exceeded the 10000 ms delivery budget");
    const std::string image = payload.value("imageBase64", std::string{});
    require(image.rfind("iVBORw0KGgo", 0) == 0, "native capture did not return a PNG image");
    const auto png = decodeBase64(image);
    require(png.size() >= 24 && std::memcmp(png.data(), "\x89PNG\r\n\x1a\n", 8) == 0,
            "native capture PNG signature or header is invalid");
    const int width = payload.value("pixelWidth", 0);
    const int height = payload.value("pixelHeight", 0);
    require(width > 0 && height > 0 && width <= 8192 && height <= 8192 && int64_t(width) * height <= 16000000,
            "native capture dimensions exceeded the declared bounds");
    require(readBigEndian32(png.data() + 16) == uint32_t(width) &&
            readBigEndian32(png.data() + 20) == uint32_t(height),
            "PNG IHDR dimensions do not match the capture metadata");
    const auto center = sampleCapture(png, width, height);
    require(std::abs(int(center.GetR()) - 32) <= 12 && std::abs(int(center.GetG()) - 104) <= 12 &&
            std::abs(int(center.GetB()) - 216) <= 12,
            "captured PNG did not contain the isolated fixture's blue client area");
    const auto slash = executable.find_last_of(L"\\/");
    const auto expectedApp = utf8(executable.substr(slash == executable.npos ? 0 : slash + 1));
    require(payload.value("app", std::string{}) == expectedApp, "capture app identity did not match the foreground process");
    require(payload.value("windowTitle", std::string{}) == utf8(kFixtureTitle),
            "capture window context did not match the foreground fixture");
    require(std::regex_match(payload.value("capturedAt", std::string{}),
                             std::regex("[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z")),
            "capture timestamp was missing or malformed");
    require(aide_desktop::DesktopCapture::sameForeground(child.primary, child.process.dwProcessId),
            "foreground fixture identity changed during native capture");
    std::cout << "PASS Windows native foreground capture PNG/header/dimensions/app/window/time metadata and fixture pixels; bytes="
              << png.size() << " size=" << width << "x" << height << " elapsed=" << captureMilliseconds << "ms" << std::endl;

    PostMessageW(child.primary, kFocusAlternate, 0, 0);
    HWND alternate = nullptr;
    for (int attempt = 0; attempt < 40 && !alternate; ++attempt) {
        WindowSearch search{child.process.dwProcessId, kAlternateTitle};
        EnumWindows(findFixtureWindow, reinterpret_cast<LPARAM>(&search));
        alternate = search.window;
        if (GetForegroundWindow() != alternate) Sleep(50);
        else break;
    }
    require(alternate && GetForegroundWindow() == alternate, "could not change foreground to the alternate fixture");
    bool staleRejected = false;
    try {
        aide_desktop::DesktopCapture::capture(child.primary, child.process.dwProcessId);
    } catch (const std::exception&) {
        staleRejected = true;
    }
    require(staleRejected, "native capture accepted a stale foreground HWND");
    std::cout << "PASS changed foreground HWND rejects stale capture before reading pixels" << std::endl;
    // Only the isolated synthetic foreground fixture is captured. CI can retain
    // this exact payload for the real WebView2 draft integration check.
    if (!output.empty()) write(output, payload.dump());
}
} // namespace

std::wstring wide(const std::string& value) {
    if (value.empty()) return {};
    const int count = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, value.data(), int(value.size()), nullptr, 0);
    if (!count) throw std::runtime_error("invalid UTF-8 input");
    std::wstring result(size_t(count), L'\0');
    MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, value.data(), int(value.size()), result.data(), count);
    return result;
}

std::string utf8(const std::wstring& value) {
    if (value.empty()) return {};
    const int count = WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, value.data(), int(value.size()), nullptr, 0, nullptr, nullptr);
    if (!count) throw std::runtime_error("invalid Unicode input");
    std::string result(size_t(count), '\0');
    WideCharToMultiByte(CP_UTF8, WC_ERR_INVALID_CHARS, value.data(), int(value.size()), result.data(), count, nullptr, nullptr);
    return result;
}

std::string read(const fs::path& path, size_t limit) {
    std::ifstream input(path, std::ios::binary);
    if (!input) throw std::runtime_error("cannot read test settings");
    std::string value((std::istreambuf_iterator<char>(input)), std::istreambuf_iterator<char>());
    if (value.size() > limit) throw std::runtime_error("test settings exceeded the size limit");
    return value;
}

void write(const fs::path& path, const std::string& value) {
    fs::create_directories(path.parent_path());
    std::ofstream output(path, std::ios::binary | std::ios::trunc);
    if (!output || !output.write(value.data(), std::streamsize(value.size())))
        throw std::runtime_error("cannot write isolated test settings");
}

int wmain(int argc, wchar_t** argv) {
    if (argc > 1 && std::wstring(argv[1]) == L"--capture-fixture") return fixture();
    try {
        if (argc != 1 && (argc != 3 || std::wstring(argv[1]) != L"--capture-output"))
            throw std::runtime_error("Expected --capture-output <path> or no arguments");
        run(argc == 3 ? fs::path(argv[2]) : fs::path{});
        return 0;
    } catch (const std::exception& error) {
        std::cerr << "FAIL Windows native capture smoke: " << error.what() << std::endl;
        return 1;
    }
}
