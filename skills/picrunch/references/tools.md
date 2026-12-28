# Tools, Catalogue and GIF sweep reference

Read this file when:

- inspecting `doctor` output (`source`, `cjpeg_suitability`),
- planning or troubleshooting `install`, `update` or `uninstall`,
- checking which Catalogue tools have native prebuilts, WASM fallbacks or manual commands on a platform, or
- tuning `.gif` size beyond the default preset.

## 19-tool Catalogue

| Tool | Used for |
| --- | --- |
| `pngquant` | PNG quantiser; exit 99 marks a Photographic PNG (a stricter 85–100 probe marks borderline PNGs, whose graphic and photographic Lanes race) |
| `oxipng` | lossless PNG optimisation |
| `ect` | lossless post-compression for PNG and JPEG |
| `cwebp` | WebP encoding |
| `dwebp` | WebP decoding for perceptual scoring |
| `avifenc` | AVIF encoding |
| `avifdec` | AVIF decoding for perceptual scoring |
| `cjpeg` | MozJPEG encoding (stock libjpeg `cjpeg` is unsuitable) |
| `jpegtran` | lossless JPEG transforms |
| `cjxl` | lossless JPEG XL Variant for PNG and JPEG under `-lossless` |
| `vipsthumbnail` | width limiting under `-max-width` and optional JPEG-to-PNG decode for perceptual scoring |
| `gifsicle` | GIF optimisation |
| `gif2webp` | GIF to WebP Variant |
| `svgo` | SVG optimisation |
| `ssimulacra2` | preferred perceptual metric |
| `dssim` | fallback perceptual metric |
| `icotool` | ICO BMP frame extraction |
| `magick` | ICO BMP frame extraction fallback when `icotool` cannot extract a frame |
| `ffmpeg` | opt-in animated GIF to MP4 / WebM Variants under `-gif-video` |

## Per-platform matrix (native, WASM and fallback)

Legend: **native** = official prebuilt downloaded by `picrunch install`; **WASM** = `<tool>.wasm` fetched from picrunch GitHub Releases and executed via `wazy`; otherwise the manual `fallback` command reported with `"status": "unavailable"`.

| Tool | `linux/amd64` | `linux/arm64` | `darwin/amd64` | `darwin/arm64` | `windows/amd64` |
| --- | --- | --- | --- | --- | --- |
| `pngquant` | native | WASM | native | native | native |
| `oxipng` | native | native | native | native | native |
| `ect` | source build\* | source build\* | native | native | native |
| `cwebp` | native | native | native | native | native |
| `dwebp` | native | native | native | native | native |
| `gif2webp` | native | native | native | native | native |
| `avifenc` | native | WASM | WASM | native | native |
| `avifdec` | native | WASM | WASM | native | native |
| `cjpeg` | WASM | WASM | WASM | WASM | WASM |
| `jpegtran` | WASM | WASM | WASM | WASM | WASM |
| `cjxl` | native | native | `brew install jpeg-xl` | `brew install jpeg-xl` | `scoop install libjxl` (or `winget install libjxl.libjxl`) |
| `vipsthumbnail` | `sudo apt install libvips-tools` | `sudo apt install libvips-tools` | `brew install vips` | `brew install vips` | native |
| `gifsicle` | WASM | WASM | WASM | WASM | WASM |
| `svgo` | `npm install -g svgo` | `npm install -g svgo` | `brew install svgo` | `brew install svgo` | `npm install -g svgo` |
| `ssimulacra2` | native | native | source build\* | source build\* | `scoop install libjxl` (or `winget install libjxl.libjxl`) |
| `dssim` | native | WASM | native | native | native |
| `icotool` | WASM | WASM | WASM | WASM | WASM |
| `magick` | `sudo apt install imagemagick` | `sudo apt install imagemagick` | `brew install imagemagick` | `brew install imagemagick` | `scoop install imagemagick` (or `winget install ImageMagick.ImageMagick.Q16`) |
| `ffmpeg` | `sudo apt install ffmpeg` | `sudo apt install ffmpeg` | `brew install ffmpeg` | `brew install ffmpeg` | `scoop install ffmpeg` (or `winget install Gyan.FFmpeg`) |

\* Source-build instructions (for the user to run, never the agent):

- `ect` (Linux): `git clone --recursive https://github.com/fhanau/Efficient-Compression-Tool.git && mkdir build && cd build && cmake ../src && make` (requires `nasm`).
- `ssimulacra2` (macOS): build from source per `https://github.com/cloudinary/ssimulacra2/blob/main/README.md`.

Fallback commands reported for WASM-backed tools when neither native nor WASM is used:

