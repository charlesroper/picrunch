# Subcommand conventions

The shared shape every picrunch subcommand (`doctor`, `install`, `update`,
`uninstall`) follows, so a new subcommand inherits it instead of
re-deriving it. Per-subcommand detail lives in ADR 0001 ("Installer
contract (as built)", "Update contract (as built)") and ADR 0002
("Uninstall contract (as built)"); this file records only what they share.

## Report and exit codes

- One structured JSON document on stdout per run; diagnostics on stderr
  only. The main run, `doctor`, `install`, `update` and `uninstall`
  each emit exactly one document (usage errors emit none).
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
  untouched), `unavailable` (no downloadable source for this platform;
  fallback reported), `error`.
- The installer never runs a shell or package manager and never
  prompts. Downloads land only in the tool directory, by atomic rename,
  with version records merged into `installed.json` after the binaries.
  A tool resolved only from the system `PATH` is reported, never
  overwritten or downloaded over.
- Where a platform has no native source but the entry declares a WASM
  fallback, `install`/`update` download the bare `<tool>.wasm` asset
  from the `charlesroper/picrunch` release instead (native source wins
  where present). Single exception to the system-`PATH` rule: a
  recorded `cjpeg.wasm` present in the tool directory is
  picrunch-managed on `update` even when a stock `cjpeg` resolves from
  the system `PATH`; every other tool resolved from PATH (including a
  recorded `.wasm` tool whose effective resolution is the system copy,
  and a recorded native tool whose tool-dir file is gone) stays
  `system-managed`.

## Uninstall-shaped subcommand (`uninstall`)

- Bare `uninstall` (no names, no `-all`) is a usage error: usage on
  stderr, exit 1, nothing removed. `-all` combined with names is the
  same usage error; removal is destructive, so a run either names tools
  or opts into every record.
- Each install/update record carries an optional `files` list of the
  basenames written into the tool directory (binary, `.wasm` module,
  companion libraries). Named tools and `-all` delete only those
  basenames inside the tool directory, ignore files already gone, and
  drop the records by atomic write. Legacy records without `files` fall
  back to the catalogued filenames for the platform; archive-scanned
  companions (Windows `vipsthumbnail` DLLs) are not recoverable from
  those records. A named recorded tool always has its record cleared,
  even when its files are already gone; only a tool with no record that
  resolves from the system `PATH` is `system-managed`.
- Status words: `uninstalled`, `system-managed`, `error`. A named tool
  with no record that resolves only from the system `PATH` is
  `system-managed` with its path, never deleted. Unknown names reject
  the whole request (exit 1) before anything is removed. Exit 0 when
  every requested tool is `uninstalled`, 2 when any is `system-managed`
  or `error`.

## Adding a subcommand

- Reuse the shared scaffolding (shared runner, unknown-name
  rejection, records loading/reporting in `toolmanager.go`); extend
  `runToolSubcommand` / `toolManager` rather than cloning per subcommand.
- Record the as-built contract in ADR 0001 (or its successor) in the
  same commit, and point the AGENTS.md Codebase section at it.
