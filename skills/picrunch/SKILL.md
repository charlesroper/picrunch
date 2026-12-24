---
name: picrunch
description: Optimise PNG, JPEG, GIF, ICO and SVG images, producing smaller same-format outputs and WebP/AVIF variants. Use when asked to compress, shrink or reduce the size of images or web assets, create modern image formats, or check, install, update and remove the image encoders picrunch needs.
---

# picrunch

picrunch is a local image optimiser. It writes one JSON Manifest to stdout and diagnostics to stderr. Trust the Manifest and the byte sizes on disk; never read image bytes into context to check a result.

## When to use

Use this skill when the user asks to:

- optimise, compress, shrink or reduce the size of PNG, JPEG, GIF, ICO or SVG files or folders;
- create WebP or AVIF Variants of existing images;
- cap image width without upscaling;
- check which image encoders are installed, install or update them, or remove the ones picrunch installed.

Do not use it for image editing, lossy JPEG XL encoding, or JPEG XL input. picrunch only optimises existing images and writes an Optimised output or Variants.

## 1. Locate or fetch the binary

Never compile picrunch at install time; no Go toolchain is needed. No prebuilt binaries are bundled in this skill's directory.

First, check `PATH` for an existing `picrunch` binary and reuse it if found (never download a duplicate copy):

- Linux/macOS: `command -v picrunch`
- Windows PowerShell: `Get-Command picrunch -ErrorAction SilentlyContinue`

If `picrunch` is not on `PATH`, check whether a previous run already extracted it into the per-user config directory:

- Linux: `${XDG_CONFIG_HOME:-$HOME/.config}/picrunch/bin/picrunch`
- macOS: `$HOME/Library/Application Support/picrunch/bin/picrunch`
- Windows: `%APPDATA%\picrunch\bin\picrunch.exe`

If neither exists, **ask the user before downloading anything**. Do not pipe a remote script into a shell (never run `curl ... | sh` or `irm ... | iex`).

Detect the platform with `uname -s` and `uname -m` on Linux/macOS, or `$env:PROCESSOR_ARCHITECTURE` (`AMD64`) on Windows. Only these five targets are supported:

| OS | Architecture | Archive |
| --- | --- | --- |
| Linux | amd64 (x86_64) | `picrunch_<version>_linux_amd64.tar.gz` |
| Linux | arm64 (aarch64) | `picrunch_<version>_linux_arm64.tar.gz` |
| macOS | amd64 (Intel) | `picrunch_<version>_darwin_amd64.tar.gz` |
| macOS | arm64 (Apple silicon) | `picrunch_<version>_darwin_arm64.tar.gz` |
| Windows | amd64 | `picrunch_<version>_windows_amd64.zip` |

After the user confirms, download and verify only the single matching archive from GitHub Releases into a temporary directory:

1. Download the release checksum manifest:
   `https://github.com/charlesroper/picrunch/releases/latest/download/checksums.txt`
2. Find the single line matching `<os>_<arch>.tar.gz` (or `windows_amd64.zip`) to read the exact archive filename (which embeds `<version>` without a leading `v`) and its SHA-256 digest.
3. Download only that matching archive:
   `https://github.com/charlesroper/picrunch/releases/latest/download/<archive>`
4. Verify SHA-256 against `checksums.txt` before extracting anything:
   - Linux: `grep "<archive>$" checksums.txt | sha256sum -c -`
   - macOS: `grep "<archive>$" checksums.txt | shasum -a 256 -c -`
   - Windows PowerShell: compare `(Get-FileHash <archive> -Algorithm SHA256).Hash` (case-insensitive) against the digest for `<archive>` in `checksums.txt`.
   If verification fails, stop and delete the downloaded files.
5. Extract only the `picrunch` (or `picrunch.exe`) binary into the per-user config directory listed above, creating the directory if needed. On POSIX, set the executable bit with `chmod +x <picrunch>`. Delete the temporary directory afterwards.

Below, `<picrunch>` is the path to the selected binary.

## 2. Check tools and offer installs

Run `<picrunch> doctor`. It prints JSON with `version`, `os`, `arch`, `cores`, `local_bin`, `tools` (each with `path` when found and `source`), `missing_core` (omitted when empty), and `cjpeg_suitability`.

