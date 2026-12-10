## Agent skills

### Issue tracker

Issues are tracked in GitHub Issues for charlesroper/picrunch, via the `gh` CLI. See `docs/agents/issue-tracker.md`. Closing a ticket: pass its checkbox gate first.

### Triage labels

Default canonical labels: `needs-triage`, `needs-info`, `ready-for-agent`, `ready-for-human`, `wontfix`. See `docs/agents/triage-labels.md`.

### Domain docs

Single-context: root `GLOSSARY.md` + `docs/adr/`. See `docs/agents/domain.md`.

### Spec

Parent spec snapshot (#1): `docs/picrunch-spec-issue.md`. If the snapshot and GitHub issue #1 disagree, #1 wins.

### Codebase

Tool inventory (every encoder binary picrunch resolves): `discoverTools()` in `main.go`.

- Commit rules (strictly-smaller, manifest bytes): `commitNew()` / `commitOrKeep()` in `main.go`; AVIF-vs-WebP: `encodePhotoModern()`.
- Handlers per format: `handlePNG`, `handleJPEG`, `handleGIF`, `handleSVG`, `handleICO` in `main.go`.
- Tests: black-box harness in `blackbox_test.go` with fake tools in `testdata/fake/`; it rebuilds binaries per `go test` invocation, so batch targeted runs in one `-run 'A|B'`.
- Checks: `make check` (gofmt, vet, tests) before committing.
