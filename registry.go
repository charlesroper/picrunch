package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
)

const (
	toolPngquant      = "pngquant"
	toolOxipng        = "oxipng"
	toolEct           = "ect"
	toolCwebp         = "cwebp"
	toolDwebp         = "dwebp"
	toolAvifenc       = "avifenc"
	toolAvifdec       = "avifdec"
	toolCjpeg         = "cjpeg"
	toolJpegtran      = "jpegtran"
	toolCjxl          = "cjxl"
	toolVipsthumbnail = "vipsthumbnail"
	toolGifsicle      = "gifsicle"
	toolGif2webp      = "gif2webp"
	toolSvgo          = "svgo"
	toolSsimulacra2   = "ssimulacra2"
	toolDssim         = "dssim"
	toolIcotool       = "icotool"
	toolMagick        = "magick"
	toolFfmpeg        = "ffmpeg"
)

// catalogueOrder is the single 19-tool inventory order shared by tool
// discovery, doctor, install, update, and test fakes.
var catalogueOrder = []string{
	toolPngquant, toolOxipng, toolEct, toolCwebp, toolDwebp, toolAvifenc, toolAvifdec,
	toolCjpeg, toolJpegtran, toolCjxl, toolVipsthumbnail, toolGifsicle, toolGif2webp,
	toolSvgo, toolSsimulacra2, toolDssim, toolIcotool, toolMagick, toolFfmpeg,
}

var coreTools = []string{
	toolPngquant, toolOxipng, toolCwebp, toolAvifenc, toolCjpeg, toolJpegtran,
}

type commandRunner func(name string, args ...string) (stdout, stderr string, code int, err error)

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

const (
	toolSourceEnv     = "env-override"
	toolSourceUser    = "user-tools"
	toolSourceLocal   = "local-bin"
	toolSourceSystem  = "system-path"
	toolSourceWasm    = "wasm"
	toolSourceMissing = "missing"

	cjpegSuitable = "suitable"
	cjpegStock    = "stock"
	cjpegMissing  = "missing"
)

// installTargetDir is where install writes: the first tier of toolDirs(),
// falling back to "tools" if none resolves.
func installTargetDir() string {
	if dirs := toolDirs(); len(dirs) > 0 {
		return dirs[0].path
	}
	return "tools"
}

// toolDirs lists the tool directories tried in order, before system PATH:
// the $PICRUNCH_BIN_DIR override, then the per-user tool directory, then
// bin/ beside the executable.
func toolDirs() []toolDir {
	var dirs []toolDir
	if dir := os.Getenv(toolDirEnv); dir != "" {
		dirs = append(dirs, toolDir{dir, toolSourceEnv})
	}
	if dir, ok := userToolDir(); ok {
		dirs = append(dirs, toolDir{dir, toolSourceUser})
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, toolDir{filepath.Join(filepath.Dir(exe), "bin"), toolSourceLocal})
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
		return p, toolSourceSystem
	}
	return "", toolSourceMissing
}

// lookWasmTool finds <tool>.wasm across the tool directories
// (env-override, user-tools, local-bin — never system PATH).
func lookWasmTool(dirs []toolDir, name string) (string, string) {
	for _, d := range dirs {
		c := filepath.Join(d.path, name+".wasm")
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, toolSourceWasm
		}
	}
	return "", toolSourceMissing
}

// lookToolNativeThenWasm resolves native binaries across all four
// tiers first (lookTool); only when none exists does it fall back to
// <tool>.wasm in a tool directory. Native always beats WASM.
func lookToolNativeThenWasm(dirs []toolDir, name string) (string, string) {
	if p, src := lookTool(dirs, name); src != toolSourceMissing {
		return p, src
	}
	return lookWasmTool(dirs, name)
}

type toolLookup func(name string) (path, source string)

// toolRegistry holds resolved tool paths, Mode-aware missing-tool notes,
// lazy memoized cjpeg probing, and the external command runner seam.
type toolRegistry struct {
	paths       map[string]string
	status      map[string]ToolStatus
	missingCore []string
	localBin    string
	run         commandRunner

	// cjpegWasmPath is the installed cjpeg.wasm candidate (if any),
	// consulted lazily when a native cjpeg probes as stock.
	cjpegWasmPath string
	// cjpegWasmResolved is the candidate selected by the lazy probe.
	// paths/status stay immutable after construction so parallel
	// workers can read them while the probe swaps this field inside
	// cjpegOnce (visibility ordered by the Once itself).
	cjpegWasmResolved string

	cjpegOnce sync.Once
	cjpegSuit string
}

func discoverToolRegistry(run commandRunner) *toolRegistry {
	dirs := toolDirs()
	localBin := ""
	if len(dirs) > 0 {
		localBin = dirs[0].path
	}
	reg := newToolRegistry(localBin, func(name string) (string, string) {
		return lookToolNativeThenWasm(dirs, name)
	}, run)
	reg.cjpegWasmPath, _ = lookWasmTool(dirs, toolCjpeg)
	return reg
}

