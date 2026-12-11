package main

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"io/fs"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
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

type Tools struct {
	Pngquant      string
	Oxipng        string
	Ect           string
	Cwebp         string
	Dwebp         string
	Avifenc       string
	Avifdec       string
	Cjpeg         string
	CjpegSuitable bool // set by probeCjpeg when a JPEG input needs the MozJPEG lane; false if missing/stock
	Jpegtran      string
	Cjxl          string
	Vipsthumbnail string
	Gifsicle      string
	Gif2webp      string
	Svgo          string
	Ssimulacra2   string
	Dssim         string
	Icotool       string
	Magick        string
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
		runDoctor()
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

	tools, missing, _ := discoverTools()
	// cjxl is optional (lossless JPEG only), so it is not core-missing for
	// doctor, but a lossless manifest names it whenever it is absent.
	if cfg.Lossless && tools.Cjxl == "" {
		missing = append(missing, "cjxl")
	}
	// Likewise, a perceptual manifest names both metric tools when neither
	// is present (the run then degrades to the fixed presets).
	if cfg.Perceptual && tools.Ssimulacra2 == "" && tools.Dssim == "" {
		missing = append(missing, "ssimulacra2", "dssim")
	}
	files, baseDir, err := collectFiles(cfg.InPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "picrunch: %v\n", err)
		os.Exit(1)
	}
	if len(files) == 0 {
		fmt.Fprintln(os.Stderr, "picrunch: no supported image files found")
		os.Exit(1)
	}

	// Probe cjpeg once per run, only when a JPEG input needs the MozJPEG
	// lane: never under -lossless (no lossy step runs) or -dry-run
	// (nothing encodes).
	if !cfg.Lossless && !cfg.DryRun {
		for _, f := range files {
			if ext := strings.ToLower(filepath.Ext(f)); ext == ".jpg" || ext == ".jpeg" {
				tools.CjpegSuitable = cjpegSuitability(tools.Cjpeg) == "suitable"
				break
			}
		}
	}

	workers, encThreads := calcParallelism(len(files), runtime.NumCPU(), cfg.Jobs)
	results := make([]FileResult, len(files))
	collisions := collisionErrors(files, baseDir, cfg, tools)
	process := func(i int, f string) {
		if msg, hit := collisions[i]; hit {
			results[i] = FileResult{Source: f, BytesIn: fileSizeOrZero(f), Outputs: []OutputItem{}, Error: msg}
			return
		}
		results[i] = processFile(f, baseDir, cfg, tools, encThreads)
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

	sum := Summary{
		OK:          true,
		Mode:        modeName(cfg),
		Workers:     workers,
		EncThreads:  encThreads,
		Files:       len(files),
		Items:       results,
		MissingNote: missing,
	}
	for _, r := range results {
		sum.BytesIn += r.BytesIn
		if r.Error != "" {
			sum.OK = false
		}
		for _, o := range r.Outputs {
			if strings.HasPrefix(o.Status, "error:") {
				sum.OK = false
				fmt.Fprintf(os.Stderr, "picrunch: %s: %s\n", o.Target, strings.TrimPrefix(o.Status, "error: "))
			}
			if o.Status == "optimised" || o.Status == "skipped" {
				sum.BytesOut += o.BytesOut
			}
		}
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

type ToolStatus struct {
	Path   string `json:"path,omitempty"`
	Source string `json:"source"`
}

// toolDirEnv overrides the tool directory (first in lookup order).
const toolDirEnv = "PICRUNCH_BIN_DIR"

type toolDir struct{ path, source string }

// userToolDir is the per-user tool directory under the OS user-config
// location: where install downloads tools, outside the skill folder so
// skill updates cannot clobber them.
func userToolDir() (string, bool) {
	cfg, err := os.UserConfigDir()
	if err != nil || cfg == "" {
		return "", false
	}
	return filepath.Join(cfg, "picrunch", "tools"), true
}

// installTargetDir is where install writes: the $PICRUNCH_BIN_DIR override
// when set, else the per-user tool directory, else bin/ beside the
// executable.
func installTargetDir() string {
	if dir := os.Getenv(toolDirEnv); dir != "" {
		return dir
	}
	if dir, ok := userToolDir(); ok {
		return dir
	}
	if exe, err := os.Executable(); err == nil {
		return filepath.Join(filepath.Dir(exe), "bin")
	}
	return "tools"
}

// toolDirs lists the tool directories tried in order, before system PATH:
// the $PICRUNCH_BIN_DIR override, then the per-user tool directory, then
// bin/ beside the executable.
func toolDirs() []toolDir {
	var dirs []toolDir
	if dir := os.Getenv(toolDirEnv); dir != "" {
		dirs = append(dirs, toolDir{dir, "env-override"})
	}
	if dir, ok := userToolDir(); ok {
		dirs = append(dirs, toolDir{dir, "user-tools"})
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, toolDir{filepath.Join(filepath.Dir(exe), "bin"), "local-bin"})
	}
	return dirs
}

func lookTool(dirs []toolDir, name string) (string, string) {
	for _, d := range dirs {
		candidates := []string{filepath.Join(d.path, name)}
		if runtime.GOOS == "windows" {
			candidates = append([]string{filepath.Join(d.path, name+".exe")}, candidates...)
		}
		for _, c := range candidates {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c, d.source
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, "system-path"
	}
	return "", "missing"
}

func discoverTools() (Tools, []string, map[string]ToolStatus) {
	dirs := toolDirs()
	status := make(map[string]ToolStatus)
	look := func(name string) string {
		p, src := lookTool(dirs, name)
		status[name] = ToolStatus{Path: p, Source: src}
		return p
	}
	t := Tools{
		Pngquant:      look("pngquant"),
		Oxipng:        look("oxipng"),
		Ect:           look("ect"),
		Cwebp:         look("cwebp"),
		Dwebp:         look("dwebp"),
		Avifenc:       look("avifenc"),
		Avifdec:       look("avifdec"),
		Cjpeg:         look("cjpeg"),
		Jpegtran:      look("jpegtran"),
		Cjxl:          look("cjxl"),
		Vipsthumbnail: look("vipsthumbnail"),
		Gifsicle:      look("gifsicle"),
		Gif2webp:      look("gif2webp"),
		Svgo:          look("svgo"),
		Ssimulacra2:   look("ssimulacra2"),
		Dssim:         look("dssim"),
		Icotool:       look("icotool"),
		Magick:        look("magick"),
	}
	var missing []string
	for _, name := range []string{"pngquant", "oxipng", "cwebp", "avifenc", "cjpeg", "jpegtran"} {
		if status[name].Source == "missing" {
			missing = append(missing, name)
		}
	}
	return t, missing, status
}

// cjpegArgs is the MozJPEG lane's argument shape, shared by the probe, the
// quality-80 path, and the perceptual search so they cannot drift apart.
func cjpegArgs(quality, out, in string) []string {
	return []string{"-quality", quality, "-progressive", "-outfile", out, in}
}

// probeCjpeg reports whether the cjpeg at path is suitable for the lossy
// JPEG lane. Detection method (also documented in -h): encode a tiny JPEG
// with the lane's own arguments. A MozJPEG cjpeg accepting JPEG input
// succeeds; stock libjpeg cjpeg only accepts PPM/BMP/GIF/Targa input and
// rejects JPEG. Any probe failure (including a binary that cannot run)
// reports stock: the lane cannot use such a cjpeg either way.
func probeCjpeg(path string) bool {
	dir, err := os.MkdirTemp("", "picrunch-cjpeg-probe-*")
	if err != nil {
		return false
	}
	defer func() { _ = os.RemoveAll(dir) }()
	src := filepath.Join(dir, "probe.jpg")
	f, err := os.Create(src)
	if err != nil {
		return false
	}
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Set(0, 0, color.White)
	if err := jpeg.Encode(f, img, nil); err != nil {
		_ = f.Close()
		return false
	}
	if err := f.Close(); err != nil {
		return false
	}
	out := filepath.Join(dir, "probe-out.jpg")
	_, _, code, err := runCmd(path, cjpegArgs("80", out, src)...)
	return err == nil && code == 0 && fileSize(out) != math.MaxInt64
}

func cjpegSuitability(path string) string {
	switch {
	case path == "":
		return "missing"
	case probeCjpeg(path):
		return "suitable"
	default:
		return "stock"
	}
}

func runDoctor() {
	_, missing, status := discoverTools()
	binDir := ""
	if dirs := toolDirs(); len(dirs) > 0 {
		binDir = dirs[0].path
	}
	report := struct {
		Version     string                `json:"version"`
		OS          string                `json:"os"`
		Arch        string                `json:"arch"`
		Cores       int                   `json:"cores"`
		LocalBin    string                `json:"local_bin"`
		MissingCore []string              `json:"missing_core,omitempty"`
		Tools       map[string]ToolStatus `json:"tools"`
		// CjpegSuitability: "suitable" (MozJPEG, accepts JPEG input),
		// "stock" (stock libjpeg cjpeg), or "missing". See probeCjpeg.
		CjpegSuitability string `json:"cjpeg_suitability"`
	}{
		Version:          version,
		OS:               runtime.GOOS,
		Arch:             runtime.GOARCH,
		Cores:            runtime.NumCPU(),
		LocalBin:         binDir,
		MissingCore:      missing,
		Tools:            status,
		CjpegSuitability: cjpegSuitability(status["cjpeg"].Path),
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(report)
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

func isSupportedExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico":
		return true
	default:
		return false
	}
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

// plannedTargets lists every output a source may write, by extension,
// mode and available tools, before any encoder runs. PNG includes the
// AVIF Variant: whether the quantiser refuses the image (exit 99) is
// only known after pngquant runs, so preflight must assume it may.
func plannedTargets(src, baseDir string, cfg Config, t Tools) []string {
	destDir, err := destDirFor(src, baseDir, cfg)
	if err != nil {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(src))
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	join := func(name string) string { return filepath.Join(destDir, name) }
	var targets []string
	switch ext {
	case ".png":
		targets = append(targets, join(stem+".png"))
		if t.Cwebp != "" {
			targets = append(targets, join(stem+".webp"))
		}
		if !cfg.Lossless && t.Pngquant != "" && t.Avifenc != "" {
			targets = append(targets, join(stem+".avif"))
		}
	case ".jpg", ".jpeg":
		targets = append(targets, join(stem+ext))
		if cfg.Lossless {
			if t.Cjxl != "" {
				targets = append(targets, join(stem+".jxl"))
			}
		} else {
			if t.Cwebp != "" {
				targets = append(targets, join(stem+".webp"))
			}
			if t.Avifenc != "" {
				targets = append(targets, join(stem+".avif"))
			}
		}
	case ".gif":
		if t.Gifsicle != "" {
			targets = append(targets, join(stem+".gif"))
		}
		if !cfg.Lossless && t.Gif2webp != "" {
			targets = append(targets, join(stem+".webp"))
		}
	case ".svg":
		if t.Svgo != "" {
			targets = append(targets, join(stem+".svg"))
		}
	case ".ico":
		targets = append(targets, join(stem+".ico"))
	}
	return targets
}

// collisionErrors maps each file index whose planned outputs clash with
// a different source to its per-file error. Target keys are lowercased
// so same-stem sources cannot overwrite each other on case-insensitive
// filesystems either. Preflight also applies under -dry-run: nothing is
// written either way, and would-be collisions are reported up front.
func collisionErrors(files []string, baseDir string, cfg Config, t Tools) map[int]string {
	planned := make([][]string, len(files))
	byTarget := map[string][]int{}
	for i, f := range files {
		planned[i] = plannedTargets(f, baseDir, cfg, t)
		for _, tgt := range planned[i] {
			key := strings.ToLower(filepath.Clean(tgt))
			byTarget[key] = append(byTarget[key], i)
		}
	}
	errs := map[int]string{}
	for i := range files {
		for _, tgt := range planned[i] {
			idxs := byTarget[strings.ToLower(filepath.Clean(tgt))]
			if len(idxs) < 2 {
				continue
			}
			var others []string
			for _, j := range idxs {
				if j != i {
					others = append(others, files[j])
				}
			}
			errs[i] = fmt.Sprintf("output collision: %s also targeted by %s", tgt, strings.Join(others, ", "))
			break
		}
	}
	return errs
}

func processFile(src, baseDir string, cfg Config, tools Tools, encThreads int) FileResult {
	res := FileResult{
		Source:  src,
		BytesIn: fileSizeOrZero(src),
		Outputs: []OutputItem{},
	}
	ext := strings.ToLower(filepath.Ext(src))
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))

	destDir, err := destDirFor(src, baseDir, cfg)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if cfg.DryRun {
		res.Outputs = append(res.Outputs, OutputItem{
			Target: filepath.Join(destDir, filepath.Base(src)),
			Format: strings.TrimPrefix(ext, "."),
			Status: "dry-run",
		})
		return res
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		res.Error = err.Error()
		return res
	}

	// Stage temp files beside destination so atomic rename stays on the same Windows drive.
	tmpDir, err := os.MkdirTemp(destDir, ".picrunch-*")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer os.RemoveAll(tmpDir)

	workSrc := src
	if cfg.MaxWidth > 0 && ext != ".svg" && ext != ".gif" && ext != ".ico" && tools.Vipsthumbnail != "" {
		resized := filepath.Join(tmpDir, "resized"+ext)
		_, _, code, err := runCmd(tools.Vipsthumbnail, src, "--size", fmt.Sprintf("%dx>", cfg.MaxWidth), "-o", resized)
		if err == nil && code == 0 && fileSize(resized) < math.MaxInt64 {
			workSrc = resized
		}
	}

	switch ext {
	case ".png":
		res.Outputs = handlePNG(src, workSrc, destDir, stem, tmpDir, res.BytesIn, cfg, tools, encThreads)
	case ".jpg", ".jpeg":
		res.Outputs = handleJPEG(src, workSrc, destDir, stem, ext, tmpDir, res.BytesIn, cfg, tools, encThreads)
	case ".gif":
		res.Outputs = handleGIF(src, workSrc, destDir, stem, tmpDir, res.BytesIn, cfg, tools)
	case ".svg":
		res.Outputs = handleSVG(src, destDir, stem, tmpDir, res.BytesIn, cfg, tools)
	case ".ico":
		res.Outputs = handleICO(src, destDir, stem, tmpDir, res.BytesIn, cfg, tools, encThreads)
	}
	if res.Outputs == nil {
		res.Outputs = []OutputItem{}
	}
	return res
}

func handlePNG(origSrc, workSrc, destDir, stem, tmpDir string, bytesIn int64, cfg Config, t Tools, threads int) []OutputItem {
	var outs []OutputItem
	pngDest := filepath.Join(destDir, stem+".png")
	webpDest := filepath.Join(destDir, stem+".webp")

	if cfg.Lossless {
		bestPNG, pipe := losslessPNG(workSrc, tmpDir, t, threads, true)
		outs = append(outs, commitOrKeep(origSrc, bestPNG, pngDest, "png", pipe, bytesIn, 0, cfg.InPlace))

		if t.Cwebp != "" {
			wOut := filepath.Join(tmpDir, "lossless.webp")
			args := cwebpLosslessArgs(workSrc, wOut, 9, threads)
			if _, _, code, err := runCmd(t.Cwebp, args...); err == nil && code == 0 && fileSize(wOut) < math.MaxInt64 {
				outs = append(outs, commitNew(wOut, webpDest, "webp", "cwebp-lossless-z9", bytesIn, 0))
			}
		}
		return outs
	}

	// Default / max mode: try pngquant first. Exit 99 means photographic PNG -> photographic pipeline.
	photoLike := false
	pqSpeed := "3"
	if cfg.Max {
		pqSpeed = "1"
	}

	var bestPNG, pngPipe string
	if t.Pngquant != "" {
		pqOut := filepath.Join(tmpDir, "pq.png")
		_, _, code, err := runCmd(t.Pngquant, "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqOut, "--", workSrc)
		if code == 99 {
			photoLike = true
		} else if err == nil && code == 0 && fileSize(pqOut) < math.MaxInt64 {
			bestPNG, pngPipe = pqOut, "pngquant"
			// Also test --nofs for flat graphics and keep whichever is smaller.
			pqNoFS := filepath.Join(tmpDir, "pq-nofs.png")
			if _, _, c2, e2 := runCmd(t.Pngquant, "--nofs", "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqNoFS, "--", workSrc); e2 == nil && c2 == 0 {
				if fileSize(pqNoFS) < fileSize(bestPNG) {
					bestPNG, pngPipe = pqNoFS, "pngquant-nofs"
				}
			}
			optPNG, optPipe := losslessPNG(bestPNG, tmpDir, t, threads, cfg.Max)
			if optPNG != "" && fileSize(optPNG) <= fileSize(bestPNG) {
				bestPNG = optPNG
				pngPipe = pngPipe + "+" + optPipe
			}
		}
	}

	if bestPNG == "" {
		bestPNG, pngPipe = losslessPNG(workSrc, tmpDir, t, threads, cfg.Max)
	}
	outs = append(outs, commitOrKeep(origSrc, bestPNG, pngDest, "png", pngPipe, bytesIn, 0, cfg.InPlace))

	if photoLike {
		// Photographic PNG: emit photographic WebP + AVIF.
		outs = append(outs, encodePhotoModern(workSrc, workSrc, destDir, stem, tmpDir, bytesIn, cfg, t, threads)...)
		return outs
	}

	// Non-photo PNG: race quantised -> lossless WebP, near-lossless WebP and pure lossless WebP.
	if t.Cwebp != "" {
		zLevel := 6
		if cfg.Max {
			zLevel = 9
		}
		var bestW, bestWPipe string
		bestWSize := int64(math.MaxInt64)

		consider := func(path, pipe string) {
			if sz := fileSize(path); sz < bestWSize {
				bestWSize = sz
				bestW = path
				bestWPipe = pipe
			}
		}

		// Lane 1: pngquant --nofs -> cwebp -lossless
		if t.Pngquant != "" {
			qSrc := filepath.Join(tmpDir, "pq-nofs.png")
			if fileSize(qSrc) == math.MaxInt64 {
				_, _, _, _ = runCmd(t.Pngquant, "--nofs", "--quality=65-85", "--speed", pqSpeed, "--force", "--output", qSrc, "--", workSrc)
			}
			if fileSize(qSrc) < math.MaxInt64 {
				w1 := filepath.Join(tmpDir, "pq-lossless.webp")
				if _, _, code, err := runCmd(t.Cwebp, cwebpLosslessArgs(qSrc, w1, zLevel, threads)...); err == nil && code == 0 {
					consider(w1, fmt.Sprintf("pngquant-nofs+cwebp-lossless-z%d", zLevel))
				}
			}
		}

		// Lane 2: cwebp -near_lossless 60
		w2 := filepath.Join(tmpDir, "near.webp")
		nlArgs := []string{"-near_lossless", "60", "-z", strconv.Itoa(zLevel), "-quiet"}
		if threads > 1 {
			nlArgs = append(nlArgs, "-mt")
		}
		nlArgs = append(nlArgs, workSrc, "-o", w2)
		if _, _, code, err := runCmd(t.Cwebp, nlArgs...); err == nil && code == 0 {
			consider(w2, fmt.Sprintf("cwebp-near-lossless-z%d", zLevel))
		}

		// Lane 3: pure cwebp -lossless
		w3 := filepath.Join(tmpDir, "pure.webp")
		if _, _, code, err := runCmd(t.Cwebp, cwebpLosslessArgs(workSrc, w3, zLevel, threads)...); err == nil && code == 0 {
			consider(w3, fmt.Sprintf("cwebp-lossless-z%d", zLevel))
		}

		if bestW != "" {
			outs = append(outs, commitNew(bestW, webpDest, "webp", bestWPipe, bytesIn, 0))
		}
	}
	return outs
}

func losslessPNG(inFile, tmpDir string, t Tools, threads int, thorough bool) (string, string) {
	bestPath := ""
	bestPipe := ""
	bestSize := int64(math.MaxInt64)

	if t.Oxipng != "" {
		oxiOut := filepath.Join(tmpDir, "oxi.png")
		args := []string{"--strip", "safe", "-t", strconv.Itoa(threads), "--out", oxiOut}
		if thorough {
			args = append([]string{"-o", "max", "-Z"}, args...)
		} else {
			args = append([]string{"-o", "2"}, args...)
		}
		args = append(args, inFile)
		if _, _, code, err := runCmd(t.Oxipng, args...); err == nil && code == 0 {
			if sz := fileSize(oxiOut); sz < bestSize {
				bestSize, bestPath, bestPipe = sz, oxiOut, "oxipng"
			}
		}
	}

	if t.Ect != "" {
		ectLevel := "-3"
		ectTag := "ect-3"
		if thorough {
			ectLevel = "-9"
			ectTag = "ect-9"
		}
		ectCopy := filepath.Join(tmpDir, "ect.png")
		srcForEct := inFile
		if bestPath != "" {
			srcForEct = bestPath
		}
		if err := copyFile(srcForEct, ectCopy); err == nil {
			if _, _, code, err := runCmd(t.Ect, ectLevel, "-strip", "-quiet", ectCopy); err == nil && code == 0 {
				if sz := fileSize(ectCopy); sz < bestSize {
					bestSize, bestPath = sz, ectCopy
					if bestPipe != "" {
						bestPipe = bestPipe + "+" + ectTag
					} else {
						bestPipe = ectTag
					}
				}
			}
		}
	}
	return bestPath, bestPipe
}

func handleJPEG(origSrc, workSrc, destDir, stem, ext, tmpDir string, bytesIn int64, cfg Config, t Tools, threads int) []OutputItem {
	var outs []OutputItem
	jpgDest := filepath.Join(destDir, stem+ext)

	if cfg.Lossless {
		bestPath, pipe := losslessJPEG(workSrc, tmpDir, t)
		outs = append(outs, commitOrKeep(origSrc, bestPath, jpgDest, "jpeg", pipe, bytesIn, 0, cfg.InPlace))
		// Lossless JPEG XL transcode Variant, only when strictly smaller
		// (commitNew enforces the rule against the source size).
		if t.Cjxl != "" {
			jxlOut := filepath.Join(tmpDir, "lossless.jxl")
			if _, _, code, err := runCmd(t.Cjxl, "--lossless_jpeg=1", workSrc, jxlOut); err == nil && code == 0 && fileSize(jxlOut) < math.MaxInt64 {
				outs = append(outs, commitNew(jxlOut, filepath.Join(destDir, stem+".jxl"), "jxl", "cjxl-lossless", bytesIn, 0))
			}
		}
		return outs
	}

	// Decode reference PNG once if perceptual search is requested and a metric tool exists.
	var refPNG string
	if cfg.Perceptual && (t.Ssimulacra2 != "" || t.Dssim != "") {
		refPNG = decodeToPNG(workSrc, filepath.Join(tmpDir, "ref.png"), t)
	}

	// 1. Optimised JPEG (suitable MozJPEG cjpeg, else the lossless
	// jpegtran/ect race below, whose pipeline name reports the path taken).
	var bestJPG, jpgPipe string
	var jpgMetric float64
	if t.Cjpeg != "" && t.CjpegSuitable {
		if cfg.Perceptual && refPNG != "" {
			p, q, score, ok := searchPerceptual(55, 92, 4, cfg, t, refPNG, func(q int) (string, string) {
				out := filepath.Join(tmpDir, fmt.Sprintf("jpg-q%d.jpg", q))
				if _, _, code, err := runCmd(t.Cjpeg, cjpegArgs(strconv.Itoa(q), out, workSrc)...); err != nil || code != 0 {
					return "", ""
				}
				dec := decodeToPNG(out, filepath.Join(tmpDir, fmt.Sprintf("jpg-q%d.png", q)), t)
				return out, dec
			})
			if ok {
				bestJPG, jpgPipe, jpgMetric = p, fmt.Sprintf("mozjpeg-q%d", q), score
			}
		}
		if bestJPG == "" {
			out := filepath.Join(tmpDir, "moz.jpg")
			if _, _, code, err := runCmd(t.Cjpeg, cjpegArgs("80", out, workSrc)...); err == nil && code == 0 {
				bestJPG, jpgPipe = out, "mozjpeg-q80"
			}
		}
	}
	if bestJPG == "" {
		bestJPG, jpgPipe = losslessJPEG(workSrc, tmpDir, t)
	} else if t.Ect != "" {
		ectLevel, ectTag := "-3", "ect-3"
		if cfg.Max {
			ectLevel, ectTag = "-9", "ect-9"
		}
		ectCopy := filepath.Join(tmpDir, "post-ect.jpg")
		if err := copyFile(bestJPG, ectCopy); err == nil {
			if _, _, code, err := runCmd(t.Ect, ectLevel, "-strip", "-quiet", ectCopy); err == nil && code == 0 {
				if fileSize(ectCopy) < fileSize(bestJPG) {
					bestJPG = ectCopy
					jpgPipe = jpgPipe + "+" + ectTag
				}
			}
		}
	}
	outs = append(outs, commitOrKeep(origSrc, bestJPG, jpgDest, "jpeg", jpgPipe, bytesIn, jpgMetric, cfg.InPlace))

	// 2. Photographic WebP + AVIF.
	outs = append(outs, encodePhotoModern(workSrc, refPNG, destDir, stem, tmpDir, bytesIn, cfg, t, threads)...)
	return outs
}

func losslessJPEG(inFile, tmpDir string, t Tools) (string, string) {
	bestPath, bestPipe := "", ""
	bestSize := int64(math.MaxInt64)

	if t.Jpegtran != "" {
		out := filepath.Join(tmpDir, "jt.jpg")
		if _, _, code, err := runCmd(t.Jpegtran, "-copy", "none", "-optimize", "-progressive", "-outfile", out, inFile); err == nil && code == 0 {
			if sz := fileSize(out); sz < bestSize {
				bestSize, bestPath, bestPipe = sz, out, "jpegtran"
			}
		}
	}
	if t.Ect != "" {
		ectCopy := filepath.Join(tmpDir, "ect.jpg")
		if err := copyFile(inFile, ectCopy); err == nil {
			if _, _, code, err := runCmd(t.Ect, "-9", "-strip", "-quiet", ectCopy); err == nil && code == 0 {
				if sz := fileSize(ectCopy); sz < bestSize {
					bestSize, bestPath, bestPipe = sz, ectCopy, "ect-9"
				}
			}
		}
	}
	return bestPath, bestPipe
}

func encodePhotoModern(workSrc, refPNG, destDir, stem, tmpDir string, bytesIn int64, cfg Config, t Tools, threads int) []OutputItem {
	var outs []OutputItem
	webpDest := filepath.Join(destDir, stem+".webp")
	avifDest := filepath.Join(destDir, stem+".avif")

	var webpSize int64 = math.MaxInt64
	if t.Cwebp != "" {
		m := "4"
		if cfg.Max {
			m = "6"
		}
		var bestW, pipe string
		var metric float64
		if cfg.Perceptual && refPNG != "" && t.Dwebp != "" {
			p, q, score, ok := searchPerceptual(55, 92, 4, cfg, t, refPNG, func(q int) (string, string) {
				out := filepath.Join(tmpDir, fmt.Sprintf("photo-q%d.webp", q))
				args := []string{"-q", strconv.Itoa(q), "-m", m, "-quiet"}
				if threads > 1 {
					args = append(args, "-mt")
				}
				args = append(args, workSrc, "-o", out)
				if _, _, code, err := runCmd(t.Cwebp, args...); err != nil || code != 0 {
					return "", ""
				}
				dec := filepath.Join(tmpDir, fmt.Sprintf("photo-q%d-w.png", q))
				if _, _, code, err := runCmd(t.Dwebp, "-quiet", out, "-o", dec); err != nil || code != 0 {
					return out, ""
				}
				return out, dec
			})
			if ok {
				bestW, pipe, metric = p, fmt.Sprintf("cwebp-q%d-m%s", q, m), score
			}
		}
		if bestW == "" {
			out := filepath.Join(tmpDir, "photo.webp")
			args := []string{"-q", "80", "-m", m, "-quiet"}
			if threads > 1 {
				args = append(args, "-mt")
			}
			args = append(args, workSrc, "-o", out)
			if _, _, code, err := runCmd(t.Cwebp, args...); err == nil && code == 0 {
				bestW, pipe = out, "cwebp-q80-m"+m
			}
		}
		if bestW != "" && fileSize(bestW) < math.MaxInt64 {
			webpSize = fileSize(bestW)
			outs = append(outs, commitNew(bestW, webpDest, "webp", pipe, bytesIn, metric))
		}
	}

	if t.Avifenc != "" {
		speed := "6"
		if cfg.Max {
			speed = "4"
		}
		var bestA, pipe string
		var metric float64
		if cfg.Perceptual && refPNG != "" && t.Avifdec != "" {
			// Map unified q in [12, 42] to cq-level = 54 - q (higher q = lower cq = higher quality).
			p, q, score, ok := searchPerceptual(12, 42, 4, cfg, t, refPNG, func(q int) (string, string) {
				cq := 54 - q
				out := filepath.Join(tmpDir, fmt.Sprintf("photo-cq%d.avif", cq))
				args := avifArgs(workSrc, out, speed, cq, threads)
				if _, _, code, err := runCmd(t.Avifenc, args...); err != nil || code != 0 {
					return "", ""
				}
				dec := filepath.Join(tmpDir, fmt.Sprintf("photo-cq%d-a.png", cq))
				if _, _, code, err := runCmd(t.Avifdec, out, dec); err != nil || code != 0 {
					return out, ""
				}
				return out, dec
			})
			if ok {
				bestA, pipe, metric = p, fmt.Sprintf("avifenc-cq%d-s%s", 54-q, speed), score
			}
		}
		if bestA == "" {
			out := filepath.Join(tmpDir, "photo.avif")
			if _, _, code, err := runCmd(t.Avifenc, avifArgs(workSrc, out, speed, 24, threads)...); err == nil && code == 0 {
				bestA, pipe = out, "avifenc-cq24-s"+speed
			}
		}
		if bestA != "" {
			aSize := fileSize(bestA)
			if aSize < math.MaxInt64 && aSize < webpSize {
				outs = append(outs, commitNew(bestA, avifDest, "avif", pipe, bytesIn, metric))
			} else if aSize < math.MaxInt64 {
				outs = append(outs, OutputItem{
					Target:   avifDest,
					Format:   "avif",
					Pipeline: pipe,
					BytesOut: 0,
					Status:   "skipped-larger-than-webp",
				})
			}
		}
	}
	return outs
}

func handleGIF(origSrc, workSrc, destDir, stem, tmpDir string, bytesIn int64, cfg Config, t Tools) []OutputItem {
	var outs []OutputItem
	if t.Gifsicle != "" {
		out := filepath.Join(tmpDir, "opt.gif")
		args := []string{"-O3"}
		pipe := "gifsicle-O3"
		if !cfg.Lossless {
			args = append(args, "--lossy=30")
			pipe = "gifsicle-O3-lossy30"
		}
		args = append(args, "-o", out, workSrc)
		if _, _, code, err := runCmd(t.Gifsicle, args...); err == nil && code == 0 {
			outs = append(outs, commitOrKeep(origSrc, out, filepath.Join(destDir, stem+".gif"), "gif", pipe, bytesIn, 0, cfg.InPlace))
		}
	}
	if !cfg.Lossless && t.Gif2webp != "" {
		out := filepath.Join(tmpDir, "anim.webp")
		if _, _, code, err := runCmd(t.Gif2webp, "-mixed", "-quiet", workSrc, "-o", out); err == nil && code == 0 && fileSize(out) < math.MaxInt64 {
			outs = append(outs, commitNew(out, filepath.Join(destDir, stem+".webp"), "webp", "gif2webp-mixed", bytesIn, 0))
		}
	}
	return outs
}

func handleSVG(origSrc, destDir, stem, tmpDir string, bytesIn int64, cfg Config, t Tools) []OutputItem {
	if t.Svgo == "" {
		return nil
	}
	out := filepath.Join(tmpDir, "opt.svg")
	if _, _, code, err := runCmd(t.Svgo, "-q", "--input", origSrc, "--output", out); err == nil && code == 0 {
		return []OutputItem{commitOrKeep(origSrc, out, filepath.Join(destDir, stem+".svg"), "svg", "svgo", bytesIn, 0, cfg.InPlace)}
	}
	return nil
}

func cwebpLosslessArgs(in, out string, zLevel, threads int) []string {
	args := []string{"-lossless", "-z", strconv.Itoa(zLevel), "-quiet"}
	if threads > 1 {
		args = append(args, "-mt")
	}
	return append(args, in, "-o", out)
}

func avifArgs(in, out, speed string, cq, threads int) []string {
	return []string{
		"-s", speed,
		"--jobs", strconv.Itoa(threads),
		"--min", "0", "--max", "63",
		"-a", "end-usage=q",
		"-a", fmt.Sprintf("cq-level=%d", cq),
		"-a", "tune=ssim",
		in, out,
	}
}

func decodeToPNG(src, outPNG string, t Tools) string {
	if strings.EqualFold(filepath.Ext(src), ".png") {
		return src
	}
	if t.Vipsthumbnail != "" {
		if _, _, code, err := runCmd(t.Vipsthumbnail, src, "--size", "100000x>", "-o", outPNG); err == nil && code == 0 {
			return outPNG
		}
	}
	// shortcut: djpeg outputs PNM/BMP rather than PNG, so ssimulacra2/dssim needs vipsthumbnail for JPEG reference decoding.
	return ""
}

func searchPerceptual(lo, hi, steps int, cfg Config, t Tools, refPNG string, encode func(q int) (candPath, decPNG string)) (string, int, float64, bool) {
	if t.Ssimulacra2 == "" && t.Dssim == "" {
		return "", 0, 0, false
	}
	// The guard above guarantees dssim is present when ssimulacra2 is not.
	useDSSIM := t.Ssimulacra2 == ""
	target := cfg.Target
	if useDSSIM && target >= 1.0 {
		target = 0.005
	}
	eval := func(q int) (string, float64, bool) {
		cand, dec := encode(q)
		if cand == "" || dec == "" {
			return "", 0, false
		}
		var stdout string
		var code int
		var err error
		if useDSSIM {
			stdout, _, code, err = runCmd(t.Dssim, refPNG, dec)
		} else {
			stdout, _, code, err = runCmd(t.Ssimulacra2, refPNG, dec)
		}
		if err != nil || code != 0 {
			return "", 0, false
		}
		score, ok := parseMetric(stdout)
		return cand, score, ok
	}
	return binarySearchQuality(lo, hi, steps, target, useDSSIM, eval)
}

func binarySearchQuality(lo, hi, steps int, target float64, lowerScoreIsBetter bool, eval func(q int) (string, float64, bool)) (string, int, float64, bool) {
	var bestPath string
	var bestQ int
	var bestScore float64
	found := false

	var fallbackPath string
	var fallbackQ int
	var fallbackScore float64

	for step := 0; step < steps && lo <= hi; step++ {
		mid := (lo + hi) / 2
		path, score, ok := eval(mid)
		if !ok {
			break
		}
		if fallbackPath == "" || mid > fallbackQ {
			fallbackPath, fallbackQ, fallbackScore = path, mid, score
		}
		meets := score >= target
		if lowerScoreIsBetter {
			meets = score <= target
		}
		if meets {
			bestPath, bestQ, bestScore, found = path, mid, score, true
			hi = mid - 1
		} else {
			lo = mid + 1
		}
	}
	if found {
		return bestPath, bestQ, bestScore, true
	}
	if fallbackPath != "" {
		return fallbackPath, fallbackQ, fallbackScore, true
	}
	return "", 0, 0, false
}

func parseMetric(out string) (float64, bool) {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func commitOrKeep(origSrc, candPath, destPath, format, pipe string, bytesIn int64, metric float64, inPlace bool) OutputItem {
	candSize := fileSize(candPath)
	if candPath == "" || candSize >= bytesIn {
		// Bytes actually written: the source-size copy in separate-output
		// mode, nothing in place (original left untouched).
		written := int64(0)
		if !inPlace && origSrc != destPath {
			if err := copyFile(origSrc, destPath); err != nil {
				return OutputItem{Target: destPath, Format: format, Pipeline: pipe, Status: "error: " + err.Error()}
			}
			written = bytesIn
		}
		return OutputItem{
			Target:   destPath,
			Format:   format,
			Pipeline: pipe,
			BytesOut: written,
			SavedPct: 0,
			Metric:   metric,
			Status:   "skipped",
		}
	}
	if err := atomicCommit(candPath, destPath); err != nil {
		return OutputItem{Target: destPath, Format: format, Pipeline: pipe, Status: "error: " + err.Error()}
	}
	return OutputItem{
		Target:   destPath,
		Format:   format,
		Pipeline: pipe,
		BytesOut: candSize,
		SavedPct: savedPct(bytesIn, candSize),
		Metric:   metric,
		Status:   "optimised",
	}
}

func commitNew(candPath, destPath, format, pipe string, bytesIn int64, metric float64) OutputItem {
	candSize := fileSize(candPath)
	// Variants commit only when strictly smaller than the source.
	if candSize >= bytesIn {
		return OutputItem{
			Target:   destPath,
			Format:   format,
			Pipeline: pipe,
			BytesOut: 0,
			Metric:   metric,
			Status:   "skipped",
		}
	}
	if err := atomicCommit(candPath, destPath); err != nil {
		return OutputItem{Target: destPath, Format: format, Pipeline: pipe, Status: "error: " + err.Error()}
	}
	return OutputItem{
		Target:   destPath,
		Format:   format,
		Pipeline: pipe,
		BytesOut: candSize,
		SavedPct: savedPct(bytesIn, candSize),
		Metric:   metric,
		Status:   "optimised",
	}
}

func savedPct(in, out int64) float64 {
	if in <= 0 {
		return 0
	}
	return math.Round((float64(in-out)/float64(in))*1000) / 10
}

func atomicCommit(tmpFile, destFile string) error {
	if err := os.MkdirAll(filepath.Dir(destFile), 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpFile, destFile); err == nil {
		return nil
	}
	// Fallback if destination exists and OS rejects overwrite rename.
	_ = os.Remove(destFile)
	if err := os.Rename(tmpFile, destFile); err == nil {
		return nil
	}
	if err := copyFile(tmpFile, destFile); err != nil {
		return err
	}
	_ = os.Remove(tmpFile)
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func fileSize(p string) int64 {
	if p == "" {
		return math.MaxInt64
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() <= 0 {
		return math.MaxInt64
	}
	return st.Size()
}

func fileSizeOrZero(p string) int64 {
	st, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return st.Size()
}

func runCmd(name string, args ...string) (string, string, int, error) {
	cmd := exec.Command(name, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			code = exitErr.ExitCode()
		} else {
			code = -1
		}
	}
	return outBuf.String(), errBuf.String(), code, err
}

type icoFrame struct {
	Width      uint8
	Height     uint8
	ColorCount uint8
	Reserved   uint8
	Planes     uint16
	BitCount   uint16
	Payload    []byte
}

var pngSig = []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}

func isPNGPayload(b []byte) bool {
	return len(b) >= len(pngSig) && bytes.Equal(b[:len(pngSig)], pngSig)
}

func parseICO(data []byte) ([]icoFrame, error) {
	if len(data) < 6 {
		return nil, errors.New("ico header too short")
	}
	reserved := binary.LittleEndian.Uint16(data[0:2])
	icoType := binary.LittleEndian.Uint16(data[2:4])
	count := int(binary.LittleEndian.Uint16(data[4:6]))
	if reserved != 0 || icoType != 1 || count == 0 {
		return nil, errors.New("invalid ico header")
	}
	if len(data) < 6+count*16 {
		return nil, errors.New("truncated ico directory")
	}
	frames := make([]icoFrame, 0, count)
	for i := 0; i < count; i++ {
		off := 6 + i*16
		size := binary.LittleEndian.Uint32(data[off+8 : off+12])
		imgOff := binary.LittleEndian.Uint32(data[off+12 : off+16])
		if uint64(imgOff)+uint64(size) > uint64(len(data)) || size == 0 {
			return nil, fmt.Errorf("invalid ico frame %d bounds", i)
		}
		payload := make([]byte, size)
		copy(payload, data[imgOff:imgOff+size])
		frames = append(frames, icoFrame{
			Width:      data[off],
			Height:     data[off+1],
			ColorCount: data[off+2],
			Reserved:   data[off+3],
			Planes:     binary.LittleEndian.Uint16(data[off+4 : off+6]),
			BitCount:   binary.LittleEndian.Uint16(data[off+6 : off+8]),
			Payload:    payload,
		})
	}
	return frames, nil
}

func packICO(frames []icoFrame) []byte {
	headerLen := 6 + len(frames)*16
	total := headerLen
	for _, f := range frames {
		total += len(f.Payload)
	}
	out := make([]byte, total)
	binary.LittleEndian.PutUint16(out[0:2], 0)
	binary.LittleEndian.PutUint16(out[2:4], 1)
	binary.LittleEndian.PutUint16(out[4:6], uint16(len(frames)))

	dataOff := headerLen
	for i, f := range frames {
		off := 6 + i*16
		out[off] = f.Width
		out[off+1] = f.Height
		out[off+2] = f.ColorCount
		out[off+3] = f.Reserved
		binary.LittleEndian.PutUint16(out[off+4:off+6], f.Planes)
		binary.LittleEndian.PutUint16(out[off+6:off+8], f.BitCount)
		binary.LittleEndian.PutUint32(out[off+8:off+12], uint32(len(f.Payload)))
		binary.LittleEndian.PutUint32(out[off+12:off+16], uint32(dataOff))
		copy(out[dataOff:dataOff+len(f.Payload)], f.Payload)
		dataOff += len(f.Payload)
	}
	return out
}

func optimisePNGFrame(inPNG, frameDir string, cfg Config, t Tools, threads int) string {
	if cfg.Lossless {
		best, _ := losslessPNG(inPNG, frameDir, t, threads, true)
		return best
	}
	pqSpeed := "3"
	if cfg.Max {
		pqSpeed = "1"
	}
	var best string
	if t.Pngquant != "" {
		pqOut := filepath.Join(frameDir, "pq.png")
		if _, _, code, err := runCmd(t.Pngquant, "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqOut, "--", inPNG); err == nil && code == 0 && fileSize(pqOut) < math.MaxInt64 {
			best = pqOut
			pqNoFS := filepath.Join(frameDir, "pq-nofs.png")
			if _, _, c2, e2 := runCmd(t.Pngquant, "--nofs", "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqNoFS, "--", inPNG); e2 == nil && c2 == 0 {
				if fileSize(pqNoFS) < fileSize(best) {
					best = pqNoFS
				}
			}
			if opt, _ := losslessPNG(best, frameDir, t, threads, cfg.Max); opt != "" && fileSize(opt) <= fileSize(best) {
				best = opt
			}
			return best
		}
	}
	best, _ = losslessPNG(inPNG, frameDir, t, threads, cfg.Max)
	return best
}

func extractBMPFrameToPNG(frame icoFrame, frameDir string, t Tools) string {
	if t.Icotool == "" && t.Magick == "" {
		return ""
	}
	singlePath := filepath.Join(frameDir, "single.ico")
	if err := os.WriteFile(singlePath, packICO([]icoFrame{frame}), 0o644); err != nil {
		return ""
	}
	if t.Icotool != "" {
		if _, _, code, err := runCmd(t.Icotool, "-x", "-o", frameDir, singlePath); err == nil && code == 0 {
			matches, _ := filepath.Glob(filepath.Join(frameDir, "*.png"))
			if len(matches) > 0 {
				return matches[0]
			}
		}
	}
	if t.Magick != "" {
		outPNG := filepath.Join(frameDir, "extracted.png")
		if _, _, code, err := runCmd(t.Magick, singlePath, outPNG); err == nil && code == 0 && fileSize(outPNG) < math.MaxInt64 {
			return outPNG
		}
	}
	return ""
}

func handleICO(origSrc, destDir, stem, tmpDir string, bytesIn int64, cfg Config, t Tools, threads int) []OutputItem {
	icoDest := filepath.Join(destDir, stem+".ico")
	raw, err := os.ReadFile(origSrc)
	if err != nil {
		return []OutputItem{{Target: icoDest, Format: "ico", Status: "error: " + err.Error()}}
	}
	frames, err := parseICO(raw)
	if err != nil {
		return []OutputItem{{Target: icoDest, Format: "ico", Status: "error: " + err.Error()}}
	}

	convertedBMP := 0
	for i := range frames {
		frameDir := filepath.Join(tmpDir, fmt.Sprintf("ico-%d", i))
		if err := os.MkdirAll(frameDir, 0o755); err != nil {
			continue
		}
		var srcPNG string
		wasBMP := !isPNGPayload(frames[i].Payload)
		if !wasBMP {
			srcPNG = filepath.Join(frameDir, "in.png")
			if err := os.WriteFile(srcPNG, frames[i].Payload, 0o644); err != nil {
				continue
			}
		} else {
			srcPNG = extractBMPFrameToPNG(frames[i], frameDir, t)
		}
		if srcPNG == "" {
			continue
		}
		optPath := optimisePNGFrame(srcPNG, frameDir, cfg, t, threads)
		if optPath == "" {
			continue
		}
		optBytes, err := os.ReadFile(optPath)
		if err != nil || len(optBytes) == 0 || len(optBytes) >= len(frames[i].Payload) {
			continue
		}
		frames[i].Payload = optBytes
		if wasBMP {
			frames[i].ColorCount = 0
			frames[i].Planes = 1
			frames[i].BitCount = 32
			convertedBMP++
		}
	}

	repacked := packICO(frames)
	outPath := filepath.Join(tmpDir, "opt.ico")
	if err := os.WriteFile(outPath, repacked, 0o644); err != nil {
		return []OutputItem{{Target: icoDest, Format: "ico", Status: "error: " + err.Error()}}
	}
	pipe := "ico-png-repack"
	if cfg.Lossless {
		pipe = "ico-lossless-repack"
	} else if convertedBMP > 0 {
		pipe = "ico-bmp-to-png+repack"
	}
	return []OutputItem{commitOrKeep(origSrc, outPath, icoDest, "ico", pipe, bytesIn, 0, cfg.InPlace)}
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

// catalogueOrder is the discoverTools() inventory order.
var catalogueOrder = []string{
	"pngquant", "oxipng", "ect", "cwebp", "dwebp", "avifenc", "avifdec",
	"cjpeg", "jpegtran", "cjxl", "vipsthumbnail", "gifsicle", "gif2webp",
	"svgo", "ssimulacra2", "dssim", "icotool", "magick",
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
