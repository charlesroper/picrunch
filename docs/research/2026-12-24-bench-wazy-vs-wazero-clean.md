# Clean A/B benchmark: `wazy v0.10.0` vs `wazero v1.10.1`

- **Run:** [`51642568455`](https://github.com/charlesroper/picrunch/actions/runs/51642568455) (`workflow_dispatch` on `ticket/44-wazy-spike` at `eae3c8f`)
- **Baseline ref:** `main` at `de9c0b5` (`wazero v1.10.1` with persistent disk cache)
- **Candidate ref:** `ticket/44-wazy-spike` at `eae3c8f` (`wazy v0.10.0` with persistent disk cache)
- **WASM modules (both arms):** [`51601091009`](https://github.com/charlesroper/picrunch/actions/runs/51601091009) (`baseline_wasi_run_id=51601091009`, `wasi_run_id=51601091009`)
- **Corpus:** [`bench-corpus-v1`](https://github.com/charlesroper/picrunch/releases/tag/bench-corpus-v1) (`bench-corpus-v1.tar.gz`, SHA-256 `c2b01ede02a71f99b5266edbe1a537c3ab75494d6ffcb76ae6861efcbbda1baa`)
- **Related issues:** `#39`, `#44` (both closed)

## Why we ran this test

The earlier Round 5 spike (`51611164731`) compared `wazy` against `v0.4.0` because `bench.yml` lacked a `baseline_wasi_run_id` input.
Commit `de9c0b5` added `baseline_wasi_run_id` to `.github/workflows/bench.yml`.
This run isolates the Go WASM runtime as the only variable between baseline and candidate.

## Platform and hardware

GitHub Actions ran two parallel jobs (`rounds=8`, Go version from `go.mod`: `1.27`, toolchain `1.27.5`, `benchstat` commit `331cfee220ce`):

| Arch | Runner | OS / distro | CPU reported by Go | Job duration |
| --- | --- | --- | --- | ---: |
| `amd64` | `ubuntu-24.04` | `Ubuntu 24.04.5 LTS` | `Intel(R) Xeon(R) 6975P-C` | 5 min 05 s |
| `arm64` | `ubuntu-24.04-arm` | `Ubuntu 24.04.5 LTS` | _not printed by Go on `arm64`_ | 5 min 03 s |

`GOMAXPROCS` for Tier B and Tier C was `4` (`-4` suffix).
Tier A used `-test.cpu=1` (`-jobs 1`).

## How the benchmark ran

1. The workflow checked out `main` (`baseline`) and `ticket/44-wazy-spike` (`candidate`).
2. It built two `picrunch` binaries and two `-tags=bench` test binaries (`bench-baseline.test` and `bench-candidate.test`).
3. It downloaded the eight optimised `.wasm` modules from WASI run `51601091009` once and staged identical copies for both WASM arms.
4. It ran `picrunch doctor` with an isolated `PATH` to confirm all eight tools resolved to `source: "wasm"` and `cjpeg_suitability: "suitable"`.
5. It staged a native reference arm for speed context only (`ssimulacra2` omitted for `dssim` parity; stock `cjpeg` skipped; `arm64` lacked native `dssim`).
6. It ran 8 interleaved rounds and alternated arm order between odd and even rounds (`baseline, candidate` then `candidate, baseline`, followed by `native`).
7. It ran `benchstat -alpha 0.05` on every tier and checked the invariant gate against the baseline **Manifest**.

### Image set (`bench-corpus-v1`)

- Natural photo JPEG (`photo.jpg`)
- Flat graphic PNG (`flat.png`, used for Tier B single-image startup)
- **Photographic PNG** (`photographic.png`, triggers `pngquant` exit `99`)
- Animated GIF
- Multi-size ICO

### Staged native reference tools

| Tool | `amd64` | `arm64` |
| --- | --- | --- |
| `avifenc`, `avifdec`, `icotool`, `oxipng` | **Catalogue** prebuilt | **Catalogue** prebuilt |
| `dssim` | **Catalogue** prebuilt | Skipped (no prebuilt or apt package) |
| `pngquant` | **Catalogue** prebuilt | Ubuntu `2.18.0-1build2` |
| `gifsicle` | Ubuntu `1.94-1` | Ubuntu `1.94-1` |
| `cjpeg` | Skipped (no MozJPEG package) | Skipped (no MozJPEG package) |
| `ssimulacra2` | Excluded (`dssim` parity) | Excluded (`dssim` parity) |

## Verification and warnings

- `invariant-status.txt`: `true` on both `amd64` and `arm64`.
- `warnings.txt`: empty (`0` invocation warnings) on both runners.
- Workflow annotations printed `No wasm-checksums.txt found in WASI run 51601091009 artifacts` four times.
  Run `51601091009` finished before commit `de9c0b5` added the non-tag `wasm-checksums` upload to `.github/workflows/wasi.yml`.
- Byte counts matched across all 8 rounds (`0.00%` drift): Tier B `4.413 KiB` (`4,519 B`), Tier C `2.521 MiB` (`2,643,037 B`).

## Results

### Tier C — Full 5-file batch (`-perceptual`, `-jobs 0`, `n=8`)

| Arch | Metric | `wazero v1.10.1` | `wazy v0.10.0` | vs `wazero` | Native ref | Native vs `wazy` |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| `amd64` | Wall (`sec/op`) | 18.696 s ± 4% | **5.802 s ± 6%** | **-68.97%** (`p=0.000`) | 2.495 s ± 4% | -57.00% (`p=0.000`) |
| `amd64` | CPU (`cpu-sec/op`) | 23.37 s ± 3% | **15.78 s ± 1%** | **-32.50%** (`p=0.000`) | 6.134 s ± 1% | -61.12% (`p=0.000`) |
| `amd64` | Peak RSS | 559.7 MiB ± 14% | 708.0 MiB ± 14% | **+26.50%** (`p=0.015`) | 66.59 MiB ± 4% | -90.59% (`p=0.000`) |
| `amd64` | Total `out-bytes` | 2.521 MiB ± 0% | 2.521 MiB ± 0% | `~` (`p=1.000`, equal) | 1.589 MiB ± 0% | -36.97% |
| `arm64` | Wall (`sec/op`) | 20.389 s ± 4% | **4.711 s ± 0%** | **-76.90%** (`p=0.000`) | 2.135 s ± 1% | -54.68% (`p=0.000`) |
| `arm64` | CPU (`cpu-sec/op`) | 24.24 s ± 3% | **12.53 s ± 0%** | **-48.28%** (`p=0.000`) | 3.579 s ± 1% | -71.45% (`p=0.000`) |
| `arm64` | Peak RSS | 558.7 MiB ± 122% | 691.2 MiB ± 13% | `~` (`p=0.105`) | 23.25 MiB ± 0% | -96.64% (`p=0.000`) |
| `arm64` | Total `out-bytes` | 2.521 MiB ± 0% | 2.521 MiB ± 0% | `~` (`p=1.000`, equal) | 1.661 MiB ± 0% | -34.11% |

> Note: Native `out-bytes` differs from WASM because the native arm uses different encoder builds and `arm64` lacks native `dssim`.

### Tier B — Single small image startup (`flat.png`, default **Mode**, `n=8`)

| Arch | Metric | `wazero v1.10.1` | `wazy v0.10.0` | vs `wazero` | Native vs `wazy` |
| --- | --- | ---: | ---: | ---: | ---: |
| `amd64` | `TierBCold-4` wall | 709.7 ms ± 1% | **403.5 ms ± 3%** | **-43.15%** (`p=0.000`) | -40.65% (`p=0.000`) |
| `amd64` | `TierBWarm-4` wall | 465.9 ms ± 1% | **312.7 ms ± 1%** | **-32.90%** (`p=0.000`) | -24.03% (`p=0.000`) |
| `amd64` | `TierBCold-4` CPU | 847.0 ms ± 3% | **692.8 ms ± 3%** | **-18.21%** (`p=0.000`) | -55.54% (`p=0.000`) |
| `amd64` | `TierBWarm-4` CPU | 584.6 ms ± 4% | **340.2 ms ± 2%** | **-41.81%** (`p=0.000`) | -9.76% (`p=0.000`) |
| `amd64` | `TierBWarm-4` RSS | 85.01 MiB ± 0% | **71.64 MiB ± 1%** | **-15.73%** (`p=0.000`) | -68.91% (`p=0.000`) |
| `arm64` | `TierBCold-4` wall | 745.1 ms ± 1% | **400.2 ms ± 4%** | **-46.28%** (`p=0.000`) | -26.26% (`p=0.000`) |
| `arm64` | `TierBWarm-4` wall | 468.1 ms ± 1% | **317.4 ms ± 1%** | **-32.20%** (`p=0.000`) | -7.20% (`p=0.000`) |
| `arm64` | `TierBCold-4` CPU | 771.3 ms ± 1% | **621.0 ms ± 2%** | **-19.49%** (`p=0.000`) | -45.22% (`p=0.000`) |
| `arm64` | `TierBWarm-4` CPU | 493.1 ms ± 2% | **332.9 ms ± 1%** | **-32.49%** (`p=0.000`) | +1.93% (`p=0.000`) |
| `arm64` | `TierBWarm-4` RSS | 83.56 MiB ± 34% | **70.88 MiB ± 1%** | **-15.18%** (`p=0.000`) | -67.20% (`p=0.000`) |

### Tier A — Per-tool warm microbenchmarks (`-jobs 1`, `n=8`)

| Tool | `amd64` (`wazero` → `wazy`) | `amd64` native vs `wazy` | `arm64` (`wazero` → `wazy`) | `arm64` native vs `wazy` |
| --- | ---: | ---: | ---: | ---: |
| `avifenc` | 39.65 ms → **16.48 ms** (**-58.45%**, `p=0.000`) | 6.941 ms (-57.87%) | 35.21 ms → **15.79 ms** (**-55.16%**, `p=0.005`) | 10.12 ms (-35.93%) |
| `avifdec` | 7.339 ms → **3.727 ms** (**-49.21%**, `p=0.010`) | 2.694 ms (-27.71%) | 4.607 ms → **2.460 ms** (**-46.60%**, `p=0.007`) | 4.274 ms (**+73.73%**) |
| `dssim` | 2.822 ms → **1.333 ms** (**-52.77%**, `p=0.010`) | 1.908 ms (**+43.11%**) | 3.500 ms → **1.711 ms** (**-51.12%**, `p=0.010`) | _not available_ |
| `pngquant` | 838.6 µs → **523.5 µs** (**-37.58%**, `p=0.010`) | 1.167 ms (**+122.91%**) | 843.3 µs → **569.9 µs** (**-32.42%**, `p=0.010`) | 1.418 ms (**+148.84%**) |
| `cjpeg` | 4.783 ms → **3.406 ms** (**-28.79%**, `p=0.010`) | _skipped_ | 5.892 ms → **3.091 ms** (**-47.54%**, `p=0.010`) | _skipped_ |
| `gifsicle` | 530.1 µs → **307.9 µs** (**-41.92%**, `p=0.010`) | 820.7 µs (**+166.55%**) | 786.1 µs → **456.6 µs** (**-41.92%**, `p=0.010`) | 1.022 ms (**+123.73%**) |
| **Geomean** | **3.470 ms → 1.885 ms (-45.67%)** | _n/a (diff set)_ | **3.611 ms → 1.941 ms (-46.26%)** | _n/a (diff set)_ |

## Key takeaways

1. **Speedup is large and consistent.** `wazy v0.10.0` cuts full perceptual-**Mode** batch wall time by **68.97%** (**3.22× faster**) on `amd64` and **76.90%** (**4.33× faster**) on `arm64`.
2. **All six microbenchmarked tools improve.** Tier A geomean drops **45.67%** on `amd64` and **46.26%** on `arm64` at `p <= 0.010`.
3. **Startup overhead shrinks.** Warm single-image runs drop **32.90%** on `amd64` and **32.20%** on `arm64` (`arm64` sits **7.20%** behind native).
4. **In-process `wazy` beats several native subprocesses.** Positive `native vs wazy` values mean native is slower due to process-launch cost (`dssim`, `pngquant`, `gifsicle` on `amd64`; `avifdec`, `pngquant`, `gifsicle` on `arm64`).
5. **Memory trade-off exists.** Tier C peak RSS increases **+26.50%** on `amd64` (`p=0.015`, `559.7 MiB` to `708.0 MiB`). The `arm64` RSS difference (`558.7 MiB` to `691.2 MiB`) is not statistically significant (`p=0.105`).
6. **Outputs are byte-identical.** Every **Optimised output** and **Variant** matches `wazero` with `0.00%` drift.
7. **Adoption still requires a new ADR.** Weigh the **3.22×–4.33×** batch speedup against `wazy`'s pre-1.0 maturity, indirect `golang.org/x/sys` dependency, and **+26.50%** `amd64` peak RSS.
