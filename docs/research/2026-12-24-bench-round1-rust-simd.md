# Benchmark round 1: Rust SIMD128 + fat LTO (`dssim`, `pngquant`)

- **Benchmark run:** [`51593659829`](https://github.com/charlesroper/picrunch/actions/runs/51593659829) (`workflow_dispatch` on `ticket/40-rust-simd-dual-smoke` at `c996132`)
- **WASI build runs:** [`51593194306`](https://github.com/charlesroper/picrunch/actions/runs/51593194306) (benchmarked) and [`51595765307`](https://github.com/charlesroper/picrunch/actions/runs/51595765307) (reproducibility rebuild)
- **Baseline ref:** `v0.4.0` (`baseline_ref=v0.4.0`, `rounds=8`)
- **Corpus:** [`bench-corpus-v1`](https://github.com/charlesroper/picrunch/releases/tag/bench-corpus-v1) (`bench-corpus-v1.tar.gz`, 3.00 MiB, SHA-256 `c2b01ede02a71f99b5266edbe1a537c3ab75494d6ffcb76ae6861efcbbda1baa`)
- **Related issues:** Phase 4 (`#39`), ticket `#40`

## What we tested

We expanded the combined eight-module `smoke` job in `.github/workflows/wasi.yml` to run on both `ubuntu-24.04` (`amd64`) and `ubuntu-24.04-arm` (`arm64`) with `fail-fast: false`.

We built `dssim.wasm` and `pngquant.wasm` with WebAssembly SIMD128, fat LTO, and one codegen unit for Rust:
- `CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS="-C target-feature=+simd128"`
- `CARGO_PROFILE_RELEASE_LTO=fat`
- `CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1`

`pngquant`'s `CFLAGS_wasm32_wasip1` (`-DPNG_SETJMP_NOT_SUPPORTED`) stayed unchanged to isolate the Rust change. We compared the new `.wasm` set against `v0.4.0` in 8 interleaved rounds on both `amd64` and `arm64`.

## How the runs went

Both `wasi.yml` runs passed all 6 build jobs and both `Smoke (amd64)` and `Smoke (arm64)` jobs.

The benchmark run passed on both servers with `invariant: true`:
- `amd64`: **11 min 36 s** (limit: 25 min)
- `arm64`: **9 min 27 s** (limit: 25 min)

All correctness checks passed: exit codes matched, every **Optimised output** and **Variant** was valid and decodable, and total `out-bytes` matched `v0.4.0` exactly (`2.521 MiB`, `0.00%` drift).

## Results

### Tier C — Full 5-file batch in `-perceptual` Mode (`-jobs 0`)

| Arch | Metric | WASM baseline (`v0.4.0`) | WASM candidate | vs base |
| --- | --- | ---: | ---: | --- |
| `amd64` | Wall time (`sec/op`) | 32.24 s | 31.15 s | **-3.38%** (`p=0.000`) |
| `amd64` | CPU time (`cpu-sec/op`) | 47.76 s | 44.51 s | `~` (`p=0.442`) |
| `amd64` | Peak RSS | 619.4 MiB | 638.9 MiB | `~` (`p=0.645`) |
| `amd64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) |
| `arm64` | Wall time (`sec/op`) | 25.15 s | 24.83 s | `~` (`p=0.130`) |
| `arm64` | CPU time (`cpu-sec/op`) | 31.95 s | 31.16 s | **-2.46%** (`p=0.038`) |
| `arm64` | Peak RSS | 564.4 MiB | 611.3 MiB | `~` (`p=0.798`) |
| `arm64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) |

### Tier B — Cold vs warm CLI startup (`corpus-images/flat.png`, default Mode)

| Arch | Benchmark | WASM baseline | WASM candidate | vs base | Native ref | Native vs candidate |
| --- | --- | ---: | ---: | --- | ---: | --- |
| `amd64` | `TierBCold-4` | 1.101 s | 0.962 s | **-12.65%** (`p=0.000`) | 0.321 s | **-66.65%** (`p=0.000`) |
| `amd64` | `TierBWarm-4` | 1.089 s | 0.954 s | **-12.42%** (`p=0.000`) | — | — |
| `arm64` | `TierBCold-4` | 0.824 s | 0.729 s | **-11.62%** (`p=0.000`) | 0.295 s | **-59.55%** (`p=0.000`) |
| `arm64` | `TierBWarm-4` | 0.821 s | 0.729 s | **-11.19%** (`p=0.000`) | — | — |

Default-Mode `flat.png` does not invoke `dssim.wasm`. The **11–13%** drop in Tier B wall and CPU time comes from `pngquant.wasm`.

### Tier A — Per-tool warm microbenchmarks (`-jobs 1`, `n=8`)

| Tool | `amd64` base → cand | `amd64` vs base | `arm64` base → cand | `arm64` vs base |
| --- | ---: | --- | ---: | --- |
| `dssim` | 4.073 ms → 3.096 ms | **-24.00%** (`p=0.007`) | 4.013 ms → 3.402 ms | **-15.22%** (`p=0.015`) |
| `pngquant` | 0.838 ms → 0.981 ms | `~` (`p=0.328`) | 0.845 ms → 0.893 ms | `~` (`p=0.798`) |
| `avifenc` | 43.56 ms → 52.95 ms | `~` (`p=0.721`) | 41.66 ms → 41.87 ms | `~` (`p=1.000`) |
| `avifdec` | 21.13 ms → 22.53 ms | `~` (`p=0.505`) | 17.92 ms → 14.28 ms | `~` (`p=0.234`) |
| `cjpeg` | 6.400 ms → 6.596 ms | `~` (`p=0.328`) | 5.373 ms → 5.405 ms | `~` (`p=0.505`) |
| `gifsicle` | 0.856 ms → 0.873 ms | `~` (`p=0.382`) | 0.811 ms → 0.860 ms | `~` (`p=0.279`) |

On `amd64`, `dssim.wasm` is now within **4.43%** of native `dssim` (`3.096 ms` vs `2.958 ms`, `p=0.015`).

## Module size and reproducibility

| Module | `v0.4.0` size | Candidate size | Delta | Reproducibility SHA-256 (`51593194306` == `51595765307`) |
| --- | ---: | ---: | ---: | --- |
| `dssim.wasm` | 1,379,579 B | 1,391,503 B | +11,924 B (**+0.86%**) | `97fe7fa121a526a8d696907f14cd1129197976cfcd4a068db882e232ef246bda` |
| `pngquant.wasm` | 767,708 B | 769,229 B | +1,521 B (**+0.20%**) | `932c9866d8a57a2a44a6aeb72c8ab087bf0335d2c69c2961a0a76f2612b02131` |

Both modules matched byte-for-byte across the two independent `wasi.yml` rebuilds of commit `c996132`.

## Gate decision

- **Keep `dssim.wasm`:** `TierADssim` is **-24.00%** (`p=0.007`) on `amd64` and **-15.22%** (`p=0.015`) on `arm64`, size grew **+0.86%**, invariants passed, and rebuilds are byte-identical.
- **Keep `pngquant.wasm`:** `TierBCold-4` and `TierBWarm-4` are **-12.65% / -12.42%** (`p=0.000`) on `amd64` and **-11.62% / -11.19%** (`p=0.000`) on `arm64`, `TierAPngquant` shows no regression beyond noise, size grew **+0.20%**, invariants passed, and rebuilds are byte-identical.

## Fixes discovered during implementation

- `c996132`: switched from `RUSTFLAGS="-C target-feature=+simd128 -C lto=fat -C codegen-units=1"` (failed in run [`51592781611`](https://github.com/charlesroper/picrunch/actions/runs/51592781611) because `rustc` rejects `-C lto=fat` on `rlib` dependencies) to `CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS="-C target-feature=+simd128"`, `CARGO_PROFILE_RELEASE_LTO=fat`, and `CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1`.
