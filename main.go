package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// version is stamped at release time via -ldflags "-X main.version=vX.Y.Z"
// (see .goreleaser.yaml and .github/workflows/release.yml); unstamped builds report "dev".
var version = "dev"

type Config struct {
	InPath       string
	OutDir       string
	InPlace      bool
	Lossless     bool
	Max          bool
	Perceptual   bool
	Target       float64
	MaxBytes     int64
	MaxWidth     int
	Jobs         int
	DryRun       bool
	Resume       bool
	Photographic bool
	Graphic      bool
	GifLossy     int
	GifColors    int
	GifVideo     string
}

func (c Config) wantsGifMP4() bool  { return c.GifVideo == "mp4" || c.GifVideo == "both" }
func (c Config) wantsGifWebM() bool { return c.GifVideo == "webm" || c.GifVideo == "both" }

type OutputItem struct {
	Target         string  `json:"target"`
	Format         string  `json:"format"`
	Pipeline       string  `json:"pipeline"`
	BytesOut       int64   `json:"bytes_out"`
	SavedPct       float64 `json:"saved_pct"`
	Metric         float64 `json:"metric,omitempty"`
	BudgetExceeded bool    `json:"budget_exceeded,omitempty"`
	TargetMissed   bool    `json:"target_missed,omitempty"`
	Status         string  `json:"status"`
}

type FileResult struct {
	Source  string       `json:"source"`
	BytesIn int64        `json:"bytes_in"`
	Outputs []OutputItem `json:"outputs"`
	Error   string       `json:"error,omitempty"`
}

