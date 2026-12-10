package main

import (
	"bytes"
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
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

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

Tool lookup order: $PICRUNCH_BIN_DIR, then <picrunch-dir>/bin/, then system PATH.
Exit codes: 0 = ok, 1 = usage/fatal error, 2 = partial failure.

Flags:
`)
		flag.PrintDefaults()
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

// toolDirs lists the tool directories tried in order, before system PATH:
// the $PICRUNCH_BIN_DIR override, then bin/ beside the executable. The
// per-user tool directory tier from the spec arrives with install (#10),
// inserted between the override and the executable fallback.
func toolDirs() []toolDir {
	var dirs []toolDir
	if dir := os.Getenv(toolDirEnv); dir != "" {
		dirs = append(dirs, toolDir{dir, "env-override"})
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
