## Problem Statement

I have images (PNG, JPEG, ICO, GIF, SVG) that I want to compress, in several different formats, on whichever machine I happen to be using — including a PRoot Debian environment on Termux where tools are missing and CPU is limited. Today this means remembering which local encoder to run with which flags for each format, manually producing WebP/AVIF variants, and never being sure a result is valid or smaller. When an AI coding agent does the work instead, it also needs a compact, machine-readable report so it does not have to read image binaries into context to verify results.

A starter implementation exists but was written without a Go compiler available, so it is unverified. It also lacks the tool installer/updater, has no prebuilt binaries, and is not yet packaged as an installable Agent Skill. I want it finished, hardened, and distributable as a skill that users install with `npx skills add`, with no Go toolchain or administrator rights required at install time.

## Solution

Ship picrunch as a single cross-platform Go CLI (standard library only, `CGO_ENABLED=0`) with five prebuilt binaries committed inside the skill folder, so an agent or user selects the right binary for their platform and runs it directly — compiling at install time is never required. The CLI optimises PNG/JPEG/ICO/GIF/SVG inputs to an **Optimised output** (same format, only when strictly smaller) and, where the format rules say so, **Variants** in newer formats (only when strictly smaller than the source), printing one structured JSON manifest on stdout and keeping diagnostics on stderr.

External encoder tools are not bundled with the skill. They are downloaded on request into a per-user tool directory outside the skill folder (so skill updates cannot clobber them), resolved in a fixed order with the system `PATH` last, and reported in `doctor` output and in `missing_tools`. Tools without an official prebuilt for the platform are never installed by picrunch itself — no shell package manager is ever invoked and no password is ever prompted for; instead the report carries the exact distro command for a human to run.

## User Stories

