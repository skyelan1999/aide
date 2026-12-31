# Codex Bridge host lifecycle in the plugin

Issue: https://github.com/skyelan1999/aide/issues/615
Companion plugin: https://github.com/skyelan1999/aide-pkg-CodexBridge/pull/15

Codex Bridge 0.4.7 includes the ordered parallel tool handoff fix: [#1314](https://github.com/skyelan1999/aide/issues/1314), [PR #23](https://github.com/skyelan1999/aide-pkg-CodexBridge/pull/23) and [PR #24](https://github.com/skyelan1999/aide-pkg-CodexBridge/pull/24). The host source is pinned by commit and SHA256; plugin publication is tracked separately.

The pinned host source includes the model check and context reporting from [#1464](https://github.com/skyelan1999/aide/issues/1464) and [Codex Bridge PR #25](https://github.com/skyelan1999/aide-pkg-CodexBridge/pull/25). A reported model mismatch stops the turn before any tool handoff. When Codex provides valid usage, the bridge carries its context window as `usage.model_context_window`. The configured Aide window remains the local planning limit. The app-server turn accepts reasoning effort without a per-turn output-token limit.

## User flow

Start the updated full Aide bundle, enable Codex Bridge 0.4.7, then use Install,
Start, Stop, Uninstall and Generate key in its workbench. No separate manager
window, EXE download or pairing code is required on this path. Host Node.js 18+
and an installed, logged-in Codex CLI are still prerequisites. Copy the model
key into the Aide model provider explicitly; installation does not change the
active model, log into an account or grant arbitrary host execution.

Old Aide versions retain the plugin's standalone-manager compatibility flow.
An image-only update without the companion launcher does not bootstrap the
host service: use an updated full bundle. The capability reports unavailable
rather than silently running downloads or falling back to unrestricted commands.

## Model API address

The model provider needs a **Base URL ending in `/v1`**, plus the bridge model
API key obtained with **Generate key**. The default bridge port is **8787**:

| Client location | Base URL |
| --- | --- |
| Aide in Docker Desktop on macOS or Windows | `http://host.docker.internal:8787/v1` |
| Native Aide or another client on the same host | `http://127.0.0.1:8787/v1` |

Use the actual bridge `port` returned by the workbench status if installation
configuration changes it. The manager port **17888** (legacy **8788**) is a
separate control service; it is **not** the model Base URL. Linux Docker requires
an explicitly configured, reachable host address; do not substitute the
container's loopback address or expose the bridge to the LAN just to connect it.

Supported model routes are `GET /v1/models`, `POST /v1/chat/completions` (including
SSE) and `GET /v1/usage`, authenticated with `Authorization: Bearer <bridge API
key>`. Do not use the manager control token or a pairing code as that key. The
unauthenticated `GET /health` reports service/version only; a successful health
check does not prove model inference or account entitlement. For a default local
installation, `curl --noproxy '*' http://127.0.0.1:8787/health` checks that service
without sending a model request or reading a key.

The in-Aide workbench currently places the returned port in its status details;
the address table above supplies the provider configuration explicitly. No
provider configuration, secret, login or running service is changed by reading
this documentation.

## Packaging and startup

`docker/codex-host-source.json` pins a public source commit, SHA-256 and version.
Codex Bridge 0.4.6 disables native Codex execution surfaces and rejects unexpected
native item events. Aide receives and approves declared dynamic tool calls.
The bridge forwards reported token usage in the final streaming usage frame.
For tool handoffs it interrupts the Codex turn to collect available usage before
returning the tool to Aide; missing or invalid counters are omitted. See
https://github.com/skyelan1999/aide/issues/1296 and
https://github.com/skyelan1999/aide/issues/1298.

`scripts/build-codex-host.py` verifies the archive and builds six CGO-free native
binaries (Windows, macOS, Linux; x64 and ARM64). Each embeds the same-version
bridge payload. The runtime image carries these binaries, checksums, version
and license under `/opt/aide/host-components`. Build-time fetching is pinned;
installed users do not clone source or compile the manager.

Source builds use an independent `codex-host` Docker stage so editing `internal/`
does not re-download or recompile unchanged host components. The POSIX source
launcher prepares the pinned archive on the host before Docker starts and stages
it in `docker/host-sources/<sha256>.tar.gz` (ignored by Git, included in Docker
context). This avoids depending on BuildKit container access to GitHub when the
host can reach it. Host download cache lives under `.aide-data/build/host-sources`.
Every staged/cached/explicit archive is SHA-256 checked again; a corrupt staged
archive fails rather than silently changing source. A corrupt download cache is
replaced only after a fresh download passes the same check.

Direct Docker and native Windows source builds can use the same staged file.
Prepare it on a connected machine with
`python3 scripts/build-codex-host.py --prepare-only`, or use `--archive <path>`
with the exact pinned archive. This preparation mode needs no Go or Node and
creates no binaries. Windows native launchers acquire no new host Python
requirement: without a staged archive the existing container-side download path
remains, with a persistent verified source cache and at most three bounded
attempts. No TLS verification or source pin is disabled. A cold base-image
resolution may still contact its registry; offline source preparation does not
promise a fully offline first Docker build.


The existing launcher invokes `scripts/codex-host-control.cjs` using Node and
argument arrays. The helper resolves the selected image to an immutable ID,
extracts only the matching native binary and its metadata, checks SHA-256 and
starts it headlessly. The native Windows C++ launcher starts the Node helper inside its resident
host job. No PowerShell is used on the new Windows distribution path.

The manager listens on port 17888 (distinct from legacy port 8788). Windows and
macOS use loopback; Linux uses a verified local Docker bridge interface. It
publishes private connection metadata to the persistent data mount. Aide reads
that metadata without passing the control credential to the plugin frame.
Startup reuses a matching owned manager, replaces an authenticated older one,
and refuses an unverifiable existing service. The helper's stop action stops
only the authenticated manager and its owned bridge child. It never kills an
external bridge. Aide launcher failures produce a warning and do not prevent
the workbench from starting.

## Workbench boundary

Only enabled plugin ID `codex-bridge`, declaring
`workbench.hostComponent = "codex-bridge"`, receives capability
`host.component.codex-bridge`. The manual workbench method `host.component`
accepts exactly `{action}` from this fixed list:

- `status`, `install`, `start`, `stop`, `uninstall`, `key`
- `models`, `usage`

It has no arbitrary executable, URL, shell command or argument forwarding.
It uses existing workbench lock/scope/package/revision/expiry checks, replay
protection, single-flight execution and cancellation. Responses are checked
again against the current scope. No model tool receives this capability.
The HTTP client disables environment proxies and redirects. Bounded responses
are projected; only explicit manual `key` requests return the model credential,
which the workbench masks and clears on scope revocation or uninstall.
Remaining quota is derived from used percentage, not trusted as an independent
upstream claim. Missing or invalid quota is unavailable, not zero usage.

## Acceptance and remaining boundaries (2026-10-29)

- Companion plugin: 52 Node tests; Linux manager race tests and vet; six native
  binaries built from the pinned public archive, including Windows GUI binaries.
- Real Linux manager/bridge processes with a synthetic Codex CLI: install, key,
  start, models, stop, uninstall; running-install rejection; manager reuse.
- Chromium desktop and 390px English/dark workbench: all five controls exercised,
  masked key, download/pairing hidden, no horizontal overflow or page errors.
  This used a parent MessageChannel fixture, not a deployed production Aide.
- Aide authorization and transport tests cover allowed routes, invalid metadata,
  link rejection, replay, capability revocation, missing host and quota filtering.
- macOS ARM64 launcher acceptance: extracted the pinned binary from a disposable
  Docker image, started it headlessly, reused it, and stopped it. A UID 1000
  container read the private mounted metadata and authenticated to the host
  endpoint successfully. No production service was replaced.
- No actual Windows desktop run, real-account inference or full distribution
  install has been accepted yet. Cross-compilation is not Windows UI acceptance.
- Production 9999 is unchanged. Publishing the 0.4.0 market entry must wait for
  the companion Aide distribution; the public market remains 0.3.4 meanwhile.

Rollback: keep the previous full Aide bundle and image. Stop the authenticated
new helper before switching launchers. Bridge installation/key data are retained
unless the user explicitly chooses Uninstall; do not clean `.aide-data`.
