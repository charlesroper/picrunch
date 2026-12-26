# All-Native-Tool WASM Modules and Precedence Overrides

`picrunch` keeps ADR 0002 Decision 4 (native-over-WASM precedence) unchanged and builds `wasm32-wasip1` modules only when at least one of the five supported platforms lacks an extractable native prebuilt. It does not ship `oxipng.wasm`, `cwebp.wasm`, `dwebp.wasm` or `gif2webp.wasm`, nor an opt-in `--wasm` / `PICRUNCH_WASM` override.

## Why this is out of scope

A primary-source evaluation (`docs/research/2026-12-25-wasm-breadth.md`) reviewed the remaining **Catalogue** tools after `wazy` replaced `wazero` (ADR 0005). Expanding WASM to tools that already have native prebuilts on all five platforms adds maintenance cost with zero gain on released targets:

- **Zero automatic installs on supported platforms:** `oxipng`, `cwebp`, `dwebp` and `gif2webp` all define official native sources across `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64` and `windows/amd64` in `toolmanager.go`. Under ADR 0002 Decision 4, `sourceForPlatform` never downloads their `.wasm` fallbacks.
- **Native still beats `wazy` on real batches:** Clean A/B benchmarks under `wazy v0.10.0` (run `51642568455`) show native execution is 2.2x–2.3x faster in wall time, uses 61%–71% less CPU and uses 10x–30x less peak RSS (`23–67MiB` v `691–708MiB`) on five-file batches. Flipping default precedence to WASM would regress throughput and memory for every user.
- **Alpine/musl portability does not need WASM:** Upstream `libwebp v1.6.0` Linux tarballs already ship `static-pie` ELF binaries with zero glibc dependency, and `oxipng v10.2.1` already ships official static `-unknown-linux-musl.tar.gz` binaries for `x86_64` and `aarch64`.
- **CI and release overhead for dead assets:** Building `libwebp` for WASI adds three `setjmp` patches, a SourceForge `giflib` pin, version-sync coupling with `toolmanager.go` and scalar-C performance loss without hand-written SSE4.1/AVX2/NEON kernels. Adding an opt-in WASM flag would also expand `installed.json` state transitions and the lookup test matrix.

## Scope boundary

- `ect.wasm` fills a genuine Linux gap (`linux/amd64` and `linux/arm64`, with no upstream binary or Debian/Ubuntu package) under existing ADR 0002 rules and is tracked separately in `#57`.
- `cjxl.wasm` and `ssimulacra2.wasm` remain deferred because of high CI cost (6+ pins and a new `wasi.yml` critical path) while `dssim.wasm` already covers `-perceptual` across all five platforms.

## When to reconsider

Delete or narrow this record if:

- `picrunch` adopts an explicit hermetic or sandboxed all-WASM product goal, or
- Official release targets expand beyond the five ADR 0001 platforms where native prebuilts are unavailable.

## Primary sources

- `docs/research/2026-12-25-wasm-breadth.md`
- `docs/research/2026-12-24-bench-wazy-vs-wazero-clean.md`
- `docs/adr/0002-wasm-baseline-toolset.md`
- `docs/adr/0005-wazy-wasm-runtime.md`

## Prior requests

- #55: "Research: WASM breadth beyond the eight baseline modules"
