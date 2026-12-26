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
	"fmt"
	"hash/crc32"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// --- install and update subcommands -------------------------------------
//
// Downloads Catalogue tools into the per-user tool directory, atomically,
// and reports per-tool outcomes as one JSON document. The installer never
// runs a shell or package manager and never prompts: a tool with no
// extractable prebuilt for this platform is reported unavailable with the
// exact distro (or source-build) instruction to run by hand.
//
// shortcut: magick remains undownloadable (distro fallback only — its
// portable archives are ~40 MB and Windows uses .7z) and windows/amd64
// cjxl/ssimulacra2 stay on Scoop/winget because no mature pure-Go
// deflate64 package meets ADR 0003's dependency bar. Upgrade path:
// add a qualifying deflate64 decompressor for Windows libjxl zips.
// The mapping itself is frozen in docs/adr/0001-downloadable-tool-catalogue.md
// and extended by docs/adr/0003-pure-go-archive-decompression.md.

const (
	apiBaseEnv       = "PICRUNCH_API_BASE"
	githubTokenEnv   = "GITHUB_TOKEN"
	installedRecords = "installed.json"

	toolStatusInstalled     = "installed"
	toolStatusCurrent       = "current"
	toolStatusUpdated       = "updated"
	toolStatusUninstalled   = "uninstalled"
	toolStatusSystemManaged = "system-managed"
	toolStatusUnavailable   = "unavailable"
	toolStatusError         = "error"
)

type installRecord struct {
	Version     string   `json:"version,omitempty"`
	Asset       string   `json:"asset"`
	InstalledAt string   `json:"installed_at"`
	Files       []string `json:"files,omitempty"`
}

type installOutcome struct {
	Tool     string `json:"tool"`
	Status   string `json:"status"` // installed | current | updated | uninstalled | system-managed | unavailable | error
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
	sources  map[string]installSource // keyed "goos/goarch"; absent = no native prebuilt
	wasm     installSource            // platform-independent WASM fallback; zero = none
	fallback map[string]string        // keyed by GOOS; "" key = generic
}

func ghSource(repo, asset string, files ...string) installSource {
	return installSource{repo: repo, asset: asset, files: files}
}

func directSource(url, ver string, files ...string) installSource {
	return installSource{url: url, ver: ver, files: files}
}

