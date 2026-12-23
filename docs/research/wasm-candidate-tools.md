# WASI Preview 1 (`wasm32-wasip1`) Build Feasibility: 7 Deferred WASM Candidate Tools

Research report evaluating the 7 follow-up WASM candidate tools deferred in [ADR 0002](../adr/0002-wasm-baseline-toolset.md#follow-up-wasm-tools-deferred-add-later-on-the-same-pipeline) against `picrunch`'s embedded [`wazero`](https://github.com/tetratelabs/wazero) WASI Preview 1 runtime and reproducible CI pipeline ([`.github/workflows/wasi.yml`](../../.github/workflows/wasi.yml)).

## Target Runtime & Toolchain Constraints

Every candidate must satisfy the constraints established by the initial 4-tool baseline (`cjpeg`, `jpegtran`, `pngquant`, `avifenc`) in [ADR 0002](../adr/0002-wasm-baseline-toolset.md) and [`.github/workflows/wasi.yml`](../../.github/workflows/wasi.yml):

- **Runtime**: `wazero` WASI Preview 1 (`wasi_snapshot_preview1`) in [`wasm.go`](../../wasm.go).
- **Toolchains**: `wasi-sdk` 35.0 (`wasi-sdk-p1.cmake`), CMake 3.31.9, Rust 1.100.1 (`wasm32-wasip1` target).
- **Single-threaded only**: `wazero` has no WASI threads (`pthreads` / `std::thread::spawn` fail at compile or runtime).
- **No WebAssembly exception handling**: `wazero` does not implement the Wasm EH proposal; `wasi-libc`'s `<setjmp.h>` refuses to compile without it, and `wasi-sdk` defaults to `-fno-exceptions`. Any `setjmp`/`longjmp` (e.g. `libpng`, `libjpeg`, `aom`) or C++ `try`/`catch`/`throw` must be disabled or patched to non-zero `exit(1)`.
- **Filesystem sandbox**: [`wasm.go`](../../wasm.go) mounts only directories referenced by argv paths (inputs read-only at `/src…`, outputs read-write at `/tmp…`). No host `PATH`, no `/bin/sh`, no `fork`/`exec`/`popen`.
- **Stack size**: Default Wasm stack is small; deep recursion/search codecs may require `-Wl,-z,stack-size=16777216` (as `avifenc.wasm` does).

---

## Comparison Matrix

| Tool | Upstream & Latest Stable | Lang / Build | Missing Native Prebuilts (`toolmanager.go`) | Threading | `setjmp` / C++ EH | POSIX / OS Blockers | `wasm.go` Changes Needed | Difficulty | Wave |
|---|---|---|---|---|---|---|---|---|---|
| **`avifdec`** | [`AOMediaCodec/libavif`](https://github.com/AOMediaCodec/libavif) `v1.4.2` | C / CMake | `linux/arm64`, `darwin/amd64` (2/5) | Built-in `CONFIG_MULTITHREAD=0` | Same `aom` + `libpng` + `libjpeg` setjmp patch already in `wasi.yml` | None (`avifQueryCPUCount` clamps to 1) | None (`positionalOutputTools` already includes `avifdec`) | **Trivial** | **Wave 1** |
| **`dssim`** | [`kornelski/dssim`](https://github.com/kornelski/dssim) `3.4.0` | Rust / Cargo (+ `lcms2` C) | `linux/amd64`, `linux/arm64` (2/5) | `--no-default-features` drops `rayon`; small patch needed for unconditional `std::thread::scope` in `src/main.rs` | None (pure-Rust PNG/JPEG + `lcms2-static` already proven in `pngquant.wasm`) | None | None (RO inputs, stdout score) | **Low** | **Wave 1** |
| **`gifsicle`** | [`kohler/gifsicle`](https://github.com/kohler/gifsicle) `v1.100` | C / Autotools | All 5/5 platforms | Built-in `--disable-threads` | None | `popen()`/`pclose()` in `src/xform.c` (needs 5-line stub for `--color-transform`) | None (`-o` already in `outputFlags`) | **Low** | **Wave 1** |
| **`icotool`** | [`icoutils`](https://cgit.git.savannah.gnu.org/cgit/icoutils.git) `0.32.3` | C / Autotools + Gnulib | All 5/5 platforms | None (single-threaded) | `setjmp(png_jmpbuf)` in `icotool/extract.c` + `libpng` | 2018 Gnulib cross-compile probes; `gettext`/`setlocale` (`--disable-nls`); `io-utils.c` `fork()`/`execvp()` is `#if 0` | None (`-o <dir>` already handled by `outputFlags` + `os.Stat`) | **Medium** | **Wave 2** |
| **`ect`** | [`fhanau/Efficient-Compression-Tool`](https://github.com/fhanau/Efficient-Compression-Tool) `v0.9.5` | C++17 + C / CMake | `linux/amd64`, `linux/arm64` (2/5) | Built-in `-DECT_MULTITHREADING=OFF` (`NOMULTI=1`) | 2 `throw` + 4 `try`/`catch` in `src/optipng/codec.cpp`; `setjmp` in vendored `libpng`/`mozjpeg` | `<utime.h>`/`utime()` in `src/support.cpp`; drop `std::filesystem` via `-DCMAKE_CXX_STANDARD=11` | None (`positionalOutputTools` already includes `ect`) | **Medium** | **Wave 2** |
| **`cjxl`** | [`libjxl/libjxl`](https://github.com/libjxl/libjxl) `v0.13.0` | C++11/17 / CMake | All 5/5 platforms (no stdlib-extractable archive) | Unconditional `jxl_threads` (`std::thread`) in `lib/jxl_threads.cmake` & `cjxl_main.cc` — requires patch | `-fno-exceptions` built in; `setjmp` in `lib/extras/dec/{apng,jpg}.cc` + `libpng`/`libjpeg` | Large dep graph (`highway`, `brotli`, `skcms`); `mmap.cc` has non-Unix fallback | Optional: clamp `--num_threads` in `rewriteSingleThreaded` (already in `positionalOutputTools`) | **High** | **Wave 3** |
| **`ssimulacra2`** | [`libjxl/libjxl`](https://github.com/libjxl/libjxl) `v0.13.0` *(preferred over [`cloudinary/ssimulacra2`](https://github.com/cloudinary/ssimulacra2) `v2.1`)* | C++11/17 / CMake | All 5/5 platforms | Same `jxl_threads` dependency as `cjxl` (in `tools/CMakeLists.txt`) | Same as `cjxl` (`cloudinary` v2.1 also has `try`/`catch` in `exr.cc` + `mmap`) | Same `libjxl` dep graph as `cjxl`; amortised if built in same job | None (RO inputs, stdout score) | **High** | **Wave 3** |

---

## Per-Tool Feasibility Analysis

### 1. `avifdec` (`AOMediaCodec/libavif`)

- **Upstream & Version**: [`AOMediaCodec/libavif`](https://github.com/AOMediaCodec/libavif) `v1.4.2` (published 2026-05-26), C / CMake. Already pinned with SHA-256 verification in [`.github/workflows/wasi.yml`](../../.github/workflows/wasi.yml) alongside `aom` `v3.14.1`, `zlib` `v1.3.2`, `libpng` `v1.6.58`, and `libjpeg-turbo` `3.1.4.1`.
- **Platform Gap & Feature Unlocked**: Missing native prebuilts on `linux/arm64` and `darwin/amd64` ([`toolmanager.go:130-136`](../../toolmanager.go#L130-L136), [`toolmanager.go:182`](../../toolmanager.go#L182)). Unlocks `-perceptual` AVIF quality search on those two platforms ([`perceptual.go:170-182`](../../perceptual.go#L170-L182)).
- **Threading**: `libavif`'s `LocalAom.cmake` and `aom` support `-DCONFIG_MULTITHREAD=0 -DAOM_TARGET_CPU=generic` (already proven in `wasi.yml:500`). `apps/avifdec.c:93,265-266,312` defaults `jobs = -1` and calls `avifQueryCPUCount()`, which in `apps/shared/avifutil.c:477-481` calls `sysconf(_SC_NPROCESSORS_ONLN)` and clamps non-positive results to `1`; with `CONFIG_MULTITHREAD=0`, `aom` executes single-threaded regardless of `decoder->maxThreads`.
- **`setjmp`/`longjmp` & C++ Exceptions**: Pure C (no C++ exceptions). `av1/av1_dx_iface.c:959` in `aom` `v3.14.1` has one `if (setjmp(error->jmp))` guard (no `#include <setjmp.h>` of its own — it gets it via `aom_codec_internal.h`), which is **already matched** by `wasi.yml:469`'s recursive `grep -rl 'setjmp(' ... | xargs sed -i 's/setjmp([^)]*)/0/g'` and `aom_codec.c` `longjmp` → `exit(1)` patch. `apps/shared/avifpng.c` and `apps/shared/avifjpeg.c` are also already patched in `wasi.yml:475-476`.
- **POSIX / OS APIs**: None beyond what `avifenc.wasm` already uses. Check stack size (`-Wl,-z,stack-size=16777216` is safe to keep, though AV1 decoding uses less stack than speed-4 encoding).
- **CLI & `wasm.go` Compatibility**:
  - Invoked as `avifdec <cand> <outPNG>` ([`perceptual.go:180`](../../perceptual.go#L180)).
  - `positionalOutputTools[toolAvifdec] = true` is already set in [`wasm.go:126-128`](../../wasm.go#L126-L128). No `wasm.go` changes needed.
- **Build Strategy**: Add a decoder-only configure/build pass in `wasi.yml`'s `avifenc` job (or sibling `avifdec` job) with `-DAVIF_CODEC_AOM_ENCODE=OFF -DAVIF_CODEC_AOM_DECODE=ON` and `--target avifdec` so `avifenc.wasm` does not bloat with decoder code and `avifdec.wasm` stays small.
- **Difficulty & Wave**: **Trivial — Wave 1.**

---

### 2. `dssim` (`kornelski/dssim`)

- **Upstream & Version**: [`kornelski/dssim`](https://github.com/kornelski/dssim) `3.4.0` (published 2025-03-05), Rust (Edition 2021) / Cargo.
- **Platform Gap & Feature Unlocked**: Missing extractable native prebuilts on `linux/amd64` (upstream only ships a `.deb`, which Go stdlib cannot extract) and `linux/arm64` (no upstream binary) ([`toolmanager.go:230-240`](../../toolmanager.go#L230-L240)). Unlocks `-perceptual` mode on all 5/5 platforms ([`perceptual.go:63,215-239`](../../perceptual.go#L215-L239)).
- **Threading**:
  - `Cargo.toml` defines `default = ["threads", "dssim-core/default", "no-macos-vimage"]` and `threads = ["dep:rayon", "dssim-core/threads"]`. Compiling with `--no-default-features --features no-macos-vimage` cleanly removes `rayon` from both `dssim` and `dssim-core`.
  - **Catch found in primary source**: `src/main.rs:87-127` unconditionally wraps image loading in `std::thread::scope(|scope| { scope.spawn(decode_thread.clone()); scope.spawn(decode_thread); ... })` even when the `threads` feature is disabled. On `wasm32-wasip1`, `std::thread::spawn` panics at runtime (`operation not supported on this platform`).
  - **Fix**: A small ~15-line patch in `src/main.rs` (gating the `std::thread::scope` pipeline behind `#[cfg(feature = "threads")]` and loading `files` sequentially in `#[cfg(not(feature = "threads"))]`).
- **`setjmp`/`longjmp` & C++ Exceptions**: None. Checking `load_image` `3.2.1` on crates.io confirms its default features use pure-Rust `lodepng` (`rust_backend`) for PNG and pure-Rust `jpeg-decoder` (`0.3.1`) for JPEG. Its only C dependency is `lcms2` (`lcms2-static` → `lcms2-sys` `4.2.0`), which `pngquant.wasm` already compiles cleanly to `wasm32-wasip1` in [`wasi.yml:275-277`](../../.github/workflows/wasi.yml#L275-L277).
- **POSIX / OS APIs**: None. Uses `std::env::args`, `std::fs` (via `load_image::load_path`), `getopts`, and `println!`.
- **CLI & `wasm.go` Compatibility**:
  - Invoked as `dssim <refPNG> <dec>` ([`perceptual.go:233`](../../perceptual.go#L233)), writing `<score>\t<path>\n` to stdout.
  - Both arguments are read-only input paths; `wasm.go` mounts their dirs RO and captures stdout. No `wasm.go` changes needed.
- **Difficulty & Wave**: **Low — Wave 1.** Highest user-facing impact per line of CI code (reuses `pngquant`'s Rust + `wasi-sdk` setup and unlocks `-perceptual` everywhere).

---

### 3. `gifsicle` (`kohler/gifsicle`)

- **Upstream & Version**: [`kohler/gifsicle`](https://github.com/kohler/gifsicle) `v1.100` (latest tag; no GitHub Releases), C / Autotools (`configure.ac`, `src/Makefile.am`).
- **Platform Gap & Feature Unlocked**: 0/5 native prebuilts ([`toolmanager.go:212-218`](../../toolmanager.go#L212-L218)). Unlocks GIF optimisation (`-O3` and `-O3 --lossy=30`) on all 5/5 platforms ([`pipeline.go:590-601`](../../pipeline.go#L590-L601)).
- **Threading**: Built-in `--disable-threads` configure flag (`configure.ac:240-260`). All `<pthread.h>` includes and `pthread_mutex_*`/`pthread_create` calls in `src/gifsicle.h:26-29`, `src/kcolor.c`, and `src/xform.c:621-628` are guarded by `#if ENABLE_THREADS`. Also supports `--disable-simd --disable-gifview --disable-gifdiff`.
- **`setjmp`/`longjmp` & C++ Exceptions**: None. Pure C, zero external image-library dependencies (implements its own GIF reader/writer/optimiser).
- **POSIX / OS APIs**:
  - **One compile blocker**: `pipe_color_transformer()` in `src/xform.c:154-215` (used only for the `--color-transform` CLI option, which `picrunch` never invokes) unconditionally calls `popen()` / `pclose()` (lines 195, 206) and `umask()` (line 176). `wasi-libc` does not provide `popen`/`pclose`.
  - **Fix**: Patch `pipe_color_transformer()` at build time to call `error(1, "color transform unsupported in WASI"); return;`.
  - `isatty(fileno(stdin/stdout))` (`src/gifsicle.c:709,1109`) is present in `wasi-libc` (returns `0` for non-TTY descriptors, and `picrunch` always passes `-o <out> <workSrc>`). `mkstemp` is guarded by `HAVE_MKSTEMP` (`configure.ac:130`).
- **CLI & `wasm.go` Compatibility**:
  - Invoked as `gifsicle -O3 [--lossy=30] -o <out> <workSrc>` ([`pipeline.go:590-600`](../../pipeline.go#L590-L600)).
  - `outputFlags["-o"] = true` is already set in [`wasm.go:120-122`](../../wasm.go#L120-L122). No `wasm.go` changes needed.
- **Difficulty & Wave**: **Low — Wave 1.**

---

### 4. `icotool` (`icoutils`)

- **Upstream & Version**: [`icoutils`](https://www.nongnu.org/icoutils/) `0.32.3` (released 2018-03-07; tarball at `https://download-mirror.savannah.gnu.org/releases/icoutils/icoutils-0.32.3.tar.bz2`, git at `https://cgit.git.savannah.gnu.org/cgit/icoutils.git`), C / Autotools + Gnulib.
- **Platform Gap & Feature Unlocked**: 0/5 native prebuilts ([`toolmanager.go:241-247`](../../toolmanager.go#L241-L247)). Unlocks BMP-frame extraction from `.ico` files on all 5/5 platforms (removing the `magick` fallback requirement; [`ico.go:93-108`](../../ico.go#L93-L108)).
- **Threading**: None. Strictly single-threaded.
- **`setjmp`/`longjmp` & C++ Exceptions**:
  - Pure C (no C++ exceptions).
  - Depends on `libpng` (`configure.ac:100-116`) and calls `if (setjmp(png_jmpbuf(png_ptr)))` at `icotool/extract.c:486`. Requires the same `PNG_SETJMP_NOT_SUPPORTED` + `pnglibconf.h` strip + `if (0)` rewrite used for `libavif`/`pngquant` in `wasi.yml`.
- **POSIX / OS APIs**:
  - `common/io-utils.c:201-211` contains `fork()`/`execvp()`, **but** that entire `backticks()` function is already wrapped in `#if 0` (line 188).
  - `icotool/main.c:255-259` calls `setlocale()`, `bindtextdomain()`, and `textdomain()` (gettext/NLS); passing `--disable-nls` stubs `gettext()`, or the 3 locale/domain calls can be guarded/dropped.
  - **Main friction**: `icoutils` `0.32.3` bundles a 2018 snapshot of Gnulib (`lib/libgnu.a`: `dup2.c`, `lstat.c`, `gettimeofday.c`, `getopt.c`, `error.c`, etc.). Cross-compiling 2018 Autoconf + Gnulib probes against `wasi-sdk` 35.0 often trips on missing POSIX syscalls (`dup2`, `fork` probe `AC_FUNC_FORK`, `sys/wait.h`). Because `icotool` itself is only 5 C files (`create.c`, `extract.c`, `main.c`, `palette.c`, `win32-endian.c` in `icotool/Makefile.am`) plus ~7 small helpers from `common/`, compiling them directly with `wasi-sdk` `clang` + a minimal `config.h` against pinned `libpng`+`zlib` is likely cleaner and more maintainable than fighting 2018 Gnulib.
- **CLI & `wasm.go` Compatibility**:
  - Invoked as `icotool -x -o <frameDir> <singlePath>` ([`ico.go:101`](../../ico.go#L101)), where `singlePath` is `filepath.Join(frameDir, "single.ico")` and `frameDir` already exists on disk.
  - [`wasm.go:121,173-176`](../../wasm.go#L173-L176) marks `frameDir` as an output (via `-o` in `outputFlags`), detects `st.IsDir() == true`, mounts `frameDir` read-write at `/tmp`, and rewrites `singlePath` to `/tmp/single.ico`. No `wasm.go` changes needed.
- **Difficulty & Wave**: **Medium — Wave 2.**

---

### 5. `ect` (`fhanau/Efficient-Compression-Tool`)

- **Upstream & Version**: [`fhanau/Efficient-Compression-Tool`](https://github.com/fhanau/Efficient-Compression-Tool) `v0.9.5` (published 2024-01-08), C++17 + C / CMake. Uses two git submodules (`src/libpng` and `src/mozjpeg`, per `.gitmodules`) plus vendored `leanify`, `lodepng`, `miniz`, `optipng`, `zlib`, `zopfli`.
- **Platform Gap & Feature Unlocked**: Missing native prebuilts on `linux/amd64` and `linux/arm64` ([`toolmanager.go:167-177`](../../toolmanager.go#L167-L177)). Unlocks `-max` PNG/JPEG squeezing (`ect -9 -strip -quiet`) on Linux ([`pipeline.go:252-270,478,511,528`](../../pipeline.go#L252-L270)).
- **Threading**: Built-in `-DECT_MULTITHREADING=OFF` (`src/CMakeLists.txt:116,143-146`), which defines `NOMULTI=1` and compiles out `<thread>`, `std::thread`, and `--mt-deflate`/`--mt-file` (`src/main.cpp:13-15,592,651`, `src/threadLocal.h:9`).
- **`setjmp`/`longjmp` & C++ Exceptions**:
  - **C++ exceptions**: Only one file in the entire repository uses C++ EH: `src/optipng/codec.cpp` has 2 `throw message;` statements (lines 115, 124) and 4 `try`/`catch (const char* err_msg)` blocks (lines 489–686). Under `wasi-sdk` (`-fno-exceptions`), these must be patched (e.g. `throw message;` → `fprintf(stderr, "%s\n", message); exit(1);` and removing the `try`/`catch` wrappers).
  - **`setjmp`/`longjmp`**: Vendored `src/libpng` and `src/mozjpeg` require `-DPNG_SETJMP_NOT_SUPPORTED` / `pnglibconf.h` patching and `-DWITH_SIMD=OFF` (note: `src/CMakeLists.txt` adds x86/arm64 SIMD flags only when `CPU_TYPE` matches `x86_64`/`i386`/`arm64`, so `wasm32` cleanly skips `-msse4.2` / `-march=armv8-a+crc`).
- **POSIX / OS APIs**:
  - `src/main.h:13-17` gates `std::filesystem` (folder recursion) behind `#if __cplusplus >= 201703L`. Setting `-DCMAKE_CXX_STANDARD=11` cleanly disables `std::filesystem` (which `picrunch` does not use; it always passes a single file).
  - `src/support.cpp:20,70` includes `<utime.h>` and calls `utime()` (only used when `--keep` preserves mtimes; `picrunch` does not pass `--keep`). Needs a tiny `#ifdef __wasi__` no-op stub if `wasi-libc` omits `utime()`.
  - `src/main.cpp:283` (`unlink("out.jpg")`) is inside `#ifdef MP3_SUPPORTED` (disabled by default via `ECT_MP3_SUPPORT=OFF`).
- **CLI & `wasm.go` Compatibility**:
  - Invoked in-place as `ect <level> -strip -quiet <outFile>` ([`pipeline.go:259`](../../pipeline.go#L259)).
  - `positionalOutputTools[toolEct] = true` is already set in [`wasm.go:126-128`](../../wasm.go#L126-L128), mounting `<outFile>`'s directory read-write. No `wasm.go` changes needed.
- **Difficulty & Wave**: **Medium — Wave 2.**

---

### 6. `cjxl` (`libjxl/libjxl`)

- **Upstream & Version**: [`libjxl/libjxl`](https://github.com/libjxl/libjxl) `v0.13.0` (published 2026-11-11), C++11/17 / CMake.
- **Platform Gap & Feature Unlocked**: 0/5 stdlib-extractable native prebuilts (upstream publishes `.tar.lz`, `.7z`, and deflate64 `.zip`; [`toolmanager.go:20-27,199-205`](../../toolmanager.go#L199-L205)). Unlocks `-lossless` JPEG→JXL transcode Variant (`cjxl --lossless_jpeg=1`) on all 5/5 platforms ([`pipeline.go:492-495`](../../pipeline.go#L492-L495)).
- **Threading**:
  - **Hard blocker**: `lib/jxl_threads.cmake:5` unconditionally calls `find_package(Threads REQUIRED)`, and `lib/threads/thread_parallel_runner_internal.h:141` unconditionally uses `std::thread` / `std::thread::hardware_concurrency()`. `tools/CMakeLists.txt:138-144` unconditionally links `jxl_threads` into `cjxl`, and `tools/cjxl_main.cc:1190-1197` unconditionally calls `JxlThreadParallelRunnerMake(...)`. Note that `JPEGXL_ENABLE_WASM_THREADS` (`CMakeLists.txt:188,324`) is Emscripten-only (`if (EMSCRIPTEN AND ...)`).
  - **Fix**: `libjxl`'s encoder API (`JxlEncoderSetParallelRunner`) natively supports single-threaded execution when no runner is set (or with an inline no-op `JxlParallelRunner` callback). Building `cjxl.wasm` requires patching `lib/jxl_threads.cmake` (or providing a single-threaded stub `jxl_threads` implementation that runs tasks inline on the calling thread and returns `0` worker threads) so both `cjxl` and `ssimulacra2` link without `<thread>` / `pthreads`.
- **`setjmp`/`longjmp` & C++ Exceptions**:
  - **C++ exceptions**: Clean — `lib/CMakeLists.txt:121,130` already compiles with `-fno-exceptions` / `-fno-cxx-exceptions`.
  - **`setjmp`/`longjmp`**: `lib/extras/dec/apng.cc:69,577,616,633` (`setjmp(png_jmpbuf(...))`) and `lib/extras/dec/jpg.cc:178,230` (`setjmp`/`longjmp`) use setjmp, along with vendored `libpng` and `libjpeg-turbo`. Needs the same setjmp-free rewrite used in `wasi.yml` (and `-DJPEGXL_ENABLE_OPENEXR=OFF -DJPEGXL_ENABLE_SJPEG=OFF`).
- **POSIX / OS APIs & Dependency Graph**:
  - Large dependency tree (`.gitmodules`): `highway`, `brotli`, `skcms` (preferred over `lcms2` via `-DJPEGXL_ENABLE_SKCMS=ON`), `zlib`, `libpng`, `libjpeg-turbo`. All must be fetched as SHA-256-pinned tarballs.
  - `lib/extras/mmap.cc:103-116` already has a non-Unix `#else` fallback returning `JXL_FAILURE` (and `cjxl` reads regular files via `stdio` when mmap is unavailable).
  - Highway SIMD: `CMakeLists.txt:128` supports `SCALAR`, `EMU128`, and `WASM` targets (`wazero` supports WebAssembly 2.0 SIMD128, or `EMU128`/`SCALAR` can be forced if needed). Stack size should be tested under `wazero` (likely needs `-Wl,-z,stack-size=16777216`).
- **CLI & `wasm.go` Compatibility**:
  - Invoked as `cjxl --lossless_jpeg=1 <workSrc> <jxlOut>` ([`pipeline.go:493`](../../pipeline.go#L493)).
  - `positionalOutputTools[toolCjxl] = true` is already set in [`wasm.go:126-128`](../../wasm.go#L126-L128). If `cjxl` is ever invoked with `--num_threads`, `rewriteSingleThreaded` in `wasm.go` should clamp it to `0` (or rely on the single-threaded runner stub).
- **Difficulty & Wave**: **High — Wave 3.**

---

### 7. `ssimulacra2` (`libjxl/libjxl` vs `cloudinary/ssimulacra2`)

- **Upstream & Version**:
  - **Recommended upstream**: [`libjxl/libjxl`](https://github.com/libjxl/libjxl) `v0.13.0` (`tools/ssimulacra2_main.cc` + `tools/ssimulacra2.cc`, enabled by `-DJPEGXL_ENABLE_DEVTOOLS=ON` in `tools/CMakeLists.txt:175,197-198`).
  - **Not recommended**: [`cloudinary/ssimulacra2`](https://github.com/cloudinary/ssimulacra2) `v2.1` (last released 2023-04-20). Inspection of `ssimulacra2-2.1/src/` shows it is a vendored, older snapshot of `libjxl` + `lib/extras` that still requires external `highway` (`>=0.15.0`) and `lcms2` (`>=2.13`), contains `try`/`catch` in `lib/extras/dec/exr.cc:71-73`, `setjmp`/`longjmp` in `apng.cc`/`jpg.cc`, unguarded `mmap()` in `lib/jxl/base/cache_aligned.cc:83`, and `std::thread` in `lib/threads/`. It offers no simplification over `libjxl` `v0.13.0` and is 3+ years behind upstream.
- **Platform Gap & Feature Unlocked**: 0/5 stdlib-extractable native prebuilts ([`toolmanager.go:224-229`](../../toolmanager.go#L224-L229)). Preferred perceptual metric for `-perceptual` mode when present ([`perceptual.go:219,235`](../../perceptual.go#L219-L235)), though `dssim.wasm` (Wave 1) already unlocks `-perceptual` on all 5 platforms.
- **Threading**: In `libjxl` `v0.13.0`, `tools/CMakeLists.txt:297-304` links every `INTERNAL_TOOL_BINARIES` target (including `ssimulacra2`) against `jxl_extras-internal`, `jxl_threads`, and `jxl_tool`. Reuses the exact same single-threaded `jxl_threads` stub proposed for `cjxl` above.
- **`setjmp`/`longjmp` & C++ Exceptions**: Identical to `cjxl` (`-fno-exceptions` built in; `setjmp` in `apng.cc`/`jpg.cc` + `libpng`/`libjpeg-turbo`).
- **POSIX / OS APIs**: Identical to `cjxl`. `tools/ssimulacra2_main.cc` prints `%.8f\n` to stdout, matching `parseMetric()` in `perceptual.go`.
- **CLI & `wasm.go` Compatibility**:
  - Invoked as `ssimulacra2 <refPNG> <dec>` ([`perceptual.go:235`](../../perceptual.go#L235)), reading two PNGs and printing a float score to stdout.
  - Both inputs mount RO; no `wasm.go` changes needed.
- **Difficulty & Wave**: **High (amortised to Low once `cjxl` is built) — Wave 3.** Build both `cjxl.wasm` and `ssimulacra2.wasm` from the same `libjxl` `v0.13.0` CI job.

---

## Recommended Rollout Waves

### Wave 1 — Quick Wins (High Impact, Minimal Patching)
1. **`avifdec.wasm`** (`libavif` `v1.4.2`): Reuses the existing `avifenc` job's pinned sources and setjmp patches; only flips `AVIF_CODEC_AOM_DECODE=ON` in a decoder-only build.
2. **`dssim.wasm`** (`dssim` `3.4.0`): Reuses `pngquant`'s Rust `wasm32-wasip1` + `wasi-sdk` toolchain and `lcms2-static` pattern; needs only a ~15-line sequential-decode patch in `src/main.rs`. Unlocks `-perceptual` across all 5 platforms.
3. **`gifsicle.wasm`** (`gifsicle` `v1.100`): Zero external dependencies, built-in `--disable-threads`; needs only a 5-line `popen()` stub in `src/xform.c`. Unlocks GIF optimisation across all 5 platforms.

*Wave 1 requires zero changes to `wasm.go`.*

### Wave 2 — Medium Effort (Self-Contained C/C++ Porting)
4. **`icotool.wasm`** (`icoutils` `0.32.3`): Direct `wasi-sdk` compilation of `icotool/*.c` + needed `common/*.c` against pinned `libpng`/`zlib` (bypassing 2018 Gnulib), with the standard `PNG_SETJMP_NOT_SUPPORTED` + `extract.c:486` setjmp patch. Unlocks ICO BMP-frame extraction across all 5 platforms.
5. **`ect.wasm`** (`ect` `v0.9.5`): `-DECT_MULTITHREADING=OFF -DCMAKE_CXX_STANDARD=11`, patch the 2 `throw` / 4 `try`/`catch` sites in `src/optipng/codec.cpp`, stub `utime()` in `src/support.cpp`, and apply the standard setjmp-free build to vendored `libpng`/`mozjpeg`. Unlocks `-max` PNG/JPEG squeezing on Linux.

*Wave 2 requires zero changes to `wasm.go`.*

### Wave 3 — Heavy / Defer (Shared `libjxl` Build)
6. **`cjxl.wasm`** + **`ssimulacra2.wasm`** (`libjxl/libjxl` `v0.13.0`): Build both targets in one `libjxl` CI job using a single-threaded `jxl_threads` stub, `-DJPEGXL_ENABLE_DEVTOOLS=ON`, `-DJPEGXL_ENABLE_SKCMS=ON`, `-DJPEGXL_ENABLE_OPENEXR=OFF`, and the standard `libpng`/`libjpeg` setjmp-free patches. Defer until Waves 1–2 are shipped, since `dssim.wasm` already covers `-perceptual` everywhere and `-lossless` JXL is an optional Variant.
