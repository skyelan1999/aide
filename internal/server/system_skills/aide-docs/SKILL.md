---
name: aide-docs
description: Answer questions about Aide using the project's maintained documentation and version-specific evidence. Use when someone asks how Aide works, is configured, or is developed.
---

# Aide Documentation

Use Aide's own documentation for Aide questions. Do not substitute OpenAI, Codex, or another project's documentation for Aide behavior.

1. When the current workspace is the Aide repository, start at `README.md` or `README.en.md`, then use `docs/README.md` as the documentation map and `docs/INDEX.md` to locate the relevant page. Read the specific user, feature, architecture, API, installation, or development guide; the index is navigation, not evidence by itself.
2. Check dates, source baselines, and version scope on the page. A local checkout, current `main`, the public GitHub Pages site, a GitHub Release, and an installed Aide build can differ. Do not present a source feature as available in a release or local installation without matching version evidence.
3. For questions about current implementation, compare the relevant documentation with the current source and, where useful, the closest existing tests. Distinguish documented behavior, code behavior, executed verification, historical receipts, and inference. Call out a contradiction instead of silently treating one as proof of the others.
4. When the Aide repository is not available in the workspace, or the user asks about the current public version, consult only the official Aide project repository or its linked site. Use `web_search` only if it is exposed and configured; open the actual official page with an available, approved browser tool. A failed or unconfigured search is not evidence that documentation does not exist.
5. Cite the exact local file path or public URL actually read. Keep quotations brief. Never invent a page, feature, version, commit, link, or verification result. If the needed document or source is unavailable, say what remains unverified and ask for the missing material only when it blocks the answer.
6. When updating Aide documentation, follow `docs/documentation-map.md` and `docs/agent/WORKFLOW.md`. Keep historical evidence dated and intact; update `docs/INDEX.md` only when a document under `docs/` is added, removed, renamed, or retitled.

The public Aide project identifies its versioned repository as the source for the documentation set. A public website or repository page still needs to be checked for accessibility and version before describing it as current.
