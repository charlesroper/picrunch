[![picrunch banner: a cartoon boy smashing a stack of images with a giant flaming mallet](assets/picrunch-banner.avif)](https://raw.githubusercontent.com/charlesroper/picrunch/main/assets/picrunch-banner.avif)

# picrunch

picrunch is a local image optimiser for humans and coding agents. It takes PNG, JPEG, GIF, ICO and SVG inputs and writes an **Optimised output** in the same format only when strictly smaller, plus smaller WebP/AVIF **Variants** where the format allows. Every run prints one JSON **Manifest** on stdout and keeps diagnostics on stderr.

It is a single Go binary with no runtime dependencies. The repository ships five prebuilt binaries inside the installable skill folder: linux/amd64, linux/arm64, darwin/amd64, darwin/arm64 and windows/amd64.

## Install the agent skill

Requires Node.js 22.20 or later.

```sh
npx skills add charlesroper/picrunch
```

The CLI asks which agents to install for. For a non-interactive global install into OpenCode:

```sh
npx skills add charlesroper/picrunch --skill picrunch -g -a opencode -y
```

Project installs go to the agent's project skill directory; global installs go to its user skill directory. The CLI prints the exact path; in a local install with skills 1.10.1, OpenCode used `~/.agents/skills/picrunch`. The installed skill contains `SKILL.md`, the five binaries and `checksums.txt`. No Go toolchain is needed and nothing is compiled at install time.

To test the repository itself before publishing:

```sh
npx skills add ./ --skill picrunch -a opencode -g -y --copy
```

## Use

The skill tells an agent how to select the right binary and run it. From a terminal, use the binary for your platform from the skill folder:

```sh
<picrunch> doctor
<picrunch> install
<picrunch> uninstall <tool>...
<picrunch> -max -out ./optimised images/
<picrunch> -perceptual -target 82 hero.jpg
<picrunch> -lossless archive/
<picrunch> -photographic hero.png
<picrunch> -graphic icon.png
<picrunch> -in-place assets/
<picrunch> -dry-run assets/
```

Run `<picrunch> -h` for the complete reference. Exit codes are 0 (success), 1 (usage/fatal) and 2 (partial failure). The default output directory is `./optimised`; `-in-place` replaces originals only when the result is strictly smaller.

## Encoder tools

picrunch does not bundle the encoders. `picrunch doctor` reports each tool's path and source, `picrunch install` downloads tools with an official prebuilt into the per-user tool directory without administrator rights, `picrunch update` refreshes recorded tools, and `picrunch uninstall <tool>...` (or `picrunch uninstall -all`) removes the files picrunch installed. Uninstall only touches recorded files in the tool directory; system-managed packages on `PATH` are never modified. Where a platform has no official native prebuilt but picrunch publishes a WASM fallback — `cjpeg`, `jpegtran`, `gifsicle` and `icotool` on every platform, `pngquant` and `dssim` on linux/arm64, `avifenc` and `avifdec` on linux/arm64 and darwin/amd64 — install and update download the bare `<tool>.wasm` module from picrunch's GitHub releases instead, and native prebuilts remain preferred where they exist. Remaining tools without a downloadable source are reported as unavailable with the command below; picrunch never runs these commands and never prompts for a password.

| Tool | Debian/Ubuntu | macOS (Homebrew) | Windows |
| --- | --- | --- | --- |
| `pngquant` | `picrunch install pngquant` | `picrunch install pngquant` | `picrunch install pngquant` |
| `oxipng` | `picrunch install oxipng` | `picrunch install oxipng` | `picrunch install oxipng` |
| `ect` | source build\* | `picrunch install ect` | `picrunch install ect` |
| `cwebp`, `dwebp`, `gif2webp` | `sudo apt install webp` | `brew install webp` | `scoop install webp` |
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

The command on Linux assumes Debian/Ubuntu; use the equivalent package command on other distributions.

## Maintainer: clone and build

The source is Go, pinned to the `toolchain` line in `go.mod` (Go 1.27.5 at v0.1.0).

```sh
git clone https://github.com/charlesroper/picrunch.git
cd picrunch
go build -o picrunch .
./picrunch doctor
make check
```

`make check` runs gofmt, the glossary guard, vet and the test suite. `make check-fast` skips the real-encoder suite for a quick local gate. `make check-release` runs the release-pipeline tests. To enable the repo's pre-push hook (`check-fast` plus release-binary staleness check), run `git config core.hooksPath .githooks` once per clone.

To cut a release, commit the source, tag the release commit, then run the script:

```sh
git tag v0.2.0
./release.sh
git add skills/picrunch
git commit -m "build(release): ship v0.2.0 binaries"
```

`release.sh` refuses a dirty tree, cross-compiles the five targets with `CGO_ENABLED=0` and deterministic flags, stamps the tag into `main.version`, and regenerates `skills/picrunch/checksums.txt`. CI rebuilds the committed binaries and compares their hashes.

## Licence

MIT. See [LICENSE](LICENSE).
