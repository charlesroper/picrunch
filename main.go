package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// version is stamped at release time via -ldflags "-X main.version=vX.Y.Z"
// (see release.sh); unstamped builds report "dev".
var version = "dev"

type Config struct {
	InPath     string
	OutDir     string
	InPlace    bool
	Lossless   bool
	Max        bool
	Perceptual bool
	Target     float64
	MaxWidth   int
	Jobs       int
	DryRun     bool
}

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
	cfg := parseFlags()
	if cfg.Lossless && cfg.Perceptual {
		fmt.Fprintln(os.Stderr, "picrunch: -lossless and -perceptual cannot be combined: -lossless guarantees no lossy encoding step runs")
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

Outputs by input type (default fast mode):
  .png       -> optimised .png (pngquant -> oxipng -> ect -3) + smallest quantised .webp
                (photographic PNGs where pngquant exits 99 take the photographic pipeline: lossless .png + photo .webp + .avif)
  .jpg/.jpeg -> optimised .jpg (cjpeg -> ect -3) + photo .webp + photo .avif (dropped if > webp)
  .ico       -> pure-Go frame unpack/repack (optimises PNG frames; races BMP frames if icotool/magick present)
  .gif/.svg  -> gifsicle (+ gif2webp) / svgo

Modes:
  default     fast perceptual presets, safe output to -out ./optimised
  -perceptual 4-step binary search on JPEG/WebP/AVIF via ssimulacra2 (-target 82) or dssim (-target 0.005)
  -max        thorough encoder presets (pngquant --speed 1, oxipng -o max -Z, ect -9, cwebp -z 9/-m 6, avifenc -s 4)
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
Update compares each recorded tool's version against its latest release:
equal is reported current and left unwritten, newer is downloaded and
replaced (a failed download keeps the existing binary and record), and an
explicitly named tool with no record installs the latest release.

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

// --- install subcommand -------------------------------------------------
//
// Downloads catalogue tools into the per-user tool directory, atomically,
// and reports per-tool outcomes as one JSON document. The installer never
// runs a shell or package manager and never prompts: a tool with no
// extractable prebuilt for this platform is reported unavailable with the
// exact distro (or source-build) instruction to run by hand.
//
// shortcut: cells whose only archives are tar.xz, tar.lz, 7z,
// deflate64-zip or .deb (magick everywhere, cjxl/ssimulacra2 on
// linux/windows, dssim on linux/amd64) report unavailable with their
// fallback command, because the standard library cannot read those
// formats and spec #1 fixes the build as standard-library only. Upgrade
// path: add a decompressor dependency and give those cells a source.
// The mapping itself is frozen in docs/adr/0001-downloadable-tool-catalogue.md.

const (
	apiBaseEnv       = "PICRUNCH_API_BASE"
	githubTokenEnv   = "GITHUB_TOKEN"
	installedRecords = "installed.json"
)

type installRecord struct {
	Version     string `json:"version,omitempty"`
	Asset       string `json:"asset"`
	InstalledAt string `json:"installed_at"`
}

type installOutcome struct {
	Tool     string `json:"tool"`
	Status   string `json:"status"` // installed | current | updated | system-managed | unavailable | error
	Version  string `json:"version,omitempty"`
	Asset    string `json:"asset,omitempty"`
	Path     string `json:"path,omitempty"`
	Fallback string `json:"fallback,omitempty"`
	Error    string `json:"error,omitempty"`
}

type installReport struct {
	ToolDir string           `json:"tool_dir"`
	OK      bool             `json:"ok"`
	Tools   []installOutcome `json:"tools"`
}

// installSource is one platform's downloadable asset. Exactly one of repo
// (GitHub-API release lookup) or url (direct download) is set; {v} in
// asset/url is the version with any leading "v" trimmed.
type installSource struct {
	repo   string
	asset  string
	url    string
	ver    string // fixed version for direct sources; "" = unversioned
	files  []string
	binDir string // also install every file directly under a */<binDir>/ dir
}

type catalogueEntry struct {
	sources  map[string]installSource // keyed "goos/goarch"; absent = unavailable
	fallback map[string]string        // keyed by GOOS; "" key = generic
}

func ghSource(repo, asset string, files ...string) installSource {
	return installSource{repo: repo, asset: asset, files: files}
}

func directSource(url, ver string, files ...string) installSource {
	return installSource{url: url, ver: ver, files: files}
}

// shortcut: libwebp version is the frozen 1.6.0 from ADR 0001, not resolved
// from the latest release (Google Storage has no release endpoint picrunch
// can query through the injectable base). Upgrade when the catalogue is
// re-frozen: bump the version here.
func webpSource(asset, file string) installSource {
	return directSource("https://storage.googleapis.com/downloads.webmproject.org/releases/webp/"+asset, "1.6.0", file)
}

func webpSources(file string) map[string]installSource {
	return map[string]installSource{
		"linux/amd64":   webpSource("libwebp-{v}-linux-x86-64.tar.gz", file),
		"linux/arm64":   webpSource("libwebp-{v}-linux-aarch64.tar.gz", file),
		"darwin/amd64":  webpSource("libwebp-{v}-mac-x86-64.tar.gz", file),
		"darwin/arm64":  webpSource("libwebp-{v}-mac-arm64.tar.gz", file),
		"windows/amd64": webpSource("libwebp-{v}-windows-x64.zip", file+".exe"),
	}
}

func avifSources(file, exeFile string) map[string]installSource {
	return map[string]installSource{
		"linux/amd64":   ghSource("AOMediaCodec/libavif", "linux-artifacts.zip", file),
		"darwin/arm64":  ghSource("AOMediaCodec/libavif", "macOS-artifacts.zip", file),
		"windows/amd64": ghSource("AOMediaCodec/libavif", "windows-artifacts.zip", exeFile),
	}
}

// webpFallback is the distro package carrying the libwebp tools; it is
// only ever reported (e.g. for system-managed tools), never installed by
// picrunch, since every platform has a downloadable source above.
var webpFallback = map[string]string{
	"linux":   "sudo apt install webp",
	"darwin":  "brew install webp",
	"windows": "scoop install webp",
}

var avifFallback = map[string]string{
	"linux":  "sudo apt install libavif-bin",
	"darwin": "brew install libavif",
}

var catalogue = map[string]catalogueEntry{
	"pngquant": {
		sources: map[string]installSource{
			"linux/amd64":   directSource("https://pngquant.org/pngquant-linux.tar.bz2", "", "pngquant"),
			"windows/amd64": directSource("https://pngquant.org/pngquant-windows.zip", "", "pngquant.exe"),
			"darwin/amd64":  directSource("https://pngquant.org/pngquant.tar.bz2", "", "pngquant"),
			"darwin/arm64":  directSource("https://pngquant.org/pngquant.tar.bz2", "", "pngquant"),
		},
		fallback: map[string]string{"linux": "sudo apt install pngquant"},
	},
	"oxipng": {
		sources: map[string]installSource{
			"linux/amd64":   ghSource("oxipng/oxipng", "oxipng-{v}-x86_64-unknown-linux-gnu.tar.gz", "oxipng"),
			"linux/arm64":   ghSource("oxipng/oxipng", "oxipng-{v}-aarch64-unknown-linux-gnu.tar.gz", "oxipng"),
			"windows/amd64": ghSource("oxipng/oxipng", "oxipng-{v}-x86_64-pc-windows-msvc.zip", "oxipng.exe"),
			"darwin/amd64":  ghSource("oxipng/oxipng", "oxipng-{v}-x86_64-apple-darwin.tar.gz", "oxipng"),
			"darwin/arm64":  ghSource("oxipng/oxipng", "oxipng-{v}-aarch64-apple-darwin.tar.gz", "oxipng"),
		},
	},
	"ect": {
		sources: map[string]installSource{
			"darwin/amd64":  ghSource("fhanau/Efficient-Compression-Tool", "ect-{v}-mac-x86-64.zip", "ect"),
			"darwin/arm64":  ghSource("fhanau/Efficient-Compression-Tool", "ect-{v}-mac-arm64.zip", "ect"),
			"windows/amd64": ghSource("fhanau/Efficient-Compression-Tool", "ect-{v}-win64.zip", "ect.exe"),
		},
		fallback: map[string]string{
			"linux": "source build (no distro package): git clone --recursive https://github.com/fhanau/Efficient-Compression-Tool.git && mkdir build && cd build && cmake ../src && make (requires nasm)",
			"":      "source build: git clone --recursive https://github.com/fhanau/Efficient-Compression-Tool.git && mkdir build && cd build && cmake ../src && make (requires nasm)",
		},
	},
	"cwebp":    {sources: webpSources("cwebp"), fallback: webpFallback},
	"dwebp":    {sources: webpSources("dwebp"), fallback: webpFallback},
	"gif2webp": {sources: webpSources("gif2webp"), fallback: webpFallback},
	"avifenc":  {sources: avifSources("avifenc", "avifenc.exe"), fallback: avifFallback},
	"avifdec":  {sources: avifSources("avifdec", "avifdec.exe"), fallback: avifFallback},
	"cjpeg": {
		fallback: map[string]string{
			"linux":   "build MozJPEG from source per https://github.com/mozilla/mozjpeg/blob/master/BUILDING.md (no distro package provides a suitable cjpeg; stock libjpeg cjpeg is unsuitable)",
			"darwin":  "brew install mozjpeg",
			"windows": "scoop install mozjpeg",
			"":        "build MozJPEG from source per https://github.com/mozilla/mozjpeg/blob/master/BUILDING.md",
		},
	},
	"jpegtran": {
		fallback: map[string]string{
			"linux":   "sudo apt install libjpeg-turbo-progs",
			"darwin":  "brew install mozjpeg",
			"windows": "scoop install mozjpeg",
			"":        "sudo apt install libjpeg-turbo-progs",
		},
	},
	"cjxl": {
		fallback: map[string]string{
			"linux":   "sudo apt install libjxl-tools",
			"darwin":  "brew install jpeg-xl",
			"windows": "scoop install libjxl (or: winget install libjxl.libjxl)",
		},
	},
	"vipsthumbnail": {
		sources: map[string]installSource{
			"windows/amd64": {repo: "libvips/build-win64-mxe", asset: "vips-dev-x64-web-{v}.zip", files: []string{"vipsthumbnail.exe"}, binDir: "bin"},
		},
		fallback: map[string]string{
			"linux":  "sudo apt install libvips-tools",
			"darwin": "brew install vips",
		},
	},
	"gifsicle": {
		fallback: map[string]string{
			"linux":   "sudo apt install gifsicle",
			"darwin":  "brew install gifsicle",
			"windows": "scoop install gifsicle",
		},
	},
	"svgo": {
		fallback: map[string]string{
			"linux":   "npm install -g svgo",
			"darwin":  "brew install svgo",
			"windows": "npm install -g svgo",
		},
	},
	"ssimulacra2": {
		fallback: map[string]string{
			"linux":   "build from source per https://github.com/cloudinary/ssimulacra2/blob/main/README.md (no distro package)",
			"darwin":  "build from source per https://github.com/cloudinary/ssimulacra2/blob/main/README.md (no distro package)",
			"windows": "scoop install libjxl (or: winget install libjxl.libjxl)",
		},
	},
	"dssim": {
		sources: map[string]installSource{
			"darwin/amd64":  ghSource("kornelski/dssim", "dssim-{v}.zip", "dssim"),
			"darwin/arm64":  ghSource("kornelski/dssim", "dssim-{v}.zip", "dssim"),
			"windows/amd64": ghSource("kornelski/dssim", "dssim-{v}.zip", "dssim.exe"),
		},
		fallback: map[string]string{
			"linux": "build from source with cargo per https://github.com/kornelski/dssim/blob/main/README.md (no extractable prebuilt or distro package for this platform)",
		},
	},
	"icotool": {
		fallback: map[string]string{
			"linux":   "sudo apt install icoutils",
			"darwin":  "brew install icoutils",
			"windows": "build icoutils from source per https://www.gnu.org/software/icoutils/ (no Scoop or winget package)",
		},
	},
	"magick": {
		fallback: map[string]string{
			"linux":   "sudo apt install imagemagick",
			"darwin":  "brew install imagemagick",
			"windows": "scoop install imagemagick (or: winget install ImageMagick.ImageMagick.Q16)",
		},
	},
}

// catalogueFallback returns the entry's recorded fallback for this OS:
// the GOOS-specific text, else the generic ("") text.
func catalogueFallback(e catalogueEntry) (string, bool) {
	if fb, ok := e.fallback[runtime.GOOS]; ok {
		return fb, true
	}
	fb, ok := e.fallback[""]
	return fb, ok
}

func platformFallback(e catalogueEntry) string {
	if fb, ok := catalogueFallback(e); ok {
		return fb
	}
	return "no prebuilt available for " + runtime.GOOS + "/" + runtime.GOARCH + "; see the upstream project for install instructions"
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

type installer struct {
	dir      string
	apiBase  string // GitHub API base, no trailing slash
	override string // PICRUNCH_API_BASE value; "" = real origins
	token    string
	client   *http.Client
	records  map[string]installRecord
	releases map[string]*githubRelease
	archives map[string][]byte
}

// newInstaller builds the installer/updater for dir with the loaded
// records, honouring PICRUNCH_API_BASE and GITHUB_TOKEN.
func newInstaller(dir string, records map[string]installRecord) *installer {
	inst := &installer{
		dir:      dir,
		apiBase:  "https://api.github.com",
		token:    os.Getenv(githubTokenEnv),
		client:   &http.Client{Timeout: 5 * time.Minute},
		records:  records,
		releases: map[string]*githubRelease{},
		archives: map[string][]byte{},
	}
	if apiBase := strings.TrimRight(os.Getenv(apiBaseEnv), "/"); apiBase != "" {
		inst.apiBase = apiBase
		inst.override = apiBase
	}
	return inst
}

// rejectUnknownTools reports whether names contains a tool outside the
// catalogue. When it does, the whole request is rejected before anything
// happens: known names are marked blocked, unknown ones named, and the
// report is returned for emission (the caller exits 1).
func rejectUnknownTools(verb, dir, blocked string, names []string) (installReport, bool) {
	anyUnknown := false
	for _, name := range names {
		if _, known := catalogue[name]; !known {
			anyUnknown = true
			break
		}
	}
	if !anyUnknown {
		return installReport{}, false
	}
	rep := installReport{ToolDir: dir, OK: false}
	for _, name := range names {
		msg := blocked
		if _, known := catalogue[name]; !known {
			msg = fmt.Sprintf("unknown tool %q", name)
		}
		rep.Tools = append(rep.Tools, installOutcome{Tool: name, Status: "error", Error: msg})
		fmt.Fprintf(os.Stderr, "picrunch %s: %s: %s\n", verb, name, msg)
	}
	return rep, true
}

// toolErrorReport builds the report emitted when the version records
// cannot be loaded: every requested tool errors with err.
func toolErrorReport(verb, dir string, names []string, err error) installReport {
	rep := installReport{ToolDir: dir, OK: false}
	for _, name := range names {
		rep.Tools = append(rep.Tools, installOutcome{Tool: name, Status: "error", Error: err.Error()})
		fmt.Fprintf(os.Stderr, "picrunch %s: %s: %v\n", verb, name, err)
	}
	return rep
}

func runInstall(args []string) int {
	dir := installTargetDir()
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprintln(os.Stderr, "usage: picrunch install [<tool>...]")
			fmt.Fprintln(os.Stderr, "With no arguments, installs every catalogue tool for this platform.")
			return 1
		}
	}
	// An unknown tool name is a usage error: reject the whole request
	// before installing anything.
	if rep, rejected := rejectUnknownTools("install", dir, "not installed: request contains an unknown tool name", args); rejected {
		emitInstallReport(rep)
		return 1
	}
	requested := args
	if len(requested) == 0 {
		requested = catalogueOrder
	}
	records, err := loadInstallRecords(dir)
	if err != nil {
		emitInstallReport(toolErrorReport("install", dir, requested, err))
		return 1
	}
	inst := newInstaller(dir, records)
	rep := installReport{ToolDir: dir, OK: true}
	anyPartial := false
	for _, name := range requested {
		o := inst.installOne(name)
		switch o.Status {
		case "installed":
		case "error":
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(os.Stderr, "picrunch install: %s: %s\n", name, o.Error)
		default: // unavailable
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(os.Stderr, "picrunch install: %s: unavailable: %s\n", name, o.Fallback)
		}
		rep.Tools = append(rep.Tools, o)
	}
	emitInstallReport(rep)
	if anyPartial {
		return 2
	}
	return 0
}

