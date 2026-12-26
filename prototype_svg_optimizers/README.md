# Prototype: SVG Optimiser Evaluation for Issue #56

**Status:** Throwaway prototype on branch `prototype/svg-optimizers` (do not merge to `main`).

## Question

Which Node-free SVG optimiser — `noahbald/oxvg` (`v0.0.11` native prebuilt) or `madebyfrmwrk/svgm` (pinned `main` commit `534f08ebe64dca919bf3e2ddc5d7b30259e5bd41`, thin `svgm-core` `wasm32-wasip1` wrapper with `-zstack-size=8388608`, testing `default`, `default` with `mergePaths` disabled, and `safe`) — passes a real SVG safety corpus and beats `svgo` `4.1.0` on latency with comparable byte savings?

## Run

```bash
./prototype_svg_optimizers/run.sh
```

Raw per-file, per-round, nesting, timing, and config-determinism samples are recorded in [`results.json`](results.json). Corpus provenance is in [`corpus/SOURCES.md`](corpus/SOURCES.md).

## Host, Toolchain & Artifact Sizes

| Item | Value |
|---|---|
| Timestamp | `2026-12-26T00:28:45Z` |
| OS / Arch | `Debian GNU/Linux 13 (trixie)`, `linux/arm64` (PRoot-Distro), 8 CPUs |
| RAM / Load | `3.4Gi` RAM + `8.0Gi` swap (`558Mi` avail pre-run), load `0.12, 0.07, 0.02` |
| Background caveat | `opencode serve` running (~5% CPU) |
| Tools | `go1.27.5`, `rustc 1.100.1`, `node v26.13.1`, `svgo 4.1.0`, `oxvg 0.0.11`, `resvg 0.45.1`, `rsvg-convert 2.60.0`, `wasm-opt 120` |

