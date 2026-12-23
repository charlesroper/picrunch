## Agent skills

### Issue tracker

Closing a ticket: pass the checkbox gate in `docs/agents/issue-tracker.md` first. Issues are tracked in GitHub Issues for charlesroper/picrunch, via the `gh` CLI. `implement next`: the frontier on the parent spec — open sub-issues with no open blockers, in map order; never the spec issue itself.

### Triage labels

Default canonical labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: root `GLOSSARY.md` + `docs/adr/`. See `docs/agents/domain.md`. Installer/update/uninstall/WASM tickets: read `docs/adr/0001-downloadable-tool-catalogue.md` (catalogue & as-built contracts), `docs/adr/0002-wasm-baseline-toolset.md` (WASM baseline & `uninstall`) and `docs/adr/0003-pure-go-archive-decompression.md` (pure-Go archive decompression) before designing.

### Spec

Parent spec snapshot (#1): `docs/picrunch-spec-issue.md`. If the snapshot and GitHub issue #1 disagree, #1 wins.

### Codebase

- CLI entry & config: `main.go`.
- Tool inventory, lookup tiers & `doctor`: `registry.go`. WASM (`<tool>.wasm`) fallback execution: `wasm.go`.
- Wazero runner & lookup tests: `wasm_test.go` (tiny WASI fixture in `testdata/wasmfixture/`).
- WASI module builds (pinned MozJPEG/pngquant/libavif+aom/dssim/gifsicle/icoutils → `cjpeg.wasm`/`jpegtran.wasm`/`pngquant.wasm`/`avifenc.wasm`/`avifdec.wasm`/`dssim.wasm`/`gifsicle.wasm`/`icotool.wasm` release assets + smoke, all 8 wired into `catalogue` in `toolmanager.go`; Rust crates pinned in `.github/workflows/pngquant.Cargo.lock` and `.github/workflows/dssim.Cargo.lock`): `.github/workflows/wasi.yml` (ADR 0002).
- Format pipeline, collision preflight, Lane racing & commit rules: `pipeline.go`.
- ICO framing: `ico.go`; perceptual search & presets: `perceptual.go`.
- Installer/updater & frozen Catalogue: `toolmanager.go` — before changing install/update/uninstall behaviour, read the installer/update contracts in ADR 0001, the WASM fallback and uninstall contracts in ADR 0002, pure-Go archive decompression in ADR 0003, and `docs/agents/subcommand-conventions.md`.
- Tests: black-box harness in `blackbox_test.go` with fake tools in `testdata/fake/` (builds are content-hash cached, so batch targeted runs in one `-run 'A|B'`; omit tools by passing a filtered `allToolNames()` slice to `newHarness`). Real-encoder integration: `realencoder_test.go`. Installer tests (`PICRUNCH_API_BASE`, live oxipng via `PICRUNCH_LIVE_INSTALL=1`): `install_test.go`.
- Test parallelism: black-box/install/unit tests call `t.Parallel()`; do not parallelize `TestBlackBoxDoctorUsesToolDirOverride` (mutates `bin/` beside the shared cached binary), `TestLookToolNativeThenWasmPrecedence` (isolates `PATH` via `t.Setenv`), or the real-encoder suites.
- Release: `./release.sh [version]` (contract in its header) builds the committed binaries in `skills/picrunch/`; regenerate them once after the session's last production Go source change, including code-review fixes, then commit `skills/picrunch/` as its own final commit (after review fixes), and run `picrunch-<os>-<arch>` for the host arch if checking `doctor` locally. Between releases, pass the currently stamped version (do not bump or tag unless asked to cut a release; when cutting one in `0.x`, bump patch for fixes and minor for new features). Tests: `release_test.go` behind build tag `release`; run `make check-release` locally.
- Installable skill and docs: `skills/picrunch/SKILL.md` and `README.md`. `TestBlackBoxHelpMatchesSkillDefinition` guards flags, subcommands, tool names and exit codes against `-h`.
- Checks: run `make check-fast` locally on the phone (full `make check` runs real-encoder tests and belongs in CI on push). When adding, removing, or moving modules, sync Codebase pointers in `AGENTS.md`, `CODING_STANDARDS.md`, and `docs/agents/` in the same commit.
