# User guide

> Operating guidance updated against main source `be525318` on 28 November 2026. Screenshots retain their original capture dates and [evidence scope](../ui-evidence.md); see the [step-by-step demo](../demo-guide.md). Source behavior, browser observation and release acceptance are separate states.

## Commercial plugin licensing

Open **Plugins → License Center** to check local activation. The repository includes the client for macOS, Windows and Linux on x64 and ARM64. Desktop builds and launcher packages already contain the matching client. First launch needs no separate licensing download or installer. The service uses macOS Keychain, Windows Credential Manager or the Linux desktop Secret Service. A plugin may still need its encrypted core when installed or upgraded. The former public component repository is private. If the core is missing locally, request an offline update package from the issuer. Compatible updates retain a valid local license.

## Current operation and screenshot reference

![Actual workbench with demonstration files](../images/current-20261017/01-workbench.jpg)

Messages now contains Chats, Contacts, Transfers and Reminders. Communication settings are in the main Settings → Messages page. They reuse the account name and cannot be enabled without it. Contact, group, call and file invitations require separate recipient consent; the six-character lookup code is not a globally unique cryptographic identity.

Settings → AI Management Permissions has four independent management-only flags: assistant/aide × plugins/references. All default off. Normal plugin calls and reference-file access retain existing permissions. Management proposals require human confirmation even when assistant task review is enabled.

Automatic system documents follow the Workspace configuration binding. Formal file proposals can target `source=system-docs` or a named reference; enabled, visible and writable checks still apply. Four-stage generation uses the binding when configured and retains its old cache fallback when unconfigured; this does not make `/context` writable.

After identity verification, the page-owned assistant coordinates assigned tasks, reminders and authorized messages automatically. Switching work sessions retains follow-up; microphone capture starts only by explicit user action, hidden pages stop listening, and locking or closing the page stops coordination. It is not an OS background daemon.

Voice reply, voice and speed settings live in Settings → Voice Assistant. Qwen/Bailian has region, compatible-model, voice-catalog and key settings. Failed Qwen synthesis keeps text unless browser fallback is explicitly enabled; the Auto engine has a separate fallback policy. Catalog fallback is not proof of live model availability. Actual audio and interruption were not tested in this documentation run.

![Actual Qwen configuration; no key or live synthesis](../images/current-20261017/07-qwen-tts.jpg)

Actual cumulative session usage is separate from each request's context window. Parallel lanes do not share a single window. Missing upstream usage remains unknown; estimates are explicitly labeled. See [feature scope](features.md) and [architecture](architecture.md) for implementation boundaries.

[简体中文](../user-guide.md) · **English**

This guide describes the public source workline. Published images may differ; verify the running build and its release receipt. Historical screenshots and task records retain their original acceptance scope. See [Installation](installation.md) for setup.

## 1. Find your way around

- **Left:** new conversation, workspace, recent conversations, context usage, and model settings.
- **Center:** conversation, workflow steps, proposals, and task input.
- **Top:** global conversation search, trajectory, and file/plugin panel switches.
- **Right:** project files or plugins. On narrow screens, open the navigation drawer.
- **Bottom:** the command panel for manually running commands and inspecting output.

### Local transcription in a plugin workbench

Open an enabled plugin that declares both `microphone` and `onDeviceSpeech`. Once the plugin prepares a request, click the host's Start local recording button. System microphone and speech-recognition permission prompts appear only after that click. Stop with the host button; review the transcript before the plugin saves or submits it. The plugin iframe never receives raw microphone audio.

The Mac desktop host needs installed Chinese on-device speech resources. A browser must support forced local recognition and have the Chinese language pack available; otherwise the request fails without a cloud fallback. Hiding the page, closing the workbench or locking Aide stops recording. Each session lasts at most 15 minutes. See the [plugin protocol](plugin-protocol.md) for the event contract.

## 2. Choose a language and appearance

Open the aide logo → **Settings → Language**. Click **中文** or **English**. Before an explicit choice, an English browser locale uses English and other locales use Simplified Chinese. An invalid saved preference falls back to browser default. Preferences persist in this browser and synchronize across tabs on the same origin. They are not saved on the server.

Language switching updates product-owned text and starter prompts. It does **not** translate conversations, filenames, file contents, custom names, model responses, terminal output, plugin descriptions, or unknown provider/server diagnostics. Existing draft text remains unchanged. To request an English model answer, write your request in English or explicitly ask the model to answer in English.

English mode covers product-owned labels, settings, source/viewer errors, knowledge-map exploration/history and the phone capture page. It does not translate user text or installed plugins. See [Localization](localization.md) for validation scope.

The login screen and standalone file view also provide a language selector. UI language does not convert currencies. Official OpenAI Supporter snapshots remain USD and DeepSeek snapshots remain CNY; totals are shown separately without exchange-rate conversion.

Under **General → Appearance**, select a palette independently of Light, Dark or System mode. System appearance and browser-default language are independent settings. **System → About** shows the running version, repository, license and major bundled components.

### Settings overview

Select a category, then a tab. You can also search by setting or control name, press Down to choose a result and Enter to open it. When a tab has focus, the Left and Right arrows switch tabs. Home and End select the first and last tabs. On narrow screens, both navigation rows scroll horizontally.

Settings include Usage stats (§8), Appearance, Language, Model parameters (custom profiles, §3), Archives (session export), System logs (filter by inferred level and optional local start/end date-time, then download the same filtered results as redacted JSONL; up to 5,000 recent entries), Permissions, Account, Persona, Voice assistant, AI management permissions, Messages, Accessibility, Configuration backup, and About. The default reasoning effort is saved in **Model settings**; available options depend on the selected model. GPT-6.1 Sol and Astra also expose xhigh and max. The strategy popup near the task input can override it per conversation.

**Aide persona refinement:** The regular-chat persona and its enabled state survive upgrades. Chat activity and context compaction no longer rewrite this persona. **Refine now** sends only the current prompt to the configured model, not chat history or analytics. It keeps the original and only appends useful, non-repeating working habits within a 4,000-character cap. Empty, malformed, or oversized suggestions leave the prompt unchanged. You can still edit it or reset to the default.

**Assistant persona:** Under **Settings → Assistant and voice → Voice assistant → Assistant personality system**. Its independent default emphasizes listening, coordination, and voice delivery. Refine now sends the current prompt and character budget to the configured workspace model and does not read chats, voice history, or audio samples. Existing settings are preserved. The separate voice profiling feature remains explicitly opt-in.

- **Permissions**: three sandbox modes — read-only (read-only commands such as `ls`/`cat`/`git status` only), workspace-write (default; writes still go through proposal approval and dangerous commands are blocked), and danger-full-access (not recommended for daily use). Tool rounds default to 60, range 5–200; when the limit is reached, already streamed output is kept and you can continue.
- **Account**: username and lock-screen password, stored as an **Argon2id** slow hash (OWASP-recommended: 64 MB memory, 3 iterations, 4 threads); no password means no lock. The password also derives an AES-256 key that encrypts persona custom personalities and the voice-assistant conversation history. Users upgrading from older versions are migrated automatically on first login: the legacy SHA-256 hash is upgraded to Argon2id and existing ciphertexts are transparently re-wrapped with the new key. **Transport**: since 0.1.11 the main port speaks HTTPS/TLS (TLS 1.2 minimum, AEAD forward-secret ciphers); a loopback-only self-signed certificate is generated on first start, so tokens and conversation content no longer travel in clear text. See [Security: password hashing & key derivation](../security/password-hashing.md) and [Security: HTTPS/TLS entry hardening](../security/tls.md).
- **Voice assistant**: the microphone button uses the browser Web Speech API for live transcription; the backend distinguishes "for the AI" from background noise and small talk and automatically drops chit-chat. The assistant name is customizable.
- **Data storage & integrity**: all your private state (sessions, memory, voice assistant, config, keys) lives under the launcher directory at `.aide-data/storage/data` (container `/data`), with tool home at `.aide-data/storage/home`. This state is separate from the selected project, excluded from Git, and survives Docker container or old-volume deletion. See [launcher storage and recovery](../architecture/launcher-storage.md). Since 0.1.11, `/data` is automatically organized from the legacy 30+ flat files into semantic subdirectories (`auth/` `sessions/` `assistant/` `memory/` `config/` `stats/` `audit/` `secrets/` `certs/`). Legacy volumes migrate automatically on first boot: everything is backed up first, copied and checksum-verified before being moved, and the migration is rollback-safe and re-entrant — no manual step. A boot check plus a 5-minute runtime patrol verify program integrity and key-file readability: missing directories are rebuilt, regenerable data is cleared and rebuilt, and corrupted user data is moved into `.quarantine/` (never auto-deleted). If the program appears tampered with, `/healthz` is marked `degraded` and redeployment is suggested. The `integrity` field of `GET /healthz` reports the current status (ok / degraded / corrupted). See [Architecture: data directory layering & self-healing](../architecture/data-layout.md).


#### Speech engine & naturalness

