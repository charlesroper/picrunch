# Project writing policy

**Extends — does not replace — `/root/.config/agent/writing-policy.md`.** Follow every rule in the global writing policy (section routing across `writing-well`, `ste-80` and `writing-for-agents`, the Stage 2 `style-guardian` sub-editor gate with `lookup.py`, and its readiness checks), then apply the picrunch-specific additions below. Only where a specific rule here conflicts with the global default does this file override it.

Applies to user-facing docs in this repo (`README.md`, `CONTRIBUTING.md`, release notes and guides). `SKILL.md` and `docs/agents/` remain routed to `writing-for-agents` per the global policy.

## Audience

Write for **beginners installing a skill in a coding agent** alongside CLI users who want smaller web images without learning encoder internals.

- Assume zero prior knowledge of codecs, colour quantisation, perceptual metrics or JSON manifests unless grounded earlier on the page.
- Explain what happens to a user's files (and what they can ask their agent) before introducing flags or low-level mechanics.
- Never paste an Agent Brief, PR summary or flag dump into `README.md`.

## Progressive disclosure (Bite, Snack, Meal)

Match the depth of the section you edit:

- **Overview and Modes table (`Bite`):** use plain format names (`JPEG`, `WebP`, `AVIF`, `PNG`) and one scannable user outcome per row. Do not introduce unexplained glossary terms (`Indexed WebP`, `Lane`, `Manifest` field names) here.
- **Common tasks bullets (`Snack`):** one short, task-first sentence per example command (eg *"Fit each image within a file-size ceiling (eg 150KB):"*). Keep unit syntax, flag conflicts, fallback rules and JSON fields out of top-level bullets.
- **Expandable `<details>` blocks and `skills/picrunch/references/` (`Meal`):** put unit grammars, encoder behaviour, flag combinations and Manifest field semantics (`max_bytes`, `budget_exceeded`, `target_missed`, `metric_tool`) here, keeping sentences within `ste-80` ceilings (<= 25 words for descriptions, <= 20 words for steps).

## Terminology and house style

- Respect `GLOSSARY.md` avoided synonyms (eg never write *target size*, *size cap* or *file-size limit* for **Byte budget**; use *file-size ceiling* or **Byte budget**). Introduce a glossary term in plain words the first time a reader meets it.
- Keep existing repo format casing (`PNG`, `JPEG`, `WebP`, `AVIF`, `GIF`, `SVG`, `ICO`) consistent across `README.md`.
- Run the Stage 2 `style-guardian` check (`lookup.py`) on every added or edited prose term: British English (`optimise`, `colour`, `licence`), `eg` without full points, no Oxford comma in simple lists, spaced en-dashes (` – `), and zero AI hype or filler (`writing-well` `tropes.md`).

## Per-update bar

Treat documentation with the same care as code on every feature or behaviour change:

1. Re-read the surrounding section before editing so new copy matches its rhythm, audience level and disclosure tier.
2. Place warnings (such as `-in-place` overwriting originals) directly above the step they affect.
3. Verify `TestBlackBoxHelpMatchesSkillDefinition` passes (`make check-fast`) whenever flags, subcommands, exit codes or tool names change.
