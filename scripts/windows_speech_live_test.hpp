// Opt-in desktop acceptance. This file is included only by the synthetic UI host.
static fs::path speechControl;
static json speechExpected;
static int speechPhase = 0;
static DWORD speechLastPoll = 0;
static constexpr wchar_t speechDenied[] = L"01234567-89ab-4def-8123-456789abcdef";
static constexpr wchar_t speechAllowed[] = L"11234567-89ab-4def-8123-456789abcdef";

static void speechLiveInit(const fs::path& config) {
    auto value = parseJson(read(config, 8192));
    speechExpected = value.at("expected");
    if (!speechExpected.is_array() || speechExpected.empty() || speechExpected.size() > 20)
        throw std::runtime_error("Expected one to twenty speech terms");
    for (const auto& term : speechExpected)
        if (!term.is_string() || term.get<std::string>().empty() || term.get<std::string>().size() > 128)
            throw std::runtime_error("Invalid speech term");
    speechControl = config.parent_path();
    results["speechLive"] = true;
    results["progressiveTextObserved"] = false;
}

static bool speechConsentDialog(WPARAM choice) {
    HWND dialog = nullptr;
    EnumThreadWindows(GetCurrentThreadId(), [](HWND hwnd, LPARAM data) -> BOOL {
        wchar_t title[128]{}, cls[64]{};
        GetWindowTextW(hwnd, title, 128); GetClassNameW(hwnd, cls, 64);
        if (std::wstring(title) == L"Aide 本机语音" && std::wstring(cls) == L"#32770" &&
            GetWindow(hwnd, GW_OWNER) == testApp->window) {
            *reinterpret_cast<HWND*>(data) = hwnd; return FALSE;
        }
        return TRUE;
    }, reinterpret_cast<LPARAM>(&dialog));
    if (!dialog) return false;
    if (!PostMessageW(dialog, WM_COMMAND, choice, 0)) throw std::runtime_error("Cannot answer test consent dialog");
    return true;
}

static void speechRequest(const wchar_t* action, const wchar_t* session, const std::wstring& onSuccess) {
    auto options = wide(json{{"action", utf8(action)}, {"session", utf8(session)}}.dump());
    auto script = L"window.__aideSpeechLive=null; AideNativeSpeech(" + options +
        L").then(v=>{window.__aideSpeechLive=" + onSuccess +
        L";},()=>{window.__aideSpeechLive={ok:false};}); true";
    if (FAILED(testApp->active()->web->ExecuteScript(script.c_str(), nullptr)))
        throw std::runtime_error("Cannot send speech test request");
}

static VOID CALLBACK speechLiveTick(HWND, UINT, UINT_PTR, DWORD) {
    try {
        if (finished || !testApp || !testApp->window) return;
        if (GetTickCount() - began > 90000) { finish(false, "Speech acceptance timed out"); return; }
        if (speechPhase == 0) {
            pollScript(L"({ready:window.fixtureReady===true})", [](const json& v) {
                if (!v.is_object() || !v.value("ready", false)) return;
                speechPhase = 1;
                testApp->active()->web->ExecuteScript(L"document.getElementById('open').click()", nullptr);
            });
        } else if (speechPhase == 1 && testApp->tabs.size() == 2) {
            pollScript(L"({ready:window.fixturePluginReady===true,bridge:typeof AideNativeSpeech==='function'})", [](const json& v) {
                if (!v.is_object() || !v.value("ready", false) || !v.value("bridge", false)) return;
                results["workbenchBridge"] = true; speechPhase = 2;
                speechRequest(L"start", speechDenied, L"{ok:true,state:v.state}");
            });
        } else if (speechPhase == 2) {
            if (speechConsentDialog(IDNO)) speechPhase = 3;
        } else if (speechPhase == 3) {
            pollScript(L"window.__aideSpeechLive", [](const json& v) {
                if (!v.is_object()) return;
                if (v.value("ok", true)) throw std::runtime_error("Denied speech start was accepted");
                results["denialRejected"] = true; speechPhase = 4;
                speechRequest(L"start", speechAllowed, L"{ok:true,state:v.state}");
            });
        } else if (speechPhase == 4) {
            if (speechConsentDialog(IDYES)) speechPhase = 5;
        } else if (speechPhase == 5) {
            pollScript(L"window.__aideSpeechLive", [](const json& v) {
                if (!v.is_object()) return;
                if (!v.value("ok", false)) throw std::runtime_error("Speech start was rejected");
                speechPhase = 6;
                speechRequest(L"status", speechAllowed, L"{ok:true,state:v.state,chars:(v.text||'').length}");
            });
        } else if (speechPhase == 6 || speechPhase == 7) {
            if (speechPhase == 7 && fs::exists(speechControl / L"stop")) {
                speechPhase = 8;
                auto terms = wide(speechExpected.dump(-1, ' ', true));
                speechRequest(L"stop", speechAllowed,
                    L"(()=>{const t=v.text||'',terms=" + terms +
                    L";return {ok:true,chars:t.length,matches:terms.filter(x=>t.includes(x)).length};})()");
                return;
            }
            pollScript(L"window.__aideSpeechLive", [](const json& v) {
                if (!v.is_object()) return;
                if (!v.value("ok", false)) throw std::runtime_error("Speech status failed");
                if (v.value("state", "") != "recording") {
                    if (speechPhase == 7) throw std::runtime_error("Speech stopped unexpectedly");
                    speechRequest(L"status", speechAllowed, L"{ok:true,state:v.state,chars:(v.text||'').length}");
                    return;
                }
                if (speechPhase == 6) {
                    results["recordingStarted"] = true;
                    write(speechControl / L"ready", "recording"); speechPhase = 7; speechLastPoll = GetTickCount();
                }
                if (v.value("chars", 0) > 0) results["progressiveTextObserved"] = true;
                if (GetTickCount() - speechLastPoll > 750) {
                    speechLastPoll = GetTickCount();
                    speechRequest(L"status", speechAllowed, L"{ok:true,state:v.state,chars:(v.text||'').length}");
                }
            });
        } else if (speechPhase == 8) {
            pollScript(L"window.__aideSpeechLive", [](const json& v) {
                if (!v.is_object()) return;
                if (!v.value("ok", false)) throw std::runtime_error("Speech stop failed");
                results["transcriptChars"] = v.value("chars", 0);
                results["matchedTerms"] = v.value("matches", 0);
                speechPhase = 9;
                speechRequest(L"status", speechAllowed, L"{ok:true}");
            });
        } else if (speechPhase == 9) {
            pollScript(L"window.__aideSpeechLive", [](const json& v) {
                if (!v.is_object()) return;
                if (v.value("ok", true)) throw std::runtime_error("Stopped speech session was not revoked");
                results["sessionRevoked"] = true;
                const bool matched = results.value("matchedTerms", 0) == speechExpected.size() &&
                    results.value("progressiveTextObserved", false);
                results["transcriptionPassed"] = matched;
                finish(matched, matched ? "" : "Expected progressive speech was not recognized from the default microphone");
            });
        }
    } catch (const std::exception& e) { finish(false, e.what()); }
}
