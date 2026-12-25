# Benchmark baseline: `v0.4.0` (`amd64` and `arm64`)

- **Run:** [`51580495106`](https://github.com/charlesroper/picrunch/actions/runs/51580495106) (`workflow_dispatch` on `main` at `dc53f77`)
- **Baseline ref:** `v0.4.0` (`baseline_ref=v0.4.0`, `rounds=8`)
- **Corpus:** [`bench-corpus-v1`](https://github.com/charlesroper/picrunch/releases/tag/bench-corpus-v1) (`bench-corpus-v1.tar.gz`, 3.00 MiB, SHA-256 `c2b01ede02a71f99b5266edbe1a537c3ab75494d6ffcb76ae6861efcbbda1baa`)
- **Related issues:** Phase 3 (`#35`, `#36`, `#37`, `#38`, all closed), Phase 4 (`#39`)

## What we tested

The GitHub Actions workflow (`.github/workflows/bench.yml`) ran on two Linux servers (`ubuntu-24.04` for `amd64`, `ubuntu-24.04-arm` for `arm64`) with the 5-file image set in `bench-corpus-v1`: a natural photo JPEG, a flat graphic PNG, a **Photographic PNG** (verified to trigger `pngquant` exit `99`), an animated GIF, and a multi-size ICO.

We compared three setups in 8 interleaved rounds:
- **Baseline:** `picrunch` `v0.4.0` with its released `.wasm` tools.
- **Candidate:** `main` (`dc53f77`) with the same `.wasm` tools (so both WASM setups should match).
- **Native:** native tools from the **Catalogue** and Ubuntu packages, as a speed reference (`ssimulacra2` omitted for `dssim` parity; stock `cjpeg` skipped; `arm64` has no native `dssim`).

## How the run went

The run passed on both servers with **0 warnings**, **0 errors**, and `invariant: true`:
- `amd64`: **11 min 41 s** (limit: 25 min)
- `arm64`: **9 min 23 s** (limit: 25 min)

All correctness checks passed: exit codes matched, every **Optimised output** and **Variant** was valid and decodable, and byte counts matched exactly (`2.521 MiB`, `0.00%` drift).

## Results

### Tier C — Full 5-file batch in `-perceptual` Mode (`-jobs 0`)

| Arch | Metric | WASM baseline | WASM candidate | vs base | Native ref | Native vs candidate |
| --- | --- | ---: | ---: | --- | ---: | --- |
| `amd64` | Wall time (`sec/op`) | 32.6 s | 32.6 s | `~` | 3.38 s | **-89.66%** (`p=0.000`) |
| `amd64` | CPU time (`cpu-sec/op`) | 47.45 s | 47.96 s | `~` (`p=1.000`) | 8.52 s | **-82.23%** (`p=0.000`) |
| `amd64` | Peak RSS | 630 MiB | 846 MiB | `~` (`p=0.798`) | 66.7 MiB | **-92.12%** (`p=0.000`) |
| `amd64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) | 1.589 MiB | -36.97% |
| `arm64` | Wall time (`sec/op`) | 25.69 s | 25.33 s | `~` (`p=0.279`) | 2.14 s | **-91.57%** (`p=0.000`) |
| `arm64` | CPU time (`cpu-sec/op`) | 32.18 s | 32.11 s | `~` (`p=0.878`) | 3.59 s | **-88.83%** (`p=0.000`) |
| `arm64` | Peak RSS | 558 MiB | 600 MiB | `~` (`p=0.279`) | 23.3 MiB | **-96.12%** (`p=0.000`) |
| `arm64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) | 1.661 MiB | -34.11% |

> Note: Native `out-bytes` differs from WASM because the native arm mixes **Catalogue** prebuilts and Ubuntu packages, and `arm64` lacks native `dssim`. Only compare WASM candidate vs WASM baseline for byte-size drift.

### Tier B — Cold vs warm CLI startup (single small image)

| Arch | Benchmark | WASM baseline | WASM candidate | vs base | Native ref | Native vs candidate |
| --- | --- | ---: | ---: | --- | ---: | --- |
| `amd64` | `TierBCold-4` | 1.108 s | 1.105 s | `~` (`p=0.798`) | 0.324 s | **-70.67%** (`p=0.000`) |
| `amd64` | `TierBWarm-4` | 1.109 s | 1.095 s | -1.26% (`p=0.005`) | 0.321 s | **-70.67%** (`p=0.000`) |
| `arm64` | `TierBCold-4` | 0.829 s | 0.832 s | `~` (`p=0.878`) | 0.298 s | **-64.13%** (`p=0.000`) |
| `arm64` | `TierBWarm-4` | 0.827 s | 0.827 s | `~` (`p=0.798`) | 0.297 s | **-64.07%** (`p=0.000`) |

Cold and warm startup times are identical today because `picrunch` does not yet have a disk compilation cache (planned for Phase 4 `#41`).

### Tier A — Per-tool warm microbenchmarks (`-jobs 1`, `n=8`)

| Tool | `amd64` WASM (base / cand) | `amd64` native vs cand | `arm64` WASM (base / cand) | `arm64` native vs cand |
| --- | ---: | --- | ---: | --- |
| `avifenc` | 42.94 ms / 55.46 ms (`p=0.105`) | 9.14 ms (**-83.52%**, `p=0.000`) | 43.35 ms / 42.83 ms (`p=0.959`) | 10.55 ms (**-75.37%**, `p=0.000`) |
| `avifdec` | 23.28 ms / 21.29 ms (`p=0.105`) | 3.96 ms (**-81.42%**, `p=0.000`) | 15.76 ms / 15.17 ms (`p=0.798`) | 4.54 ms (**-70.05%**, `p=0.000`) |
| `dssim` | 4.07 ms / 4.06 ms (`p=1.000`) | 2.97 ms (**-26.90%**, `p=0.000`) | 3.82 ms / 5.28 ms (`p=0.130`) | _not available on `arm64`_ |
| `pngquant` | 0.86 ms / 0.86 ms (`p=0.878`) | 1.77 ms (**+105.58%**, `p=0.000`) | 0.91 ms / 0.92 ms (`p=0.878`) | 1.56 ms (**+69.51%**, `p=0.000`) |
| `cjpeg` | 6.53 ms / 6.14 ms (`p=0.505`) | _skipped (no MozJPEG)_ | 5.54 ms / 5.52 ms (`p=0.959`) | _skipped (no MozJPEG)_ |
| `gifsicle` | 0.86 ms / 0.90 ms (`p=0.505`) | 1.22 ms (**+35.04%**, `p=0.000`) | 0.93 ms / 0.98 ms (`p=0.505`) | 1.10 ms (`~`, `p=0.083`) |

## Key takeaways

1. **The harness is reliable.** Baseline and candidate produced identical `out-bytes` across all 8 rounds on both servers, with no false regressions above the 5% noise floor.
2. **Focus Phase 4 on heavy codecs and startup caching.**
   - `avifenc` (AVIF **Variant** encoder) and `avifdec` account for the largest WASM-vs-native gap (**70–84%** slower than native).
   - `dssim` is **27%** slower than native on `amd64`.
   - CLI startup pays ~`0.5–0.8 s` overhead compared to native because there is no disk compilation cache yet (`#41`).
3. **Warm in-process WASM beats native subprocesses for tiny tools.** On small inputs, `pngquant` and `gifsicle` run faster inside `wazero` than spawning a native process (`+35%` to `+106%` slower native due to process-launch overhead).
4. **Memory footprint is a major gap.** Tier C peak RSS is **600–846 MiB** in WASM versus **23–67 MiB** native.

## Fixes discovered during initial live bring-up

- `eb9149f`: removed backslash inside a Python f-string in `.github/workflows/bench.yml` (`verify_wasm_arm`), caught by run `51576009506`.
- `dc53f77`: switched `BenchmarkTierACjpeg` in `bench_test.go` from `photographic.png` to `photo.jpg`, because `cjpeg.wasm` disables PNG decoding (production `handleJPEG` only feeds JPEGs to `cjpeg`).