// wasmSource is the platform-independent WASM fallback for tool: the bare
// <tool>.wasm module published on the charlesroper/picrunch GitHub Release
// by the WASI workflow (ADR 0002), used only where no native source above
// exists for the platform.
func wasmSource(tool string) installSource {
	file := tool + ".wasm"
	return ghSource("charlesroper/picrunch", file, file)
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
		wasm:     wasmSource("pngquant"), // linux/arm64 has no official prebuilt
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
	"avifenc":  {sources: avifSources("avifenc", "avifenc.exe"), wasm: wasmSource("avifenc"), fallback: avifFallback}, // no prebuilt on linux/arm64, darwin/amd64
	"avifdec":  {sources: avifSources("avifdec", "avifdec.exe"), wasm: wasmSource("avifdec"), fallback: avifFallback}, // no prebuilt on linux/arm64, darwin/amd64
	"cjpeg": {
		wasm: wasmSource("cjpeg"), // MozJPEG publishes no prebuilt on any platform
		fallback: map[string]string{
			"linux":   "build MozJPEG from source per https://github.com/mozilla/mozjpeg/blob/master/BUILDING.md (no distro package provides a suitable cjpeg; stock libjpeg cjpeg is unsuitable)",
			"darwin":  "brew install mozjpeg",
			"windows": "scoop install mozjpeg",
			"":        "build MozJPEG from source per https://github.com/mozilla/mozjpeg/blob/master/BUILDING.md",
		},
	},
	"jpegtran": {
		wasm: wasmSource("jpegtran"), // MozJPEG publishes no prebuilt on any platform
		fallback: map[string]string{
			"linux":   "sudo apt install libjpeg-turbo-progs",
			"darwin":  "brew install mozjpeg",
			"windows": "scoop install mozjpeg",
			"":        "sudo apt install libjpeg-turbo-progs",
		},
	},
	"cjxl": {
		sources: map[string]installSource{
			"linux/amd64": ghSource("libjxl/libjxl", "jxl-linux-x86_64-static.tar.lz", "cjxl"),
			"linux/arm64": ghSource("libjxl/libjxl", "jxl-linux-aarch64-static.tar.lz", "cjxl"),
		},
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
		wasm: wasmSource("gifsicle"), // no official prebuilt on any platform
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
		sources: map[string]installSource{
			"linux/amd64": ghSource("libjxl/libjxl", "jxl-linux-x86_64-static.tar.lz", "ssimulacra2"),
			"linux/arm64": ghSource("libjxl/libjxl", "jxl-linux-aarch64-static.tar.lz", "ssimulacra2"),
		},
		fallback: map[string]string{
			"linux":   "build from source per https://github.com/cloudinary/ssimulacra2/blob/main/README.md (no distro package)",
			"darwin":  "build from source per https://github.com/cloudinary/ssimulacra2/blob/main/README.md (no distro package)",
			"windows": "scoop install libjxl (or: winget install libjxl.libjxl)",
		},
	},
	"dssim": {
		sources: map[string]installSource{
			"linux/amd64":   ghSource("kornelski/dssim", "dssim_{v}-1_amd64.deb", "dssim"),
			"darwin/amd64":  ghSource("kornelski/dssim", "dssim-{v}.zip", "dssim"),
			"darwin/arm64":  ghSource("kornelski/dssim", "dssim-{v}.zip", "dssim"),
			"windows/amd64": ghSource("kornelski/dssim", "dssim-{v}.zip", "dssim.exe"),
		},
		wasm: wasmSource("dssim"), // linux/arm64 has no official prebuilt
		fallback: map[string]string{
			"linux": "build from source with cargo per https://github.com/kornelski/dssim/blob/main/README.md (no extractable prebuilt or distro package for this platform)",
		},
	},
	"icotool": {
		wasm: wasmSource("icotool"), // no official prebuilt on any platform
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
	"ffmpeg": {
		fallback: map[string]string{
			"linux":   "sudo apt install ffmpeg",
			"darwin":  "brew install ffmpeg",
			"windows": "scoop install ffmpeg (or: winget install Gyan.FFmpeg)",
		},
	},
}

type githubAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type githubRelease struct {
	TagName string        `json:"tag_name"`
	Assets  []githubAsset `json:"assets"`
}

// toolManagerOptions configures external adapters for toolManager; zero values
// default to production OS/arch, $PICRUNCH_API_BASE / GitHub, net/http,
// toolDirs()+PATH lookup, and time.Now.
type toolManagerOptions struct {
	dir     string
	goos    string
	goarch  string
	apiBase string
	token   string
	client  *http.Client
	lookup  toolLookup
	now     func() time.Time
}

// toolManager owns Catalogue lookup, release/archive fetching, archive
// extraction, atomic binary writes, and transactional version records.
type toolManager struct {
	dir      string
	goos     string
	goarch   string
	apiBase  string // GitHub API base, no trailing slash
	override string // explicit/env API base override; "" = real origins
	token    string
	client   *http.Client
	lookup   toolLookup
	now      func() time.Time
	records  map[string]installRecord
	releases map[string]*githubRelease
	archives map[string][]byte
}

func resolveToolDir(opts toolManagerOptions) string {
	if opts.dir != "" {
		return opts.dir
	}
	return installTargetDir()
}

func newToolManager(opts toolManagerOptions, records map[string]installRecord) *toolManager {
	if opts.goos == "" {
		opts.goos = runtime.GOOS
	}
	if opts.goarch == "" {
		opts.goarch = runtime.GOARCH
	}
	if opts.token == "" {
		opts.token = os.Getenv(githubTokenEnv)
	}
	if opts.client == nil {
		opts.client = &http.Client{Timeout: 5 * time.Minute}
	}
	if opts.lookup == nil {
		dirs := toolDirs()
		opts.lookup = func(name string) (string, string) {
			return lookTool(dirs, name)
		}
	}
	if opts.now == nil {
		opts.now = time.Now
	}
	if records == nil {
		records = map[string]installRecord{}
	}
	apiBase := strings.TrimRight(opts.apiBase, "/")
	if apiBase == "" {
		apiBase = strings.TrimRight(os.Getenv(apiBaseEnv), "/")
	}
	mgr := &toolManager{
		dir:      resolveToolDir(opts),
		goos:     opts.goos,
		goarch:   opts.goarch,
		apiBase:  "https://api.github.com",
		token:    opts.token,
		client:   opts.client,
		lookup:   opts.lookup,
		now:      opts.now,
		records:  records,
		releases: map[string]*githubRelease{},
		archives: map[string][]byte{},
	}
	if apiBase != "" {
		mgr.apiBase = apiBase
		mgr.override = apiBase
	}
	return mgr
}

func (m *toolManager) platform() string {
	return m.goos + "/" + m.goarch
}

// sourceForPlatform is the download source for entry on this platform:
// the official native prebuilt where one exists, else the entry's WASM
// fallback. Native always prefers over WASM (ADR 0002).
func (m *toolManager) sourceForPlatform(entry catalogueEntry) (installSource, bool) {
	if src, ok := entry.sources[m.platform()]; ok {
		return src, true
	}
	if entry.wasm.repo != "" {
		return entry.wasm, true
	}
	return installSource{}, false
}

// catalogueFallback returns the entry's recorded fallback for this OS:
// the GOOS-specific text, else the generic ("") text.
func (m *toolManager) catalogueFallback(e catalogueEntry) (string, bool) {
	if fb, ok := e.fallback[m.goos]; ok {
		return fb, true
	}
	fb, ok := e.fallback[""]
	return fb, ok
}

func (m *toolManager) platformFallback(e catalogueEntry) string {
	if fb, ok := m.catalogueFallback(e); ok {
		return fb
	}
	return "no prebuilt available for " + m.platform() + "; see the upstream project for install instructions"
}

// upgradeGuidance is the distro upgrade guidance for a system-managed
// tool: the catalogue fallback where one is recorded, else the generic
// package-manager command for this OS.
func (m *toolManager) upgradeGuidance(name string, entry catalogueEntry) string {
	if fb, ok := m.catalogueFallback(entry); ok {
		return fb
	}
	switch m.goos {
	case "linux":
		return "sudo apt install " + name
	case "darwin":
		return "brew upgrade " + name
	case "windows":
		return "scoop upgrade " + name
	}
	return m.platformFallback(entry)
}

type toolSubcommandSpec struct {
	verb         string
	usageLine    string
	blockedMsg   string
	defaultNames func(records map[string]installRecord) []string
	apply        func(mgr *toolManager, name string) installOutcome
}

func runInstall(args []string) int {
	return runToolSubcommand(toolSubcommandSpec{
		verb:       "install",
		usageLine:  "usage: picrunch install [<tool>...]\nWith no arguments, installs every catalogue tool for this platform.",
		blockedMsg: "not installed: request contains an unknown tool name",
		defaultNames: func(_ map[string]installRecord) []string {
			return catalogueOrder
		},
		apply: (*toolManager).Install,
	}, args, toolManagerOptions{}, os.Stdout, os.Stderr)
}

func runUpdate(args []string) int {
	return runToolSubcommand(toolSubcommandSpec{
		verb:       "update",
		usageLine:  "usage: picrunch update [<tool>...]\nWith no arguments, updates every tool recorded in installed.json.",
		blockedMsg: "not updated: request contains an unknown tool name",
		defaultNames: func(records map[string]installRecord) []string {
			return recordedToolNames(records)
		},
		apply: (*toolManager).Update,
	}, args, toolManagerOptions{}, os.Stdout, os.Stderr)
}

// runUninstall removes picrunch-managed files from the tool directory. Bare
// `uninstall` and `-all` combined with names are usage errors: removal is
// destructive, so it always names a tool or opts into every record.
func runUninstall(args []string) int {
	const usageLine = "usage: picrunch uninstall <tool>...\n       picrunch uninstall -all\nRemoves picrunch-managed files from the tool directory; system PATH tools are never touched."
	spec := toolSubcommandSpec{
		verb:       "uninstall",
		usageLine:  usageLine,
		blockedMsg: "not removed: request contains an unknown tool name",
		defaultNames: func(records map[string]installRecord) []string {
			return recordedToolNames(records)
		},
		apply: (*toolManager).Uninstall,
	}
	all := false
	names := make([]string, 0, len(args))
	for _, a := range args {
		if a == "-all" {
			all = true
			continue
		}
		names = append(names, a)
	}
	if len(args) == 0 || (all && len(names) > 0) {
		fmt.Fprintln(os.Stderr, usageLine)
		return 1
	}
	if all {
		return runToolSubcommand(spec, nil, toolManagerOptions{}, os.Stdout, os.Stderr)
	}
	return runToolSubcommand(spec, names, toolManagerOptions{}, os.Stdout, os.Stderr)
}

// recordedToolNames lists every recorded tool: catalogue order first, then
// unknown recorded keys sorted, as update and uninstall -all both expect.
func recordedToolNames(records map[string]installRecord) []string {
	var requested []string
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
	return append(requested, extra...)
}

func runToolSubcommand(spec toolSubcommandSpec, args []string, opts toolManagerOptions, out, errOut io.Writer) int {
	dir := resolveToolDir(opts)
	for _, a := range args {
		if a == "-h" || a == "--help" {
			fmt.Fprintln(errOut, spec.usageLine)
			return 1
		}
	}
	if rep, rejected := rejectUnknownTools(spec.verb, dir, spec.blockedMsg, args, errOut); rejected {
		emitInstallReport(out, rep)
		return 1
	}
	records, err := loadInstallRecords(dir)
	if err != nil {
		errNames := args
		if len(errNames) == 0 && spec.verb == "install" {
			errNames = catalogueOrder
		}
		emitInstallReport(out, toolErrorReport(spec.verb, dir, errNames, err, errOut))
		return 1
	}
	requested := args
	if len(requested) == 0 {
		requested = spec.defaultNames(records)
	}
	opts.dir = dir
	mgr := newToolManager(opts, records)
	rep := installReport{ToolDir: dir, OK: true}
	anyPartial := false
	for _, name := range requested {
		o := spec.apply(mgr, name)
		switch o.Status {
		case toolStatusInstalled, toolStatusCurrent, toolStatusUpdated, toolStatusUninstalled:
		case toolStatusSystemManaged:
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(errOut, "picrunch %s: %s: system-managed: %s\n", spec.verb, name, o.Fallback)
		case toolStatusUnavailable:
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(errOut, "picrunch %s: %s: unavailable: %s\n", spec.verb, name, o.Fallback)
		default: // toolStatusError
			anyPartial = true
			rep.OK = false
			fmt.Fprintf(errOut, "picrunch %s: %s: %s\n", spec.verb, name, o.Error)
		}
		rep.Tools = append(rep.Tools, o)
	}
	emitInstallReport(out, rep)
	if anyPartial {
		return 2
	}
	return 0
}

// rejectUnknownTools reports whether names contains a tool outside the
// catalogue. When it does, the whole request is rejected before anything
// happens: known names are marked blocked, unknown ones named, and the
// report is returned for emission (the caller exits 1).
func rejectUnknownTools(verb, dir, blocked string, names []string, errOut io.Writer) (installReport, bool) {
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
		rep.Tools = append(rep.Tools, installOutcome{Tool: name, Status: toolStatusError, Error: msg})
		fmt.Fprintf(errOut, "picrunch %s: %s: %s\n", verb, name, msg)
	}
	return rep, true
}

