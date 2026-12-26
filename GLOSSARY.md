# picrunch

The `picrunch` CLI optimises images locally and reports results as a structured **Manifest**. This glossary fixes the domain language for its outputs.

## Language

**Optimised output**:
A same-format replacement for a source image, committed only when strictly smaller than the source.
_Avoid_: optimised file, compressed copy

**Variant**:
A new-format output derived from a source image, committed only when strictly smaller than the source. An AVIF **Variant** is skipped when it is not smaller than the WebP **Variant** from the same source, and a WebM **Variant** is skipped when it is not smaller than the MP4 **Variant** from the same source.
_Avoid_: fan-out output, derivative, converted copy

**Lane**:
A pipeline path that turns a source image into an **Optimised output** or a **Variant**. Lanes producing the same output race, and the smallest result is committed subject to the commit rules.
_Avoid_: track, route

**Manifest**:
The structured JSON report of a run, listing each source's outputs, their statuses and byte counts, and the run totals. The `checksums.txt` file published alongside the release archives is the checksum manifest, not a Manifest.
_Avoid_: output file, log

**Mode**:
The operating preset of a run — fast, lossless, max, perceptual, budget, or compatible combinations thereof — selecting which **Lanes** run and their encoder settings. `-max` trades more time for smaller output without lowering perceptual quality.
_Avoid_: configuration, settings

**Photographic PNG**:
A PNG whose continuous-tone content cannot be palette-quantised while staying within the quality band required for graphic images. Detected operationally by the quantiser refusing the image at the default quality floor; a stricter probe marks borderline images (both branch families race), and `-photographic` / `-graphic` force the classification either way.
_Avoid_: photo-like, PNG photo

**Catalogue**:
The frozen per-platform mapping of external encoder tools to their official native prebuilt download sources, WASM fallback modules, or distro fallback instructions.
_Avoid_: tool list, registry, manifest

**Run journal**:
An ephemeral per-file record of completed **Optimised outputs** and **Variants** written during a run so an interrupted run preserves what finished and a resumed run can skip completed files without altering the final **Manifest**. Deleted once the run completes.
_Avoid_: checkpoint, sidecar, state file, resume log

**Byte budget**:
A maximum output file-size ceiling applied independently to each participating **Lane**, steering encoder quality or palette size to the highest fidelity that fits within the ceiling.
_Avoid_: target size, size cap, file-size limit

**Indexed WebP**:
A lossless WebP **Variant** encoded from a palette-quantised graphic PNG, trading colour count for smaller lossless compression without introducing lossy artefacts.
_Avoid_: quantised WebP, paletted WebP, graphic lossless WebP
