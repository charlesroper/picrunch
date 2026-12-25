<p align="center">
  <a href="https://raw.githubusercontent.com/charlesroper/picrunch/main/assets/picrunch-banner.avif">
    <img src="assets/picrunch-banner.avif" alt="picrunch banner: a cartoon boy smashing a stack of images with a giant flaming mallet">
  </a>
</p>

<p align="center">
  A local image optimiser for humans and coding agents.
</p>

<p align="center">
  <a href="#install">Install</a> &middot;
  <a href="#use">Use</a> &middot;
  <a href="#encoder-tools">Encoder tools</a> &middot;
  <a href="#maintainer-clone-and-build">Maintainer</a> &middot;
  <a href="#licence">Licence</a>
</p>

<div align="center">

[![CI status](https://img.shields.io/github/actions/workflow/status/charlesroper/picrunch/ci.yml?branch=main)](https://github.com/charlesroper/picrunch/actions/workflows/ci.yml)
[![Latest release](https://img.shields.io/github/v/release/charlesroper/picrunch)](https://github.com/charlesroper/picrunch/releases/latest)
[![MIT licensed](https://img.shields.io/github/license/charlesroper/picrunch)](LICENSE)

</div>

---

picrunch is a local image optimiser for humans and coding agents. It takes PNG, JPEG, GIF, ICO and SVG inputs and produces an **Optimised output** in the same format plus **Variants** in newer formats where the format rules allow.

An **Optimised output** replaces the same-format file only when strictly smaller than the source. When no result is smaller, separate-output mode copies the source unchanged with status `skipped` (unless that format produced no candidate, as for SVG without `svgo`), and `-in-place` leaves the source untouched. Variants are written only when strictly smaller than the source:

- JPEG gets WebP and AVIF Variants outside `-lossless`, or a lossless `.jxl` Variant under `-lossless`.
- PNG gets a WebP Variant in every mode (lossless under `-lossless`). Outside `-lossless`, photographic or borderline PNG gets an AVIF candidate too.
- GIF gets a WebP Variant outside `-lossless`. SVG and ICO produce no Variants.
- An AVIF Variant is skipped when it is not smaller than the WebP Variant from the same source.

Each release binary is a single statically linked Go executable (`CGO_ENABLED=0`) with no shared-library dependencies. `wazy` (the WASI runtime) and `xz` decompression are compiled into it, but image encoding depends on external tools. Lanes call native tools from `PATH` or a tool directory, or run `<tool>.wasm` modules through `wazy`. JPEG-to-PNG decoding for perceptual scoring also has a pure-Go fallback when `vipsthumbnail` is absent. With no encoders available, runs copy sources or skip outputs with exit `0` and report absent core tools in `missing_tools`. Run `doctor` for full tool status. Releases publish five prebuilt platform archives on GitHub Releases: `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64` and `windows/amd64`.

Image runs print one JSON **Manifest** on stdout and diagnostics on stderr. `doctor` and `install`, `update` and `uninstall` requests print their own JSON report on stdout, except on usage errors such as bare `uninstall` or `install -h`. A main run with a usage or fatal error exits `1` before printing a Manifest.

## Install

Choose the install method that matches your environment. None of them require compiling Go from source except `go install`.

### Shell installer (POSIX: Linux and macOS)

```sh
curl -fsSL https://raw.githubusercontent.com/charlesroper/picrunch/main/install.sh | sh
```

This downloads only the matching release archive into `~/.local/bin` without `sudo`, verifies its SHA-256 digest against `checksums.txt`, and prints a one-line `PATH` hint if the directory is not yet on `PATH` (it never edits shell profiles).

### PowerShell installer (Windows)

```powershell
irm https://raw.githubusercontent.com/charlesroper/picrunch/main/install.ps1 | iex
```

This downloads the `windows/amd64` zip archive into `%LOCALAPPDATA%\Programs\picrunch` without administrator rights, verifies its SHA-256 digest against `checksums.txt`, and prints a `PATH` hint if needed.

Both shell installers accept the same environment variables:

- `PICRUNCH_VERSION`: pin a specific tag (for example `v0.4.0`); defaults to `latest`.
- `PICRUNCH_INSTALL_DIR`: override the target directory.
- `PICRUNCH_DOWNLOAD_BASE`: override the releases base URL (used for mirrors or offline tests).

### GitHub Releases (manual)

Download the matching archive and `checksums.txt` from [GitHub Releases](https://github.com/charlesroper/picrunch/releases/latest). Verify the archive digest before extracting:

- Linux: `grep "<archive>$" checksums.txt | sha256sum -c -`
- macOS: `grep "<archive>$" checksums.txt | shasum -a 256 -c -`
- Windows PowerShell: compare `(Get-FileHash <archive> -Algorithm SHA256).Hash` (case-insensitive) against the digest for `<archive>` in `checksums.txt`.

### Agent skill

The `skills` CLI requires Node.js 22.20 or later. To run `picrunch`, you do not need Node.js unless `svgo` is the SVG encoder.

```sh
npx skills add charlesroper/picrunch
```

The `skills` CLI prompts for the target agents. For a non-interactive global install into OpenCode:

```sh
npx skills add charlesroper/picrunch --skill picrunch -g -a opencode -y
```

Project installs go to the agent's project skill directory; `-g` installs go to the user skill directory. The CLI prints the target path. The installed skill folder contains `SKILL.md` and `references/` (no prebuilt binaries). On first run, the skill uses `picrunch` on `PATH` if present; otherwise it asks before downloading and verifying only the single matching host archive into the per-user config directory. Downloaded encoder tools live outside the skill folder, so skill updates do not replace them. Skill installation needs no Go toolchain and compiles nothing.

To test this checkout as a global OpenCode skill before publishing (replaces an existing global `picrunch` skill):

```sh
npx skills add ./ --skill picrunch -a opencode -g -y --copy
```

### Build from source with `go install` (secondary)

If you prefer to build from source and have a Go toolchain matching `go.mod`:

```sh
go install github.com/charlesroper/picrunch@latest
```

## Use

The skill tells an agent how to locate and run `picrunch`. From a terminal, run `picrunch` directly (or use the full path where you installed it):

WARNING: Keep `-in-place` off unless you intend to replace originals. A smaller same-format result overwrites the source file.

```sh
<picrunch> doctor
<picrunch> install
<picrunch> update
<picrunch> uninstall <tool>...
<picrunch> -max -out ./optimised images/
<picrunch> -perceptual -target 82 hero.jpg
<picrunch> -lossless archive/
<picrunch> -photographic hero.png
<picrunch> -graphic icon.png
<picrunch> -in-place assets/
<picrunch> -dry-run assets/
```

Run `<picrunch> -h` for the flag and subcommand reference; it writes to stderr and exits `0`. Exit codes are `0` (success), `1` (usage or fatal error) and `2` (partial failure). Exit `2` also covers requested tools that are unavailable or `system-managed`. The default output directory is `./optimised`, with input subdirectories preserved. `-in-place` ignores `-out` and writes outputs beside the sources.

Under `-perceptual`, search uses `ssimulacra2` when present and `dssim` otherwise. With `dssim`, a `-target` of `1` or more uses `0.005` instead. Set `-target` below `1` to give a DSSIM limit. Runs with a measured non-zero metric set `metric_tool` to `ssimulacra2` or `dssim`.

## Encoder tools

picrunch bundles no encoders. `picrunch doctor` reports each tool's `path` and `source`, plus `missing_core` and `cjpeg_suitability`. Stock libjpeg `cjpeg` rejects JPEG input in picrunch's probe, so it counts as unsuitable. When no suitable `cjpeg` or `cjpeg.wasm` is available, the JPEG lane uses the lossless `jpegtran`/`ect` race.

`picrunch install` downloads native prebuilts where the Catalogue lists one for your platform, without administrator rights. Where no native source exists for your platform and a WASM fallback is published, it downloads `<tool>.wasm` from picrunch's GitHub releases. It never runs a shell or package manager and never prompts for a password. Files land in `$PICRUNCH_BIN_DIR` when set, else in `<user-config>/picrunch/tools` (`local_bin` in `doctor`). Successful installs merge records into `installed.json` beside the tools. Tools with neither a native source nor a WASM fallback return `unavailable` and a `fallback` command. picrunch never runs those commands.

`install` and `update` fetch published WASM fallbacks from picrunch's GitHub releases where no native source applies: `cjpeg`, `jpegtran`, `gifsicle` and `icotool` on all five platforms, `pngquant` and `dssim` on `linux/arm64`, and `avifenc` and `avifdec` on `linux/arm64` and `darwin/amd64`.

Tool lookup checks `$PICRUNCH_BIN_DIR`, then `<user-config>/picrunch/tools`, then `bin/` beside the executable, then system `PATH`. Native binaries in these four locations beat `.wasm` modules, subject to one exception. An installed `cjpeg.wasm` replaces a stock `cjpeg` at run time. Lookup checks `<tool>.wasm` only in the three tool directories, never on `PATH`.

`picrunch update` refreshes tools in `installed.json` (or named tools) to their latest release and skips current ones. Tools found only on `PATH` are reported `system-managed` and left untouched. A recorded `cjpeg.wasm` in the tool directory stays managed even then. `picrunch uninstall <tool>...` (or `picrunch uninstall -all`) removes only recorded files in the tool directory. It never touches `PATH` binaries. Bare `picrunch uninstall` is a usage error and exits `1`.

| Tool | Linux | macOS | Windows |
| --- | --- | --- | --- |
| `pngquant` | `picrunch install pngquant` | `picrunch install pngquant` | `picrunch install pngquant` |
| `oxipng` | `picrunch install oxipng` | `picrunch install oxipng` | `picrunch install oxipng` |
| `ect` | source build\* | `picrunch install ect` | `picrunch install ect` |
| `cwebp`, `dwebp`, `gif2webp` | `picrunch install cwebp dwebp gif2webp` | `picrunch install cwebp dwebp gif2webp` | `picrunch install cwebp dwebp gif2webp` |
| `avifenc` | `picrunch install avifenc` | `picrunch install avifenc` | `picrunch install avifenc` |
| `avifdec` | `picrunch install avifdec` | `picrunch install avifdec` | `picrunch install avifdec` |
| `cjpeg` | `picrunch install cjpeg` | `picrunch install cjpeg` | `picrunch install cjpeg` |
| `jpegtran` | `picrunch install jpegtran` | `picrunch install jpegtran` | `picrunch install jpegtran` |
| `cjxl` | `picrunch install cjxl` | `brew install jpeg-xl` | `scoop install libjxl` (or `winget install libjxl.libjxl`) |
| `vipsthumbnail` | `sudo apt install libvips-tools` | `brew install vips` | `picrunch install vipsthumbnail` |
| `gifsicle` | `picrunch install gifsicle` | `picrunch install gifsicle` | `picrunch install gifsicle` |
| `svgo` | `npm install -g svgo` | `brew install svgo` | `npm install -g svgo` |
| `ssimulacra2` | `picrunch install ssimulacra2` | source build\* | `scoop install libjxl` (or `winget install libjxl.libjxl`) |
| `dssim` | `picrunch install dssim` | `picrunch install dssim` | `picrunch install dssim` |
| `icotool` | `picrunch install icotool` | `picrunch install icotool` | `picrunch install icotool` |
| `magick` | `sudo apt install imagemagick` | `brew install imagemagick` | `scoop install imagemagick` (or `winget install ImageMagick.ImageMagick.Q16`) |

\* Source-build instructions:

- `ect`: `git clone --recursive https://github.com/fhanau/Efficient-Compression-Tool.git && mkdir build && cd build && cmake ../src && make` (requires nasm).
- `ssimulacra2` (macOS): build from source per <https://github.com/cloudinary/ssimulacra2/blob/main/README.md>.

`sudo apt` cells apply to Debian/Ubuntu only; on other Linux distributions use the equivalent package command. `brew`, `npm` and `scoop` cells require those package managers. `magick` is an optional fallback when `icotool` cannot extract an ICO BMP frame. `vipsthumbnail` is optional for `-max-width` and perceptual JPEG-to-PNG decoding.

## Maintainer: clone and build

The source is Go, pinned to the `toolchain` line in `go.mod`.

```sh
git clone https://github.com/charlesroper/picrunch.git
cd picrunch
go build -o picrunch .
./picrunch doctor
make check
```

`make check` runs the `guards` checks, `go vet ./...` and `go test ./...`. The guards check `gofmt`, glossary terms, the Go toolchain pin against `ci.yml` and `t.Parallel()` in black-box tests. Real-encoder tests run without `-short` and skip when their required tools are absent from `PATH`. `make check-fast` runs the guards and `go test -short ./...` and omits the real-encoder suites. `make lint-workflows` runs `actionlint` at the version pinned in `ci.yml`.

To enable the repo's pre-push hook, run `git config core.hooksPath .githooks` once per clone. The hook runs `make check-fast` unless only `.github/workflows/` files changed.

To cut a release, push a `vX.Y.Z` tag (for example `v0.4.0`):

```sh
git tag v0.4.0
git push origin v0.4.0
```

Tag pushes trigger `.github/workflows/release.yml`, which runs GoReleaser (`.goreleaser.yaml`) to build reproducible archives for all five targets (`CGO_ENABLED=0`, `-trimpath`, `-buildvcs=false`, `main.version=vX.Y.Z`) and publish them with `checksums.txt` to the GitHub Release (`release.mode: append`, coexisting with `.github/workflows/wasi.yml`'s `wasm-checksums.txt`). On every push and pull request, CI's `release` job validates `.goreleaser.yaml` and runs `goreleaser release --snapshot --clean`.

## Licence

`picrunch` itself is MIT-licensed. See [LICENSE](LICENSE). It statically links no image encoder libraries. Externally downloaded `dssim` native binaries and `dssim.wasm` WASI modules are AGPLv3-licensed and are stored separately in the user's tool directory (`$PICRUNCH_BIN_DIR` or `<user-config>/picrunch/tools`), never bundled into `picrunch`.
