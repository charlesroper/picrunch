# Research: Converting Animated GIFs to MP4 and WebM via FFmpeg

**Issue:** `charlesroper/picrunch#28`
**Date:** 25 December 2026
**Status:** Research complete – ready for triage and `/grill-with-docs`

## Executive summary and recommendations for triage

Converting animated GIFs to MP4 (H.264) or WebM (VP9) via `ffmpeg` is technically feasible within `picrunch`'s existing `commandRunner` and `formatSpecs` architecture, but it differs from every existing **Variant** in one decisive way: **video files are not drop-in `<img>` replacements across browsers.**

Primary-source findings point to six triage recommendations (separating verified technical facts from product choices left for `/grill-with-docs`):

1. **Make video output opt-in behind a flag rather than always-on.** Only Safari renders MP4 inside `<img>` ([WebKit, Safari 11.1](https://webkit.org/blog/8289/new-webkit-features-in-safari-11-1/)); Chrome and Firefox require replacing `<img>` with `<video autoplay loop muted playsinline>` ([MDN `<img>`](https://developer.mozilla.org/en-US/docs/Web/HTML/Reference/Elements/img), [MDN `<video>`](https://developer.mozilla.org/en-US/docs/Web/HTML/Reference/Elements/video)). Emitting `.mp4` and `.webm` files automatically whenever `ffmpeg` happens to sit on `PATH` would create unused files for callers expecting `<img>`-compatible outputs (GIF and animated WebP).
2. **Treat `ffmpeg` as a system-`PATH`-only Catalogue tool (no downloader, no WASM).** The FFmpeg project distributes source code only ([ffmpeg.org/download.html](https://ffmpeg.org/download.html)); every prebuilt binary is third-party repackaging, which fails [ADR 0001](../adr/0001-downloadable-tool-catalogue.md#L7-L16)'s official-prebuilt criterion. Third-party archives also miss platforms (`BtbN` has no macOS; `evermeet.cx` refuses Apple Silicon; `martin-riedl.de` has no Windows), use unsupported `.tar.xz`/`.7z` formats or weigh 114–198MiB for Windows `.zip`, and require GPL builds for `libx264` ([FFmpeg `LICENSE.md`](https://github.com/FFmpeg/FFmpeg/blob/master/LICENSE.md)). Recording distro fallback commands (`apt`, `brew`, `scoop`/`winget`) matches the `svgo` and `magick` precedent in [`toolmanager.go`](../../toolmanager.go#L220-L262) and [ADR 0003](../adr/0003-pure-go-archive-decompression.md#L15).
3. **Skip video Variants under `-lossless`.** Converting RGB/paletted GIFs to `yuv420p` is already lossy chroma subsampling, true lossless H.264 (`-crf 0`) forces the `High 4:4:4 Predictive` profile that browsers cannot decode ([`x264` `common/base.c`](https://code.videolan.org/videolan/x264/-/blob/master/common/base.c#L761-L765), [FFmpeg H.264 guide](https://trac.ffmpeg.org/wiki/Encode/H.264)), and MDN confirms no current web browser implements lossless video codec modes ([MDN video codecs](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs)). Skipping video under `-lossless` matches how `picrunch` already skips `gif2webp -mixed` at [`pipeline.go`](../../pipeline.go#L97-L99) and [`pipeline.go`](../../pipeline.go#L593-L598).
4. **Preflight GIFs in pure Go with `image/gif` before invoking `ffmpeg`.** Standard-library `image/gif.DecodeConfig` and `image/gif.DecodeAll` detect single-frame GIFs (`len(g.Image) <= 1`), odd pixel dimensions, loop counts and actual pixel transparency with zero new dependencies before spawning `ffmpeg`.
5. **Do not apply the AVIF-v-WebP drop rule blindly to WebM-v-MP4 without checking alpha and browser targets.** WebM VP9 is smaller than H.264 MP4 on most animations and supports alpha in Chromium and Firefox, while MP4 H.264 remains required as a `<source>` fallback for older iOS Safari (< 17.4), email/chat clients and non-VP9 players. If both are requested for a `<video>` element, dropping WebM when `webm >= mp4` is sensible for opaque animations (identical to `commitAVIF` in [`pipeline.go`](../../pipeline.go#L674-L688)), but transparent GIFs need a separate rule because MP4 cannot carry alpha at all.
6. **Keep `-perceptual` out of scope for video in v1.** `picrunch`'s perceptual search in [`perceptual.go`](../../perceptual.go#L15-L105) runs single-frame image metrics (`ssimulacra2` and `dssim`) on a single decoded `ref.png`; video perceptual search requires multi-frame sampling or VMAF.

---

## Current `picrunch` architecture (baseline facts)

Inspection of the local codebase establishes how GIF processing, Variants, Modes and the Catalogue work today:

- **GIF Lane today:** [`formatSpecs[".gif"]`](../../pipeline.go#L90-L103) plans `<stem>.gif` when `gifsicle` is present and `<stem>.webp` when `!cfg.Lossless && reg.Has(toolGif2webp)`. [`handleGIF`](../../pipeline.go#L575-L601) runs `gifsicle -O3` (plus `--lossy=<N>` and `--colors <N>` unless `-lossless`) and `gif2webp -mixed -quiet` (unless `-lossless`). It performs no frame-count, dimension or transparency inspection on `.gif` inputs, and [`processFile`](../../pipeline.go#L204-L209) explicitly skips `-max-width` resizing for `.gif` (`ext != ".gif"`).
- **Commit rules and Manifest:** [`commitNew`](../../pipeline.go#L658-L672) commits any **Variant** only when its byte size is strictly smaller than `bytesIn`; larger or failed candidates record `bytes_out: 0` and `status: "skipped"`. [`commitAVIF`](../../pipeline.go#L674-L688) adds the secondary rule `status: "skipped-larger-than-webp"` when a WebP Variant exists and `avifSize >= webpSize`. [`collisionErrors`](../../pipeline.go#L134-L169) checks every planned output path from `formatSpecs[ext].targets` before work starts (lowercased for case-insensitive filesystems) so two inputs targeting the same `.mp4` or `.webm` fail cleanly without writes.
- **Dry-run gap:** [`processFile`](../../pipeline.go#L184-L191) currently returns only a single `statusDryRun` entry for the same-format target (not Variants), though `collisionErrors` runs against all planned `targets`.
- **Parallelism:** [`calcParallelism`](../../main.go#L288-L312) gives a single file all CPU cores (`encThreads = cores`) and pins `encThreads = 1` when multiple file workers run in parallel (`workers > 1`). An `ffmpeg` Lane can honour this directly via `-threads <encThreads>` to avoid CPU oversubscription.
- **Optional tools and `missing_tools`:** [`registry.go`](../../registry.go#L39-L49) lists 18 tools in `catalogueOrder`, of which six are `coreTools`. [`MissingFor`](../../registry.go#L261-L270) reports only missing core tools plus Mode-specific tools (`cjxl` under `-lossless`; `ssimulacra2`/`dssim` under `-perceptual`). Missing optional tools (`gif2webp`, `svgo`, `vipsthumbnail`) degrade silently by skipping their Lanes.

---

## Browser support and `<img>`-v-`<video>` impact

### Verified browser codec support

| Format and codec | Chrome / Edge | Firefox | Safari (macOS) | Safari (iOS / iPadOS) | Alpha transparency |
|---|---|---|---|---|---|
| **MP4 – H.264 (`yuv420p`)** | Supported | Supported (via OS codecs) | Supported | Supported | None (flattens to opaque matte) |
| **WebM – VP9 (`yuv420p`)** | Supported | Supported | Supported since Safari 14.1 | Supported since Safari 17.4 | Supported in Chrome/Edge/Firefox; **not supported in Safari** |
| **WebM – VP9 alpha (`yuva420p`)** | Supported | Supported | Plays without alpha (opaque fallback) | Plays without alpha (opaque fallback) | Chromium and Gecko only; tracked in WebKit Bug 275908 |
| **MP4/WebM – AV1** | Supported | Supported | Hardware-decode devices only (M3+) | Hardware-decode devices only (iPhone 15 Pro / 16+) | No standard cross-browser web video alpha |

Primary sources:

- **H.264 (`yuv420p`) and VP9 compatibility:** [MDN Web video codec guide](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs) (`mdn/content` `video_codecs/index.md`, lines 739–747 and 1726–1814) confirms H.264 is supported across Chrome, Edge, Firefox, Opera and Safari, and states for VP9: "All versions of Chrome, Edge, Firefox, Opera, and Safari. However, Safari does not support alpha transparency."
- **Safari WebM timeline:** [WebKit Features in Safari 14.1](https://webkit.org/blog/11648/new-webkit-features-in-safari-14-1/) added WebM container support (VP8/VP9) on macOS; [WebKit Features in Safari 17.4](https://webkit.org/blog/15063/webkit-features-in-safari-17-4/) added WebM (VP8/VP9) to iOS, iPadOS and visionOS (previously restricted to WebRTC on iOS). Safari 17.4 also prioritises hardware-decoded `<source>` candidates over software-decoded ones.
- **Safari VP9 alpha gap:** Open WebKit issue [Bug 275908 – VP9 with transparency plays back incorrectly](https://bugs.webkit.org/show_bug.cgi?id=275908) and [MDN video codecs](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs) confirm Safari still lacks reliable VP9 alpha compositing. Cross-browser transparent `<video>` on the web requires pairing WebM VP9 alpha with Apple HEVC with Alpha (`.mov`/`.mp4` `hvc1`), which FFmpeg's software encoders cannot generate cleanly without macOS VideoToolbox (`hevc_videotoolbox -alpha_quality`).
- **AV1 hardware restriction in Safari:** [MDN video codecs](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs) (`video_codecs/index.md`, lines 485 and 590) documents that Safari supports AV1 only on devices with hardware AV1 decoders (M3 Macs and later, iPhone 15 Pro, iPhone 16 and later).

### Why `<img>`-v-`<video>` changes the opt-in decision

Every existing `picrunch` **Variant** (`.webp`, `.avif`, `.jxl`) is an image format usable inside `<picture><source>` or `<img src>`, and even animated `.webp` from `gif2webp` works inside `<img src="anim.webp">` across modern browsers.

Video outputs do not share that property:

- Only Safari supports loading H.264 MP4 inside an HTML `<img>` element, introduced in Safari 11.1 ([WebKit, Safari 11.1](https://webkit.org/blog/8289/new-webkit-features-in-safari-11-1/); [MDN Image file type and format guide](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Image_types)).
- Chrome and Firefox do not decode MP4 or WebM inside `<img>`. Replacing an animated GIF cross-browser requires rewriting the HTML markup to a `<video>` element with four attributes:

```html
<video autoplay loop muted playsinline>
  <source src="anim.webm" type="video/webm">
  <source src="anim.mp4" type="video/mp4">
</video>
```

Per [MDN `<video>`](https://developer.mozilla.org/en-US/docs/Web/HTML/Reference/Elements/video), `muted` is required for `autoplay` to pass browser autoplay policies, and `playsinline` is required on iOS Safari to stop playback jumping to fullscreen. In addition, `<video>` cannot be used in CSS `background-image`, Markdown `![](...)`, RSS feeds or most email clients.

**Practical implication for triage:** emitting `.mp4`/`.webm` automatically on every `picrunch dir/` run whenever `ffmpeg` is on `PATH` would write files that callers with `<img>` or Markdown templates cannot drop in, and would inflate `bytes_out_total` in the Manifest whenever users do not intend to switch to `<video>`. An explicit opt-in flag avoids surprising existing workflows.

---

## Codec and FFmpeg flag analysis

### MP4 (H.264 via `libx264`)

Recommended baseline command shape (verified against [FFmpeg H.264 Encoding Guide](https://trac.ffmpeg.org/wiki/Encode/H.264), [`doc/ffmpeg.texi`](https://github.com/FFmpeg/FFmpeg/blob/master/doc/ffmpeg.texi) and [`doc/muxers.texi`](https://github.com/FFmpeg/FFmpeg/blob/master/doc/muxers.texi)):

```bash
ffmpeg -v error -y -i input.gif \
  -an -sn -dn \
  -c:v libx264 -pix_fmt yuv420p \
  -crf 23 -preset medium \
  -fps_mode passthrough \
  -movflags +faststart \
  -threads <encThreads> \
  output.mp4
```

Key flag verifications:

- **`-pix_fmt yuv420p`:** required for broad browser, QuickTime and mobile hardware-decoder compatibility. Without it, `libx264` converts RGB GIF frames to `yuv444p` (`High 4:4:4 Predictive`), which Safari and many mobile hardware decoders reject ([FFmpeg H.264 guide](https://trac.ffmpeg.org/wiki/Encode/H.264)).
- **`-movflags +faststart`:** runs a second muxing pass to relocate the MP4 `moov` index atom to the start of the file so browsers begin playback before the full file downloads ([`doc/muxers.texi`](https://github.com/FFmpeg/FFmpeg/blob/master/doc/muxers.texi), `@item faststart`).
- **`-crf` and `-preset`:** `libx264` CRF spans `0–51` (8-bit), default `23`; `+6` roughly halves bitrate, `-6` roughly doubles it ([FFmpeg H.264 guide](https://trac.ffmpeg.org/wiki/Encode/H.264)). Practical web defaults for GIF replacement are CRF `23–26` (23 is the `libx264` default; 24–26 trims more bytes on photographic GIFs). `-preset medium` (or `fast`) fits default fast Mode; `-preset slow` or `veryslow` fits `-max` Mode.
- **`-profile:v`:** the FFmpeg H.264 guide advises omitting `-profile:v` unless targeting obsolete Baseline/Main-only hardware, because `-pix_fmt yuv420p` lets `libx264` select the High profile automatically without restricting CABAC or 8x8 transforms.
- **`-an -sn -dn`:** strips audio, subtitle and data streams (GIFs have none, so this keeps muxing strictly video-only and guarantees no silent audio track trips autoplay policies).
- **`-fps_mode passthrough` (or `vfr`):** replaces deprecated `-vsync` ([`doc/ffmpeg.texi`](https://github.com/FFmpeg/FFmpeg/blob/master/doc/ffmpeg.texi), `@item -fps_mode`). Preserves variable GIF frame delays instead of letting the MP4 muxer force constant frame rate (`cfr`) and duplicate frames. Note: `-fps_mode` was introduced in FFmpeg 5.1 (July 2022); all current distro packages (Debian trixie ships FFmpeg 7.1.6; Homebrew and Scoop ship 9.1) support it.

### WebM (VP9 via `libvpx-vp9`)

Recommended baseline command shape (verified against [FFmpeg VP9 Encoding Guide](https://trac.ffmpeg.org/wiki/Encode/VP9) and [`libavcodec/libvpxenc.c`](https://github.com/FFmpeg/FFmpeg/blob/master/libavcodec/libvpxenc.c)):

```bash
# Single-pass Constant Quality (fast Mode; opaque GIF)
ffmpeg -v error -y -i input.gif \
  -an -sn -dn \
  -c:v libvpx-vp9 -b:v 0 -crf 32 \
  -pix_fmt yuv420p \
  -row-mt 1 -cpu-used 2 \
  -fps_mode passthrough \
  -threads <encThreads> \
  output.webm
```

Key flag verifications:

- **`-b:v 0 -crf <N>`:** in `libvpx-vp9`, `-b:v 0` is **mandatory** to activate Constant Quality (CQ) mode. Omitting `-b:v 0` falls back to Constrained Quality capped at FFmpeg's low default bitrate, producing poor quality ([FFmpeg VP9 guide](https://trac.ffmpeg.org/wiki/Encode/VP9)). VP9 CRF spans `0–63`; recommended values are `15–35` (`30–34` is a typical web default for GIF-sized clips).
- **`-row-mt 1`:** enables row-based multithreading (supported since libvpx 1.7.0 / FFmpeg 3.4) so `-threads` scales across cores without quality loss ([FFmpeg VP9 guide](https://trac.ffmpeg.org/wiki/Encode/VP9)).
- **`-cpu-used` (alias `-speed`):** under default `-deadline good`, valid values are `0–5` (default `0`, slowest). The FFmpeg VP9 guide notes `1` or `2` gives major speedups over `0` with small quality cost; `2`–`4` fits default fast Mode and `0` or `1` fits `-max` Mode.
- **One-pass v two-pass:** the [FFmpeg VP9 guide](https://trac.ffmpeg.org/wiki/Encode/VP9) recommends **two-pass Constant Quality** (`-pass 1 -passlogfile <tmp> -f null <os.DevNull>` followed by `-pass 2`) because `libvpx-vp9` enables several compression features (including `auto-alt-ref` lookahead) only in two-pass mode. Running one-pass in default Mode and two-pass in `-max` Mode maps cleanly to `picrunch`'s fast-v-`-max` split (`os.DevNull` works on both POSIX `/dev/null` and Windows `NUL`, with `-passlogfile` pointed inside `task.tmpDir` so parallel workers never clobber each other's `ffmpeg2pass-0.log`).
- **Alpha channel (`-pix_fmt yuva420p -auto-alt-ref 0`):** see [Transparency and alpha](#transparency-and-alpha) below for exact `libvpxenc.c` and `matroskaenc.c` behaviour.

### Brief note on AV1 (`libsvtav1` and `libaom-av1`)

AV1 is poor value for v1 GIF-to-video:

- **`libsvtav1`** does not accept single-stream `yuva420p` alpha input ([FFmpeg AV1 guide](https://trac.ffmpeg.org/wiki/Encode/AV1), [`doc/encoders.texi`](https://github.com/FFmpeg/FFmpeg/blob/master/doc/encoders.texi)).
- **`libaom-av1`** is much slower than `libx264` and `libvpx-vp9` (default `-cpu-used 1`) and has no single-track WebM alpha convention supported by browsers.
- **Browser reach:** Safari restricts AV1 playback to hardware-capable devices (M3+ Macs, iPhone 15 Pro, iPhone 16+), whereas VP9 and H.264 play on every modern browser ([MDN video codecs](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs)).

### Interaction with `picrunch` Modes

| Mode / flag | Proposed interaction | Technical rationale |
|---|---|---|
| **Default (fast)** | One-pass `libx264` (`-preset medium` or `fast`, CRF 23–25); one-pass `libvpx-vp9` (`-cpu-used 2` or `3`, CRF 32) | Keeps per-file latency reasonable alongside `gifsicle` and `gif2webp`. |
| **`-max`** | Slower `libx264` (`-preset slow` or `veryslow`, same CRF); two-pass `libvpx-vp9` (`-cpu-used 0` or `1`, same CRF) | Follows `GLOSSARY.md` (`-max` trades CPU time for smaller files without lowering perceptual quality). |
| **`-perceptual`** | Keep fixed CRF presets (no binary search in v1), or document that `-perceptual` covers still JPEG/WebP/AVIF only | [`perceptual.go`](../../perceptual.go#L15-L105) scores one `ref.png` with still-image metrics (`ssimulacra2`/`dssim`), not multi-frame video streams. |
| **`-lossless`** | **Skip video Variants completely** (or reject combining `-lossless` with an explicit GIF-to-video flag as a usage error, matching `-gif-lossy` at [`main.go`](../../main.go#L107-L110)) | Verified: RGB→`yuv420p` is lossy; H.264 `-crf 0` requires `High 4:4:4 Predictive` (`x264` [`common/base.c:761-765`](https://code.videolan.org/videolan/x264/-/blob/master/common/base.c#L761-L765)) which browsers do not decode; VP9 `-lossless 1` in `gbrp` (Profile 1) is unsupported in browsers and larger than lossless GIF/WebP ([MDN video codecs](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs)). |
| **`-dry-run`** | Collision preflight covers planned `.mp4`/`.webm` targets via `formatSpecs[".gif"].targets` | Same mechanism as `.webp`/`.avif` today ([`pipeline.go`](../../pipeline.go#L134-L169)). |

---

## GIF quirks and edge cases

### Odd dimensions (`yuv420p` divisibility requirement)

4:2:0 chroma subsampling halves both chroma axes, so `libx264` rejects odd width or height with `width not divisible by 2` / `height not divisible by 2` ([`x264` `encoder/encoder.c`, lines 521–529](https://code.videolan.org/videolan/x264/-/blob/master/encoder/encoder.c#L521-L529)). `libvpx-vp9` can encode odd dimensions in the VP9 bitstream, though even dimensions avoid edge-case cropping bugs in some hardware decoders.

Three FFmpeg video filter strategies handle odd dimensions (applied only when `width%2 != 0 || height%2 != 0`, leaving even-dimension GIFs untouched):

| Filter | Pixel effect | Distortion / artefacts |
|---|---|---|
| **`crop=iw-mod(iw\,2):ih-mod(ih\,2):0:0`** | Trims 1px from right and/or bottom edge | Zero resampling of surviving pixels; loses 1px border (noticeable only on tiny UI icons with 1px borders). |
| **`pad=ceil(iw/2)*2:ceil(ih/2)*2:0:0:<color>`** | Adds 1px border on right and/or bottom | Preserves all original pixels with zero resampling; introduces a visible 1px coloured line unless matched to page background. |
| **`scale=trunc(iw/2)*2:trunc(ih/2)*2`** (or `ceil`) | Resamples full frame to even dimensions | Preserves full frame content; introduces minor softness from resampling and a slight aspect-ratio change on very small GIFs. |

Note that `pad` on a transparent WebM (`yuva420p`) can pad with transparent pixels (`0x00000000`), whereas `pad` on an opaque MP4 (`yuv420p`) must pick an opaque border colour.

### Transparency and alpha

Inspecting FFmpeg's primary source reveals two critical details that secondary guides often get wrong:

1. **H.264 MP4 flattens GIF transparency to solid white by default.** In [`libavcodec/gifdec.c`, lines 33–37, 174–182 and 540–543](https://github.com/FFmpeg/FFmpeg/blob/master/libavcodec/gifdec.c#L33-L37), FFmpeg's GIF decoder outputs `AV_PIX_FMT_RGB32` (BGRA) and intentionally fills transparent pixels with `GIF_TRANSPARENT_COLOR = 0x00ffffff` ("transparent white" – comment: "It is much better to have white background instead of black when gif image converted to format which not support transparency"), overridable via the decoder option `-trans_color`. When `-pix_fmt yuv420p` strips the alpha channel, transparent pixels become **solid white (`#ffffff`)** unless a matte colour is explicitly composited or passed via `-trans_color`. On dark-mode pages or coloured hero banners, an unexpected white rectangle around a transparent sticker GIF is visually broken.
2. **WebM VP9 alpha works natively in FFmpeg, with a subtle `-auto-alt-ref 0` detail:**
   - In [`libavcodec/libvpxenc.c`, lines 1055–1064, 1257–1265 and 1439–1449](https://github.com/FFmpeg/FFmpeg/blob/master/libavcodec/libvpxenc.c#L1055-L1064), selecting `-pix_fmt yuva420p` sets `ctx->is_alpha = 1`, initialises a second `vpx_codec_ctx` (`ctx->encoder_alpha`), and attaches encoded alpha packets as `AV_PKT_DATA_MATROSKA_BLOCKADDITIONAL` side data (matching the [WebM Container Guidelines `AlphaMode` specification](https://www.webmproject.org/docs/container/)).
   - In [`libavformat/matroskaenc.c`, lines 1791–1796 and 1825–1826](https://github.com/FFmpeg/FFmpeg/blob/master/libavformat/matroskaenc.c#L1791-L1796), the WebM/Matroska muxer detects `AV_PIX_FMT_FLAG_ALPHA` and automatically writes `MATROSKA_ID_VIDEOALPHAMODE = 1` – no manual `-metadata:s:v:0 alpha_mode="1"` hack is required on modern FFmpeg.
   - **Exact `-auto-alt-ref 0` status:** [`libavcodec/libvpxenc.c`, lines 1284–1286](https://github.com/FFmpeg/FFmpeg/blob/master/libavcodec/libvpxenc.c#L1284-L1286) returns `AVERROR(EINVAL)` ("Transparency encoding with auto_alt_ref does not work") specifically for **VP8** (`AV_CODEC_ID_VP8`), not VP9. For **VP9**, however, [`libvpxenc.c`, lines 506–514 and 1947–1964](https://github.com/FFmpeg/FFmpeg/blob/master/libavcodec/libvpxenc.c#L1947-L1964) drives `encoder` and `encoder_alpha` as two independent `libvpx` instances and pairs their output queues strictly one-to-one. Passing `-auto-alt-ref 0` whenever encoding `yuva420p` guarantees zero alt-ref lookahead divergence between colour and alpha queues (and remains safe across older FFmpeg/libvpx builds).
   - **Browser caveat remains:** even a spec-compliant `yuva420p` WebM renders **opaque in Safari** ([MDN video codecs](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs); [WebKit Bug 275908](https://bugs.webkit.org/show_bug.cgi?id=275908)).

### Single-frame (static) GIF detection in Go stdlib

Converting a one-frame static GIF to `.mp4` or `.webm` produces a useless single-frame video file whose container overhead usually exceeds the GIF (or static WebP) anyway.

Go's standard library `image/gif` package (`go doc image/gif.DecodeAll`, `go doc image/gif.DecodeConfig`) handles preflight inspection in-process with zero external dependencies:

- Call `gif.DecodeConfig` first to check logical screen `Width` and `Height` before allocating frame buffers (as Go's `DecodeAll` documentation advises for untrusted inputs).
- Call `gif.DecodeAll` and inspect:
  - **Animation:** `len(g.Image) > 1` (skip video encoding when `<= 1`).
  - **Odd dimensions:** `g.Config.Width%2 != 0 || g.Config.Height%2 != 0` (from logical screen dimensions, or `g.Image[0].Bounds()` if zero).
  - **Actual transparency:** check whether any palette entry has `a < 0xff` *and* whether any frame pixel uses that transparent index (or whether a frame's sub-rectangle leaves uncovered canvas area with `DisposalBackground` and transparency). Checking pixel usage rather than palette headers alone avoids misclassifying opaque GIFs that merely declare an unused transparent index.
  - **Loop count:** `g.LoopCount` (`0` = infinite loop, `-1` = play once, `> 0` = finite repeat `LoopCount+1` times).

### Variable frame delays, disposal methods and loop counts

- **Variable frame delays:** [`libavformat/gifdec.c`, lines 67–71, 169–171, 225 and 272–275](https://github.com/FFmpeg/FFmpeg/blob/master/libavformat/gifdec.c#L67-L71) sets the GIF stream timebase to `1/100`s, treats delays `< min_delay` (default `2` centiseconds, ie 20ms) as invalid and replaces `0` delay with `default_delay` (`10` centiseconds = 100ms), closely matching browser GIF clamping. Using `-fps_mode passthrough` (or `vfr`) preserves variable per-frame timestamps into both MP4 and WebM, both of which support VFR ([MDN video codecs](https://developer.mozilla.org/en-US/docs/Web/Media/Guides/Formats/Video_codecs)).
- **Disposal methods:** [`libavcodec/gifdec.c`, lines 217–236](https://github.com/FFmpeg/FFmpeg/blob/master/libavcodec/gifdec.c#L217-L236) composes `GCE_DISPOSAL_NONE`, `GCE_DISPOSAL_BACKGROUND` and `GCE_DISPOSAL_RESTORE` during decoding into complete RGBA frames before scaling and encoding.
- **Loop count loss:** [`libavformat/gifdec.c`, line 275](https://github.com/FFmpeg/FFmpeg/blob/master/libavformat/gifdec.c#L275) defaults `ignore_loop = 1`, so `ffmpeg` decodes one cycle of the animation and stops. MP4 and WebM have no browser-honoured infinite-loop flag; looping is controlled solely by the HTML `<video loop>` attribute. A finite-loop GIF (`LoopCount != 0`) cannot carry its repeat count into MP4/WebM metadata.

---

## Distribution and tool Catalogue analysis

### Upstream and third-party prebuilt audit (checked 25 December 2026)

The FFmpeg project publishes **source tarballs only** (`ffmpeg-9.1.tar.xz`) at [ffmpeg.org/download.html](https://ffmpeg.org/download.html). Every prebuilt binary linked from that page is produced by independent third-party builders:

| Provider | Platforms covered (of `picrunch`'s 5) | Versioning / API | Checksums | Archive format and sizes | Licence (with `libx264`) | Fit with `toolmanager.go` |
|---|---|---|---|---|---|---|
| **Upstream `ffmpeg.org`** | 0/5 (source only) | SemVer releases (`9.1`) | GPG / source only | Source `.tar.xz` | LGPL v2.1+ (or GPL v2+ with `--enable-gpl`) | Fails ADR 0001 official-prebuilt criterion |
| **[`BtbN/FFmpeg-Builds`](https://github.com/BtbN/FFmpeg-Builds/releases)** | 3/5 (`linux/amd64`, `linux/arm64`, `windows/amd64`) – **no macOS** | Rolling `latest` tag + dated `autobuild-YYYY-MM-DD-HH-MM` tags | `checksums.sha256` | Linux `.tar.xz` (52–63MiB); Windows `.zip` (189–198MiB) | GPL (`-gpl`) needed for `libx264`; `-lgpl` omits `libx264` | Linux `.tar.xz` unsupported in `extractWanted`; 198MiB Windows zip read wholly into RAM (`io.ReadAll`) |
| **[`gyan.dev`](https://www.gyan.dev/ffmpeg/builds/) / [`GyanD/codexffmpeg`](https://github.com/GyanD/codexffmpeg/releases)** | 1/5 (`windows/amd64` only) | Pinned SemVer GitHub releases (`9.1`) | `.sha256` | Essentials `.zip` 113.9MiB (`.7z` 35.0MiB); Full `.zip` 252.0MiB (`.7z` 72.0MiB) | GPL-3.0-or-later | `.zip` extractable, but 114MiB in-memory download for 1/5 platforms |
| **[`evermeet.cx/ffmpeg/`](https://evermeet.cx/ffmpeg/)** | 1/5 (`darwin/amd64` only) – [refuses Apple Silicon](https://evermeet.cx/ffmpeg/apple-silicon-arm) | Release (`9.1`) + snapshots + JSON info API | `.sig` (PGP) | `.zip` 25.3MiB, `.7z` | GPL | Intel macOS only; no arm64 |
| **[`ffmpeg.martin-riedl.de`](https://ffmpeg.martin-riedl.de/)** | 4/5 listed (`darwin/amd64`, `darwin/arm64`, `linux/amd64`, `linux/arm64`) – **no Windows** | Release (`9.1`) + snapshots; custom URLs | `.sha256` | `.zip` 27.3–32.0MiB (`macos/amd64` redirect returned HTTP 404 on 25 December 2026) | GPL v3 (`--enable-gpl --enable-version3`) | No Windows; custom non-GitHub endpoints; `macos/amd64` redirect broken |
| **`osxexperts.net`** | 0/5 (unreachable) | N/A | N/A | DNS resolution failed on 25 December 2026 | N/A | Unreliable / dead |
| **[`eugeneware/ffmpeg-static`](https://github.com/eugeneware/ffmpeg-static/releases)** | 5/5 (bare binaries) | GitHub releases, **stale at `b6.1.1`** (November 2025, three majors behind `9.1`) | None in release assets | `.gz` bare binaries (18.4–28.2MiB); uncompressed 43.5–79.0MiB | GPL v3 | Third-party aggregator of other third-party builds; lags upstream by years |

### Licensing note (`libx264` requires GPL)

Per [FFmpeg `LICENSE.md`, lines 84–98](https://github.com/FFmpeg/FFmpeg/blob/master/LICENSE.md), `libx264` is licensed under **GPL v2+** and requires configuring FFmpeg with `--enable-gpl`, upgrading the compiled `ffmpeg` binary to GPL v2+ (or GPL v3+ when combined with `--enable-version3` libraries). LGPL builds (`-lgpl` on `BtbN`) cannot ship `libx264` (they would be restricted to VP9 or `libopenh264`, which has significantly worse compression efficiency than `libx264`). Invoking a user's system-installed `ffmpeg` as an external subprocess via `exec.Command` avoids any licence-compatibility or redistribution burden for `picrunch`.

### Why system-`PATH`-only fits `picrunch`'s Catalogue rules

Comparing downloadable Catalogue integration with system-`PATH`-only (the `svgo` and `magick` precedent):

- **ADR 0001 provenance rule:** [ADR 0001](../adr/0001-downloadable-tool-catalogue.md#L168-L176) rejected `garyzyg/mozjpeg-windows` specifically because it is third-party repackaging rather than an official upstream asset. `ffmpeg` has no official upstream binaries on any platform; wiring three separate third-party hosts (`BtbN` + `martin-riedl.de` + `gyan.dev`) would introduce the exact third-party maintenance surface ADR 0001 avoided.
- **Size and extractor constraints:** [`toolmanager.go`](../../toolmanager.go#L905-L999) buffers entire archives in memory (`io.ReadAll`) and extracts `zip`, `tar.gz`, `tar.bz2`, `tar.lz` and `.deb` (not standalone `.tar.xz` or `.7z`). [ADR 0003](../adr/0003-pure-go-archive-decompression.md#L15) already excluded `magick` as undownloadable because its portable archives are ~40MB and Windows uses `.7z`; `ffmpeg` archives are two to five times larger on Windows (114–198MiB `.zip`).
- **WASM infeasibility:** compiling FFmpeg + `libx264` + `libvpx` to single-threaded `wasm32-wasip1` under `wazy` is impractical for the same reasons `vipsthumbnail` and `magick` were placed out of scope in [ADR 0002](../adr/0002-wasm-baseline-toolset.md#L64-L68) – huge C/assembly build graph, tens of megabytes per module and unacceptable single-threaded video encode times.
- **Universal package-manager coverage:** unlike `ect` or MozJPEG `cjpeg`, `ffmpeg` has first-class, current packages on every target OS (verified 25 December 2026):
  - **Linux (Debian/Ubuntu):** `sudo apt install ffmpeg` (Debian trixie ships `7:7.1.6-0+deb13u1`).
  - **macOS (Homebrew):** `brew install ffmpeg` (Homebrew core ships `9.1`, `GPL-3.0-or-later`).
  - **Windows (Scoop first, winget second per ADR 0001):** `scoop install ffmpeg` (Scoop Main ships `9.1` from `GyanD/codexffmpeg`) or `winget install Gyan.FFmpeg`.

---

## Open product decisions for `/grill-with-docs`

The technical facts above narrow the design space, leaving six product decisions to settle before writing a spec:

1. **Opt-in flag v always-on when `ffmpeg` is present:** emitting MP4 or WebM by default creates files that cannot replace `<img>` in Chrome or Firefox and adds bytes to Manifest totals unless callers switch to `<video>`. Making video output opt-in (eg `-gif-video=mp4|webm|both` or a boolean flag) protects existing `<img>` users at the cost of an extra flag when video is wanted. Which default and CLI surface do we want?
2. **MP4 only, WebM only, or both (and size gating between them):** if a user asks for both MP4 and WebM to populate `<video><source>`, should WebM be dropped whenever `webm >= mp4` (mirroring `commitAVIF`'s `skipped-larger-than-webp` rule), or should both commit independently whenever each is strictly smaller than the source GIF?
3. **Policy for transparent animated GIFs:** MP4 H.264 cannot store alpha (FFmpeg flattens transparency to solid white `#ffffff`), and Safari does not composite VP9 alpha in WebM. When an animated GIF has transparent pixels, should `picrunch` skip MP4 and emit WebM `yuva420p` only, skip all video Variants for transparent GIFs (relying on `gifsicle` + `gif2webp`, which preserve alpha everywhere), or offer an explicit background matte colour for MP4?
4. **Policy for odd-dimension GIFs under H.264 `yuv420p`:** `libx264` refuses odd widths or heights. Should `picrunch` crop 1px (no resampling, loses 1 edge pixel), pad 1px (no resampling, adds a 1px coloured border), scale to even dimensions (keeps full content, resamples all pixels), or skip MP4 for odd-dimension GIFs?
5. **Quality presets and `-max` / `-perceptual` / `-lossless` behaviour:** are fixed CRF presets (eg `libx264` CRF 23–25, `libvpx-vp9` CRF 32, with one-pass VP9 in fast Mode and two-pass VP9 + slower x264 preset in `-max`) acceptable for v1 while leaving `-perceptual` unchanged on still images? And should combining `-lossless` with an explicit GIF-to-video flag fail with exit 1 (matching `-lossless` + `-gif-lossy` at [`main.go`](../../main.go#L107-L110)) or silently skip video?
6. **Catalogue entry scope:** confirm adding `ffmpeg` to `catalogueOrder` and `doctor` as a system-`PATH`-only optional tool (reporting `apt`/`brew`/`scoop`/`winget` fallbacks in `picrunch install`, never failing core checks when absent), rather than wiring third-party downloads.
