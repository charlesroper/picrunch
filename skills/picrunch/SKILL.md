---
name: picrunch
description: Optimise PNG, JPEG, GIF, ICO and SVG images, producing smaller same-format outputs, WebP/AVIF variants and lossless JPEG XL variants. Use when asked to compress, shrink or reduce the size of images or web assets, fit images within a byte budget, create modern image formats or lossless JPEG XL variants, or check, install, update and remove the image encoders picrunch needs.
---

# picrunch

picrunch is a local image optimiser. It writes one JSON Manifest to stdout and diagnostics to stderr. Trust the Manifest and the byte sizes on disk; never read image bytes into context to check a result.

## When to use

Use this skill to optimise, compress or shrink PNG, JPEG, GIF, ICO or SVG files or folders; fit outputs within a Byte budget (`-max-bytes`); create WebP or AVIF Variants or lossless `.jxl` Variants with `-lossless`; cap width without upscaling; or check, install, update and remove picrunch's encoders.

Do not use it for image editing, lossy JPEG XL encoding, or JPEG XL input. With `-lossless`, picrunch can write a lossless `.jxl` Variant for PNG and JPEG inputs when `cjxl` is installed. picrunch only optimises existing images and writes an Optimised output or Variants.

## 1. Locate or fetch the binary

Never compile picrunch or require a Go toolchain. No binaries are bundled in this skill folder.

First, reuse `picrunch` on `PATH` if present (`command -v picrunch` or PowerShell `Get-Command picrunch -ErrorAction SilentlyContinue`). Otherwise check the per-user config directory:

- Linux: `${XDG_CONFIG_HOME:-$HOME/.config}/picrunch/bin/picrunch`
- macOS: `$HOME/Library/Application Support/picrunch/bin/picrunch`
- Windows: `%APPDATA%\picrunch\bin\picrunch.exe`

If neither exists, **ask the user before downloading anything**. Never pipe a remote script into a shell (`curl ... | sh` or `irm ... | iex`).

Detect OS and architecture (`uname -s` / `uname -m`, or `$env:PROCESSOR_ARCHITECTURE`). Only five targets are supported: `linux/amd64` (`tar.gz`), `linux/arm64` (`tar.gz`), `darwin/amd64` (`tar.gz`), `darwin/arm64` (`tar.gz`), and `windows/amd64` (`zip`). After the user confirms, use a temporary directory:

1. Download `https://github.com/charlesroper/picrunch/releases/latest/download/checksums.txt`.
2. Match the single `<os>_<arch>.tar.gz` (or `windows_amd64.zip`) line for the exact archive filename (`picrunch_<version>_<os>_<arch>.<ext>`) and SHA-256 digest.
3. Download only that archive from `https://github.com/charlesroper/picrunch/releases/latest/download/<archive>`.
4. Verify SHA-256 before extracting: `grep "<archive>$" checksums.txt | sha256sum -c -` (Linux), `shasum -a 256 -c -` (macOS), or compare `(Get-FileHash <archive> -Algorithm SHA256).Hash` (Windows). On failure, stop and delete the downloads.
5. Extract only `picrunch` (or `picrunch.exe`) into the per-user config directory above, run `chmod +x` on POSIX, and delete the temporary directory.

Below, `<picrunch>` is the selected binary path.

## 2. Check tools and offer installs

Run `<picrunch> doctor` (JSON with `tools`, `local_bin`, `missing_core`, `cjpeg_suitability`).

If `missing_core` is non-empty, or the task needs a missing optional tool, tell the user and **ask before downloading or changing anything**:

- `<picrunch> install` installs every Catalogue tool with a native prebuilt or published WASM fallback for this platform; pass `<tool>...` for selected tools.
- `<picrunch> update [<tool>...]` updates recorded tools; `<picrunch> uninstall <tool>...` or `uninstall -all` removes recorded tools (bare `uninstall` is a usage error).
- If a tool returns `"status": "unavailable"` with a `fallback` command, give that command to the user to run themselves.
- Re-run `doctor` after installing, updating, uninstalling or updating this skill.

For the 19-tool Catalogue, per-platform native/WASM/fallback matrix, `doctor` field enums (`source`, `cjpeg_suitability`) and `install`/`update`/`uninstall` edge cases, read [references/tools.md](references/tools.md).

## 3. Run

```
<picrunch> [flags] <file-or-dir>
```

Supported inputs: `.png`, `.jpg`/`.jpeg`, `.gif`, `.svg`, `.ico`. Directories are searched recursively. Default output is `./optimised` with relative paths preserved.

