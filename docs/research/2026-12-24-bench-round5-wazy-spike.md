# Benchmark round 5: `wazy v0.10.0` vs `wazero v1.10.1` spike

- **Benchmark run:** [`51611164731`](https://github.com/charlesroper/picrunch/actions/runs/51611164731) (`workflow_dispatch` on `ticket/44-wazy-spike` at `f0c79da`)
- **Dual-arch WASI smoke run:** [`51612978404`](https://github.com/charlesroper/picrunch/actions/runs/51612978404) (`workflow_dispatch` on `ticket/44-wazy-spike` at `fc7fbe8`) — all 6 build jobs passed; `Smoke (amd64)`: **PASS** (`31 s`); `Smoke (arm64)`: **PASS** (`22 s`)
- **WASI artifacts (identical to Round 2):** [`51601091009`](https://github.com/charlesroper/picrunch/actions/runs/51601091009) (`d65d330`)
- **Compared against (Round 2 `wazero`):** [`51601623959`](https://github.com/charlesroper/picrunch/actions/runs/51601623959)
- **Baseline ref:** `v0.4.0` (`baseline_ref=v0.4.0`, `rounds=8`)
- **Spike runtime:** `github.com/samyfodil/wazy v0.10.0` (Apache-2.0, published 2026-12-22; derived from `wazero`, adds indirect `golang.org/x/sys v0.44.0`)
- **Corpus:** [`bench-corpus-v1`](https://github.com/charlesroper/picrunch/releases/tag/bench-corpus-v1) (`bench-corpus-v1.tar.gz`, 3.00 MiB, SHA-256 `c2b01ede02a71f99b5266edbe1a537c3ab75494d6ffcb76ae6861efcbbda1baa`)
- **Related issues:** Phase 4 (`#39`), ticket `#44`

## Entry gate

After Round 2 (`51601623959`) and Round 4 (`51607190628`, Binaryen dropped), the Tier C `-perceptual` batch gap between WASM (`wazero v1.10.1`) and native remained well above the `1.5–2×` trigger:

- `amd64`: `19.49 s` WASM vs `2.79 s` native (**~7.0×**).
- `arm64`: `20.43 s` WASM vs `2.12 s` native (**~9.6×**).

## What we tested

`github.com/samyfodil/wazy v0.10.0` is a pure-Go (`CGO_ENABLED=0`), `wazero`-API-compatible WebAssembly engine with native `amd64`/`arm64` compilers, SIMD128, WASI Preview 1 (`imports/wasi_snapshot_preview1`), and disk compilation caching (`NewCompilationCacheWithDir`).

On the isolated spike branch `ticket/44-wazy-spike` (`f0c79da`), we swapped `github.com/tetratelabs/wazero` for `github.com/samyfodil/wazy v0.10.0` in `wasm.go`, `wasm_test.go`, `go.mod`, and `go.sum` (4 files changed, `+26/-22` lines).

- Local checks passed with `CGO_ENABLED=0`: `go vet ./...`, `go vet -tags=bench ./...`, `go test -short ./...`, and `go test -tags=bench -short -run '^TestBench' .`.
- `wasi.yml` run `51612978404` rebuilt all eight `.wasm` modules and smoke-tested them inside `wazy v0.10.0` across default, lossless, max, and perceptual Modes: `Smoke (amd64)` **PASS** (`31 s`), `Smoke (arm64)` **PASS** (`22 s`).
- `bench.yml` run `51611164731` passed on both architectures with `invariant: true` and zero runtime warnings (`amd64`: **4 min 50 s**; `arm64`: **6 min 04 s**).

## Within-run results (`51611164731`: `v0.4.0` `wazero` vs `wazy v0.10.0`)

`Tier B` and `Tier C` execute separate compiled `picrunch` binaries (`v0.4.0` with `wazero v1.10.1` vs `f0c79da` with `wazy v0.10.0`) on the same runner CPU.

### Tier C full 5-file batch (`-perceptual`, `-jobs 0`)

| Arch | Metric | `v0.4.0` (`wazero`) | Spike (`wazy v0.10.0`) | vs `v0.4.0` | Native ref | Native vs spike |
| --- | --- | ---: | ---: | --- | ---: | --- |
| `amd64` | Wall time (`sec/op`) | 17.334 s | **4.637 s** | **-73.25%** (`p=0.000`) | 2.257 s | -51.33% (**2.05×** gap) |
| `amd64` | CPU time (`cpu-sec/op`) | 24.05 s | **12.63 s** | **-47.50%** (`p=0.000`) | 5.511 s | -56.36% |
| `amd64` | Peak RSS | 659.1 MiB | 748.5 MiB | `~` (`p=0.234`) | 65.36 MiB | -91.27% |
| `amd64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, equal) | 1.589 MiB | -36.97% |
| `arm64` | Wall time (`sec/op`) | 25.335 s | **4.718 s** | **-81.38%** (`p=0.000`) | 2.146 s | -54.51% (**2.20×** gap) |
| `arm64` | CPU time (`cpu-sec/op`) | 32.14 s | **12.52 s** | **-61.04%** (`p=0.000`) | 3.572 s | -71.48% |
| `arm64` | Peak RSS | 642.4 MiB | 713.8 MiB | `~` (`p=0.442`) | 23.25 MiB | -96.74% |
| `arm64` | Total `out-bytes` | 2.521 MiB | 2.521 MiB | `~` (`p=1.000`, equal) | 1.661 MiB | -34.11% |

### Tier B cold vs warm CLI startup (`corpus-images/flat.png`, default Mode)

| Arch | Benchmark | `v0.4.0` (`wazero`) | Spike (`wazy v0.10.0`) | vs `v0.4.0` | Native ref | Native vs spike |
| --- | --- | ---: | ---: | --- | ---: | --- |
| `amd64` | `TierBCold-4` wall | 613.4 ms | **330.2 ms** | **-46.17%** (`p=0.000`) | — | — |
| `amd64` | `TierBWarm-4` wall | 616.0 ms | **243.8 ms** | **-60.42%** (`p=0.000`) | — | — |
| `arm64` | `TierBCold-4` wall | 821.0 ms | **385.3 ms** | **-53.07%** (`p=0.000`) | 293.4 ms | -23.87% (`p=0.000`) |
| `arm64` | `TierBWarm-4` wall | 821.1 ms | **317.0 ms** | **-61.39%** (`p=0.000`) | 293.7 ms | -7.34% (`p=0.000`) |

> **Note on Tier A within-run baseline:** `v0.4.0` lacks `bench_test.go`, so `bench.yml` runs `TierA` for `wasm-baseline` inside `bench-candidate.test` (compiled with `wazy v0.10.0`). Thus within-run Tier A compares `wazy` + `v0.4.0` `.wasm` vs `wazy` + Round 2 `.wasm`, not `wazero` vs `wazy`.

## Direct runtime comparison: Round 2 (`wazero`) vs Round 5 (`wazy v0.10.0`)

Both candidate series run the identical `51601091009` `.wasm` modules and disk compilation cache (`n=8` medians). On `amd64`, GitHub assigned `AMD EPYC 9V74` in Round 2 and `AMD EPYC 9V45` in Round 5; treat `arm64` and the within-run `v0.4.0` deltas above as the cleanest comparisons.

| Benchmark | `amd64` R2 → R5 | `amd64` speedup | `arm64` R2 → R5 | `arm64` speedup |
| --- | ---: | ---: | ---: | ---: |
| `TierAAvifenc` | 38.52 ms → 12.86 ms | **-66.6%** (`3.00×`) | 34.65 ms → 15.66 ms | **-54.8%** (`2.21×`) |
| `TierAAvifdec` | 4.52 ms → 2.14 ms | **-52.5%** (`2.11×`) | 4.18 ms → 2.41 ms | **-42.4%** (`1.74×`) |
| `TierADssim` | 2.88 ms → 0.94 ms | **-67.3%** (`3.06×`) | 3.44 ms → 1.71 ms | **-50.4%** (`2.02×`) |
| `TierAPngquant` | 0.66 ms → 0.33 ms | **-49.9%** (`2.00×`) | 0.80 ms → 0.56 ms | **-29.6%** (`1.42×`) |
| `TierACjpeg` | 5.55 ms → 2.61 ms | **-53.0%** (`2.13×`) | 5.01 ms → 3.08 ms | **-38.6%** (`1.63×`) |
| `TierAGifsicle` | 0.58 ms → 0.23 ms | **-60.0%** (`2.50×`) | 0.73 ms → 0.45 ms | **-38.3%** (`1.62×`) |
| `TierBCold-4` wall | 765.7 ms → 330.2 ms | **-56.9%** (`2.32×`) | 722.2 ms → 385.3 ms | **-46.6%** (`1.87×`) |
| `TierBWarm-4` wall | 504.0 ms → 243.8 ms | **-51.6%** (`2.07×`) | 465.2 ms → 317.0 ms | **-31.9%** (`1.47×`) |
| `TierCBatch-4` wall | 19.49 s → 4.64 s | **-76.2%** (`4.20×`) | 20.43 s → 4.72 s | **-76.9%** (`4.33×`) |
| `TierCBatch-4` RSS | 625.8 MiB → 748.5 MiB | `+19.6%` | 530.9 MiB → 713.8 MiB | `+34.4%` |

All `out-bytes` values matched exactly (`4,519 B` Tier B, `2,643,037 B` Tier C, `p=1.000`).

## Recommendation

**Adopt `wazy v0.10.0` (gated on a new ADR superseding ADR 0002's runtime decision).**

- Performance gain is massive and consistent across every codec and architecture: Tier C drops **4.2×–4.3×** to within **2.05×–2.20×** of native, and `TierBWarm-4` on `arm64` reaches within **7.3%** of native (`317.0 ms` vs `293.7 ms`).
- Output invariance holds (`invariant: true`, zero `out-bytes` drift) across all eight `.wasm` modules on both `amd64` and `arm64`.
- Integration is a 4-file drop-in change (`+26/-22` lines).

### Risks to weigh in the new ADR

- **Project maturity:** `github.com/samyfodil/wazy` is pre-1.0 (`v0.10.0`, 51 GitHub stars, single primary maintainer) compared to `tetratelabs/wazero` (`v1.10.1`).
- **Transitive dependency:** `wazy v0.10.0` pulls in `golang.org/x/sys v0.44.0` as an indirect dependency (ADR 0002 currently notes zero transitive dependencies for `wazero`).
- **Memory headroom:** Median Tier C peak RSS rose ~20% (`amd64`) / ~34% (`arm64`) vs Round 2 (`~` vs within-run `v0.4.0`).

Do **not** merge `ticket/44-wazy-spike` into `spec/39-wasm-runtime-optimisations` or `main` until a new ADR is accepted.
