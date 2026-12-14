---
name: aide-task-strategy
description: Match Aide's task strategy and model settings to the user's goals for depth, speed, cost, and context. Use when the user asks which strategy or model to choose.
---

# Match Aide Settings to the Task

Choose from the settings Aide actually exposes in this workspace. Do not assume that Codex settings, provider names, context limits, or model identifiers are available in Aide.

1. Identify the requested result, expected rigor, deadline, privacy constraints, and tolerance for model/API cost.
2. Inspect only the strategy, model, provider, context-window, and execution/approval details actually visible in the current Aide session or configuration. Do not imply access to hidden account quotas, billing, or provider settings.
3. Recommend the smallest setting change that addresses the stated goal. Explain the expected trade-off and uncertainty; verify current pricing or availability from the provider's own source when it matters and an approved research tool is available.
4. Keep the current selection unless the user explicitly asks to change it. Never alter credentials, billing, provider endpoints, or workspace policies as an incidental optimization.
5. Recheck the selected settings before sending work that depends on them; distinguish a configured option from a verified successful request.

For routine tasks, avoid adding parallel agents, excessive context, or long output reservations without a reason. Follow any explicit model, strategy, cost, or no-delegation instruction from the user.
