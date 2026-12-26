# Assets

## Re-compressing `picrunch-banner`

Target: ~150 KB AVIF at `2000×1125` with crisp small text and logos.

### Via `picrunch` (recommended)

```sh
picrunch -perceptual -max -target 64 -out /tmp/banner-out picrunch-banner.jpg
```

Reference points from the `603,542 B` `2000×1125` source JPEG (`avifenc` via `-perceptual -max`, speed `4`):

| `-target` | Selected pipeline | Bytes | SSIMULACRA2 | Notes |
|---:|---|---:|---:|---|
| `60` | `avifenc-cq41-s4` | 119,488 | 60.54 | Slight softening on fine grids / red text |
| **`64`** | **`avifenc-cq37-s4`** | **147,448** | **66.51** | **Sweet spot (~150 KB, sharp logos & micro-text)** |
| `68` | `avifenc-cq35-s4` | 163,980 | 69.12 | Marginally crisper saturated reds |

### Direct `avifenc` equivalent (skips perceptual search)

```sh
avifenc -s 4 --min 0 --max 63 -a end-usage=q -a cq-level=37 -a tune=ssim \
  picrunch-banner.jpg assets/picrunch-banner.avif
```

### Archival lossless source (`.jxl`)

```sh
picrunch -lossless -out /tmp/banner-out picrunch-banner.jpg
```