type Summary struct {
	OK          bool         `json:"ok"`
	Mode        string       `json:"mode"`
	MaxBytes    int64        `json:"max_bytes,omitempty"`
	Workers     int          `json:"workers"`
	EncThreads  int          `json:"encoder_threads"`
	Files       int          `json:"files"`
	BytesIn     int64        `json:"bytes_in_total"`
	BytesOut    int64        `json:"bytes_out_total"`
	MetricTool  string       `json:"metric_tool,omitempty"`
	Items       []FileResult `json:"items"`
	MissingNote []string     `json:"missing_tools,omitempty"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "doctor" {
		runDoctor(discoverToolRegistry(nil))
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "install" {
		os.Exit(runInstall(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "update" {
		os.Exit(runUpdate(os.Args[2:]))
	}
	if len(os.Args) > 1 && os.Args[1] == "uninstall" {
		os.Exit(runUninstall(os.Args[2:]))
	}
	cfg, maxBytesRaw := parseFlags()
	var gifLossySet, gifColorsSet, maxBytesSet bool
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "gif-lossy":
			gifLossySet = true
		case "gif-colors":
			gifColorsSet = true
		case "max-bytes":
			maxBytesSet = true
		}
	})
	if maxBytesSet {
		n, err := parseByteSize(maxBytesRaw)
		if err != nil {
			fmt.Fprintf(os.Stderr, "picrunch: invalid -max-bytes %q: %v\n", maxBytesRaw, err)
			os.Exit(1)
		}
		cfg.MaxBytes = n
	}
	if cfg.Lossless && cfg.Perceptual {
		fmt.Fprintln(os.Stderr, "picrunch: -lossless and -perceptual cannot be combined: -lossless guarantees no lossy encoding step runs")
		os.Exit(1)
	}
	if cfg.Lossless && cfg.MaxBytes > 0 {
		fmt.Fprintln(os.Stderr, "picrunch: -lossless and -max-bytes cannot be combined: -lossless guarantees no lossy encoding step runs")
		os.Exit(1)
	}
	if cfg.Photographic && cfg.Graphic {
		fmt.Fprintln(os.Stderr, "picrunch: -photographic and -graphic cannot be combined: they force opposite PNG classifications")
		os.Exit(1)
	}
	if cfg.GifLossy < 0 {
		fmt.Fprintln(os.Stderr, "picrunch: -gif-lossy must be >= 0")
		os.Exit(1)
	}
	if cfg.GifColors != 0 && (cfg.GifColors < 2 || cfg.GifColors > 256) {
		fmt.Fprintln(os.Stderr, "picrunch: -gif-colors must be 0 (unset) or between 2 and 256")
		os.Exit(1)
	}
	if cfg.Lossless && ((gifLossySet && cfg.GifLossy > 0) || (gifColorsSet && cfg.GifColors > 0)) {
		fmt.Fprintln(os.Stderr, "picrunch: -lossless cannot be combined with -gif-lossy or -gif-colors: -lossless guarantees no lossy encoding step runs")
		os.Exit(1)
	}
	if cfg.GifVideo != "" && cfg.GifVideo != "mp4" && cfg.GifVideo != "webm" && cfg.GifVideo != "both" {
		fmt.Fprintln(os.Stderr, "picrunch: -gif-video must be mp4, webm, or both")
		os.Exit(1)
	}
	if cfg.Lossless && cfg.GifVideo != "" {
		fmt.Fprintln(os.Stderr, "picrunch: -lossless cannot be combined with -gif-video: -lossless guarantees no lossy encoding step runs")
		os.Exit(1)
	}
	if cfg.DryRun && cfg.Resume {
		fmt.Fprintln(os.Stderr, "picrunch: -dry-run and -resume cannot be combined: -dry-run reads and writes nothing")
		os.Exit(1)
	}
	if cfg.InPath == "" {
		flag.Usage()
		os.Exit(1)
	}

	reg := discoverToolRegistry(nil)
	missing := reg.MissingFor(cfg)
	files, baseDir, err := collectFiles(cfg.InPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "picrunch: %v\n", err)
		os.Exit(1)
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "picrunch: no supported image files found")
		os.Exit(1)
	}

	var journal *runJournal
	if !cfg.DryRun {
		sweepDestDirs(files, baseDir, cfg, os.Stderr)
		journal, err = openRunJournal(cfg.InPath, baseDir, cfg, os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "picrunch: %v\n", err)
			os.Exit(1)
		}
		defer journal.close()
	}

	workers, encThreads := calcParallelism(len(files), runtime.NumCPU(), cfg.Jobs)
	results := make([]FileResult, len(files))
	collisions := collisionErrors(files, baseDir, cfg, reg)
	progress := newProgressReporter(os.Stderr, baseDir, len(files))
	process := func(i int, f string) {
		if msg, hit := collisions[i]; hit {
			res := FileResult{Source: f, BytesIn: fileSizeOrZero(f), Outputs: []OutputItem{}, Error: msg}
			results[i] = res
			if journal != nil {
				sz, mt, _ := fileStatFingerprint(f)
				if err := journal.record(res, sz, mt); err != nil {
					fmt.Fprintf(os.Stderr, "picrunch: warning: journal write failed: %v\n", err)
				}
			}
			progress.report(res, false)
			return
		}
		if journal != nil {
			if prev, ok := journal.canSkip(f); ok {
				results[i] = prev
				progress.report(prev, true)
				return
			}
		}
		preSz, preMT, _ := fileStatFingerprint(f)
		res := processFile(f, baseDir, cfg, reg, encThreads)
		results[i] = res
		if journal != nil {
			sz, mt := preSz, preMT
			if cfg.InPlace {
				sz, mt, _ = fileStatFingerprint(f)
			}
			if err := journal.record(res, sz, mt); err != nil {
				fmt.Fprintf(os.Stderr, "picrunch: warning: journal write failed: %v\n", err)
			}
		}
		progress.report(res, false)
	}

	if workers == 1 {
		for i, f := range files {
			process(i, f)
		}
	} else {
		var wg sync.WaitGroup
		sem := make(chan struct{}, workers)
		for i, f := range files {
			wg.Add(1)
			sem <- struct{}{}
			go func(idx int, path string) {
				defer wg.Done()
				defer func() { <-sem }()
				process(idx, path)
			}(i, f)
		}
		wg.Wait()
	}

	sum := summarizeRun(modeName(cfg), workers, encThreads, results, missing, os.Stderr)
	sum.MaxBytes = cfg.MaxBytes
	if cfg.Perceptual && hasMeasuredMetric(sum.Items) {
		sum.MetricTool = metricToolName(reg)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
	if journal != nil {
		if err := journal.complete(); err != nil {
			fmt.Fprintf(os.Stderr, "picrunch: warning: journal remove failed: %v\n", err)
		}
	}
	if !sum.OK {
		os.Exit(2)
	}
}

func parseFlags() (Config, string) {
	var cfg Config
	var maxBytesRaw string
	flag.Usage = func() {
		fmt.Fprint(os.Stderr, `picrunch - local image optimiser (JSON report on stdout, logs on stderr)

Usage:
  picrunch [flags] <file-or-dir>
  picrunch doctor                  JSON report of platform, cores and detected tools
  picrunch install [<tool>...]     download catalogue tools into the per-user tool directory
                                   (no arguments: every catalogue tool for this platform;
                                   unavailable tools report their distro install command)
  picrunch update [<tool>...]      update recorded tools to their latest release
                                   (no arguments: every tool in installed.json;
                                   current tools are skipped untouched, tools
                                   resolved from the system PATH are reported
                                   system-managed and are never overwritten)
  picrunch uninstall <tool>...     remove recorded tools from the tool directory
                                   (uninstall -all: every tool in installed.json;
                                   deletes only files picrunch installed, never
                                   system PATH binaries)

Outputs by input type (default fast mode):
  .png       -> optimised .png (pngquant -> oxipng -> ect -3) + smallest quantised .webp
                (photographic PNGs where pngquant exits 99 take the photographic pipeline: lossless .png + photo .webp + .avif; -photographic forces it, -graphic forbids it)
  .jpg/.jpeg -> optimised .jpg (cjpeg -> ect -3) + photo .webp + photo .avif (dropped if > webp)
  .ico       -> pure-Go frame unpack/repack (optimises PNG frames; races BMP frames if icotool/magick present)
  .gif/.svg  -> gifsicle (+ gif2webp; optional -gif-video MP4/WebM via ffmpeg) / svgo

Modes:
  default     fast perceptual presets, safe output to -out ./optimised
  -max-bytes  byte-budget search per participating Lane (units: B, K/KB, M/MB, KiB, MiB);
                binary-searches photographic JPEG/WebP/AVIF quality and escalates lossless effort
                then pngquant palette size for graphic PNG and Indexed WebP (soft warning if exceeded);
                cannot combine with -lossless (usage error, exit 1); combines with -max, -max-width, -perceptual
  -perceptual 4-step binary search on JPEG/WebP/AVIF via ssimulacra2 (-target 82) or dssim (-target 0.005)
                (when combined with -max-bytes, byte budget wins and the winning candidate is scored once)
  -max        thorough encoder presets (pngquant --speed 1, oxipng -o max -Z, ect -9, cwebp -z 9/-m 6, avifenc -s 4)
  -photographic treat PNGs as photographic (lossless .png + photo .webp + .avif; pngquant not run)
  -graphic    treat PNGs as graphic (never photographic: no photo .webp or .avif Variant)
                -photographic and -graphic cannot be combined (usage error, exit 1)
  -lossless   strict lossless only (PNG: oxipng -o max -Z + ect -9 + lossless .webp + cjxl -d 0 .jxl;
                JPEG: jpegtran vs ect -9 + cjxl .jxl)
                -lossless cannot combine with -perceptual or -max-bytes (usage error, exit 1); combines with -max

Doctor cjpeg suitability:
  doctor reports cjpeg_suitability: suitable when the resolved cjpeg accepts JPEG input (the MozJPEG
  contract), detected by probing cjpeg with a tiny JPEG encode; stock when the probe fails (stock libjpeg
  cjpeg rejects JPEG input), missing when none is resolved. With a stock (or missing) cjpeg the JPEG lane
  falls back to the lossless jpegtran/ect race.

Tool lookup order: $PICRUNCH_BIN_DIR, then the per-user tool directory
(<user-config>/picrunch/tools, where install downloads), then
<picrunch-dir>/bin/, then system PATH.
Install: release lookup uses the GitHub API; set GITHUB_TOKEN to raise rate
limits. PICRUNCH_API_BASE overrides the GitHub API base (offline tests).
Install target: $PICRUNCH_BIN_DIR when set, else the per-user tool directory.
Successful installs are recorded in installed.json beside the tools.
Where a platform has no official native prebuilt but picrunch publishes a
WASM fallback (cjpeg, jpegtran, pngquant, avifenc), install and update
download the bare <tool>.wasm module from the picrunch GitHub release
instead; native prebuilts win where they exist. A recorded cjpeg.wasm
module present in the tool directory is managed by update even when a
stock cjpeg resolves from the system PATH.
Update compares each recorded tool's version against its latest release:
equal is reported current and left unwritten, newer is downloaded and
replaced (a failed download keeps the existing binary and record), and an
explicitly named tool with no record installs the latest release.
Uninstall removes only the files recorded for each named tool in
installed.json, then drops the record; system PATH binaries are never
touched, and bare picrunch uninstall (no names, no -all) is a usage error.

Flags:
`)
		flag.PrintDefaults()
		fmt.Fprint(os.Stderr, `
Exit codes:
  0  success
  1  usage or fatal error
  2  partial failure (some files or requested tools failed or are unavailable)
`)
	}
	flag.StringVar(&cfg.OutDir, "out", "./optimised", "output directory (ignored when -in-place is set)")
	flag.BoolVar(&cfg.InPlace, "in-place", false, "write outputs alongside source files and overwrite originals when smaller")
	flag.BoolVar(&cfg.Lossless, "lossless", false, "maximum lossless compression only (no lossy quantisation or lossy web outputs)")
	flag.BoolVar(&cfg.Max, "max", false, "slower, maximum compression settings (oxipng -o max -Z, ect -9, cwebp -z 9/-m 6, avifenc -s 4)")
	flag.BoolVar(&cfg.Perceptual, "perceptual", false, "binary-search JPEG/WebP/AVIF quality using ssimulacra2 or dssim")
	flag.Float64Var(&cfg.Target, "target", 82.0, "perceptual target (SSIMULACRA2 >= target, or DSSIM <= target if < 1)")
	flag.StringVar(&maxBytesRaw, "max-bytes", "", "maximum output file size per participating Lane (eg 150000, 150KB, 1MB, 100KiB, 1MiB)")
	flag.IntVar(&cfg.MaxWidth, "max-width", 0, "optional maximum width in pixels via vipsthumbnail (never upscales)")
	flag.IntVar(&cfg.Jobs, "jobs", 0, "parallel file workers (0 = auto based on CPU cores)")
	flag.BoolVar(&cfg.DryRun, "dry-run", false, "report planned actions without encoding or writing files")
	flag.BoolVar(&cfg.Resume, "resume", false, "skip files already completed in the matching Run journal after an interruption")
	flag.BoolVar(&cfg.Photographic, "photographic", false, "treat PNGs as photographic (lossless PNG + lossy WebP/AVIF Variants; pngquant is not run; ignored with -lossless)")
	flag.BoolVar(&cfg.Graphic, "graphic", false, "treat PNGs as graphic (never photographic: no photo WebP or AVIF Variant; ignored with -lossless)")
	flag.IntVar(&cfg.GifLossy, "gif-lossy", 30, "gifsicle --lossy level for GIFs (0 disables lossy; higher is smaller and lower quality)")
	flag.IntVar(&cfg.GifColors, "gif-colors", 0, "gifsicle --colors palette cap for GIFs (0 keeps source palette, else 2..256)")
	flag.StringVar(&cfg.GifVideo, "gif-video", "", "convert opaque animated GIFs to video Variants via ffmpeg: mp4, webm, or both")
	flag.Parse()
	if flag.NArg() > 0 {
		cfg.InPath = flag.Arg(0)
	}
	return cfg, maxBytesRaw
}

func parseByteSize(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, fmt.Errorf("size must be a positive integer with optional unit (B, K/KB, M/MB, KiB, MiB)")
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return 0, fmt.Errorf("expected positive integer size")
	}
	val, err := strconv.ParseInt(s[:i], 10, 64)
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("size must be > 0")
	}
	var mult int64
	switch strings.ToLower(s[i:]) {
	case "", "b":
		mult = 1
	case "k", "kb":
		mult = 1_000
	case "m", "mb":
		mult = 1_000_000
	case "kib":
		mult = 1024
	case "mib":
		mult = 1024 * 1024
	default:
		return 0, fmt.Errorf("unknown size unit %q (use B, K/KB, M/MB, KiB, or MiB)", s[i:])
	}
	if val > math.MaxInt64/mult {
		return 0, fmt.Errorf("size overflows int64")
	}
	return val * mult, nil
}

func modeName(cfg Config) string {
	if cfg.Lossless {
		return "lossless"
	}
	var parts []string
	if cfg.MaxBytes > 0 {
		parts = append(parts, "budget")
	}
	if cfg.Perceptual {
		parts = append(parts, "perceptual")
	}
	if cfg.Max {
		parts = append(parts, "max")
	}
	if len(parts) == 0 {
		return "fast"
	}
	return strings.Join(parts, "+")
}

func calcParallelism(fileCount, cores, reqJobs int) (workers, encThreads int) {
	if cores < 1 {
		cores = 1
	}
	workers = reqJobs
	if workers <= 0 {
		if cores > 1 && fileCount > 1 {
			workers = cores
		} else {
			workers = 1
		}
	}
	if fileCount > 0 && workers > fileCount {
		workers = fileCount
	}
	if workers < 1 {
		workers = 1
	}
	// Pin encoder threads to 1 when fanning out across files to avoid CPU oversubscription.
	if workers > 1 {
		encThreads = 1
	} else {
		encThreads = cores
	}
	return workers, encThreads
}

func collectFiles(inPath string) ([]string, string, error) {
	abs, err := filepath.Abs(inPath)
	if err != nil {
		return nil, "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		if !isSupportedExt(filepath.Ext(abs)) {
			return nil, "", fmt.Errorf("unsupported file extension: %s", filepath.Ext(abs))
		}
		return []string{abs}, filepath.Dir(abs), nil
	}
	var files []string
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "optimised" {
				if p != abs {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if isSupportedExt(filepath.Ext(p)) {
			files = append(files, p)
		}
		return nil
	})
	return files, abs, err
}

func destDirFor(src, baseDir string, cfg Config) (string, error) {
	if cfg.InPlace {
		return filepath.Dir(src), nil
	}
	rel, err := filepath.Rel(baseDir, filepath.Dir(src))
	if err != nil {
		rel = "."
	}
	outRoot, err := filepath.Abs(cfg.OutDir)
	if err != nil {
		return "", err
	}
	return filepath.Join(outRoot, rel), nil
}
