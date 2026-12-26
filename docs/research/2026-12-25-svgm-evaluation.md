# Evaluation of `madebyfrmwrk/svgm` for the SVG Lane (Issue #56)

Research report evaluating [`madebyfrmwrk/svgm`](https://github.com/madebyfrmwrk/svgm) against primary sources for `picrunch`'s SVG **Lane** (Issue #56). All upstream findings are pinned to `main` commit [`534f08ebe64dca919bf3e2ddc5d7b30259e5bd41`](https://github.com/madebyfrmwrk/svgm/commit/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41) (23 October 2026) and release [`v0.4.0`](https://github.com/madebyfrmwrk/svgm/releases/tag/v0.4.0) (18 October 2026), cross-checked against local `picrunch` sources and ADRs on 25 December 2026.

## Executive summary and recommendation

**Recommendation: run a bounded `/prototype` before wiring `svgm` into `picrunch`.** Do not replace `svgo` yet, and do not wire `svgm` `v0.4.0` unpatched.

`svgm-core` is technically well suited to `picrunch`'s WASI Preview 1 pipeline: it is 100% pure Rust (zero C/FFI, zero threads, zero `setjmp`), tiny compared with a 141.8 MiB Bun-packaged `svgo` (published native archives are 831 KiB to 1.01 MiB compressed; browser `svgm-wasm@0.4.0` is 534,617 B unpacked), and `v0.4.0` plus nine unreleased commits on `main` closed most early SVGO safety gaps. Its `-o <out>` flag already matches [`wasm.go`](../../wasm.go#L150-L152).

Four concrete blockers still prevent an immediate production commitment:

1. **Unreleased correctness fixes:** Release `v0.4.0` precedes nine commits on `main` that fix stroked-path overlap corruption ([`#49`](https://github.com/madebyfrmwrk/svgm/issues/49)), CSS geometry overrides ([`#48`](https://github.com/madebyfrmwrk/svgm/issues/48)), duplicate IDs ([`#29`](https://github.com/madebyfrmwrk/svgm/issues/29)) and `data-*` stripping ([`#28`](https://github.com/madebyfrmwrk/svgm/issues/28)).
2. **Open rendering bugs in the `default` preset on `HEAD`:** [`#50`](https://github.com/madebyfrmwrk/svgm/issues/50) (`mergePaths` merges overlapping shapes inside an `S`-curve bulge, punching `evenodd` holes) and [`#32`](https://github.com/madebyfrmwrk/svgm/issues/32) (`convertTransform` rounds matrix scales to three decimals, turning `scale(0.0004996)` into `scale(0)`).
3. **WASI stack-overflow hazard:** [`#26`](https://github.com/madebyfrmwrk/svgm/issues/26) tracks recursive tree traversal, removal and serialisation with no parser depth limit. On WASI's smaller default stack, deeply nested SVGs will trap unless mitigated.
4. **Early maturity and unverified empirical performance:** `svgm` has one contributor (`madebyshaan`, 129 commits), 16 stars, 862 total crates.io downloads for `svgm-core` and no commits since 23 October 2026. Its 100-logo benchmark corpus is not committed to the repository, and no `wasm32-wasip1` size or `wazy` benchmark exists yet.

**Independent `picrunch` improvement:** [`handleSVG`](../../pipeline.go#L616-L624) currently commits any non-empty, smaller output without checking XML validity. Adding a strict Go `encoding/xml` check before `commitOrKeep` protects the SVG **Lane** regardless of whether `svgm` passes prototyping.

---

## Verification of Issue #56 claims

Every factual claim in Issue #56 was checked against primary sources.

| Claim in Issue #56 | Verdict | Primary-source verification |
|---|---|---|
| `svgo` requires Node.js, has no official binaries, invoked as `svgo -q --input <in> --output <out>` | **Verified** | [`pipeline.go:621`](../../pipeline.go#L621), [`toolmanager.go:241-247`](../../toolmanager.go#L241-L247), [ADR 0001](../adr/0001-downloadable-tool-catalogue.md#L218-L225). |
| `svgm` is dual-licensed `MIT OR Apache-2.0`, `v0.4.0` (Oct 2026) | **Verified (nuance)** | [`Cargo.toml:7-9`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/Cargo.toml#L7-L9), `LICENSE-MIT`, `LICENSE-APACHE`. Release `v0.4.0` published 18 October 2026; `main` is nine commits ahead through 23 October 2026. GitHub's API reports `Apache-2.0` from file detection, while Cargo metadata specifies `MIT OR Apache-2.0`. |
| `svgm-core` pure Rust (`xmlparser`, `svgtypes`, `thiserror`) | **Verified (nuance)** | [`crates/svgm-core/Cargo.toml:12-15`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/Cargo.toml#L12-L15). Transitively, `svgtypes` 0.16.1 pulls `kurbo` (`arrayvec`, `smallvec`) and `siphasher`; `thiserror` 2 pulls proc-macro `thiserror-impl`. Zero C, FFI or `libc` dependencies. |
| Parse once to AST, fixed-point loop (max 10 iterations), serialise | **Verified (caveat)** | [`lib.rs:23-31`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/lib.rs#L23-L31), [`optimizer.rs:4-55`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/optimizer.rs#L4-L55). Caveat: iteration 1 is allowed to grow the document (for example when `inlineStyles` expands rules), and neither `svgm-core` nor `svgm-cli` rejects outputs larger than input. |
| `default` preset has 34 passes; conservative `safe` preset exists | **Verified** | [`config.rs:40-76,177-257`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/config.rs#L40-L76): `Default` runs 34 passes, `Safe` runs 20 passes. |
| Preserves `<title>`/`<desc>`, animations, `<foreignObject>` and symbols/defs with IDs by design | **Partially inaccurate / overstated** | `<title>`, animations and `<foreignObject>` are preserved. **Nuance 1 (`<desc>`):** `Default` enables `removeDesc` ([`config.rs:48`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/config.rs#L48)), which strips empty `<desc>` and `<desc>` starting with `Created with` or `Created using` ([`remove_desc.rs:13,44-67`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/remove_desc.rs#L13-L67)); custom descriptions survive. **Nuance 2 (`<symbol>`/`<defs>` with IDs):** in `Default`, `cleanupIds` strips unreferenced `id` attributes on non-sprite-sheet documents ([`cleanup_ids.rs:212-214`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/cleanup_ids.rs#L212-L214)), and `removeUselessDefs` removes the now ID-less `<symbol>` or `<defs>` child on iteration 2 ([`remove_useless_defs.rs:24-35`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/remove_useless_defs.rs#L24-L35)). Only defs-only sprite sheets, referenced IDs, scripted/`:target` SVGs and `Safe` preserve unreferenced `<symbol id>` unconditionally. |
| Author benchmark: 100 logos, 18.1% vs 18.2%, 19x per-file, 2.4x batch, SVGO wins 66 vs 32 | **Verified (with caveats)** | Matches [`benchmark-results.md:1-21`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/benchmark-results.md#L1-L21) (2 ties; 756,985 B vs 755,986 B on 902.8 KiB total; Apple Silicon). Caveats: the 100 logos are not in the repo (`crates/svgm-core/benches/corpus/` holds only eight files), none of the author's 54 real logo sweep files contained `<style>` ([`#41`](https://github.com/madebyfrmwrk/svgm/issues/41)), and the run measured unreleased `main` after `#28`, not `v0.4.0`. |
| No `linux/arm64` release asset; `svgm-wasm` is browser `wasm-bindgen` | **Verified** | [`.github/workflows/release.yml:49-58`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/.github/workflows/release.yml#L49-L58) publishes only `x86_64-unknown-linux-gnu`, `x86_64-apple-darwin`, `aarch64-apple-darwin` and `x86_64-pc-windows-msvc` (with no checksum file). [`crates/svgm-wasm/Cargo.toml:14`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-wasm/Cargo.toml#L14) targets browser `wasm-bindgen`, not WASI. |
| 15 stars, 1 fork, 22 open issues (incl. `#50`) | **Slightly outdated** | As of 25 December 2026: **16 stars**, 1 fork, 22 open issues, 0 open PRs, 1 contributor (`madebyshaan`). |

---

## Q1. Reliability and bug audit

### Maturity and project health

`madebyfrmwrk/svgm` was created on 5 April 2026 and has one contributor (`madebyshaan`, 129 commits). Development shows two intense bursts (April 2026 through `v0.3.8`, then October 2026 for `v0.3.9` and `v0.4.0` plus nine post-`v0.4.0` commits ending 23 October 2026), followed by two months without pushes. Crates.io records 862 total downloads for `svgm-core` (285 recent).

The positive counterbalance is engineering discipline: `v0.3.9` fixed libFuzzer hangs and panics ([`#22`](https://github.com/madebyfrmwrk/svgm/issues/22), [`#23`](https://github.com/madebyfrmwrk/svgm/issues/23), [`#24`](https://github.com/madebyfrmwrk/svgm/issues/24)), `v0.4.0` audited all 34 default passes against SVGO 4.0.1 and expanded the test suite from 356 to 670 tests ([`CHANGELOG.md:21`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/CHANGELOG.md#L21)), and [`scripts/sweep.py`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/scripts/sweep.py) tests idempotency, panics, empty outputs and `rsvg-convert` pixel diffs. However, `scripts/sweep.py` is not run in [`.github/workflows/ci.yml`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/.github/workflows/ci.yml), and the 59 committed fixtures in `crates/svgm-core/tests/fixtures/` have no automated pixel-equivalence tests in `cargo test` – only XML re-parse, substring assertions and idempotency checks ([`integration.rs:12-26`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/tests/integration.rs#L12-L26)).

### Audit of all 22 open issues on `HEAD` (`534f08e`)

Most of the 22 open issues were filed during the maintainer's 18 October 2026 SVGO-parity audit. Separating active rendering/robustness defects on `HEAD` from pure compression gaps clarifies the real risk surface:

#### Active rendering or correctness bugs on `HEAD`

| Issue | Pass / component | Presets affected | Verified defect on `534f08e` |
|---|---|---|---|
| [`#50`](https://github.com/madebyfrmwrk/svgm/issues/50) | `mergePaths` | `Default` only | `gather_points_from` ([`merge_paths.rs:667-679`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/merge_paths.rs#L667-L679)) omits `mid(start, c2)` for an `S` curve not preceded by `C`/`S`. Shapes inside the curve bulge look disjoint and get merged, punching `evenodd` holes (281 differing pixels in repro; also triggered when `convertPathData` simplifies a smooth first `C` to `S`). |
| [`#32`](https://github.com/madebyfrmwrk/svgm/issues/32) | `convertTransform` | `Default` only | Matrix entries `a,b,c,d` use `precision = 3` ([`convert_transform.rs:467-491`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/convert_transform.rs#L467-L491)) instead of SVGO's `transformPrecision = 5`. Turns `scale(0.0004996)` into `scale(0)` (element vanishes), treats `matrix(1.0004 0 0 1 0 0)` as identity, and drifts rotation matrices by ~1e-3. |
| [`#31`](https://github.com/madebyfrmwrk/svgm/issues/31) | `convertPathData` | `Default` only | Relative-subpoint rounding does not compensate accumulated error (up to `n * 0.0005` over `n` relative segments). Currently masked on ties because ties pick absolute, but active on shorter relative chains. |
| [`#33`](https://github.com/madebyfrmwrk/svgm/issues/33) | `cleanupNumericValues` | `Safe` and `Default` | Uses `strong_round` instead of `toFixed`, introducing up to `10^-precision` error rather than `0.5 * 10^-precision` (subtle numeric drift, not invalid XML). |
| [`#38`](https://github.com/madebyfrmwrk/svgm/issues/38) (item `1i`) | `removeHiddenElems` | `Safe` and `Default` | A `display="none"` group containing a referenced `<linearGradient>` deletes the gradient and leaves a dangling `url(#...)`. Shared with SVGO 4.0.1. (Items `1e` and `1f` in `#38` were already fixed in `v0.4.0`.) |
| [`#41`](https://github.com/madebyfrmwrk/svgm/issues/41) (residual) | `inlineStyles`, `minifyStyles` | `Safe` (`minifyStyles`) and `Default` | `v0.4.0` fixed the four major cascade/at-rule bugs (A–E) and colour lengthening in `minifyStyles`. Remaining items on `HEAD`: [`inline_styles.rs:506`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/inline_styles.rs#L506) writes remaining `<style>` text as `NodeKind::Text` rather than CDATA (valid standalone XML, breaks inline HTML if `<` or `>` appears in CSS), and [`minify_styles.rs:64-90`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/minify_styles.rs#L64-L90) collapses whitespace inside quoted CSS strings. `!important` declarations are safely left in the stylesheet ([`inline_styles.rs:550`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/passes/inline_styles.rs#L550)). |
| [`#25`](https://github.com/madebyfrmwrk/svgm/issues/25) | `parser` / `minifyWhitespace` | `Safe` and `Default` | HTML named entities (`&nbsp;`, `&copy;`) stay literal (`&amp;nbsp;`); Illustrator DOCTYPE entities containing XML markup are escaped as text (`&lt;rect.../&gt;`) instead of parsed as elements; `&#X41;` is not decoded; `str::trim()` deletes U+00A0 (`&nbsp;`) text nodes. |

#### Active robustness and crash bugs on `HEAD`

- **[`#26`](https://github.com/madebyfrmwrk/svgm/issues/26) (stack overflow, both presets):** `Document::traverse` ([`ast.rs:150-160`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/ast.rs#L150-L160)), `Document::remove` ([`ast.rs:75-81`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/ast.rs#L75-L81)) and `serialize_node` ([`serializer.rs:33-129`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/serializer.rs#L33-L129)) recurse once per nesting level with no parser depth cap. Native `svgm` aborts with SIGABRT (exit 134, uncatchable by `catch_unwind`) at ~45,000 nested `<tspan>` or ~140,000 nested `<g>`. Under WASI's default 1 MiB stack, this trap triggers at much shallower nesting unless the stack is enlarged or `#26` is fixed. Three passes also perform O(d²) ancestor walks.
- **[`#27`](https://github.com/madebyfrmwrk/svgm/issues/27) (strict XML parser, both presets):** `parser.rs` fails closed (returns an error without writing corrupt output) on misplaced `<?xml?>` declarations or trailing junk after `</svg>`, which SVGO's `sax` tolerates.

#### Compression and feature parity issues (13 remaining issues, no rendering breakage)

[`#15`](https://github.com/madebyfrmwrk/svgm/issues/15) (`svgtypes` path parser), [`#30`](https://github.com/madebyfrmwrk/svgm/issues/30) (bake arbitrary affine transforms), [`#34`](https://github.com/madebyfrmwrk/svgm/issues/34) (full 148-colour table and `rgb()` grammar), [`#35`](https://github.com/madebyfrmwrk/svgm/issues/35) (arc merging), [`#36`](https://github.com/madebyfrmwrk/svgm/issues/36) and [`#37`](https://github.com/madebyfrmwrk/svgm/issues/37) (`removeUnknownsAndDefaults` parity), [`#39`](https://github.com/madebyfrmwrk/svgm/issues/39) (group attribute hoisting; its safety guards largely landed in `v0.4.0`), [`#40`](https://github.com/madebyfrmwrk/svgm/issues/40) (serialiser micro-savings), [`#42`](https://github.com/madebyfrmwrk/svgm/issues/42)–[`#45`](https://github.com/madebyfrmwrk/svgm/issues/45) (opt-in passes, per-pass params, CLI parity) and [`#46`](https://github.com/madebyfrmwrk/svgm/issues/46) (15 deferred parity items).

### `default` vs `safe` preset assessment

- **`safe` (20 passes)** disables all structural, transform, style-inlining, ID-renaming and path-rewriting passes (`removeDesc`, `removeUselessDefs`, `removeUselessStrokeAndFill`, `inlineStyles`, `removeNonInheritableGroupAttrs`, `convertEllipseToCircle`, `convertShapeToPath`, `moveElemsAttrsToGroup`, `moveGroupAttrsToElems`, `convertTransform`, `collapseGroups`, `cleanupIds`, `convertPathData`, `mergePaths`). It avoids `#50`, `#32`, `#31` and unreferenced `<symbol id>` removal, but gives up almost all path and transform compression – likely leaving it far behind SVGO on typical vector assets.
- **`default` (34 passes)** achieves SVGO-comparable compression (18.1% vs 18.2% on the author's logo set) but exposes `#50` (`mergePaths`) and `#32` (`convertTransform`). Because `svgm_core::Config.pass_overrides` supports per-pass disables ([`config.rs:23-24`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/src/config.rs#L23-L24)), a prototype can compare `safe`, `default` and `default` with `mergePaths=false` (or a two-line patch for `#50`) on a pixel-equivalence corpus.
- **Never-larger-than-source guarantee:** `svgm` itself does **not** enforce this (`optimizer.rs:19-24` permits iteration 1 growth). `picrunch`'s [`commitOrKeep`](../../pipeline.go#L646-L666) already enforces strict shrinkage (`candSize >= bytesIn` skips and preserves the original).

---

## Q2. Performance: what is verified vs what needs a prototype

### Verified from primary sources

- **Author native Apple Silicon benchmark** ([`benchmark-results.md:10-21`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/benchmark-results.md#L10-L21), [`scripts/benchmark.py`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/scripts/benchmark.py)): on 100 logos (902.8 KiB total), `svgm` (post-`#28` `main`) vs SVGO 4.0.1 measured:
  - Compression: 18.1% (756,985 B) vs 18.2% (755,986 B); SVGO smaller on 66 files, `svgm` on 32, two tied.
  - Per-file invocation (one process per file, matching `picrunch`'s invocation model): 633 ms vs 12,126 ms (**19x faster**, dominated by Node.js startup overhead per file).
  - Batch mode (`-r` vs `-f`): 119.8 ms vs 292.9 ms (**2.4x faster**).
- **Binary size baseline:** `v0.4.0` native release archives are 830,981 B (`windows/amd64` zip) to 1,008,319 B (`linux/amd64` tar.gz). Browser `svgm-wasm@0.4.0` on npm has `unpackedSize: 534,617` bytes (including JS/TS bindings, post `wasm-opt -Oz`).
- **`picrunch` `wazy` execution model:** [`wasm.go:88-112`](../../wasm.go#L88-L112) compiles each `.wasm` module once per process (and caches compiled native code on disk under `<UserCacheDir>/picrunch/wasm-cache` per [ADR 0002](../adr/0002-wasm-baseline-toolset.md#L180-L195) and [ADR 0005](../adr/0005-wazy-wasm-runtime.md#L21)), then instantiates fresh guest instances across Go worker goroutines. This eliminates per-file process spawn overhead entirely in multi-SVG runs.

### Empirical gaps requiring a prototype

Primary sources cannot answer the following; they must be measured on idle `amd64` and `arm64` hosts:

1. Stripped `wasm32-wasip1` `.wasm` size (with `+simd128` + fat LTO, matching `pngquant.wasm` and `dssim.wasm` in [`.github/workflows/wasi.yml:279-282`](../../.github/workflows/wasi.yml#L279-L282)).
2. Cold and warm per-file and batch wall-time of `svgm.wasm` under `wazy` vs native `svgm` vs native `svgo` on both `amd64` and `arm64`.
3. Compression ratio gap between `default`, `default` (`mergePaths=false`), `safe` and `svgo` 4.1.0 across a public corpus that includes `<style>`-heavy and Illustrator/Inkscape/Figma SVGs.

---

## Q3. Build feasibility (`wasm32-wasip1` and `linux/arm64`)

### `wasm32-wasip1`: build a thin wrapper over `svgm-core`, not `svgm-cli`

Inspecting every dependency of `svgm-core` and `svgm-cli` establishes a clear boundary:

| Target | Direct & transitive runtime dependencies | WASI Preview 1 hazards | Verdict |
|---|---|---|---|
| **`svgm-core`** ([`crates/svgm-core/Cargo.toml`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-core/Cargo.toml)) | `xmlparser 0.13` (0 deps), `svgtypes 0.16` → `kurbo 0.13` (`arrayvec`, `smallvec`) + `siphasher 1.0`, `thiserror 2` (`thiserror-impl` proc-macro only) | **None.** Pure Rust, no C/FFI, no `libc`, no `getrandom`, no `std::thread`, no `setjmp`, no filesystem I/O. Uses Rust Edition 2024 (`rustc >= 1.85`); `picrunch`'s [`.github/workflows/wasi.yml:74`](../../.github/workflows/wasi.yml#L74) already pins Rust `1.100.1`. | **Clean fit** |
| **`svgm-cli`** ([`crates/svgm-cli/Cargo.toml`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-cli/Cargo.toml)) | `svgm-core`, `clap 4` (`derive`), `indicatif 0.17`, `console 0.15` (`libc`), `toml 0.8`, `serde 1` | `indicatif` pulls `console` (`libc`), `portable-atomic` and `web-time` (browser `wasm32` crate, not WASI-native); [`main.rs:464`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-cli/src/main.rs#L464) calls `sp.enable_steady_tick(...)` (spawns a thread unless `--quiet` or piped); [`main.rs:417`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-cli/src/main.rs#L417) uses `std::panic::catch_unwind` (no-op under WASI `panic=abort`); bloats `.wasm` with TUI/TOML/clap code `picrunch` never uses. | **Avoid for WASI** |

**Recommended WASI build strategy:** compile a ~50-line Rust `main.rs` wrapper binary in `.github/workflows/wasi.yml` against pinned `svgm-core` (and a committed `.github/workflows/svgm.Cargo.lock`, since upstream commits no `Cargo.lock`). That wrapper parses only the flags `picrunch` invokes (`--no-config`, `--quiet`, optional `--preset <safe|default>`, `-o <out>`, `<in>`), reads `<in>` with `std::fs::read_to_string`, calls `svgm_core::optimize_with_config`, and writes `<out>`. It needs no `wasi-sdk` C toolchain at all (unlike `pngquant.wasm` and `dssim.wasm`), compiles with `CARGO_TARGET_WASM32_WASIP1_RUSTFLAGS="-C target-feature=+simd128 -C link-arg=-zstack-size=8388608"` (mitigating `#26`'s shallow-stack risk pending an iterative fix) plus `CARGO_PROFILE_RELEASE_LTO=fat` and `CARGO_PROFILE_RELEASE_CODEGEN_UNITS=1`, and strips with `llvm-strip`.

### `linux/arm64` native asset

Upstream omits `aarch64-unknown-linux-gnu` solely because [`.github/workflows/release.yml:49-58`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/.github/workflows/release.yml#L49-L58) does not list it in the build matrix. `svgm-cli` has zero platform-specific assembly or native C libraries, so an upstream PR adding `aarch64-unknown-linux-gnu` (on GitHub's `ubuntu-24.04-arm` runner, which `picrunch` already uses in `wasi.yml`) would close the native gap directly.

However, notice a `picrunch` architectural consequence: if `svgm.wasm` under `wazy` is within ~1–2 ms per file (to be verified in the prototype), `picrunch` can ship `svgm.wasm` on `linux/arm64` via the existing ADR 0002 fallback without maintaining a custom native `linux/arm64` build – or even use `svgm.wasm` on all five platforms if upstream lacks checksums or if `picrunch` avoids depending on an un-checksummed, pre-1.0 upstream release layout (see Q4).

### Brief ecosystem context (alternatives if `svgm` fails prototyping)

- **[`noahbald/oxvg`](https://github.com/noahbald/oxvg)** (Rust, MIT, 647 stars, 32 open issues, pushed 22 December 2026): active Rust SVGO port with CLI, Wasm and Rust library crates; substantially higher community adoption than `svgm` and worth evaluating as the next candidate if `svgm` fails the safety corpus.
- **[`tdewolff/minify`](https://github.com/tdewolff/minify)** (Go, MIT, 4,164 stars, pushed 16 December 2026): pure-Go web minifier with an SVG minifier; could run in-process without WASM, though it focuses on syntactic/token minification rather than full SVGO-class geometric path and transform optimisation.
- **[`RazrFalcon/svgcleaner`](https://github.com/RazrFalcon/svgcleaner)** (Rust): archived since October 2021; not viable.

---

## Q4. `picrunch` integration and ADR impact

### CLI invocation and `wasm.go` compatibility

- **Invocation:** `svgm --no-config --quiet -o <out> <in>` (plus `--preset safe` if the prototype dictates).
  - `--no-config` ([`svgm-cli/src/main.rs:64-65,103-105`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-cli/src/main.rs#L64-L65)) skips walking parent directories for `svgm.config.toml`, guaranteeing deterministic runs.
  - `--quiet` ([`main.rs:80-81,450`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-cli/src/main.rs#L80-L81)) suppresses spinners (and the `indicatif` ticker thread) and summary output on stderr.
  - `-o <out>` ([`main.rs:40-41,497`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-cli/src/main.rs#L40-L41)) disables automatic piped-stdout detection ([`main.rs:447`](https://github.com/madebyfrmwrk/svgm/blob/534f08ebe64dca919bf3e2ddc5d7b30259e5bd41/crates/svgm-cli/src/main.rs#L447)) and writes directly to `<out>`.
- **`wasm.go`:** `-o` is already in [`outputFlags`](../../wasm.go#L150-L152). Passing `<in>` from the source directory and `-o <tmpDir>/opt.svg` mounts the source directory read-only at `/src` and `tmpDir` read-write at `/tmp`. **Zero changes to `wasm.go` are needed.**

### Mandatory SVG commit validation in `pipeline.go`

[`handleSVG`](../../pipeline.go#L616-L624) currently runs:

```go
if _, _, code, err := task.reg.Run(task.reg.Path(toolSvgo), "-q", "--input", task.origSrc, "--output", out); err == nil && code == 0 {
    return []OutputItem{commitOrKeep(task.origSrc, out, filepath.Join(task.destDir, task.stem+".svg"), "svg", "svgo", task.bytesIn, 0, task.cfg.InPlace)}
}
```

It does not inspect `out` beyond `nonEmptySize` and `candSize < bytesIn`. Because SVG is an XML document where a buggy pass could emit truncated markup, unclosed tags, invalid characters or a non-`<svg>` root that happens to be smaller than the source, `handleSVG` should validate candidate outputs before committing:

1. Parse `out` to EOF with Go stdlib `encoding/xml.NewDecoder` (`Strict: true`, standard XML entities only) and reject any syntax error.
2. Verify that the first (and only) root `xml.StartElement` has local name `"svg"`.
3. Optionally check that every element/attribute namespace prefix (other than `xml` and `xmlns`) is declared in an enclosing `xmlns:<prefix>` scope, because Go's `encoding/xml` does not fail on undeclared prefixes in `Strict: true` mode.

If validation fails, discard the candidate (same as a failed tool run so `commitOrKeep` preserves the original).

### Replacement vs coexistence (`svgo` and `svgm`)

| Option | Behaviour | Pros | Cons |
|---|---|---|---|
| **A. Keep `svgo`, add `svgm` as downloadable preferred or fallback tool** | Catalogue gains `svgm` (native prebuilts on 4/5 platforms + `svgm.wasm` on `linux/arm64`, or `svgm.wasm` on all 5 platforms). `handleSVG` prefers `svgo` when installed and falls back to `svgm` (or races both via `laneRace` in `-max` Mode, or prefers `svgm` once validated). | Zero breakage for existing `svgo` users; zero-Node.js SVG optimisation via `picrunch install` on all 5 platforms; easy rollback if an upstream `svgm` bug surfaces; aligns with `icotool`/`magick` and `ssimulacra2`/`dssim` dual-tool seams already in `picrunch`. | Adds a 19th tool to `catalogueOrder` ([`registry.go:40-44`](../../registry.go#L40-L44)), `doctor`, `install`, docs and `SKILL.md` (`TestBlackBoxHelpMatchesSkillDefinition`). |
| **B. Replace `svgo` with `svgm`** | Remove `svgo` from the SVG **Lane** and Catalogue. | Simpler single-tool SVG **Lane**. | Breaks existing users with `svgo` on `PATH`; commits `picrunch` exclusively to a 16-star, single-maintainer pre-1.0 project with open rendering bugs (`#50`, `#32`); contradicts parent spec story 25 ([`docs/picrunch-spec-issue.md:39`](../picrunch-spec-issue.md#L39)) without an explicit spec amendment. |

**Recommendation:** choose **Option A** (coexist with `svgo`) if the prototype passes. Specifically:

- If `svgo` is present on the host, keep supporting it (either racing `svgo` and `svgm` in the SVG **Lane** or selecting one deterministically – to be decided after the prototype measures compression and reliability).
- Update [ADR 0002](../adr/0002-wasm-baseline-toolset.md#L79-L83) (which currently lists `svgo` as out of scope for WASM) and [ADR 0001](../adr/0001-downloadable-tool-catalogue.md#L218-L225) to record `svgm` and its WASM fallback.
- If `picrunch` adopts upstream native `svgm` assets on 4/5 platforms, wait for an upstream release (`v0.4.1+`) that includes the post-`v0.4.0` fixes (`#49`, `#48`, `#29`, `#28`) and `#50`, because `v0.4.0` itself still has `#49` and `#28`. Using our own `svgm.wasm` built from a pinned commit (or `v0.4.1+`) avoids shipping `v0.4.0` regressions while keeping all five platforms on identical, reproducible behaviour.

---

## Concrete next steps: `/prototype` pass/fail gate

Run a throwaway `/prototype` before opening implementation tickets. The prototype should build a thin WASI CLI wrapper over `svgm-core` pinned to `534f08e` (with a local test variant patching `#50` or disabling `mergePaths`) and measure four pass/fail gates:

1. **WASI build and size gate:**
   - Compile the thin `svgm-core` wrapper for `wasm32-wasip1` (`+simd128`, fat LTO, `codegen-units=1`, stripped, enlarged stack `-zstack-size=8388608`).
   - **Pass criterion:** clean compile on Rust `1.100.1`, reproducible hash, stripped `.wasm` size `<= 1.5 MiB`, and clean execution inside `picrunch`'s `wazy` runner on both `amd64` and `arm64`.
2. **Reliability and pixel-equivalence corpus gate:**
   - Assemble a reproducible public safety corpus (W3C SVG 1.1/2 test suite samples, SVGO plugin fixtures, Bootstrap/Heroicons/Simple Icons, plus SVGs with `<title>`, custom `<desc>`, SMIL `<animate>`, `<foreignObject>`, `<style>` with `@media`/`:hover`, `<switch>`, `<symbol>`/`<use>`, Illustrator DOCTYPE entities and deep nesting).
   - Compare `default`, `default` (`mergePaths=false`), `safe` and `svgo` 4.1.0 for: (a) strict Go `encoding/xml` validity, (b) `rsvg-convert` (or headless Chromium/resvg) rendered-pixel equivalence against source, (c) accessibility/animation/`<foreignObject>` preservation, (d) idempotency (`opt(opt(x)) == opt(x)`) and (e) deep-nesting survival without trapping.
   - **Pass criterion:** 0 malformed XML outputs, 0 panics/traps on real-world nesting depths, 100% idempotency and 0 unexpected rendered-pixel regressions (or a clearly bounded pass override that achieves 0 regressions while retaining competitive compression).
3. **Performance and compression gate:**
   - Benchmark `svgm.wasm` (cold and warm under `wazy`), native `svgm` and `svgo` 4.1.0 interleaved on idle `amd64` and `arm64` hosts (per-file and batch).
   - **Pass criterion:** warm `svgm.wasm` beats `svgo` on per-file latency on both architectures, and total corpus byte savings stay within ~2 percentage points of `svgo` 4.1.0.
4. **Triage decision:**
   - **Go:** if gates 1–3 pass, open follow-up tickets to (a) add Go `encoding/xml` SVG validation to `handleSVG`, (b) add `svgm.wasm` to `.github/workflows/wasi.yml` (pinned to `v0.4.1+` once upstream ships `#49`/`#50`/`#32` or a patched pin), and (c) wire `svgm` alongside `svgo` in `registry.go`, `toolmanager.go`, `pipeline.go`, ADRs and `SKILL.md`.
   - **No-Go:** if `svgm` fails the pixel-equivalence gate or upstream remains stagnant with `#50`/`#32`/`#26` unfixed, still land Go `encoding/xml` validation in `handleSVG`, reject `svgm`, and evaluate [`noahbald/oxvg`](https://github.com/noahbald/oxvg) next.