// runUpdate is the update subcommand: with no arguments it checks every
// tool in the version records; with arguments it checks those tools (an
// unrecorded catalogue tool installs the latest release, a tool resolved
// from the system PATH is reported system-managed and left alone).
func runUpdate(args []string) int {
	dir := installTargetDir()
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprintln(os.Stderr, "usage: picrunch update [<tool>...]")
			fmt.Fprintln(os.Stderr, "With no arguments, updates every tool recorded in installed.json.")
			return 1
		}
	}
	// An unknown tool name is a usage error: reject the whole request
	// before updating anything.
	if rep, rejected := rejectUnknownTools("update", dir, "not updated: request contains an unknown tool name", args); rejected {
		emitInstallReport(rep)
		return 1
	}
	records, err := loadInstallRecords(dir)
	if err != nil {
		emitInstallReport(toolErrorReport("update", dir, args, err))
		return 1
	}
	requested := args
	if len(requested) == 0 {
		for _, name := range catalogueOrder {
			if _, ok := records[name]; ok {
				requested = append(requested, name)
			}
		}
		var extra []string
		for name := range records {
			if _, known := catalogue[name]; !known {
				extra = append(extra, name)
			}
		}
		sort.Strings(extra)
		requested = append(requested, extra...)
	}
	inst := newInstaller(dir, records)
	rep := installReport{ToolDir: dir, OK: true}
	anyPartial := false
	for _, name := range requested {
		o := inst.updateOne(name)
		switch o.Status {
		case "current", "updated", "installed":
		case "system-managed":
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(os.Stderr, "picrunch update: %s: system-managed: %s\n", name, o.Fallback)
		case "unavailable":
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(os.Stderr, "picrunch update: %s: unavailable: %s\n", name, o.Fallback)
		default: // error
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(os.Stderr, "picrunch update: %s: %s\n", name, o.Error)
		}
		rep.Tools = append(rep.Tools, o)
	}
	emitInstallReport(rep)
	if anyPartial {
		return 2
	}
	return 0
}

