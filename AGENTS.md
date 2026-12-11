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

Tool inventory (every encoder binary picrunch resolves): `discoverTools()` in `main.go`.

- Commit rules (strictly-smaller, manifest bytes): `commitNew()` / `commitOrKeep()` in `main.go`; AVIF-vs-WebP: `encodePhotoModern()`.
- Handlers per format: `handlePNG`, `handleJPEG`, `handleGIF`, `handleSVG`, `handleICO` in `main.go`.
- Tests: black-box harness in `blackbox_test.go` with fake tools in `testdata/fake/`; binary builds are content-hash cached across `go test` invocations (`blackboxCacheDir`), so batch targeted runs in one `-run 'A|B'` for the remaining compile cost. Real-encoder integration (system PATH, skips when a tool is absent): `realencoder_test.go`. Installer tests (fake release server via `PICRUNCH_API_BASE`, live oxipng gated on `PICRUNCH_LIVE_INSTALL=1`): `install_test.go`.
- Installer/updater: `runInstall()` / `runUpdate()` / frozen `catalogue` in `main.go`; user tool dir tier in `toolDirs()`; contract (env, records, exit codes, format-cell decision) in ADR 0001, "Installer contract (as built)" and "Update contract (as built)". Shared subcommand conventions (report shape, exit codes, status words): `docs/agents/subcommand-conventions.md`.
- Output collisions: `plannedTargets()` / `collisionErrors()` preflight in `main.go` (before processing, also under `-dry-run`).
- Release: `./release.sh [version]` cross-compiles the five platform binaries into `skills/picrunch/` (the skill folder), stamps `main.version` from the git tag, and regenerates `checksums.txt` there; it refuses a dirty tree (skill output excluded) and any Go other than the exact `toolchain` pin in `go.mod`. CI's `release` job extracts the stamped version from the committed linux binary's `doctor`, rebuilds, and fails unless the rebuild is byte-identical. Tests: `release_test.go` behind build tag `release` (excluded from default `make check` — slow cross-compiles on the maintainer's phone; run `make check-release` locally, CI release job runs them). Committed binaries in `skills/picrunch/` must be regenerated whenever Go source changes.
- Installable skill and docs: the agent definition is `skills/picrunch/SKILL.md`, beside the release binaries; human install/build notes are in `README.md`. `TestBlackBoxHelpMatchesSkillDefinition` guards the definition's flags, subcommands, tool names and exit codes against `-h`.
- Checks: `make check` (gofmt, glossary-term guard, vet, tests) before committing; on the phone `make check-fast` (`-short`, real-encoder suite skipped) is the local gate and full `make check` runs in CI. When adding or removing files, sync the Codebase pointers above in the same commit.
- Test parallelism: black-box/install/unit tests call `t.Parallel()` (per-test harness isolation); do not parallelize `TestBlackBoxDoctorUsesToolDirOverride` (mutates `bin/` beside the shared cached binary) or the real-encoder suites.
