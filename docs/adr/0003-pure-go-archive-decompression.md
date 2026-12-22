# ADR 0003: Pure-Go archive decompression for native Catalogue tools

- Status: Accepted – 2026-12-22
- Extends: ADR 0001 (`docs/adr/0001-downloadable-tool-catalogue.md`), ADR 0002 (`docs/adr/0002-wasm-baseline-toolset.md`)

## Decision

Picrunch will add pure-Go archive decompression to `toolmanager.go` so official native prebuilts packaged as `.deb` (`ar` + `data.tar.xz`), `.tar.lz` (lzip) and, where a clean standalone dependency exists, deflate64 `.zip` install natively instead of falling back to single-threaded WASM or manual distro instructions.

1. **Dependency bar**: Any new dependency in `go.mod` must meet the same standard as `wazero` in ADR 0002 – pure Go (`CGO_ENABLED=0` across all five platform targets), minimal or zero transitive dependencies and a permissive licence.
2. **`.deb` and `.tar.lz` via `github.com/ulikunitz/xz`**: Adding `ulikunitz/xz` (pure Go, zero transitive dependencies) plus small stdlib `ar` and lzip framing unlocks native installs for:
   - `dssim` on `linux/amd64` (`.deb`).
   - `cjxl` on `linux/amd64` and `linux/arm64` (`.tar.lz`).
   - `ssimulacra2` on `linux/amd64` and `linux/arm64` (`.tar.lz`).
3. **Deflate64 `.zip` (conditional)**: Unlocks native `cjxl` and `ssimulacra2` on `windows/amd64` via `archive/zip.RegisterDecompressor(9, ...)`. Wire it only if a standalone pure-Go package meets the dependency bar above; otherwise keep `windows/amd64` `cjxl` and `ssimulacra2` on their Scoop and winget fallbacks rather than pulling a multi-format archive suite.
4. **Skip `magick` and `.7z`**: Although `ulikunitz/xz` makes ImageMagick's portable `.tar.xz` archives extractable on `linux/amd64`, `linux/arm64` and `darwin/arm64`, `magick` remains undownloadable (distro fallback only). Its portable archives are ~40 MB, Windows uses `.7z` and picrunch only invokes `magick` as a fallback when `icotool` is missing – a gap covered by `icotool.wasm` in ADR 0002.

## Considered Options

- **Keep extraction stdlib-only and build WASM modules for archive-blocked cells**: Rejected. ADR 0002 already relaxed the zero-dependency rule for `wazero`, and `libjxl` (`cjxl`, `ssimulacra2`) is SIMD-heavy C++ where `ssimulacra2` runs four to five times per image during `-perceptual` search. Native binaries are far faster and avoid maintaining a patched `libjxl` WASI build in CI just to cover Linux.
- **Add a multi-format archive suite (`.7z`, deflate64, `xz`, `zstd`)**: Rejected. Pulling a large dependency tree to unpack `magick`'s Windows `.7z` archive is poor value when `icotool.wasm` makes `magick` redundant.

## Consequences

- **ADR 0001 upgrade path taken**: This exercises ADR 0001's documented upgrade path ("add a decompressor and give those cells a source") while preserving `CGO_ENABLED=0` and ADR 0002's native-over-WASM rule.
- **Smaller WASM scope**: `dssim.wasm` is now needed only on `linux/arm64`, and any future `cjxl.wasm` or `ssimulacra2.wasm` is needed only on macOS (`darwin/amd64` and `darwin/arm64`).
- **Modest binary growth**: `ulikunitz/xz` adds ~150 KB to each committed release binary in `skills/picrunch/`, a small fraction of `wazero`'s footprint.

## As built

Ticket #22 implemented the decision above in `toolmanager.go`:

- **Dependency added**: `github.com/ulikunitz/xz` `v0.5.18` (pure Go, zero transitive dependencies, BSD-3-Clause) is the sole new entry in `go.mod`.
- **Formats added**: `.deb` (`ar` framing extracting `data.tar.xz` via `ulikunitz/xz`) and `.tar.lz` (lzip v1 member framing over `ulikunitz/xz/lzma`, supporting concatenated members and verifying CRC32, data size and member size trailers). Both reuse `readTarEntries`, preserving all path-traversal, symlink/hardlink and duplicate-entry guards.
- **Native Catalogue cells wired**: `dssim` (`linux/amd64`), `cjxl` (`linux/amd64`, `linux/arm64`) and `ssimulacra2` (`linux/amd64`, `linux/arm64`). `magick` remains undownloadable on all platforms.
- **Deflate64 `.zip` deferred**: No mature standalone pure-Go package met the dependency bar (the only zero-dependency candidate found, `github.com/saranrapjs/deflate64`, is an unproven 0-star repository from late 2026). `windows/amd64` `cjxl` and `ssimulacra2` remain on their Scoop/winget fallbacks.
