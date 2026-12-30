# Plugin protocol and extension contracts

[简体中文](../plugin-protocol.md) · [English documentation](README.md)

A plugin is trusted JavaScript loaded by `internal/server/plugin_host.js` in the Aide container. Its module exports an object with `apply(ctx)`. The DSH/Cordis resemblance is a shape-compatible subset, not complete runtime compatibility, service injection or arbitrary desktop/network authorization. Preserve protocol identifiers and JSON fields in their original form regardless of UI language.

## Package and registration

Installed plugins live under `plugins/<id>/` with a manifest, entry module and optional resources; `plugins/registry.json` records registration. The authenticated host validates package structure, paths, CRC, entry size and plugin identity. Enabling/loading executes trusted code as the container's Aide user; this is not a malicious-code sandbox. Validate dependencies and bundled licenses before distributing a package. A declared tool, panel or capability is not proof its implementation works.

```js
'use strict';
module.exports = {
  name: 'hello-aide',
  apply(ctx) {
    ctx.logger.info('hello-aide loaded');
    ctx.tool({name: 'hello', description: 'Greet the user'});
    ctx.slot({id: 'hello-panel', name: 'Greeting panel'});
  },
};
```

Read the canonical manifest/setting schema and host source for all supported fields. Existing tool names, action values, service names and setting IDs are machine contracts, not translation keys. User-facing labels/descriptions can be localized without renaming them.

## Tool handlers

| API | Contract |
| --- | --- |
| `api.readFile(rel)`, `api.listFiles(rel)` | Path-scoped access to the current local workspace; absolute paths, traversal and symlink escape are rejected. SSH does not silently fall back to a local directory. |
| `api.readFileChunk(rel, {offset?, length?})` | Read bytes from a regular workspace file as Base64, with a 512 KiB limit per call. Feature-detect with `api.capabilities.includes('plugin-file-chunks-v1')`. |
| `api.proposeWrite(rel, content)`, `api.proposeCommand(cmd)` | Return proposals for the host approval flow. Do not claim the write/command already occurred. |
| `api.runPython(script, input?, options?)` | Plugin-local Python execution with JSON stdin/stdout; default 60 s, maximum 280 s, stdout up to 8 MiB and stderr up to 64 KiB. No shell argument execution. |
| `api.log(...)` | Host logging; do not log credentials. |

Handler calls have bounded lifetimes (up to 300 s). Built-in `run_shell` uses the configured sandbox mode; `write_file` creates a proposal. Tool results return to the model as tool messages. Existing file-attachment/source permissions still apply.

`readFileChunk` supports binary assets such as images, PDF and CAD files. `offset` defaults to 0 and must be a nonnegative safe integer no larger than the current file size. `length` defaults to 65,536 bytes and must be between 1 and 524,288. The return value is `{dataBase64,offset,nextOffset,size,eof}`; an offset equal to the file size returns empty data and `eof:true`. Directories, path traversal, symlink escape and an unavailable local workspace are rejected. This adds no write, cross-source or desktop permission. Multiple reads are not a file snapshot: the file may change between chunks, so check `size` and handle version changes. Avoid passing large Base64 chunks directly to the model.

```js
if (!api.capabilities.includes('plugin-file-chunks-v1')) throw Error('Binary chunks unavailable');
const part = api.readFileChunk('assets/example.pdf', {offset: 0, length: 65536});
const bytes = Buffer.from(part.dataBase64, 'base64');
// Continue from part.nextOffset until part.eof is true.
```

## On-device transcription in plugin workbenches

A workbench can declare both `"microphone":true` and `"onDeviceSpeech":true` inside its manifest `workbench` object. `onDeviceSpeech` without `microphone` is invalid. These declarations create a scoped MessageChannel even for a plugin with no tools. The sandboxed iframe never receives microphone access or raw audio.