func (inst *installer) updateOne(name string) installOutcome {
	entry, known := catalogue[name]
	if !known {
		return installOutcome{Tool: name, Status: "error", Error: fmt.Sprintf("unknown tool %q", name)}
	}
	// A tool resolved from the system PATH has no picrunch-managed copy
	// in any tool directory (they are searched first): it is the
	// distro's to upgrade — never downloaded over or prompted for. This
	// covers recorded tools whose tool-dir binary is gone too; a
	// recorded binary still present resolves from the tool directory
	// and is managed below.
	if p, source := lookTool(toolDirs(), name); source == "system-path" {
		return installOutcome{Tool: name, Status: "system-managed", Path: p, Fallback: upgradeGuidance(name, entry)}
	}
	rec, recorded := inst.records[name]
	src, hasSrc := entry.sources[runtime.GOOS+"/"+runtime.GOARCH]
	if !recorded {
		if !hasSrc {
			return installOutcome{Tool: name, Status: "unavailable", Fallback: platformFallback(entry)}
		}
		return inst.installOne(name)
	}
	if !hasSrc {
		return installOutcome{Tool: name, Status: "unavailable", Version: rec.Version, Fallback: platformFallback(entry)}
	}
	// Current check: the latest resolvable version equals the record and
	// every catalogued file is present as a regular file in the tool
	// directory, so nothing is rewritten.
	latest := src.ver
	if src.repo != "" {
		rel, err := inst.fetchRelease(src.repo)
		if err != nil {
			return installOutcome{Tool: name, Status: "error", Error: err.Error()}
		}
		latest = rel.TagName
	}
	binPath := filepath.Join(inst.dir, src.files[0])
	if latest != "" && rec.Version == latest && inst.toolFilesPresent(src) {
		return installOutcome{Tool: name, Status: "current", Version: latest, Asset: rec.Asset, Path: binPath}
	}
	// Outdated (or the recorded binary is missing): fetch first, so a
	// failed download leaves the existing binary and record untouched.
	fetched, done := inst.fetchToolFiles(name)
	if done != nil {
		return *done
	}
	// Unversioned direct sources (pngquant) have no latest version to
	// compare: byte-identical downloads are current and stay unwritten.
	if fetched.src.repo == "" && fetched.src.ver == "" && filesMatchDisk(inst.dir, fetched.files) {
		return installOutcome{Tool: name, Status: "current", Version: rec.Version, Asset: fetched.asset, Path: binPath}
	}
	o := inst.writeToolFiles(name, fetched)
	if o.Status == "error" {
		return o
	}
	o.Status = "updated"
	return o
}