`source` is one of `env-override`, `user-tools`, `local-bin`, `system-path`, `wasm` (a `<tool>.wasm` module in a tool directory; native binaries win, except an installed `cjpeg.wasm` over a stock `cjpeg`) or `missing`. `missing_core` lists absent core tools. `cjpeg_suitability` is `suitable` (MozJPEG), `stock` (stock libjpeg; the JPEG lane falls back to the lossless `jpegtran`/`ect` race) or `missing`.

| Tool | Used for |
| --- | --- |
| `pngquant` | PNG quantiser; exit 99 marks a Photographic PNG (a stricter 85–100 probe marks borderline PNGs, whose graphic and photographic Lanes race) |
| `oxipng` | lossless PNG optimisation |
| `ect` | lossless post-compression for PNG and JPEG |
| `cwebp` | WebP encoding |
| `dwebp` | WebP decoding for perceptual scoring |
| `avifenc` | AVIF encoding |
| `avifdec` | AVIF decoding for perceptual scoring |
| `cjpeg` | MozJPEG encoding (a stock `cjpeg` is unsuitable) |
| `jpegtran` | lossless JPEG transforms |
| `cjxl` | lossless JPEG XL Variant under `-lossless` |
| `vipsthumbnail` | width limiting under `-max-width` |
| `gifsicle` | GIF optimisation |
| `gif2webp` | GIF to WebP Variant |
| `svgo` | SVG optimisation |
| `ssimulacra2` | preferred perceptual metric |
| `dssim` | fallback perceptual metric |
| `icotool` | ICO BMP frame extraction |
| `magick` | ICO BMP frame extraction alternative |

If `missing_core` is non-empty, or the task needs an optional tool that is missing, tell the user and offer to install it. Ask before downloading anything.

- `<picrunch> install` installs every catalogue tool with an official prebuilt for this platform. Tools with no official native prebuilt but a published WASM fallback (`cjpeg`, `jpegtran`, `pngquant`, `avifenc`, `avifdec`, `dssim`, `gifsicle`, `icotool`) download their `<tool>.wasm` module from picrunch's GitHub releases instead; native prebuilts are preferred where they exist.
- `<picrunch> install <tool>...` installs only the named tools.
- A tool with no downloadable source (no native prebuilt and no WASM fallback) returns `"status": "unavailable"` with a `fallback` command. Give that command to the user to run themselves; never run it for them.
- Downloads land in the per-user tool directory (`local_bin` in `doctor`), outside the skill folder, so skill updates keep them.
- `<picrunch> update` updates recorded tools to their latest release. Current tools are skipped; tools resolved from the system `PATH` are reported `system-managed` and are never overwritten, except a recorded `cjpeg.wasm` module present in the tool directory over a stock system `cjpeg`, which update manages. Use `<picrunch> update <tool>...` for selected tools.
- `<picrunch> uninstall <tool>...` removes the files picrunch recorded for the named tools and deletes their records; `<picrunch> uninstall -all` does this for every recorded tool. Each removed tool is reported `uninstalled`. Only files inside the tool directory are removed; tools resolved from the system `PATH` are reported `system-managed` and never touched. Bare `uninstall` (no names, no `-all`) is a usage error.

Re-run `doctor` after installing, updating or uninstalling tools, and after updating this skill: the binary and its expected tools may have changed.

## 3. Run

```
<picrunch> [flags] <file-or-dir>
```

Supported inputs are `.png`, `.jpg`/`.jpeg`, `.gif`, `.svg` and `.ico`. A directory is searched recursively. The default writes to `./optimised` with relative paths preserved.

| Flag | Effect |
| --- | --- |
| `-dry-run` | report planned actions without encoding or writing files |
| `-gif-colors int` | gifsicle --colors palette cap for GIFs (0 keeps source palette, else 2..256) |
| `-gif-lossy int` | gifsicle --lossy level for GIFs (0 disables lossy; higher is smaller and lower quality) (default 30) |
| `-graphic` | treat PNGs as graphic (never photographic: no photo WebP or AVIF Variant; ignored with `-lossless`) |
| `-in-place` | write outputs alongside source files and overwrite originals when smaller |
| `-jobs int` | parallel file workers (0 = auto based on CPU cores) |
| `-lossless` | maximum lossless compression only (no lossy quantisation or lossy web outputs) |
| `-max` | slower, maximum compression settings (oxipng -o max -Z, ect -9, cwebp -z 9/-m 6, avifenc -s 4) |
| `-max-width int` | optional maximum width in pixels via vipsthumbnail (never upscales) |
| `-out string` | output directory (ignored when `-in-place` is set) (default "./optimised") |
| `-perceptual` | binary-search JPEG/WebP/AVIF quality using ssimulacra2 or dssim |
| `-photographic` | treat PNGs as photographic (lossless PNG + lossy WebP/AVIF Variants; pngquant is not run; ignored with `-lossless`) |
| `-target float` | perceptual target (SSIMULACRA2 >= target, or DSSIM <= target if < 1) (default 82) |

