# Classic "Compressive Images" Automation (2x to 1x)

`picrunch` does not automate the classic 2012 "compressive images" technique – shipping oversized 2x, aggressively compressed images to 1x viewports and relying on browser downsampling to beat 1x byte sizes.

## Why this is out of scope

A primary-source review (`docs/research/2026-12-25-compressive-images.md`) examined browser image decoders, modern codecs (MozJPEG, WebP and AVIF) and perceptual metrics (`ssimulacra2` and `dssim`). The classic 2x-to-1x premise does not hold for modern web delivery:

- **Outdated display assumptions:** Filament Group's original 2012 article now carries an outdated-advice warning. Modern traffic is predominantly high-DPR (~80% overall and more than 99.9% on mobile in gov.uk data cited by Jake Archibald in 2021), where a 2x asset maps 1:1 to physical device pixels with zero browser downsampling.
- **4x decoded bitmap memory and full-frame decode cost:** Doubling width and height quadruples decoded memory (`width × height × 4` bytes RGBA, or 1.5 bytes per pixel for 4:2:0 planar YUV). Unlike JPEG's fractional DCT downscaling, Blink's `WEBPImageDecoder` and `AVIFImageDecoder` decode full frame dimensions before downscaling, and AVIF renders non-progressively on the Largest Contentful Paint (LCP) critical path.
- **Modern codecs remove the 2012 JPEG advantage:** WebP (VP8 in-loop deblocking) and AVIF (AV1 deblocking, CDEF and loop restoration, plus 4:4:4 chroma) avoid the 8x8 DCT blocking that made 2x low-quality JPEG look attractive in 2012.
- **Perceptual metrics cannot compare across scales reliably:** Both `ssimulacra2` and `dssim` require identical dimensions and are calibrated for 1:1 viewing. Downsampling a 2x candidate to 1x before scoring is confounded by resampler mismatch (`vipsthumbnail` v browser Skia filters) and discards the sub-CSS-pixel sharpness that justifies a 2x asset on high-DPR screens.
- **Unsafe blind automation:** Racing 1x and 2x **Lanes** cannot know whether an image appears once as a hero or 40 times in a mobile grid, nor whether the page's `<picture>` / `srcset` markup prevents 1x displays from showing low-quality 2x artefacts at 1:1 CSS pixels.

## When to reconsider

Delete or narrow this record only if:

- `#26` (byte budget) lands widened quality bounds in `perceptual.go` (currently clamped to `q >= 55` for MozJPEG/WebP and `cq <= 42` for AVIF), and
- The offline prototype benchmark specified in `docs/research/2026-12-25-compressive-images.md` shows consistent >= 35% byte savings and a reliable native-2x perceptual score band for opt-in, DPR-aware compression of intended 2x assets.

## Primary sources

- `docs/research/2026-12-25-compressive-images.md`

## Prior requests

- #27: "Research: oversized (2x+) aggressive compression ('compressive images') for picrunch automation"