// toolErrorReport builds the report emitted when the version records
// cannot be loaded: every requested tool errors with err.
func toolErrorReport(verb, dir string, names []string, err error, errOut io.Writer) installReport {
	rep := installReport{ToolDir: dir, OK: false}
	for _, name := range names {
		rep.Tools = append(rep.Tools, installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()})
		fmt.Fprintf(errOut, "picrunch %s: %s: %v\n", verb, name, err)
	}
	return rep
}

func emitInstallReport(w io.Writer, rep installReport) {
	if rep.Tools == nil {
		rep.Tools = []installOutcome{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(rep)
}

func (m *toolManager) Install(name string) installOutcome {
	src, done := m.resolveSource(name)
	if done != nil {
		return *done
	}
	fetched, done := m.fetchSource(name, src)
	if done != nil {
		return *done
	}
	return m.commitToolFiles(name, toolStatusInstalled, fetched)
}

func (m *toolManager) Update(name string) installOutcome {
	entry, known := catalogue[name]
	if !known {
		return installOutcome{Tool: name, Status: toolStatusError, Error: fmt.Sprintf("unknown tool %q", name)}
	}
	rec, recorded := m.records[name]
	// A tool resolved from the system PATH has no picrunch-managed copy
	// in any tool directory (they are searched first): it is the
	// distro's to upgrade — never downloaded over or prompted for. This
	// covers recorded tools whose tool-dir binary is gone too; a
	// recorded binary still present resolves from the tool directory
	// and is managed below. Single exception (#19, ADR 0002): a
	// recorded cjpeg.wasm present in the tool directory stays managed
	// even when a stock cjpeg resolves from PATH, because lookTool
	// never reports the .wasm copy and stock cjpeg cannot run the lane.
	if p, source := m.lookup(name); source == toolSourceSystem && !m.hasRecordedCjpegWasm(name) {
		return installOutcome{Tool: name, Status: toolStatusSystemManaged, Path: p, Fallback: m.upgradeGuidance(name, entry)}
	}
	src, hasSrc := m.sourceForPlatform(entry)
	if !recorded {
		if !hasSrc {
			return installOutcome{Tool: name, Status: toolStatusUnavailable, Fallback: m.platformFallback(entry)}
		}
		return m.Install(name)
	}
	if !hasSrc {
		return installOutcome{Tool: name, Status: toolStatusUnavailable, Version: rec.Version, Fallback: m.platformFallback(entry)}
	}
	// Current check: the latest resolvable version equals the record and
	// every catalogued file is present as a regular file in the tool
	// directory, so nothing is rewritten.
	latest := src.ver
	if src.repo != "" {
		rel, err := m.fetchRelease(src.repo)
		if err != nil {
			return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
		}
		latest = rel.TagName
	}
	binPath := filepath.Join(m.dir, src.files[0])
	if latest != "" && rec.Version == latest && m.toolFilesPresent(src) {
		return installOutcome{Tool: name, Status: toolStatusCurrent, Version: latest, Asset: rec.Asset, Path: binPath}
	}
	// Outdated (or the recorded binary is missing): fetch first, so a
	// failed download leaves the existing binary and record untouched.
	fetched, done := m.fetchSource(name, src)
	if done != nil {
		return *done
	}
	// Unversioned direct sources (pngquant) have no latest version to
	// compare: byte-identical downloads are current and stay unwritten.
	if src.repo == "" && src.ver == "" && filesMatchDisk(m.dir, fetched.files) {
		return installOutcome{Tool: name, Status: toolStatusCurrent, Version: rec.Version, Asset: fetched.asset, Path: binPath}
	}
	return m.commitToolFiles(name, toolStatusUpdated, fetched)
}

// Uninstall removes the files recorded for name from the tool directory and
// drops its version record. Only recorded basenames inside the tool
// directory are touched; a legacy record without a file list falls back to
// the catalogued filenames (archive-scanned companions such as the
// vipsthumbnail DLLs are not recoverable from those records). A record is
// always cleared when its tool is named, even if the files are already
// gone; only a tool with no record can be system-managed.
func (m *toolManager) Uninstall(name string) installOutcome {
	rec, recorded := m.records[name]
	if !recorded {
		if p, source := m.lookup(name); source == toolSourceSystem {
			return installOutcome{Tool: name, Status: toolStatusSystemManaged, Path: p,
				Fallback: "managed by the OS package manager; picrunch did not install it"}
		}
		return installOutcome{Tool: name, Status: toolStatusError, Error: "not installed by picrunch"}
	}
	files := rec.Files
	if len(files) == 0 {
		files = catalogue[name].sources[m.platform()].files
	}
	for _, base := range files {
		p, err := toolDirFile(m.dir, base)
		if err != nil {
			return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
		}
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
		}
	}
	next := make(map[string]installRecord, len(m.records))
	for k, v := range m.records {
		if k != name {
			next[k] = v
		}
	}
	if err := m.commitRecords(next); err != nil {
		return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
	}
	return installOutcome{Tool: name, Status: toolStatusUninstalled, Version: rec.Version}
}

// toolDirFile maps a recorded basename to a path strictly inside dir,
// rejecting separators and relative components so a hand-edited record can
// never delete outside the tool directory.
func toolDirFile(dir, base string) (string, error) {
	if base == "" || base == "." || base == ".." || base != filepath.Base(base) || strings.ContainsAny(base, `/\`) {
		return "", fmt.Errorf("recorded file %q is not a plain filename in the tool directory", base)
	}
	return filepath.Join(dir, base), nil
}

// resolveSource resolves name in the Catalogue for the current platform,
// returning an error or unavailable outcome if none can be downloaded.
func (m *toolManager) resolveSource(name string) (installSource, *installOutcome) {
	entry, known := catalogue[name]
	if !known {
		o := installOutcome{Tool: name, Status: toolStatusError, Error: fmt.Sprintf("unknown tool %q", name)}
		return installSource{}, &o
	}
	src, has := m.sourceForPlatform(entry)
	if !has {
		o := installOutcome{Tool: name, Status: toolStatusUnavailable, Fallback: m.platformFallback(entry)}
		return installSource{}, &o
	}
	return src, nil
}

// hasRecordedCjpegWasm reports whether a recorded cjpeg.wasm module is
// present as a regular file in the tool directory.
func (m *toolManager) hasRecordedCjpegWasm(name string) bool {
	if name != toolCjpeg {
		return false
	}
	rec, recorded := m.records[name]
	if !recorded || rec.Asset != "cjpeg.wasm" {
		return false
	}
	st, err := os.Stat(filepath.Join(m.dir, rec.Asset))
	return err == nil && st.Mode().IsRegular()
}

// toolFilesPresent reports whether every catalogued file for src exists
// as a regular file in the tool directory.
func (m *toolManager) toolFilesPresent(src installSource) bool {
	for _, f := range src.files {
		st, err := os.Stat(filepath.Join(m.dir, f))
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

type fetchedTool struct {
	src     installSource
	version string
	asset   string
	files   map[string][]byte
}

func (m *toolManager) fetchSource(name string, src installSource) (fetchedTool, *installOutcome) {
	ver, asset, downloadURL, err := m.sourceLocation(src)
	if err != nil {
		o := installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
		return fetchedTool{}, &o
	}
	data, err := m.fetchArchive(downloadURL, src.repo != "")
	if err != nil {
		o := installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
		return fetchedTool{}, &o
	}
	files, err := extractWanted(data, asset, src)
	if err != nil {
		o := installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
		return fetchedTool{}, &o
	}
	return fetchedTool{src: src, version: ver, asset: asset, files: files}, nil
}

// commitToolFiles lands fetched files in the tool directory by atomic rename
// and saves version records transactionally (in-memory state updates only
// after installed.json commits to disk).
func (m *toolManager) commitToolFiles(name, status string, fetched fetchedTool) installOutcome {
	if err := os.MkdirAll(m.dir, 0o755); err != nil {
		return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
	}
	names := make([]string, 0, len(fetched.files))
	for base := range fetched.files {
		names = append(names, base)
	}
	sort.Strings(names)
	for _, base := range names {
		dest := filepath.Join(m.dir, base)
		// Clear an empty directory obstructing a managed tool path before atomic rename.
		if info, err := os.Lstat(dest); err == nil && info.IsDir() {
			if err := os.Remove(dest); err != nil {
				return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
			}
		}
		if err := writeFileAtomic(dest, fetched.files[base], 0o755); err != nil {
			return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
		}
	}
	next := make(map[string]installRecord, len(m.records)+1)
	for k, v := range m.records {
		next[k] = v
	}
	next[name] = installRecord{
		Version:     fetched.version,
		Asset:       fetched.asset,
		InstalledAt: m.now().UTC().Format(time.RFC3339),
		Files:       names,
	}
	if err := m.commitRecords(next); err != nil {
		return installOutcome{Tool: name, Status: toolStatusError, Error: err.Error()}
	}
	return installOutcome{
		Tool: name, Status: status, Version: fetched.version, Asset: fetched.asset,
		Path: filepath.Join(m.dir, fetched.src.files[0]),
	}
}

// commitRecords persists next and adopts it only after the write succeeds,
// so a failed save never leaves a phantom in-memory record.
func (m *toolManager) commitRecords(next map[string]installRecord) error {
	if err := saveInstallRecords(m.dir, next); err != nil {
		return err
	}
	m.records = next
	return nil
} // sourceLocation resolves (version, asset name, download URL) for src.
func (m *toolManager) sourceLocation(src installSource) (string, string, string, error) {
	if src.repo == "" {
		u := strings.ReplaceAll(src.url, "{v}", src.ver)
		if m.override != "" {
			if parsed, err := url.Parse(u); err == nil {
				u = m.override + parsed.EscapedPath()
			}
		}
		asset := path.Base(u)
		if parsed, err := url.Parse(u); err == nil {
			asset = path.Base(parsed.Path)
		}
		return src.ver, asset, u, nil
	}
	rel, err := m.fetchRelease(src.repo)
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

func (m *toolManager) fetchRelease(repo string) (*githubRelease, error) {
	if rel, ok := m.releases[repo]; ok {
		return rel, nil
	}
	req, err := http.NewRequest(http.MethodGet, m.apiBase+"/repos/"+repo+"/releases/latest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if m.token != "" {
		req.Header.Set("Authorization", "Bearer "+m.token)
	}
	resp, err := m.client.Do(req)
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
	m.releases[repo] = &rel
	return &rel, nil
}

func (m *toolManager) fetchArchive(downloadURL string, github bool) ([]byte, error) {
	if data, ok := m.archives[downloadURL]; ok {
		return data, nil
	}
	req, err := http.NewRequest(http.MethodGet, downloadURL, nil)
	if err != nil {
		return nil, err
	}
	if github && m.token != "" {
		req.Header.Set("Authorization", "Bearer "+m.token)
	}
	resp, err := m.client.Do(req)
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
	m.archives[downloadURL] = data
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

// extractWanted reads an archive (zip, tar.gz, tar.bz2, tar.lz or .deb)
// fully in memory and returns only the wanted basenames (plus binDir
// companions), keyed by basename. Nothing is written here, so a rejected
// archive leaves the tool directory untouched.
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
	// WASM fallback assets are bare modules, not archives: when the
	// catalogued file is a .wasm module, the whole download is that file.
	if bytes.HasPrefix(data, []byte("\x00asm")) {
		for _, f := range src.files {
			if strings.HasSuffix(f, ".wasm") {
				return map[string][]byte{f: data}, nil
			}
		}
	}
	isZip := bytes.HasPrefix(data, []byte("PK\x03\x04"))
	isGzip := bytes.HasPrefix(data, []byte("\x1f\x8b"))
	isBzip2 := bytes.HasPrefix(data, []byte("BZh"))
	isLzip := bytes.HasPrefix(data, []byte("LZIP"))
	isDeb := bytes.HasPrefix(data, []byte("!<arch>\n"))
	var tarReader io.Reader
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
		tarReader = gr
	case isBzip2:
		tarReader = bzip2.NewReader(bytes.NewReader(data))
	case isLzip:
		tarReader = newLzipReader(data)
	case isDeb:
		member, err := findDebDataTarXZ(data)
		if err != nil {
			return nil, fmt.Errorf("read archive %s: %v", asset, err)
		}
		xr, err := xz.NewReader(bytes.NewReader(member))
		if err != nil {
			return nil, fmt.Errorf("read archive %s: %v", asset, err)
		}
		tarReader = xr
	default:
		return nil, fmt.Errorf("unsupported archive format for %s (only zip, tar.gz, tar.bz2, tar.lz and deb can be extracted)", asset)
	}
	if tarReader != nil {
		if err := readTarEntries(tarReader, collect); err != nil {
			return nil, err
		}
		if _, err := io.Copy(io.Discard, tarReader); err != nil {
			return nil, fmt.Errorf("read archive %s: %v", asset, err)
		}
	}
	for _, f := range src.files {
		if _, ok := got[f]; !ok {
			return nil, fmt.Errorf("archive %s does not contain %s", asset, f)
		}
	}
	return got, nil
}

// findDebDataTarXZ locates data.tar.xz inside a Unix ar (.deb) archive.
func findDebDataTarXZ(data []byte) ([]byte, error) {
	const (
		arMagic     = "!<arch>\n"
		arHeaderLen = 60
	)
	if !bytes.HasPrefix(data, []byte(arMagic)) {
		return nil, errors.New("missing ar magic")
	}
	pos := len(arMagic)
	for pos < len(data) {
		if pos+arHeaderLen > len(data) {
			return nil, errors.New("truncated ar header")
		}
		hdr := data[pos : pos+arHeaderLen]
		if hdr[58] != '`' || hdr[59] != '\n' {
			return nil, errors.New("malformed ar header")
		}
		name := strings.TrimSuffix(strings.TrimRight(string(hdr[0:16]), " "), "/")
		sizeStr := strings.TrimSpace(string(hdr[48:58]))
		size, err := strconv.ParseInt(sizeStr, 10, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("invalid ar member size %q", sizeStr)
		}
		pos += arHeaderLen
		if size > int64(len(data)-pos) {
			return nil, fmt.Errorf("truncated ar member %q", name)
		}
		body := data[pos : pos+int(size)]
		if name == "data.tar.xz" {
			return body, nil
		}
		pos += int(size)
		if size%2 == 1 {
			pos++
		}
	}
	return nil, errors.New("missing data.tar.xz member")
}