Read-aloud supports local sherpa-onnx, edge-tts, configured Azure Speech, and browser Web Speech. Auto mode selects among available engines and uses browser speech when the other engines are unavailable. Browser voice quality depends on the operating system. edge-tts sends spoken text to Microsoft; choose browser speech manually in confidential environments.

```mermaid
flowchart TD
    A[Assistant needs to read text] --> B{Already colloquial?}
    B -- Raw chat reply --> C[Backend LLM colloquial rewrite<br/>short sentences / strip markdown / speak numbers<br/>LRU cache]
    B -- Guided narration already rewritten --> D[Synthesize directly]
    C --> E[Provider selection]
    D --> E
    E --> F{Engine}
    F -- auto/edge --> G[edge-tts neural voice<br/>WSS to MP3 stream]
    F -- webspeech --> H[Browser Web Speech<br/>local fallback]
    G --> I[Frontend TTSPlayer<br/>queue & play sentence by sentence]
    H --> I
    G -.first-byte timeout/failure.-> H
```

| Engine | Naturalness | Voices | Network needed | Privacy |
| --- | --- | --- | --- | --- |
| sherpa-onnx (local priority) | Depends on installed model | Depends on local model | No | Local processing |
| edge-tts | High (neural) | Xiaoxiao/Yunxi/Xiaoyi and other Chinese voices | Yes | Spoken text is sent to Microsoft |
| Browser Web Speech | Low (macOS often Ting-Ting mechanical) | Depends on OS | No | Fully local, never leaves device |
| Cloud / local OSS (reserved) | High | Extensible | Depends | Depends |

**Voice quality and privacy**: network neural voices are often more natural, but edge-tts sends spoken text to Microsoft. Browser Web Speech is local and works offline; its quality and available voices depend on the operating system. Auto mode prefers available local/network engines and selects browser speech when the others are unavailable. Playback failures for backend audio also trigger a browser-speech attempt.

**Robustness: layered timeouts & auto-retry**: edge-tts connection is timed out in three independent stages so a slightly slow first handshake is no longer treated as "unavailable":

- TCP/TLS connect 5s; WSS handshake 5s; **first audio packet 5s** (was 1.5s — the first connection plus GEC token generation often exceeds 1.5s, so it was relaxed).
- Any timeout retries once with a fresh connection ID; Auto mode can fall back to browser speech after that. Non-timeout errors (e.g. 403 auth failure) are not retried.
- The backend caches edge availability for 60s: a lightweight probe runs at startup / before the first synth; `/api/config` and `/api/debug/overview` expose `edgeAvailable` and the last failure reason. The cache is re-probed after expiry, so it switches back to the neural voice seamlessly once connectivity returns.

**Degradation notice**: when edge is unavailable and a read falls back to the browser mechanical voice, a toast appears ("neural voice temporarily unavailable, using browser speech"); the settings page also shows a persistent red warning (with the reason) that disappears once edge recovers.

**Colloquializing & prosody**: chat replies are lightly rewritten by an LLM before being read — short sentences, markdown stripped, numbers read aloud, natural filler words. The result is cached in an in-memory LRU keyed by the original text, so the same reply never costs tokens twice. Guided narration is already colloquialized by the backend `voice-narrate` path and is not rewritten again. Speed and expressiveness map to SSML `prosody` / `express-as` on edge-tts.

**Automatic engine selection**: Auto mode prefers available local sherpa-onnx, then tries edge-tts and configured Azure Speech. If none are enabled or available, it uses browser Web Speech. If backend audio cannot be decoded or played, the frontend retries the same text with browser speech. Explicit engine selections remain user-controlled.

**Settings**: Settings → Voice assistant → **Speech engine**:

- **TTS engine**: Auto (local offline priority) / Local offline / edge-tts online / Qwen/Bailian / Self-hosted clone / Browser speech. Auto uses browser speech when other engines are unavailable.
- **Voice**: listed grouped by female/male; pick Xiaoxiao (female) / Yunxi (male) / Xiaoyi etc. when edge-tts is chosen. "Default (by gender)" maps female→Xiaoxiao, male→Yunxi, neutral→Xiaoyi.
- **Speed**: 0.8–1.3×.
- **Expressiveness**: 0–1, mapped to edge-tts style intensity.
- **Preview / Save**: preview uses exactly the dropdown's current voice (it does not touch the saved config, and the button restores after playback); click **Save** to persist. After switching voice, the sentence currently playing finishes on the old voice; the next sentence uses the new one.

**Offline & privacy**: edge-tts needs network; offline it degrades to browser speech (fully local). Because edge-tts sends spoken text to Microsoft, **choose "Browser speech" manually in classified environments**. An API key is only for future cloud engines; edge-tts needs none and is never echoed back.

**What is unaffected**: the "Read aloud" button on every main-chat message is a flat mechanical reader for arbitrary text; it still uses raw browser Web Speech and is unaffected by the speech-engine setting.

#### Multi-tab lock semantics

The lock state is coordinated between the main workspace tab and file-view tabs (`#file=…`) by three rules, instead of locking each tab independently:

1. **Main unlocked ⇒ no slave locks.** When the main tab is unlocked, newly opened or refreshed slave tabs are never veiled.
2. **Main locked ⇒ all slaves follow.** Once the main tab locks (on load, on idle timeout, or via "Lock now"), every slave tab is blurred and veiled, and the voice assistant steps back on every tab.
3. **Unlocking a slave only unlocks that slave.** Entering the password on one slave tab removes only that tab's veil; the main tab and other slaves stay locked, and the unlock is not reported back.

A `BroadcastChannel` (channel `aide-lock-v1`) runs a frontend-only leader election. Priority tuple `(role: main=0 < file=1, bootTs, tabId)` elects one **master**; `masterLocked` is writable only there. Other tabs are **slaves** and keep their own `localDismiss`. A tab's visible veil = `masterLocked && !localDismiss`.

- **Idle timer lives on the master only**: `lockTimeoutSec` counts down only on the main tab. Activity on any tab throttles (≥1 s) a `ping` to the master to reset it, so reading files in a slave tab won't let the main tab time out.
- **Joining window**: a new tab first shows a neutral "Confirming security state…" veil (~0.6 s) — it neither reveals content nor grabs the password box — before adopting the cluster's lock state.
- **Re-election after the main tab crashes/refreshes**: a slave that hears no master heartbeat for ~3 s starts an election; the highest-priority surviving tab becomes master and inherits the cluster's last known lock state (a locked cluster stays locked rather than unlocking together).
- **Fallback**: on browsers without `BroadcastChannel`, tabs fall back to independent locking, as in older versions.

```mermaid
sequenceDiagram
  autonumber
  participant M as Main (master)
  participant S1 as Slave 1
  participant S2 as Slave 2
  Note over S1: New slave tab joins
  S1->>M: hello (my priority)
  M-->>S1: welcome(masterLocked=false)
  Note over S1: no veil (rule 1)
  Note over M: Main locks (load / idle / manual)
  M->>S1: lock (masterLocked=true, gen+1)
  M->>S2: lock (masterLocked=true, gen+1)
  Note over S1,S2: follow veil, clear localDismiss (rule 2)
  Note over S1: enter password on slave 1
  S1->>S1: localDismiss=true (no broadcast)
  Note over S1: only slave 1 unveiled; M and S2 stay locked (rule 3)
```

```mermaid
stateDiagram-v2
  [*] --> joining
  joining --> master: wins election / no higher-priority peer
  joining --> slave: receives master welcome
  master --> slave: a higher-priority peer appears
  slave --> joining: 3 s without master heartbeat → re-elect
  state master {
    [*] --> unlocked
    unlocked --> locked: requestLock (load / idle / lock now)
    locked --> unlocked: password verified, broadcast unlock
  }
  state slave {
    [*] --> followMaster
    followMaster --> dismissed: local password unlock (localDismiss=true, no broadcast)
    dismissed --> followMaster: master broadcasts lock again
  }
```
- **Configuration backup**: export all settings to a file, or restore from a backup. A backup exported by an older version imports into the new release with defaults auto-filled for any newly added fields, while explicit backup values (including explicit zeros) are preserved; out-of-range numbers and invalid enums fall back to a safe default. The result takes effect immediately, no restart needed, and matches the post-restart state. Backups from a newer version are rejected. See [Security: config backup & cross-version compatibility](security/config-backup.md).
- **Danger zone — Factory reset**: reset aide's settings and local data by scope, in **Settings → Danger zone → Factory reset**. Scopes are optional and safe by default:
  - *Settings* (checked by default): restore model / TTS / theme / permissions / tool rounds / reasoning effort / sandbox / workflow / accessibility to the current defaults. Credential fields (API key, login password hash, debug token) are **preserved** unless *Credentials & keys* is also checked.
  - *Sessions & memory* (opt-in): clear all sessions (active / archived / assistant), the current project's `.cache/aide/memory.md`, and voice history/memory, and reset personality to default; a fresh assistant system session is recreated automatically.
  - *Credentials & keys* (opt-in): clear login password hash, API key, SSH/vault credentials, source secrets, debug token, WebAuthn, and KDF salt, and **rotate the access-token**, then return to login / first-run.
  - *Workspace config* (opt-in): restore the workspace connection config to local defaults; no user files are deleted.

  **Strong confirmation**: you must check "I understand this cannot be undone" and type "reset" before running. If *Credentials & keys* or *Sessions & memory* (which includes voice history) is selected and you have a login password, you must re-enter it to confirm identity; a wrong password is rejected. **Safety net**: before anything is erased, a full backup (including the encrypted secrets envelope and voice history) is written to `/data/config/backups/factory-reset-<timestamp>.json` and shown in the dialog; it can be restored via *Configuration backup → Import*. **Your files are never touched**: your code and documents under `/workspace` and `/context` are never deleted; reset only affects aide's config and local data volume. Every run is appended to `/data/audit/factory-reset-audit.jsonl` (time, scope, backup path, result — never any secret material). After resetting credentials, set a new password and reconnect your model.

