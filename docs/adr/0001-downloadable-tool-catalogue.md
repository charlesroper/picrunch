# ADR 0001: Frozen downloadable-tool catalogue mapping

- Status: Accepted — frozen 2026-12-10
- Parent spec: #1 (`docs/picrunch-spec-issue.md`)
- Ticket: #3 Catalogue research: freeze the downloadable-tool mapping

## Context

Spec #1 defines catalogue membership by criterion, not by a fixed list: a tool
is downloadable on a platform when its upstream publishes an official prebuilt
for that OS/architecture. The installer tickets (#10, #11) must consume a
frozen mapping instead of researching mid-implementation.

Platforms (spec #1): `linux/amd64`, `linux/arm64`, `windows/amd64`,
`darwin/amd64`, `darwin/arm64`.

Discussed tools are the 18 binaries picrunch resolves — the 17 in
`discoverTools` (`main.go`) plus `cjxl` (spec story 20, ticket #7) — from 14
upstreams. `djpeg` is excluded: spec #1 puts the `djpeg` transcode pipe out
of scope.

Method, all checked 2026-12-10 against primary sources: GitHub API
`releases/latest` asset lists (or tags/crates where a repo has no releases),
official download pages (pngquant.org, Google WebP download page + Google
Storage, libvips.org install page, lcdf.org, Savannah, npm registry), and
downloaded archive listings with `file`/`readelf` architecture checks. Every
archive named below was downloaded and inspected on that date, except where
noted. Versions are the latest upstream releases at freeze time; asset names
freeze the *pattern* (version segment resolved from the latest release at
install time), with the freeze-date version shown as the exemplar.

Distro fallbacks were verified the same day: Debian trixie (`apt-cache`,
`dpkg -c` on downloaded `.deb`s), Homebrew (`formulae.brew.sh` API +
homebrew-core formulae), winget (`microsoft/winget-pkgs` publisher tree
scan; IDs below confirmed by manifest paths), and Scoop (`ScoopInstaller/Main`
and `/Extras` bucket trees scanned by manifest name; `bin` lists inspected
for the manifests cited). Scoop installs below refer to the Main bucket,
which is available by default (`scoop install <name>`). Windows fallback
precedence: Scoop first, winget second (maintainer direction,
2026-12-10); where neither carries the tool, the recorded npm or
source-build route applies. Where no prebuilt and no distro package exists
on a platform, the recorded fallback is the upstream source build — spec
#1 sanctions this route for ect on linux/arm64, and the same treatment is
extended here only where the distro check came back empty.

## Decision

### Summary matrix

`✓` = official prebuilt exists (asset in the tool section). `—` = none;
fallback route in the tool section. Go-stdlib extraction applies on top —
see Consequences.

| Binary | linux/amd64 | linux/arm64 | windows/amd64 | darwin/amd64 | darwin/arm64 |
|---|---|---|---|---|---|
| pngquant | ✓ | — | ✓ | ✓ | ✓ |
| oxipng | ✓ | ✓ | ✓ | ✓ | ✓ |
| ect | — | — | ✓ | ✓ | ✓ |
| cwebp | ✓ | ✓ | ✓ | ✓ | ✓ |
| dwebp | ✓ | ✓ | ✓ | ✓ | ✓ |
| gif2webp | ✓ | ✓ | ✓ | ✓ | ✓ |
| avifenc | ✓ | — | ✓ | — | ✓ |
| avifdec | ✓ | — | ✓ | — | ✓ |
| cjpeg (MozJPEG) | — | — | — | — | — |
| jpegtran | — | — | — | — | — |
| vipsthumbnail | — | — | ✓ | — | — |
| gifsicle | — | — | — | — | — |
| svgo | — | — | — | — | — |
| ssimulacra2 | ✓ | ✓ | ✓ | — | — |
| dssim | ✓ (.deb) | — | ✓ | ✓ | ✓ |
| icotool | — | — | — | — | — |
| magick | ✓ | ✓ | ✓ | — | ✓ |
| cjxl | ✓ | ✓ | ✓ | — | — |

### pngquant — upstream `kornelski/pngquant`, v3.0.3 at freeze

Repo has no GitHub releases (tags + crates.io track 3.0.3); official
binaries are the unversioned downloads on https://pngquant.org/. Hosted
build versions differ per platform (verified in-binary 2026-12-10): linux
and macOS binaries are 3.0.3, but the Windows `pngquant.exe` is 2.17.0
(September 2021) — the hosted Windows asset lags two majors behind.
No GitHub-API release lookup is possible.

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| linux/amd64 | `pngquant-linux.tar.bz2` | tar.bz2 | `pngquant` at root, ELF x86-64 static-pie | none |
| windows/amd64 | `pngquant-windows.zip` | zip | `pngquant/pngquant.exe`, PE x86-64 | none |
| darwin/amd64, darwin/arm64 | `pngquant.tar.bz2` (one asset for both) | tar.bz2 | `pngquant` at root, Mach-O universal [x86_64, arm64] | none |

Absent: linux/arm64. Fallback: `sudo apt install pngquant` (Debian trixie
2.18.0 — older than the 3.0.3 binaries).

### oxipng — upstream `oxipng/oxipng`, v10.2.1

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| linux/amd64 | `oxipng-10.2.1-x86_64-unknown-linux-gnu.tar.gz` | tar.gz | `oxipng-10.2.1-x86_64-unknown-linux-gnu/oxipng`, ELF x86-64 | none (libc only) |
| linux/arm64 | `oxipng-10.2.1-aarch64-unknown-linux-gnu.tar.gz` | tar.gz | `…/oxipng`, ELF aarch64 | none (libc only) |
| windows/amd64 | `oxipng-10.2.1-x86_64-pc-windows-msvc.zip` | zip | `oxipng-10.2.1-x86_64-pc-windows-msvc/oxipng.exe`, PE x86-64 | none |
| darwin/amd64 | `oxipng-10.2.1-x86_64-apple-darwin.tar.gz` | tar.gz | `…/oxipng`, Mach-O x86_64 | none |
| darwin/arm64 | `oxipng-10.2.1-aarch64-apple-darwin.tar.gz` | tar.gz | `…/oxipng`, Mach-O arm64 | none |

Also published per linux arch: `-unknown-linux-musl` tarballs (static).
Frozen choice above is the glibc build; musl is the recorded alternate for
musl-libc systems. No absent cells; Debian trixie also packages oxipng
10.2.1-1.

### ect — upstream `fhanau/Efficient-Compression-Tool`, v0.9.5 (2024-01-08, still latest)

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| darwin/amd64 | `ect-0.9.5-mac-x86-64.zip` | zip | `ect` at root, Mach-O x86_64 | none |
| darwin/arm64 | `ect-0.9.5-mac-arm64.zip` | zip | `ect` at root, Mach-O arm64 | none |
| windows/amd64 | `ect-0.9.5-win64.zip` | zip | `ect.exe` at root, PE x86-64 | none |

Absent: linux/amd64 and linux/arm64 (no Linux asset at any arch — spec #1
named only linux/arm64; evidence extends this to linux/amd64). No Debian
package exists either (trixie `apt-cache` checked 2026-12-10). Fallback for
both: source-build instructions from the upstream README — `git clone
--recursive https://github.com/fhanau/Efficient-Compression-Tool.git`, then
`mkdir build && cd build && cmake ../src && make` (requires `nasm`).

### cwebp / dwebp / gif2webp — upstream libwebp v1.6.0

`webmproject/libwebp` on GitHub is a mirror with no releases. Official
prebuilts live on Google Storage
(`storage.googleapis.com/downloads.webmproject.org/releases/webp/`, linked
from developers.google.com/speed/webp/download); direct URL patterns are
frozen, GitHub-API lookup does not apply.

| Platform | Asset | Archive | Binaries inside | Companions |
|---|---|---|---|---|
| linux/amd64 | `libwebp-1.6.0-linux-x86-64.tar.gz` | tar.gz | `libwebp-1.6.0-linux-x86-64/bin/{cwebp,dwebp,gif2webp}`, ELF x86-64 static-pie | none needed |
| linux/arm64 | `libwebp-1.6.0-linux-aarch64.tar.gz` | tar.gz | `…/bin/{cwebp,dwebp,gif2webp}`, ELF aarch64 static-pie | none needed |
| darwin/amd64 | `libwebp-1.6.0-mac-x86-64.tar.gz` | tar.gz | `…/bin/{cwebp,dwebp,gif2webp}`, Mach-O x86_64 | none |
| darwin/arm64 | `libwebp-1.6.0-mac-arm64.tar.gz` | tar.gz | `…/bin/{cwebp,dwebp,gif2webp}`, Mach-O arm64 | none |
| windows/amd64 | `libwebp-1.6.0-windows-x64.zip` | zip | `libwebp-1.6.0-windows-x64/bin/{cwebp,dwebp,gif2webp}.exe`, PE x86-64 | `bin/freeglut.dll` is enclosed for the `vwebp` viewer only; the three encoders need no companion DLL |

No absent cells.

### avifenc / avifdec — upstream `AOMediaCodec/libavif`, v1.4.2

Each OS zip holds exactly three root-level executables (`avifenc`,
`avifdec`, `avifgainmaputil`; macOS zip also has `README.txt`), no shared
libraries enclosed. The architecture differs per OS zip — this resolves the
spec's "libavif archive architecture unconfirmed" preliminary finding:

| Platform | Asset | Archive | Binary inside (verified) |
|---|---|---|---|
| linux/amd64 only | `linux-artifacts.zip` | zip | `avifenc`, `avifdec` at root — ELF x86-64, dynamically linked (NEEDED: libm, libstdc++, libgcc_s, libc only) |
| darwin/arm64 only | `macOS-artifacts.zip` | zip | `avifenc`, `avifdec` at root — Mach-O arm64 |
| windows/amd64 only | `windows-artifacts.zip` | zip | `avifenc.exe`, `avifdec.exe` at root — PE x86-64 |

Absent: linux/arm64 → `sudo apt install libavif-bin` (Debian trixie 1.2.1,
provides avifenc/avifdec — well behind 1.4.2); darwin/amd64 →
`brew install libavif` (formula installs avifenc/avifdec).

Companion libraries: none enclosed in any of the three zips. macOS
binaries link only `/usr/lib/libSystem.B.dylib` and
`/usr/lib/libc++.1.dylib`; Windows binaries import only system DLLs
(KERNEL32, VCRUNTIME140, api-ms-win-crt-*); linux dynamic dependencies are
listed in the table.

### cjpeg / jpegtran — upstream `mozilla/mozjpeg`, latest v4.1.1 (2022-08-15)

Latest release carries zero assets (previous v4.0.3 attached
`mozjpeg-v4.0.3-win-x64.zip` / `-win-x86.zip`; superseded — under the
latest-release criterion there is no downloadable MozJPEG build for any
platform). Recorded as absent everywhere:

- linux: `jpegtran` → `sudo apt install libjpeg-turbo-progs` (stock
  libjpeg-turbo). MozJPEG `cjpeg` → source build per upstream
  `BUILDING.md`: no Debian/Ubuntu MozJPEG package exists (checked trixie
  2026-12-10), and the stock `cjpeg` from `libjpeg-turbo-progs` is not a
  MozJPEG fallback — spec #1 has `doctor` flag it unsuitable.
- darwin/amd64, darwin/arm64: `brew install mozjpeg`.
- windows/amd64 (Scoop first): `scoop install mozjpeg` (Main bucket —
  provides `cjpeg` and `jpegtran` shims). Provenance caveat: its 4.1.5
  binaries are third-party repackaging (`garyzyg/mozjpeg-windows`), not
  mozilla/mozjpeg assets — which is why this cell stays non-downloadable
  under the spec criterion while a Scoop route exists. Fallback:
  `winget install libjpeg-turbo.libjpeg-turbo` (stock libjpeg-turbo;
  unsuitable-`cjpeg` caveat applies).

### vipsthumbnail — upstream libvips, v8.19.0 at freeze

`libvips/libvips` releases are source-only (`vips-8.19.0.tar.xz`); the
install page documents precompiled binaries for Windows only, built by
`libvips/build-win64-mxe`.

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| windows/amd64 | `vips-dev-x64-web-8.19.0.zip` (repo `libvips/build-win64-mxe`, tag v8.19.0) | zip (deflate) | `vips-dev-8.19/bin/vipsthumbnail.exe` | Yes — 38 DLLs in `bin/` must install beside the exe (whole `bin/` tree, not the exe alone): libaom.dll, libarchive-13.dll, libc++.dll, libcairo-2.dll, libcgif-0.dll, libexif-12.dll, libexpat-1.dll, libffi-8.dll, libfontconfig-1.dll, libfreetype-6.dll, libfribidi-0.dll, libgio-2.0-0.dll, libglib-2.0-0.dll, libgmodule-2.0-0.dll, libgobject-2.0-0.dll, libharfbuzz-0.dll, libheif.dll, libhwy.dll, libimagequant.dll, libjpeg-62.dll, liblcms2-2.dll, libpango-1.0-0.dll, libpangocairo-1.0-0.dll, libpangoft2-1.0-0.dll, libpixman-1-0.dll, libpng16-16.dll, librsvg-2-2.dll, libsharpyuv-0.dll, libtiff-6.dll, libuhdr.dll, libunwind.dll, libvips-42.dll, libvips-cpp-42.dll, libwebp-7.dll, libwebpdemux-2.dll, libwebpmux-3.dll, libxml2-16.dll, libz1.dll |

The `-all` build (`vips-dev-x64-all-8.19.0.zip`, all loaders) also exists;
frozen choice is `-web` per the install page's recommended download.
Absent elsewhere: linux/amd64, linux/arm64 → `sudo apt install libvips-tools`
(trixie 8.16.1, provides vipsthumbnail); darwin/amd64, darwin/arm64 →
`brew install vips`.

### gifsicle — upstream `kohler/gifsicle`, v1.99 at freeze (tags only, no releases/assets; lcdf.org distributes source)

Absent on all five platforms. Fallbacks: linux/amd64, linux/arm64 →
`sudo apt install gifsicle` (trixie 1.96); darwin/amd64, darwin/arm64 →
`brew install gifsicle`; windows/amd64 → `scoop install gifsicle` (Main
bucket, provides `gifsicle.exe`); no winget package exists in
`microsoft/winget-pkgs` (publisher scan 2026-12-10) — otherwise build from
source (upstream autotools build).

### svgo — upstream `svg/svgo`, v4.1.0 (release has no assets; distribution is the npm package, `bin/svgo.js`, Node ≥16 required)

Absent as a binary asset on all five platforms — there is no standalone
executable to install. Fallbacks: linux/amd64, linux/arm64 →
`npm install -g svgo` (no `node-svgo` package in Debian trixie);
darwin/amd64, darwin/arm64 → `brew install svgo`;
windows/amd64 → `npm install -g svgo` (no `svgo` manifest in the Scoop
Main/Extras buckets and no winget package found, checked 2026-12-10).

### ssimulacra2 — standalone upstream `cloudinary/ssimulacra2` v2.1 (source only, no assets); binary frozen via libjxl v0.13.0 archives

The standalone repo publishes no binaries, so the catalogue records the
official libjxl-org build instead of marking the tool undownloadable:
libjxl's `tools/ssimulacra2.cc` carries the same reference implementation
(header: SSIMULACRA 2 by Jon Sneyers, Cloudinary — the standalone repo's
author) under the JPEG XL Project copyright. This is an upstream-project
build, not third-party repackaging.

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| linux/amd64 | `jxl-linux-x86_64-static.tar.lz` | tar.lz | `tools/ssimulacra2`, ELF x86-64 static | none |
| linux/arm64 | `jxl-linux-aarch64-static.tar.lz` | tar.lz | `tools/ssimulacra2`, ELF aarch64 static | none |
| windows/amd64 | `jxl-x64-windows-static.zip` | zip (deflate64 entries) | `x64-windows-static/bin/ssimulacra2.exe`, PE x86-64 | none beside exe (archive's only DLL is `lib/jxl_jni.dll`) |

Absent: darwin/amd64, darwin/arm64 — no Homebrew formula (formulae.brew.sh
404 for `ssimulacra2`) and no libjxl macOS assets. Fallback: build from
source per `cloudinary/ssimulacra2` README. No Debian package either.
Windows note (Scoop first): the Scoop Main `libjxl` manifest (0.13.0 at
freeze) also provides `ssimulacra2.exe` — the fallback if the deflate64
zip is rejected (see Consequences); second fallback `winget install
libjxl.libjxl`, whose manifest installs the same v0.13.0 zip audited
above.

### dssim — upstream `kornelski/dssim`, v3.4.0

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| darwin/amd64, darwin/arm64 | `dssim-3.4.0.zip` (one asset for both) | zip | `mac/dssim`, Mach-O universal [x86_64, arm64] | none |
| windows/amd64 | `dssim-3.4.0.zip` (same asset) | zip | `win/dssim.exe`, PE x86-64 | none |
| linux/amd64 | `dssim_3.4.0-1_amd64.deb` | deb (ar + data.tar.xz) | `usr/bin/dssim`, ELF x86-64 (inspected) | system libc only |

Absent: linux/arm64 (no deb, no Debian package) → source build (Rust/cargo
per upstream README). The linux/amd64 cell is a `.deb` package, not a plain
archive — see Consequences.

### icotool — upstream icoutils 0.32.3 (Savannah; latest release is source `icoutils-0.32.3.tar.bz2` only — the x86_64/i386 RPMs in the download area are stale 0.26.0)

Absent on all five platforms. Fallbacks: linux/amd64, linux/arm64 →
`sudo apt install icoutils` (trixie 0.32.3-6, provides icotool);
darwin/amd64, darwin/arm64 → `brew install icoutils`; windows/amd64 → no
Scoop manifest in Main/Extras and no winget package found (checked
2026-12-10) — build from source.

### magick — upstream `ImageMagick/ImageMagick`, 7.1.2-37 portable Q16 builds

Q8 and Q16-HDRI builds also exist for some cells; frozen choice is Q16
non-HDRI. Portable archives enclose no shared libraries (static build +
`etc/ImageMagick-7/*.xml` config on unix).

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| linux/amd64 | `ImageMagick-7.1.2-37-portable-Q16-linux-x64.tar.xz` | tar.xz | `ImageMagick-7.1.2-37-portable-Q16-linux-x64/bin/magick`, ELF x86-64 | none enclosed |
| linux/arm64 | `ImageMagick-7.1.2-37-portable-Q16-linux-arm64.tar.xz` | tar.xz | `…/bin/magick`, ELF aarch64 | none enclosed |
| darwin/arm64 | `ImageMagick-7.1.2-37-portable-Q16-macos-arm64.tar.xz` | tar.xz | `…/bin/magick`, Mach-O arm64 | none enclosed |
| windows/amd64 | `ImageMagick-7.1.2-37-portable-Q16-x64.7z` | 7z | `magick.exe` at root, PE x86-64 (plus alias exes: mogrify, montage, stream, …) | none |

Absent: darwin/amd64 (no macOS x64 portable asset in the latest release) →
`brew install imagemagick`. Debian alternative exists on linux
(`sudo apt install imagemagick`, provides `magick` via alternatives over
`magick-im7.q16`). Windows note (Scoop first): `scoop install imagemagick`
(Main bucket, 7.1.2-37 at freeze) is the fallback if the 7z archive is
rejected (see Consequences); second fallback `winget install
ImageMagick.ImageMagick.Q16` (same 7.1.2-37 release, msixbundle).

### cjxl — upstream `libjxl/libjxl`, v0.13.0

| Platform | Asset | Archive | Binary inside | Companions |
|---|---|---|---|---|
| linux/amd64 | `jxl-linux-x86_64-static.tar.lz` | tar.lz | `tools/cjxl`, ELF x86-64 statically linked | none |
| linux/arm64 | `jxl-linux-aarch64-static.tar.lz` | tar.lz | `tools/cjxl`, ELF aarch64 statically linked | none |
| windows/amd64 | `jxl-x64-windows-static.zip` | zip (deflate64 entries) | `x64-windows-static/bin/cjxl.exe`, PE x86-64 | none beside exe (only DLL in archive is `lib/jxl_jni.dll`) |

Absent: darwin/amd64, darwin/arm64 (no macOS assets in v0.13.0) →
`brew install jpeg-xl` (formula name is `jpeg-xl`, not `libjxl`; installs
`cjxl` but not `ssimulacra2`). Debian alternative on linux:
`sudo apt install libjxl-tools` (trixie 0.11.2, provides cjxl). Windows
note (Scoop first): `scoop install libjxl` (Main bucket, 0.13.0 at freeze,
provides `cjxl.exe` and `ssimulacra2.exe`) is the fallback if the deflate64
zip is rejected (see Consequences); second fallback `winget install
libjxl.libjxl`, whose manifest installs the same v0.13.0 zip.

## Consequences

- **Archive formats vs the stdlib-only installer.** Go's standard library
  reads zip (store/deflate), tar.gz, and tar.bz2. It does not read tar.xz
  (magick on linux/darwin), 7z (magick on windows), tar.lz (cjxl and
  ssimulacra2 on linux), deflate64-compressed zip entries (cjxl and
  ssimulacra2 on windows), or `.deb` (dssim on linux/amd64). Those cells
  have official prebuilts but are not extractable by a stdlib-only
  installer. Ticket #10 settled the choice in favour of reporting those
  cells unavailable with the recorded fallback (on Windows: Scoop first,
  winget second), because spec #1 fixes the build as standard-library
  only. See "Installer contract (as built)" below.
- **Non-GitHub-API sources.** pngquant (unversioned pngquant.org filenames;
  no version endpoint — `update` cannot version-check it via an API) and
  libwebp (Google Storage URL pattern) bypass the GitHub-API release
  lookup ticket #10 specifies. vipsthumbnail resolves via a second GitHub
  repo (`libvips/build-win64-mxe`). Installer design must accommodate
  these three.
- **Preliminary findings corrected.** (1) ect: no Linux asset on either
  arch, not just arm64. (2) libavif: linux zip is x86-64-only and macOS zip
  is arm64-only — architecture is per-asset, not per-OS. (3) dssim: macOS
  (universal) and Windows prebuilts do exist in the 3.4.0 zip. (4)
  ssimulacra2: reachable via libjxl tool archives on linux/windows.
  (5) ImageMagick: no macOS x64 portable asset at all.
- **Re-freeze trigger.** Upstream releases change assets (e.g. mozjpeg
  v4.1.1 dropped the Windows zips v4.0.3 carried). Re-run this catalogue
  pass when an upstream restructure is suspected; the installer consumes
  the asset patterns frozen here against each tool's latest release.
- Referenced from parent spec #1 by comment (2026-12-10) and by the
  footer added to the in-repo snapshot `docs/picrunch-spec-issue.md`.

## Installer contract (as built)

Ticket #10 implemented the installer against the mapping above. This
section records the choices it made so ticket #11 (`update`) and later
work consume one contract instead of re-deriving it from the code.

- **Tool directory.** Installs go to `$PICRUNCH_BIN_DIR` when set, else
  `<user-config>/picrunch/tools` (the per-user tool directory), else
  `bin/` beside the executable when no user-config location exists.
  Lookup order is the same directories with system `PATH` last.
- **Release lookup.** GitHub catalogue entries resolve through
  `GET {api-base}/repos/{owner}/{repo}/releases/latest`, matching the
  frozen asset name by exact string with `{v}` replaced by the tag
  without its leading `v`. The API base defaults to
  `https://api.github.com` and is overridden by `PICRUNCH_API_BASE`,
  which also remaps the direct origins below by URL path (the offline
  test seam). `GITHUB_TOKEN`, when set, is sent as a bearer token.
- **Direct sources.** pngquant downloads unversioned filenames from
  `https://pngquant.org/`. cwebp, dwebp and gif2webp download frozen
  libwebp 1.6.0 archives from Google Storage; the version is a pinned
  constant, not resolved from the latest release.
- **Archive formats.** Extraction reads zip, tar.gz and tar.bz2,
  detected by magic bytes, and rejects absolute or escaping entry
  names, links and duplicate entries for one installed basename. Only
  the catalogued binaries are installed, plus every file under a
  `bin/` tree for vipsthumbnail; files land with mode `0755` by rename
  from a temporary file in the tool directory. Cells whose only
  archives are tar.xz, tar.lz, 7z, deflate64 zip or `.deb` report
  unavailable with the fallback recorded above (magick on every
  platform, cjxl and ssimulacra2 on linux and windows, dssim on
  linux/amd64). Upgrade path: add a decompressor and give those cells
  a source (taken for `.deb` and `.tar.lz` in ADR 0003,
  `docs/adr/0003-pure-go-archive-decompression.md`, unlocking native
  `dssim` on `linux/amd64` and `cjxl`/`ssimulacra2` on Linux).
- **Version records.** Each successful install merges one entry into
  `installed.json` beside the tools, preserving existing entries:
  `{"version": "...", "asset": "...", "installed_at": "...", "files":
  ["..."]}` keyed by tool name. `version` is the release tag for GitHub
  sources, `1.6.0` for libwebp and empty for pngquant (unversioned
  upstream); `installed_at` is UTC in RFC 3339 format; `files` lists the
  basenames written into the tool directory (added by ticket #15, and
  absent from older records, which `uninstall` still reads). Records are
  written after the binaries, so a record failure reports the tool as an
  error.
- **Report and exit codes.** `install` prints one JSON document:
  `tool_dir`, `ok` and `tools`, where each item carries `tool`,
  `status` (`installed`, `unavailable` or `error`) and, as applicable,
  `version`, `asset`, `path`, `fallback` or `error`. With no arguments
  the run covers all 18 catalogue tools. Any unknown tool name rejects
  the whole request before anything installs and exits 1. Any
  unavailable or failed tool exits 2, even when the rest installed.
  Only a fully installed request exits 0. The installer never runs a
  shell or a package manager and never prompts.

## Update contract (as built)

Ticket #11 implemented `update` against the contract above, reusing its
fetch/write halves, report shape and exit-code rules:

- **Scope.** With no arguments `update` checks every tool in
  `installed.json` (in catalogue order; unknown recorded keys last,
  sorted). Explicitly named tools are checked individually. An unknown
  tool name rejects the whole request before anything changes and exits
  1.
- **Statuses.** One JSON document (`tool_dir`, `ok`, `tools`) as for
  `install`, with outcome statuses `current`, `updated`, `installed`,
  `system-managed`, `unavailable` or `error`, each tool independent.
  `current`/`updated`/`installed` exit 0; any `system-managed`,
  `unavailable` or `error` outcome exits 2.
- **Current check.** A recorded tool whose latest version equals its
  record — the GitHub release tag, or the pinned libwebp version for
  direct sources — and whose catalogued files are present as regular
  files in the tool directory is reported `current`; nothing is
  downloaded or rewritten. A recorded binary missing from the tool
  directory (and from PATH) is re-fetched instead.
  pngquant is unversioned upstream, so its download is compared
  byte-for-byte with the files on disk: identical is `current`,
  differing is `updated`.
- **Updating.** Outdated recorded tools are fetched first and only then
  written (per-file atomic rename, then the record), so a failed
  release lookup, download or extraction keeps the existing binary and
  its version record unchanged. An explicitly named unrecorded
  catalogue tool installs the latest release (`installed`). Downloads
  never leave the tool directory, and a failed write restores the
  in-memory record so no later save can persist a phantom entry.
- **System-managed tools.** A tool resolved only from the system `PATH`
  — no copy in any tool directory, which are searched first — is
  reported `system-managed` with its resolved path and distro upgrade
  guidance (the catalogue fallback where one is recorded, else the
  generic package-manager upgrade command), makes no network request,
  and is never overwritten, downloaded over or prompted for. This
  includes a recorded tool whose tool-directory binary is gone; a
  recorded binary still present shadows PATH and stays managed.
  One exception, added by ADR 0002's WASM fallback: a recorded
  `cjpeg.wasm` module present in the tool directory stays
  picrunch-managed on update even when a stock `cjpeg` resolves from
  PATH — `lookTool` never reports the `.wasm` copy, and stock `cjpeg`
  cannot run the MozJPEG lane.
