# ADR 0002: WASM baseline toolset and `uninstall` subcommand

- Status: Accepted — 2026-12-12
- Runtime decision: Superseded (runtime only) by ADR 0005 (`docs/adr/0005-wazy-wasm-runtime.md`); all other decisions and as-built contracts stand
- Extends: ADR 0001 (`docs/adr/0001-downloadable-tool-catalogue.md`)

## Decision

Users should not have to compile missing core image encoders from source (notably MozJPEG `cjpeg` on Linux, or `pngquant`/`avifenc` on `linux/arm64`). Picrunch will embed [`github.com/tetratelabs/wazero`](https://github.com/tetratelabs/wazero) as its sole non-stdlib dependency (pure Go, zero transitive dependencies, preserving `CGO_ENABLED=0` across all five platform targets) and run CI-built `wasm32-wasip1` CLI modules through the existing `commandRunner` seam when native tools are unavailable.

1. **Runtime (`wazero`)**: WASI Preview 1 CLI modules execute in-process with zero host runtime dependency (no Node, no Deno, works in bare CI containers). WASI filesystem mounts are restricted to the source file's directory (read-only) and the run's `tmpDir` (read-write).
2. **Distribution & provenance**: Native upstream prebuilts from ADR 0001 remain preferred wherever they exist. When a platform lacks an official native prebuilt, `picrunch install` / `update` automatically downloads our reproducible CI-built `.wasm` asset from `charlesroper/picrunch` GitHub Releases into the per-user tool directory (`~/.config/picrunch/tools/` or `$PICRUNCH_BIN_DIR`), reusing `installed.json` and the `PICRUNCH_API_BASE` offline test seam. `.wasm` files are not committed to `skills/picrunch/`.
3. **Initial WASM baseline (4 tools — 100% Core-6 coverage)**:
   - `cjpeg` (MozJPEG) — missing native prebuilts on all 5 platforms
   - `jpegtran` (MozJPEG) — missing native prebuilts on all 5 platforms (same upstream build as `cjpeg`)
   - `pngquant` — missing on `linux/arm64`
   - `avifenc` — missing on `linux/arm64` and `darwin/amd64`
   (`oxipng` and `cwebp` already have official native prebuilts on all 5 platforms.)
4. **Lookup precedence**: Native binaries always beat WASM across all four lookup tiers (`env-override` → `user-tools` → `local-bin` → `system-path`), even if a WASM module is a newer upstream version — native performance trumps version newness. **Single exception:** `cjpeg.wasm` overrides a `stock` native `cjpeg` (e.g. Debian's `/usr/bin/cjpeg` from `libjpeg-turbo-progs`) because `stock` `cjpeg` cannot run the lossy MozJPEG lane at all. `doctor` reports `source: "wasm"` (and `cjpeg_suitability: "suitable"` for `cjpeg.wasm`).
5. **Install behaviour**: `picrunch install` always installs the Catalogue's asset for the host platform (native prebuilt if available, else `.wasm` fallback) into `tool_dir` without introducing new status words; at runtime, any suitable native tool on `PATH` still wins over `.wasm`.
6. **Manifest compatibility**: Manifest `pipeline` strings stay identical (`"mozjpeg-q80"`, `"pngquant-nofs+oxipng"`, etc.); `doctor` is the surface that distinguishes native vs `wasm`.
7. **`uninstall` subcommand**: Add `picrunch uninstall <tool>...` and `picrunch uninstall -all` reusing `runToolSubcommand` / `toolManager` in `toolmanager.go`. Bare `picrunch uninstall` with no arguments is a usage error (exit 1). `installed.json` records a `files` list per tool so `uninstall` removes only `tool_dir` files installed by picrunch (`.wasm`, binaries, companion DLLs) and deletes their `installed.json` entries — never touching system `PATH` binaries (reporting `system-managed` if a named tool only exists on `PATH`).

## Considered Options

- **Keep Go stdlib-only / shell out to Node + `@jsquash/*`**: Rejected — requires Node/npm on the host, breaks bare CI containers, and forces JS wrapper scripts outside `commandRunner`.
- **Embed `.wasm` modules inside each Go binary (`//go:embed`)**: Rejected — multiplies ~5–10 MB of WASM blobs by 5× across the five committed platform binaries in `skills/picrunch/`.
- **Commit `.wasm` files once in `skills/picrunch/wasm/`**: Rejected — `picrunch install` already uses the network; downloading on demand keeps the git repository lean and reuses `update`/`installed.json`.
- **Third-party Go/WASM codec wrappers (`gen2brain/webp`, `gen2brain/avif`)**: Rejected — does not cover MozJPEG `cjpeg` or `pngquant` CLI flags and requires replacing `commandRunner` with per-codec Go APIs.

## Consequences

- **Relaxation of v1 constraints**: `go.mod` gains one external dependency (`github.com/tetratelabs/wazero`, adding ~2–4 MB per binary), and ADR 0001's "official upstream prebuilt only" rule is extended to allow our own reproducible CI-built `wasm32-wasip1` releases hosted on `charlesroper/picrunch`.
- **Single-threaded WASM guests**: `wazero` does not support WASI threads (`pthreads`). All `.wasm` encoders must be compiled single-threaded. Multi-file runs still parallelise across Go workers; single large AVIF encodes in WASM will be slower than native.
- **No exception handling / setjmp in WASM guests**: `wazero` does not support the WebAssembly exception-handling proposal, and wasi-libc's `<setjmp.h>` refuses to compile without it. Modules are therefore built setjmp-free: libpng with `PNG_SETJMP_NOT_SUPPORTED` and its simplified API (which requires setjmp) disabled, and pngquant's `rwpng`, libavif's PNG/JPEG readers and aom's encoder error recovery rewritten at build time so guards are never taken and `longjmp` becomes `exit(1)`. Valid-image behaviour and exit codes (incl. pngquant's 99) are unchanged; corrupt-input recovery becomes a non-zero guest exit, which picrunch already treats as a failed Lane. Expect every future module whose upstream uses setjmp to need the same treatment (see the setjmp note in `.github/workflows/wasi.yml`).
- **Stack size**: aom's speed-4 partition search traps out-of-bounds on the default wasm stack; `avifenc.wasm` links with `-Wl,-z,stack-size=16777216`. Check stack appetite when adding modules that use deep recursion or search.
- **CI build workflow required**: A GitHub Actions workflow in `charlesroper/picrunch` must compile pinned upstream tags (`mozilla/mozjpeg`, `kornelski/pngquant`, `AOMediaCodec/libavif`) to `wasm32-wasip1` and publish reproducible release assets + checksums.

## Follow-up WASM tools and exclusions

Updated 2026-12-22 alongside ADR 0003 (`docs/adr/0003-pure-go-archive-decompression.md`), which covers archive-blocked Linux (and conditionally Windows) native prebuilts via pure-Go decompression.

### Wave 2 WASM (planned next, same `wasi.yml` pipeline and `vX.Y.Z` Release)

All four fit `wasm.go`'s existing mount and argv rules without runner changes:

- `avifdec` (missing on `linux/arm64` and `darwin/amd64`): decoder-only `libavif` + `aom` build in a separate CMake build directory inside the existing `libavif` job, keeping `avifenc.wasm` lean and avoiding a `dav1d`/`meson` toolchain.
- `dssim` (missing on `linux/arm64`; `linux/amd64` covered natively by ADR 0003): Rust `wasm32-wasip1` job.
- `gifsicle` (0/5 native prebuilts): small C `wasi-sdk` job.
- `icotool` (0/5 native prebuilts): small C `wasi-sdk` job reusing the setjmp-free `libpng` build pattern.

### Deferred C++ WASM wave / spike

- `ect` (missing on `linux/amd64` and `linux/arm64`; C++).
- `cjxl` (missing on `darwin/amd64` and `darwin/arm64`; Linux and conditionally Windows covered natively by ADR 0003).
- `ssimulacra2` (missing on `darwin/amd64` and `darwin/arm64`; Linux and conditionally Windows covered natively by ADR 0003).

### Explicitly out of scope for WASM

- `svgo` (Node.js/JavaScript – no C/Rust WASI build path; stays on `npm` / Homebrew fallback).
- `vipsthumbnail` (`libvips` + GLib/pango/cairo – 38 companion DLLs on Windows; practically unbuildable for WASI Preview 1).
- `magick` (ImageMagick – huge C codebase, only used as a fallback when `icotool` is missing; also excluded from ADR 0003's archive extractor).

## Catalogue WASM fallback wiring (as built)

Ticket #19 wired the four published modules into the Catalogue:

- `cjpeg`, `jpegtran`, `pngquant`, and `avifenc` declare a
  platform-independent WASM fallback source: the bare `<tool>.wasm`
  asset on the latest `charlesroper/picrunch` GitHub Release, resolved
  through the existing release client and `PICRUNCH_API_BASE` seam.
  `sourceForPlatform` prefers the official native source where one
  exists for the host platform and falls back to the `.wasm` asset
  only where none does — so every Core 6 tool has a downloadable
  source on all five platforms.
- Bare modules are not archives: extraction recognises the `\0asm`
  magic and returns the whole download as the single catalogued
  `.wasm` file. Version records carry the release tag, the `.wasm`
  asset name, and `files: ["<tool>.wasm"]` like any native install.
- `update` manages a recorded `cjpeg.wasm` module present in the tool
  directory even when a stock `cjpeg` resolves from the system `PATH`
  (decision 4's single exception, on the update side); an absent
  module, any other tool resolving from PATH, or a recorded native
  tool gone from the tool directory keeps the existing
  `system-managed` behaviour.
- Offline tests cover the cells through the fake release server
  (`linux/arm64` pngquant/avifenc, `darwin/amd64` avifenc wasm with
  pngquant native, `windows/amd64` cjpeg wasm, native-over-WASM
  preference, and stock-`cjpeg` update/uninstall).

Ticket #25 wired the four Wave 2 modules (`avifdec`, `dssim`, `gifsicle`,
`icotool`) into the Catalogue using the same `wasmSource` helper and
native-over-WASM precedence:

- `avifdec` falls back to `avifdec.wasm` on `linux/arm64` and
  `darwin/amd64` (native remains preferred on `linux/amd64`,
  `darwin/arm64` and `windows/amd64`).
- `dssim` falls back to `dssim.wasm` on `linux/arm64` (native remains
  preferred on `linux/amd64` via ADR 0003 `.deb`, `darwin/*` and
  `windows/amd64`).
- `gifsicle` and `icotool` fall back to `gifsicle.wasm` and
  `icotool.wasm` on all five platforms.
- Offline cross-platform tests in `install_test.go` verify install,
  update (`current` and `updated`), uninstall and native-over-WASM
  preference across all four Wave 2 tools.

## Dual-arch smoke gate and Rust SIMD128 + fat LTO (as built)

Ticket #40 expanded `.github/workflows/wasi.yml` so the combined
eight-module `smoke` job runs as a two-runner matrix on `ubuntu-24.04`
(`amd64`) and `ubuntu-24.04-arm` (`arm64`) with `fail-fast: false`,
keeping `publish` gated on `smoke`. Every WASI build now verifies
`wazero` execution (including SIMD128 translation) on both
architectures across default, lossless, max, and perceptual Modes.

Both Rust-based modules (`dssim.wasm` and `pngquant.wasm`) now build
with:

- `CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS="-C target-feature=+simd128"`
- `CARGO_PROFILE_RELEASE_LTO=fat`
- `CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1`

`rustc` rejects `-C lto=fat` inside `RUSTFLAGS` when compiling `rlib`
dependency crates, so LTO and `codegen-units=1` are set via Cargo
profile environment variables, and `+simd128` is scoped to the
`wasm32-wasip1` target so host build scripts are unaffected.
`pngquant`'s `CFLAGS_wasm32_wasip1` remains unchanged
(`-DPNG_SETJMP_NOT_SUPPORTED`).

Benchmarked in `bench.yml` run `51593659829` against `v0.4.0`
(`rounds=8`), both modules cleared the speed, size, and invariance
gates on both architectures:

- `dssim.wasm` (`+0.86%` size, `+11,924 B`): `TierADssim` improved
  `-24.00%` (`p=0.007`) on `amd64` and `-15.22%` (`p=0.015`) on
  `arm64`.
- `pngquant.wasm` (`+0.20%` size, `+1,521 B`): `TierBCold-4` /
  `TierBWarm-4` (default-Mode `flat.png`, which does not invoke
  `dssim.wasm`) improved `-12.65%` / `-12.42%` (`p=0.000`) on `amd64`
  and `-11.62%` / `-11.19%` (`p=0.000`) on `arm64`, with no
  regression on `TierAPngquant`.

## Reproducible rebuilds (as built)

To prove byte-reproducibility, dispatch `wasi.yml` twice at the same
commit and diff the two `wasm-checksums.txt` artifacts. Ticket #51
verified all eight checksums matched (runs `51685592174` and
`51686060255`).

## Disk compilation cache (as built)

Ticket #41 configures `wazero.NewCompilationCacheWithDir` under
`<os.UserCacheDir()>/picrunch/wasm-cache` (for example
`$XDG_CACHE_HOME/picrunch/wasm-cache` on Linux) in `wasm.go`, so repeat
CLI invocations skip recompiling unchanged `.wasm` modules.

- `wazero` keys cache entries by runtime version, module content hash,
  and architecture, so picrunch and `.wasm` upgrades never execute stale
  code.
- If `os.UserCacheDir()` fails or the cache directory cannot be created
  or opened (read-only or sandboxed filesystems), the runtime falls back
  silently to in-memory compilation without failing the run or altering
  the Manifest.
- No `PICRUNCH_*` environment variable, CLI flag, or `doctor` JSON field
  is added.

## C SIMD128 + LTO (`avifenc`, as built)

Ticket #42 evaluated `-O3 -msimd128 -flto` (with matching `-flto`
linker flags) across the four compute-heavy C modules (`avifenc`,
`avifdec`, `cjpeg`, `jpegtran`) and vendored `libjpeg-turbo` in
`bench.yml` run `51599300124` against `v0.4.0` (`rounds=8`), leaving
native SIMD assembly off, AOM single-threaded generic, the 16 MiB
stack on `avifenc`/`avifdec`, relaxed SIMD off, and `gifsicle` and
`icotool` untouched. Under the strict per-module gate (`p < 0.05` and
`>5%` speedup on at least one architecture, no regression on the
other, `<=25%` size growth unless `>15%` faster, invariants passing):

- `avifenc.wasm` with `-O3 -msimd128 -flto` sped up `-9.54%`
  (`p=0.021`) on `amd64` and `-13.89%` (`p=0.000`) on `arm64`, but
  grew `+43.49%` (`+1,866,171 B`), missing the size gate.
- `avifdec.wasm` (`+15.42%` size) showed no statistically significant
  speedup (`p=1.000` `amd64`, `p=0.065` `arm64`) and was reverted.
- `cjpeg.wasm` (`-12.97%` size) showed `-4.50%` (`p=0.065`) on `amd64`
  and `-3.44%` (`p=0.003`) on `arm64`, missing the `>5%` speed gate;
  `mozjpeg` (`cjpeg.wasm` and `jpegtran.wasm`, `-14.70%` size) and
  vendored `libjpeg-turbo` were reverted.

Retesting `avifenc.wasm` alone with `-O2 -msimd128 -flto` (linking
against baseline non-LTO `libjpeg.a`) in `bench.yml` run
`51601623959` against `v0.4.0` (`rounds=8`) cleared every gate:

- `avifenc.wasm` builds with:
  - `CMAKE_C_FLAGS="-DPNG_SETJMP_NOT_SUPPORTED"`
  - `CMAKE_C_FLAGS_RELEASE="-O2 -msimd128 -flto -DNDEBUG"`
  - `CMAKE_CXX_FLAGS_RELEASE="-O2 -msimd128 -flto -DNDEBUG"`
  - `CMAKE_EXE_LINKER_FLAGS="-Wl,-z,stack-size=16777216 -flto"`
- `TierAAvifenc` improved `-11.43%` (`p=0.000`) on `amd64` and
  `-12.96%` (`p=0.000`) on `arm64`, with `+11.05%` size growth
  (`+473,950 B`, `4,290,755 B` → `4,764,705 B`) and `invariant: true`
  on both architectures.

## Binaryen `wasm-opt` evaluation (dropped, as built)

Ticket #43 evaluated Binaryen `version_134.a`
(`SHA-256 1d36402f83ccef82f7d53ed5cc4a1f55b73b4e9e141e469397cdcdc33d46f6dd`)
running `wasm-opt -O3 --enable-simd` before `llvm-strip` on all eight
WASI modules (`wasi.yml` run `51606424006`, `bench.yml` run
`51607190628`, `rounds=8`, `baseline_ref=v0.4.0`), compared
incrementally against post-Round-2 (`51601623959`, `1a0b335`).

Zero modules cleared the strict gate (`>=5%` statistically significant
speedup at `p < 0.05` with no cross-arch regression, or `>=15%` `.wasm`
size reduction):

- Size deltas ranged from `-11.23%` (`gifsicle.wasm`) and `-10.58%`
  (`icotool.wasm`) to `+2.75%` (`avifenc.wasm`); `dssim.wasm` was
  byte-identical (`0.00%`).
- On `arm64` (direct `benchstat -alpha 0.05`, Round 2 vs Round 4),
  `avifdec` (`+15.27%`, `p=0.010`), `pngquant` (`+11.55%`, `p=0.010`),
  `gifsicle` (`+4.25%`, `p=0.007`), and `TierBCold-4` (`+5.01%`,
  `p=0.000`) regressed; `avifenc`, `dssim`, `cjpeg`, and `TierCBatch-4`
  were statistically unchanged.
- On `amd64`, runner CPUs differed between Round 2 (`AMD EPYC 9V74`)
  and Round 4 (`AMD EPYC 9V45`), so within-run deltas vs `v0.4.0` were
  compared: `avifenc` was `-8.45%` (`p=0.005`) vs Round 2's `-11.43%`
  (`p=0.000`), `cjpeg` was `-6.01%` (`p=0.050`, missing `p < 0.05`),
  and `avifdec`, `dssim`, `pngquant`, and `gifsicle` were `~`.

Binaryen was therefore dropped completely from
`.github/workflows/wasi.yml`. See
`docs/research/2026-12-24-bench-round4-wasm-opt.md` for full numbers.

## Uninstall contract (as built)

Ticket #15 implemented decision 7 on the shared runner:

- `install` and `update` record the sorted basenames they write in each
  record's optional `files` list. Records written before this remain
  readable; uninstall falls back to the catalogued filenames for the
  platform when `files` is absent.
- `uninstall <tool>...` removes only those basenames inside the tool
  directory (separators and `..` are rejected, so an edited record can
  never delete outside it), ignores files already gone, then writes the
  remaining records atomically before updating memory. A named tool with
  no record that resolves only from the system `PATH` is reported
  `system-managed` with its path and is never deleted.
- `uninstall -all` targets every record, catalogue order first and
  unknown recorded keys last, and clears them. Bare `uninstall` and
  `-all` combined with tool names print usage on stderr and exit 1
  without touching anything. Unknown names reject the whole request
  (exit 1); `system-managed` or `error` outcomes exit 2.
