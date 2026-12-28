<p align="center">
  <a href="https://raw.githubusercontent.com/charlesroper/picrunch/main/assets/picrunch-banner.avif">
    <img src="assets/picrunch-banner.avif" alt="picrunch">
  </a>
</p>

<p align="center">
  A smashing cross-platform image optimiser for humans and coding agents
</p>

<p align="center">
  <a href="#quick-start">Quick start</a> &middot;
  <a href="#use-with-a-coding-agent">Coding agents</a> &middot;
  <a href="#install">Install</a> &middot;
  <a href="#common-tasks-and-modes">Common tasks</a> &middot;
  <a href="#encoders">Encoders</a> &middot;
  <a href="#licence">Licence</a>
</p>

<div align="center">

[![CI status](https://img.shields.io/github/actions/workflow/status/charlesroper/picrunch/ci.yml?branch=main)](https://github.com/charlesroper/picrunch/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/charlesroper/picrunch)](https://github.com/charlesroper/picrunch/releases/latest)
[![MIT licensed](https://img.shields.io/github/license/charlesroper/picrunch)](LICENSE)

</div>

---

Shrink PNG, JPEG, GIF, ICO and SVG images locally and create smaller modern web formats (WebP and AVIF). Use `picrunch` from the command line or add it as a skill to your coding agent. Your originals stay untouched unless you ask for in-place changes (`-in-place`), and `picrunch` writes a file only when it is strictly smaller than the source.

## What it produces

| Input | Optimised output (same format) | Modern Variants (default Mode) | Lossless Mode (`-lossless`) |
| --- | --- | --- | --- |
| PNG | Colour-reduced and compressed `.png` (lossless only for photographic PNGs) | `.webp`, plus `.avif` for photographic PNGs | Lossless `.png`, lossless `.webp` and lossless `.jxl` |
| JPEG | Smaller `.jpg` (lossless fallback if MozJPEG is not installed) | `.webp` and `.avif` | Lossless `.jpg` and lossless `.jxl` |
| GIF | Optimised `.gif` | Animated `.webp` (optional `.mp4` / `.webm` via `-gif-video`) | Lossless `.gif` |
| ICO | Repacked `.ico` with each embedded image optimised | None | Repacked `.ico` |
| SVG | Optimised `.svg` (requires `svgo`) | None | Optimised `.svg` |

An **Optimised output** keeps the original format. A **Variant** is a newer format such as WebP, AVIF or JPEG XL. JPEG XL stores images without loss in `.jxl` files. An AVIF Variant is skipped unless it beats the WebP Variant from the same source. When no smaller same-format result exists, default Mode copies the source unchanged to the output directory so the directory stays complete.

## Quick start

### On the command line

1. Install `picrunch` on Linux or macOS:

   ```sh
   curl -fsSL https://raw.githubusercontent.com/charlesroper/picrunch/main/install.sh | sh
   ```

   If you use Windows PowerShell, run this command instead:

   ```powershell
   irm https://raw.githubusercontent.com/charlesroper/picrunch/main/install.ps1 | iex
   ```

2. Download the available encoder tools without administrator rights:

   ```sh
   picrunch install
   ```

3. Optimise a directory of images:

   ```sh
   picrunch photos/
   ```

By default, `picrunch` writes results to `./optimised` and preserves subdirectories:

```text
photos/hero.jpg (412 KB)  ->  optimised/hero.jpg  (298 KB)
                              optimised/hero.webp (184 KB)
                              optimised/hero.avif (141 KB)
```

Each run prints a JSON **Manifest** (a summary of every input, output and byte saving) to stdout and progress notes to stderr.

### Use with a coding agent

Add the `picrunch` skill so your coding agent can shrink images, check which image encoders are installed and report file-size savings without opening your images.

1. Add the skill to your coding agent (requires Node.js 22.20 or later):

   ```sh
   npx skills add charlesroper/picrunch
   ```

2. Ask your agent in plain English to optimise your images (for example, `"Optimise the images in assets/ and create WebP and AVIF variants"`). For more prompt examples – including file-size ceilings, resizing, lossless runs and tool checks – read [Using picrunch with a coding agent](docs/using-with-an-agent.md).

On first run, the agent reuses `picrunch` if it is already installed on your computer. Otherwise, it asks your permission before downloading and verifying the official release for your system. Downloaded encoders are stored outside the skill folder, so updating the skill keeps them.

<details>
<summary>Skill install options (OpenCode, global vs project installs and Node.js)</summary>

- For a non-interactive global install into OpenCode, run:

  ```sh
  npx skills add charlesroper/picrunch --skill picrunch -g -a opencode -y
  ```

- Project installs land in the agent's project skill folder; `-g` installs land in your user skill folder.
- `picrunch` itself does not need Node.js except when `svgo` is used to optimise SVG files.

</details>

## Install

Ready-to-run binaries (with no runtime dependencies) are published on [GitHub Releases](https://github.com/charlesroper/picrunch/releases/latest) for five platforms: `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64` and `windows/amd64`. Only the Go source build requires a Go toolchain.

### Linux and macOS (shell installer)

```sh
curl -fsSL https://raw.githubusercontent.com/charlesroper/picrunch/main/install.sh | sh
```

The script downloads the archive for your platform into `~/.local/bin` without `sudo` and verifies its SHA-256 digest against `checksums.txt`. If `~/.local/bin` is not on `PATH`, the script prints a one-line hint and leaves shell profiles untouched.

### Windows (PowerShell installer)

```powershell
irm https://raw.githubusercontent.com/charlesroper/picrunch/main/install.ps1 | iex
```

The script downloads the `windows/amd64` zip archive into `%LOCALAPPDATA%\Programs\picrunch` without administrator rights and verifies its SHA-256 digest against `checksums.txt`. If the directory is not on `PATH`, the script prints a hint.

<details>
<summary>Installer environment variables</summary>

Both shell installers accept the same environment variables:

- `PICRUNCH_VERSION`: pin a specific tag (eg `v0.5.0`); defaults to `latest`.
- `PICRUNCH_INSTALL_DIR`: override the target directory.
- `PICRUNCH_DOWNLOAD_BASE`: override the releases base URL for mirrors or offline tests.

</details>

<details>
<summary>Manual download from GitHub Releases</summary>

1. Download the archive for your platform and `checksums.txt` from [GitHub Releases](https://github.com/charlesroper/picrunch/releases/latest).
2. Verify the SHA-256 digest before you extract the archive:
   - Linux: `grep "<archive>$" checksums.txt | sha256sum -c -`
   - macOS: `grep "<archive>$" checksums.txt | shasum -a 256 -c -`
   - Windows PowerShell: compare `(Get-FileHash <archive> -Algorithm SHA256).Hash` (case-insensitive) against the digest for `<archive>` in `checksums.txt`.
3. Extract `picrunch` (or `picrunch.exe`) into a directory on `PATH`.

</details>

### Build from source with Go

If you have a Go toolchain that matches `go.mod`, run:

```sh
go install github.com/charlesroper/picrunch@latest
```

## Common tasks and Modes

Pick the **Mode** that fits your goal:

| Mode | Flag | Best for |
| --- | --- | --- |
| Fast (default) | *(none)* | Everyday runs with fast defaults |
| Max | `-max` | Final assets where smaller files justify extra time |
| Budget | `-max-bytes` | Finds the highest quality JPEG, WebP, AVIF and graphic PNG files within a chosen file-size ceiling (eg `150KB`) |
| Perceptual | `-perceptual` | Automatically finds the smallest JPEG, WebP and AVIF files that meet a chosen visual quality target |
| Lossless | `-lossless` | Zero quality loss (no lossy compression; also creates lossless `.webp` Variants for PNG and lossless `.jxl` Variants for PNG and JPEG) |

- Preview planned actions without file writes:

  ```sh
  picrunch -dry-run assets/
  ```

- Compress as small as possible into a custom directory:

  ```sh
  picrunch -max -out ./dist/images assets/
  ```

- Match a visual quality score for JPEG, WebP and AVIF (default `82` on the SSIMULACRA2 quality scale):

  ```sh
  picrunch -perceptual -target 82 hero.jpg
  ```

- Fit each image within a file-size ceiling (eg `150KB` for a hero image):

  ```sh
  picrunch -max-bytes 150KB photos/
  ```

- Run strict lossless compression only:

  ```sh
  picrunch -lossless archive/
  ```

- Limit width to 1600 pixels and leave smaller images at their original size (requires `vipsthumbnail`):

  ```sh
  picrunch -max-width 1600 photos/
  ```

> [!WARNING]
> Back up originals before you pass `-in-place`. A smaller same-format result overwrites the source file.

- Write outputs beside source files and overwrite smaller originals:

  ```sh
  picrunch -in-place assets/
  ```

`-in-place` ignores `-out`. Run `picrunch -h` for every flag and subcommand; help prints to stderr and exits `0`.

<details>
<summary>More flags: file-size budgets, PNG type, GIF options, visual quality targets and parallel jobs</summary>

- `-max-bytes string`: set a **Byte budget** (maximum file-size ceiling) for each JPEG, WebP, AVIF and graphic PNG output. Accepts whole numbers with optional units: raw bytes (`150000`, `150000B`), decimal (`K`/`KB`, `M`/`MB`) or binary (`KiB`, `MiB`). Photographic PNGs keep a lossless `.png` while their WebP and AVIF Variants fit the budget; GIF, SVG and ICO stay unchanged. Cannot combine with `-lossless`, but combines with `-max`, `-max-width` and `-perceptual`. `-max-bytes` never resizes dimensions; pass `-max-width` to resize first. With `-perceptual`, the budget wins and the chosen output is scored once against `-target`. Runs record `max_bytes` in the Manifest. If a ceiling or `-target` cannot be met, `picrunch` writes the smallest valid output, prints a stderr warning, sets `budget_exceeded` or `target_missed` and exits `0`.
- `-photographic`: treat PNGs as photos (lossless `.png`, lossy `.webp` and `.avif`; skips `pngquant`; ignored with `-lossless`).
- `-graphic`: treat PNGs as flat graphics such as icons or diagrams (skips photo `.webp` and `.avif` Variants; ignored with `-lossless`). Cannot combine with `-photographic`.
- `-gif-lossy int`: set GIF lossy compression via `gifsicle --lossy` (default `30`; higher is smaller with lower quality; `0` disables it). Non-zero values cannot combine with `-lossless`.
- `-gif-colors int`: limit GIF colour count (`0` keeps the original palette; otherwise `2` to `256`). Non-zero values cannot combine with `-lossless`.
- `-gif-video string`: opt-in `.mp4` (H.264) and/or `.webm` (VP9) Variants for opaque animated GIFs via system `ffmpeg` (`mp4`, `webm` or `both`). Cannot combine with `-lossless`. Video files require `<video autoplay loop muted playsinline>` instead of `<img>` in Chrome and Firefox; single-frame and transparent GIFs are skipped, and odd dimensions are cropped by 1px. Under `both`, WebM is skipped when not smaller than MP4.
- `-jobs int`: set how many images process in parallel (`0` picks automatically from CPU cores).
- `-resume`: resume an interrupted run by skipping files already recorded in the matching **Run journal** (`.picrunch-journal-<hash>.jsonl` in the run root). Normal runs print per-file progress lines on stderr, keep the journal until completion, and delete it when the final Manifest is emitted. Cannot combine with `-dry-run`.
- Visual quality tools: `-perceptual` scores images with `ssimulacra2` (higher is better, default `82`) when installed, or `dssim` (lower is better, default `0.005`) otherwise. Under `dssim`, any `-target` of `1` or more falls back to `0.005`; pass a value below `1` for a custom limit. Runs that record a score set `metric_tool` in the Manifest.

</details>

## JSON Manifest and exit codes

Image runs print one JSON **Manifest** to stdout and progress notes to stderr, so scripts and coding agents can check savings without reading image pixels. Subcommands (`doctor`, `install`, `update` and `uninstall`) also print JSON on stdout except on usage errors.

```json
{
  "ok": true,
  "mode": "fast",
  "files": 1,
  "bytes_in_total": 421888,
  "bytes_out_total": 305152,
  "items": [
    {
      "source": "photos/hero.jpg",
      "bytes_in": 421888,
      "outputs": [
        {
          "target": "optimised/hero.jpg",
          "format": "jpeg",
          "pipeline": "mozjpeg-q80+ect-3",
          "bytes_out": 305152,
          "saved_pct": 27.7,
          "status": "optimised"
        }
      ]
    }
  ]
}
```

| Exit code | Meaning |
| --- | --- |
| `0` | Success (if no encoders are present, sources copy or skip and `missing_tools` lists absent core tools) |
| `1` | Usage or fatal error (exits before a Manifest prints) |
| `2` | Partial failure (some files errored, or a requested tool is `unavailable` or `system-managed`) |

For all status values and field rules, read [the Manifest reference](skills/picrunch/references/manifest.md).

## Encoders

The `picrunch` download is a single self-contained executable with no bundled encoders. It runs native image encoders when installed and falls back to portable WebAssembly (`.wasm`) versions from GitHub Releases, run inside its built-in `wazy` runtime.

Run `picrunch install` to fetch every available native binary or `.wasm` fallback for your platform without `sudo`, package managers or password prompts. Files land in `PICRUNCH_BIN_DIR` when set, else in `<user-config>/picrunch/tools` (`local_bin` in `doctor`), with records in `installed.json`.

- Check which encoders are installed, where they live and whether any core tools are absent:

  ```sh
  picrunch doctor
  ```

- Install every available tool for your platform, or specific tools:

  ```sh
  picrunch install
  picrunch install oxipng cwebp
  ```

- Update tools recorded in `installed.json` (leaves `PATH` binaries untouched):

  ```sh
  picrunch update
  ```

- Remove recorded tools from the tool directory (bare `uninstall` exits `1`):

  ```sh
  picrunch uninstall <tool>...
  picrunch uninstall -all
  ```

### Automatic and manual installs

- **Automatic (`picrunch install`):** installs 12 core tools (`pngquant`, `oxipng`, `cwebp`, `dwebp`, `gif2webp`, `avifenc`, `avifdec`, `cjpeg`, `jpegtran`, `gifsicle`, `dssim` and `icotool`). It also installs `ect` on macOS and Windows, `cjxl` and `ssimulacra2` on Linux, and `vipsthumbnail` on Windows.
- **Manual or optional:** `svgo` (for SVG), `magick` (optional ICO fallback), `ffmpeg` (optional GIF-to-video under `-gif-video`), and a few platform-specific packages without an automatic download. For those tools, `picrunch install` reports `unavailable` and prints the command for you to run.

<details>
<summary>All 19 encoder tools (roles and install commands)</summary>

| Tool | Role | Install |
| --- | --- | --- |
| `pngquant` | Reduces PNG colours for graphics and detects photographic PNGs | Automatic (native or WASM) |
| `oxipng` | Lossless PNG optimiser | Automatic (native) |
| `ect` | Extra lossless compression pass for PNG and JPEG | Automatic on macOS and Windows; source build on Linux\* |
| `cwebp` | WebP encoder | Automatic (native) |
| `dwebp` | Decodes WebP images for visual quality checks | Automatic (native) |
| `gif2webp` | Animated GIF to WebP converter | Automatic (native) |
| `avifenc` | AVIF encoder | Automatic (native or WASM) |
| `avifdec` | Decodes AVIF images for visual quality checks | Automatic (native or WASM) |
| `cjpeg` | MozJPEG JPEG encoder (standard libjpeg `cjpeg` cannot re-encode JPEGs) | Automatic (WASM) |
| `jpegtran` | Lossless JPEG optimiser | Automatic (WASM) |
| `cjxl` | Lossless JPEG XL Variant for PNG and JPEG under `-lossless` | Automatic on Linux; `brew install jpeg-xl` (macOS); `scoop install libjxl` or `winget install libjxl.libjxl` (Windows) |
| `vipsthumbnail` | Optional resizing (`-max-width`) and fast JPEG decoding | Automatic on Windows; `sudo apt install libvips-tools` (Linux); `brew install vips` (macOS) |
| `gifsicle` | GIF optimiser | Automatic (WASM) |
| `svgo` | SVG optimiser | `npm install -g svgo` (Linux and Windows); `brew install svgo` (macOS) |
| `ssimulacra2` | Preferred visual quality scorer (for `-perceptual`) | Automatic on Linux; source build on macOS\*; `scoop install libjxl` or `winget install libjxl.libjxl` (Windows) |
| `dssim` | Fallback visual quality scorer (for `-perceptual`; AGPLv3) | Automatic (native or WASM) |
| `icotool` | Extracts BMP images embedded inside `.ico` files | Automatic (WASM) |
| `magick` | Optional fallback when `icotool` cannot extract an ICO image | `sudo apt install imagemagick` (Linux); `brew install imagemagick` (macOS); `scoop install imagemagick` or `winget install ImageMagick.ImageMagick.Q16` (Windows) |
| `ffmpeg` | Optional animated GIF to MP4 / WebM converter under `-gif-video` | `sudo apt install ffmpeg` (Linux); `brew install ffmpeg` (macOS); `scoop install ffmpeg` or `winget install Gyan.FFmpeg` (Windows) |

\* Source builds:

- `ect` (Linux): `git clone --recursive https://github.com/fhanau/Efficient-Compression-Tool.git && mkdir build && cd build && cmake ../src && make` (requires `nasm`).
- `ssimulacra2` (macOS): build from source per [cloudinary/ssimulacra2](https://github.com/cloudinary/ssimulacra2/blob/main/README.md).

`sudo apt` commands apply to Debian and Ubuntu; use your distribution's package manager elsewhere. `brew`, `npm` and `scoop` require those package managers. For the exact per-architecture native and WASM matrix and `doctor` fields, read [the tools reference](skills/picrunch/references/tools.md).

</details>

<details>
<summary>Tool lookup order, MozJPEG check and fallback rules</summary>

- **Lookup order:** `PICRUNCH_BIN_DIR`, then `<user-config>/picrunch/tools`, then `bin/` beside the `picrunch` executable, then system `PATH`.
- **Native and WASM precedence:** Native binaries in those four locations beat `.wasm` modules, with one exception: an installed `cjpeg.wasm` beats a standard system `cjpeg`. Lookup checks `.wasm` modules only in the three tool directories, never on `PATH`.
- **MozJPEG check:** `doctor` tests `cjpeg` with a tiny JPEG and reports `cjpeg_suitability`. Standard libjpeg `cjpeg` cannot accept JPEG input, so `picrunch` falls back to lossless `jpegtran` and `ect`.
- **Built-in Go fallbacks:** If `vipsthumbnail` is absent, `picrunch` decodes JPEGs for quality checks in Go. PNG images inside `.ico` files also unpack and repack in Go.
- **Updates and uninstalls:** `update` refreshes tools in `installed.json` and reports `PATH`-only tools as `system-managed` (except a recorded `cjpeg.wasm` over standard system `cjpeg`). `uninstall` removes only recorded files in the tool directory and never touches `PATH` binaries.

</details>

## Developing

Built with Go (version pinned in `go.mod`). For build, test, pre-push hook, local skill and release instructions, read [CONTRIBUTING.md](CONTRIBUTING.md). Verified WebAssembly and native benchmark reports live in [docs/research/](docs/research/).

## Licence

The `picrunch` project is MIT-licensed; see [LICENSE](LICENSE). The executable bundles and links no image encoder libraries. Externally downloaded `dssim` binaries and `dssim.wasm` modules are AGPLv3-licensed and live separately in your tool directory (`PICRUNCH_BIN_DIR` or `<user-config>/picrunch/tools`).
