# Benchmark round 2: C SIMD128 + LTO (`avifenc`, `avifdec`, `cjpeg`, `jpegtran`)

- **Run A (`-O3 -msimd128 -flto`, all 4 C modules):**
  - Benchmark run: [`51599300124`](https://github.com/charlesroper/picrunch/actions/runs/51599300124) (`workflow_dispatch` on `ticket/42-c-o3-simd-lto` at `11a1e06`)
  - WASI build runs: [`51598353179`](https://github.com/charlesroper/picrunch/actions/runs/51598353179) (benchmarked) and [`51600530872`](https://github.com/charlesroper/picrunch/actions/runs/51600530872) (reproducibility rebuild)
- **Run B (`-O2 -msimd128 -flto`, `avifenc` only):**
  - Benchmark run: [`51601623959`](https://github.com/charlesroper/picrunch/actions/runs/51601623959) (`workflow_dispatch` on `ticket/42-c-o3-simd-lto` at `d65d330`)
  - WASI build runs: [`51601091009`](https://github.com/charlesroper/picrunch/actions/runs/51601091009) (benchmarked) and [`51603126256`](https://github.com/charlesroper/picrunch/actions/runs/51603126256) (reproducibility rebuild)
- **Baseline ref:** `v0.4.0` (`baseline_ref=v0.4.0`, `rounds=8`)
- **Corpus:** [`bench-corpus-v1`](https://github.com/charlesroper/picrunch/releases/tag/bench-corpus-v1) (`bench-corpus-v1.tar.gz`, 3.00 MiB, SHA-256 `c2b01ede02a71f99b5266edbe1a537c3ab75494d6ffcb76ae6861efcbbda1baa`)
- **Related issues:** Phase 4 (`#39`), ticket `#42`

## What we tested

We evaluated WebAssembly SIMD128 and LTO on the four compute-heavy C WASI modules (`avifenc`, `avifdec`, `cjpeg`, `jpegtran`) and vendored `libjpeg-turbo` inside `.github/workflows/wasi.yml`. Native SIMD assembly stayed off, AOM stayed single-threaded generic (`-DCONFIG_MULTITHREAD=0 -DAOM_TARGET_CPU=generic`), the 16 MiB stack stayed on `avifenc` and `avifdec`, relaxed SIMD stayed off, and `gifsicle` and `icotool` were untouched.

Both candidate runs sit on top of Round 1 (Rust SIMD128 + fat LTO on `dssim` and `pngquant`) and Round 3 (disk compilation cache in `wasm.go`), so Tier B and Tier C reflect the combined gain over `v0.4.0`. Tier A isolates each module.

### Run A: `-O3 -msimd128 -flto` on all four C modules (`11a1e06`)

All 6 build jobs and both `Smoke (amd64)` and `Smoke (arm64)` passed in `51598353179` and `51600530872`. Benchmark run `51599300124` passed on both architectures with `invariant: true` (`amd64`: **5 min 44 s**; `arm64`: **6 min 14 s**).

#### Run A — Tier A per-tool microbenchmarks (`-jobs 1`, `n=8`)

| Tool | `amd64` base → cand | `amd64` vs base | `arm64` base → cand | `arm64` vs base |
| --- | ---: | --- | ---: | --- |
| `avifenc` | 32.81 ms → 29.68 ms | **-9.54%** (`p=0.021`) | 28.91 ms → 24.89 ms | **-13.89%** (`p=0.000`) |
| `avifdec` | 3.645 ms → 3.710 ms | `~` (`p=1.000`) | 3.381 ms → 3.296 ms | `~` (`p=0.065`) |
| `cjpeg` | 3.443 ms → 3.288 ms | `~` (`p=0.065`) | 3.898 ms → 3.764 ms | **-3.44%** (`p=0.003`) |
| `dssim` | 3.051 ms → 1.767 ms | **-42.09%** (`p=0.002`) | 3.001 ms → 1.976 ms | **-34.14%** (`p=0.000`) |
| `pngquant` | 525.4 µs → 459.7 µs | **-12.50%** (`p=0.038`) | 466.9 µs → 446.9 µs | `~` (`p=0.083`) |
| `gifsicle` | 417.0 µs → 396.3 µs | `~` (`p=0.442`) | 413.5 µs → 393.5 µs | `~` (`p=0.105`) |

#### Run A — Tier C full 5-file batch (`-perceptual`, `-jobs 0`)

| Arch | Metric | WASM baseline (`v0.4.0`) | WASM candidate | vs base |
| --- | --- | ---: | ---: | --- |
| `amd64` | Wall time (`sec/op`) | 16.51 s | 13.58 s | **-17.71%** (`p=0.000`) |
| `amd64` | CPU time (`cpu-sec/op`) | 25.37 s | 17.34 s | **-31.64%** (`p=0.002`) |
| `amd64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) |
| `arm64` | Wall time (`sec/op`) | 18.42 s | 14.79 s | **-19.74%** (`p=0.000`) |
| `arm64` | CPU time (`cpu-sec/op`) | 23.25 s | 17.20 s | **-26.03%** (`p=0.000`) |
| `arm64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) |

#### Run A — Module sizes and reproducibility (`51598353179` == `51600530872`)

| Module | `v0.4.0` size | Candidate size | Delta | Reproducibility SHA-256 |
| --- | ---: | ---: | ---: | --- |
| `avifenc.wasm` | 4,290,755 B | 6,156,926 B | +1,866,171 B (**+43.49%**) | `64fc43aaee8254f78fdea0ce6e3a9c3f705ae6c69105aa9e6a0623c69b486bf1` |
| `avifdec.wasm` | 1,716,050 B | 1,980,748 B | +264,698 B (**+15.42%**) | `1eeda109e5afb3e0aeea12bae22983386bd690b8d7eaea6e656891714e40d624` |
| `cjpeg.wasm` | 585,692 B | 509,709 B | -75,983 B (**-12.97%**) | `ef33a71d2d13bff80dd42f3323b8b3dbbb29b027fe70df5258e02c921b329131` |
| `jpegtran.wasm` | 400,829 B | 341,918 B | -58,911 B (**-14.70%**) | `020675ce20b3d018beac14eeeb474106c983fec970175ede09eb986dda9e5de9` |

#### Run A — Strict gate decision

- **Revert `avifdec.wasm`:** `TierAAvifdec` showed no statistically significant speedup (`p=1.000` `amd64`, `p=0.065` `arm64`).
- **Revert `cjpeg.wasm` and `jpegtran.wasm` (`mozjpeg`):** `cjpeg.wasm` shrank by `-12.97%` and `jpegtran.wasm` shrank by `-14.70%`, and the lossless `jpegtran` smoke test passed, but `TierACjpeg` did not clear `>5%` speedup at `p < 0.05` (`~` at `p=0.065` on `amd64`, `-3.44%` at `p=0.003` on `arm64`).
- **Retest `avifenc.wasm` with `-O2`:** `TierAAvifenc` cleared the speed gate (`-9.54%` `amd64`, `-13.89%` `arm64`), but `+43.49%` size growth exceeded the `25%` budget without clearing the `>15%` speedup exception.

### Run B: `-O2 -msimd128 -flto` on `avifenc` only (`d65d330`)

We reverted `mozjpeg`, vendored `libjpeg-turbo`, and `avifdec` to baseline flags and changed `avifenc` from `-O3` to `-O2` with `-msimd128 -flto` (keeping `-DCMAKE_C_FLAGS="-DPNG_SETJMP_NOT_SUPPORTED"` and `-DCMAKE_EXE_LINKER_FLAGS="-Wl,-z,stack-size=16777216 -flto"`).

All 6 build jobs and both `Smoke (amd64)` and `Smoke (arm64)` passed in `51601091009` and `51603126256` (`avifenc` linked cleanly against baseline non-LTO `libjpeg.a`). Benchmark run `51601623959` passed on both architectures with `invariant: true` (`amd64`: **7 min 49 s**; `arm64`: **7 min 55 s**).

#### Run B — Tier C full 5-file batch (`-perceptual`, `-jobs 0`)

| Arch | Metric | WASM baseline (`v0.4.0`) | WASM candidate | vs base | Native ref | Native vs cand |
| --- | --- | ---: | ---: | --- | ---: | ---: |
| `amd64` | Wall time (`sec/op`) | 23.77 s | 19.49 s | **-18.00%** (`p=0.000`) | 2.788 s | -85.70% (`p=0.000`) |
| `amd64` | CPU time (`cpu-sec/op`) | 33.30 s | 25.04 s | **-24.80%** (`p=0.000`) | 6.859 s | -72.61% (`p=0.000`) |
| `amd64` | Peak RSS | 807.9 MiB | 625.8 MiB | `~` (`p=0.195`) | 67.45 MiB | -89.22% (`p=0.000`) |
| `amd64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) | 1.589 MiB | -36.97% (`p=0.000`) |
| `arm64` | Wall time (`sec/op`) | 24.95 s | 20.43 s | **-18.11%** (`p=0.000`) | 2.119 s | -89.63% (`p=0.000`) |
| `arm64` | CPU time (`cpu-sec/op`) | 31.66 s | 24.25 s | **-23.41%** (`p=0.000`) | 3.540 s | -85.40% (`p=0.000`) |
| `arm64` | Peak RSS | 584.3 MiB | 530.9 MiB | **-9.13%** (`p=0.050`) | 23.25 MiB | -95.62% (`p=0.000`) |
| `arm64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) | 1.661 MiB | -34.11% (`p=0.000`) |

#### Run B — Tier B cold vs warm CLI startup (`corpus-images/flat.png`, default Mode)

| Arch | Benchmark | WASM baseline | WASM candidate | vs base | Native ref | Native vs cand |
| --- | --- | ---: | ---: | --- | ---: | ---: |
| `amd64` | `TierBCold-4` | 0.852 s | 0.766 s | **-10.15%** (`p=0.000`) | 0.258 s | -66.33% (`p=0.000`) |
| `amd64` | `TierBWarm-4` | 0.850 s | 0.504 s | **-40.71%** (`p=0.000`) | 0.260 s | -48.49% (`p=0.000`) |
| `arm64` | `TierBCold-4` | 0.813 s | 0.722 s | **-11.12%** (`p=0.000`) | 0.288 s | -60.07% (`p=0.000`) |
| `arm64` | `TierBWarm-4` | 0.811 s | 0.465 s | **-42.66%** (`p=0.000`) | 0.290 s | -37.69% (`p=0.000`) |

#### Run B — Tier A per-tool microbenchmarks (`-jobs 1`, `n=8`)

| Tool | `amd64` base → cand | `amd64` vs base | `arm64` base → cand | `arm64` vs base |
| --- | ---: | --- | ---: | --- |
| `avifenc` | 43.50 ms → 38.52 ms | **-11.43%** (`p=0.000`) | 39.81 ms → 34.65 ms | **-12.96%** (`p=0.000`) |
| `avifdec` | 4.264 ms → 4.516 ms | `~` (`p=0.195`) | 4.314 ms → 4.180 ms | `~` (`p=0.130`) |
| `dssim` | 3.479 ms → 2.882 ms | `~` (`p=0.105`) | 4.084 ms → 3.440 ms | **-15.76%** (`p=0.002`) |
| `pngquant` | 1,250.6 µs → 657.3 µs | **-47.44%** (`p=0.002`) | 826.3 µs → 800.4 µs | `~` (`p=0.083`) |
| `cjpeg` | 5.764 ms → 5.547 ms | `~` (`p=0.645`) | 4.735 ms → 5.011 ms | `~` (`p=0.645`) |
| `gifsicle` | 607.2 µs → 583.5 µs | `~` (`p=0.065`) | 737.5 µs → 730.2 µs | `~` (`p=0.798`) |

#### Run B — Module sizes and reproducibility (`51601091009` == `51603126256`)

| Module | `v0.4.0` size | Candidate size | Delta | Reproducibility SHA-256 |
| --- | ---: | ---: | ---: | --- |
| `avifenc.wasm` | 4,290,755 B | 4,764,705 B | +473,950 B (**+11.05%**) | `4c5d57f323adcf40bf1310e15418fe0f6270cf2cd8dbf3a3363854abfad0abe7` |
| `avifdec.wasm` | 1,716,050 B | 1,716,050 B | 0 B (`+0.00%`) | `10af5d2404a816d18a8fefba80d4c07c7715fa9555979cc228eae17b4a1ab8d3` |
| `cjpeg.wasm` | 585,692 B | 585,692 B | 0 B (`+0.00%`) | `5f1af946929990d4ac800667287f757b7ddfb0ee5e6b7930b7544fb4125a9af6` |
| `jpegtran.wasm` | 400,829 B | 400,829 B | 0 B (`+0.00%`) | `b6a41bd9fd06c5949a48fb23799f5150f16bd0fd078622802a4e5660b3fc3df6` |
| `dssim.wasm` | 1,379,579 B | 1,391,503 B | +11,924 B (`+0.86%`) | `97fe7fa121a526a8d696907f14cd1129197976cfcd4a068db882e232ef246bda` |
| `pngquant.wasm` | 767,708 B | 769,229 B | +1,521 B (`+0.20%`) | `932c9866d8a57a2a44a6aeb72c8ab087bf0335d2c69c2961a0a76f2612b02131` |
| `gifsicle.wasm` | 277,618 B | 277,618 B | 0 B (`+0.00%`) | `e79812d3060e7cfa7ddef1fb470e3e73a46a4d47a7b1cfc7c03579fbe1d36d9e` |
| `icotool.wasm` | 242,529 B | 242,529 B | 0 B (`+0.00%`) | `0bd2ac4ade52ef569583e873b3c4763f688c0c92ee8e223fd11b9b19bece3c4f` |

All eight modules matched byte-for-byte across both independent `wasi.yml` rebuilds of commit `d65d330`.

## Final gate decision

- **Keep `avifenc.wasm` (`-O2 -msimd128 -flto`):** `TierAAvifenc` is **-11.43%** (`p=0.000`) on `amd64` and **-12.96%** (`p=0.000`) on `arm64`, size grew **+11.05%** (`≤25%` budget), invariants passed (`invariant: true`, `0.00%` `out-bytes` drift), and rebuilds are byte-identical.
- **Keep `avifdec.wasm`, `cjpeg.wasm`, and `jpegtran.wasm` at baseline flags:** none cleared the strict Round 2 gate under `-O3 -msimd128 -flto`.
