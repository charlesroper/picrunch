# Picrunch

Picrunch optimises images locally and reports results as a structured manifest. This glossary fixes the domain language for its outputs.

## Language

**Optimised output**:
A same-format replacement for a source image, committed only when strictly smaller than the source.
_Avoid_: optimised file, compressed copy

**Variant**:
A new-format output derived from a source image, committed only when strictly smaller than the source. An AVIF **Variant** is skipped when it is not smaller than the WebP **Variant** from the same source.
_Avoid_: fan-out output, derivative, converted copy

**Photographic PNG**:
A PNG whose continuous-tone content cannot be palette-quantised while staying within the quality band required for graphic images. Detected operationally by the quantiser refusing the image.
_Avoid_: photo-like, PNG photo
