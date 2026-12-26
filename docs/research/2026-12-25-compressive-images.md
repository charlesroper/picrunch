# Research: Oversized (2x+) Aggressive Compression ("Compressive Images") for `picrunch` Automation

**Issue:** `charlesroper/picrunch#27`
**Date:** 25 December 2026
**Status:** Research complete – recommendation below

## Executive summary and recommendation

**Verdict: no-go on classic 2012 "compressive images" automation; prototype a narrow, opt-in high-DPR quality experiment first.**

Primary sources from browser engines, codec maintainers and web performance engineers split "compressive images" into two distinct techniques with opposite engineering trade-offs:

1. **Classic 2012 compressive images (no-go):** shipping an oversized 2x, heavily compressed image to 1x viewports and relying on browser downsampling to beat a 1x image on transfer bytes. Filament Group's original 2012 comparison pitted a 1024x768 Photoshop quality-0 JPEG (44KB) against an over-encoded 400x300 Photoshop quality-90 JPEG (95KB), and Filament Group added an April 2020 warning flagging the post as outdated ([Filament Group, 2012](https://www.filamentgroup.com/lab/compressive-images.html)). Modern displays are predominantly high-DPR, where a 2x asset is rendered 1:1 to physical pixels with no browser downsampling at all; modern WebP and AVIF encoders already eliminate most 1x JPEG blocking; and serving 2x dimensions to 1x or small-viewport devices pays up to 4x decoded pixel memory and full-frame decode cost for WebP and AVIF.
2. **DPR-aware aggressive compression for intended 2x assets (prototype):** when a site already serves 2x-density assets for high-DPR displays, human vision tolerates much lower encoder quality at 2x physical pixel density than at 1x, roughly halving 2x byte size while staying sharper than 1x ([Jake Archibald, 2021](https://jakearchibald.com/2021/serving-sharp-images-to-high-density-screens/)). In `picrunch`, [`perceptual.go`](../../perceptual.go#L107-L191) currently clamps quality search to `q >= 55` for MozJPEG and WebP and `cq-level <= 42` for AVIF, which prevents reaching those aggressive 2x settings even when a user lowers `-target`.

Whether 2x low-quality encoding beats 1x moderate-quality encoding across `picrunch`'s exact MozJPEG, `cwebp` and `avifenc` pipelines – and whether `ssimulacra2` or `dssim` reliably predicts visual parity across scales – cannot be settled from literature alone. Run the small offline prototype benchmark specified in [Recommended next steps](#recommended-next-steps) before writing a feature spec.

---

## How compressive images work (and why DPR matters)

### The 2012 premise vs the 2021 high-DPR reality

Daan Jobsis (Netvlies, "Retina Revolution", 2012) and Scott Jehl ([Filament Group, 7 November 2012](https://www.filamentgroup.com/lab/compressive-images.html)) observed that for JPEG, lowering the quality setting reduced file size faster than doubling pixel dimensions increased it. In Filament Group's demonstration, both images rendered in a 400x300 CSS pixel box:

- 400x300px JPEG saved at Photoshop quality 90: **95KB**.
- 1024x768px JPEG saved at Photoshop quality 0, scaled down by the browser: **44KB**.

That 2012 framing assumed two conditions that no longer hold together: a 1x baseline saved at an unusually high quality (Photoshop 90) and no native HTML `<picture>` or `srcset` mechanism to separate 1x from 2x devices.

Jake Archibald revisited the problem in June 2021 ([Halve the size of images by optimising for high density displays](https://jakearchibald.com/2021/serving-sharp-images-to-high-density-screens/)). Using April 2021 gov.uk traffic data from Matt Hobbs, Archibald reported that **80% of users had a device pixel ratio (DPR) of 1.5 or higher**: over 99.9% of mobile users, 78% of tablet users and 32% of desktop users.

This changes the optical mechanism completely:

- **On a 1x display (DPR = 1):** a 2x-wide image (eg 800px displayed in a 400 CSS px slot) is downsampled 2:1 by the browser. Averaging 2x2 luma pixels attenuates high-frequency compression noise, and for 4:2:0 subsampled images the 1/2-resolution chroma planes align 1:1 with the 1x output grid (see [Q1](#q1-modern-codecs-mozjpeg-vs-webp-vs-avif)).
- **On a 2x display (DPR = 2):** an 800px image in a 400 CSS px slot maps **1:1 to physical device pixels**. The browser performs **zero downsampling**. Compression artefacts are still present at full pixel amplitude; they look acceptable only because the human eye cannot easily resolve pixel-scale artefacts at high physical pixel density from a normal viewing distance, while it does resolve the extra edge sharpness over a 1x image ([Archibald, 2021](https://jakearchibald.com/2021/serving-sharp-images-to-high-density-screens/)).
- **On a 1x display receiving a low-q 2x asset at 1:1 CSS pixels:** if standard width-descriptor `srcset` (`800w`) serves an aggressively compressed 800px image to an 800 CSS px slot on a 1x desktop monitor, the artefacts become plainly visible. Archibald demonstrated this directly with his red panda WebP test (400 CSS px display):
  - 1x (400w), WebP quality 80: **14.9KB** (softer on 2x screens).
  - 2x (800w), WebP quality 80: **45.2KB**.
  - 2x (800w), WebP quality 44: **21.2KB** – 53% smaller than 2x quality 80 and sharp at 2x density, **but still 42% larger than 1x quality 80**, and visibly degraded when viewed at 1:1 CSS pixels ([Archibald, 2021](https://jakearchibald.com/2021/serving-sharp-images-to-high-density-screens/)).

Archibald concluded that standard `srcset` width descriptors alone cannot safely mix low-quality 2x assets with 1x assets. Sites must either split high-DPR sources using `<picture>` with `<source media="(-webkit-min-device-pixel-ratio: 1.5)" ...>` (an approach he notes the Guardian uses, with format negotiation handled server-side) or accept the "lazy" single-asset compromise of always encoding at 2x the maximum CSS width – at the cost of shipping larger files and extra decoding work to smaller viewports ([Archibald, 2021](https://jakearchibald.com/2021/serving-sharp-images-to-high-density-screens/)).

---

## Q1: Modern codecs (MozJPEG vs WebP vs AVIF)

### Why 2x + low quality helped legacy JPEG

Legacy JPEG encodes luma in fixed 8x8 Discrete Cosine Transform (DCT) blocks with no in-loop deblocking filter and defaults to 4:2:0 chroma subsampling (storing Cb and Cr at half resolution horizontally and vertically). In `mozilla/mozjpeg`, `JCS_YCbCr` still defaults to 2x2 luma sampling factors (`h_samp_factor = 2`, `v_samp_factor = 2`, ie 4:2:0) while adding trellis quantisation, DC trellis optimisation and progressive scan optimisation (`jcparam.c`, [lines 499–517](https://github.com/mozilla/mozjpeg/blob/master/jcparam.c#L499-L517) and [lines 615–623](https://github.com/mozilla/mozjpeg/blob/master/jcparam.c#L615-L623)).

When a 2x 4:2:0 image is downsampled by 50% to 1x CSS pixels:

- The 8x8 DCT block grid shrinks to 4x4 display pixels, pushing ringing and block-boundary energy to higher spatial frequencies.
- The half-resolution U and V chroma planes already match the 1x target dimensions, effectively yielding full-resolution 4:4:4 chroma at 1x display size. Chromium's GPU decode cache explicitly exploits this geometry: when downscaling a 4:2:0 image to 50% (mip level 1), it promotes the scaled YUVA texture to 4:4:4 so the UV planes stay unscaled rather than blurring chroma further ([`cc/tiles/gpu_image_decode_cache.cc`, lines 318–333](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/cc/tiles/gpu_image_decode_cache.cc)).

### How WebP and AVIF change the equation

| Codec (`picrunch` tool) | Block / transform design | In-loop artefact suppression | Default chroma subsampling in `picrunch` | Primary failure mode at low quality |
|---|---|---|---|---|
| **MozJPEG** (`cjpeg`) | Fixed 8x8 DCT blocks | None (post-decode only) | 4:2:0 ([`registry.go:315-317`](../../registry.go#L315-L317); [`jcparam.c:619-622`](https://github.com/mozilla/mozjpeg/blob/master/jcparam.c#L619-L622)) | 8x8 blocking, ringing, colour banding ([Archibald, 2020](https://jakearchibald.com/2020/avif-has-landed/)) |
| **Lossy WebP** (`cwebp`) | VP8 16x16 macroblocks with 4x4/16x16 intra-prediction and 4 adaptive quantisation segments ([Google WebP docs](https://developers.google.com/speed/webp/docs/compression)) | In-loop deblocking filter | Fixed 4:2:0 (lossy VP8 supports 4:2:0 only; [Archibald, 2020](https://jakearchibald.com/2020/avif-has-landed/)) | Texture smoothing, muddying and mild blocking at very low `q` |
| **AVIF** (`avifenc` + `libaom`) | AV1 64x64 or 128x128 superblocks recursively partitioned down to 4x4 ([AV1 Spec](https://aomediacodec.github.io/av1-spec/)) | Three-stage in-loop pipeline: deblocking, Constrained Directional Enhancement Filter (CDEF) and Loop Restoration (Wiener / Self-Guided) ([AV1 Spec](https://aomediacodec.github.io/av1-spec/)) | `-y auto` ([`perceptual.go:193-204`](../../perceptual.go#L193-L204)): **4:4:4** for PNG sources ([`avifpng.c:365-374`](https://github.com/AOMediaCodec/libavif/blob/main/apps/shared/avifpng.c#L365-L374), [`avifutil.h:141`](https://github.com/AOMediaCodec/libavif/blob/main/apps/shared/avifutil.h#L141)); **inherits JPEG subsampling** (typically 4:2:0) for JPEG sources ([`avifjpeg.c:146-168`](https://github.com/AOMediaCodec/libavif/blob/main/apps/shared/avifjpeg.c#L146-L168)) | Waxiness and detail smoothing rather than block grids ([Archibald, 2020](https://jakearchibald.com/2020/avif-has-landed/)) |

Two verified codec facts directly affect Q1:

1. **AVIF and WebP already eliminate much of the 1x artefact floor that made 2x JPEG attractive.** In Archibald's September 2020 codec comparison ([AVIF has landed](https://jakearchibald.com/2020/avif-has-landed/)), his F1 photo at 2x density hit acceptable visual quality at 74.4KB (JPEG, or 65.5KB with custom MozJPEG tables by Kornel Lesiński), 43KB (WebP) and 18.2KB (AVIF). At roughly equal ~20KB budgets, JPEG showed severe banding and WebP showed visible blocks while AVIF remained clean by trading fine texture for smoothing. Because AVIF and WebP already avoid hard 8x8 DCT grid artefacts at 1x – and AVIF supports 4:4:4 directly without needing 2x luma dimensions to recover 1x chroma – the classic 2x-beats-1x-on-bytes mechanism is weaker for WebP and weakest for AVIF.
2. **Aggressive compression of an intended 2x image still saves substantial bytes on modern codecs.** In Archibald's 2021 single-asset 1598px (2x) red panda example, dropping quality for 2x viewing produced 99.2KB JPEG, 57.5KB WebP and 37.5KB AVIF; on his mobile 800px WebP, dropping quality from 80 to 44 cut bytes from 45.2KB to 21.2KB ([Archibald, 2021](https://jakearchibald.com/2021/serving-sharp-images-to-high-density-screens/)).

**What remains unverified (requires local benchmark):** no primary-source study measures matched-display-quality rate–distortion curves comparing 1x vs 2x encoding across `picrunch`'s exact encoder versions and flags (`cjpeg -progressive`, `cwebp -m 4/-m 6`, `avifenc -a end-usage=q -a tune=ssim`). In particular, because `picrunch` invokes `avifenc` without `-y`, Photographic PNGs default to 4:4:4 while JPEGs inherit 4:2:0; testing whether 2x low-`q` ever beats 1x higher-`q` at matched perceptual quality on MozJPEG, WebP and AVIF needs a controlled local experiment.

---

## Q2: Browser memory and decode trade-offs

Wire bytes govern network transfer; **pixel dimensions** govern decoded memory and rasterisation work. Primary browser source code shows an important asymmetry across formats and engines that makes blind 2x oversizing riskier for WebP and AVIF than it was for 2012 JPEG.

### Decoded bitmap memory formula

- **Uncompressed RGBA buffer:** `width × height × 4` bytes. Doubling width and height multiplies pixel count and RGBA memory by **4x**. For example, a 1600x1000 image occupies **6.4MB** in RGBA versus **1.6MB** at 800x500, regardless of whether the compressed file is 30KB or 300KB.
- **Planar YUV GPU decode (Chromium optimisation):** Blink's `JPEGImageDecoder` ([`jpeg_image_decoder.cc`, lines 892–904](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/platform/image-decoders/jpeg/jpeg_image_decoder.cc)), `WEBPImageDecoder` ([`webp_image_decoder.cc`, line 424](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/platform/image-decoders/webp/webp_image_decoder.cc)) and `AVIFImageDecoder` ([`avif_image_decoder.cc`, lines 947–956](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/platform/image-decoders/avif/avif_image_decoder.cc)) can decode opaque, single-frame, non-colour-transformed images directly to planar YUV when `allow_decode_to_yuv_` holds. For 4:2:0 subsampling, planar YUV uses **1.5 bytes/pixel** (Y + U/4 + V/4) rather than 4 bytes/pixel – a 62.5% reduction compared with RGBA, though a 2x image still consumes **4x** the YUV memory of a 1x image. Images with alpha, colour-profile transforms or 4:4:4 chroma fall back to larger allocations (3 bytes/pixel for 4:4:4 YUV or 4 bytes/pixel for RGBA).

### Decode-time downscaling asymmetry across codecs

Browser engines cannot always avoid decoding all 4x pixels when an oversized image is displayed small:

- **JPEG has native DCT-domain downscaling.** Blink's `JPEGImageDecoder` sets `libjpeg-turbo`'s `scale_denom = 8` and computes `scale_num ∈ [1..8]` (`1/8` to `8/8` scale) when `original_bytes = width × height × 4` exceeds `max_decoded_bytes_` or `desired_size_` ([`jpeg_image_decoder.cc`, lines 94, 433–471 and 937–970](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/platform/image-decoders/jpeg/jpeg_image_decoder.cc)). Notice two documented limits in that source: Chromium disables `libjpeg-turbo` downscaling on images whose dimensions are not whole multiples of the MCU size unless memory limits force it (`crbug.com/890745`), and YUV decoding is disabled whenever `scale_num != scale_denom` (line 899). WebKit on Apple platforms similarly passes `kCGImageSourceSubsampleFactor` (`[1, 2, 4, 8]`) and `kCGImageSourceThumbnailMaxPixelSize` to Core Graphics ([`ImageDecoderCG.cpp`, lines 110–126 and 672–695](https://github.com/WebKit/WebKit/blob/main/Source/WebCore/platform/graphics/cg/ImageDecoderCG.cpp)).
- **WebP and AVIF decode full frame dimensions first.** Neither Blink's `WEBPImageDecoder` nor `AVIFImageDecoder` implements fractional DCT decode downscaling; both decode the full encoded frame into pixels (or YUV planes) before `GpuImageDecodeCache` or `SoftwareImageDecodeCache` scales it down for rasterisation ([`cc/tiles/gpu_image_decode_cache.cc`, lines 295–336](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/cc/tiles/gpu_image_decode_cache.cc); [`cc/tiles/software_image_decode_cache_utils.cc`, lines 29–39](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/cc/tiles/software_image_decode_cache_utils.cc)). Chromium's software cache only switches to subrect caching above 64MB and 4096px (`kMemoryThresholdToSubrect`, `kMinDimensionToSubrect`).
- **AVIF adds higher CPU decode cost and lacks progressive rendering.** Because AVIF comes from AV1 video keyframes, browsers render it all-or-nothing rather than progressively like JPEG or top-to-bottom like WebP ([Archibald, 2020](https://jakearchibald.com/2020/avif-has-landed/)). Decoding 4x as many AV1 pixels on a low-end mobile CPU delays paint directly on the Largest Contentful Paint (LCP) critical path.

### Practical break-even point

No universal byte-for-byte break-even exists because the cost depends on both DPR and image count per page:

- **When the target device actually has DPR >= 2** (over 99.9% of mobile traffic in the 2021 gov.uk dataset): serving a 2x image is **not** "oversized" for the display; it matches physical screen pixels. Aggressive compression here has zero extra memory cost compared with a normal-quality 2x image and saves ~40–55% wire bytes.
- **When a 2x asset is forced onto a 1x display or a much smaller mobile viewport** (eg shipping a 1600px desktop-2x asset to a 360px phone): decoded memory stays 4x higher per image. For a single hero image on a modern device, an extra ~4–6MB decoded buffer is usually tolerable, whereas a gallery or feed of 20–50 images multiplies that overhead into tens or hundreds of megabytes, risking mobile tab eviction, scroll jank and slower LCP ([web.dev responsive images](https://web.dev/articles/serve-responsive-images)).

---

## Q3: Perceptual measurement at display size (SSIMULACRA2 and DSSIM)

Both perceptual metrics supported by `picrunch` are **full-reference, same-dimension** tools calibrated for 1:1 viewing. Using them naively across resolutions introduces methodological traps.

### Hard dimension constraint

- **`ssimulacra2`** exits with `"Image size mismatch"` if the reference and distorted images differ in width or height, and enforces a minimum size of 8x8 pixels ([`cloudinary/ssimulacra2/src/ssimulacra2_main.cc`, lines 90–101](https://github.com/cloudinary/ssimulacra2/blob/main/src/ssimulacra2_main.cc#L90-L101)).
- **`dssim`** returns an error (`"Image ... has a different size (...)"`) whenever `original.width() != modified.width() || original.height() != modified.height()` ([`kornelski/dssim/src/main.rs`, lines 33 and 109–112](https://github.com/kornelski/dssim/blob/main/src/main.rs#L109-L112)).

Neither tool can score a 2x candidate directly against a 1x reference without resampling one image to match the other.

### Multi-scale internals and what 1:1 calibration means

- **SSIMULACRA2** converts images to XYB colour space and computes three error maps (SSIM, ringing/blockiness and smoothing/blur) across **six scales from 1:1 to 1:32**, downsampling each pyramid step by 2x2 box averaging in **linear RGB** ([`ssimulacra2/README.md`](https://github.com/cloudinary/ssimulacra2/blob/main/README.md); [`src/ssimulacra2.cc`, lines 42–57 and 449–460](https://github.com/cloudinary/ssimulacra2/blob/main/src/ssimulacra2.cc#L42-L57)). Its 108 Nelder-Mead-tuned weights span all six scales (weight sums by scale in `src/ssimulacra2.cc:263-370`: `1:1 = 14.39`, `1:2 = 14.80`, `1:4 = 277.05`, `1:8 = 280.73`, `1:16 = 0.004`, `1:32 = 301.35`). Every score anchor in its README (`70` high, `80` very high, `85` excellent, `90` visually lossless) is explicitly calibrated to **"at 1:1 from a normal viewing distance"** ([`ssimulacra2/README.md`](https://github.com/cloudinary/ssimulacra2/blob/main/README.md)).
- **DSSIM** compares images across **five scales** in L\*a\*b\* using IW-SSIM-inspired weights `[0.028, 0.197, 0.322, 0.298, 0.155]` (`1:1` through `1:16`), downscaling in **linear-light RGB** so gamma distortion does not mask chroma subsampling errors ([`dssim/README.md`](https://github.com/kornelski/dssim/blob/main/README.md); [`dssim-core/src/dssim.rs`, line 85](https://github.com/kornelski/dssim/blob/main/dssim-core/src/dssim.rs#L85)).

### Why downsampling a 2x candidate to 1x before scoring is confounded

Evaluating a 2x candidate by downsampling it to 1x and comparing it against a 1x reference has **two distinct failure modes**:

1. **Wrong physical model for 2x displays.** Downsampling a 2x candidate to 1x throws away the very sub-CSS-pixel sharpness that justifies serving 2x pixels on a Retina screen. A 1x reference cannot reward a 2x candidate for preserving finer edges than 1x can represent. Conversely, a 1x comparison assumes a 2:1 box/filter blend that never happens on a DPR-2 display.
2. **Resampling-kernel mismatch even for 1x displays.** In `picrunch`, `-max-width` calls `vipsthumbnail` without `--linear` ([`pipeline.go:190-196`](../../pipeline.go#L190-L196)), which defaults to **non-linear sRGB Lanczos3** (`linear_processing = FALSE` in [`vipsthumbnail.c:141`](https://github.com/libvips/libvips/blob/master/tools/vipsthumbnail.c#L141); `VIPS_KERNEL_LANCZOS3` in [`resize.c:398`](https://github.com/libvips/libvips/blob/master/libvips/resample/resize.c#L398)) and uses `libjpeg` Y-channel shrink-on-load at 4x+ reductions ([`thumbnail.c:552-571`](https://github.com/libvips/libvips/blob/master/libvips/resample/thumbnail.c#L552-L571)). By contrast, Chromium's Skia pipeline maps `FilterQuality` to bilinear, mipmapped bilinear, Catmull-Rom or Mitchell resampling depending on draw context ([`cc/paint/paint_flags.cc`, lines 181–208](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/cc/paint/paint_flags.cc)), and both `ssimulacra2` and `dssim` require **linear-light** downscaling internally so high-frequency chroma/luma errors do not average out incorrectly in gamma space. Downsampling both the reference and the 2x candidate with the same linear-light filter (eg `vipsthumbnail --linear` or a box filter) makes a **1x-display proxy** internally consistent, while **2x-display fidelity** is better approximated by scoring at native 2x against a 2x reference with a lower, empirically calibrated target score (eg SSIMULACRA2 ~60–72 instead of 82) – or by skipping the `1:1` pyramid level in an offline test harness to simulate viewing at half angular pixel size.

---

## Q4: `picrunch` automation design and trade-offs

### Constraints in the current `picrunch` codebase

Inspecting `picrunch`'s current pipeline surfaces five structural constraints that any compressive or high-DPR mode would touch:

1. **Hard quality floors in [`perceptual.go`](../../perceptual.go#L107-L191):**
   - `mozjpegSpec()`: `lo = 55`, `hi = 92`, `steps = 4`, `presetQ = 80` (lines 107–113).
   - `photoWebpSpec()`: `lo = 55`, `hi = 92`, `steps = 4`, `presetQ = 80` (lines 132–143).
   - `photoAvifSpec()`: `lo = 12`, `hi = 42` mapped to `cq-level = 54 - q`, so `cq-level ∈ [12, 42]`, `presetQ = 30` (`cq = 24`) (lines 162–173).
   - Because `binarySearchQuality` (`perceptual.go:241-273`) never probes below `lo`, a user cannot reach Jake Archibald's 2x WebP `q=44` or aggressive JPEG `q=30–50` / AVIF `cq=44–54` even by passing `-target 60`.
2. **Single-width pre-resize in [`pipeline.go`](../../pipeline.go#L190-L196):** `-max-width` invokes `vipsthumbnail` once before encoding and replaces `workSrc`. `perceptualSession.ref()` ([`perceptual.go:47-53`](../../perceptual.go#L47-L53)) decodes `workSrc` to `ref.png`, so all perceptual comparisons are locked to `workSrc`'s dimensions.
3. **Commit rule compares against original source bytes ([`pipeline.go:634-685`](../../pipeline.go#L634-L685)):** `commitOrKeep` and `commitNew` commit only when `candSize < task.bytesIn` (the unresized input file size), and `commitAVIF` drops AVIF unless `aSize < webpSize`. If `picrunch` ever raced a 1x lane against a 2x lane, comparing bytes alone would almost always pick 1x (smaller file), ignoring sharpness on 2x displays – whereas comparing downsampled-to-1x perceptual score ignores 2x display rendering and 4x decoded memory.
4. **No dimension or DPR fields in the Manifest ([`main.go:36-44`](../../main.go#L36-L44)):** `OutputItem` emits `target`, `format`, `pipeline`, `bytes_out`, `saved_pct`, `metric` and `status`. It does not emit `width`, `height`, `dpr` or `decoded_bytes`, which downstream HTML/template generators would need to build `<picture>` / `srcset` / `width` / `height` markup safely.
5. **No responsive variant fan-out:** `formatSpecs` ([`pipeline.go:39-109`](../../pipeline.go#L39-L109)) and `collisionErrors` ([`pipeline.go:130-159`](../../pipeline.go#L130-L159)) map each input stem to at most one output per format (`stem.jpg`, `stem.webp`, `stem.avif`). Emitting both `stem-1x.*` and `stem-2x.*` would expand target planning, collision preflight and Manifest semantics.

### What automation design makes sense (and what does not)

- **Do not automate blind 1x-vs-2x Lane racing.** Racing a 2x low-q lane against a 1x lane to emit one file creates a false objective: `picrunch` does not know whether the image will appear once as a hero on a 2x phone or 40 times in a 1x desktop grid, nor whether the site's `srcset` will serve that file at 1:1 CSS pixels. Automatically shipping a 2x image where the user asked for a 1x `-max-width` would silently quadruple decoded RAM and break layout expectations (`naturalWidth`).
- **Two viable, opt-in building blocks if the prototype justifies them:**
  1. **Widen perceptual search bounds (low-risk prerequisite, shared with `#26`):** allow `-perceptual` (when `-target` is explicitly lowered below default, or via a density/budget mode) to search lower quality ranges (eg JPEG/WebP `q ∈ [25, 92]` with 5–6 steps, AVIF `cq ∈ [12, 56]`), keeping the default `-target 82` / `0.005` untouched so existing 1x runs do not change behaviour.
  2. **Explicit DPR-aware targeting (only if prototype benchmarks confirm clear wins):** an opt-in flag such as `-dpr 2` (or `-display-width <px>` combined with `-dpr 2`, capping width at `display_width × dpr` without upscaling) that selects a calibrated lower perceptual target for high-DPR output and records `width`, `height`, `dpr` and `decoded_bytes` (`width × height × 4` RGBA worst case) in the Manifest so callers can generate `<picture>` / `<source media="(-webkit-min-device-pixel-ratio: 1.5)">` markup without guessing dimensions.

### Interaction with Issue #26 (byte budget)

GitHub Issue `#26` ("Compress to target file size (byte budget)") asks for a ceiling flag (such as `-max-bytes 150KB`) that binary-searches encoder quality to maximise quality under a byte limit. The two proposals intersect cleanly:

- **Shared search infrastructure:** both `#26` and high-DPR aggressive compression need wider encoder search bounds (`q` below 55, `cq` above 42) and a parameterised search loop in `perceptual.go` (binary-searching quality for either a metric floor or a byte ceiling).
- **Important guardrail if combined:** hitting a tight byte budget (eg 100KB) on a 2x image is much easier than hitting it on a 2x image constrained to 1x-calibrated `SSIMULACRA2 >= 82`. If `#26` adds a perceptual quality floor ("warn or refuse if budget requires dropping below `-target`"), a high-DPR asset needs a lower floor (calibrated for 2x density) than a 1x asset; otherwise `#26` will falsely reject acceptable 2x encodes.
- **Sequencing:** land `#26`'s byte-budget search and widened quality bounds independently of any 2x automation. `#26` solves a well-defined user need without requiring multi-resolution fan-out or cross-scale perceptual assumptions.

---

## Recommended next steps

Do not open an implementation spec for compressive-image automation yet. Run a small, throwaway `/prototype` benchmark script (no changes to `picrunch` production code) to answer the two open empirical questions on `picrunch`'s real encoders:

### Prototype experiment design

1. **Corpus (8–12 real images):** mix high-frequency foliage/fur photos, human portraits/skin tones, smooth sky/road gradients (banding stress test), UI/product photos with sharp coloured edges (4:2:0 chroma stress test) and Photographic PNGs, all at least 2400px wide so 1x (`800w`) and 2x (`1600w`) crops never upscale.
2. **Controlled downsampling:** generate a 2x master (`1600w`) and a 1x master (`800w`) from each source using `vipsthumbnail --linear` so linear-light reference scaling is held constant.
3. **Encoder sweeps using `picrunch`'s exact CLI flags** (`cjpeg -progressive`, `cwebp -m 6`, `avifenc -s 4 -a end-usage=q -a tune=ssim`, testing AVIF both at `-y auto` and explicit `-y 420` / `-y 444`):
   - **1x sweep:** JPEG/WebP `q ∈ {60, 70, 75, 80, 85}`, AVIF `cq ∈ {18, 24, 30, 36}`.
   - **2x sweep:** JPEG/WebP `q ∈ {25, 35, 45, 55, 65, 75, 80}`, AVIF `cq ∈ {24, 32, 40, 48, 54}`.
4. **Measurements per output:**
   - Wire bytes (`bytes_out`) and worst-case decoded RGBA bytes (`W × H × 4`).
   - Native-scale `ssimulacra2` and `dssim` (2x candidate vs 2x master; 1x candidate vs 1x master).
   - Downsampled-to-1x `ssimulacra2` and `dssim` (2x candidate downsampled to 1x with both linear-light box/Lanczos and sRGB bilinear to quantify kernel sensitivity, vs 1x master).
   - Blind side-by-side human visual check in an HTML comparison page viewed on both a 1x monitor and a 2x/3x Retina display at 800 CSS px (and 400 CSS px on mobile).
5. **Decision gate:**
   - **Go to spec (narrow DPR-aware `-target` / widened bounds):** if the 2x sweep shows >= 35% byte savings vs 2x default quality across WebP and AVIF at visually indistinguishable 2x-display quality, and a consistent native-2x `ssimulacra2`/`dssim` score band predicts human pass/fail across the corpus.
   - **Go to spec (classic 2x-beats-1x lane):** only if 2x low-q beats 1x moderate-q on **both** wire bytes and 1x-display visual quality across WebP/AVIF (unlikely given primary-source evidence, so require strong empirical proof).
   - **No-go (close `#27`):** if WebP/AVIF gains at 2x are already captured simply by letting users pass `-max-width <2x>` with a wider `-perceptual -target` range (or `#26`'s byte budget), document that workflow in `SKILL.md` and `README.md` instead of adding a compressive-image mode.

---

## Primary sources cited

- **Daan Jobsis / Scott Jehl (Filament Group, 7 November 2012; updated April 2020):** [Compressive Images](https://www.filamentgroup.com/lab/compressive-images.html).
- **Jake Archibald (11 June 2021):** [Halve the size of images by optimising for high density displays](https://jakearchibald.com/2021/serving-sharp-images-to-high-density-screens/).
- **Jake Archibald (8 September 2020):** [AVIF has landed](https://jakearchibald.com/2020/avif-has-landed/).
- **Google Developers:** [WebP Compression Techniques](https://developers.google.com/speed/webp/docs/compression) and [Serve responsive images (web.dev)](https://web.dev/articles/serve-responsive-images).
- **Alliance for Open Media:** [AV1 Bitstream & Decoding Process Specification](https://aomediacodec.github.io/av1-spec/) and [AV1 Image File Format (AVIF)](https://aomediacodec.github.io/av1-avif/).
- **MozJPEG source:** [`mozilla/mozjpeg/jcparam.c`](https://github.com/mozilla/mozjpeg/blob/master/jcparam.c#L499-L623) (trellis quantisation, progressive scans, 4:2:0 default).
- **`libavif` source:** [`apps/avifenc.c`](https://github.com/AOMediaCodec/libavif/blob/main/apps/avifenc.c#L233), [`apps/shared/avifutil.h`](https://github.com/AOMediaCodec/libavif/blob/main/apps/shared/avifutil.h#L141), [`apps/shared/avifpng.c`](https://github.com/AOMediaCodec/libavif/blob/main/apps/shared/avifpng.c#L365-L374), [`apps/shared/avifjpeg.c`](https://github.com/AOMediaCodec/libavif/blob/main/apps/shared/avifjpeg.c#L146-L168).
- **Chromium source:** [`third_party/blink/renderer/platform/image-decoders/jpeg/jpeg_image_decoder.cc`](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/platform/image-decoders/jpeg/jpeg_image_decoder.cc), [`webp_image_decoder.cc`](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/platform/image-decoders/webp/webp_image_decoder.cc), [`avif_image_decoder.cc`](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/third_party/blink/renderer/platform/image-decoders/avif/avif_image_decoder.cc), [`cc/tiles/gpu_image_decode_cache.cc`](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/cc/tiles/gpu_image_decode_cache.cc), [`cc/tiles/software_image_decode_cache_utils.cc`](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/cc/tiles/software_image_decode_cache_utils.cc), [`cc/paint/paint_flags.cc`](https://chromium.googlesource.com/chromium/src/+/refs/heads/main/cc/paint/paint_flags.cc).
- **WebKit source:** [`Source/WebCore/platform/graphics/cg/ImageDecoderCG.cpp`](https://github.com/WebKit/WebKit/blob/main/Source/WebCore/platform/graphics/cg/ImageDecoderCG.cpp#L110-L126).
- **`libvips` source:** [`tools/vipsthumbnail.c`](https://github.com/libvips/libvips/blob/master/tools/vipsthumbnail.c#L141), [`libvips/resample/resize.c`](https://github.com/libvips/libvips/blob/master/libvips/resample/resize.c#L398), [`libvips/resample/thumbnail.c`](https://github.com/libvips/libvips/blob/master/libvips/resample/thumbnail.c#L552-L571).
- **SSIMULACRA2 source & docs:** [`cloudinary/ssimulacra2/README.md`](https://github.com/cloudinary/ssimulacra2/blob/main/README.md), [`src/ssimulacra2_main.cc`](https://github.com/cloudinary/ssimulacra2/blob/main/src/ssimulacra2_main.cc#L90-L101), [`src/ssimulacra2.cc`](https://github.com/cloudinary/ssimulacra2/blob/main/src/ssimulacra2.cc#L42-L57).
- **DSSIM source & docs:** [`kornelski/dssim/README.md`](https://github.com/kornelski/dssim/blob/main/README.md), [`src/main.rs`](https://github.com/kornelski/dssim/blob/main/src/main.rs#L109-L112), [`dssim-core/src/dssim.rs`](https://github.com/kornelski/dssim/blob/main/dssim-core/src/dssim.rs#L85).
- **Local `picrunch` source:** [`main.go`](../../main.go#L36-L44), [`perceptual.go`](../../perceptual.go#L47-L53) & [`perceptual.go`](../../perceptual.go#L107-L273), [`pipeline.go`](../../pipeline.go#L39-L159), [`pipeline.go`](../../pipeline.go#L190-L196) & [`pipeline.go`](../../pipeline.go#L634-L685), [`registry.go`](../../registry.go#L315-L317), [`GLOSSARY.md`](../../GLOSSARY.md).