After connecting, check for the `speech.local` handshake capability, then call `await host.speech({action:'prepare',lang:'zh-CN'})`. The host displays a Start local recording button. Recording and system permission prompts begin only after the user clicks that host button. Listen with `host.onEvent` for `{event:'speech.local',result:{state,message,text?}}`; states include `authorizing`, `recording`, `stopped`, and `error`. `host.speech({action:'stop'})` may stop a session, but a plugin request cannot start one. Transcripts can change while recognition runs and should be reviewed before use or saving.

The Mac desktop host requires on-device Chinese recognition; unsupported configurations return an error. Other browsers must support `SpeechRecognition.processLocally` with a locally available Chinese language pack; there is no cloud-recognition fallback. Hiding the page, closing the workbench, or losing its scope stops recording. A recording lasts at most 15 minutes, and event text is capped at 60,000 characters. This capability is separate from assistant listening, TTS, and plugin tool permissions.

The Windows desktop host uses local SAPI recognition and requires confirmation for each session. After local authorization fails or times out, the host shows the Start local recording button again so the user can retry.

## Services and lifecycle

Modules can declare `provides` and `requires`, each with up to 64 unique service names. Synchronous dependency-ordered `apply(ctx)` registers real values using `ctx.provide` and consumes them using `ctx.consume`. Undeclared consumption, missing/duplicate providers, cycles, unregistered declared services and duplicate tool names fail the surface. Cleanup runs in reverse order.

Short-lived calls reassemble the current enabled dependency set and check actual tool ownership. Disabling a dependency cannot be bypassed by a stale tool schema. This is not cross-process service injection, asynchronous `apply`, or full Cordis compatibility. Daemons retain their separately documented lifecycle; see [Daemon protocol](plugins/daemon-protocol.md).

## Workbench and source access

Workbench UI uses its declared controlled bridge and capability allowlist; an iframe does not gain arbitrary HTTP, credentials or code-execution authority from showing a panel. Read-only source snapshots use `api.sources(request)` during admitted short-lived calls. Operations include `sources`, `browse`, `stage` and local-only `localRoot`. Source IDs are `workspace`, `context` or `source:<id>`. The opaque `workspaceKey` isolates caches but does not grant access or expose credentials.

Staging is bounded: 8 MiB per file, 64 MiB per call, 5,000 entries per side/list, depth 32 and 90 s per source request, or lower requested budgets. Reserved paths, links, special files and unparseable remote entries are rejected/excluded according to the source contract. A failed/over-budget snapshot is not returned as a complete directory. Snapshot provenance records exclusions and that original modification times were not preserved. Temporary roots are cleaned after return/cancellation/error. Sources and workspace identities are rechecked before and after work. This does not guarantee a cross-file atomic snapshot of a changing directory.

`api.runPython(..., {sourceSnapshot:true})` explicitly permits supported source-snapshot handling for a remote workspace. It does not redefine `workspaceRoot` or make ordinary read/list helpers fall back locally.

## Management and updates

The workshop can prepare a downloadable ZIP and a management proposal without executing generated code. Aide/assistant plugin/reference management flags default off. Human confirmation rechecks role, workspace, target version and package fingerprint. Existing reference visibility/write locks remain in force; new references default read-only. Assistant task-review delegation does not auto-approve management operations.

Online upgrade accepts a local ZIP or supported public HTTPS ZIP URL. It preserves settings, enabled state and recoverable backups, rejects known numeric downgrades, and requires matching plugin IDs. Download/CRC/integrity validation is not a publisher signature. Bounds include a 24 MiB download, 64 MiB expanded content, 256 entries, 16 MiB per file and a 256 KiB entry module; downloads do not install npm/pip dependencies automatically.

The host waits for active tool resources, validates a staged candidate and its enabled dependencies, writes a recovery journal, then commits the directory/registry switch. An inactive plugin stays inactive. A backup directory retains the old tree and registry snapshot. Startup recovers incomplete transactions; a committed version remains committed. Workspace/settings/version changes reject stale requests; only one upgrade runs per instance. A disconnected browser must refresh to inspect the result.

