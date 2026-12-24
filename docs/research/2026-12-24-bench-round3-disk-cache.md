# Benchmark Round 3: WASM disk compilation cache (`amd64` and `arm64`)

- **Run:** [`51593097075`](https://github.com/charlesroper/picrunch/actions/runs/51593097075) (`workflow_dispatch` on `ticket/41-wasm-disk-cache` at `c46dbba`)
- **Baseline ref:** `v0.4.0` (`baseline_ref=v0.4.0`, `rounds=8`, blank `wasi_run_id` reusing `v0.4.0` `.wasm` modules)
- **Corpus:** [`bench-corpus-v1`](https://github.com/charlesroper/picrunch/releases/tag/bench-corpus-v1) (`bench-corpus-v1.tar.gz`, 3.00 MiB, SHA-256 `c2b01ede02a71f99b5266edbe1a537c3ab75494d6ffcb76ae6861efcbbda1baa`)
- **Related issues:** Phase 4 (`#39`), disk compilation cache (`#41`)

## What we tested

The GitHub Actions workflow (`.github/workflows/bench.yml`) ran on `ubuntu-24.04` (`amd64`, `INTEL(R) XEON(R) PLATINUM 8573C`) and `ubuntu-24.04-arm` (`arm64`) with the 5-file image set in `bench-corpus-v1`.

We left `wasi_run_id` blank so both WASM arms executed the exact same `v0.4.0` `.wasm` modules. This isolates the effect of persisting compiled `wazero` machine code under `<os.UserCacheDir()>/picrunch/wasm-cache`.

We compared three setups in 8 interleaved rounds:
- **Baseline:** `picrunch` `v0.4.0` (in-memory compilation cache only) with `v0.4.0` `.wasm` tools.
- **Candidate:** `ticket/41-wasm-disk-cache` (`c46dbba`) with the same `v0.4.0` `.wasm` tools.
- **Native:** native tools from the **Catalogue** and Ubuntu packages as a speed reference.

## How the run went

The run passed on both servers with **0 warnings**, **0 errors**, and `invariant: true`:
- `amd64`: **9 min 55 s** (limit: 25 min)
- `arm64`: **8 min 12 s** (limit: 25 min)

All correctness checks passed: exit codes matched, every **Optimised output** and **Variant** was valid and decodable, and total `out-bytes` matched exactly (`2.521 MiB`, `0.00%` drift on Tier C; `4.413 KiB`, `0.00%` drift on Tier B).

## Results

### Tier B — Cold vs warm CLI startup (single small image)

| Arch | Benchmark | WASM baseline | WASM candidate | vs base | Native ref | Native vs candidate |
| --- | --- | ---: | ---: | --- | ---: | --- |
| `amd64` | `TierBCold-4` wall (`sec/op`) | 1.062 s | 1.079 s | `+1.54%` (`p=0.002`) | 0.308 s | -71.41% (`p=0.000`) |
| `amd64` | `TierBWarm-4` wall (`sec/op`) | 1.051 s | 0.730 s | **-30.49%** (`p=0.000`) | 0.310 s | -57.59% (`p=0.000`) |
| `amd64` | `TierBCold-4` CPU (`cpu-sec/op`) | 1.244 s | 1.231 s | `~` (`p=0.105`) | 0.400 s | -67.53% (`p=0.000`) |
| `amd64` | `TierBWarm-4` CPU (`cpu-sec/op`) | 1.228 s | 0.883 s | **-28.09%** (`p=0.000`) | 0.400 s | -54.73% (`p=0.000`) |
| `amd64` | `TierBWarm-4` peak RSS | 100.13 MiB | 84.98 MiB | **-15.13%** (`p=0.000`) | 22.27 MiB | -73.79% (`p=0.000`) |
| `arm64` | `TierBCold-4` wall (`sec/op`) | 0.813 s | 0.832 s | `+2.30%` (`p=0.000`) | 0.288 s | -65.34% (`p=0.000`) |
| `arm64` | `TierBWarm-4` wall (`sec/op`) | 0.810 s | 0.558 s | **-31.14%** (`p=0.000`) | 0.287 s | -48.46% (`p=0.000`) |
| `arm64` | `TierBCold-4` CPU (`cpu-sec/op`) | 0.851 s | 0.852 s | `~` (`p=0.798`) | 0.332 s | -61.00% (`p=0.000`) |
| `arm64` | `TierBWarm-4` CPU (`cpu-sec/op`) | 0.847 s | 0.585 s | **-30.89%** (`p=0.000`) | 0.332 s | -43.32% (`p=0.000`) |
| `arm64` | `TierBWarm-4` peak RSS | 99.42 MiB | 94.50 MiB | `~` (`p=0.382`) | 23.25 MiB | -75.40% (`p=0.000`) |

### Tier C — Full 5-file batch in `-perceptual` Mode (`-jobs 0`)

| Arch | Metric | WASM baseline | WASM candidate | vs base | Native ref | Native vs candidate |
| --- | --- | ---: | ---: | --- | ---: | --- |
| `amd64` | Wall time (`sec/op`) | 29.88 s | 27.17 s | **-9.09%** (`p=0.007`) | 3.28 s | -87.92% (`p=0.000`) |
| `amd64` | CPU time (`cpu-sec/op`) | 40.72 s | 36.61 s | `~` (`p=0.130`) | 8.33 s | -77.25% (`p=0.000`) |
| `amd64` | Peak RSS | 687.2 MiB | 690.2 MiB | `~` (`p=0.878`) | 67.0 MiB | -90.30% (`p=0.000`) |
| `amd64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) | 1.589 MiB | -36.97% |
| `arm64` | Wall time (`sec/op`) | 24.78 s | 22.89 s | **-7.66%** (`p=0.021`) | 2.13 s | -90.71% (`p=0.000`) |
| `arm64` | CPU time (`cpu-sec/op`) | 31.72 s | 29.09 s | **-8.27%** (`p=0.002`) | 3.55 s | -87.81% (`p=0.000`) |
| `arm64` | Peak RSS | 567.7 MiB | 551.0 MiB | `~` (`p=0.442`) | 23.3 MiB | -95.78% (`p=0.000`) |
| `arm64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, all equal) | 1.661 MiB | -34.11% |

### Tier A — Per-tool warm microbenchmarks (`-jobs 1`, `n=8`)

All Tier A comparisons between baseline and candidate were statistically unchanged (`~`), as expected because Tier A measures already-compiled modules within one process:

| Tool | `amd64` WASM (base / cand) | `amd64` vs base | `arm64` WASM (base / cand) | `arm64` vs base |
| --- | ---: | --- | ---: | --- |
| `avifenc` | 53.19 ms / 52.59 ms | `~` (`p=0.382`) | 39.77 ms / 40.17 ms | `~` (`p=0.279`) |
| `avifdec` | 9.07 ms / 8.82 ms | `~` (`p=0.161`) | 4.28 ms / 4.28 ms | `~` (`p=0.798`) |
| `dssim` | 5.13 ms / 4.97 ms | `~` (`p=0.574`) | 4.57 ms / 3.99 ms | `~` (`p=0.442`) |
| `pngquant` | 1.16 ms / 1.49 ms | `~` (`p=0.279`) | 0.85 ms / 0.86 ms | `~` (`p=0.234`) |
| `cjpeg` | 6.89 ms / 6.87 ms | `~` (`p=1.000`) | 4.80 ms / 4.79 ms | `~` (`p=0.798`) |
| `gifsicle` | 0.76 ms / 0.77 ms | `~` (`p=0.574`) | 0.78 ms / 0.76 ms | `~` (`p=0.083`) |

## Key takeaways

1. **Warm CLI startup drops by ~31% on both architectures.** `TierBWarm-4` improves from `1.051 s` to `0.730 s` (`-30.49%`, `p=0.000`) on `amd64` and from `0.810 s` to `0.558 s` (`-31.14%`, `p=0.000`) on `arm64`.
2. **Batch runs also speed up.** Tier C wall time drops by **9.09%** on `amd64` (`p=0.007`) and **7.66%** on `arm64` (`p=0.021`), because warm rounds skip recompiling the `.wasm` modules used across the 5-file batch.
3. **Cold startup overhead is small and below the 5% noise floor.** Writing the compiled cache adds `+1.54%` (`amd64`) and `+2.30%` (`arm64`) wall time on a cold cache, with unchanged CPU time (`~`).
4. **Output invariance holds.** All 8 rounds on both architectures produced identical `out-bytes` and passed every check with `invariant: true`.