1. As a website owner, I want to install picrunch with `npx skills add`, so that my coding agent gains image optimisation without me setting anything up manually.
2. As a user on any supported platform, I want a prebuilt binary for my system committed in the skill, so that I never need a Go toolchain.
3. As an agent using the skill, I want instructions to select the correct prebuilt binary for the current platform, so that I run the right executable every time.
4. As a user, I want `picrunch doctor` to report platform, CPU count, picrunch version, and every encoder tool with the path and source it was resolved from, so that I can see what will and will not work before a run.
5. As a user, I want a missing encoder to be offered for installation by the agent, so that gaps are fixed on request rather than silently degrading results.
6. As a user, I want `picrunch install` with no arguments to install all catalogue tools for my platform, so that one command completes the setup.
7. As a user, I want `picrunch install <tool>` to install one named tool, so that I only fetch what I need.
8. As a user, I want downloaded tools to land in a per-user directory outside the skill folder, so that updating the skill never deletes them.
9. As a non-root user, I want installation of downloadable tools to require no administrator rights and no password prompt, so that picrunch works on locked-down machines.
10. As a user on a platform with no prebuilt for a tool, I want the report to contain the exact distro install command, so that I can run it myself in a terminal when I choose.
11. As a user, I want `picrunch update` with no arguments to update every previously downloaded tool that has a newer release, and to skip tools that are already current, so that my toolset stays fresh.
12. As a user, I want installed tool versions recorded next to the downloaded tools, so that update checks are reliable and auditable.
13. As a user, I want downloads to be protected against malicious archive paths, so that a crafted archive cannot write outside the tool directory.
14. As a user, I want each download written atomically, so that an interrupted install never leaves a half-written executable.
15. As a flat-graphics PNG owner, I want pngquant quantisation (including a no-dithering variant for flat art) followed by lossless optimisation, so that screenshots and UI assets shrink safely.
16. As a **Photographic PNG** owner, I want the image detected when the quantiser refuses it (exit 99), so that it receives a lossless PNG plus photographic WebP and AVIF Variants instead of a failed quantisation.
17. As a PNG owner, I want the smallest of several lossless WebP lanes (quantised-then-lossless, near-lossless, pure lossless) raced for the WebP Variant, so that I never get a lossy WebP from a quantised PNG.
18. As a JPEG owner, I want a quality-80 progressive MozJPEG re-encode with a lossless post-pass, plus photographic WebP and AVIF Variants, so that photos shrink in three formats from one run.
19. As a JPEG owner, I want the optimised JPEG to fall back to a lossless `jpegtran`/`ect` race when MozJPEG is unavailable, so that the run degrades gracefully and `doctor` flags the unsuitable `cjpeg`.
20. As a JPEG owner in `-lossless` mode, I want a lossless JPEG XL Variant produced by `cjxl`, so that JPEGs can be recompressed losslessly into a modern container.
21. As an AVIF user, I want an AVIF Variant dropped when it is not smaller than the WebP Variant, so that I do not accumulate the larger file.
22. As an AVIF user on a machine without WebP tooling, I want AVIF judged against the source alone, so that it is not blocked by a missing sibling.
23. As an ICO owner, I want all frame sizes preserved, PNG frames optimised through the PNG pipeline, and BMP frames replaced only when an extracted PNG optimisation is strictly smaller, so that icons never silently lose sizes or grow.
24. As a GIF owner, I want `gifsicle` optimisation and, when smaller, a `gif2webp` Variant, so that animated assets shrink in both containers.
25. As an SVG owner, I want `svgo` optimisation that keeps the original when nothing is gained, so that vector assets are safe.
26. As any user, I want an **Optimised output** kept only when strictly smaller than the source, so that picrunch never makes a same-format file larger.
27. As any user, I want a **Variant** kept only when strictly smaller than the source, so that new-format files never bloat the output folder.
28. As a user optimising in place, I want originals replaced atomically only when the result is strictly smaller, so that a crash mid-run cannot corrupt assets.
29. As a user, I want default runs to write to a separate output directory preserving relative paths, so that originals are untouched unless I explicitly ask otherwise.
30. As a user, I want `-dry-run` to report planned outputs without encoding or writing, so that I can preview a run safely.
31. As a user, I want limits on image width applied before encoding and never upscaling, so that oversized assets can be tamed in the same pass.
32. As a user-batch-processing a folder, I want file-level parallelism balanced against encoder threads according to the single-file/multi-file rule, so that the CPU is never oversubscribed.
33. As a user, I want `-jobs` to override the worker count when I need control, so that constrained environments stay responsive.
34. As a hero-image owner, I want `-perceptual` to binary-search JPEG, WebP, and AVIF quality against `ssimulacra2` (or `dssim` when that is what is installed), so that quality lands at a measured floor instead of a guess.
35. As a user, I want `-lossless` to guarantee that no lossy encoding step runs anywhere, while still allowing lossless Variants, so that archival runs are provably safe.
36. As a user, I want `-lossless` combined with `-perceptual` rejected as a usage error, so that contradictory intent is never silently ignored.
37. As a thoroughness-seeking user, I want `-max` to select the slowest, smallest presets across encoders, so that final assets are as small as reasonably achievable.
38. As an agent, I want one JSON manifest per run with per-file and per-output status, sizes, savings, perceptual metric, and missing tools, so that I can verify results without reading binaries.
39. As an agent, I want `bytes_out_total` to equal the sum of bytes actually written, so that totals can be verified by addition.
40. As an agent, I want exit codes 0 (success), 1 (usage/fatal), and 2 (partial failure) with human diagnostics on stderr only, so that failures route correctly in automation.
41. As a user with a missing optional encoder, I want affected outputs skipped with a reason while everything else completes, so that one gap never fails a whole batch.
42. As a user, I want two sources mapping to the same output target reported as per-file errors with no writes for them, so that parallel runs never silently overwrite each other's Variants.
43. As a user, I want `picrunch -h` to be a complete self-contained reference (subcommands, fan-out rules, modes, flags, tool lookup order, exit codes), so that agents treat help as the single source of truth.
44. As a maintainer, I want one release command that cross-compiles all five platform binaries, stamps the SemVer version from the git tag, and regenerates the checksum manifest, so that releases are reproducible and reviewable.
45. As a maintainer, I want CI to run vet/tests, smoke-build all five targets, and rebuild-and-compare binary hashes against the committed binaries with a pinned toolchain, so that provenance is checked rather than trusted.
46. As a user, I want a checksum manifest beside the binaries, so that I can verify an installed binary was not altered after publication.
47. As a returning user, I want `doctor` to report the stamped SemVer version, so that I can tell which release I am running.
48. As a Windows or macOS user, I want cross-compiled binaries and identical CLI behaviour, with runtime verification honestly deferred until tested on real hardware, so that support claims stay truthful.
49. As a PRoot/Termux user, I want documented encoder caveats (fast lossless settings only, signal handling under PRoot), so that long runs behave predictably.

