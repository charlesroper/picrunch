[![picrunch banner: a cartoon boy smashing a stack of images with a giant flaming mallet](assets/picrunch-banner.avif)](https://raw.githubusercontent.com/charlesroper/picrunch/main/assets/picrunch-banner.avif)

# picrunch

picrunch is a local image optimiser for humans and coding agents. It takes PNG, JPEG, GIF, ICO and SVG inputs and produces an **Optimised output** in the same format plus **Variants** in newer formats where the format rules allow.

An **Optimised output** replaces the same-format file only when strictly smaller than the source. When no result is smaller, separate-output mode copies the source unchanged with status `skipped` (unless that format produced no candidate, as for SVG without `svgo`), and `-in-place` leaves the source untouched. Variants are written only when strictly smaller than the source:

- JPEG gets WebP and AVIF Variants outside `-lossless`, or a lossless `.jxl` Variant under `-lossless`.
- PNG gets a WebP Variant in every mode (lossless under `-lossless`). Outside `-lossless`, photographic or borderline PNG gets an AVIF candidate too.
- GIF gets a WebP Variant outside `-lossless`. SVG and ICO produce no Variants.
- An AVIF Variant is skipped when it is not smaller than the WebP Variant from the same source.

Each release binary is a single statically linked Go executable (`CGO_ENABLED=0`) with no shared-library dependencies. `wazero` (the WASI runtime) and `xz` decompression are compiled into it, but image encoding depends on external tools. Lanes call native tools from `PATH` or a tool directory, or run `<tool>.wasm` modules through `wazero`. JPEG-to-PNG decoding for perceptual scoring also has a pure-Go fallback when `vipsthumbnail` is absent. With no encoders available, runs copy sources or skip outputs with exit `0` and report absent core tools in `missing_tools`. Run `doctor` for full tool status. The repository ships five prebuilt binaries in the skill folder: `linux/amd64`, `linux/arm64`, `darwin/amd64`, `darwin/arm64` and `windows/amd64`.

Image runs print one JSON **Manifest** on stdout and diagnostics on stderr. `doctor` and `install`, `update` and `uninstall` requests print their own JSON report on stdout, except on usage errors such as bare `uninstall` or `install -h`. A main run with a usage or fatal error exits `1` before printing a Manifest.

## Install the agent skill

The `skills` CLI requires Node.js 22.20 or later. To run `picrunch`, you do not need Node.js unless `svgo` is the SVG encoder.

```sh
npx skills add charlesroper/picrunch
```

The `skills` CLI prompts for the target agents. For a non-interactive global install into OpenCode:

```sh
npx skills add charlesroper/picrunch --skill picrunch -g -a opencode -y
```

Project installs go to the agent's project skill directory; `-g` installs go to the user skill directory. The CLI prints the target path. The installed skill folder contains `SKILL.md`, the five binaries and `checksums.txt`. Downloaded encoder tools live outside the skill folder, so skill updates do not replace them. Skill installation needs no Go toolchain and compiles nothing.

To test this checkout as a global OpenCode skill before publishing (replaces an existing global `picrunch` skill):

```sh
npx skills add ./ --skill picrunch -a opencode -g -y --copy
```

## Use

The skill tells an agent how to select the right binary and run it. From a terminal, use the binary for your platform from the skill folder:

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

`make check` runs the `guards` checks, `go vet ./...` and `go test ./...`. The guards check `gofmt`, glossary terms, the Go version pin against `ci.yml` and `t.Parallel()` in black-box tests. Real-encoder tests run without `-short` and skip when their required tools are absent from `PATH`. `make check-fast` runs the guards and `go test -short ./...` and omits the real-encoder suites. `make check-release` runs the release tests behind the `release` build tag.

To enable the repo's pre-push hook, run `git config core.hooksPath .githooks` once per clone. The hook checks release-binary staleness and runs `check-fast` unless only workflow files changed.

To cut a release, commit the source and tag it with a new `vX.Y.Z` version (for example `v0.4.0`). Then run the release script:

```sh
git tag v0.4.0
./release.sh
git add skills/picrunch
git commit -m "build(release): ship v0.4.0 binaries"
```

`release.sh` requires a Go toolchain matching `go.mod` and a `vX.Y.Z` tag on `HEAD` (or passed as an argument). It refuses uncommitted changes to tracked files outside `skills/picrunch`. Untracked files and `skills/picrunch` itself are excluded. It cross-compiles all five targets with `CGO_ENABLED=0` and deterministic flags, stamps `main.version` and rewrites `skills/picrunch/checksums.txt`. CI rebuilds all five binaries and fails if the committed files differ.

## Licence

MIT. See [LICENSE](LICENSE).