// lzipReader decodes one or more concatenated lzip v1 members by framing
// each member's raw LZMA stream with a classic 13-byte header for
// ulikunitz/xz/lzma and verifying its 20-byte trailer (CRC32, data size,
// member size).
type lzipReader struct {
	data    []byte
	pos     int
	cur     *lzma.Reader
	curPos  int
	curCR   *countingByteReader
	curCRC  uint32
	curSize uint64
}

func newLzipReader(data []byte) *lzipReader {
	return &lzipReader{data: data}
}

func (l *lzipReader) Read(p []byte) (int, error) {
	const (
		lzipMagic      = "LZIP"
		lzipHeaderLen  = 6
		lzipTrailerLen = 20
		lzipMinDict    = 1 << 12
		lzipMaxDict    = 1 << 29 // 512 MiB per lzip v1 spec
		lzipLZMAProp   = 0x5d    // lc=3, lp=0, pb=2
	)
	for {
		if l.cur == nil {
			if l.pos == len(l.data) {
				return 0, io.EOF
			}
			rem := l.data[l.pos:]
			if len(rem) < lzipHeaderLen+lzipTrailerLen {
				return 0, errors.New("truncated lzip member")
			}
			if string(rem[:4]) != lzipMagic {
				return 0, errors.New("missing lzip magic")
			}
			if rem[4] != 1 {
				return 0, fmt.Errorf("unsupported lzip version %d", rem[4])
			}
			ds := rem[5]
			base := uint64(1) << (ds & 0x1f)
			dictSize := base - (base/16)*uint64(ds>>5)
			if dictSize < lzipMinDict || dictSize > lzipMaxDict {
				return 0, fmt.Errorf("invalid lzip dictionary size %d", dictSize)
			}
			// Synthesise a classic 13-byte LZMA header with unknown size
			// so lzma.Reader stops at the end-of-stream marker.
			var hdr [lzma.HeaderLen]byte
			hdr[0] = lzipLZMAProp
			binary.LittleEndian.PutUint32(hdr[1:5], uint32(dictSize))
			binary.LittleEndian.PutUint64(hdr[5:13], ^uint64(0))
			l.curPos = l.pos
			l.curCR = &countingByteReader{hdr: hdr[:], r: bytes.NewReader(rem[lzipHeaderLen:])}
			lr, err := (lzma.ReaderConfig{DictCap: int(dictSize)}).NewReader(l.curCR)
			if err != nil {
				return 0, fmt.Errorf("lzip decode init: %v", err)
			}
			l.cur = lr
			l.curCRC = 0
			l.curSize = 0
		}
		n, err := l.cur.Read(p)
		if n > 0 {
			l.curCRC = crc32.Update(l.curCRC, crc32.IEEETable, p[:n])
			l.curSize += uint64(n)
		}
		if err == io.EOF {
			trailerStart := l.curPos + lzipHeaderLen + l.curCR.n
			if trailerStart+lzipTrailerLen > len(l.data) {
				return n, errors.New("truncated lzip trailer")
			}
			trailer := l.data[trailerStart : trailerStart+lzipTrailerLen]
			wantCRC := binary.LittleEndian.Uint32(trailer[0:4])
			wantSize := binary.LittleEndian.Uint64(trailer[4:12])
			wantMember := binary.LittleEndian.Uint64(trailer[12:20])
			gotMember := uint64(lzipHeaderLen + l.curCR.n + lzipTrailerLen)
			if l.curCRC != wantCRC {
				return n, fmt.Errorf("lzip crc32 mismatch: got %08x, want %08x", l.curCRC, wantCRC)
			}
			if l.curSize != wantSize {
				return n, fmt.Errorf("lzip data size mismatch: got %d, want %d", l.curSize, wantSize)
			}
			if gotMember != wantMember {
				return n, fmt.Errorf("lzip member size mismatch: got %d, want %d", gotMember, wantMember)
			}
			l.pos = trailerStart + lzipTrailerLen
			l.cur = nil
			l.curCR = nil
			if n > 0 {
				return n, nil
			}
			continue
		}
		return n, err
	}
}

// countingByteReader serves hdr before r and counts only bytes consumed
// from r, implementing io.ByteReader so lzma.Reader never buffers past the
// end-of-stream marker.
type countingByteReader struct {
	hdr []byte
	r   *bytes.Reader
	n   int
}

func (c *countingByteReader) Read(p []byte) (int, error) {
	if len(c.hdr) > 0 {
		n := copy(p, c.hdr)
		c.hdr = c.hdr[n:]
		return n, nil
	}
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func (c *countingByteReader) ReadByte() (byte, error) {
	if len(c.hdr) > 0 {
		b := c.hdr[0]
		c.hdr = c.hdr[1:]
		return b, nil
	}
	b, err := c.r.ReadByte()
	if err == nil {
		c.n++
	}
	return b, err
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
	tmp, err := os.CreateTemp(dir, atomicTempPattern)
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
