## Agent skills

### Issue tracker

Closing a ticket: pass the checkbox gate in `docs/agents/issue-tracker.md` first. Issues are tracked in GitHub Issues for charlesroper/picrunch, via the `gh` CLI.

### Triage labels

Default canonical labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: root `GLOSSARY.md` + `docs/adr/`. See `docs/agents/domain.md`. Installer/update tickets: read ADR 0001's catalogue, Consequences and as-built installer contract before designing.

### Spec

Parent spec snapshot (#1): `docs/picrunch-spec-issue.md`. If the snapshot and GitHub issue #1 disagree, #1 wins.

### Codebase

Tool inventory (every encoder binary picrunch resolves): `catalogueOrder` / `toolRegistry` in `registry.go` (`commandRunner` seam, lazy `cjpeg` probe, `runDoctor`).

- Commit rules (strictly-smaller, manifest bytes), Lane racing & summary: `commitNew()` / `commitOrKeep()` / `commitAVIF()` / `summarizeRun()` in `pipeline.go`; AVIF-vs-WebP: `encodePhotoModern()`; perceptual search & quality presets: `perceptualSession` in `perceptual.go`.
- Handlers per format: `formatSpecs` (`handlePNG`, `handleJPEG`, `handleGIF`, `handleSVG`) in `pipeline.go`; ICO parsing and `handleICO` in `ico.go`.
- Tests: black-box harness in `blackbox_test.go` with fake tools in `testdata/fake/`; binary builds are content-hash cached across `go test` invocations (`blackboxCacheDir`), so batch targeted runs in one `-run 'A|B'` for the remaining compile cost. Real-encoder integration (system PATH, skips when a tool is absent): `realencoder_test.go`. Installer tests (fake release server via `PICRUNCH_API_BASE`, live oxipng gated on `PICRUNCH_LIVE_INSTALL=1`): `install_test.go`.
- Installer/updater: `runInstall()` / `runUpdate()` / `toolManager` / frozen `catalogue` in `toolmanager.go`; user tool dir tier in `toolDirs()` (`registry.go`); contract (env, records, exit codes, format-cell decision) in ADR 0001, "Installer contract (as built)" and "Update contract (as built)". Shared subcommand conventions (report shape, exit codes, status words): `docs/agents/subcommand-conventions.md`.
- Output collisions: `plannedTargets()` / `collisionErrors()` preflight in `pipeline.go` (before processing, also under `-dry-run`).
- Release: `./release.sh [version]` (contract in its header) builds the committed binaries in `skills/picrunch/`; they must be regenerated whenever Go source changes, and CI's `release` job fails unless a rebuild is byte-identical. Between releases, pass the currently stamped version (do not bump or tag unless asked to cut a release; when cutting one in `0.x`, bump patch for fixes and minor for new features). Tests: `release_test.go` behind build tag `release`; run `make check-release` locally.
- Installable skill and docs: the agent definition is `skills/picrunch/SKILL.md`, beside the release binaries; human install/build notes are in `README.md`. `TestBlackBoxHelpMatchesSkillDefinition` guards the definition's flags, subcommands, tool names and exit codes against `-h`.
- Checks: `make check` before committing; on the phone `make check-fast` is the local gate and full `make check` runs in CI. A pre-push hook runs `check-fast`; enable it once per clone with `git config core.hooksPath .githooks`. When adding or removing files, sync the Codebase pointers above in the same commit.
- Test parallelism: black-box/install/unit tests call `t.Parallel()` (per-test harness isolation); do not parallelize `TestBlackBoxDoctorUsesToolDirOverride` (mutates `bin/` beside the shared cached binary) or the real-encoder suites.
