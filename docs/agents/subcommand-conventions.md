# Subcommand conventions

The shared shape every picrunch subcommand (`doctor`, `install`, `update`)
follows, so a new subcommand inherits it instead of re-deriving it.
Per-subcommand detail lives in ADR 0001 ("Installer contract (as built)",
"Update contract (as built)"); this file records only what they share.

## Report and exit codes

- One structured JSON document on stdout per run; diagnostics on stderr
  only. The main run, `doctor`, `install` and `update` each emit exactly
  one document.
- Exit 0: everything requested succeeded, including `picrunch -h` help.
  Exit 1: usage/fatal (unknown tool name, unreadable version records,
  `install`/`update` `-h`). Exit 2: partial (some tools succeeded, some
  reported `error`, `unavailable` or `system-managed`).
- An unknown tool name rejects the whole request before anything
  changes and exits 1; known names in the same request are reported
  blocked, never half-applied.

## Installer-shaped subcommands (`install`, `update`)

- Per-tool outcomes are independent: one tool failing never stops the
  others. Each outcome carries `tool`, `status` and, as applicable,
  `version`, `asset`, `path`, `fallback` or `error`.
- Status words: `installed` (fetched), `current` (already latest, left
  untouched), `updated` (recorded tool replaced), `system-managed`
  (resolved only from the system `PATH`; guidance reported, files
  untouched), `unavailable` (no prebuilt for this platform; fallback
  reported), `error`.
- The installer never runs a shell or package manager and never
  prompts. Downloads land only in the tool directory, by atomic rename,
  with version records merged into `installed.json` after the binaries.
  A tool resolved only from the system `PATH` is reported, never
  overwritten or downloaded over.

## Adding a subcommand

- Reuse the shared scaffolding (shared runner, unknown-name
  rejection, records loading/reporting in `toolmanager.go`); extend
  `runToolSubcommand` / `toolManager` rather than cloning per subcommand.
- Record the as-built contract in ADR 0001 (or its successor) in the
  same commit, and point the AGENTS.md Codebase section at it.
