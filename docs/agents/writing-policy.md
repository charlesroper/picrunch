# Project writing policy

Extends `/root/.config/agent/writing-policy.md`. Apply every rule in the global policy, then apply the picrunch-specific rules below; this file overrides the global default only where a specific rule here conflicts.

## Surface-to-audience map

| Surface | Audience | Specialist |
| --- | --- | --- |
| `README.md`, release notes | **1. Coding-agent beginners** (readability floor above `<details>`), **2. Everyday CLI / web builders** (Quick start, Common tasks), **3. Power users / script & CI authors** (`<details>`, linked references) | `writing-well` (`technical-docs` + `web-content-design`); `ste-80` for install and flag specs; Stage 2 `style-guardian` |
| `docs/using-with-an-agent.md` | **Coding-agent beginners** needing copy-paste prompts and plain expectations (lives outside `skills/picrunch/` so `npx skills add` ships only agent instructions) | `writing-well` (`web-content-design` + `technical-docs`); Stage 2 `style-guardian` |
| `skills/picrunch/SKILL.md`, `references/*.md` | **Primary:** coding agents executing the skill. **Secondary:** human auditors checking download-consent and file-safety guardrails at a glance | `writing-for-agents` (and `SKILL-MECHANICS.md` for `SKILL.md`) |
| `CONTRIBUTING.md`, `docs/adr/`, `docs/research/` | Go contributors and maintainers (technical peers) | `ste-80` for procedures; `writing-well` for ADRs and research; Stage 2 `style-guardian` |
| `AGENTS.md`, `docs/agents/` | Engineering agents developing `picrunch` | `writing-for-agents` |
| CLI `-h`, stderr messages | Terminal users and coding agents | `ste-80`, `ux-microcopy` |

## Public-doc audience floor

Coding-agent beginners and everyday CLI users are co-equal in `README.md`, with coding-agent beginners setting the readability floor for everything visible without expanding `<details>`.

- **Assumed reader knowledge:** PNG, JPEG, GIF and SVG files; folders; file sizes (`KB`, `MB`); pasting a command or prompting a coding agent.
- **Ground in plain words on first use, or place inside `<details>` / linked references:** WebP, AVIF and JPEG XL; lossy vs lossless compression; palette quantisation; SSIMULACRA2 and DSSIM; `PATH`, `XDG_CONFIG_HOME` and `WASM`; JSON manifests; internal glossary terms (`Lane`, `Variant`, `Indexed WebP`, `Byte budget`, `Catalogue`, `Run journal`).
- **Lead with user file outcomes:** explain what happens to the reader's files before introducing flags; translate Agent Briefs and flag details into the disclosure tier below rather than copying them into `README.md`.

## Progressive disclosure (Bite, Snack, Meal)

- **Bite (Overview, Modes table):** plain format names (`JPEG`, `WebP`, `AVIF`, `PNG`) and one scannable user outcome per row.
- **Snack (Quick start, Common tasks):** one short, task-first sentence per example command (eg *"Fit each image within a file-size ceiling (eg 150KB):"*). Under *Use with a coding agent*, keep one inline prompt and link to `docs/using-with-an-agent.md`.
- **Meal (`<details>`, `docs/using-with-an-agent.md`, `skills/picrunch/references/`):** multi-task agent prompts in `docs/using-with-an-agent.md`; unit grammars, encoder behaviour, flag combinations and Manifest fields (`max_bytes`, `budget_exceeded`, `target_missed`, `metric_tool`) in `<details>` or references.

## Repo terminology and casing

- Follow `GLOSSARY.md` terms and avoided-synonym bans everywhere (eg use *file-size ceiling* or **Byte budget**, never *target size*, *size cap* or *file-size limit*).
- In `README.md`, surface only reader-useful glossary terms (**Optimised output**, **Variant**, **Manifest**, **Mode**, **Byte budget**) grounded on first use; keep internal pipeline terms (`Lane`, `Indexed WebP`, `Catalogue`, `Run journal`) in `<details>`, `SKILL.md` references and engineering docs.
- Keep uppercase format names (`PNG`, `JPEG`, `WebP`, `AVIF`, `GIF`, `SVG`, `ICO`) consistent across public docs (overrides Guardian lowercase `jpeg`/`gif` for consistency with existing repo copy).

## Completion criteria

A doc change is complete when:

1. Every surface in the map above affected by the change is updated in the same commit (`docs/using-with-an-agent.md` whenever a major user-facing Mode or capability lands).
2. Every term visible above `<details>` in `README.md` or `docs/using-with-an-agent.md` either belongs to the assumed-knowledge list or is grounded on first use.
3. Destructive-action warnings (such as `-in-place` overwriting originals) sit directly above the affected step.
4. Every newly added or edited human-facing prose section passed the global policy's Stage 2 `style-guardian` lookup gate.