// upgradeGuidance is the distro upgrade guidance for a system-managed
// tool: the catalogue fallback where one is recorded, else the generic
// package-manager command for this OS.
func upgradeGuidance(name string, entry catalogueEntry) string {
	if fb, ok := catalogueFallback(entry); ok {
		return fb
	}
	switch runtime.GOOS {
	case "linux":
		return "sudo apt install " + name
	case "darwin":
		return "brew upgrade " + name
	case "windows":
		return "scoop upgrade " + name
	}
	return platformFallback(entry)
}

// toolFilesPresent reports whether every catalogued file for src exists
// as a regular file in the tool directory.
func (inst *installer) toolFilesPresent(src installSource) bool {
	for _, f := range src.files {
		st, err := os.Stat(filepath.Join(inst.dir, f))
		if err != nil || !st.Mode().IsRegular() {
			return false
		}
	}
	return true
}

func filesMatchDisk(dir string, files map[string][]byte) bool {
	for base, body := range files {
		data, err := os.ReadFile(filepath.Join(dir, base))
		if err != nil || !bytes.Equal(data, body) {
			return false
		}
	}
	return true
}

func emitInstallReport(rep installReport) {
	if rep.Tools == nil {
		rep.Tools = []installOutcome{}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}

func (inst *installer) installOne(name string) installOutcome {
	fetched, done := inst.fetchToolFiles(name)
	if done != nil {
		return *done
	}
	return inst.writeToolFiles(name, fetched)
}

// fetchedTool is one release's resolved download: where it came from,
// what it is called, and the wanted files' bytes.
type fetchedTool struct {
	src     installSource
	version string
	asset   string
	files   map[string][]byte
}

// fetchToolFiles resolves and downloads the latest release's wanted files
// without writing anything. A non-nil done is the finished outcome
// (unavailable or error); on success update paths can still bail out
// (e.g. identical bytes) leaving the tool directory untouched.
func (inst *installer) fetchToolFiles(name string) (fetchedTool, *installOutcome) {
	entry, known := catalogue[name]
	if !known {
		o := installOutcome{Tool: name, Status: "error", Error: fmt.Sprintf("unknown tool %q", name)}
		return fetchedTool{}, &o
	}
	src, has := entry.sources[runtime.GOOS+"/"+runtime.GOARCH]
	if !has {
		o := installOutcome{Tool: name, Status: "unavailable", Fallback: platformFallback(entry)}
		return fetchedTool{src: src}, &o
	}
	version, asset, downloadURL, err := inst.sourceLocation(src)
	if err != nil {
		o := installOutcome{Tool: name, Status: "error", Error: err.Error()}
		return fetchedTool{src: src}, &o
	}
	data, err := inst.fetchArchive(downloadURL, src.repo != "")
	if err != nil {
		o := installOutcome{Tool: name, Status: "error", Error: err.Error()}
		return fetchedTool{src: src, version: version, asset: asset}, &o
	}
	files, err := extractWanted(data, asset, src)
	if err != nil {
		o := installOutcome{Tool: name, Status: "error", Error: err.Error()}
		return fetchedTool{src: src, version: version, asset: asset}, &o
	}
	return fetchedTool{src: src, version: version, asset: asset, files: files}, nil
}

// writeToolFiles lands fetched files in the tool directory by atomic
// rename, then records the install. Any failure restores the in-memory
// record, so a later tool's save cannot persist a record for files that
// did not land (the record file itself is only replaced by a successful
// save after the binaries).
func (inst *installer) writeToolFiles(name string, fetched fetchedTool) installOutcome {
	prev, hadPrev := inst.records[name]
	fail := func(err error) installOutcome {
		if hadPrev {
			inst.records[name] = prev
		} else {
			delete(inst.records, name)
		}
		return installOutcome{Tool: name, Status: "error", Error: err.Error()}
	}
	if err := os.MkdirAll(inst.dir, 0o755); err != nil {
		return fail(err)
	}
	names := make([]string, 0, len(fetched.files))
	for base := range fetched.files {
		names = append(names, base)
	}
	sort.Strings(names)
	for _, base := range names {
		if err := writeFileAtomic(filepath.Join(inst.dir, base), fetched.files[base], 0o755); err != nil {
			return fail(err)
		}
	}
	inst.records[name] = installRecord{
		Version:     fetched.version,
		Asset:       fetched.asset,
		InstalledAt: time.Now().UTC().Format(time.RFC3339),
	}
	if err := saveInstallRecords(inst.dir, inst.records); err != nil {
		return fail(err)
	}
	return installOutcome{
		Tool: name, Status: "installed", Version: fetched.version, Asset: fetched.asset,
		Path: filepath.Join(inst.dir, fetched.src.files[0]),
	}
}

// sourceLocation resolves (version, asset name, download URL) for src.
func (inst *installer) sourceLocation(src installSource) (string, string, string, error) {
	if src.repo == "" {
		u := strings.ReplaceAll(src.url, "{v}", src.ver)
		if inst.override != "" {
			if parsed, err := url.Parse(u); err == nil {
				u = inst.override + parsed.EscapedPath()
			}
		}
		asset := path.Base(u)
		if parsed, err := url.Parse(u); err == nil {
			asset = path.Base(parsed.Path)
		}
		return src.ver, asset, u, nil
	}
	rel, err := inst.fetchRelease(src.repo)
	if err != nil {
		return "", "", "", err
	}
	asset := strings.ReplaceAll(src.asset, "{v}", strings.TrimPrefix(rel.TagName, "v"))
	for _, a := range rel.Assets {
		if a.Name == asset {
			if a.BrowserDownloadURL == "" {
				return "", "", "", fmt.Errorf("asset %s in release %s has no download URL", asset, rel.TagName)
			}
			return rel.TagName, asset, a.BrowserDownloadURL, nil
		}
	}
	return "", "", "", fmt.Errorf("release %s of %s has no asset %s", rel.TagName, src.repo, asset)
}

func (inst *installer) fetchRelease(repo string) (*githubRelease, error) {
	if rel, ok := inst.releases[repo]; ok {
		return rel, nil
	}
	req, err := http.NewRequest(http.MethodGet, inst.apiBase+"/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if inst.token != "" {
		req.Header.Set("Authorization", "Bearer "+inst.token)
	}
	resp, err := inst.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("release lookup for %s: %w", repo, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("release lookup for %s: %s", repo, resp.Status)
	}
	var rel githubRelease
	if err := json.NewDecoder(resp.Body).Decode(&rel); err != nil {
		return nil, fmt.Errorf("release lookup for %s: %w", repo, err)
	}
	if rel.TagName == "" {
		return nil, fmt.Errorf("release lookup for %s: empty tag_name", repo)
	}
	inst.releases[repo] = &rel
	return &rel, nil
}

func (inst *installer) fetchArchive(downloadURL string, github bool) ([]byte, error) {
	if data, ok := inst.archives[downloadURL]; ok {
		return data, nil
	}
	req, err := http.NewRequest(http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, err
	}
	if github && inst.token != "" {
		req.Header.Set("Authorization", "Bearer "+inst.token)
	}
	resp, err := inst.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", downloadURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download %s: %s", downloadURL, resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("download %s: %w", downloadURL, err)
	}
	inst.archives[downloadURL] = data
	return data, nil
}

