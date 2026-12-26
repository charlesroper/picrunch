# Node-Free SVG Optimiser (`oxvg` / `svgm`)

`picrunch` continues to use `svgo` (`4.1.0`) for the SVG **Lane** and does not ship `noahbald/oxvg` (`v0.0.11`) or `madebyfrmwrk/svgm` (`v0.4.0` / `534f08e`) as a replacement or fallback.

## Why this is out of scope

A primary-source audit (`docs/research/2026-12-25-svgm-evaluation.md`) and a throwaway prototype on branch [`prototype/svg-optimizers`](https://github.com/charlesroper/picrunch/tree/prototype/svg-optimizers) (`b4a7862`, originally `6c2aaa0`) evaluated both candidates against `svgo` `4.1.0` on a 51-file SVG safety corpus (`linux/arm64`). Neither is safe to ship without carrying local patches or accepting silent rendering/config regressions.

### `noahbald/oxvg` `v0.0.11` (No-Go)

- **Silent SMIL deletion:** `convertShapeToPath` drops child `<animate*>`/`<set>` elements (`feat-animations-smil-css.svg` dropped `3 -> 1`; W3C `animate-elem-02-t` dropped `4 -> 0`).
- **Unsafe config auto-loading:** no `--no-config` flag exists, and `main()` calls `Config::load()` unconditionally before subcommand flags. Stray `oxvgrc.json` or `$XDG_CONFIG_HOME/oxvg/config.json` files are auto-loaded when `--extends` is omitted, and a malformed `oxvgrc.json` crashes `oxvg` (`exit 1`) even when `--extends default` or `--config <valid.json>` is passed.
- **Stack overflows:** native `SIGABRT` stack overflow starting at nesting depth `1,000` for both `<tspan>` and `<g>`.
- **Rounding, idempotency, and footprint:** coarser path rounding on real icons (`icon-simple-github.svg` `0.48%` diff, `max=128`; `icon-simple-firefox.svg` `0.50%`, `max=128`), `19/51` non-idempotent outputs, `2` files grown (`+2 B`, `+102 B`), and a `25.2 MB` native binary (~47.5x larger than `svgm.opt.wasm`).

### `madebyfrmwrk/svgm` `534f08e` (rejected for now)

The thin `svgm-core` `wasm32-wasip1` wrapper (`-zstack-size=8388608`) is a strong technical fit (`531 KiB` after `wasm-opt -Oz`, unmodified `wasm.go` execution, `0/51` idempotency diffs, `60x` faster per file and `239x` faster in 4-worker batch vs `svgo-per-file`). However, three active rendering defects remain on `HEAD`:

- **`#32` (`convertTransform`):** precision `3` rounds `scale(0.0004996)` to `matrix(0,0,0,0,5,5)`, vanishing shapes (`hazard-svgm-32-tiny-scale.svg`, `25.00%` diff, `max=255`).
- **`#50` (`mergePaths`):** missing `S`-curve midpoint punches `evenodd` holes (`hazard-svgm-50-scurve-evenodd.svg`, `0.46%` diff, `max=255`; resolved by `--disable mergePaths`).
- **`inlineStyles` + `moveElemsAttrsToGroup` precedence bug:** on `w3c-svg11-styling-css-01.svg`, presentation `fill="green"` is hoisted onto `<g style="fill:red">`, where inline `style` wins and turns three shapes red (`4.64%` diff, `max=255`).

Additionally, `safe` collapses byte savings to `9.92%` (`-36.52 pp` vs `svgo`), `default` trails `svgo` by `-3.05 pp`, and upstream is a single-maintainer pre-1.0 project with no commits since 23 October 2026. Maintaining local patches on a pre-1.0 fork is out of scope for `picrunch`.

The independent SVG XML hardening (`validateSVG` in `pipeline.go`) already landed on `main` (`b9a8d57`).

## When to reconsider

Delete this file and re-open evaluation if:

- `svgm` (`v0.5.0+`) ships upstream fixes for `#32`, `#50`, and the `inlineStyles` + `moveElemsAttrsToGroup` precedence bug with an active release cadence, or
- Another mature, Node-free SVG optimiser passes the `prototype/svg-optimizers` safety corpus with zero SMIL/CSS/transform regressions and deterministic `--no-config` behaviour.

## Primary sources

- `docs/research/2026-12-25-svgm-evaluation.md`
- Branch [`prototype/svg-optimizers`](https://github.com/charlesroper/picrunch/tree/prototype/svg-optimizers) (`b4a7862`): `prototype_svg_optimizers/README.md`, `prototype_svg_optimizers/results.json`

## Prior requests

- #56: "Evaluate svgm as a reliable, performant SVG optimizer (native/WASM)"