| Flag | Effect |
| --- | --- |
| `-dry-run` | report planned actions without encoding or writing files |
| `-gif-colors int` | gifsicle --colors palette cap for GIFs (0 keeps source palette, else 2..256) |
| `-gif-lossy int` | gifsicle --lossy level for GIFs (0 disables lossy; higher is smaller and lower quality) (default 30) |
| `-gif-video string` | convert opaque animated GIFs to video Variants via ffmpeg: mp4, webm, or both |
| `-graphic` | treat PNGs as graphic (never photographic: no photo WebP or AVIF Variant; ignored with `-lossless`) |
| `-in-place` | write outputs alongside source files and overwrite originals when smaller |
| `-jobs int` | parallel file workers (0 = auto based on CPU cores) |
| `-lossless` | maximum lossless compression only (no lossy quantisation or lossy web outputs) |
| `-max` | slower, maximum compression settings (oxipng -o max -Z, ect -9, cwebp -z 9/-m 6, avifenc -s 4) |
| `-max-bytes string` | maximum output file size per participating Lane (eg `150000`, `150KB`, `1MB`, `100KiB`, `1MiB`) |
| `-max-width int` | optional maximum width in pixels via vipsthumbnail (never upscales) |
| `-out string` | output directory (ignored when `-in-place` is set) (default "./optimised") |
| `-perceptual` | binary-search JPEG/WebP/AVIF quality using ssimulacra2 or dssim |
| `-photographic` | treat PNGs as photographic (lossless PNG + lossy WebP/AVIF Variants; pngquant is not run; ignored with `-lossless`) |
| `-resume` | skip files already completed in the matching Run journal after an interruption |
| `-target float` | perceptual target (SSIMULACRA2 >= target, or DSSIM <= target if < 1) (default 82) |

Pick the smallest Mode that fits:

- default: fast presets, separate output directory;
- `-max`: slower and smaller, for final assets;
- `-max-bytes`: Byte budget ceiling per participating Lane (photographic JPEG/WebP/AVIF quality search; graphic PNG and Indexed WebP lossless escalation then palette search; soft warning with `budget_exceeded` if unreachable; combines with `-max`, `-max-width`, and `-perceptual`, not `-lossless`);
- `-perceptual`: measured quality floor (combines with `-max` and `-max-bytes`, not `-lossless`; with `-max-bytes`, budget wins and the winning candidate is scored once, flagging `target_missed` if it does not meet `-target`);
- `-lossless`: no lossy step (allows lossless Variants; combines with `-max`, not `-perceptual`, `-max-bytes`, non-zero GIF flags or `-gif-video`);
- `-photographic` / `-graphic`: force PNG classification (cannot be combined);
- `-gif-lossy` / `-gif-colors`: prefer the animated WebP Variant for web delivery; for smaller `.gif` sweeps, see [references/tools.md](references/tools.md);
- `-gif-video`: opt-in `.mp4` (H.264) and/or `.webm` (VP9) Variants for opaque animated GIFs via system `ffmpeg` (cannot combine with `-lossless`).

## Exit codes

```
0  success
1  usage or fatal error
2  partial failure (some files or requested tools failed or are unavailable)
```

## 4. Verify the Manifest

Check in order (full JSON example, status definitions and field semantics: [references/manifest.md](references/manifest.md)):

1. On exit `1` or `2`, show stderr, every `items[].error`, and every output whose `status` starts with `error:`.
2. `ok` is `true` only when no item or output errored.
3. `bytes_out_total` equals the sum of `bytes_out` over outputs with status `optimised` or `skipped`.
4. Output `status` is `optimised`, `skipped`, `skipped-larger-than-webp`, `skipped-larger-than-mp4`, `dry-run`, or `error: <reason>`.
5. `missing_tools` lists absent encoders affecting this run; other optional gaps appear only in `doctor`.
6. `metric_tool` (when present) is `ssimulacra2` or `dssim`; omitted unless `-perceptual` recorded a non-zero metric.
7. Under `-max-bytes`, check `max_bytes` and surface any output with `budget_exceeded: true` or `target_missed: true` (soft warnings keep `ok: true` and exit `0`).
8. Confirm each written `target` exists and its byte size matches `bytes_out` (`stat -c %s`, `stat -f %z`, or PowerShell `(Get-Item <path>).Length`). Do not inspect pixels.

Summarise files processed, total bytes in/out, savings, written paths, each output's `pipeline` (and `metric_tool` when present), any `budget_exceeded` / `target_missed` warnings, and any errors or missing tools. Do not paste the whole Manifest unless asked.

## Guardrails

- Never install, download, update or remove tools without asking the user first.
- Never run `sudo`, a package manager, or password prompts; hand `fallback` commands to the user.
- Never compile picrunch or encoders; never call encoders directly or wrap picrunch in shell pipelines.
- Keep originals untouched unless the user explicitly asks for `-in-place`. Do not combine `-lossless` with `-perceptual` or `-max-bytes`.
- On PRoot/Termux or slow machines, avoid `-max` unless asked; prefer default mode or `-lossless`.