// validateArchiveEntry rejects absolute names and names that escape the
// extraction root, and returns the cleaned slash path.
func validateArchiveEntry(name string) (string, error) {
	n := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(n, "/") {
		return "", fmt.Errorf("archive entry %q escapes the tool directory", name)
	}
	clean := path.Clean(n)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("archive entry %q escapes the tool directory", name)
	}
	return clean, nil
}

// extractWanted reads an archive (zip, tar.gz or tar.bz2) fully in memory
// and returns only the wanted basenames (plus binDir companions), keyed by
// basename. Nothing is written here, so a rejected archive leaves the
// tool directory untouched.
func extractWanted(data []byte, asset string, src installSource) (map[string][]byte, error) {
	wanted := map[string]bool{}
	for _, f := range src.files {
		wanted[f] = true
	}
	got := map[string][]byte{}
	collect := func(clean string, body []byte) error {
		base := path.Base(clean)
		companion := src.binDir != "" && strings.Contains("/"+clean, "/"+src.binDir+"/")
		if wanted[base] || companion {
			if prev, ok := got[base]; ok && !bytes.Equal(prev, body) {
				return fmt.Errorf("archive %s has duplicate entries for %s", asset, base)
			}
			got[base] = body
		}
		return nil
	}
	isZip := bytes.HasPrefix(data, []byte("PK\x03\x04"))
	isGzip := bytes.HasPrefix(data, []byte("\x1f\x8b"))
	isBzip2 := bytes.HasPrefix(data, []byte("BZh"))
	switch {
	case isZip:
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, fmt.Errorf("read archive %s: %v", asset, err)
		}
		for _, f := range zr.File {
			clean, err := validateArchiveEntry(f.Name)
			if err != nil {
				return nil, err
			}
			if f.FileInfo().Mode()&fs.ModeSymlink != 0 {
				return nil, fmt.Errorf("archive entry %q is a symlink", f.Name)
			}
			if f.FileInfo().IsDir() {
				continue
			}
			rc, err := f.Open()
			if err != nil {
				return nil, fmt.Errorf("read archive entry %q: %v", f.Name, err)
			}
			body, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				return nil, fmt.Errorf("read archive entry %q: %v", f.Name, err)
			}
			if err := collect(clean, body); err != nil {
				return nil, err
			}
		}
	case isGzip:
		gr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, fmt.Errorf("read archive %s: %v", asset, err)
		}
		defer func() { _ = gr.Close() }()
		if err := readTarEntries(gr, collect); err != nil {
			return nil, err
		}
	case isBzip2:
		if err := readTarEntries(bzip2.NewReader(bytes.NewReader(data)), collect); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unsupported archive format for %s (only zip, tar.gz and tar.bz2 can be extracted)", asset)
	}
	for _, f := range src.files {
		if _, ok := got[f]; !ok {
			return nil, fmt.Errorf("archive %s does not contain %s", asset, f)
		}
	}
	return got, nil
}

func readTarEntries(r io.Reader, collect func(clean string, body []byte) error) error {
	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read archive: %v", err)
		}
		clean, err := validateArchiveEntry(hdr.Name)
		if err != nil {
			return err
		}
		if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
			return fmt.Errorf("archive entry %q is a link", hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return fmt.Errorf("read archive entry %q: %v", hdr.Name, err)
		}
		if err := collect(clean, body); err != nil {
			return err
		}
	}
}

// writeFileAtomic writes data to a temp file in the destination directory
// and lands it by rename, removing the temp file on any failure.
func writeFileAtomic(dest string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".picrunch-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return atomicCommit(tmpName, dest)
}

func recordsPath(dir string) string { return filepath.Join(dir, installedRecords) }

func loadInstallRecords(dir string) (map[string]installRecord, error) {
	records := map[string]installRecord{}
	raw, err := os.ReadFile(recordsPath(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return records, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", installedRecords, err)
	}
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("parse %s: %w", installedRecords, err)
	}
	if records == nil {
		records = map[string]installRecord{}
	}
	return records, nil
}

func saveInstallRecords(dir string, records map[string]installRecord) error {
	raw, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(recordsPath(dir), append(raw, '\n'), 0o644)
}
