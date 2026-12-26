# Project writing policy

**Extends — does not replace — `/root/.config/agent/writing-policy.md`.** Follow every rule in the global writing policy (section routing across `writing-well`, `ste-80` and `writing-for-agents`, the Stage 2 `style-guardian` sub-editor gate with `lookup.py`, and its readiness checks), then apply the picrunch-specific additions below. Only where a specific rule here conflicts with the global default does this file override it.

## Surface-to-audience map

Match the audience, register and specialist to the file you edit:

| Surface | Intended audience | Register & specialist |
| --- | --- | --- |
| `README.md` and release notes | **1. Coding-agent beginners** (readability floor for top-level copy), **2. Everyday CLI / web builders** (Quick start and Common tasks), **3. Power users / script & CI authors** (`<details>` and linked references) | `writing-well` (`technical-docs` + `web-content-design`) for overview/tables/tasks; `ste-80` for install and flag specs; Stage 2 `style-guardian` |
| `docs/using-with-an-agent.md` | **Coding-agent beginners** looking for copy-paste prompts and plain expectations (kept outside `skills/picrunch/` so `npx skills add` never ships human prose into the skill package) | `writing-well` (`web-content-design` + `technical-docs`); Stage 2 `style-guardian` |
| `skills/picrunch/SKILL.md` and `references/*.md` | **Primary:** coding agents executing the skill (concise, deterministic, zero tutorial fluff). **Secondary:** human auditors skimming safety and consent guardrails before installing | `writing-for-agents`; keep safety, download-consent and original-file guardrails plain enough to verify at a glance |
| `CONTRIBUTING.md`, `docs/adr/`, `docs/research/` | Go contributors and maintainers (technical peers) | `ste-80` for procedures; `writing-well` for ADRs and research reports; Stage 2 `style-guardian` |
| `AGENTS.md` and `docs/agents/` | Engineering agents developing `picrunch` | `writing-for-agents` |
| CLI `-h` and stderr messages | Terminal users and coding agents | `ste-80` / `ux-microcopy` |

## Public-doc audience priorities and knowledge floor

In `README.md`, **coding-agent beginners** and **everyday CLI / web builders** are co-equal audiences, with coding-agent beginners setting the readability floor for everything visible without expanding `<details>`.

- **Assume they know:** PNG, JPEG, GIF and SVG as common image files; folders; file sizes (`KB`, `MB`); and how to paste a command or ask a coding agent to do a task.
- **Do not assume they know** (explain in plain words on first use, or keep inside `<details>` / references): WebP, AVIF and JPEG XL; lossy vs lossless compression; palette quantisation; SSIMULACRA2 and DSSIM; `PATH`, `XDG_CONFIG_HOME` and `WASM`; JSON manifests; and internal glossary terms (`Lane`, `Variant`, `Indexed WebP`, `Byte budget`, `Catalogue`, `Run journal`).
- Explain what happens to a user's files before introducing flags or low-level mechanics. Never paste an Agent Brief, PR summary or flag dump into `README.md`.

## Progressive disclosure (Bite, Snack, Meal)

Match the depth of the section you edit:

- **Overview and Modes table (`Bite`):** use plain format names (`JPEG`, `WebP`, `AVIF`, `PNG`) and one scannable user outcome per row. Keep internal pipeline terms and flag syntax out of top-level summaries.
- **Quick start and Common tasks (`Snack`):** one short, task-first sentence per example command (eg *"Fit each image within a file-size ceiling (eg 150KB):"*). Under *Use with a coding agent*, keep one inline example prompt and link to `docs/using-with-an-agent.md` rather than repeating agent prompts on every CLI bullet.
- **Expandable `<details>` blocks, `docs/using-with-an-agent.md` and `skills/picrunch/references/` (`Meal`):** put multi-task prompt examples in `docs/using-with-an-agent.md`, and unit grammars, encoder behaviour, flag combinations and Manifest field semantics (`max_bytes`, `budget_exceeded`, `target_missed`, `metric_tool`) in `<details>` or references, keeping operational prose within `ste-80` ceilings (<= 25 words for descriptions, <= 20 words for steps).

## Terminology and house style

- Honour `GLOSSARY.md` avoided-synonym bans everywhere (eg never write *target size*, *size cap* or *file-size limit* for **Byte budget**; use *file-size ceiling* or **Byte budget**).
- In `README.md`, surface only glossary terms that help the reader (always grounded in plain words on first mention, as with **Optimised output**, **Variant** and **Manifest**). Keep internal pipeline terms (`Lane`, `Indexed WebP`, `Catalogue`, `Run journal`) in `<details>`, `SKILL.md` references and engineering docs.
- Keep existing repo format casing (`PNG`, `JPEG`, `WebP`, `AVIF`, `GIF`, `SVG`, `ICO`) consistent across public docs.
- Run the Stage 2 `style-guardian` check (`lookup.py`) on every added or edited prose term: British English (`optimise`, `colour`, `licence`), `eg` without full points, no Oxford comma in simple lists, spaced en-dashes (` – `) and zero AI hype or filler (`writing-well` `tropes.md`).

## Per-update bar

Treat documentation with the same care as code on every feature or behaviour change:

1. Check every affected surface in the table above (`README.md`, `docs/using-with-an-agent.md` when a major user-facing Mode lands, `SKILL.md`, `references/*.md`, CLI `-h`).
2. Re-read the surrounding section before editing so new copy matches its rhythm, audience floor and disclosure tier.
3. Place warnings (such as `-in-place` overwriting originals) directly above the step they affect.
4. Verify `TestBlackBoxHelpMatchesSkillDefinition` passes (`make check-fast`) whenever flags, subcommands, exit codes or tool names change.
