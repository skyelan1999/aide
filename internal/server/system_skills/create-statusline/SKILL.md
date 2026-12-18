---
name: aide-status-indicators
description: Design or implement a compact status indicator for the Aide interface. Use when a user asks to surface task, provider, or service state in the workbench.
---

# Aide Status Indicators

Aide does not implement the Codex CLI MCP statusline protocol. Do not claim that a Codex `statusline` entrypoint can run in Aide. For an Aide-native indicator:

1. Ask what state is useful, where it belongs, how often it changes, and whether the user needs an action or only a reading.
2. Inspect the current footer, task trajectory, and workbench. Read `docs/plugin-protocol.md` and the relevant implementation to determine whether the requested surface is exposed by the current plugin contract.
3. Reuse an existing Aide status component when it already represents the same state. If the plugin contract has no suitable surface, explain that a core UI change is required; a Skill alone cannot add UI. For requested code changes, follow the current plugin or core contract and its lifecycle and permission checks.
4. Show a short label, a clear unavailable/stale state, and an accessible name. Bound refresh frequency and response size.
5. Exclude prompts, file contents, credentials, access tokens, and other private state. Never invoke a provider, MCP tool, or external endpoint just to render a status indicator.

Before implementation, describe the displayed fields, source, refresh behavior, and failure state. Do not silently change global model settings, start background polling, or install a plugin.