## Implementation Decisions

- One Go module, package `main`, standard library only, built with `CGO_ENABLED=0` for all five supported platform binaries (linux/amd64, linux/arm64, windows/amd64, darwin/amd64, darwin/arm64). The starter's single-file structure is preserved through hardening; the installer lives in the same module.
- The installable skill folder contains only the skill definition, the five prebuilt binaries, and the checksum manifest. Source, tests, and fixtures live in the repository outside the skill folder, so installs never include Go source and never compile anything.
- Tool resolution order: explicit tool-directory environment override, then the per-user tool directory under the OS user-config location, then a fallback directory beside the executable, then system `PATH`. `doctor` reports the resolved path and source per tool.
- Download catalogue membership is by criterion, not by a fixed list: a tool is downloadable on a platform when its upstream publishes an official prebuilt for that OS/architecture. A research pass over all tools and platforms freezes the catalogue mapping before installer implementation. Preliminary findings on linux/arm64 (oxipng prebuilt exists; libavif archive architecture unconfirmed; dssim and linux/arm64 ect have no prebuilt) must be verified in that pass.
- The installer never executes a shell or system package manager and never prompts for credentials. Where no prebuilt exists it reports the exact distro command (or, for ect on linux/arm64, the documented source-build instructions) without attempting the install. Downloadable updates replace files only in the user tool directory; tools are recorded with version, asset name, and installation time alongside them.
- `install`/`update` with no arguments operate on the whole catalogue / whole recorded set respectively. Explicitly requesting an unknown tool name is a usage error.
- Output contracts: the main run, `doctor`, `install`, and `update` each emit a single structured JSON document on stdout with diagnostics on stderr. Exit codes are 0 success, 1 usage/fatal, 2 partial failure.
- Commit rules are enforced centrally for every output lane: an **Optimised output** or **Variant** is written only when strictly smaller than the source; same-format skips in separate-output mode copy the original so the output tree is complete, and leave the original untouched in place mode. AVIF additionally must be smaller than the WebP candidate when one exists.
- Manifest `bytes_out` means bytes actually written for that output (0 for uncommitted Variants); `bytes_out_total` is their sum. Statuses distinguish optimised, skipped, skipped-larger-than-webp, and per-output errors.
- Mode semantics: `-lossless` means no lossy encoding step runs (lossless Variants still allowed) and dominates other mode flags; `-lossless` with `-perceptual` is a usage error; `-perceptual` with `-max` combine into the thorough perceptual presets. The perceptual target defaults to the SSIMULACRA2 floor, switching to the DSSIM default when only `dssim` is present.
- Perceptual search applies to JPEG output and photographic WebP/AVIF Variants only, using a four-step binary search over the encoders' quality ranges, scoring decoded candidates against a reference decode of the source.
- A **Photographic PNG** is determined operationally by the quantiser refusing the image at the required quality band (exit 99); such images take the photographic pipeline, others take quantised PNG plus lossless WebP lanes. No custom content heuristic is introduced.
- JPEG handling requires MozJPEG `cjpeg` for the lossy lane; where the resolved `cjpeg` cannot accept JPEG input, the lane degrades to the lossless race and `doctor` flags the tool as unsuitable. No `djpeg` transcode pipe and no source builds are added in v1.
- Lossless mode for JPEG additionally races a lossless JPEG XL Variant via `cjxl` (optional tool); lossy JXL output is out of scope.
- ICO handling parses and repacks frames natively, preserves every frame size, optimises PNG frames through the PNG pipeline, and replaces BMP frames only via external extraction when the result is strictly smaller; the repacked file is committed only when strictly smaller overall.
- Parallelism: a single file or single core hands all cores to each encoder; multiple files fan out across workers with encoders pinned to one thread; `-jobs` overrides workers. Temp staging occurs inside the destination directory and replacement is atomic; no shell is ever invoked (`exec` with argument slices only).
- Output-target collisions between distinct sources are detected before processing and reported as per-file errors with no writes for the colliding files.
- Release: a maintainer-run release script cross-compiles all five targets, stamps the SemVer version (first release v0.1.0) from the git tag, and regenerates the checksum manifest. CI (workflow actions pinned to the latest appropriate major versions) runs vet/tests, smoke-builds all targets, and rebuild-and-compares hashes with a pinned toolchain and deterministic build flags; if reproducibility proves flaky in practice, CI falls back to checksums-only integrity and the README says so.
- The skill definition stays in sync with flags, exit codes, and dependency notes as behaviour changes, and its setup flow is: select prebuilt binary, run `doctor`, offer missing-tool installation, run, verify the JSON manifest.