| Artifact | Size (bytes) | Size (KiB / MiB) | SHA-256 (prefix) |
|---|---:|---:|---|
| `svgm.wasm` (`+simd128`, fat LTO, stripped, `-zstack-size=8388608`) | `586,915` | `573.2 KiB` | `2a18ebd1707a` |
| `svgm.opt.wasm` (`wasm-opt -Oz`) | `531,275` | `518.8 KiB` | `61d8576f0338` |
| `oxvg-aarch64-unknown-linux-gnu` (`v0.0.11`) | `25,209,624` | `24.04 MiB` (~47.5x `svgm.opt.wasm`) | `13cb4bf61be6` |
| `svgo 4.1.0` | Node.js dep | ~142 MiB Bun-packaged (per #56) | — |

Both `svgm.wasm` and `svgm.opt.wasm` passed `TestPrototypeWasmGoSmoke` (`prototype_svg_wasm_smoke_test.go`) through `picrunch`'s unmodified `wasm.go` (`runWasmModule`) and `pipeline.go` (`validateSVG`).

## Gate 1 — Correctness (51 valid SVGs, 224,340 B)

1 fetched W3C file (`w3c-svg-attribute-value-via-ENTITY-reference.svg`) was skipped because the source XML itself fails Go `encoding/xml` on a DTD entity reference (`&fill_value;`).

| Candidate | Run Fail | XML Fail | `resvg` Vis Diff (`>2/255`) | `rsvg-convert` Confirmed | Preserv Fail | Idemp Non-Equal | Idemp Regressed | Files Grown |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| `svgo` `4.1.0` | 0 | 0 | 18 | 15 | 5 | 11 | 0 | 0 |
| `oxvg` `0.0.11` | 0 | 0 | 21 | 19 | 7 | 19 | 0 | 2 |
| `svgm-default` | 0 | 0 | 17 | 15 | 1 | **0** | 0 | 0 |
| `svgm-no-merge` | 0 | 0 | 16 | 13 | 1 | **0** | 0 | 0 |
| `svgm-safe` | 0 | 0 | **1** | **1** | **0** | **0** | 0 | 0 |

### Key correctness findings

- **`oxvg` `0.0.11`:**
  - **Silent SMIL deletion:** `feat-animations-smil-css.svg` drops SMIL elements `3 -> 1` and `w3c-svg11-animate-01.svg` drops `4 -> 0` (shape-to-path conversion drops child `<animate*>`/`<set>`).
  - Breaks `w3c-style-attribute-selector.svg` (`97.67%` diff, `max=255`), `w3c-svg11-styling-css-01.svg` (`1.42%`, `max=255`), and `hazard-svgm-38-hidden-gradient.svg` (`68.98%`, `max=255`).
  - Nukes defs-only `feat-sprite-sheet.svg` to `<svg/>` and strips `role="img"` on 3 files (`feat-a11y-title-desc.svg`, `icon-simple-firefox.svg`, `icon-simple-github.svg`).
  - Coarser rounding on Simple Icons: `icon-simple-github.svg` (`0.48%`, `max=128`), `icon-simple-firefox.svg` (`0.50%`, `max=128`).
  - Grows 2 files: `icon-bootstrap-globe.svg` (`1196 -> 1198 B`, `+2 B`) and `icon-devicon-docker.svg` (`6536 -> 6638 B`, `+102 B`).
  - `19/51` non-idempotent outputs (size decreased further on pass 2 up to `-188 B`).
- **`svgm-default` / `svgm-no-merge` (`534f08e`):**
  - Confirms **`#32`**: `hazard-svgm-32-tiny-scale.svg` vanishes (`transform="matrix(0,0,0,0,5,5)"`, `25.00%` diff, `max=255`) in both `default` and `no-merge`.
  - Confirms **`#50`**: `hazard-svgm-50-scurve-evenodd.svg` regresses in `default` (`0.46%` diff, `max=255`) and is **fixed by `--disable mergePaths`** (`0 px` diff).
  - **New bug found (`inlineStyles` + `moveElemsAttrsToGroup`):** on `w3c-svg11-styling-css-01.svg`, `svgm` writes presentation attribute `fill="green"` and hoists it onto `<g fill="green" style="fill:red">`, where inline `style` wins — turning all 3 second-row shapes red (`4.64%` diff, `max=255`).
  - Shares **`#38`** with `svgo` and `oxvg` (`hazard-svgm-38-hidden-gradient.svg`, `68.98%`, `max=255`).
  - `cleanupIds` removes unreferenced `<symbol id>` on non-sprite-sheet `feat-unreferenced-symbol.svg` and strips `id="t1" id="d1"` leaving dangling `aria-labelledby` (same as `svgo`).
  - **Passes where `svgo`/`oxvg` fail:** `w3c-style-attribute-selector.svg` (`0 px`), `w3c-use-cSS-rules.svg` (`0 px`), `hazard-svgm-49-stroked-overlap.svg` (`0 px`), `feat-sprite-sheet.svg` (preserved), all SMIL animations (preserved), `role="img"` (preserved), and `0/51` idempotency diffs.
- **`svgm-safe`:** 0 preservation failures, 0 idempotency diffs, and only 1 visual diff (shared `#38`), but compression collapses to `9.92%` (`-36.52 pp` vs `svgo`).
- **`svgo` `4.1.0` baseline:** breaks `w3c-style-attribute-selector.svg` (`97.67%`), `w3c-use-cSS-rules.svg` (`64.13%`), `hazard-svgm-38-hidden-gradient.svg` (`68.98%`), `w3c-svg11-styling-css-01.svg` (`2.84%`), `hazard-svgm-49-stroked-overlap.svg` (`0.71%`), nukes `feat-sprite-sheet.svg`, strips `role="img"` on 3 files, leaves dangling `aria-labelledby`, and has `11/51` non-idempotent outputs.

### Deep-nesting stress test (15s timeout per call)

| Element | Depth | `svgo` | `oxvg` | `svgm-default` | `svgm-no-merge` | `svgm-safe` |
|---|---:|---|---|---|---|---|
| `<tspan>` | 200 | OK (`2574 ms`) | OK (`80 ms`) | OK (`101 ms`) | OK (`58 ms`) | OK (`46 ms`) |
| `<tspan>` | 1,000 | OK (`2955 ms`) | **SIGABRT stack overflow** (`230 ms`) | OK (`218 ms`) | OK (`224 ms`) | OK (`112 ms`) |
| `<tspan>` | 5,000 | **RangeError** (`2545 ms`) | **SIGABRT stack overflow** (`73 ms`) | OK (`2683 ms`) | OK (`2406 ms`) | OK (`199 ms`) |
| `<tspan>` | 15,000 | **RangeError** (`2630 ms`) | **SIGABRT stack overflow** (`66 ms`) | timeout (`15s`, `#26` O(d²)) | timeout (`15s`, `#26` O(d²)) | OK (`5561 ms`) |
| `<g>` | 200 | OK (`2596 ms`) | OK (`62 ms`) | OK (`19 ms`) | OK (`37 ms`) | OK (`49 ms`) |
| `<g>` | 1,000 | OK (`2883 ms`) | **SIGABRT stack overflow** (`231 ms`) | OK (`85 ms`) | OK (`91 ms`) | OK (`102 ms`) |
| `<g>` | 5,000 | **RangeError** (`2480 ms`) | **SIGABRT stack overflow** (`59 ms`) | OK (`679 ms`) | OK (`1334 ms`) | OK (`442 ms`) |
| `<g>` | 15,000 | **RangeError** (`2493 ms`) | **SIGABRT stack overflow** (`47 ms`) | OK (`8412 ms`) | OK (`6821 ms`) | OK (`8376 ms`) |

## Gate 2 — Byte Savings & Interleaved Latency (5 rounds)

### Byte savings (224,340 B corpus)

| Candidate | Bytes Out | Capped (`min(in,out)`) | Savings | Capped Savings | Δ vs `svgo` | W / L / T vs `svgo` |
|---|---:|---:|---:|---:|---:|---:|
| `svgo` `4.1.0` | `120,161` | `120,161` | `46.44%` | `46.44%` | `+0.00 pp` | — |
| `oxvg` `0.0.11` | `123,721` | `123,617` | `44.85%` | `44.90%` | `-1.59 pp` | `12 / 31 / 8` |
| `svgm-default` | `127,009` | `127,009` | `43.39%` | `43.39%` | `-3.05 pp` | `11 / 33 / 7` |
| `svgm-no-merge` | `129,405` | `129,405` | `42.32%` | `42.32%` | `-4.12 pp` | `8 / 35 / 8` |
| `svgm-safe` | `202,076` | `202,076` | `9.92%` | `9.92%` | `-36.52 pp` | `0 / 48 / 3` |

### Cold `svgm.wasm` startup (`icon-devicon-docker.svg`, 5 interleaved samples)

| Variant | Median | Min | Max | Mean |
|---|---:|---:|---:|---:|
| `svgm-wasm-cold-nocache` | `476.60 ms` | `343.60 ms` | `640.68 ms` | `475.47 ms` |
| `svgm-wasm-cold-diskcache` | `44.17 ms` | `29.65 ms` | `74.45 ms` | `50.47 ms` |

### Interleaved per-file latency (10-SVG subset, 5 rounds = 50 samples/variant)

Subset: `svgm-test-1.svg`, `svgm-test-7-transforms.svg`, `icon-devicon-rust.svg`, `icon-devicon-kubernetes.svg`, `icon-simple-github.svg`, `feat-style-css.svg`, `feat-masks-clippath.svg`, `feat-arcs-curves.svg`, `w3c-svg11-pservers-grad-01.svg`, `w3c-svg11-text-tspan-01.svg`.

| Variant | Median | Min | Max | Mean | Speedup vs `svgo` |
|---|---:|---:|---:|---:|---:|
| `svgo` | `2,533.57 ms` | `2,405.95 ms` | `5,949.50 ms` | `2,753.83 ms` | `1.0x` |
| `oxvg` (default threads) | `54.54 ms` | `40.02 ms` | `261.64 ms` | `67.17 ms` | `46.5x` |
| `oxvg -t 1` | `43.25 ms` | `30.09 ms` | `122.48 ms` | `48.86 ms` | `58.6x` |
| `svgm-wasm-warm-default` | `41.94 ms` | `15.32 ms` | `128.80 ms` | `49.86 ms` | `60.4x` |
| `svgm-wasm-warm-no-merge` | `37.75 ms` | `10.93 ms` | `124.84 ms` | `43.50 ms` | `67.1x` |
| `svgm-wasm-warm-safe` | `33.51 ms` | `7.30 ms` | `54.46 ms` | `32.00 ms` | `75.6x` |

### Full 51-file corpus round & batch latency (5 interleaved rounds)

| Mode / Variant | Median | Min | Max | Mean |
|---|---:|---:|---:|---:|
| `svgo` sequential round | `142,620.88 ms` | `134,982.87 ms` | `146,391.06 ms` | `141,296.79 ms` |
| `oxvg` sequential round | `2,583.62 ms` | `2,218.31 ms` | `3,840.97 ms` | `2,771.76 ms` |
| `oxvg-t1` sequential round | `2,295.21 ms` | `1,943.90 ms` | `3,029.66 ms` | `2,348.82 ms` |
| `svgm-wasm-warm-default` round | `1,802.82 ms` | `1,011.24 ms` | `2,620.76 ms` | `1,762.55 ms` |
| `svgm-wasm-warm-no-merge` round | `1,035.60 ms` | `720.13 ms` | `2,255.06 ms` | `1,367.02 ms` |
| `svgm-wasm-warm-safe` round | `1,372.17 ms` | `479.77 ms` | `1,843.81 ms` | `1,272.33 ms` |
| `svgo-per-file` (batch) | `127,587.01 ms` | `125,643.39 ms` | `127,996.31 ms` | `127,186.72 ms` |
| `svgo-batch` (`-f <dir> -o <dir>`) | `3,428.14 ms` | `3,258.46 ms` | `4,088.34 ms` | `3,568.63 ms` |
| `oxvg-per-file` (batch) | `2,497.05 ms` | `2,324.80 ms` | `2,933.39 ms` | `2,556.77 ms` |
| `oxvg-batch` | `137.80 ms` | `124.47 ms` | `143.62 ms` | `134.06 ms` |
| `svgm-wasm-warm-seq` | `2,136.28 ms` | `1,126.63 ms` | `2,408.57 ms` | `1,906.64 ms` |
| `svgm-wasm-warm-par4` | `532.89 ms` | `465.73 ms` | `633.68 ms` | `549.31 ms` |

`svgm-wasm-warm-par4` is **239x faster than `svgo-per-file`** (current `picrunch` invocation model) and **6.4x faster than `svgo-batch`**.

## Gate 3 — `oxvg` Config Determinism

`oxvg` has **no `--no-config` flag** and calls `Config::load()` unconditionally in `main()` before subcommand flags are handled.

| Scenario | Exit | Optimized? | Observation |
|---|---:|---|---|
| 1. Clean dir, no config, no `--extends` | 0 | Yes (`151 B`) | Baseline default behaviour |
| 2. Stray `oxvgrc.json` (`jobs:{}`), no `--extends` | 0 | **No (`193 B`)** | Auto-loaded stray `oxvgrc.json` |
| 3. Stray `oxvgrc.json` (`jobs:{}`), `--extends default` | 0 | Yes (`151 B`) | `--extends default` overrode valid stray file |
| 4a. Stray `$XDG_CONFIG_HOME/oxvg/config.json` (`jobs:{}`), no `--extends` | 0 | **No (`193 B`)** | Auto-loaded stray XDG config |
| 4b. Stray `$XDG_CONFIG_HOME/oxvg/config.json` (`jobs:{}`), `--extends default` | 0 | Yes (`151 B`) | `--extends default` overrode valid stray file |
| 5a. Malformed `oxvgrc.json` (`{not-json`), `--extends default` | **1** | No | Fails before `--extends` is processed |
| 5b. Malformed `oxvgrc.json` (`{not-json`), `--config valid.json` | **1** | No | Fails before `--config` is processed |
| 6a. `.gitignored` input dir, no `--no-ignore` | 0 | Yes | Processed `in.svg` (note: `results.json` recorded directory inode size `3452`; direct verification confirmed `in.svg` was written) |
| 6b. `.gitignored` input dir, `--no-ignore` | 0 | Yes | Processed `in.svg` (same direct verification) |
| 6c. `.gitignored` single file path, default | 0 | Yes (`151 B`) | Explicit file path processed despite `.gitignore` |

## Recommendation

- **`oxvg` `v0.0.11`: NO-GO.** Silent SMIL animation deletion, unconditional `Config::load()` crash on malformed stray config files with no `--no-config` flag, stack overflow (`SIGABRT`) starting at nesting depth `1,000`, coarser rounding on real icons, `19/51` non-idempotent outputs, and a `25.2 MB` binary outweigh its speed and `1.59 pp` gap vs `svgo`.
- **`svgm` (`534f08e`, thin `svgm.wasm`): CONDITIONAL GO as a Node-free fallback alongside `svgo` (not a replacement for `svgo`, and not `safe`).**
  - It is tiny (`531 KiB` after `wasm-opt -Oz`), pure Rust, runs unmodified inside `wasm.go`, beats `svgo` by `60x` per file (`239x` batch with 4 workers vs `svgo-per-file`), achieves `0/51` idempotency diffs, preserves SMIL/sprite-sheets/`role="img"`, and survives deep nesting up to `5,000` (`tspan`) / `15,000` (`g`) with `-zstack-size=8388608`.
  - **Conditions before wiring into `picrunch`:** resolve **`#32`** (`convertTransform` precision=5), **`#50`** (`mergePaths` `S`-curve midpoint or `--disable mergePaths`), and the newly found **`inlineStyles` + `moveElemsAttrsToGroup`** `style="..."` precedence bug (`w3c-svg11-styling-css-01.svg`).
- **If not carrying patches on a pre-1.0 single-maintainer crate:** **stay on `svgo` `4.1.0`** as the primary SVG optimiser until `svgm` `v0.5.0` ships those three fixes, then add `svgm.wasm` alongside `svgo` in the Catalogue (keeping `svgo` when installed for its `+3–4 pp` compression edge).
