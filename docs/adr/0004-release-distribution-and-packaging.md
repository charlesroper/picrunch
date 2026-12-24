# ADR 0004: Release distribution and packaging

- Status: Accepted — 2026-12-24
- Parent spec: #29 (`Phase 1: Release packaging, repo bloat removal, and install ergonomics`)
- Extends: ADR 0001 (`docs/adr/0001-downloadable-tool-catalogue.md`), ADR 0002 (`docs/adr/0002-wasm-baseline-toolset.md`), ADR 0003 (`docs/adr/0003-pure-go-archive-decompression.md`)

## Context

Previously, `picrunch` committed five prebuilt platform binaries (~48 MiB per release) and `skills/picrunch/checksums.txt` directly into `skills/picrunch/` using a local `./release.sh` script. Every release grew repository size (exceeding 100 MiB), required maintainers to run local cross-compiles on a pinned toolchain before pushing, forced agent-skill installs to download all five binaries, and left GitHub Releases carrying only WASI fallback modules rather than `picrunch` binaries.

Human users outside the agent-skill ecosystem also had no Homebrew or Scoop package, no POSIX or PowerShell one-liner installer, and no working `go install` path because `go.mod` declared an unqualified module name.

## Decision

Stop committing prebuilt `picrunch` binaries and `skills/picrunch/checksums.txt` to git, and publish release archives automatically via GoReleaser v2 on semantic version tags.

1. **Clean forward cut (no history rewrite)**: Remove the committed binaries and `skills/picrunch/checksums.txt` from `HEAD` without rewriting git history. Shallow clones and agent-skill installs drop to a few megabytes immediately while preserving existing commit hashes and tags.
2. **GoReleaser v2 tag-push releases (`.goreleaser.yaml`, `.github/workflows/release.yml`)**: Pushing a `vX.Y.Z` tag builds five reproducible, archive-only platform targets (`CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`, `-s -w -X main.version=v{{ .Version }}`, `mod_timestamp: "{{ .CommitTimestamp }}"`):
   - `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64` as `.tar.gz`.
   - `windows/amd64` as `.zip`.
   - `windows/arm64` is explicitly ignored/deferred to match the `Catalogue` platform matrix in ADRs 0001–0003.
   Archives are named `picrunch_<version>_<os>_<arch>.<ext>` and bundle `LICENSE` and `README.md`, with SHA-256 digests published in `checksums.txt`.
3. **Coexistence with `.github/workflows/wasi.yml`**: Both workflows publish to the same `vX.Y.Z` GitHub Release. GoReleaser sets `release.mode: append` and writes `checksums.txt`; `wasi.yml` uploads `*.wasm` and `wasm-checksums.txt` without `--clobber`. Distinct manifest names prevent collisions regardless of which workflow finishes first.
4. **CI validation (`.github/workflows/ci.yml`)**: The retired release-script job is replaced by a `release` job that runs `goreleaser check` and `goreleaser release --snapshot --clean` across all five targets on every push and pull request. It stays pinned to the exact Go toolchain version in `go.mod` (guarded by `Makefile`).
5. **Package managers**: GoReleaser updates a dedicated Homebrew cask tap (`charlesroper/homebrew-tap`) and Scoop bucket (`charlesroper/scoop-bucket`) on tag pushes using `TAP_GITHUB_TOKEN`.
6. **One-liner installers (`install.sh`, `install.ps1`)**: Provide user-local POSIX (`~/.local/bin`) and PowerShell (`%LOCALAPPDATA%\Programs\picrunch`) installers that require no elevated privileges, verify SHA-256 against `checksums.txt` before extraction, print a one-line `PATH` hint without editing shell profiles, and support `PICRUNCH_VERSION`, `PICRUNCH_INSTALL_DIR` and `PICRUNCH_DOWNLOAD_BASE`. The POSIX installer is exercised offline against a local HTTP server in `shell_installer_test.go`, and the PowerShell installer runs on `windows-latest` in CI (`installer-windows`).
7. **Lightweight agent skill (`skills/picrunch/SKILL.md`)**: The skill directory ships only `SKILL.md`. At run time, the agent checks `PATH` first, then the per-user config directory, and otherwise asks the user before fetching and SHA-256-verifying only the single matching host archive (never piping a remote script into a shell).
8. **Qualified Go module path**: `go.mod` declares `module github.com/charlesroper/picrunch` so `go install github.com/charlesroper/picrunch@latest` works as a secondary source-build path.
9. **AGPLv3 licensing boundary**: `picrunch` is MIT-licensed and statically links no encoder libraries. Externally downloaded `dssim` native binaries and `dssim.wasm` WASI modules are AGPLv3-licensed and remain separate in the user's tool directory (`$PICRUNCH_BIN_DIR` or `<user-config>/picrunch/tools`).

## Considered Options

- **Rewrite git history to purge past binaries**: Rejected — breaks existing commit hashes, tags, forks and clones for a marginal gain when shallow clones and skill installs already drop to a couple of megabytes via a forward cut.
- **Publish raw binaries alongside archives on GitHub Releases**: Rejected — archive-only assets keep release pages tidy, carry `LICENSE` and `README.md`, and match Homebrew, Scoop and installer expectations.
- **Add `windows/arm64` in the same change**: Rejected — `windows/arm64` is absent from the frozen `Catalogue` matrix (ADR 0001); deferring it keeps platform support consistent across binaries and encoder downloads.
- **Reuse a single `checksums.txt` for both GoReleaser and WASI modules**: Rejected — two parallel workflows uploading to the same release cannot safely share a manifest filename without clobbering or serialising publishes. Separate `checksums.txt` and `wasm-checksums.txt` files keep both workflows independent and immutable.

## Consequences

- **No local release script**: `./release.sh`, `release_test.go` and `make check-release` are removed. Maintainers cut releases by pushing a `vX.Y.Z` tag; no local cross-compilation or binary commits are needed.
- **Smaller checkouts and skill installs**: New shallow clones and `npx skills add` installs omit ~48 MiB of binaries.
- **One-time human prerequisites before first tag push**: The maintainer must create `charlesroper/homebrew-tap` and `charlesroper/scoop-bucket` on GitHub and store a fine-grained PAT (`Contents: Read and write` on those two repos) as the `TAP_GITHUB_TOKEN` secret on `charlesroper/picrunch`.