- `pngquant` (Linux): `sudo apt install pngquant`
- `avifenc` / `avifdec`: Linux `sudo apt install libavif-bin`, macOS `brew install libavif`
- `cjpeg`: Linux MozJPEG source build (`https://github.com/mozilla/mozjpeg/blob/master/BUILDING.md`; stock libjpeg is unsuitable), macOS `brew install mozjpeg`, Windows `scoop install mozjpeg`
- `jpegtran`: Linux `sudo apt install libjpeg-turbo-progs`, macOS `brew install mozjpeg`, Windows `scoop install mozjpeg`
- `gifsicle`: Linux `sudo apt install gifsicle`, macOS `brew install gifsicle`, Windows `scoop install gifsicle`
- `dssim` (Linux): cargo source build per `https://github.com/kornelski/dssim/blob/main/README.md`
- `icotool`: Linux `sudo apt install icoutils`, macOS `brew install icoutils`, Windows build `icoutils` from source (`https://www.gnu.org/software/icoutils/`)

`sudo apt` applies to Debian/Ubuntu only; other Linux distributions use the equivalent package command. `brew`, `npm` and `scoop` require those package managers.

## `doctor` fields

`<picrunch> doctor` prints JSON with `version`, `os`, `arch`, `cores`, `local_bin`, `tools` (each with `path` when found and `source`), `missing_core` (omitted when empty), and `cjpeg_suitability`.

- `source`:
  - `env-override`: resolved from `$PICRUNCH_BIN_DIR`
  - `user-tools`: resolved from `<user-config>/picrunch/tools`
  - `local-bin`: resolved from `bin/` beside the `picrunch` executable
  - `system-path`: resolved from `PATH`
  - `wasm`: `<tool>.wasm` in one of the three tool directories (never on `PATH`); native binaries win, except an installed `cjpeg.wasm` beats a stock system `cjpeg`
  - `missing`: not found
- `cjpeg_suitability`:
  - `suitable`: MozJPEG (supports JPEG input)
  - `stock`: stock libjpeg (rejects JPEG input in the probe; JPEG Lane falls back to the lossless `jpegtran`/`ect` race)
  - `missing`: no `cjpeg` or `cjpeg.wasm` found
- `missing_core`: lists absent core tools (`pngquant`, `oxipng`, `cwebp`, `avifenc`, `cjpeg`, `jpegtran`).

## `install`, `update` and `uninstall` edge cases

Ask the user before running any of these commands.

- **`install`**: installs every Catalogue tool with a native prebuilt for this platform, or its published `<tool>.wasm` fallback when no native prebuilt exists. Use `<picrunch> install <tool>...` for selected tools. Tools with neither return `"status": "unavailable"` and a `fallback` command; hand that command to the user to run themselves. Files land in `local_bin` (`$PICRUNCH_BIN_DIR` or `<user-config>/picrunch/tools`), outside the skill folder, so skill updates keep them.
- **`update`**: updates tools recorded in `installed.json` (or named tools with `<picrunch> update <tool>...`) to their latest release. Current tools are skipped. Tools resolved from system `PATH` are reported `system-managed` and never overwritten, except a recorded `cjpeg.wasm` in the tool directory over a stock system `cjpeg`, which `update` manages.
- **`uninstall`**: `<picrunch> uninstall <tool>...` removes recorded files for the named tools and deletes their records; `<picrunch> uninstall -all` removes every recorded tool. Removed tools report `uninstalled`. Only files inside the tool directory are removed; tools on `PATH` report `system-managed` and are never touched. Bare `uninstall` (no names, no `-all`) and `-all` combined with names are usage errors (exit `1`).

Re-run `doctor` after installing, updating or uninstalling tools, and after updating the skill.

## GIF sweep recipe

Prefer the animated WebP Variant (`gif2webp -mixed`) for web delivery. When a smaller `.gif` itself is required, raising `-gif-lossy` alone hits diminishing returns quickly. Pair palette reduction with lossy compression and write candidates into separate `-out` directories so the user can inspect them by eye:

```sh
<picrunch> -gif-colors 128 -gif-lossy 80 -out ./gif-128-l80 <file.gif>
<picrunch> -gif-colors 128 -gif-lossy 120 -out ./gif-128-l120 <file.gif>
<picrunch> -gif-colors 64 -gif-lossy 80 -out ./gif-64-l80 <file.gif>
<picrunch> -gif-colors 64 -gif-lossy 120 -out ./gif-64-l120 <file.gif>
```

Keep originals untouched and let the user choose the candidate to keep. Non-zero `-gif-lossy` or `-gif-colors` cannot be combined with `-lossless`.
