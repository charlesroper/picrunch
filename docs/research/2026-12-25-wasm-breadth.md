# Research: WASM Breadth Beyond the Eight Baseline Modules (Issue #55)

- **Date:** 2026-12-25
- **Issue:** `#55` (`Research: WASM breadth beyond the eight baseline modules`)
- **Related:** ADR 0001 ([`docs/adr/0001-downloadable-tool-catalogue.md`](../adr/0001-downloadable-tool-catalogue.md)), ADR 0002 ([`docs/adr/0002-wasm-baseline-toolset.md`](../adr/0002-wasm-baseline-toolset.md)), ADR 0003 ([`docs/adr/0003-pure-go-archive-decompression.md`](../adr/0003-pure-go-archive-decompression.md)), ADR 0005 ([`docs/adr/0005-wazy-wasm-runtime.md`](../adr/0005-wazy-wasm-runtime.md)), [`docs/research/wasm-candidate-tools.md`](./wasm-candidate-tools.md), `#56` (`svgm`)
- **Scope:** Research only — no tracked files modified, no WASM builds executed. Verified primary-source facts are separated from empirical questions that require a `/prototype`.

---

## Executive Summary & Sequencing Recommendation

### Headline findings

1. **Keep ADR 0002 Decision 4 (native-over-WASM precedence) unchanged.** Under `wazy v0.10.0` (clean A/B run [`51642568455`](https://github.com/charlesroper/picrunch/actions/runs/51642568455)), WASM beats native subprocesses only on tiny warm microbenchmarks (`pngquant`, `gifsicle`, `dssim`, where process-launch cost dominates). On real multi-file batches (Tier C, 5 files), native remains **2.2×–2.3× faster** in wall time, uses **61%–71% less CPU**, and uses **10×–30× less peak RSS** (`23–67 MiB` vs `691–708 MiB`). Flipping default precedence to WASM would regress batch throughput and memory for all users.
2. **The Alpine/musl portability argument does not justify `oxipng.wasm` or `libwebp` WASM:**
   - Upstream `libwebp` `v1.6.0` Linux tarballs (`cwebp`, `dwebp`, `gif2webp`) **already ship `static-pie` ELF binaries** with zero glibc dependency ([ADR 0001](../adr/0001-downloadable-tool-catalogue.md#L122-L123)) — they already run natively on Alpine/musl.
   - Upstream `oxipng/oxipng` `v10.2.1` **already ships official static `-unknown-linux-musl.tar.gz` builds** for both `x86_64` and `aarch64` alongside `-unknown-linux-gnu` ([v10.2.1 release](https://github.com/oxipng/oxipng/releases/tag/v10.2.1), [`deploy.yml`](https://github.com/oxipng/oxipng/blob/v10.2.1/.github/workflows/deploy.yml#L33-L42)). Switching `toolmanager.go` from `-gnu` to `-musl` solves Alpine/musl natively with zero WASM CI cost and keeps full native speed and multithreading.
   - Under current ADR 0002 rules, building `.wasm` modules for 5/5-native tools (`oxipng`, `cwebp`, `dwebp`, `gif2webp`) results in **zero automatic installs across all five supported platforms**.
3. **Every technical claim in Issue #55's first-pass assessment of `oxipng` and `libwebp` holds against primary sources**, with two important refinements:
   - `oxipng` `v10.2.1` indeed compiles cleanly single-threaded without patches (`--no-default-features --features binary,zopfli`), accepts `-t 1` as a no-op because `-t`/`--threads` is unconditionally registered in `clap` ([`src/cli.rs#L429-L441`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/cli.rs#L429-L441)), and matches `wasm.go`'s existing `-t` and `--out` handling. However, default-Mode `oxipng -o 2` spends its hot loop in C `libdeflate` (scalar C on `wasm32`, no hand-written WASM SIMD), and `-o max -Z` loses `rayon` intra-file parallelism across filter trials.
   - `libwebp` `v1.6.0` has `setjmp`/`longjmp` in exactly three `imageio/` files (`image_enc.c`, `jpegdec.c`, `pngdec.c`), cleanly disables threads via `WEBP_USE_THREAD=OFF`, and has no `wasi-sdk`-compatible SIMD path (its Emscripten SIMD path relies on `<emmintrin.h>` SSE2 emulation absent from `wasi-sdk`). It also adds a SourceForge `giflib` pin and duplicates the pinned `libwebp` version between `toolmanager.go` and `wasi.yml`.
4. **`ect.wasm` is the highest-value real gap remaining.** It is the only remaining in-scope tool that fills an unmitigated native gap on supported Linux platforms (`linux/amd64` and `linux/arm64`, where no upstream binary and no Debian/Ubuntu package exist) under existing ADR 0002 rules with **zero policy or `wasm.go` changes**.

### Recommended sequencing

| Priority | Action | Why | Policy / ADR change? |
|---|---|---|---|
| **1. Build next** | **`ect.wasm`** (`fhanau/Efficient-Compression-Tool` `v0.9.5`) | Fills the only unmitigated Linux gap (`linux/amd64`, `linux/arm64`, no apt package); unlocks `-max` PNG/JPEG squeezing via `picrunch install`; `wasm.go` already handles in-place output; ~0 s added to `wasi.yml` critical path. | None (ADR 0002 deferred wave) |
| **2. Native fix (optional, tiny)** | **Evaluate `oxipng` `-unknown-linux-musl` native assets** in [`toolmanager.go`](../../toolmanager.go#L170-L178) | If Alpine/musl compatibility is a real goal, swapping two asset strings gives static Linux `oxipng` natively (matching `libwebp`, `pngquant` amd64, `cjxl`, `ssimulacra2`) with zero WASM/CI overhead. | Minor ADR 0001 catalogue update |
| **3. Do not build (for now)** | **`oxipng.wasm`** | Trivial to build, but 0/5 supported platforms would install it under ADR 0002 Decision 4. Only revisit if a concrete product requirement emerges for hermetic/all-WASM mode or unsupported OS/arch (`go install` on FreeBSD/RISC-V). | Would need explicit opt-in or Policy Option B/C |
| **4. Skip** | **`cwebp.wasm`, `dwebp.wasm`, `gif2webp.wasm`** | 0/5 supported platforms lack native prebuilts; Linux prebuilts are already `static-pie`; requires SourceForge `giflib` pin + 3 setjmp patches + version sync; scalar C loses hand-written SSE4.1/AVX2/NEON DSP kernels. | None |
| **5. Keep deferred** | **`cjxl.wasm` + `ssimulacra2.wasm`** (`libjxl` `v0.13.0`) | Fills real gaps on macOS (`darwin/*`) and Windows (`windows/amd64`), but high CI cost (6+ pins, `jxl_threads` stub, becomes new `wasi.yml` critical path, large blobs). `-perceptual` is already 5/5 via `dssim.wasm`; macOS has `brew install jpeg-xl`; Windows is better served natively if a qualifying pure-Go deflate64 decompressor appears (ADR 0003). | None |

*(Separately, `#56` is evaluating Rust [`madebyfrmwrk/svgm`](https://github.com/madebyfrmwrk/svgm) for the SVG Lane. If accepted, `svgm.wasm` would fill a genuine native gap — no `linux/arm64` asset and replacing Node-dependent `svgo` — cleanly under ADR 0002 without revisiting Decision 4.)*

---

## Complete Catalogue Coverage Matrix

Verified directly against [`toolmanager.go:159-286`](../../toolmanager.go#L159-L286), [`registry.go:40-48`](../../registry.go#L40-L48), [ADR 0001](../adr/0001-downloadable-tool-catalogue.md), [ADR 0002](../adr/0002-wasm-baseline-toolset.md), [ADR 0003](../adr/0003-pure-go-archive-decompression.md), and `charlesroper/picrunch` release `v0.5.0`.

Legend: **N** = native downloadable prebuilt in `catalogue`; **W** = `.wasm` fallback downloaded on that platform (`sourceForPlatform`, [`toolmanager.go:392-400`](../../toolmanager.go#L392-L400)); **—** = unavailable (`picrunch install` reports manual fallback).

| Tool (`toolmanager.go`) | Core-6 | `linux/amd64` | `linux/arm64` | `darwin/amd64` | `darwin/arm64` | `windows/amd64` | Linux native linkage (ADR 0001) | Current WASM (`v0.5.0`) | Real gap today? |
|---|:-:|---|---|---|---|---|---|---:|---|
| `pngquant` ([L160](../../toolmanager.go#L160)) | Yes | **N** | **W** | **N** | **N** | **N** | `amd64`: **static-pie**; `arm64`: WASM | `769,229 B` | None (5/5 covered) |
| `oxipng` ([L170](../../toolmanager.go#L170)) | Yes | **N** | **N** | **N** | **N** | **N** | Dynamic glibc *(upstream also ships **static musl**)* | — | **0/5** (all native) |
| `cwebp` ([L190](../../toolmanager.go#L190)) | Yes | **N** | **N** | **N** | **N** | **N** | **static-pie** (`amd64` & `arm64`) | — | **0/5** (all native) |
| `dwebp` ([L191](../../toolmanager.go#L191)) | — | **N** | **N** | **N** | **N** | **N** | **static-pie** (`amd64` & `arm64`) | — | **0/5** (all native) |
| `gif2webp` ([L192](../../toolmanager.go#L192)) | — | **N** | **N** | **N** | **N** | **N** | **static-pie** (`amd64` & `arm64`) | — | **0/5** (all native) |
| `avifenc` ([L193](../../toolmanager.go#L193)) | Yes | **N** | **W** | **W** | **N** | **N** | `amd64`: dynamic glibc (`libstdc++`/`libc`); `arm64`: WASM | `5,004,132 B` | None (5/5 covered) |
| `avifdec` ([L194](../../toolmanager.go#L194)) | — | **N** | **W** | **W** | **N** | **N** | `amd64`: dynamic glibc; `arm64`: WASM | `1,939,391 B` | None (5/5 covered) |
| `cjpeg` ([L195](../../toolmanager.go#L195)) | Yes | **W** | **W** | **W** | **W** | **W** | WASM | `585,692 B` | None (5/5 covered) |
| `jpegtran` ([L204](../../toolmanager.go#L204)) | Yes | **W** | **W** | **W** | **W** | **W** | WASM | `400,829 B` | None (5/5 covered) |
| `dssim` ([L259](../../toolmanager.go#L259)) | — | **N** (`.deb`) | **W** | **N** | **N** | **N** | `amd64`: dynamic glibc (`.deb`); `arm64`: WASM | `1,391,503 B` | None (5/5 covered) |
| `gifsicle` ([L233](../../toolmanager.go#L233)) | — | **W** | **W** | **W** | **W** | **W** | WASM | `277,618 B` | None (5/5 covered) |
| `icotool` ([L271](../../toolmanager.go#L271)) | — | **W** | **W** | **W** | **W** | **W** | WASM | `242,952 B` | None (5/5 covered) |
| **`ect`** ([L179](../../toolmanager.go#L179)) | — | **—** | **—** | **N** | **N** | **N** | None (no Linux binary, no apt package) | — | **2/5 (`linux/amd64`, `linux/arm64`)** |
| **`cjxl`** ([L213](../../toolmanager.go#L213)) | — | **N** (`.tar.lz`) | **N** (`.tar.lz`) | **—** | **—** | **—** | **static** (`amd64` & `arm64`) | — | **3/5 (`darwin/*`, `windows/amd64`)** |
| **`ssimulacra2`** ([L248](../../toolmanager.go#L248)) | — | **N** (`.tar.lz`) | **N** (`.tar.lz`) | **—** | **—** | **—** | **static** (`amd64` & `arm64`) | — | **3/5 (`darwin/*`, `windows/amd64`)** |
| `vipsthumbnail` ([L224](../../toolmanager.go#L224)) | — | **—** | **—** | **—** | **—** | **N** (+38 DLLs) | Distro (`libvips-tools`) | Out of scope | Out of scope (ADR 0002) |
| `svgo` ([L241](../../toolmanager.go#L241)) | — | **—** | **—** | **—** | **—** | **—** | Node.js (`npm`) | Out of scope | Out of scope (ADR 0002; see `#56`) |
| `magick` ([L279](../../toolmanager.go#L279)) | — | **—** | **—** | **—** | **—** | **—** | Distro (`imagemagick`) | Out of scope | Out of scope (ADR 0002 / 0003) |

**Total baseline WASM assets in `v0.5.0`:** 8 modules, **`10,611,346 B` (`10.12 MiB`)** combined.

---

## Q1: Does Building WASM for All-Platform-Native Tools Have User Value?

### What `toolmanager.go` and `registry.go` actually do today

- **Install selection** ([`toolmanager.go:392-400`](../../toolmanager.go#L392-L400)): `sourceForPlatform` checks `entry.sources[m.platform()]` first and only returns `entry.wasm` when no native source exists for `goos/goarch`.
- **Runtime lookup** ([`registry.go:163-168`](../../registry.go#L163-L168)): `lookToolNativeThenWasm` resolves native binaries across all four tiers (`env-override` → `user-tools` → `local-bin` → `system-path`) before checking `<tool>.wasm` in tool directories (`lookWasmTool`, [`registry.go:150-158`](../../registry.go#L150-L158)).
- **Single exception** ([`registry.go:289-302`](../../registry.go#L289-L302)): `cjpeg.wasm` overrides a `stock` native `cjpeg` because stock libjpeg `cjpeg` fails the JPEG-input probe and cannot run the lossy MozJPEG lane at all.

Because `oxipng`, `cwebp`, `dwebp`, and `gif2webp` all define `sources` for all five supported platforms (`linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64`, `windows/amd64`), wiring `wasm: wasmSource(...)` onto them alone has **zero effect** on any supported platform.

### Testing the three hypothesized user-value arguments

1. **Alpine / musl Linux containers:**
   - **False for `libwebp`:** ADR 0001 inspected `libwebp-1.6.0-linux-x86-64.tar.gz` and `libwebp-1.6.0-linux-aarch64.tar.gz` with `file`/`readelf` and confirmed all three binaries (`cwebp`, `dwebp`, `gif2webp`) are **ELF `static-pie`** ([ADR 0001](../adr/0001-downloadable-tool-catalogue.md#L122-L123)). They already run natively on Alpine/musl.
   - **Solvable natively for `oxipng`:** `oxipng/oxipng` `v10.2.1` publishes static musl tarballs (`oxipng-10.2.1-x86_64-unknown-linux-musl.tar.gz` and `oxipng-10.2.1-aarch64-unknown-linux-musl.tar.gz`) built on `ubuntu-24.04` / `ubuntu-24.04-arm` with `musl-tools` ([`oxipng.yml#L34-L82`](https://github.com/oxipng/oxipng/blob/v10.2.1/.github/workflows/oxipng.yml#L34-L82)). ADR 0001 explicitly noted these as the static musl alternates ([ADR 0001](../adr/0001-downloadable-tool-catalogue.md#L95-L97)). Swapping two asset names in [`toolmanager.go:171-172`](../../toolmanager.go#L171-L172) gives native Alpine/musl support without WASM overhead. *(Caveat: musl's default allocator can be slower than glibc's under heavy cross-thread contention; switching `linux-gnu` → `linux-musl` should be benchmarked on a multi-core `oxipng` run before committing, though `picrunch` bounds `oxipng -t` per worker.)*
   - **Real glibc-only Linux binaries left:** Only `avifenc`, `avifdec`, and `dssim` on `linux/amd64` are dynamically linked against glibc — and **all three already have `.wasm` modules**! (Though today on `linux/amd64`, `picrunch install` downloads their glibc native binaries because `goos/goarch` does not distinguish musl from glibc.)
2. **Restricted PRoot / `noexec` / unsupported OS/arch (`go install` on FreeBSD, `linux/riscv64`, etc.):**
   - For unsupported `goos/goarch` targets built via `go install`, `sourceForPlatform` would fall back to `.wasm` automatically with no code change. However, `picrunch` only ships releases for the five ADR 0001 platforms; this is a very small audience.
   - On `noexec` tool directories, `picrunch install` would still download native binaries on supported platforms and then fail to `execve` them unless `picrunch` detected non-executable binaries or offered a WASM-selection flag.
3. **Eliminating subprocess launch overhead (speed):**
   - Clean A/B measurements from [`docs/research/2026-12-24-bench-wazy-vs-wazero-clean.md`](./2026-12-24-bench-wazy-vs-wazero-clean.md#L73-L115) (`wazy v0.10.0`, run `51642568455`) show why native still wins overall:
     - **Tiny warm single-tool calls (Tier A):** In-process `wazy` beats native subprocesses for fast tools (`pngquant`: `523.5 µs` vs `1.167 ms` native on `amd64`; `gifsicle`: `307.9 µs` vs `820.7 µs`; `dssim`: `1.333 ms` vs `1.908 ms`).
     - **Real 5-file batch (Tier C, `-perceptual`):** Native beats `wazy` by **-57.00% wall time** (`2.495 s` vs `5.802 s`, `amd64`) and **-54.68%** (`2.135 s` vs `4.711 s`, `arm64`), **-61.12% / -71.45% CPU time**, and **-90.59% / -96.64% peak RSS** (`66.59 MiB` vs `708.0 MiB` `amd64`; `23.25 MiB` vs `691.2 MiB` `arm64`).
     - **Single small image CLI run (Tier B, `flat.png`):** Native still beats warm `wazy` by **-24.03%** (`amd64`) and **-7.20%** (`arm64`), and cold `wazy` by **-40.65%** (`amd64`) and **-26.26%** (`arm64`), with **67%–69% lower RSS**.

### Policy options for ADR 0002 Decision 4

| Option | Behaviour | Pros | Cons | Verdict |
|---|---|---|---|---|
| **A. Keep ADR 0002 strictly (fill real native gaps only)** | Build WASM only when >=1 of the 5 supported platforms lacks an extractable native prebuilt. No new CLI flags or env vars. | Zero dead release assets; preserves native batch speed & low RSS; zero new config/test surface; matches ADR 0002 & ADR 0005 discipline. | Does not help `go install` users on unsupported OS/arch or `noexec` tool dirs. | **Recommended** |
| **B. Fallback-only WASM for all-native tools (no precedence change)** | Add `oxipng.wasm` (and/or `libwebp`) as `wasm:` fallback in `catalogue`, keeping Decision 4 unchanged. | Zero CLI/policy change; helps unsupported `goos/goarch` users (`riscv64`, FreeBSD). | 0% utilisation on all 5 supported platforms; adds CI jobs, pins, release assets, and smoke maintenance for unreachable code paths on released targets. | Reject for now |
| **C. Explicit opt-in WASM preference (`--wasm` / `PICRUNCH_WASM=1`)** | Keep native default, add an opt-in switch for `install` and runtime lookup to prefer `.wasm` even when native exists. | Unlocks hermetic/sandboxed execution and avoids glibc mismatch on `linux/amd64` Alpine without libc probing. | Breaks ADR 0002/0005 minimalism (new CLI/env flag, `installed.json` native↔wasm transition edge cases, doubled lookup/update test matrix); still 10× higher peak RSS. | Reject unless a concrete sandboxed/hermetic requirement is established |

---

## Q2: Candidate Deep-Dive & Performance Expectations

### 1. `oxipng` (`oxipng/oxipng` `v10.2.1`)

- **Upstream checked:** [`oxipng/oxipng`](https://github.com/oxipng/oxipng) tag `v10.2.1` (commit `36f3ef8aac65ecf1761739ea2f2e530281f1312b`, published 2026-09-02). Rust Edition `2024`, MSRV `1.88.0` ([`Cargo.toml#L7-L23`](https://github.com/oxipng/oxipng/blob/v10.2.1/Cargo.toml#L7-L23)) — satisfied by `wasi.yml`'s pinned Rust `1.100.1` ([`.github/workflows/wasi.yml:69`](../../.github/workflows/wasi.yml#L69)).
- **Picrunch invocations:**
  - Default Mode: `oxipng -o 2 --strip safe -t <threads> --out <oxiOut> <inFile>` ([`pipeline.go:456-466`](../../pipeline.go#L456-L466)).
  - `-max` / `-lossless` Mode: `oxipng -o max -Z --strip safe -t <threads> --out <oxiOut> <inFile>` ([`pipeline.go:459-461`](../../pipeline.go#L459-L461)).
- **Verification of Issue #55 first-pass assessment:**
  - **`parallel` feature off (`--no-default-features --features binary,zopfli`):** **Verified.** [`Cargo.toml#L61-L65`](https://github.com/oxipng/oxipng/blob/v10.2.1/Cargo.toml#L61-L65) sets `default = ["binary", "parallel", "zopfli"]` and `parallel = ["dep:rayon", "indexmap/rayon"]`. Turning `parallel` off switches [`src/lib.rs#L6-L7`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/lib.rs#L6-L7), [`src/main.rs#L1-L2`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/main.rs#L1-L2), [`src/evaluate.rs#L4,L18-L19`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/evaluate.rs#L4), and [`src/sanity_checks.rs#L6-L7`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/sanity_checks.rs#L6-L7) to the 81-line upstream sequential shim [`src/rayon.rs`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/rayon.rs). Zero `std::thread` calls exist anywhere in `src/`.
  - **`libdeflate` C via `wasi-sdk` clang:** **Verified.** `Cargo.lock` resolves `libdeflater 1.26.0` → `libdeflate-sys 1.26.0`. Upstream [`libdeflate-sys/build.rs`](https://github.com/adamkewley/libdeflater/blob/master/libdeflate-sys/build.rs) compiles 11 C11 files with `cc::Build` (`arm/cpu_features.c` and `x86/cpu_features.c` guard their bodies by target arch). Setting `CC_wasm32_wasip1="$sdk/bin/clang"` and `AR_wasm32_wasip1="$sdk/bin/llvm-ar"` matches `pngquant` and `dssim` in `wasi.yml`.
  - **No source patches required:** **Verified.** `oxipng` does not depend on `filetime`, `ctrlc`, or any OS-specific crate on non-Windows (`glob` is `[target.'cfg(windows)'.dependencies]`). Timestamp/permission preservation uses `std::fs::File::set_modified` and `set_permissions` ([`src/lib.rs#L266-L274`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/lib.rs#L266-L274)), only when `--preserve` is passed (which `picrunch` never passes).
  - **`wasm.go` `-t` and `--out` handling:** **Verified — including a critical CLI check.** [`wasm.go:137-143`](../../wasm.go#L137-L143) rewrites `-t <N>` → `-t 1`, and [`wasm.go:150-152`](../../wasm.go#L150-L152) includes `"--out": true` in `outputFlags`. Crucially, [`oxipng/src/cli.rs#L429-L441`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/cli.rs#L429-L441) registers `-t`/`--threads` unconditionally in `clap` while [`src/main.rs#L464-L469`](https://github.com/oxipng/oxipng/blob/v10.2.1/src/main.rs#L464-L469) gates the `rayon::ThreadPoolBuilder` call behind `#[cfg(feature = "parallel")]`. Therefore `oxipng.wasm` built without `parallel` accepts `-t 1` cleanly as a no-op.
  - **Release profile already set upstream:** [`Cargo.toml#L77-L80`](https://github.com/oxipng/oxipng/blob/v10.2.1/Cargo.toml#L77-L80) already specifies `lto = "fat"`, `strip = "symbols"`, `panic = "abort"` (only `CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1` and `CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS="-C target-feature=+simd128"` would be added).
- **Performance expectations (grounded vs empirical):**
  - *Verified architecture facts:* Default Mode (`-o 2`) is dominated by C `libdeflate` (which has x86/ARM hand-written SIMD for CRC32/Adler32/matchfinding, falling back to scalar C on `wasm32`; `RUSTFLAGS="+simd128"` does not affect C code unless `CFLAGS_wasm32_wasip1="-O2 -msimd128"` is also set). `-max` / `-lossless` Mode (`-o max -Z`) runs pure-Rust `zopfli` (`0.8.3`) and brute-force filter evaluation, which benefits from Rust `+simd128` and `wazy`, **but** loses intra-file `rayon` parallelism across filter trials on a single large PNG.
  - *Empirical (requires `/prototype`):* Exact `oxipng.wasm` vs native wall-time ratio on small flat PNGs (where avoiding subprocess launch could make `-o 2` competitive or faster under `wazy`, analogous to `pngquant`/`dssim`) versus large photographic PNGs under `-o 2` and `-o max -Z`, plus actual `.wasm` size.

### 2. `libwebp` trio (`cwebp`, `dwebp`, `gif2webp` — `webmproject/libwebp` `v1.6.0`)

- **Upstream checked:** [`webmproject/libwebp`](https://github.com/webmproject/libwebp) tag `v1.6.0` (commit `4fa21912338357f89e4fd51cf2368325b59e9bd9`, matching the frozen `1.6.0` in [`toolmanager.go:123-125`](../../toolmanager.go#L123-L125)).
- **Picrunch invocations:**
  - `cwebp`: `-lossless -z <6|9> -quiet [-mt] <in> -o <out>`, `-near_lossless 60 -z <6|9> -quiet [-mt] <in> -o <out>`, and `-q <q> -m <4|6> -quiet [-mt] <in> -o <out>` ([`pipeline.go:417-423,627-633`](../../pipeline.go#L627-L633), [`perceptual.go:162-169`](../../perceptual.go#L162-L169)).
  - `dwebp`: `-quiet <cand> -o <outPNG>` ([`perceptual.go:171-174`](../../perceptual.go#L171-L174)).
  - `gif2webp`: `-mixed -quiet <workSrc> -o <out>` ([`pipeline.go:609`](../../pipeline.go#L609)).
  - `wasm.go` compatibility: [`wasm.go:120-127`](../../wasm.go#L120-L127) already strips `-mt` for all WASM tools, and [`wasm.go:150-152`](../../wasm.go#L150-L152) includes `"-o": true` in `outputFlags`. No `wasm.go` changes needed.
- **Verification of Issue #55 first-pass assessment:**
  - **Threading (`-DWEBP_USE_THREAD=OFF`):** **Verified.** [`CMakeLists.txt#L45`](https://github.com/webmproject/libwebp/blob/v1.6.0/CMakeLists.txt#L45), [`cmake/deps.cmake#L39-L48`](https://github.com/webmproject/libwebp/blob/v1.6.0/cmake/deps.cmake#L39-L48), [`src/dsp/cpu.h#L192-L214`](https://github.com/webmproject/libwebp/blob/v1.6.0/src/dsp/cpu.h#L192-L214), and [`src/utils/thread_utils.c#L20`](https://github.com/webmproject/libwebp/blob/v1.6.0/src/utils/thread_utils.c#L20) guard all `<pthread.h>` usage behind `WEBP_USE_THREAD`.
  - **SIMD:** **Verified, with one clarification.** [`cmake/cpu.cmake#L38-L100`](https://github.com/webmproject/libwebp/blob/v1.6.0/cmake/cpu.cmake#L38-L100) and [`src/dsp/cpu.h`](https://github.com/webmproject/libwebp/blob/v1.6.0/src/dsp/cpu.h) support hand-written SIMD only for `AVX2`, `SSE41`, `SSE2`, `NEON`, `MIPS32`, `MIPS_DSP_R2`, and `MSA`. Upstream's only WebAssembly SIMD path ([`cmake/cpu.cmake#L93-L95`](https://github.com/webmproject/libwebp/blob/v1.6.0/cmake/cpu.cmake#L93-L95), [`src/dsp/cpu.c#L182-L203`](https://github.com/webmproject/libwebp/blob/v1.6.0/src/dsp/cpu.c#L182-L203)) is Emscripten-specific: it compiles `*_sse2.c`/`*_sse41.c` via Emscripten's `<emmintrin.h>` SSE-to-SIMD128 emulation headers, which `wasi-sdk` does not ship. Under `wasi-sdk`, `-DWEBP_ENABLE_SIMD=OFF` builds scalar C (with optional `-O2 -msimd128 -flto` compiler auto-vectorisation).
  - **`setjmp`/`longjmp` in exactly 3 `imageio/` files:** **Verified.** Grepping the entire tree confirms zero occurrences in `src/`, `sharpyuv/`, or `examples/`, and exact sites in three `imageio/` files:
    1. [`imageio/image_enc.c#L20,L163,L182`](https://github.com/webmproject/libwebp/blob/v1.6.0/imageio/image_enc.c#L161-L185) (`PNGErrorFunction` + `WebPWritePNG`)
    2. [`imageio/jpegdec.c#L23,L205,L222,L292`](https://github.com/webmproject/libwebp/blob/v1.6.0/imageio/jpegdec.c#L203-L295) (`my_error_mgr`, `my_error_exit`, `ReadJPEG`)
    3. [`imageio/pngdec.c#L26,L41,L276`](https://github.com/webmproject/libwebp/blob/v1.6.0/imageio/pngdec.c#L39-L42) (`error_function`, `ReadPNG`)
    All three match the `if (0)` / `exit(1)` pattern already used in [`wasi.yml:459-476`](../../.github/workflows/wasi.yml#L459-L476).
  - **Dependencies & `giflib` pin:** **Verified.** Reuses `wasi.yml`'s already-pinned `zlib` `v1.4`, `libpng` `v1.6.59` (setjmp-free), and `libjpeg-turbo` `3.2.2` (`jpeg-static`), wired via CMake `PNG_*`/`JPEG_*` find variables ([`cmake/deps.cmake#L73-L105`](https://github.com/webmproject/libwebp/blob/v1.6.0/cmake/deps.cmake#L73-L105)). `gif2webp` additionally requires `giflib` (`find_package(GIF)` + `DGifOpenFileHandle` compile/link probe in [`cmake/deps.cmake#L107-L134`](https://github.com/webmproject/libwebp/blob/v1.6.0/cmake/deps.cmake#L107-L134), calling `DGifOpenFileName` in [`examples/unicode_gif.h#L62-L67`](https://github.com/webmproject/libwebp/blob/v1.6.0/examples/unicode_gif.h#L62-L67)). Official `giflib` releases live on SourceForge (latest stable `6.1.3` as of 2026; `5.2.2` in the 5.x series), introducing a SourceForge download dependency alongside Savannah (`icoutils`).
  - **POSIX surface:** Clean — `examples/gif2webp.c:27` includes `<unistd.h>` (guarded by `HAVE_UNISTD_H`) only for `STDIN_FILENO`; `examples/stopwatch.h:48,55` uses `gettimeofday` (supported in `wasi-libc`).
- **Performance expectations (grounded vs empirical):**
  - *Grounded benchmark analogies from this repo:* Under `wazy v0.10.0`, scalar-C + `-O2 -msimd128 -flto` `avifenc.wasm` is still **2.37× slower** than native on `amd64` (`16.48 ms` vs `6.941 ms`) and **1.56× slower** on `arm64` (`15.79 ms` vs `10.12 ms`); `cjpeg.wasm` gained only `-3.44%` (`arm64`) / `-4.50%` (`amd64`, n.s.) from `-O3 -msimd128 -flto` ([Round 2 report](./2026-12-24-bench-round2-c-simd-lto.md#L27-L37)). Because native `cwebp` relies heavily on hand-written SSE4.1/AVX2/NEON DSP kernels (VP8 transforms, prediction, distortion, lossless LZ77), scalar-C `cwebp.wasm` should be expected to run **~2×–4× slower than native** on real photographic (`-q 80 -m 4/6`) and lossless (`-z 6/9`) workloads.
  - *Empirical (requires `/prototype`):* Exact `cwebp`/`dwebp`/`gif2webp` timings with and without `-O2 -msimd128 -flto`, stack-size check under `wazy` (note `CMakeLists.txt:654-662` bumps Emscripten stack to `5 MiB` for `webp_wasm` per `crbug.com/webp/614`), and exact stripped `.wasm` sizes.

### 3. `ect` (`fhanau/Efficient-Compression-Tool` `v0.9.5`) — Deferred C++ Candidate

- **Builds on:** [`docs/research/wasm-candidate-tools.md:97-111`](./wasm-candidate-tools.md#L97-L111).
- **Upstream status checked (2026-12-25):** Latest GitHub release remains [`v0.9.5`](https://github.com/fhanau/Efficient-Compression-Tool/releases/tag/v0.9.5) (2024-01-08), shipping macOS (`x86_64`, `arm64`) and Windows (`win64`) zips only — **still no Linux binaries**. Recent commits on `master` through `2026-11-11` (`70cd6502af`, `6b19dba0ba`, `a0b425719a`) fix bundled zlib/mozjpeg CMake lookup and arm64 CRC but do not publish Linux releases or alter the WASI requirements.
- **Platform gap & user value:** Missing native prebuilts on **`linux/amd64` and `linux/arm64`** (2/5), with **no Debian/Ubuntu package** either ([`toolmanager.go:179-189`](../../toolmanager.go#L179-L189)). Today `picrunch install` reports `ect` unavailable on every Linux host, forcing a manual `nasm` + CMake source build. Wiring `ect.wasm` immediately gives Linux users out-of-the-box `-max` PNG/JPEG squeezing (`pipeline.go:252-270,469-478,510-514`) with zero `wasm.go` changes (`positionalOutputTools[toolEct] = true`, [`wasm.go:157`](../../wasm.go#L157)).
- **Build summary (Medium):** `-DECT_MULTITHREADING=OFF -DCMAKE_CXX_STANDARD=11` (disables `<thread>` and `std::filesystem`), patch 2 `throw` + 4 `try`/`catch` sites in `src/optipng/codec.cpp`, stub `utime()` in `src/support.cpp`, and apply `wasi.yml`'s setjmp-free build to the two submodules (`src/libpng`, `src/mozjpeg`).
- **Performance expectations:** `ect` is invoked at `-3` (default post-squeeze) and `-9` (`-max` / lossless JPEG). Because `-max` explicitly trades runtime for bytes and native `ect` is absent on Linux anyway, scalar WASM under `wazy` is a pure capability win on Linux. *Empirical (requires `/prototype`):* verify default-Mode `-3` latency overhead on Linux (does adding `ect.wasm` noticeably slow default-Mode PNG/JPEG runs if users install all tools?) and stack size.

### 4. `cjxl` & `ssimulacra2` (`libjxl/libjxl` `v0.13.0`) — Deferred C++ Candidates

- **Builds on:** [`docs/research/wasm-candidate-tools.md:114-150`](./wasm-candidate-tools.md#L114-L150).
- **Upstream status checked (2026-12-25):** Latest release remains [`v0.13.0`](https://github.com/libjxl/libjxl/releases/tag/v0.13.0) (2026-11-11), with static Linux `.tar.lz` (already installed natively by ADR 0003) and Windows deflate64 `.zip` / `.7z`, and **still no macOS binaries**. Recent commits through `2026-12-16` (`191cf7e134`) do not add macOS release assets or a thread-less WASI `jxl_threads` build.
- **Platform gaps:** `darwin/amd64`, `darwin/arm64`, and `windows/amd64` (3/5) for both `cjxl` and `ssimulacra2` ([`toolmanager.go:213-223,248-258`](../../toolmanager.go#L213-L223)).
  - Note: For `windows/amd64`, ADR 0003 already documents the cleaner native upgrade path — adding a qualifying pure-Go deflate64 decompressor unlocks native `cjxl.exe` and `ssimulacra2.exe` directly from upstream `jxl-x64-windows-static.zip` ([ADR 0003](../adr/0003-pure-go-archive-decompression.md#L36)).
  - For `-perceptual`, `dssim.wasm` already provides 5/5 coverage at `1.33–1.71 ms` under `wazy`; for `-lossless` JXL on macOS, `brew install jpeg-xl` covers `cjxl`.
- **Rust / Zig `ssimulacra2` alternatives assessed (out of scope):**
  - [`rust-av/ssimulacra2`](https://github.com/rust-av/ssimulacra2) (`39` stars, BSD-2-Clause, library crate only) + [`rust-av/ssimulacra2_bin`](https://github.com/rust-av/ssimulacra2_bin) (`43` stars, `ssimulacra2_rs v0.5.2`, last pushed 2025-07-16): **Incompatible with `picrunch`'s CLI and stdout contract.** [`perceptual.go:286,332-342`](../../perceptual.go#L286) invokes `<ssimulacra2> <refPNG> <dec>` and parses the first whitespace field as a float, whereas [`ssimulacra2_bin/src/main.rs#L24,L187`](https://github.com/rust-av/ssimulacra2_bin/blob/main/src/main.rs#L187) requires an `image` subcommand (`ssimulacra2_rs image <src> <dst>`), prints `Score: <float>` (breaking `parseMetric`), and hardcodes sRGB/BT709 ignoring ICC profiles ([`main.rs#L151-L179`](https://github.com/rust-av/ssimulacra2_bin/blob/main/src/main.rs#L151-L179)).
  - `fssimu2` (Zig): would introduce a Zig toolchain into `wasi.yml` and is not an upstream reference implementation.
- **Verdict:** Keep `cjxl.wasm` and `ssimulacra2.wasm` deferred.

---

## Q3: Build / CI Cost, Release Size & Reproducibility Impact

### Measured baseline (`v0.5.0`, WASI run [`51760982819`](https://github.com/charlesroper/picrunch/actions/runs/51760982819))

| Job in `.github/workflows/wasi.yml` | Duration | Output asset(s) | `v0.5.0` size |
|---|---:|---|---:|
| `gifsicle` | 33 s | `gifsicle.wasm` | `277,618 B` |
| `icotool` | 37 s | `icotool.wasm` | `242,952 B` |
| `mozjpeg` | 39 s | `cjpeg.wasm`, `jpegtran.wasm` | `986,521 B` |
| `pngquant` | 45 s | `pngquant.wasm` | `769,229 B` |
| `dssim` | 47 s | `dssim.wasm` | `1,391,503 B` |
| `avifenc` *(critical path)* | **2 m 25 s** | `avifenc.wasm`, `avifdec.wasm` | `6,943,523 B` |
| `Smoke (arm64)` / `Smoke (amd64)` | 14 s / 21 s | — (`wasm-checksums.txt`) | `631 B` |
| `publish` | 14 s | GitHub Release upload | — |
| **Total wall time / asset total** | **3 m 39 s** | **8 `.wasm` modules** | **`10,611,346 B` (`10.12 MiB`)** |

### Incremental cost per candidate

| Candidate | New CI job(s) & est. runtime | Critical-path impact | New upstream pins / files | Est. release size delta *(empirical)* | Reproducibility & smoke impact |
|---|---|---|---|---|---|
| **`ect`** | 1 CMake C++ job (~45–90 s) | **~0 s** (parallel with `avifenc`) | 3 tarballs (`ect` + `libpng`/`mozjpeg` submodules) | ~`0.5–1.0 MiB` (+5%–10%) | Standard `SOURCE_DATE_EPOCH` + `llvm-strip` + dual-dispatch `wasm-checksums.txt` diff; adds `ect` assertions to dual-arch `smoke`. |
| **`oxipng`** | 1 Rust job (~45–60 s, like `pngquant`/`dssim`) | **~0 s** | 1 tarball (`oxipng`) + committed `oxipng.Cargo.lock` (~17 KiB) | ~`0.6–1.2 MiB` (+6%–12%) | High reproducibility confidence (identical Rust + `wasi-sdk` pattern); adds `oxipng` case to `smoke` (isolated `PATH`). |
| **`libwebp` trio** | 1 CMake C job (~60–90 s) | **~0 s** | 2 tarballs (`libwebp` + SourceForge `giflib`); reuses `zlib`/`libpng`/`libjpeg-turbo` | ~`1.5–2.5 MiB` (+15%–25%, 3 files) | Standard `llvm-strip` + dual-dispatch check; adds SourceForge mirror fragility and version-sync coupling with `toolmanager.go:124`; adds 3 modules to `smoke`. |
| **`libjxl` (`cjxl` + `ssimulacra2`)** | 1 heavy C++ CMake job (~3–6 min) | **+1–4 min (becomes new critical path)** | 6+ tarballs (`libjxl`, `highway`, `brotli`, `skcms`, plus reused libs) + `jxl_threads` stub | ~`6–12 MiB` (+60%–120%, 2 large files) | Heavy patch/pin maintenance; high risk of compile-time/stack tuning churn across upgrades. |

Because `wasi.yml` runs all build jobs in parallel, adding `ect`, `oxipng`, or `libwebp` individually does **not** extend `wasi.yml`'s 3 m 39 s wall time (only `libjxl` would). The real cost of adding `oxipng` or `libwebp` is ongoing pin maintenance, lockfile/patch churn, dual-dispatch reproducibility checks, and release bloat for modules that zero supported platforms download.

---

## Q4: Recommended Sequencing & Proposed Follow-up Tickets

1. **Ticket A (Recommended next): Prototype & wire `ect.wasm` (ADR 0002 deferred C++ wave).**
   - Scope: Build `ect.wasm` in `.github/workflows/wasi.yml` (`-DECT_MULTITHREADING=OFF -DCMAKE_CXX_STANDARD=11`, `codec.cpp` EH patch, `support.cpp` `utime` stub, setjmp-free vendored `libpng`/`mozjpeg`), verify byte-reproducibility across two dispatches, smoke-test on `amd64`/`arm64`, benchmark default `-3` and `-max` `-9` latency under `wazy` to confirm default-Mode PNG/JPEG runs do not regress unacceptably on Linux, and wire `wasm: wasmSource("ect")` into [`toolmanager.go:179-189`](../../toolmanager.go#L179-L189).
2. **Ticket B (Optional, small): Evaluate switching Linux `oxipng` Catalogue assets from `-gnu` to `-musl`.**
   - Scope: Benchmark `oxipng-10.2.1-*-unknown-linux-musl.tar.gz` vs `-unknown-linux-gnu.tar.gz` on multi-core PNG workloads; if within noise, update [`toolmanager.go:171-172`](../../toolmanager.go#L171-L172) and ADR 0001 so native `oxipng` runs statically on Alpine/musl alongside `libwebp`, `pngquant` (`amd64`), `cjxl`, and `ssimulacra2`.
3. **Explicitly defer / close out as `wontfix` for now:**
   - Do **not** build `oxipng.wasm` or `cwebp.wasm`/`dwebp.wasm`/`gif2webp.wasm` under ADR 0002 Decision 4. Reopen only if `picrunch` adopts an explicit hermetic/all-WASM product goal (Policy Option C) or expands official targets beyond the five ADR 0001 platforms.
   - Keep `cjxl.wasm` and `ssimulacra2.wasm` deferred; monitor pure-Go deflate64 availability for native `windows/amd64` (ADR 0003).
4. **Keep `#56` (`svgm`) independent:** If `#56` recommends adopting `svgm`, its `wasm32-wasip1` module naturally fits ADR 0002's gap-filling rule (`linux/arm64` + zero-Node SVG) without changing Decision 4.

---

## Empirical Questions Requiring a `/prototype` (Not Answered by Static Inspection)

- **`ect.wasm` runtime overhead in default Mode:** Because `losslessPNG` (`pipeline.go:470-478`) and `handleJPEG` (`pipeline.go:510-514`) run `ect -3` automatically whenever `ect` is present, a `/prototype` should measure `ect.wasm -3` wall time under `wazy` on `bench-corpus-v1` to confirm installing `ect.wasm` on Linux does not slow default-Mode runs disproportionately.
- **`oxipng.wasm` speed & size (only if Policy Option B/C is ever chosen):** Measure `-o 2` (C `libdeflate`, with and without `CFLAGS_wasm32_wasip1="-O2 -msimd128"`) and `-o max -Z` (single-threaded Rust `zopfli`) under `wazy` vs native on small flat PNGs and large photographic PNGs.
- **`oxipng` musl vs glibc native allocator speed (for Ticket B):** Compare official `oxipng-10.2.1-x86_64-unknown-linux-musl` vs `-gnu` on multi-threaded `-o 2` and `-o max -Z` runs.
