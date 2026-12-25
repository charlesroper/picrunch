# Benchmark round 4: Binaryen `wasm-opt -O3 --enable-simd` (dropped)

- **Benchmark run:** [`51607190628`](https://github.com/charlesroper/picrunch/actions/runs/51607190628) (`workflow_dispatch` on `ticket/43-binaryen-wasm-opt` at `bc19ca0`)
- **WASI build run:** [`51606424006`](https://github.com/charlesroper/picrunch/actions/runs/51606424006)
- **Compared against (Round 2):** [`51601623959`](https://github.com/charlesroper/picrunch/actions/runs/51601623959) (WASI run [`51601091009`](https://github.com/charlesroper/picrunch/actions/runs/51601091009), commit `1a0b335`)
- **Baseline ref:** `v0.4.0` (`baseline_ref=v0.4.0`, `rounds=8`)
- **Binaryen pin tested:** `version_134.a` (`binaryen-version_134.a-x86_64-linux.tar.gz`, SHA-256 `1d36402f83ccef82f7d53ed5cc4a1f55b73b4e9e141e469397cdcdc33d46f6dd`)
- **Corpus:** [`bench-corpus-v1`](https://github.com/charlesroper/picrunch/releases/tag/bench-corpus-v1) (`bench-corpus-v1.tar.gz`, 3.00 MiB, SHA-256 `c2b01ede02a71f99b5266edbe1a537c3ab75494d6ffcb76ae6861efcbbda1baa`)
- **Related issues:** Phase 4 (`#39`), ticket `#43`

## Entry gate

After Round 2 (`51601623959`), a meaningful gap remained between WASM and native:
- `avifenc.wasm`: `38.52 ms` vs `7.634 ms` native (`amd64`), `34.65 ms` vs `9.466 ms` native (`arm64`).
- `avifdec.wasm`: `4.516 ms` vs `3.251 ms` native (`amd64`), `4.180 ms` vs `3.758 ms` native (`arm64`).
- Tier C `-perceptual` batch: `19.49 s` vs `2.788 s` native (`amd64`), `20.43 s` vs `2.119 s` native (`arm64`).

We therefore ran the gated Binaryen evaluation across all eight WASI modules.

## What we tested

On `ticket/43-binaryen-wasm-opt` (`bc19ca0`), we pinned Binaryen `version_134.a` in `.github/workflows/wasi.yml` and ran `wasm-opt -O3 --enable-simd` immediately before `llvm-strip` on all eight modules (`avifenc`, `avifdec`, `cjpeg`, `jpegtran`, `dssim`, `pngquant`, `gifsicle`, `icotool`).

All six build jobs and both `Smoke (amd64)` and `Smoke (arm64)` passed in `51606424006`. Benchmark run `51607190628` passed on both architectures with `invariant: true` and zero warnings (`amd64`: **5 min 48 s**; `arm64`: **8 min 12 s**).

## Module size deltas (Round 2 `51601091009` → Round 4 `51606424006`)

| Module | Round 2 size | Round 4 size | Delta | Pct | Round 4 SHA-256 |
| --- | ---: | ---: | ---: | ---: | --- |
| `gifsicle.wasm` | 277,618 B | 246,441 B | -31,177 B | **-11.23%** | `306150ec6e7c237ceb1abe8b07a8e201a6a244aef44ca8d45c2219680a759fd3` |
| `icotool.wasm` | 242,529 B | 216,877 B | -25,652 B | **-10.58%** | `42826fea8082f34b78e24e9b3c8a6c29f4b66e768eacd0fd111b7c927d86f645` |
| `pngquant.wasm` | 769,229 B | 688,164 B | -81,065 B | **-10.54%** | `616b985b1175b0ac5afbdf90ba6aa5c7f25d53f041c7e142f8ba59033ffd1c5c` |
| `avifdec.wasm` | 1,716,050 B | 1,597,986 B | -118,064 B | **-6.88%** | `8fd51999ccbd0c8f35e30d9b2f6d6b0aa98e6d3b1207a8da726304cde023ac3c` |
| `jpegtran.wasm` | 400,829 B | 373,800 B | -27,029 B | **-6.74%** | `0113b51ebd55ff0cd4af618ea93a7ffbfab972d370904fcf84ac5682e3dee2d8` |
| `cjpeg.wasm` | 585,692 B | 554,155 B | -31,537 B | **-5.38%** | `6dca2e2b07ceb8f38aee4af038f52049c37d98d27ce423c89741f5b09d3cb2fb` |
| `dssim.wasm` | 1,391,503 B | 1,391,503 B | 0 B | **+0.00%** | `97fe7fa121a526a8d696907f14cd1129197976cfcd4a068db882e232ef246bda` |
| `avifenc.wasm` | 4,764,705 B | 4,895,755 B | +131,050 B | **+2.75%** | `48db0812b40da9c015bc794d6512a8332cf08f5a74c8544a15e7273ae09d6e5d` |

Zero modules cleared the `>=15%` size reduction bar. `dssim.wasm` produced the exact same bytes and SHA-256 as Round 2.

## Incremental runtime comparison (`benchstat -alpha 0.05`)

### `arm64` — direct Round 2 (`51601623959`) vs Round 4 (`51607190628`) candidate samples

| Benchmark | Round 2 cand | Round 4 cand | R4 vs R2 |
| --- | ---: | ---: | --- |
| `TierAAvifenc` | 34.65 ms | 35.40 ms | `~` (`p=0.130`) |
| `TierAAvifdec` | 4.180 ms | 4.818 ms | **+15.27%** (`p=0.010`, slower) |
| `TierADssim` | 3.440 ms | 3.131 ms | `~` (`p=0.645`) |
| `TierAPngquant` | 800.4 µs | 892.8 µs | **+11.55%** (`p=0.010`, slower) |
| `TierACjpeg` | 5.011 ms | 4.802 ms | `~` (`p=0.878`) |
| `TierAGifsicle` | 730.2 µs | 761.2 µs | **+4.25%** (`p=0.007`, slower) |
| `TierBCold-4` wall | 722.2 ms | 758.4 ms | **+5.01%** (`p=0.000`, slower) |
| `TierBWarm-4` wall | 465.2 ms | 457.5 ms | **-1.67%** (`p=0.000`, below 5%) |
| `TierCBatch-4` wall | 20.43 s | 20.58 s | `~` (`p=0.195`) |

### `amd64` — within-run candidate vs `v0.4.0` baseline

GitHub assigned different `amd64` runner CPUs (`AMD EPYC 9V74 80-Core` in Round 2 vs `AMD EPYC 9V45 96-Core` in Round 4), so `benchstat` did not merge the two candidate series into a single delta column. Comparing within-run deltas against `v0.4.0`:

| Benchmark | Round 2 cand vs `v0.4.0` | Round 4 cand vs `v0.4.0` |
| --- | --- | --- |
| `TierAAvifenc` | **-11.43%** (`p=0.000`) | **-8.45%** (`p=0.005`) |
| `TierAAvifdec` | `~` (`p=0.195`) | `~` (`p=0.442`) |
| `TierADssim` | `~` (`p=0.105`) | `~` (`p=0.065`) |
| `TierAPngquant` | **-47.44%** (`p=0.002`) | `~` (`p=0.721`) |
| `TierACjpeg` | `~` (`p=0.645`) | `-6.01%` (`p=0.050`, misses `p < 0.05`) |
| `TierAGifsicle` | `~` (`p=0.065`) | `~` (`p=0.878`) |
| `TierBCold-4` wall | **-10.15%** (`p=0.000`) | **-7.78%** (`p=0.000`) |
| `TierBWarm-4` wall | **-40.71%** (`p=0.000`) | **-41.62%** (`p=0.000`) |
| `TierCBatch-4` wall | **-18.00%** (`p=0.000`) | **-17.14%** (`p=0.000`) |

All `out-bytes` checks matched `v0.4.0` exactly (`4.413 KiB` Tier B, `2.521 MiB` Tier C, `p=1.000`).

## Gate decision

**Drop Binaryen completely.** Zero modules cleared either the `>=5%` statistically significant runtime speedup bar (`p < 0.05`, no cross-arch regression) or the `>=15%` `.wasm` size reduction bar. `avifdec`, `pngquant`, and `gifsicle` regressed significantly on `arm64`, and `avifenc` grew `+2.75%` with no incremental gain.

We reverted `.github/workflows/wasi.yml` to `d4ea323` (no Binaryen download, no `wasm-opt` pass, no WASI release-notes change).
