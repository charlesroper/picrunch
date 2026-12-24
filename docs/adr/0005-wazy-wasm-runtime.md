# ADR 0005: Adopt `wazy` as the embedded WASM runtime

- Status: Accepted — 2026-12-24
- Supersedes: Runtime decision of ADR 0002 (`docs/adr/0002-wasm-baseline-toolset.md`) only
- Related: #39 (`Phase 4: Sequenced WASM and runtime optimisations`), #44 (`Spike: benchmark wazy vs wazero on optimised WASM modules`)

## Decision

Picrunch replaces [`github.com/tetratelabs/wazero`](https://github.com/tetratelabs/wazero) `v1.10.1` with [`github.com/samyfodil/wazy`](https://github.com/samyfodil/wazy) `v0.10.0` as its embedded WASI Preview 1 runtime. `wazy` is pure Go (`CGO_ENABLED=0`), Apache-2.0-licensed, and adds the official Go module `golang.org/x/sys v0.44.0` as an indirect dependency, relaxing ADR 0002's zero-transitive-dependency note while keeping the five-target static build. On identical `.wasm` modules, the clean A/B benchmark ([`docs/research/2026-12-24-bench-wazy-vs-wazero-clean.md`](../research/2026-12-24-bench-wazy-vs-wazero-clean.md), run `51642568455`) measured Tier C perceptual batch wall time 3.22x faster on `amd64` (`-68.97%`, `p=0.000`) and 4.33x faster on `arm64` (`-76.90%`, `p=0.000`), with `0.00%` output drift. The pre-1.0 maturity risk (single primary maintainer) is accepted because the speedup is large and consistent and the code rollback remains a four-file swap.

1. **Reversibility boundary**: Stay strictly on the shared `wazero`-compatible API subset — WASI Preview 1, single-threaded, `setjmp`-free in `wasm.go` and `.github/workflows/wasi.yml` — until `wazy` reaches `v1.0` or we explicitly revisit this decision. The code rollback to `wazero` stays a four-file change (`go.mod`, `go.sum`, `wasm.go`, `wasm_test.go`); docs and comments that name the runtime need matching updates.
2. **Memory budget**: Accept about `708 MiB` peak RSS for four-worker parallel perceptual batches (`+26.50%` on `amd64` vs `wazero`, `p=0.015`; `arm64` `691.2 MiB`, `p=0.105`), while single-image warm RSS drops from `85.01 MiB` to `71.64 MiB`. Do not add memory caps or lower default `-jobs`.
3. **Verification bar**: Existing CI (`ubuntu-latest`, `windows-latest`, GoReleaser five-target cross-builds) plus the passing dual-arch Linux WASI smoke (`51612978404`) and clean A/B benchmark are sufficient. Do not add a `macos-latest` CI job.
4. **Disk cache and cleanup**: Keep `<os.UserCacheDir()>/picrunch/wasm-cache` unchanged. `wazy`'s `NATIV4` cache magic separates its entries from old `wazero` cache files safely. Do not add a cache or temporary-file cleanup CLI command or flag.
5. **Manual upgrade gate**: Upgrade `wazy` manually on demand on a dedicated branch; do not enable Dependabot or auto-bumps. Reuse `.github/workflows/bench.yml` as-is; do not add scripts or workflows. For each bump:
   1. Run `go get github.com/samyfodil/wazy@vX.Y.Z && go mod tidy`. Confirm no transitive dependency other than `golang.org/x/sys`, and that `wasm.go` stays on the `wazero`-compatible API subset.
   2. Run `make check-fast` locally and confirm `ci.yml` is green (`ubuntu-latest`, `windows-latest`, GoReleaser five-target snapshot).
   3. Dispatch `bench.yml` on the bump branch with `baseline_ref=main`, `rounds=8`, both `amd64` and `arm64`, using the matching `.wasm` set via `baseline_wasi_run_id` / `wasi_run_id` or the latest release tag.
   4. Apply the merge gate: `invariant: true`, `0` warnings on both architectures, and no statistically significant (`p < 0.05`) Tier C wall-time regression (`>5%`) or peak RSS jump (`>15%`) without explicit sign-off.
   5. Put the `benchstat` summary in **STE-80** (Simplified Technical English) in the PR or commit message. Do not add a separate `docs/research/` report unless something notable changed.

## Considered Options

- **Stay on `wazero v1.10.1`**: Rejected. The clean A/B run shows `wazy` is `3.22x`–`4.33x` faster on Tier C perceptual batches across both architectures with byte-identical outputs, all six microbenchmarked tools faster, and lower single-image warm RSS, while the runtime swap stays small.
- **Wait for `wazy v1.0` before adopting**: Rejected. The pre-1.0 risk is bounded by the shared API subset and a four-file code rollback; waiting gives up a large, measured speedup now.
- **Add memory caps or lower default `-jobs`**: Rejected. The `+26.50%` `amd64` batch RSS was accepted to keep four-worker parallelism and avoid new configuration; single-image warm RSS decreased.
- **Add a `macos-latest` CI job or new benchmark workflows**: Rejected. Existing Linux `amd64`/`arm64` smoke and benchmarks plus Windows CI and five-target cross-builds cover the runtime swap; no new workflow or script is needed.

## Consequences

- **Faster WASM Lanes**: Tier A warm microbenchmark geomean improves `-45.67%` on `amd64` and `-46.26%` on `arm64`; `TierBWarm-4` wall time improves `-32.90%` and `-32.20%`; Tier C peak RSS rises as noted above.
- **Dependency and licence change**: `go.mod` now requires `github.com/samyfodil/wazy v0.10.0` (Apache-2.0) and indirect `golang.org/x/sys v0.44.0`, replacing `github.com/tetratelabs/wazero v1.10.1`; `CGO_ENABLED=0` still holds across all five platform targets.
- **Maturity and rollback**: `wazy` is pre-1.0 with one primary maintainer. The `wazero`-compatible API boundary keeps a future code rollback to `wazero v1.10.1` to `go.mod`, `go.sum`, `wasm.go`, and `wasm_test.go`.
- **Old cache entries are harmless**: Existing `wazero` files under `picrunch/wasm-cache` are ignored by `wazy` and require no migration or cleanup command.
- **ADR 0002 remains in force otherwise**: The WASM baseline toolset, distribution, lookup precedence, single-threaded/setjmp-free build rules, cache path, and uninstall contract from ADR 0002 still apply.