## Testing Decisions

- A good test asserts externally visible behaviour only: files written, JSON manifest content, stderr, and exit code — never internal call sequences.
- Primary seam: black-box CLI tests that run the compiled binary as a subprocess in temporary directories, supplying fake encoder executables that record arguments and emit controlled-size outputs and exit codes (including quantiser exit 99 and failing metric tools). The tool-directory override injects the fakes. This seam covers commit rules, manifest totals, degradation, collisions, in-place/dry-run behaviour, parallelism reporting, and perceptual orchestration.
- Installer seam: local HTTP test server supplying fake release metadata and archives through an injectable API base, asserting files landed in the user tool directory, version records, archive-escape rejection, and the JSON report.
- Existing unit tests for the pure helpers (parallelism calculation, quality binary search for both metrics, metric parsing, ICO round-trip) are retained as prior art and a fast inner layer; new behaviour is tested at the seams above, not by adding unit tests per encoder lane.
- Integration fixtures are synthetic and committed: flat PNG, Photographic PNG, JPEG photo, multi-resolution ICO (PNG and BMP frames), SVG, (and JPEG XL expectations in lossless mode), exercised across default, `-max`, `-perceptual`, `-lossless`, `-in-place`, and `-dry-run` with real encoders on linux/arm64.

## Out of Scope

- Runtime verification on Windows and macOS in v1 (cross-compile smoke tests only).
- Compiling anything at skill-install time, or requiring a Go toolchain for end users.
- Installer-executed package-manager commands, credential/sudo prompting, and source builds of any tool (including MozJPEG and linux/arm64 ect).
- A `djpeg`→`cjpeg` transcode pipe for stock libjpeg-turbo.
- Lossy JPEG XL encoding, and JPEG XL as an input format.
- Downloadable catalogue entries beyond officially published assets, including third-party repackaging.
- Binary signing/notarisation and store publication.
- A dedicated `version` subcommand (version is reported by `doctor`).
- Restructuring the single-file starter into multiple packages.

## Further Notes

- The starter was authored without a Go compiler in its originating sandbox; the first implementation steps are compile, vet, and unit tests, fixing whatever surfaces, before any feature work.
- The ect caveats from the hand-off spec carry forward: conservative flags only, never the very slow filter modes, and SIGTERM rather than SIGINT for timeouts under PRoot.
- Windows-specific `vipsthumbnail` absolute-path behaviour is unverified in v1 by design; if it later proves broken, switching the resize/decode backend is a follow-up decision.
- The hand-off specification that originated this work is an input to this spec; where this spec's decisions differ (tool directory location, catalogue criterion, JPEG XL variant, manifest totals semantics, checksum provenance), this spec wins.

---

_Catalogue reference (added after this snapshot, ticket #3): the frozen downloadable-tool mapping is `docs/adr/0001-downloadable-tool-catalogue.md`. This footer is a local addition; issue #1 remains authoritative over this snapshot._
