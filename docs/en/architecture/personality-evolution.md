# Evolvable Personality: Persisted Triggers & Safe Fine-tuning

> Version: 0.11.0-RC1 · Branch: feature/permission-panel · Refs: #29 encryption / #31 data layering / #33 identity core
> Code: `internal/server/personality_evolution.go`, `personality_detail.go`, `persona.go`, `workflow.go`, `server.go`, `debug.go`

## 1. Explicit refinement preserves the existing prompt

Aide's persona affects regular chat only. Existing prompts and enabled states survive upgrades. Only initial default setup or an explicit reset uses the new default. The voice assistant has an independent persona. Chat count, voice input, time, and context compaction do not rewrite either persona, and ordinary edits do not call a model.

**Refine now** sends only the current prompt and its remaining character budget to the configured workspace model. No chat, memory, analytics, voice history, audio samples, or tools are included. The server accepts up to four single-line additions of at most 180 characters each. It keeps the original text and appends useful habits under an explicit section that cannot override the original, the current user request, or permissions. Missing, malformed, duplicate, or oversized results leave the original untouched and do not increment the refinement count. Manual saves and applied refinements share a 4,000-Unicode-character cap; older settings are not silently clipped.

## 2. Assistant persona and voice profiling are separate

The assistant default emphasizes listening, clarification, handoffs, useful nudges, and natural speech. Only the user's explicit **Refine now** click can trigger additive refinement. This is separate from the existing explicitly initiated voice profiling feature, which keeps its unlock/sample requirements and returns a draft for user review.

## 3. Audit and persistence

Attempt metadata and rollback history use `config/personality-state.json`. When writable, the `audit/personality-audit.jsonl` append log records timing, triggers, lengths and results.

## 4. Rollback & Caps

- before adopting, the old prompt is pushed onto a rollback stack keeping the latest **5** versions;
- endpoints: `POST /api/personality/rollback` (restore previous), `POST /api/personality/reset` (restore default and clear history);
- prompt length has a hard cap; only adopted additions increment the refinement count.

## 5. Security Ownership

- The two editable personality prompts use the existing `personalities` settings in `config/settings.json`; do not include sensitive personal information, credentials, or secrets. Manual refinement sends the current prompt to the workspace model.
- This does not read or change the separate encrypted persona-customization layer, voice history, or audio sample storage.
- `config/personality-state.json` stores attempt metadata and rollback history, not conversation history.

## 6. Adoption and concurrency

Configured model keys are read from the credential vault; a locked vault fails the request. Status and rollback history update only after validation and successful persistence. A draft whose underlying persona was updated during the model request is rejected as stale, without replacing the newer settings.
