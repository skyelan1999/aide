# Evolvable Personality: Persisted Triggers & Safe Fine-tuning

> Version: 0.11.0-RC1 · Branch: feature/permission-panel · Refs: #29 encryption / #31 data layering / #33 identity core
> Code: `internal/server/personality_evolution.go`, `personality_detail.go`, `persona.go`, `workflow.go`, `server.go`, `debug.go`

## 1. Aide: explicit refinement preserves the existing prompt

Aide's persona affects regular chat only. Existing prompts and enabled states survive upgrades. Only initial default setup or an explicit reset uses the new default. Chat count, time, and context compaction do not rewrite the persona, and ordinary edits do not call a model.

**Refine now** sends only the current prompt and its remaining character budget to the configured model. No chat, memory, analytics, or tools are included. The server accepts up to four single-line additions of at most 180 characters each. It keeps the original text and appends useful habits under an explicit section that cannot override the original, the current user request, or permissions. Missing, malformed, duplicate, or oversized results leave the original untouched and do not increment the refinement count. Manual saves and applied refinements share a 4,000-Unicode-character cap; older settings are not silently clipped.

## 2. Xiaomi: separate, unchanged evolution

Xiaomi retains its own count/time and manual triggers: every 15 valid interactions, or past 72 hours with at least five accumulated interactions. It uses its existing voice and assistant-session sampling. Fewer than five sample lines skip evolution. The existing identity, similarity, and length guards continue to apply.

## 3. Audit and persistence

Attempt metadata and rollback history use `config/personality-state.json`. When writable, the `audit/personality-audit.jsonl` append log records timing, triggers, lengths and results.

## 4. Rollback & Caps

- before adopting, the old prompt is pushed onto a rollback stack keeping the latest **5** versions;
- endpoints: `POST /api/personality/rollback` (restore previous), `POST /api/personality/reset` (restore default and clear history);
- both evolutions count and prompt length have hard caps to prevent long-term drift.

## 5. Security Ownership

- **aide personality**: plaintext in `config/settings.json` `personalities` (work-oriented, no password);
- **xiaomi personality**: encrypted in `data/assistant/` (voice-history envelope, per #29/#31);
- the trigger state file `config/personality-state.json` is plaintext runtime state and contains no sensitive conversation content.

## 6. Evolution Decision Flow

This diagram describes the separate Xiaomi evolution flow.

Model requests must load the API key from the encrypted vault into the per-request settings snapshot. Manual evolution, background evolution, and Xiaomi voice profiling follow this rule; a locked vault returns an explicit unlock error. If voice profiling fails, the editable draft remains available and the model error is shown to the user.

```mermaid
flowchart TD
    A[Interaction event] --> B{Trigger reached?}
    B -- No --> Z[Count++ & persist]
    B -- Yes --> C[Sample in background]
    C --> D{Sample >= 5 lines?}
    D -- No --> E[Audit: insufficient_sample]
    D -- Yes --> F[Model rewrites prompt]
    F --> G{Non-empty & <=4000?}
    G -- No --> H[Audit: rejected]
    G -- Yes --> I{Identity anchors kept?}
    I -- No --> H
    I -- Yes --> J{Similarity < 0.9?}
    J -- No --> K[Audit: unchanged, not counted]
    J -- Yes --> L{Length ok for mode?}
    L -- No --> H
    L -- Yes --> M[Adopt: push old to rollback, evolutions++]
    M --> N[Audit: success & persist]
```
