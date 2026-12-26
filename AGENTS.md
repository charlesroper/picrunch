## Agent skills

### Issue tracker

Closing a ticket: pass the checkbox gate in `docs/agents/issue-tracker.md` first. Issues are tracked in GitHub Issues for charlesroper/picrunch, via the `gh` CLI. `implement next`: the frontier on the parent spec — open sub-issues with no open blockers, in map order; never the spec issue itself.

### Triage labels

Default canonical labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: root `GLOSSARY.md` + `docs/adr/`. See `docs/agents/domain.md`. Installer/update/uninstall/WASM tickets: read `docs/adr/0001-downloadable-tool-catalogue.md` (catalogue & as-built contracts), `docs/adr/0002-wasm-baseline-toolset.md` (WASM baseline & `uninstall`), `docs/adr/0003-pure-go-archive-decompression.md` (pure-Go archive decompression) and `docs/adr/0005-wazy-wasm-runtime.md` (WASM runtime) before designing. Release/packaging/installer-script tickets: read `docs/adr/0004-release-distribution-and-packaging.md`.

### Writing policy

Before editing user-facing docs (`README.md`, `docs/using-with-an-agent.md`, `CONTRIBUTING.md`, release notes or guides), read both the global writing policy (`/root/.config/agent/writing-policy.md`) and `docs/agents/writing-policy.md`. The repo file extends — never replaces — the global policy with picrunch's surface-to-audience map (coding-agent beginners as the `README.md` readability floor), knowledge floor and progressive-disclosure rules.

### Spec

Parent spec snapshot (#1): `docs/picrunch-spec-issue.md`. If the snapshot and GitHub issue #1 disagree, #1 wins.

### Codebase

- CLI entry & config: `main.go`.
- Tool inventory, lookup tiers & `doctor`: `registry.go`. WASM (`<tool>.wasm`) fallback execution: `wasm.go`.
- Wazy runner & lookup tests: `wasm_test.go` (tiny WASI fixture in `testdata/wasmfixture/`).
- WASI module builds (pinned MozJPEG/pngquant/libavif+aom/dssim/gifsicle/icoutils → `cjpeg.wasm`/`jpegtran.wasm`/`pngquant.wasm`/`avifenc.wasm`/`avifdec.wasm`/`dssim.wasm`/`gifsicle.wasm`/`icotool.wasm` release assets + smoke, all 8 wired into `catalogue` in `toolmanager.go`; Rust crates pinned in `.github/workflows/pngquant.Cargo.lock` and `.github/workflows/dssim.Cargo.lock`): `.github/workflows/wasi.yml` (ADR 0002).
- Format pipeline, collision preflight, Lane racing & commit rules: `pipeline.go`.
- Staging-dir advisory locking, startup sweep & atomic commit: `staging.go`, `staging_unix.go`, `staging_windows.go` (`staging_test.go`).
- ICO framing: `ico.go`; perceptual search & presets: `perceptual.go`.
- Installer/updater & frozen Catalogue: `toolmanager.go` — before changing install/update/uninstall behaviour, read the installer/update contracts in ADR 0001, the WASM fallback and uninstall contracts in ADR 0002, pure-Go archive decompression in ADR 0003, and `docs/agents/subcommand-conventions.md`.
- Tests: black-box harness in `blackbox_test.go` with fake tools in `testdata/fake/` (builds are content-hash cached, so batch targeted runs in one `-run 'A|B'`; omit tools by passing a filtered `allToolNames()` slice to `newHarness`). Real-encoder integration: `realencoder_test.go`. Installer tests (`PICRUNCH_API_BASE`, live oxipng via `PICRUNCH_LIVE_INSTALL=1`): `install_test.go`. Shell installer offline tests (`PICRUNCH_DOWNLOAD_BASE`, `PICRUNCH_INSTALL_DIR`, `PICRUNCH_VERSION`): `shell_installer_test.go`. Build-tagged benchmark suite & invariant gate (`-tags=bench`): `bench_test.go`, dispatched via `.github/workflows/bench.yml` (`workflow_dispatch` only, `amd64`/`arm64`, `bench-corpus-v1`).
- Test parallelism: black-box/install/unit tests call `t.Parallel()`; do not parallelize `TestBlackBoxDoctorUsesToolDirOverride` (mutates `bin/` beside the shared cached binary), `TestLookToolNativeThenWasmPrecedence` (isolates `PATH` via `t.Setenv`), or the real-encoder suites.
- Release & packaging: GoReleaser v2 config in `.goreleaser.yaml`, tag-push workflow in `.github/workflows/release.yml` (publishes five platform archives + `checksums.txt` with `release.mode: append`, coexisting with `.github/workflows/wasi.yml`'s `wasm-checksums.txt`), and user-local installers in `install.sh` / `install.ps1` (ADR 0004). Prebuilt binaries live on GitHub Releases, guarded by `TestBlackBoxHelpMatchesSkillDefinition`. CI validates `.goreleaser.yaml` and builds snapshot archives on every push and pull request.
- Installable skill and docs: `skills/picrunch/SKILL.md` (with `skills/picrunch/references/tools.md` and `skills/picrunch/references/manifest.md`), `README.md` and `CONTRIBUTING.md`. `TestBlackBoxHelpMatchesSkillDefinition` guards flags, subcommands, exit codes and `references/*.md` links in `SKILL.md`, and tool names across `SKILL.md` + `references/*.md` and `README.md`.
- Checks: run `make check-fast` locally on the phone (full `make check` runs real-encoder tests and belongs in CI on push). When the user explicitly asks for a push without tests, use `git push --no-verify` and rely on CI. When adding, removing, or moving modules, sync Codebase pointers in `AGENTS.md`, `CODING_STANDARDS.md`, and `docs/agents/` in the same commit.
