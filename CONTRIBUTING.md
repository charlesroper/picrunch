# Contributing to picrunch

The source is Go, pinned to the `toolchain` line in `go.mod`. Review [CODING_STANDARDS.md](CODING_STANDARDS.md) and [GLOSSARY.md](GLOSSARY.md) before you open a pull request.

## Clone and build

1. Clone the repository:

   ```sh
   git clone https://github.com/charlesroper/picrunch.git
   ```

2. Change into the repository directory:

   ```sh
   cd picrunch
   ```

3. Build the binary:

   ```sh
   go build -o picrunch .
   ```

4. Check available encoder tools:

   ```sh
   ./picrunch doctor
   ```

5. Run the full test suite:

   ```sh
   make check
   ```

## Test and lint targets

- `make check`: runs `guards`, `go vet ./...`, `go vet -tags=bench ./...` and `go test ./...`. Real-encoder tests run without `-short` and skip when required tools are absent from `PATH`.
- `make check-fast`: runs `guards` and `go test -short ./...`, and skips the real-encoder suites.
- `make guards`: checks `gofmt`, glossary terms, the Go toolchain pin against `ci.yml` and `t.Parallel()` in black-box tests.
- `make lint-workflows`: runs `actionlint` at the version pinned in `.github/workflows/ci.yml`.

## Enable the pre-push hook

Run this command once per clone to enable the repository pre-push hook:

```sh
git config core.hooksPath .githooks
```

The hook runs `make check-fast`, except it skips on `.github/workflows/`-only pushes and runs `make guards` plus `TestBlackBoxHelpMatchesSkillDefinition` on Markdown-only pushes.

## Test the local skill checkout

> [!WARNING]
> Back up local OpenCode skill edits before you run this command. It replaces any current global `picrunch` skill.

To install this checkout as a global OpenCode skill before release, run:

```sh
npx skills add ./ --skill picrunch -a opencode -g -y --copy
```

## Cut a release

1. *(Optional for humans; required for agents)* Commit `release-notes/vX.Y.Z.md`: a one-sentence summary, then `## Highlights` with `### Breaking changes`, `### Features`, `### Performance`, `### Fixes`, and `### Documentation` (omit empty headings) using bare commit SHAs in plain text so GitHub auto-links them. `.github/workflows/release.yml` passes it as `--release-header` above the grouped changelog when present.

2. Create an annotated or lightweight `vX.Y.Z` tag (eg `v0.5.0`):

   ```sh
   git tag v0.5.0
   ```

3. Push the tag to `origin`:

   ```sh
   git push origin v0.5.0
   ```

Tag pushes trigger `.github/workflows/release.yml`, which runs GoReleaser (`.goreleaser.yaml`) to build reproducible archives for all five targets (`CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`, `main.version=vX.Y.Z`). GoReleaser publishes the archives with `checksums.txt` via `release.mode: append` alongside `.github/workflows/wasi.yml`'s `wasm-checksums.txt`, with a grouped changelog (`Features`, `Performance`, `Fixes`, `Documentation`).

On every push and pull request, CI's `release` job validates `.goreleaser.yaml` and runs `goreleaser release --snapshot --clean`.