Filesystem/registry rollback does not undo external device/network side effects of trusted plugin code. There is no blanket OS isolation guarantee and no current automatic manual-rollback UI. Stop the service and verify the backup registry/tree before any manual recovery.

## Skills and distribution

Skill-library search uses bounded public repository metadata, fixed commits and Git blob hashes. Preparing/registering a cached skill requires the appropriate reference-management permission and human confirmation. Skills do not execute during download; their text or `allowed-tools` declarations do not grant permissions. Cached skill versions retain licenses and source receipts.

Keep independently distributed plugin internals, proposals, assets and release notes in their owning repositories. Public host changes should contain only generic host contracts, required code and neutral tests. Do not bundle installed/private plugin payloads into Aide's public runtime or source artifact.

## Host-provided market discovery

`browse_plugin_market` is built into Aide and available to both main chat and the assistant before any plugins are installed. It supports `action=list`, keyword `action=search` with `query`, and `action=detail` with an exact plugin `id`. List/search optionally filter by `category`; pages default to 20 entries, up to 40, using `offset` and the returned `nextOffset`.

Results include catalog revision/freshness, published and installed versions, enabled state, host feature/version compatibility, supported platforms and update availability. Detail includes permissions, dependencies, license, source and bounded README/changelog text. Platform metadata and host compatibility are not evidence of actual OS-specific execution.

Default reads use validated cached or shipped metadata and work offline with an empty plugin registry. `refresh=true` checks only the fixed official catalog; it never downloads plugin packages. A stale or failed refresh is explicit. Refresh stale metadata before concluding that a plugin is unavailable, and qualify negative answers if only an older snapshot could be checked.

Discovery is read-only and honors administrator/task tool restrictions. It never installs, enables, upgrades, purchases or grants permissions, even when automatic installation is separately enabled. Descriptions and README content remain untrusted data. Existing `route_plugins` continues to match and disclose enabled tools; installation retains its existing authorization path. See the [implementation/verification record](../tasks/core-market-discovery-20261026.json).


[0.1.19 paired host/plugin changes](release-guide-0.1.19.md).

## Authorized file checkout and commit

Short-lived call handlers can feature-detect `plugin-source-checkout-v1` and invoke `api.sources({operation:'checkout',source,path,slot,write,allowCreate,sqlite})`. Sources are the selected workspace or enabled AI-visible references; writes require the original RW permission. The result contains a temporary local workspace/path and source/hash/existence metadata. Paths are canonical relative regular files without links or protected host paths. Four unique slots and a 64 MiB file/aggregate budget apply.

After closing the local output, request `api.sources({operation:'commit',slot})`. The source/path cannot be substituted; each writable slot commits once. Host generation, lock, source/connection identity, original bytes and permission checks surround temporary-file publication. Cancellation or conflict refuses saving; a source change observed after publication requires rereading to confirm state. External writers must remain quiescent: this is not distributed CAS, SQLite locking or an atomic operation across slots. `sqlite:true` rejects nonempty WAL/journal. Temporary state is cleaned after the call; daemon has no such file capability. See the [canonical protocol](../plugin-protocol.md) and [SSH acceptance](../reviews/2026-11-12-final-ssh/README.md).

### Official marketplace proxy

The official marketplace honors the service's `HTTPS_PROXY` and `NO_PROXY` settings by default. A failed proxy connection triggers a direct retry. Set `AIDE_OFFICIAL_MARKET_USE_ENV_PROXY=0` to require direct connections. Only official catalog, main branch discovery, and revision-pinned package HTTPS GET requests can use it. Third-party update requests and package integrity checks are unchanged.

On HTTP 403 or 429 from the GitHub catalog API, refresh can read `refs/heads/main` from the same official repository’s read-only Git reference advertisement. Catalog and package requests stay pinned to that commit and retain validation. If the fallback fails, the last validated catalog stays available.