## 3. Configure models and strategies

Open **Model settings**. Providers appear as compact rows; expand one to edit its name, API endpoint, credentials, and models. Context and capability fields stay collapsed until needed. Set the default reasoning effort at the top; available options depend on the selected model. GPT-6.1 Sol and Astra also expose xhigh and max. Add a DeepSeek, OpenAI, Qwen, Volcengine Ark, Moonshot/Kimi, Zhipu, SiliconFlow, Ollama, or custom provider. Other providers use their compatible endpoint; official OpenAI GPT-6 models automatically use the Responses API, while other OpenAI models use Chat Completions.

**Volcengine Ark.** Select **Volcengine Ark** to use `https://ark.cn-beijing.volces.com/api/v3` with an Ark API key. Fetch models automatically or add a model ID manually; inference endpoint IDs starting with `ep-` are also supported. The preset does not pin a model version. Model availability, tool calling, image input, and context limits depend on your account and selected model.

**Official DeepSeek thinking mode.** With Chat Completions at `https://api.deepseek.com` (or `/v1`), Flash, its two legacy model IDs and V4 Pro offer Off, Low, High and Max. Auto uses the upstream default (thinking enabled, High). Temperature and both penalties have no effect while thinking. Flash accepts Top P from 0.95 to 1.0 while thinking and fixes it at 1.0 otherwise; Pro accepts custom Top P only with thinking off. Max Tokens is still a per-request output cap. Aide replays retained reasoning only in tool-enabled thinking requests to the same official model; reasoning is not part of the answer text. See [DeepSeek's thinking-mode guide](https://api-docs.deepseek.com/guides/thinking_mode/).

Each provider can keep multiple named API keys and select one active key. Keys are encrypted in the local SecretVault. Settings and read APIs expose only whether a key is present. When calling that provider, the key is sent only as an authentication header and is not included in chat content. Fetch models from the expanded provider's endpoint or add IDs manually. Up to 20 models can coexist; model IDs must be globally unique and each model belongs to one provider. Selecting a model makes new tasks use its provider endpoint and active key. The separate 小秘 model settings are unaffected.

Older single-endpoint settings migrate to the default provider and keep using the existing encrypted vault entry. Cloud providers normally require a key; compatible local services may not.

**API key encryption (since 0.1.11.0-RC2)**: the model API key is no longer written to `settings.json` in plaintext — it is sealed with AES-256-GCM into the unified secret vault at `/data/secrets/vault.enc`. The UI only shows whether a key is configured (`hasApiKey`) and **never echoes it**. On a machine with an account password, the vault stays locked after a restart; before the first model call you are prompted to unlock (account password, or Touch ID on supported Macs — see Touch ID below). Without a password, a machine-bound random master key at `/data/secrets/master-key.bin` (0600) unlocks the vault automatically. On upgrade, any legacy plaintext key in `settings.json` migrates into the vault on first unlock and the old file is securely shredded. See [Security: Unified Secret Vault](security/secret-vault.md).

**Fetch models** queries the expanded provider's `/models` endpoint. A configured status confirms fields, not successful connectivity. Model IDs and context windows must match the provider.

Use **Strategy** near the task input to select automatic routing or a manual parameter profile, model, reasoning effort, and approval behavior. The ordinary-chat strategy menu also has a parallel analysis limit below the reasoning options. System profiles are read-only; custom names are user data and are not translated. Routing rules live in `routing-policy.json`.

**Execution capacity** is available for ordinary chat at 1X–5X or 10X. X includes the active main runtime and up to X−1 private workers. Workers can use tools, plugins and tests on scratch copies; the main runtime continues useful work, collects ready results and registers candidates through normal version checks and approval. 1X creates no workers, and SSH/captured-root limitations retain the ordinary executor. Old tool-free `ParallelProgress` analysis remains a compatibility path. Capacity does not guarantee speed or require filling all slots. See the [environment design (Chinese)](../designs/execution-environments-20261101.md).

**Goals and project knowledge**: open **Trajectory → Tasks and planning** to maintain deliverables, acceptance conditions and individual operator reviews. Project memory can retain attributed facts, constraints, decisions and open questions across sessions. For first use of change-impact analysis or staged workflows, follow the [guided instructions](project-impact-workflows.md); see [goals and knowledge](project-goals-knowledge.md) for record and authorization boundaries.

### Approval column

Ordinary conversations show four columns: Strategy, Model, Reasoning effort (including the parallel analysis limit) and Approval. The selected approval mode also appears in the Strategy button summary. Assistant conversations do not show parallel analysis.

- **Manual approval:** decide each command that requires confirmation.
- **Assisted approval:** independent review covers eligible commands, file proposals, browser visits and computer actions using the task model. Basic authorized actions may pass without another user click; target/permission changes, uncertainty and sensitive effects remain manual. Review records usage and does not grant OS permissions or expand persistent app/site allowlists. Eligible new Markdown system documents have a narrower direct application path after binding/version checks; this is not a blanket file-write exemption.

Manual approval shows the complete command with **Allow once** and **Reject command** actions. Rejecting records the command as declined and does not run it. **Request command changes** returns the request to the current task; it is not approval. Remembered grants match the complete command in the current workspace and can have an expiry. After a decision is accepted, the conversation refreshes asynchronously while live events reconcile the task state.

The selection uses existing conversation-draft and task approval state; you can switch a running task or one waiting for command clarification. It does not change sandbox or plugin permissions, apply file proposals, or grant authority through model routing. Execution-loop prompts, budgets, and research rules are separately editable in settings without recompilation or restart; saved changes affect new tasks, while running and resumed tasks retain their policy snapshot. See [Execution policy](../architecture/execution-policy.md).

## 4. Workspaces and references

Click the workspace card to configure local directories or SSH/SFTP. The directory browser starts at the current value and walks upward when the path is unavailable. Configure system-document and cache paths separately. Saved secrets stay in the data volume. Remote SSH/SFTP passwords, private keys, and key passphrases are stored in a unified encrypted secret vault (AES-256-GCM; the master key is derived from the account password via Argon2id). A private key can be pasted or picked from a file (within /workspace, /context, /local); file mode can reference the path only (not stored) or import an encrypted copy. The UI never echoes the key and shows the public-key SHA-256 fingerprint after save. Saving SSH credentials is rejected until an account password is set. See [Security: Unified Secret Vault](security/secret-vault.md).

Under **References**, add named sources: local path, Skill directory, URL, remote relay directory, direct SFTP, FTP, FTPS, SMB, or an MCP service using stdio or Streamable HTTP. Relay scripts are downloaded from Aide and deployed on a remote host; the host must be reachable from Aide. Directory relay defaults to read-only. SFTP relay proxies to SFTP while Aide retains the SFTP credentials; use the [relay deployment guide](../reference-relay.md) for setup and write boundaries. Stdio uses an executable plus one argument per line; HTTP uses a controlled endpoint and authentication. Test the source to discover tools. AI may call only tools the server declares read-only. The built-in system-document source follows the document path; registration does not automatically generate documentation. Read/write flags cannot override a read-only Docker mount or remote permissions.

Source registrations are stored in cache `sources.json`; credentials are stored separately. User-defined source names remain unchanged when changing language.

**PDF reading and reference retrieval**: aide can extract selectable PDF text from enabled file-backed references with the container's `pypdf`. Scanned/image-only PDFs have no searchable text layer (OCR is not included). `semantic_search` searches the current workspace when no source ID is supplied, or one enabled reference source ID returned by `list_sources`; results include file paths and excerpts, which `read_file` can then inspect. This is on-demand local TF-IDF term ranking, not vector embeddings or a vector database, and it does not persist an index. MCP sources do not expose file bodies for this search. Retrieved excerpts are returned to the configured model as tool results.

## 5. Files and attachments

Open a text file to edit it. Markdown opens in preview; switch to **Edit** to change source text. **New tab** opens a standalone view with path, preview, edit, and save controls where permitted. Common source files use local syntax highlighting; `CMakeLists.txt`, `.cmake`, and `.cmake.in` files are rendered as CMake.

The Markdown editor keeps image, file, link, draw.io, and common Markdown templates on one icon toolbar. Templates cover paragraphs, H1–H6 headings, bold, italic, strikethrough, inline and fenced code, Mermaid flowcharts, tables, Markdown links and image syntax, blockquotes, ordered/bulleted/task lists, horizontal rules, footnotes, callouts, collapsible sections, math, and YAML front matter. Hover or keyboard-focus an icon to see its purpose, what to replace, and any renderer requirement. Inserting a template selects its example placeholder so you can type over it. The toolbar scrolls horizontally on narrow screens. Footnotes, GitHub-style callouts, HTML details, math, and front matter are extensions; rendering depends on the Markdown renderer.

Code blocks in AI replies and Markdown previews have a copy control that copies the original code text, preserving indentation, line breaks, and special characters. If the browser clipboard API is unavailable, the interface tries a compatible fallback and reports success only when the copy actually succeeds.

In side-by-side editing, use the title-bar scroll-lock control to align editor source lines with reading progress inside the matching preview block in both directions. If editing changes preview layout, the locked panes realign. Unlocking restores independent scrolling.

The Markdown **History** comparison highlights removed, added, and changed lines, shows change counts, and automatically synchronizes scrolling between the saved revision and current text. Asset snapshots remain available; writable files also support a reviewed restore plan and explicit confirmation.

Markdown export downloads PDF, source Markdown, a resource ZIP, or PNG directly through the browser. Long PDF exports render page by page and show an accurate total based on planned page breaks, including keep-together breaks, instead of rasterizing the entire document as one tall canvas. Oversized top-level blocks are sliced to only the descendants and text ranges on the current page, so one very large list, table, quote, or code block is not cloned in full for every page. Long ordered lists retain continuous numbering across pages. PDF export has no total document-height rejection; its timeout scales with page count up to 15 minutes. If a page render stalls, cancellation on lock, file switch, editor close, or timeout still settles the export and cleans up temporary frames. PNG remains a single long image and is limited to 10,000 CSS pixels. Native system Safari exported a 4,000-item single-list fixture as a 104-page, 41,731,707-byte A4 PDF; the last page was visually checked and shows entries 3,988–4,000 with continuous numbering. After restarting Aide with the updated source, Safari also exported the authenticated project Markdown file through its real Export → PDF control; `pdfinfo` confirmed 74 A4 pages and 1,256,174 bytes. This validates the long-list slicing, final-page content, numbering, and authenticated download path in the tested documents. Peak-memory behavior and documents of arbitrary size remain unmeasured.

Saves use the original file hash and workspace identity. If a file changed externally or the workspace changed, reopen it rather than bypassing a conflict. Unsaved content is not translated or rewritten by a language switch.

Select **Attach to task** to include saved text in the next request (up to eight files). Current input, system/tool context, history and output reserve are checked against the selected model window using a token estimate, not an exact tokenizer. If the current input alone cannot fit, sending fails with the budget before invoking history compaction. Extracted attachment text including file markers has a separate 16-MiB processing guard, independent of upload size and model capacity. Document extraction still truncates at 60,000 characters with an explicit marker. Workspace text reads have no fixed file-size cap; use file tools to read large inputs in segments. AI read tools may also read authorized workspace files; attachments are not the complete boundary of model context. Avoid including sensitive material you do not want the configured provider to receive.

**Large Markdown** uses a shared 16 KiB inline budget across `.md`, `.markdown` and `.mdown` attachments. Beyond it, the request includes source/path, size, line count, hash and a bounded excerpt; the file remains available for segmented `read_file` calls. The excerpt is not a complete-read baseline, and model-window checks still apply. See the [actual large-attachment report (Chinese)](../reviews/2026-11-09-large-markdown-attachments.md).

Settings → General → Keyboard shortcuts lets you change supported bindings. **Global capture to Aide** is off by default. macOS supports double Shift or double Command and requires Accessibility and Screen Recording permissions. Windows and local Linux X11 support double Shift or double Ctrl. A capture adds only the active window from another app and its app/window/time context to the draft. Nothing is sent automatically. A lock, context switch, or unsupported window cancels capture. Wayland (including XWayland), a browser-only session, and headless hosts do not support the shortcut. Aide never falls back to a full-screen capture.

**Text files** have no fixed byte-size cap in the workspace editor or model tools (UTF-8, no NUL). Large files use byte-range windows on `GET /api/file` (`offset`/`limit`) or streamed line windows in `read_file`. `read_file` hashes the complete file while retaining only a roughly 48 KiB response window; use `byteOffset`/`byteLimit` for long single lines. A proposal baseline requires complete line or byte coverage from the same content hash. Model output, context, and available runtime memory still apply.

**Aide source development (macOS/Linux)**: Use the enabled device-terminal plugin's authorized `terminal-run` to execute `python3 scripts/selfdev-ab.py stage A` or `stage B` from the Aide source checkout; it can also be run from the host terminal. The script uses a dedicated resource-limited Buildx builder, runs the full Go test gate plus vet/build, and starts the candidate with separate Compose project, data, home, local root, and loopback port. After reviewing the candidate, run `python3 scripts/selfdev-ab.py activate A` (or B) through the same terminal to select it only for the separate self-development endpoint at `https://localhost:18097`; the normal Aide service and other project workspaces remain untouched. The slots do not copy account configuration or data. The ordinary Aide container has no Docker socket, so `run_shell` remains inside its task sandbox. `status` reports slots and `stop` stops candidate containers while retaining images and data.

**Long-press drag navigation**: In the file list, hold the left mouse button for about half a second, then drag over a destination folder or the “↑” parent-directory button. Release when the target is highlighted to navigate. A normal click keeps its existing open/enter behavior. Holding Ctrl, Command, or Shift disables this gesture.

**Editor title bar (#59, RC2/RC3)**: the standalone second row was removed; the read-only badge now lives in the title bar, and Save / New tab / Attach-to-task sit right-aligned at the far edge. Read-only viewers (image/PDF/STL/drawio/DXF/Word) hide the Save button.

**Inline viewers**: beyond images/PDF/STL/drawio, 0.1.11 adds two read-only inline viewers:

- **DXF vector drawing (#57)**: `.dxf` is parsed offline via the vendored `dxf-parser` (MIT) into SVG, covering LINE/CIRCLE/ARC/ELLIPSE/LWPOLYLINE/POLYLINE/SPLINE/TEXT/MTEXT/INSERT/DIMENSION with ACI colors, layers, and line widths; toolbar zoom ± and fit-to-window; read-only, save disabled.
- **Word document (#63)**: `.docx` is rendered offline via vendored `docx-preview` 0.3.2 (Apache-2.0) + JSZip 3.10.1 (MIT), preserving headings/tables/lists/images. Sidecar comments are supported (select text to comment, reply, mark resolved; a comment whose anchor no longer matches is flagged stale rather than deleted). Legacy `.doc` binaries prompt you to save-as `.docx`. Comments live in `/data/comments/`, separate from the document body.

### Knowledge map (candidate source)

Click the constellation icon to the left of the file-refresh button in **Project files** to open the independent map directly. Allow pop-up windows for local Aide if the browser blocks it. The map has no manual refresh button. Drag to look around, use the wheel to approach or retreat, double-click a real group to enter it, select a star for details, and use **Reset view** to return smoothly to the single knowledge universe.

Regions represent the current local workspace, reference directory, enabled local/Skill sources, and ordinary conversations belonging to that workspace. Private assistant conversations are excluded; SSH, remote, and MCP documents are not fetched automatically. Larger structures appear only when enough distinct real child groups qualify. Decorative stars are not knowledge nodes. Visual magnitude follows resolved static call-candidate layers, independently of directory depth. Star size, color, and halo grow with effective graph degree through a bounded logarithmic scale. The lore treats this as a civilization-scale energy-harvesting envelope, not measured stellar radius or luminosity. Scene optics share inverse-square falloff and a bounded camera-exposure curve, preserving linear scene radiance until display mapping. Nebula dust applies Beer–Lambert extinction (T=e^-τ) to background stars and relationship lines, plus a single-scattering approximation weighted by albedo and the normalized Henyey–Greenstein phase function; its absorbed, scattered, and transmitted energy is accounted separately. Background illumination is summed from up to 64 of the brightest graph-derived regions behind each dust screen with inverse-square falloff in normalized scene coordinates. The forward/back-scattering angle follows source, dust, and observer direction vectors and is weighted by incident flux; regions without background illumination use a separately labeled intrinsic-emission proxy. Optical depth, luminosity, and distance remain graph-derived proxies, not measured astronomy. Close-up node-worlds use Lambert phase/reflection, and the Schwarzschild thin-disk model computes stable-orbit speed, gravitational redshift, and relativistic Doppler shift per disk azimuth. Its temperature follows the thin-disk inner-boundary profile `T_eff^4 ∝ r^-3(1−√(r_in/r))` from the ISCO (`r_in=3rs`): flux is zero at the inner edge, peaks near `49r_in/36`, then falls outward. Observed color temperature scales with total frequency shift `g`, and normalized bolometric intensity follows `T_eff^4g^4` before the separate display exposure curve. Temperature and accretion rate are dimensionless proxies, not Kelvin or a measured spectrum; a moving hotspot is not used to suggest unmodeled variability. Close-up planets solve Kepler's equation for elliptical position and use the vis-viva equation for orbital speed; each visible surface pixel receives directional Lambert shading based on host-star and observer geometry. Black-hole lens mass and source distance come from normalized graph-density and projection-depth proxies. The current candidate calibrates this normalized mass to the visible graph-density-scaled black-hole marker, so the shadow, critical photon orbit, disk, and background lensing share one screen-readable scale; this is not a mass measurement. The same mass proxy sets the projected Schwarzschild shadow boundary at the critical impact parameter `bcrit = 3√3 M = 1.5√3 rs`, keeping the central silhouette, photon-ring cue, and disk on one mass scale. The thin-lens overlay maps only background sources and relations behind the lens; unrelated decorative fog is not painted over the image. Sources are lensed only when they lie behind the lens; the projected Einstein radius follows `bE² = 2 rs Dl Dls / Ds`, image positions use the Schwarzschild null-geodesic turning-point integral and projected thin-lens equation. A bracketed Newton solve reuses the interpolated deflection derivative for image positions and magnification, with bisection fallback to keep strong-field roots bounded. In addition to direct primary/secondary images (n=0), the solver includes the first relativistic image pair (n=1) using effective deflection α−2πn; these faint images lie near the critical photon ring and are clipped at the central shadow. Higher winding orders (n≥2) are not computed, so this is not the infinite relativistic-image sequence; winding remains within a projected thin-lens approximation. See [Bozza’s strong-field lensing study](https://arxiv.org/abs/gr-qc/0208075). In a warmed Node 24/V8 VM fixture, 1,000 direct-image sources took a 35.11 ms median and 40.65 ms P95; explicitly including the first relativistic image pair took 86.38 ms median and 93.66 ms P95. These algorithm-only figures exclude Canvas drawing, relationship sampling, browser scheduling, and Safari frame rate. The higher-order calculation is more expensive, so rendering first filters sources using direct images and keeps connection-path images at direct order. A dimensionless impact-parameter lookup table keeps frame-time cost bounded, and rays at or below the critical impact parameter are captured. A background star is suppressed only if at least one calculated image survives the central shadow and lens-field clipping. When several foreground lenses overlap, only the one with the greatest visible total magnification owns that source, avoiding invisible stars and duplicate images; clicking a lensed image selects its real source node. Links are sampled through the same geodesic-deflection mapping only when behind the lens and inside its field; the weak-field Einstein radius is retained only to bound that field. These inputs are normalized graph proxies, not measured masses or astronomical distances. This strong-deflection thin-lens projection is more accurate near the photon sphere than the weak-field point-mass formula, but it is not per-pixel finite-distance spacetime ray tracing; it does not model a rotating Kerr metric, plasma refraction, or polarization. The 2D map camera is not a full 3D observer model. The optically thin disk is rendered as a continuous annulus of azimuthal sectors, colored and brightened by local temperature and Doppler emission so it does not read as dotted concentric strokes. Only the disk is foreshortened by inclination; the Schwarzschild shadow and narrow critical photon ring stay circular in screen space. Background light bending is composited on a separate canvas using the Schwarzschild null-geodesic deflection integral and thin-lens projection. Nebula transfer is single scattering rather than full radiative transfer. At close system view, indexed links between distinct stellar systems become clickable jump gates; no hierarchy-only edges or fictional nodes create routes. Documents are archive worlds, code declarations are workshop worlds, and conversations are exploration ports, each backed by a real indexed node. The map's gate technology is a navigation metaphor, not a claim about real wormholes. See the [Knowledge Map architecture](../architecture/knowledge-map.md) for physics references and implementation boundaries.

| Search mode | Use and boundary |
| --- | --- |
| Nodes / names | Match names, paths, indexed text excerpts, or file `F…`, code `C…`, and session `S…` IDs. File IDs remain stable while workspace, source, and path stay the same |
| Code hierarchy | Parse Go, JavaScript, TypeScript/TSX/JSX, and Python declarations, imports, and call candidates. TypeScript/TSX/JSX use Babel static parsing without compiler type checking. Inspect callers, callees, source lines, and outward hops. Static analysis does not execute project code, and no incoming edge does not prove unused code |
| Original document text | Case-sensitive exact matching over extracted text with page, paragraph, or table-row locators; no model call. It does not search the visual layout or unextracted content |
| Document RAG | Rank excerpts locally with TF-IDF. Clicking AI sends at most eight excerpts for an answer with IDs, locators, and file hashes. This is not vector retrieval, OCR, or a persistent knowledge database. AI answers from original-text mode also use this RAG path |

**Insert into original conversation** appends a reference to the draft that opened the map; it never sends a message. File attachments are deduplicated, code references include IDs and line numbers, and sessions include IDs and excerpts. A changed workspace or originating conversation, or a locked workbench, blocks the old callback. Document excerpts are checked against the original file's SHA-256; changed files require a fresh search.

After a check completes, the map normally checks again in about four seconds and merges changed nodes and relationships by stable ID. Existing star positions, camera, search, and valid selection are preserved. New stars fade in over about 680 ms; removed stars fade out. An unchanged result does not rebuild the layout. Hidden, locked, or departed pages pause synchronization; failures preserve the current sky and retry with backoff. This is a bounded metadata scan, not filesystem event streaming. Leaving the index can also mean renaming, disabled sources, or budget changes; it does not prove a file was deleted. Motion-off and reduced-motion settings apply changes directly.

Local directory enumeration reads up to 128 entries per bounded batch to reduce per-entry directory calls. Entries buffered beyond a batch budget are revisited by the next step; each persisted local directory cursor keeps at most 2,048 read-ahead names, even when a scan step has a larger entry budget. When a local source reaches its initial catalogue capacity, later snapshots preserve the cursor and grow the catalogue geometrically up to 20,000 entries. A source still shows partial coverage and pending work if that ceiling is reached; this does not change the per-batch read budget. Local checkpoints use gzip before AES-GCM encryption, allow up to 192 MiB of decompressed JSON and 260 MiB of encrypted envelope, and remain able to read the previous uncompressed format. Remote sources keep their separate 50,000-entry ceiling and checkpoint format. A Docker ARM64 benchmark on 1,000 and 10,000 local Markdown fixtures showed about 7.8% fewer allocations at 10,000 files, with slightly more allocated bytes. Repeated scan latency varied, so this result does not establish a stable speedup or predict network and production-library performance. See the [index architecture and benchmark record](../architecture/knowledge-map.md).

The built-in `document_search` and the upgraded, enabled Office plugin's `office_document_search` share extraction and retrieval rules. Existing old plugins need the normal update/import process. Discovered read-only MCP tools remain accessible through source tools and `mcp_call`; they are not automatically indexed. The base graph allows at most 800 files, 200 directories, and 200 ordinary sessions; code allows 80 files and 1,200 declarations; document search allows 32 files and returns at most 40 exact hits or 12 RAG excerpts per page. Exact search stops at the next matching fragment and resumes from that position, avoiding rescans of hits already returned. Continuation cursors also resume inside a large file when its 2,500-fragment processing budget is reached. See [Knowledge-map architecture](../architecture/knowledge-map.md) for detailed input, time, cache, truncation, and plugin limits. An exhausted budget or failed extraction does not prove that the whole document has no match.

These are candidate-source descriptions. This round's Safari observation confirms direct entry and removal of entrance, replay, and map refresh controls. Actual delta additions, changes, removals, interaction, and performance acceptance remain pending. Earlier screenshots, compilation, and startup do not establish full acceptance of the latest implementation. See the [live-update task](../tasks/starmap-live-updates-20261008.json) and [knowledge-map architecture](../architecture/knowledge-map.md).

## 6. Chat, workflows, and commands

**Chat** is useful for explanation and analysis. **AI workflow** runs Plan → Propose → Review. Inspect proposed file contents and the review before applying changes. To edit an existing workspace file, attach it or have Aide inspect it with `read_file` during the task; segmented line or UTF-8 byte reads must cover the whole file. The proposal records a content hash, and applying it is rejected if the file changed after inspection. Aide adds no fixed file-count or file-size cap to text proposals; model output, context, and runtime resources still apply. Applying files is not proof that tests passed.

In the prompt box, Enter inserts a new line; Shift+Enter sends the message.

**Analyze a problem**: select **Problem Analysis** in AI Workflow and describe the business, device, network, project, or process issue you are facing. aide gathers context, checks evidence, separates hypotheses from verified findings, and creates a report and diagram. Open **Past reports** within that workflow phase to browse earlier reports. The default subject is the user-reported problem; aide will analyze itself or its model only when you explicitly identify them as the problem.

Built-in read tools and `run_shell` execute directly: shell commands run in a separate non-interactive sandbox shell with a time limit, output/exit-code reporting, and cancellation (a read-only sandbox allows only read-only commands; dangerous commands are blocked in workspace-write mode). `write_file` creates a proposal for approval. In AI workflow mode, suggested test commands are not executed automatically—insert them into the panel, inspect, then run. The manual command panel supports an optional SSH interactive terminal (PTY); `run_shell` remains non-interactive.

In an SSH workspace, “Interactive terminal” is enabled by default and runs one persistent login shell. The first submitted command is sent to that shell, and later commands continue in the same session. For commands such as `sudo -v` or `sudo su`, enter the password at the prompt in the command input field and press Enter. Tab completes in the remote shell; Ctrl+C interrupts its foreground command; Ctrl+D closes the shell; Up/Down send remote history keys when the input is empty. Interactive input is not added to command history. Sudo works only when the remote account is authorized. The Stop button terminates the remote process group; turn off “Interactive terminal” to return to one-shot command mode.

Plugins are trusted Node code and do not gain an independent security sandbox from this proposal workflow.

## 7. Trajectory, search, and compaction

Conversation pages load the latest 30 history items first. Use **Load earlier conversation history** at the top of the timeline to reveal older items on demand, avoiding a full-history render for long conversations.

Polling fingerprints the visible task states and the latest task's answer and reasoning. A decision change is picked up even while the task stays in the same waiting state, and equal-length text edits are not mistaken for unchanged content. Run-card fingerprints now walk displayed fields directly instead of serializing a large answer or patch into a second full-size JSON string. Unchanged historical task cards keep their parsed Markdown and expanded-detail state. Source regressions pass; browser-scale timing, memory, and prolonged-streaming measurements still need system Safari acceptance.

Open **Trajectory** for tasks, steps, tools, proposals, suggested commands, errors, and token usage. Expand details as needed. Search from the top bar or use **⌘K / Ctrl+K** to find conversations by title or cached content.

For a task, switch Trajectory to **Input and output** to review submitted prompts, attachments, the mode-specific final reply, and recorded file changes. Open a task's **Execution timeline** to inspect persisted event times, phases, tool dispatch/results, call IDs, and digests. The timeline loads on demand and in sequence-numbered pages; a dispatch event means the tool was handed off, not that it succeeded. Tool arguments and results remain in the separate evidence view.

The sidebar shows one ring per environment based on its recorded request usage. At 10× capacity the first ring represents the main environment and the other nine represent worker slots. Draft estimates are used only for pre-send safety checks: if the current input fits on its own, sending an over-budget draft attempts to compact earlier history; if the current input alone exceeds the window, reduce the text or attachments. Open the context details to see the previous request, cumulative session usage, independent worker windows and the latest compaction record.

If the model ends a reply with the Aide tool-progress label and tool names without issuing a call, Aide asks it to retry using the tool protocol. A repeated announcement pauses the task at a checkpoint. Select **Continue** to retry. The execution timeline shows the tools that actually ran.

Start a manual compaction in the context details or trajectory to summarize older history using the session’s selected model. Aide can also compact automatically as history grows. Completed tool calls and their results are folded together. An outstanding tool exchange stays intact. The most recent saved compaction shows the messages folded and retained and the estimated active-history tokens before and after. Older sessions display the records they have. Reopen source files and task history for exact code or figures.

**Archive actions**: The project file menu offers a direct “Compress to ZIP” action. Other formats are grouped under “Compress as…”: TAR, TAR.GZ, TAR.BZ2, and TAR.XZ. Archives are created beside the selected item, and an existing destination is never overwritten. ZIP, TAR, TAR.GZ/TGZ, TAR.BZ2/TBZ2, TAR.XZ/TXZ, and standalone GZ/BZ2/XZ streams can be extracted to a sibling folder, with a numbered name chosen when needed. Extraction is limited to 1,000 archive entries and 64 MiB of expanded data and rejects absolute/traversal paths, links, and special files. Writable references support the same actions; read-only references cannot be modified. The built-in **Archive Tools** plugin exposes the same bounded workspace compression and extraction to the assistant.

Project memory, helper scripts, and intermediate artifacts live under the workspace's `.cache/aide/`, isolated per project. Requested deliverables still go to their specified locations. At most 4,000 characters of project memory are injected into context.

### Session numbers

Every regular session (including child sessions) gets an incrementing number `#N` at creation, shown before the title in the session list and global search results (e.g. `#3 Project discussion`).

- Numbers start at `#1` and only increase; deleting a session **never** reuses its number.
- Numbers persist across restarts. On startup, missing numbers are assigned to older sessions and duplicates are repaired while preserving the original number for the earliest session.
- Global search (⌘K) results also show the `#N` prefix for quick lookup.

Session titles describe the task you asked for. Follow-ups such as “continue” or “any updates?” keep the current topic. To keep a name of your own, rename the session from its **⋯** menu. The sidebar and the open session show the same title.

### Real-time session-list refresh (#60)

The session list no longer needs manual refresh. The frontend opens one `GET /api/events` SSE stream; the backend broadcasts a `sessions-changed` event on session create/archive/pin/title/state changes and run start (15 s heartbeat). The frontend reloads at most every 300 ms, **preserves your collapsed groups**, and defers the refresh while you are typing in the focused input box. The stream auto-reconnects on drop.

### Connect a Motorola SIP handset

Dial **1000** for the local assistant. Dial an **eight-digit member number** for an accepted contact in Messages. Find the number under Contacts, including any leading zero. The six-character discovery code is used to add contacts. The other party accepts the voice invitation before audio starts. See the [step-by-step guide in Chinese](../../internal/server/web/motorola-voip-guide.md).

Open **Settings → Assistant and voice → VoIP handset** for the actual local gateway status, server address, port, phone account and assistant extension. Enable the host gateway first, and connect the computer and phone to the same LAN. Calls share the workbench call model, voice and assistant permissions.

Enable SIP1 on the phone. Use the LAN server address shown in the guide (without `https://`), UDP and the displayed port (default 5060). The local single-phone account defaults to 1001; leave authentication credentials blank for this local mode. Model API keys belong only in Aide. Prefer G.711U/PCMU, with G.711A/PCMA as fallback, 20 ms packets and RFC2833 DTMF. Answer manually and adjust handset or speaker volume.

Keep Aide running, unlock the assistant, dial **1000** (or the displayed extension) and press `#` or Call. Speak naturally and replace the handset to hang up, or explicitly say “hang up” / “挂了吧”. The assistant ends the call after a brief farewell. A new user utterance can revoke a pending hangup before teardown; “do not hang up” and stopping a task do not end the phone call. An approval-status query does not submit an approval decision; decisions still require reviewing the corresponding item and explicit confirmation.

For registration failures, refresh gateway status and check LAN addresses, UDP and the port. Recheck the SIP server after a network change. For failed calls, check assistant unlock, model availability and existing calls. For missing audio, check mute, volume, G.711 and bidirectional RTP reachability. Motorola IP9910-2W was physically tested; menu names on other phones can differ.

### Assistant system session

Pinned at the very top of the sidebar is the assistant system session — the chat view for your voice secretary (since RC2 it uses a headphone line SVG instead of the 🤖 emoji):

- **Edge-to-edge card (#62, RC3)**: the workspace block and the assistant entry share one card with zero gap, joined by a small triangle filling the top-right corner; the assistant shows a light-blue bottom accent edge (not a full blue block) to distinguish it from regular sessions.
- **Fixed title**: the title always shows the configured assistant name and is not overwritten by a prompt.
- **Master-auth gate**: clicking it first asks for master identity — account password **or** Touch ID fingerprint (see unified master auth below). Once unlocked, the state lasts for the tab; locking the screen forces re-authentication.
- **Unified history timeline (#62, RC3)**: the old standalone "settings → voice assistant → history" view is removed; voice turns and typed messages are persisted together into the assistant session's runs/messages timeline.
- **Model source**: Settings → Voice Assistant → Assistant Model can reuse the workspace model configuration or use a separate OpenAI-compatible Base URL, model name, and API key. The separate key is encrypted in the credential vault.
- **Trajectory and download**: open Trajectory from the top bar while viewing the assistant session. Markdown and JSON exports include its messages. Locked history stays hidden from both the trajectory and export.
- **Text = voice (#62, RC3)**: typing in the assistant session goes through the same `analyze` intent pipeline as voice transcription (`POST /api/sessions/{id}/assistant-message`), including send/ignore/standby and insert/queue decisions.
- **Cross-session tools**: inside its own view the assistant can call `search_sessions` (keyword search across all sessions, including archived), `get_session` (by `#N` or session ID), `follow_session` (mark for follow-up), and `push_to_session` (write a task and start/queue it through the standard Aide run path), and can create/control other sessions via `spawn_subagent`. Standard validation applies; a failed start preserves the draft and reports the reason. These tools are never exposed in regular sessions; assistant sessions always use the assistant persona.

```mermaid
flowchart TD
    A[Click assistant session in sidebar] --> B{Already unlocked this tab?}
    B -- Yes --> C[Open assistant session view]
    B -- No --> D[Show password gate modal]
    D --> E{Enter account password}
    E -- Correct --> F[POST unlock-assistant 200]
    F --> C
    E -- Wrong --> G[Shake + error, stay on gate]
    H[Lock screen / reopen tab] --> I[Clear in-memory unlock]
    I --> D
```

### The assistant's self-identity

Across every scene — voice transcription, narrating results, and chatting with you directly — the assistant shares one stable sense of "who I am." This identity core is generated in one place on the backend, `voiceIdentityPrompt`, which reads the configured voice-assistant name and is prepended to the system prompt of every request.

- **First-person self**: the assistant calls itself by `{name}` and always speaks as "I" — "I'm {name}" — rather than referring to itself as aide or as some generic assistant.
- **Division of labor with aide**: aide is the AI workbench that actually does the hands-on work (writing code, running commands, editing files, producing formal output); its main chat stays silent. The assistant is the bridge between you and aide — listening, understanding your real intent, routing that intent to aide, summarizing results, explaining in plain language, and following up with reminders — while also acting as your life assistant and companion. Formal output is left to aide; the assistant does not overstep and write code for it.
- **Capabilities**: voice-intent judgment (`send`/`ignore`/`standby`/`ask`); cross-session scheduling (`search_sessions`/`get_session`/`follow_session`/`push_to_session`, by `#number` or session ID, including archived); scrolling the screen and opening files; summarizing and narrating; rewriting written replies into spoken scripts; and handing tasks to a sub-agent or aide when needed.
- **Continuity and memory**: the assistant has its own long-term memory and conversation history (stored encrypted), can reference things you said before, and keeps its tone, stance, and naming consistent; it lives pinned at the top of the session list.
- **Boundaries**: it does not produce formal output on aide's behalf; it does not fabricate information you never said or abilities it does not have; it protects your privacy and confirms before key or irreversible actions.
- **Renaming follows immediately**: after you change the voice-assistant name in settings, the assistant's next reply uses the new self-identity and self-name; the assistant-session title follows along.

```mermaid
flowchart TD
    CFG["Settings VoiceAssistantName (default 小秘)"] --> ID["voiceIdentityPrompt identity core<br/>first-person / aide split / abilities / continuity / boundaries"]
    ID --> A["analyze voice-transcription system prompt"]
    ID --> N["narrate results system prompt"]
    ID --> D["assistant chat baseSystemPrompt"]
    A --> R[Model: who I am + current task instruction]
    N --> R
    D --> R
```

### Queue vs. interrupt dispatch

When the assistant relays an understood intent to aide, it now decides for itself whether to **interrupt (insert)** or **queue (queue)** — instead of always cutting in on the current answer.

**Decision signals** (part of the analyze decision):
- **insert (interrupt the current run right away)**: explicit urgency (right now / immediately / hurry / do it now); abort or stop-loss (stop / hold on / cancel / abort / no that's wrong / not this way / wait a second); strongly time-sensitive, must be handled now; or a follow-up tightly tied to the ongoing context that needs an immediate reply.
- **queue (wait for the current answer to finish, then run in order; this is the default)**: an independent new task/request; non-urgent, can wait for the current answer; a follow-up or later item (then / in a bit / by the way / next).
- When unsure, always queue (conservative default).

**How it relates to the manual queue/interrupt modes**: insert equals the manual "steer" — it goes straight onto the current run's steer channel and affects the current turn immediately; queue equals the manual "queue" — it enters the run's Queue and is picked up automatically after the current answer finishes. It reuses the existing mechanism, nothing new.

**Abort handling**: when you say "stop / no / that's wrong / cancel", the assistant always inserts and interrupts the current run immediately; output already streamed is never lost (it relies on the StreamBroker's interrupted state).

**Interrupt cooldown**: to avoid model misjudgements cutting in too often, a *non-abort* interrupt repeated within the cooldown window is auto-downgraded to queue. The window is set by "interrupt sensitivity" — conservative 5s, normal 3s, aggressive 1s. Explicit abort commands are never throttled and always interrupt.

**Settings** (Settings → Voice assistant → Dispatch):
- **Default send mode**: queue (default) / insert. Used when the assistant is unsure or the model omits mode.
- **Interrupt sensitivity**: conservative (default) / normal / aggressive — sets the cooldown window length.

**Observability**: in the assistant history and the voice panel log, every sent message is tagged "插队/Interrupt" or "排队/Queue", together with the assistant's reason, so you can review what was interrupted and why.

```mermaid
flowchart TD
    V[Speech sentence split] --> AF["analyze assistant decision<br/>identity core + send/ignore/standby/ask + mode"]
    AF -->|ignore/standby/ask| H[Ignore / step back / ask]
    AF -->|send| M{mode decision}
    M -->|urgent / abort / immediate follow-up| INS[insert]
    M -->|new task / non-urgent / later / unsure| QUE[queue]
    INS --> ST{abort stop?}
    ST -->|yes| DO1[Go to Steer channel<br/>interrupt run, no cooldown]
    ST -->|no| CD{repeat within cooldown?}
    CD -->|no| DO1
    CD -->|yes| DO2[Downgrade to queue]
    QUE --> DO3[Enter run Queue<br/>after current answer]
    DO2 --> DO3
```


In **Settings → Data Analysis → Resource Monitor**, check CPU usage, memory, and disk read and write speeds. Charts show the last 60 seconds, sampled every two seconds. Rates need two readings. A dash means a reading is unavailable. Pause to freeze the display. Resuming or switching scopes starts a new series. Leaving the page stops collection. Samples stay in memory.

- **This Mac** in the native macOS app covers the entire computer. Memory estimates include anonymous, wired and compressed resident pages, less purgeable pages. Disk activity excludes disk images.
- **Aide container** uses cgroup v2 counters. CPU is relative to available quota. Memory includes the file cache. Some mounted folders may omit I/O. Browsers and clients without device sampling show only this scope.

In **Settings → Data analysis → Device Storage**, Aide shows usage for its local data directory and registered managed worktrees. Arbitrary project source files in the current workspace are excluded. The device total uses logical file sizes and is split into chat storage, managed worktrees, a dedicated visual-content directory, and other Aide data. Chat details break down active chats, archived chats, and subagent directories. Expand **Chat storage details** or open the read-only application-data-folder breakdown under **Storage by folder**. **Browse** shows directory names, logical sizes, and file counts in Aide; it does not launch Finder, read file contents, or perform file operations.

The storage page does not scan automatically. Select **Rescan** to see the current phase, progress, and a preview of Aide data categories. A successful scan replaces the snapshot; a failed scan keeps the previous one. Scanning reads local file metadata only, does not follow symbolic links, does not scan SSH workspaces, and never deletes data automatically. Worktree usage is limited to local managed copies registered by Aide.

## 8. Usage and pricing

**Settings → Data Analysis → Usage** shows token totals and a daily heatmap. For DeepSeek's official `deepseek-flash` (also the legacy IDs `deepseek-v4-flash` and `deepseek-v4-flash-vision-exp`) and `deepseek-v4-pro` models, input cache hits, input cache misses, and output use separate official rates. Calls are priced using China Standard Time and the peak/off-peak window in effect when the call was made. Cache counts returned by DeepSeek appear in the daily detail; if a compatible endpoint omits them, input is conservatively treated as all cache misses and the cost is labeled an estimate. OpenAI Supporter applies its dated USD standard-rate snapshot to exact model IDs, including cached input. CNY and USD totals are shown separately without conversion. Batch/Fast service tiers, cache writes, regional surcharges and non-token charges are outside this plugin's rate model. The balance panel can also show currency balances or quota windows supplied by installed provider-support plugins. Currency and percentage quotas are distinct; unavailable data is not treated as zero. Without a supporting plugin the panel identifies pricing-only or unsupported accounts. An ordinary OpenAI API key has no balance endpoint of its own.

**Settings → Data Analysis → Active time** shows the last 7 or 30 days and up to 90 days retained on this client, grouped by local date. It counts foreground, unlocked use in five-second intervals while there has been an interaction in the last five minutes. Tabs on the same client and origin are deduplicated; devices, background processing, and pre-upgrade history are not included.

**Safari website balance sync (candidate only)**: [PR #667](https://github.com/skyelan1999/aide/pull/667) is not merged or released, so this is not available in the current main/release. The candidate requires macOS and the native Computer Bridge Accessibility permission. The user opens a dedicated, signed-in Safari window, previews the visible organization/project and amount, then explicitly binds that account to an Aide API-key entry. If later merged, it is designed to re-read every five minutes while the dedicated window stays open. It reads visible account/project identity and balance only; it does not read cookies or send page contents to a model. See the PR for candidate status and limits.

Other models retain configurable input/output rates per million tokens; the default rate editor offers CNY or USD. Zero means free; blank pricing is invalid. Rates and costs are snapshotted per call, so changing a rate does not rewrite historical records. Legacy aggregate records without per-call evidence remain unpriced. Official pricing and holiday schedules may change; keep the maintained schedule aligned with DeepSeek's [pricing page](https://api-docs.deepseek.com/zh-cn/quick_start/pricing/), the OpenAI [pricing page](https://developers.openai.com/api/docs/pricing/) and the State Council's [2026 holiday notice](https://www.gov.cn/zhengce/content/202511/content_7047091.htm). Local accounting is an estimate rather than a provider invoice; provider billing rules can differ.

## 9. Plugins

Upload a trusted `.js`, `.mjs`, or `.cjs` file, name it, and enable it. Shape validation, loading, and tool declarations do not imply full DSH compatibility. Tools with handlers can participate in the model loop. See the [protocol](../plugin-protocol.md).

### SQLite plugin

SQLite is a separately installed public plugin, not bundled in a new Aide image. Version 1.0.3 binds local relative paths to the selected workspace and uses authorized offline checkout/host writeback for SSH workspace/reference files. Queries default to read-only; transactions and scripts default to writable, and exports write output files. Remote files require external writers to remain stopped and WAL checkpointed; this is not a distributed database lock. Upgrade the plugin separately after Aide 0.1.19.0 RC1. See the [current plugin guide](plugins/sqlite.md).

### Unified master identity (#43, RC2)

Every "prove it's you" sensitive action now goes through one endpoint, `POST /api/auth/verify`: **password or Touch ID fingerprint, either one passes**, returning `{ok:true, scope:"master"}` and writing an audit record. The shared `requestMasterAuth()` component prefers the fingerprint prompt and falls back to a password box. It backs six A-class actions: lock-screen unlock, assistant-history views (×3), password change, vault unlock (before the first model call after restart), and the assistant-session gate. B-class actions (save/clear API key, SSH credentials, PDF open password, etc.) keep their own existing flows. Passwordless users are considered identified by default; the vault unlocks automatically via the machine key.

### Touch ID Unlock (macOS)

On MacBooks with Touch ID (or a Touch ID Magic Keyboard), you can unlock the lock screen with a fingerprint instead of a password.

**Requirements**:
- MacBook with Touch ID or external Touch ID Magic Keyboard;
- macOS 13+, Chrome 120+ or Safari 16+;
- **Open aide via `https://localhost:8097`** — WebAuthn RP ID does not allow IP literals. The button is hidden when opened via `127.0.0.1`. Since 0.1.11 the main port is HTTPS; dismiss the self-signed-cert warning to continue.

**Enrollment** (Settings → Account → Touch ID / Passkey):
1. Click "Register new device" and confirm with your lock-screen password;
2. When the Touch ID prompt appears, rest your finger on the sensor;
3. The device appears in the enrolled list.

**Unlocking**: on the lock screen, click "Touch ID Unlock" and rest your finger. Cancelling the fingerprint prompt silently falls back to password entry. The fingerprint unlock uses the exact same dismiss path as password unlock.

**Security**: the private key never leaves the Secure Enclave / iCloud Keychain; the backend stores only the public key and a monotonically increasing signature counter.

```mermaid
sequenceDiagram
  autonumber
  actor U as User (unlocked)
  participant FE as Settings panel
  participant BE as aide backend
  participant OS as macOS Touch ID
  U->>FE: Click "Register new device"
  FE->>U: Prompt for password
  U->>FE: Enter password
  FE->>BE: POST /api/webauthn/register/start {oldPassword}
  BE->>BE: Verify password → generate challenge
  BE-->>FE: CreationOptions
  FE->>OS: navigator.credentials.create(Touch ID)
  OS-->>U: Touch ID prompt
  U->>OS: Fingerprint
  OS-->>FE: attestation
  FE->>BE: POST /api/webauthn/register/finish {response}
  BE->>BE: Verify → store public key
  BE-->>FE: {ok:true}
  FE-->>U: toast "Touch ID enrolled"
```

```mermaid
sequenceDiagram
  autonumber
  actor U as User
  participant FE as Lock screen
  participant BE as aide backend
  participant OS as macOS Touch ID
  FE->>BE: POST /api/webauthn/assertion/start
  BE->>BE: List credential IDs → generate challenge
  BE-->>FE: RequestOptions
  FE->>OS: navigator.credentials.get(Touch ID)
  OS-->>U: Touch ID prompt
  U->>OS: Fingerprint
  OS-->>FE: assertion
  FE->>BE: POST /api/webauthn/assertion/finish {response}
  BE->>BE: Verify signature/origin/challenge/signCount
  BE-->>FE: {ok:true}
  FE->>FE: dismissAfterUnlock() — same exit as password unlock
```

## 10. Common recovery actions

- Repeated login: verify the instance, port, and local access token.
- Old UI: verify the build identity and image first, then browser caching.
- File conflict: reopen the current workspace/file; do not force stale content over new work.
- Local draft recovery: a damaged tab-local snapshot falls back to the workspace-scoped IndexedDB draft when one is available. If browser policy or quota errors make `sessionStorage` unavailable, IndexedDB writes, reads, and matching-branch cleanup continue. Sending or dismissing a chat draft tolerates malformed tab-local JSON; an unparseable snapshot is not treated as a matching draft. If the tab is forcibly terminated before the debounced IndexedDB transaction completes and the synchronous snapshot could not be stored, the latest edits may be lost. This does not recover data after browser storage loss.
- Wrong cost: compare per-call rate snapshots and provider billing semantics.
- Missing context after compaction: return to original files and recorded tasks.

See [Operations](../../HANDOVER.md) for backups and upgrades.

### Discover models before saving

Fetch models uses the current Base URL and API Key fields without saving the draft. A blank key reuses the saved key only when the endpoint is unchanged. When changing providers, enter that provider's key; the previous provider's key is not forwarded. Clear saved key requests discovery without credentials. Choose a returned model in the model ID field, add it, then save settings. The provider must support `{Base URL}/models`.

### AI reference access

AI can call `list_sources`, then `list_files` or `read_file` with a source ID and relative path to inspect file references. For an MCP reference, it uses `mcp_call` only with a discovered tool marked read-only. Actual reference output returns as tool messages, with source IDs visible in tool history. Docker live tests cover local, Skill, HTTP, FTP, explicit FTPS, password SFTP and SMB1 file reads. Curl does not support SMB2/3 here.

An AIDE server running in Docker cannot reuse the host Codex desktop app's stdio MCP registry or interactive session. Configure an executable available **inside the AIDE runtime**. Login-capable MCP services must expose an authentication path that the runtime can complete, or be placed behind an appropriate host bridge/HTTP gateway; never add a real server address or credentials to product defaults.

### Reminders

Open Messages → Reminders from the main toolbar. Each reminder can include a title, description, due time, priority, global/current-workspace storage area, and notification channel. Search and sorting by priority and due time are supported, along with completion, editing, and deletion. Data is stored in the aide data volume at `reminders/reminders.json`, not in a project directory. Due reminders can appear in a browser popup and as a message in the XiaoMi conversation. The background checker runs every 20 seconds; browser popups are checked while the page is open. Aide AI may create reminders and mark them complete, but cannot list, edit, or delete them. XiaoMi can manage reminders fully. Pausing or closing a task does not remove reminders.

## Studio workbench background

Settings → General → Appearance → Workbench background → Studio. Lightweight architectural light adapts to the theme without bundled video. Legacy whale preferences migrate to Studio; uploaded local media remains intact. Motion pauses in the background, while locked, or with reduced motion.

Panels, menus and tabs use short transitions. With the system’s Reduce Motion preference enabled, navigation and jumps to a chat message or document heading are immediate. The workbench also shortens or skips effects on constrained devices. Call, task and loading states remain visible through labels or icons.


## Current topic guides

See [workspace/source paths](workspace-paths.md), [knowledge search and history](knowledge-map.md), [native realtime voice calls](assistant-voice-call.md), [plugin lifecycle](plugin-protocol.md), and [maintenance/recovery](operations.md). These English guides describe current workflows; historical screenshots above retain their original dates.


[0.1.19 usage and migration](release-guide-0.1.19.md) · [Plugin entry points and first use](plugin-usage.md).


### Assistant delegation and Weather

An explicit request to look up live weather or read a workspace document authorizes delegation. When the assistant needs executor capabilities, it creates and starts an Aide session without repeatedly asking whether to forward the request. Results appear in the assistant conversation; existing approval rules still apply. Missing essential details, identity lock and tool failures are reported honestly.

When installed and enabled, the assistant calls the Weather tools directly and answers without creating an executor session. The separate MIT Weather plugin offers city/coordinate forecasts, explicit network-egress lookup and user-approved device location. A VPN/proxy or remote Aide host can make network location inaccurate. Device location requires a separate host-button click and system permission, with no continuous tracking. The source-code license is separate from third-party API/data terms. For phone callbacks, enable **Call this phone when a task finishes** in Settings → Assistant and voice → VoIP handset. Only Aide tasks newly delegated in the current phone call qualify. Hang up first; once the task actually completes with no pending approval or undelivered output, the assistant calls the original phone and reports its verified result. Failures also receive an honest status report. Retries of the same prompt and explicit continuations in that newly created task are followed to their final result; unrelated work is excluded. Direct weather queries and ordinary chat do not create background tasks, and historical tasks are never added retroactively.

Callback calls read the verified result and end after playback, with no task or approval tools. Missed, busy or failed calls are not automatically retried. Pending entries expire after 24 hours; cancel during the originating call or disable callbacks in settings. Keep Aide and the gateway running, the same workspace selected, and the workbench and assistant unlocked. Restarting does not replay an attempted call. “Voice report sent” confirms transmission to the phone, not that the user heard it clearly.

A completion callback reads the verified short result with the selected speech engine and ends after playback. It does not open another realtime model conversation. Ordinary incoming calls retain two-way assistant conversation.