Pick the smallest mode that fits the request:

- default: fast presets, safe separate output directory;
- `-max`: slower and smaller, for final assets;
- `-perceptual`: measured quality floor, combines with `-max`;
- `-lossless`: no lossy step anywhere, still allows lossless Variants, combines with `-max` but not `-perceptual`.
- `-photographic` / `-graphic`: force PNG classification for a run (photographic PNGs additionally arise from pngquant refusal or the borderline probe); the pair cannot be combined.
- `-gif-lossy` / `-gif-colors`: tune `gifsicle` aggressiveness for `.gif` outputs. Prefer the animated WebP Variant (`gif2webp -mixed`) for web delivery; when a smaller `.gif` itself is required, sweep into separate `-out` directories for the user to inspect by eye, pairing `-gif-colors` (`128`, then `64`) with `-gif-lossy` (`80`–`120`) — raising `-gif-lossy` alone hits diminishing returns quickly. Non-zero values cannot be combined with `-lossless`.

## Exit codes

```
0  success
1  usage or fatal error
2  partial failure (some files or requested tools failed or are unavailable)
```

## 4. Verify the Manifest

Example shape:

```json
{
  "ok": true,
  "mode": "fast",
  "workers": 1,
  "encoder_threads": 8,
  "files": 1,
  "bytes_in_total": 123456,
  "bytes_out_total": 98765,
  "items": [
    {
      "source": "photo.jpg",
      "bytes_in": 123456,
      "outputs": [
        {
          "target": "optimised/photo.jpg",
          "format": "jpeg",
          "pipeline": "mozjpeg-q80+ect-3",
          "bytes_out": 98765,
          "saved_pct": 20,
          "status": "optimised"
        }
      ]
    }
  ],
  "missing_tools": ["gifsicle"]
}
```

Check the run in this order:

1. On exit `1` or `2`, show stderr, every `items[].error`, and every output whose `status` starts with `error:`.
2. `ok` is true only when no item or output errored.
3. `bytes_out_total` equals the sum of `bytes_out` over every output with status `optimised` or `skipped`.
4. Output status is `optimised`, `skipped`, `skipped-larger-than-webp`, `dry-run`, or `error: <reason>`. A skipped Variant has `bytes_out` 0; a skipped same-format output is copied unchanged in separate-output mode and left alone with `-in-place`.
5. `missing_tools` names absent encoders that affected this run: core tools, plus `cjxl` under `-lossless` and the metric tools under `-perceptual` when absent. Other optional gaps appear only in `doctor`; mention them but they are not a run failure.
6. `metric_tool` (when present) is `ssimulacra2` or `dssim`, naming the perceptual metric tool that scored the run; omitted unless `-perceptual` recorded a non-zero metric.
7. Confirm each written `target` exists and its byte size matches `bytes_out` (`stat -c %s`, `stat -f %z`, or PowerShell `(Get-Item <path>).Length`). Do not inspect pixels.

Summarise files processed, total bytes in and out, savings, written paths, each output's `pipeline` (and `metric_tool` when present in perceptual runs), and any errors or missing tools. Do not paste the whole Manifest unless asked.

## Guardrails

- Never install, download, update or remove tools without asking the user first.
- Never run `sudo`, a package manager, or anything that prompts for a password. The `fallback` command is for the human to run.
- Never compile picrunch or a missing encoder; never require a Go toolchain or administrator rights.
- Never call the encoders directly or replace picrunch's lanes with shell pipelines. picrunch owns the commit rules, atomic writes and Manifest.
- Do not add encoder flags or wrappers. picrunch already keeps `ect` on conservative presets and terminates timed-out encoders with SIGTERM (safe under PRoot).
- Keep originals untouched unless the user explicitly asks for `-in-place`. Do not combine `-lossless` with `-perceptual`.
- On PRoot/Termux or a slow machine, avoid `-max` unless the user asks; prefer the default mode or `-lossless`.