func newToolRegistry(localBin string, lookup toolLookup, run commandRunner) *toolRegistry {
	if run == nil {
		run = runCmd
	}
	// .wasm paths dispatch to the wazy runner; everything else
	// (native binaries, injected test fakes) uses the given runner.
	baseRun := run
	run = func(name string, args ...string) (string, string, int, error) {
		if isWasmPath(name) {
			return runWasmModule(name, args...)
		}
		return baseRun(name, args...)
	}
	paths := make(map[string]string, len(catalogueOrder))
	status := make(map[string]ToolStatus, len(catalogueOrder))
	for _, name := range catalogueOrder {
		var p, src string
		if lookup != nil {
			p, src = lookup(name)
		} else {
			src = toolSourceMissing
		}
		paths[name] = p
		status[name] = ToolStatus{Path: p, Source: src}
	}
	var missingCore []string
	for _, name := range coreTools {
		if status[name].Source == toolSourceMissing {
			missingCore = append(missingCore, name)
		}
	}
	return &toolRegistry{
		paths:       paths,
		status:      status,
		missingCore: missingCore,
		localBin:    localBin,
		run:         run,
	}
}

func (r *toolRegistry) Path(name string) string {
	if name == toolCjpeg && r.cjpegWasmResolved != "" {
		return r.cjpegWasmResolved
	}
	return r.paths[name]
}

func (r *toolRegistry) Has(name string) bool {
	return r.paths[name] != ""
}

func (r *toolRegistry) Status() map[string]ToolStatus {
	if r.cjpegWasmResolved == "" {
		return r.status
	}
	out := make(map[string]ToolStatus, len(r.status))
	for name, st := range r.status {
		out[name] = st
	}
	out[toolCjpeg] = ToolStatus{Path: r.cjpegWasmResolved, Source: toolSourceWasm}
	return out
}

func (r *toolRegistry) LocalBin() string {
	return r.localBin
}

// MissingFor reports missing core tools plus Mode-specific optional tools
// (cjxl under -lossless; ssimulacra2/dssim when both are absent under -perceptual;
// ffmpeg under -gif-video).
func (r *toolRegistry) MissingFor(cfg Config) []string {
	missing := append([]string(nil), r.missingCore...)
	if cfg.Lossless && !r.Has(toolCjxl) {
		missing = append(missing, toolCjxl)
	}
	if cfg.Perceptual && !r.Has(toolSsimulacra2) && !r.Has(toolDssim) {
		missing = append(missing, toolSsimulacra2, toolDssim)
	}
	if cfg.GifVideo != "" && !r.Has(toolFfmpeg) {
		missing = append(missing, toolFfmpeg)
	}
	return missing
}

// CjpegSuitability lazily probes the resolved cjpeg once across workers and
// returns "suitable", "stock", or "missing".
func (r *toolRegistry) CjpegSuitability() string {
	r.cjpegOnce.Do(func() {
		path := r.Path(toolCjpeg)
		suit := cjpegSuitability(r.run, path)
		// Single exception to native-over-WASM: a stock native cjpeg
		// cannot run the lossy lane, so an installed cjpeg.wasm wins
		// and is itself probed (through wazy) for suitability.
		if suit == cjpegStock && r.cjpegWasmPath != "" && r.cjpegWasmPath != path {
			r.cjpegWasmResolved = r.cjpegWasmPath
			suit = cjpegSuitability(r.run, r.cjpegWasmPath)
		}
		r.cjpegSuit = suit
	})
	return r.cjpegSuit
}

func (r *toolRegistry) CjpegSuitable() bool {
	return r.CjpegSuitability() == cjpegSuitable
}

func (r *toolRegistry) Run(name string, args ...string) (string, string, int, error) {
	return r.run(name, args...)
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
func probeCjpeg(run commandRunner, path string) bool {
	if run == nil {
		run = runCmd
	}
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
	_, _, code, err := run(path, cjpegArgs("80", out, src)...)
	if err != nil || code != 0 {
		return false
	}
	_, ok := nonEmptySize(out)
	return ok
}

func cjpegSuitability(run commandRunner, path string) string {
	switch {
	case path == "":
		return cjpegMissing
	case probeCjpeg(run, path):
		return cjpegSuitable
	default:
		return cjpegStock
	}
}

type doctorReportData struct {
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
}

func buildDoctorReport(reg *toolRegistry) doctorReportData {
	// Probe first: resolving suitability selects any cjpeg.wasm override.
	suitability := reg.CjpegSuitability()
	return doctorReportData{
		Version:          version,
		OS:               runtime.GOOS,
		Arch:             runtime.GOARCH,
		Cores:            runtime.NumCPU(),
		LocalBin:         reg.LocalBin(),
		MissingCore:      reg.MissingFor(Config{}),
		Tools:            reg.Status(),
		CjpegSuitability: suitability,
	}
}

func runDoctor(reg *toolRegistry) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(buildDoctorReport(reg))
}
