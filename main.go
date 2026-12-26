package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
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
	MaxWidth     int
	Jobs         int
	DryRun       bool
	Photographic bool
	Graphic      bool
	GifLossy     int
	GifColors    int
	GifVideo     string
}

func (c Config) wantsGifMP4() bool  { return c.GifVideo == "mp4" || c.GifVideo == "both" }
func (c Config) wantsGifWebM() bool { return c.GifVideo == "webm" || c.GifVideo == "both" }

type OutputItem struct {
	Target   string  `json:"target"`
	Format   string  `json:"format"`
	Pipeline string  `json:"pipeline"`
	BytesOut int64   `json:"bytes_out"`
	SavedPct float64 `json:"saved_pct"`
	Metric   float64 `json:"metric,omitempty"`
	Status   string  `json:"status"`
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
	cfg := parseFlags()
	if cfg.Lossless && cfg.Perceptual {
		fmt.Fprintln(os.Stderr, "picrunch: -lossless and -perceptual cannot be combined: -lossless guarantees no lossy encoding step runs")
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
	var gifLossySet, gifColorsSet bool
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "gif-lossy":
			gifLossySet = true
		case "gif-colors":
			gifColorsSet = true
		}
	})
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

	if !cfg.DryRun {
		sweepDestDirs(files, baseDir, cfg, os.Stderr)
	}

	workers, encThreads := calcParallelism(len(files), runtime.NumCPU(), cfg.Jobs)
	results := make([]FileResult, len(files))
	collisions := collisionErrors(files, baseDir, cfg, reg)
	process := func(i int, f string) {
		if msg, hit := collisions[i]; hit {
			results[i] = FileResult{Source: f, BytesIn: fileSizeOrZero(f), Outputs: []OutputItem{}, Error: msg}
			return
		}
		results[i] = processFile(f, baseDir, cfg, reg, encThreads)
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
	if cfg.Perceptual && hasMeasuredMetric(sum.Items) {
		sum.MetricTool = metricToolName(reg)
	}

	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(sum)
	if !sum.OK {
		os.Exit(2)
	}
}

func parseFlags() Config {
	var cfg Config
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
  -perceptual 4-step binary search on JPEG/WebP/AVIF via ssimulacra2 (-target 82) or dssim (-target 0.005)
  -max        thorough encoder presets (pngquant --speed 1, oxipng -o max -Z, ect -9, cwebp -z 9/-m 6, avifenc -s 4)
  -photographic treat PNGs as photographic (lossless .png + photo .webp + .avif; pngquant not run)
  -graphic    treat PNGs as graphic (never photographic: no photo .webp or .avif Variant)
                -photographic and -graphic cannot be combined (usage error, exit 1)
  -lossless   strict lossless only (oxipng -o max -Z + ect -9 + lossless .webp; jpegtran vs ect -9 + cjxl .jxl)
                -lossless and -perceptual cannot be combined (usage error, exit 1); each combines with -max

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
	flag.IntVar(&cfg.MaxWidth, "max-width", 0, "optional maximum width in pixels via vipsthumbnail (never upscales)")
	flag.IntVar(&cfg.Jobs, "jobs", 0, "parallel file workers (0 = auto based on CPU cores)")
	flag.BoolVar(&cfg.DryRun, "dry-run", false, "report planned actions without encoding or writing files")
	flag.BoolVar(&cfg.Photographic, "photographic", false, "treat PNGs as photographic (lossless PNG + lossy WebP/AVIF Variants; pngquant is not run; ignored with -lossless)")
	flag.BoolVar(&cfg.Graphic, "graphic", false, "treat PNGs as graphic (never photographic: no photo WebP or AVIF Variant; ignored with -lossless)")
	flag.IntVar(&cfg.GifLossy, "gif-lossy", 30, "gifsicle --lossy level for GIFs (0 disables lossy; higher is smaller and lower quality)")
	flag.IntVar(&cfg.GifColors, "gif-colors", 0, "gifsicle --colors palette cap for GIFs (0 keeps source palette, else 2..256)")
	flag.StringVar(&cfg.GifVideo, "gif-video", "", "convert opaque animated GIFs to video Variants via ffmpeg: mp4, webm, or both")
	flag.Parse()
	if flag.NArg() > 0 {
		cfg.InPath = flag.Arg(0)
	}
	return cfg
}

func modeName(cfg Config) string {
	switch {
	case cfg.Lossless:
		return "lossless"
	case cfg.Perceptual && cfg.Max:
		return "perceptual+max"
	case cfg.Perceptual:
		return "perceptual"
	case cfg.Max:
		return "max"
	default:
		return "fast"
	}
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
