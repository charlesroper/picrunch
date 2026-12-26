package main

// Installer black-box tests: run the compiled picrunch binary as a
// subprocess against a local fake release server (injectable API base),
// asserting only on files landed, the JSON report, stderr and exit code.

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ulikunitz/xz"
	"github.com/ulikunitz/xz/lzma"
)

// outcomeJSON mirrors the install report JSON contract.
type outcomeJSON struct {
	Tool     string `json:"tool"`
	Status   string `json:"status"`
	Version  string `json:"version,omitempty"`
	Asset    string `json:"asset,omitempty"`
	Path     string `json:"path,omitempty"`
	Fallback string `json:"fallback,omitempty"`
	Error    string `json:"error,omitempty"`
}

type reportJSON struct {
	ToolDir string        `json:"tool_dir"`
	OK      bool          `json:"ok"`
	Tools   []outcomeJSON `json:"tools"`
}

type installedRecord struct {
	Version     string   `json:"version,omitempty"`
	Asset       string   `json:"asset"`
	InstalledAt string   `json:"installed_at"`
	Files       []string `json:"files,omitempty"`
}

// oxipngAssetName is the frozen catalogue asset for this platform
// (docs/adr/0001-downloadable-tool-catalogue.md), version 9.9.9 here.
func oxipngAssetName() string { return oxipngAssetFor("9.9.9") }

// oxipngAssetFor is oxipngAssetName for an arbitrary version (no "v").
func oxipngAssetFor(v string) string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "oxipng-" + v + "-x86_64-unknown-linux-gnu.tar.gz"
	case "linux/arm64":
		return "oxipng-" + v + "-aarch64-unknown-linux-gnu.tar.gz"
	case "windows/amd64":
		return "oxipng-" + v + "-x86_64-pc-windows-msvc.zip"
	case "darwin/amd64":
		return "oxipng-" + v + "-x86_64-apple-darwin.tar.gz"
	case "darwin/arm64":
		return "oxipng-" + v + "-aarch64-apple-darwin.tar.gz"
	}
	return ""
}

const fakeOxipngBody = "fake oxipng binary\n"

// oxipngArchive builds the fake release archive for this platform; when
// escape is set it also carries a path-escaping entry.
func oxipngArchive(t *testing.T, escape bool) []byte {
	t.Helper()
	name := exeName("oxipng")
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		w, err := zw.Create("oxipng-9.9.9-x86_64-pc-windows-msvc/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(fakeOxipngBody)); err != nil {
			t.Fatal(err)
		}
		if escape {
			w, err := zw.Create("../evil.txt")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte("evil")); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	entry := "oxipng-9.9.9/" + name
	if err := tw.WriteHeader(&tar.Header{Name: entry, Mode: 0o755, Size: int64(len(fakeOxipngBody))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(fakeOxipngBody)); err != nil {
		t.Fatal(err)
	}
	if escape {
		if err := tw.WriteHeader(&tar.Header{Name: "../evil.txt", Mode: 0o644, Size: 4}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte("evil")); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeReleaseServer serves GitHub-API-shaped release metadata for oxipng
// and the archive it points at. mode selects the branch: "" (happy),
// "noasset" (release without the catalogue asset) or "escape".
type fakeReleaseServer struct {
	mode  string
	auth  string
	paths []string
	// Tag is the oxipng latest-release tag; "" means v9.9.9.
	Tag string
	// DLStatus, when non-zero, is served instead of the oxipng archive.
	DLStatus int
	Code     []byte
	// Whole-catalogue archives, served on their direct paths.
	LibwebpCode  []byte
	PngquantCode []byte
	AvifCode     []byte
	// Picrunch-release WASM assets: Tag ("" means v2.0.0) and the bare
	// module body served for every <tool>.wasm download.
	WasmTag  string
	WasmCode []byte
}

const fakeWasmBody = "\x00asm fake wasm module\n"

func (s *fakeReleaseServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.paths = append(s.paths, r.URL.Path)
		switch {
		case r.URL.Path == "/repos/oxipng/oxipng/releases/latest":
			if s.mode == "release500" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			s.auth = r.Header.Get("Authorization")
			tag := s.Tag
			if tag == "" {
				tag = "v9.9.9"
			}
			name := oxipngAssetFor(strings.TrimPrefix(tag, "v"))
			assets := []map[string]any{}
			if s.mode == "noasset" {
				assets = append(assets, map[string]any{
					"name":                 "unrelated.zip",
					"browser_download_url": "http://" + r.Host + "/dl/unrelated.zip",
				})
			} else {
				assets = append(assets, map[string]any{
					"name":                 name,
					"browser_download_url": "http://" + r.Host + "/dl/oxipng-archive",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tag,
				"assets":   assets,
			})
		case r.URL.Path == "/dl/oxipng-archive":
			if s.DLStatus != 0 {
				w.WriteHeader(s.DLStatus)
				return
			}
			_, _ = w.Write(s.Code)
		case r.URL.Path == "/dl/avif-archive":
			_, _ = w.Write(s.AvifCode)
		case r.URL.Path == "/repos/charlesroper/picrunch/releases/latest":
			tag := s.WasmTag
			if tag == "" {
				tag = "v2.0.0"
			}
			var assets []map[string]any
			for _, tool := range []string{"cjpeg", "jpegtran", "pngquant", "avifenc", "avifdec", "dssim", "gifsicle", "icotool"} {
				assets = append(assets, map[string]any{
					"name":                 tool + ".wasm",
					"browser_download_url": "http://" + r.Host + "/dl/" + tool + ".wasm",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": tag,
				"assets":   assets,
			})
		case strings.HasSuffix(r.URL.Path, ".wasm"):
			body := s.WasmCode
			if len(body) == 0 {
				body = []byte(fakeWasmBody)
			}
			_, _ = w.Write(body)
		case strings.Contains(r.URL.Path, "/repos/AOMediaCodec/libavif/releases/latest"):
			asset := avifAssetName()
			if asset == "" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v1.4.2",
				"assets": []map[string]any{{
					"name":                 asset,
					"browser_download_url": "http://" + r.Host + "/dl/avif-archive",
				}},
			})
		case strings.Contains(r.URL.Path, "libwebp-"):
			_, _ = w.Write(s.LibwebpCode)
		case strings.Contains(r.URL.Path, "pngquant"):
			_, _ = w.Write(s.PngquantCode)
		default:
			http.NotFound(w, r)
		}
	})
}

// runInstallCLI runs the compiled binary with install env pointed at dir and
// the fake server.
func runInstallCLI(t *testing.T, dir, serverURL, token string, args ...string) (reportJSON, string, int) {
	t.Helper()
	return runCLIWithPath(t, dir, serverURL, token, "", args...)
}

// runCLIWithPath is runInstallCLI with an explicit PATH directory ("" = an
// empty directory, so nothing resolves from the system PATH).
func runCLIWithPath(t *testing.T, dir, serverURL, token, pathDir string, args ...string) (reportJSON, string, int) {
	t.Helper()
	stdout, stderr, code := runCLI(t, dir, serverURL, token, pathDir, args...)
	var rep reportJSON
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("install %v report JSON: %v\nstdout=%s stderr=%q", args, err, stdout, stderr)
	}
	return rep, stderr, code
}

// runCLI runs the compiled binary and returns raw stdout, stderr and exit code
// (for invocations such as bare uninstall that emit no JSON report).
func runCLI(t *testing.T, dir, serverURL, token, pathDir string, args ...string) (string, string, int) {
	t.Helper()
	pic, _ := ensureBuilt(t)
	cmd := exec.Command(pic, args...)
	if pathDir == "" {
		pathDir = filepath.Join(dir, "..", "nopath")
		_ = os.MkdirAll(pathDir, 0o755)
	}
	env := []string{
		"PICRUNCH_BIN_DIR=" + dir,
		"PATH=" + pathDir,
	}
	if serverURL != "" {
		env = append(env, "PICRUNCH_API_BASE="+serverURL)
	}
	if token != "" {
		env = append(env, "GITHUB_TOKEN="+token)
	}
	if runtime.GOOS == "windows" {
		env = append(env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	}
	cmd.Env = env
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			t.Fatalf("run %v: %v", args, err)
		}
	}
	return string(stdout), stderr.String(), code
}

func findOutcome(t *testing.T, rep reportJSON, tool string) outcomeJSON {
	t.Helper()
	for _, o := range rep.Tools {
		if o.Tool == tool {
			return o
		}
	}
	t.Fatalf("no outcome for %s in %+v", tool, rep.Tools)
	return outcomeJSON{}
}

// readInstallRecords loads installed.json from dir.
func readInstallRecords(t *testing.T, dir string) map[string]installedRecord {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatalf("installed.json: %v", err)
	}
	var records map[string]installedRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatalf("installed.json: %v (%s)", err, raw)
	}
	return records
}

func TestInstallOxipngFromFakeReleaseServer(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rep, stderr, code := runInstallCLI(t, dir, ts.URL, "sekrit-token", "install", "oxipng")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q report=%+v", code, stderr, rep)
	}
	if !rep.OK || rep.ToolDir != dir {
		t.Fatalf("report ok=%v tool_dir=%q, want true/%q", rep.OK, rep.ToolDir, dir)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "installed" || o.Version != "v9.9.9" || o.Asset != oxipngAssetName() {
		t.Fatalf("outcome=%+v, want installed v9.9.9 asset %s", o, oxipngAssetName())
	}
	binPath := filepath.Join(dir, exeName("oxipng"))
	if o.Path != binPath {
		t.Fatalf("path=%q, want %q", o.Path, binPath)
	}
	data, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatalf("installed binary: %v", err)
	}
	if string(data) != fakeOxipngBody {
		t.Fatalf("binary content=%q, want %q", data, fakeOxipngBody)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm()&0o111 == 0 {
			t.Fatalf("binary mode %v has no execute bit", st.Mode().Perm())
		}
	}
	if srv.auth != "Bearer sekrit-token" {
		t.Fatalf("release lookup Authorization=%q, want Bearer token from GITHUB_TOKEN", srv.auth)
	}

	// Version record beside the tools.
	raw, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatalf("installed.json: %v", err)
	}
	var records map[string]installedRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatalf("installed.json: %v (%s)", err, raw)
	}
	rec := records["oxipng"]
	if rec.Version != "v9.9.9" || rec.Asset != oxipngAssetName() {
		t.Fatalf("record=%+v, want v9.9.9/%s", rec, oxipngAssetName())
	}
	if _, err := time.Parse(time.RFC3339, rec.InstalledAt); err != nil {
		t.Fatalf("installed_at=%q not RFC3339: %v", rec.InstalledAt, err)
	}
}

// avifAssetName is the frozen libavif asset for this platform (ADR 0001),
// or "" where libavif publishes no zip for the platform.
func avifAssetName() string {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64":
		return "linux-artifacts.zip"
	case "darwin/arm64":
		return "macOS-artifacts.zip"
	case "windows/amd64":
		return "windows-artifacts.zip"
	}
	return ""
}

type archiveEntry struct{ name, body string }

// makeArchive builds a zip on Windows and a tar.gz elsewhere holding the
// given entries (production sniffs the format by magic bytes).
func makeArchive(t *testing.T, entries []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	if runtime.GOOS == "windows" {
		zw := zip.NewWriter(&buf)
		for _, e := range entries {
			w, err := zw.Create(e.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e.name, Mode: 0o755, Size: int64(len(e.body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// TestInstallCjpegWasmFallback: cjpeg has no official native prebuilt on
// any platform, so install downloads the bare cjpeg.wasm asset from the
// picrunch release and records its filename and version (ticket #19).
func TestInstallCjpegWasmFallback(t *testing.T) {
	t.Parallel()
	srv := &fakeReleaseServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rep, stderr, code := runInstallCLI(t, dir, ts.URL, "", "install", "cjpeg", "jpegtran")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q report=%+v, want 0", code, stderr, rep)
	}
	for _, tool := range []string{"cjpeg", "jpegtran"} {
		o := findOutcome(t, rep, tool)
		asset := tool + ".wasm"
		if o.Status != "installed" || o.Version != "v2.0.0" || o.Asset != asset {
			t.Fatalf("%s outcome=%+v, want installed v2.0.0 asset %s", tool, o, asset)
		}
		if want := filepath.Join(dir, asset); o.Path != want {
			t.Fatalf("%s path=%q, want %q", tool, o.Path, want)
		}
		data, err := os.ReadFile(filepath.Join(dir, asset))
		if err != nil {
			t.Fatalf("%s module: %v", tool, err)
		}
		if string(data) != fakeWasmBody {
			t.Fatalf("%s module=%q, want %q", tool, data, fakeWasmBody)
		}
		rec := readInstallRecords(t, dir)[tool]
		if rec.Version != "v2.0.0" || rec.Asset != asset || !slices.Equal(rec.Files, []string{asset}) {
			t.Fatalf("%s record=%+v, want v2.0.0/%s files=[%s]", tool, rec, asset, asset)
		}
	}
}

// TestToolManagerWasmFallbackCrossPlatform: on platforms without an
// official native prebuilt, install downloads the .wasm fallback; where a
// native prebuilt exists it still wins (ADR 0001 matrix, ADR 0002).
func TestToolManagerWasmFallbackCrossPlatform(t *testing.T) {
	t.Parallel()
	srv := &fakeReleaseServer{
		PngquantCode: makeArchive(t, []archiveEntry{{"pngquant", "fake native pngquant\n"}}),
	}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	cells := []struct {
		goos, goarch string
		tool         string
		wantAsset    string
		wantFile     string
		wantBody     string
		wantVersion  string // picrunch release tag for .wasm cells; "" for unversioned native pngquant
	}{
		// No native prebuilt: WASM fallback (ADR 0001 absent cells).
		{"linux", "arm64", "pngquant", "pngquant.wasm", "pngquant.wasm", fakeWasmBody, "v2.0.0"},
		{"linux", "arm64", "avifenc", "avifenc.wasm", "avifenc.wasm", fakeWasmBody, "v2.0.0"},
		{"linux", "arm64", "jpegtran", "jpegtran.wasm", "jpegtran.wasm", fakeWasmBody, "v2.0.0"},
		{"darwin", "amd64", "avifenc", "avifenc.wasm", "avifenc.wasm", fakeWasmBody, "v2.0.0"},
		{"windows", "amd64", "cjpeg", "cjpeg.wasm", "cjpeg.wasm", fakeWasmBody, "v2.0.0"},
		// Official native prebuilt exists: native still preferred.
		{"linux", "amd64", "pngquant", "pngquant-linux.tar.bz2", "pngquant", "fake native pngquant\n", ""},
		{"darwin", "amd64", "pngquant", "pngquant.tar.bz2", "pngquant", "fake native pngquant\n", ""},
	}
	for _, c := range cells {
		dir := t.TempDir()
		mgr := newToolManager(toolManagerOptions{
			dir:     dir,
			goos:    c.goos,
			goarch:  c.goarch,
			apiBase: ts.URL,
			lookup:  missingLookup,
		}, nil)
		o := mgr.Install(c.tool)
		if o.Status != "installed" || o.Asset != c.wantAsset || o.Version != c.wantVersion {
			t.Fatalf("%s/%s %s: outcome=%+v, want installed asset=%s version=%q", c.goos, c.goarch, c.tool, o, c.wantAsset, c.wantVersion)
		}
		if want := filepath.Join(dir, c.wantFile); o.Path != want {
			t.Fatalf("%s/%s %s: path=%q, want %q", c.goos, c.goarch, c.tool, o.Path, want)
		}
		data, err := os.ReadFile(filepath.Join(dir, c.wantFile))
		if err != nil {
			t.Fatalf("%s/%s %s: %v", c.goos, c.goarch, c.tool, err)
		}
		if string(data) != c.wantBody {
			t.Fatalf("%s/%s %s: body=%q, want %q", c.goos, c.goarch, c.tool, data, c.wantBody)
		}
		records, err := loadInstallRecords(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rec := records[c.tool]; rec.Asset != c.wantAsset || !slices.Equal(rec.Files, []string{c.wantFile}) {
			t.Fatalf("%s/%s %s: record=%+v, want asset=%s files=[%s]", c.goos, c.goarch, c.tool, rec, c.wantAsset, c.wantFile)
		}
	}
}

// TestCatalogueCore6CoverageAllPlatforms: every Core 6 tool resolves a
// downloadable source on all five supported platforms (native prebuilt
// or WASM fallback), per ADR 0002's 100% coverage baseline.
func TestCatalogueCore6CoverageAllPlatforms(t *testing.T) {
	t.Parallel()
	core6 := []string{"cjpeg", "jpegtran", "pngquant", "oxipng", "cwebp", "avifenc"}
	platforms := [][2]string{
		{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"},
		{"darwin", "amd64"}, {"darwin", "arm64"},
	}
	for _, p := range platforms {
		mgr := newToolManager(toolManagerOptions{dir: t.TempDir(), goos: p[0], goarch: p[1], lookup: missingLookup}, nil)
		for _, tool := range core6 {
			if _, done := mgr.resolveSource(tool); done != nil {
				t.Errorf("%s/%s %s: resolveSource done=%+v, want downloadable source", p[0], p[1], tool, done)
			}
		}
	}
}

// TestUpdateRecordedCjpegWasmOverStockPath: a recorded cjpeg.wasm is
// picrunch-managed even when a stock native cjpeg sits on PATH, so update
// reports current/updated for the module instead of system-managed, and
// uninstall removes the module without touching the stock binary (#19).
func TestUpdateRecordedCjpegWasmOverStockPath(t *testing.T) {
	t.Parallel()
	srv := &fakeReleaseServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	if rep, _, code := runInstallCLI(t, dir, ts.URL, "", "install", "cjpeg"); code != 0 || findOutcome(t, rep, "cjpeg").Status != "installed" {
		t.Fatalf("install exit=%d report=%+v, want cjpeg.wasm installed", code, rep)
	}

	sysbin := t.TempDir()
	stock := filepath.Join(sysbin, exeName("cjpeg"))
	if err := os.WriteFile(stock, []byte("stock cjpeg\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	rep, _, code := runCLIWithPath(t, dir, ts.URL, "", sysbin, "update", "cjpeg")
	if code != 0 {
		t.Fatalf("update exit=%d, want 0 (recorded .wasm is managed, not system-managed)\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "cjpeg")
	if o.Status != "current" || o.Version != "v2.0.0" || o.Asset != "cjpeg.wasm" {
		t.Fatalf("outcome=%+v, want current v2.0.0 cjpeg.wasm", o)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "cjpeg.wasm")); string(data) != fakeWasmBody {
		t.Fatalf("cjpeg.wasm rewritten on current: %q", data)
	}

	srv2 := &fakeReleaseServer{WasmTag: "v2.0.1", WasmCode: []byte("\x00asm newer cjpeg\n")}
	ts2 := httptest.NewServer(srv2.handler())
	defer ts2.Close()
	rep, _, code = runCLIWithPath(t, dir, ts2.URL, "", sysbin, "update", "cjpeg")
	if code != 0 {
		t.Fatalf("update(newer) exit=%d, want 0\nreport=%+v", code, rep)
	}
	if o := findOutcome(t, rep, "cjpeg"); o.Status != "updated" || o.Version != "v2.0.1" || o.Asset != "cjpeg.wasm" {
		t.Fatalf("outcome=%+v, want updated v2.0.1 cjpeg.wasm", o)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "cjpeg.wasm")); string(data) != "\x00asm newer cjpeg\n" {
		t.Fatalf("cjpeg.wasm=%q, want newer module", data)
	}

	rep, _, code = runCLIWithPath(t, dir, ts2.URL, "", sysbin, "uninstall", "cjpeg")
	if code != 0 {
		t.Fatalf("uninstall exit=%d, want 0\nreport=%+v", code, rep)
	}
	if o := findOutcome(t, rep, "cjpeg"); o.Status != "uninstalled" {
		t.Fatalf("outcome=%+v, want uninstalled", o)
	}
	assertAbsent(t, filepath.Join(dir, "cjpeg.wasm"))
	if data, _ := os.ReadFile(stock); string(data) != "stock cjpeg\n" {
		t.Fatalf("stock cjpeg changed: %q", data)
	}
}

// TestUpdateRecordedCjpegWasmCrossPlatform is the in-process
// stock-override cell for linux/arm64 and darwin/amd64: a recorded
// cjpeg.wasm present in the tool directory updates as current even
// when a stock cjpeg resolves from the system PATH — the single
// exception to system-managed (ADR 0002). A recorded pngquant.wasm
// over PATH, and a cjpeg.wasm module gone from disk, stay
// system-managed.
func TestUpdateRecordedCjpegWasmCrossPlatform(t *testing.T) {
	t.Parallel()
	srv := &fakeReleaseServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	stockLookup := func(name string) (string, string) {
		return "/usr/bin/" + name, toolSourceSystem
	}
	for _, plat := range [][2]string{{"linux", "arm64"}, {"darwin", "amd64"}} {
		dir := t.TempDir()
		seedRecords(t, dir, map[string]installedRecord{
			"pngquant": {Version: "v2.0.0", Asset: "pngquant.wasm", InstalledAt: "2026-01-01T00:00:00Z", Files: []string{"pngquant.wasm"}},
			"cjpeg":    {Version: "v2.0.0", Asset: "cjpeg.wasm", InstalledAt: "2026-01-01T00:00:00Z", Files: []string{"cjpeg.wasm"}},
		})
		for _, f := range []string{"pngquant.wasm", "cjpeg.wasm"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(fakeWasmBody), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		records, err := loadInstallRecords(dir)
		if err != nil {
			t.Fatal(err)
		}
		mgr := newToolManager(toolManagerOptions{dir: dir, goos: plat[0], goarch: plat[1], apiBase: ts.URL, lookup: stockLookup}, records)
		if o := mgr.Update("cjpeg"); o.Status != "current" || o.Version != "v2.0.0" {
			t.Fatalf("%s/%s cjpeg update=%+v, want current v2.0.0 (recorded cjpeg.wasm over stock PATH)", plat[0], plat[1], o)
		}
		if o := mgr.Update("pngquant"); o.Status != "system-managed" {
			t.Fatalf("%s/%s pngquant update=%+v, want system-managed (exception is cjpeg-only)", plat[0], plat[1], o)
		}
		if err := os.Remove(filepath.Join(dir, "cjpeg.wasm")); err != nil {
			t.Fatal(err)
		}
		if o := mgr.Update("cjpeg"); o.Status != "system-managed" {
			t.Fatalf("%s/%s cjpeg update without module=%+v, want system-managed", plat[0], plat[1], o)
		}
	}
}

func TestInstallNoAssetIsError(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{mode: "noasset", Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "install", "oxipng")
	if code != 2 {
		t.Fatalf("exit=%d, want 2 (per-tool error is partial failure)\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "error" || !strings.Contains(o.Error, "has no asset") || !strings.Contains(o.Error, oxipngAssetName()) {
		t.Fatalf("outcome=%+v, want error naming the missing asset %s", o, oxipngAssetName())
	}
	assertAbsent(t, filepath.Join(dir, exeName("oxipng")))
}

func TestInstallArchiveEscapeRejected(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{mode: "escape", Code: oxipngArchive(t, true)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	root := t.TempDir()
	dir := filepath.Join(root, "tools")
	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "install", "oxipng")
	if code != 2 {
		t.Fatalf("exit=%d, want 2\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "error" || !strings.Contains(o.Error, "escapes") {
		t.Fatalf("outcome=%+v, want escape rejection error", o)
	}
	assertAbsent(t, filepath.Join(root, "evil.txt"))
	assertAbsent(t, filepath.Join(dir, "evil.txt"))
	assertAbsent(t, filepath.Join(dir, exeName("oxipng")))
	assertAbsent(t, filepath.Join(dir, "installed.json"))
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".picrunch-tmp-") {
				t.Fatalf("temp leftover %s in tool dir", e.Name())
			}
		}
	}
}

func TestInstallUnavailableReportsFallback(t *testing.T) {
	t.Parallel()
	// magick has no downloadable source on any platform (native or
	// WASM), so it stays the unavailable-with-fallback case everywhere.
	tool, wantSubstr := "magick", "sudo apt install imagemagick"
	switch runtime.GOOS {
	case "darwin":
		wantSubstr = "brew install imagemagick"
	case "windows":
		wantSubstr = "scoop install imagemagick"
	}
	srv := &fakeReleaseServer{}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rep, stderr, code := runInstallCLI(t, dir, ts.URL, "", "install", tool)
	if code != 2 {
		t.Fatalf("exit=%d stderr=%q, want 2\nreport=%+v", code, stderr, rep)
	}
	o := findOutcome(t, rep, tool)
	if o.Status != "unavailable" {
		t.Fatalf("outcome=%+v, want unavailable", o)
	}
	if !strings.Contains(o.Fallback, wantSubstr) {
		t.Fatalf("fallback=%q, want it to contain %q", o.Fallback, wantSubstr)
	}
	if len(srv.paths) != 0 {
		t.Fatalf("unavailable tool made %d network requests %v, want none (no shell, no prompt, no download)", len(srv.paths), srv.paths)
	}
}

func TestInstallUnknownToolExit1(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tools")
	rep, _, code := runInstallCLI(t, dir, "", "", "install", "nosuchtool")
	if code != 1 {
		t.Fatalf("exit=%d, want 1 for unknown tool\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "nosuchtool")
	if o.Status != "error" || !strings.Contains(o.Error, "unknown tool") {
		t.Fatalf("outcome=%+v, want unknown-tool error", o)
	}
	if rep.OK {
		t.Fatalf("report ok=true, want false: %+v", rep)
	}

	// Mixed with a known tool the whole request is rejected before
	// anything installs.
	if oxipngAssetName() == "" {
		return
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	dir2 := filepath.Join(t.TempDir(), "tools")
	rep, _, code = runInstallCLI(t, dir2, ts.URL, "", "install", "bogus", "oxipng")
	if code != 1 {
		t.Fatalf("mixed exit=%d, want 1\nreport=%+v", code, rep)
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "error" {
		t.Fatalf("oxipng outcome=%+v, want error (not installed)", o)
	}
	assertAbsent(t, filepath.Join(dir2, exeName("oxipng")))
}

func TestInstallPartialContinuesAndPreservesRecords(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	root := t.TempDir()
	dir := filepath.Join(root, "tools")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	seed := map[string]installedRecord{
		"pngquant": {Version: "3.0.3", Asset: "pngquant-linux.tar.bz2", InstalledAt: "2026-01-01T00:00:00Z"},
	}
	raw, err := json.Marshal(seed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "installed.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	// magick first (unavailable on every platform): its outcome must
	// not stop oxipng installing after it.
	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "install", "magick", "oxipng")
	if code != 2 {
		t.Fatalf("exit=%d, want 2 (magick unavailable, oxipng installed)\nreport=%+v", code, rep)
	}
	if o := findOutcome(t, rep, "magick"); o.Status != "unavailable" {
		t.Fatalf("magick outcome=%+v, want unavailable", o)
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "installed" {
		t.Fatalf("oxipng outcome=%+v, want installed despite earlier failure", o)
	}

	raw, err = os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]installedRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(records["pngquant"], seed["pngquant"]) {
		t.Fatalf("pre-existing pngquant record=%+v, want preserved %+v", records["pngquant"], seed["pngquant"])
	}
	if records["oxipng"].Version != "v9.9.9" {
		t.Fatalf("oxipng record=%+v, want version v9.9.9", records["oxipng"])
	}
}

func TestInstallNoArgumentsWholeCatalogue(t *testing.T) {
	t.Parallel()
	srv := &fakeReleaseServer{
		Code: oxipngArchive(t, false),
		LibwebpCode: makeArchive(t, []archiveEntry{
			{"libwebp-1.6.0/bin/" + exeName("cwebp"), "fake cwebp\n"},
			{"libwebp-1.6.0/bin/" + exeName("dwebp"), "fake dwebp\n"},
			{"libwebp-1.6.0/bin/" + exeName("gif2webp"), "fake gif2webp\n"},
		}),
		PngquantCode: makeArchive(t, []archiveEntry{{exeName("pngquant"), "fake pngquant\n"}}),
		AvifCode:     makeArchive(t, []archiveEntry{{exeName("avifenc"), "fake avifenc\n"}, {exeName("avifdec"), "fake avifdec\n"}}),
	}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rep, stderr, code := runInstallCLI(t, dir, ts.URL, "", "install")
	// Some catalogue tools are unavailable on every platform (svgo,
	// magick), so a whole-catalogue run is always partial.
	if code != 2 {
		t.Fatalf("exit=%d stderr=%q, want 2\nreport ok=%v tools=%+v", code, stderr, rep.OK, rep.Tools)
	}
	if rep.OK {
		t.Fatalf("report ok=true, want false when tools are unavailable")
	}
	want := []string{
		"pngquant", "oxipng", "ect", "cwebp", "dwebp", "avifenc", "avifdec",
		"cjpeg", "jpegtran", "cjxl", "vipsthumbnail", "gifsicle", "gif2webp",
		"svgo", "ssimulacra2", "dssim", "icotool", "magick", "ffmpeg",
	}
	if len(rep.Tools) != len(want) {
		t.Fatalf("got %d outcomes, want %d (%+v)", len(rep.Tools), len(want), rep.Tools)
	}
	for i, name := range want {
		if rep.Tools[i].Tool != name {
			t.Fatalf("outcome[%d]=%s, want catalogue order %s", i, rep.Tools[i].Tool, name)
		}
		if rep.Tools[i].Status == "" {
			t.Fatalf("outcome[%d] (%s) has empty status", i, name)
		}
	}
	// Downloadable-on-every-platform tools install from the fake.
	for _, name := range []string{"oxipng", "cwebp", "dwebp", "gif2webp"} {
		if o := findOutcome(t, rep, name); o.Status != "installed" {
			t.Fatalf("%s outcome=%+v, want installed", name, o)
		}
	}
	if o := findOutcome(t, rep, "ffmpeg"); o.Status != "unavailable" || !strings.Contains(o.Fallback, "ffmpeg") {
		t.Fatalf("ffmpeg outcome=%+v, want unavailable with ffmpeg fallback", o)
	}
	if runtime.GOOS == "linux" {
		if o := findOutcome(t, rep, "ect"); o.Status != "unavailable" || !strings.Contains(o.Fallback, "cmake") {
			t.Fatalf("ect outcome=%+v, want unavailable with source-build fallback", o)
		}
	}
}

// TestExtractWantedCompanionsDuplicatesAndZipEscape covers the parts of
// extraction the black-box tests cannot reach on this platform:
// companion libraries under a bin/ tree (catalogued for Windows only),
// duplicate installed basenames, and zip path escape.
func TestExtractWantedCompanionsDuplicatesAndZipEscape(t *testing.T) {
	t.Parallel()
	src := installSource{files: []string{"vipsthumbnail.exe"}, binDir: "bin"}
	data := makeArchive(t, []archiveEntry{
		{"vips/bin/vipsthumbnail.exe", "exe"},
		{"vips/bin/libvips.dll", "lib"},
		{"vips/bin/nested/libextra.dll", "extra"},
		{"vips/other/junk.txt", "junk"},
		{"vips/lib/libother.dll", "other"},
	})
	got, err := extractWanted(data, "vips.zip", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"vipsthumbnail.exe", "libvips.dll", "libextra.dll"} {
		if _, ok := got[want]; !ok {
			t.Fatalf("extracted %v missing companion %s", keysOf(got), want)
		}
	}
	for _, unwanted := range []string{"junk.txt", "libother.dll"} {
		if _, ok := got[unwanted]; ok {
			t.Fatalf("extracted %v includes unwanted %s", keysOf(got), unwanted)
		}
	}

	dup := makeArchive(t, []archiveEntry{
		{"vips/bin/vipsthumbnail.exe", "exe"},
		{"a/bin/libvips.dll", "one"},
		{"b/bin/libvips.dll", "two"},
	})
	if _, err := extractWanted(dup, "vips.zip", src); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("duplicate basenames err=%v, want duplicate rejection", err)
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("../evil.txt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("evil")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := extractWanted(buf.Bytes(), "evil.zip", src); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("zip escape err=%v, want escape rejection", err)
	}
}

func keysOf(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

// seedRecords writes installed.json with the given records into dir.
func seedRecords(t *testing.T, dir string, records map[string]installedRecord) []byte {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(filepath.Join(dir, "installed.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return raw
}

// seedToolBinary writes a tool file of the given body into dir and stamps it
// with a fixed old mtime so rewrites are observable.
func seedToolBinary(t *testing.T, dir, name, body string) (string, time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, exeName(name))
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	mtime := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return p, st.ModTime()
}

func TestUpdateCurrentToolNotRewritten(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	seed := map[string]installedRecord{
		"oxipng": {Version: "v9.9.9", Asset: oxipngAssetName(), InstalledAt: "2026-01-01T00:00:00Z"},
	}
	seedRecords(t, dir, seed)
	binPath, mtime := seedToolBinary(t, dir, "oxipng", "recorded body\n")

	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "oxipng")
	if code != 0 {
		t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
	}
	if !rep.OK {
		t.Fatalf("report ok=false, want true: %+v", rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "current" || o.Version != "v9.9.9" {
		t.Fatalf("outcome=%+v, want current v9.9.9", o)
	}
	data, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "recorded body\n" {
		t.Fatalf("binary rewritten: %q", data)
	}
	if st, err := os.Stat(binPath); err != nil || !st.ModTime().Equal(mtime) {
		t.Fatalf("binary mtime changed: %v (want %v)", st, mtime)
	}
	for _, p := range srv.paths {
		if strings.Contains(p, "/dl/") {
			t.Fatalf("current tool downloaded archive %q, want no download", p)
		}
	}
}

func TestUpdateUnknownToolExit1(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tools")
	rep, _, code := runInstallCLI(t, dir, "", "", "update", "nosuchtool")
	if code != 1 {
		t.Fatalf("exit=%d, want 1 for unknown tool\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "nosuchtool")
	if o.Status != "error" || !strings.Contains(o.Error, "unknown tool") {
		t.Fatalf("outcome=%+v, want unknown-tool error", o)
	}
	if rep.OK {
		t.Fatalf("report ok=true, want false: %+v", rep)
	}

	if oxipngAssetName() == "" {
		return
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	dir2 := filepath.Join(t.TempDir(), "tools")
	rep, _, code = runInstallCLI(t, dir2, ts.URL, "", "update", "bogus", "oxipng")
	if code != 1 {
		t.Fatalf("mixed exit=%d, want 1\nreport=%+v", code, rep)
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "error" {
		t.Fatalf("oxipng outcome=%+v, want error (not updated)", o)
	}
	assertAbsent(t, filepath.Join(dir2, exeName("oxipng")))
}

func TestUpdateOutdatedReplacesBinaryAndRecord(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{
		Tag:  "v9.9.9",
		Code: makeArchive(t, []archiveEntry{{"oxipng-9.9.9/" + exeName("oxipng"), "new body\n"}}),
	}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Version: "v9.9.8", Asset: oxipngAssetFor("9.9.8"), InstalledAt: "2026-01-01T00:00:00Z"},
	})
	binPath, _ := seedToolBinary(t, dir, "oxipng", "old body\n")

	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "oxipng")
	if code != 0 {
		t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "updated" || o.Version != "v9.9.9" || o.Asset != oxipngAssetName() || o.Path != binPath {
		t.Fatalf("outcome=%+v, want updated v9.9.9 asset %s path %s", o, oxipngAssetName(), binPath)
	}
	data, err := os.ReadFile(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "new body\n" {
		t.Fatalf("binary=%q, want the new release body", data)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]installedRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	rec := records["oxipng"]
	if rec.Version != "v9.9.9" || rec.Asset != oxipngAssetName() {
		t.Fatalf("record=%+v, want v9.9.9/%s with a fresh installed_at", rec, oxipngAssetName())
	}
	if _, err := time.Parse(time.RFC3339, rec.InstalledAt); err != nil || rec.InstalledAt == "2026-01-01T00:00:00Z" {
		t.Fatalf("installed_at=%q not a fresh RFC3339 time: %v", rec.InstalledAt, err)
	}
}

func TestUpdateDownloadErrorPreservesBinaryAndRecord(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	run := func(t *testing.T, srv *fakeReleaseServer) {
		t.Helper()
		ts := httptest.NewServer(srv.handler())
		defer ts.Close()
		dir := filepath.Join(t.TempDir(), "tools")
		rawBefore := seedRecords(t, dir, map[string]installedRecord{
			"oxipng": {Version: "v9.9.8", Asset: oxipngAssetFor("9.9.8"), InstalledAt: "2026-01-01T00:00:00Z"},
		})
		binPath, mtime := seedToolBinary(t, dir, "oxipng", "old body\n")

		rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "oxipng")
		if code != 2 {
			t.Fatalf("exit=%d, want 2\nreport=%+v", code, rep)
		}
		if rep.OK {
			t.Fatalf("report ok=true, want false: %+v", rep)
		}
		o := findOutcome(t, rep, "oxipng")
		if o.Status != "error" || !strings.Contains(o.Error, "500") {
			t.Fatalf("outcome=%+v, want error naming the 500 failure", o)
		}
		data, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "old body\n" {
			t.Fatalf("binary changed after failed update: %q", data)
		}
		if st, err := os.Stat(binPath); err != nil || !st.ModTime().Equal(mtime) {
			t.Fatalf("binary mtime changed after failed update")
		}
		rawAfter, err := os.ReadFile(filepath.Join(dir, "installed.json"))
		if err != nil {
			t.Fatal(err)
		}
		if string(rawAfter) != string(rawBefore) {
			t.Fatalf("installed.json changed after failed update:\nbefore=%s\nafter=%s", rawBefore, rawAfter)
		}
	}
	t.Run("archive download fails", func(t *testing.T) {
		run(t, &fakeReleaseServer{Tag: "v9.9.9", DLStatus: http.StatusInternalServerError, Code: oxipngArchive(t, false)})
	})
	t.Run("release lookup fails", func(t *testing.T) {
		run(t, &fakeReleaseServer{mode: "release500", Code: oxipngArchive(t, false)})
	})
}

func TestUpdateUnrecordedToolInstallsLatest(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "oxipng")
	if code != 0 {
		t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "installed" || o.Version != "v9.9.9" {
		t.Fatalf("outcome=%+v, want installed v9.9.9", o)
	}
	data, err := os.ReadFile(filepath.Join(dir, exeName("oxipng")))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != fakeOxipngBody {
		t.Fatalf("binary=%q, want %q", data, fakeOxipngBody)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]installedRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	if records["oxipng"].Version != "v9.9.9" {
		t.Fatalf("record=%+v, want version v9.9.9 recorded", records["oxipng"])
	}
}

func TestUpdateSystemManagedTool(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	sysbin := t.TempDir()
	sysExe := filepath.Join(sysbin, exeName("oxipng"))
	if err := os.WriteFile(sysExe, []byte("system oxipng\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rep, _, code := runCLIWithPath(t, dir, ts.URL, "", sysbin, "update", "oxipng")
	if code != 2 {
		t.Fatalf("exit=%d, want 2 (system-managed is not updateable by picrunch)\nreport=%+v", code, rep)
	}
	if rep.OK {
		t.Fatalf("report ok=true, want false: %+v", rep)
	}
	o := findOutcome(t, rep, "oxipng")
	wantFallback := "sudo apt install oxipng"
	switch runtime.GOOS {
	case "darwin":
		wantFallback = "brew upgrade oxipng"
	case "windows":
		wantFallback = "scoop upgrade oxipng"
	}
	if o.Status != "system-managed" || o.Path != sysExe || !strings.Contains(o.Fallback, wantFallback) {
		t.Fatalf("outcome=%+v, want system-managed path=%s fallback containing %q", o, sysExe, wantFallback)
	}
	data, err := os.ReadFile(sysExe)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "system oxipng\n" {
		t.Fatalf("system binary overwritten: %q", data)
	}
	if len(srv.paths) != 0 {
		t.Fatalf("system-managed tool made %d network requests %v, want none", len(srv.paths), srv.paths)
	}
	assertAbsent(t, filepath.Join(dir, exeName("oxipng")))
	assertAbsent(t, filepath.Join(dir, "installed.json"))

	// The libwebp tools' distro guidance names the webp package, not
	// the individual binary.
	if err := os.WriteFile(filepath.Join(sysbin, exeName("cwebp")), []byte("system cwebp\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep, _, code = runCLIWithPath(t, dir, ts.URL, "", sysbin, "update", "cwebp")
	if code != 2 {
		t.Fatalf("cwebp exit=%d, want 2\nreport=%+v", code, rep)
	}
	wantWebp := "sudo apt install webp"
	switch runtime.GOOS {
	case "darwin":
		wantWebp = "brew install webp"
	case "windows":
		wantWebp = "scoop install webp"
	}
	if o := findOutcome(t, rep, "cwebp"); o.Status != "system-managed" || !strings.Contains(o.Fallback, wantWebp) {
		t.Fatalf("cwebp outcome=%+v, want system-managed guidance containing %q", o, wantWebp)
	}
}

func TestUpdateRecordedToolOnlyOnPathIsSystemManaged(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	sysbin := t.TempDir()
	sysExe := filepath.Join(sysbin, exeName("oxipng"))
	if err := os.WriteFile(sysExe, []byte("system oxipng\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	srv := &fakeReleaseServer{
		Tag:  "v9.9.9",
		Code: makeArchive(t, []archiveEntry{{"oxipng-9.9.9/" + exeName("oxipng"), "new body\n"}}),
	}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	rawBefore := seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Version: "v9.9.8", Asset: oxipngAssetFor("9.9.8"), InstalledAt: "2026-01-01T00:00:00Z"},
	})
	// Recorded, but no binary in the tool directory: the tool now
	// resolves only from the system PATH.
	rep, _, code := runCLIWithPath(t, dir, ts.URL, "", sysbin, "update", "oxipng")
	if code != 2 {
		t.Fatalf("exit=%d, want 2\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "system-managed" || o.Path != sysExe || o.Fallback == "" {
		t.Fatalf("outcome=%+v, want system-managed path=%s with guidance", o, sysExe)
	}
	if len(srv.paths) != 0 {
		t.Fatalf("system-managed recorded tool made %d network requests, want none", len(srv.paths))
	}
	assertAbsent(t, filepath.Join(dir, exeName("oxipng")))
	data, err := os.ReadFile(sysExe)
	if err != nil || string(data) != "system oxipng\n" {
		t.Fatalf("system binary changed: %q %v", data, err)
	}
	rawAfter, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil || string(rawAfter) != string(rawBefore) {
		t.Fatalf("installed.json changed: %v\nbefore=%s\nafter=%s", err, rawBefore, rawAfter)
	}
}

func TestUpdateRecordedBinaryMissingRefetched(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Version: "v9.9.9", Asset: oxipngAssetName(), InstalledAt: "2026-01-01T00:00:00Z"},
	})
	// Recorded at the latest version but the binary is gone (and no
	// PATH copy): refetch rather than reporting current.
	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "oxipng")
	if code != 0 {
		t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "updated" || o.Version != "v9.9.9" {
		t.Fatalf("outcome=%+v, want updated v9.9.9 (refetched)", o)
	}
	data, err := os.ReadFile(filepath.Join(dir, exeName("oxipng")))
	if err != nil || string(data) != fakeOxipngBody {
		t.Fatalf("binary=%q err=%v, want refetched body", data, err)
	}
}

func TestUpdateRecordedBinaryNotRegularFile(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Version: "v9.9.9", Asset: oxipngAssetName(), InstalledAt: "2026-01-01T00:00:00Z"},
	})
	// A directory where the binary belongs is not the recorded binary:
	// not current — the latest release is fetched and lands in its place.
	binPath := filepath.Join(dir, exeName("oxipng"))
	if err := os.MkdirAll(binPath, 0o755); err != nil {
		t.Fatal(err)
	}
	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "oxipng")
	if code != 0 {
		t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "updated" {
		t.Fatalf("outcome=%+v, want updated (not current)", o)
	}
	data, err := os.ReadFile(binPath)
	if err != nil || string(data) != fakeOxipngBody {
		t.Fatalf("binary=%q err=%v, want refetched body as a regular file", data, err)
	}
}

func TestUpdateRecordedBinaryNonEmptyDirErrors(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Version: "v9.9.9", Asset: oxipngAssetName(), InstalledAt: "2026-01-01T00:00:00Z"},
	})
	binPath := filepath.Join(dir, exeName("oxipng"))
	if err := os.MkdirAll(binPath, 0o755); err != nil {
		t.Fatal(err)
	}
	keep := filepath.Join(binPath, "keep.txt")
	if err := os.WriteFile(keep, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "oxipng")
	if code != 2 || rep.OK {
		t.Fatalf("exit=%d ok=%v, want 2/false\nreport=%+v", code, rep.OK, rep)
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "error" || o.Error == "" {
		t.Fatalf("outcome=%+v, want error status", o)
	}
	if b, err := os.ReadFile(keep); err != nil || string(b) != "precious" {
		t.Fatalf("non-empty obstructing directory contents disturbed: %q err=%v", b, err)
	}
}

func TestUpdateNoArgumentsRecordedSet(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	// No records at all: a successful no-op.
	dir := filepath.Join(t.TempDir(), "tools")
	rep, _, code := runInstallCLI(t, dir, "", "", "update")
	if code != 0 || !rep.OK || len(rep.Tools) != 0 {
		t.Fatalf("empty update exit=%d report=%+v, want 0/ok/no tools", code, rep)
	}

	srv := &fakeReleaseServer{
		Tag:  "v9.9.9",
		Code: makeArchive(t, []archiveEntry{{"oxipng-9.9.9/" + exeName("oxipng"), "new body\n"}}),
		LibwebpCode: makeArchive(t, []archiveEntry{
			{"libwebp-1.6.0/bin/" + exeName("cwebp"), "new cwebp\n"},
		}),
	}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir = filepath.Join(t.TempDir(), "tools")
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Version: "v9.9.8", Asset: oxipngAssetFor("9.9.8"), InstalledAt: "2026-01-01T00:00:00Z"},
		"cwebp":  {Version: "1.6.0", Asset: "libwebp-1.6.0.tar.gz", InstalledAt: "2026-01-01T00:00:00Z"},
	})
	seedToolBinary(t, dir, "oxipng", "old body\n")
	cwebpPath, cwebpMtime := seedToolBinary(t, dir, "cwebp", "recorded cwebp\n")

	rep, _, code = runInstallCLI(t, dir, ts.URL, "", "update")
	if code != 0 {
		t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
	}
	if len(rep.Tools) != 2 || rep.Tools[0].Tool != "oxipng" || rep.Tools[1].Tool != "cwebp" {
		t.Fatalf("outcomes=%+v, want [oxipng cwebp] in catalogue order", rep.Tools)
	}
	if o := rep.Tools[0]; o.Status != "updated" || o.Version != "v9.9.9" {
		t.Fatalf("oxipng outcome=%+v, want updated v9.9.9", o)
	}
	if o := rep.Tools[1]; o.Status != "current" || o.Version != "1.6.0" {
		t.Fatalf("cwebp outcome=%+v, want current 1.6.0 (pinned libwebp)", o)
	}
	data, err := os.ReadFile(cwebpPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "recorded cwebp\n" {
		t.Fatalf("current cwebp rewritten: %q", data)
	}
	if st, err := os.Stat(cwebpPath); err != nil || !st.ModTime().Equal(cwebpMtime) {
		t.Fatalf("current cwebp mtime changed")
	}
	for _, p := range srv.paths {
		if strings.Contains(p, "libwebp-") {
			t.Fatalf("current pinned tool downloaded %q, want no download", p)
		}
	}
}

func TestUpdateNoArgumentsErrorsAreIndependent(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{
		Tag:      "v9.9.9",
		DLStatus: http.StatusInternalServerError,
		Code:     oxipngArchive(t, false),
	}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Version: "v9.9.8", Asset: oxipngAssetFor("9.9.8"), InstalledAt: "2026-01-01T00:00:00Z"},
		"cwebp":  {Version: "1.6.0", Asset: "libwebp-1.6.0.tar.gz", InstalledAt: "2026-01-01T00:00:00Z"},
	})
	binPath, _ := seedToolBinary(t, dir, "oxipng", "old body\n")
	seedToolBinary(t, dir, "cwebp", "recorded cwebp\n")

	rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update")
	if code != 2 {
		t.Fatalf("exit=%d, want 2 (oxipng error, cwebp current)\nreport=%+v", code, rep)
	}
	if len(rep.Tools) != 2 {
		t.Fatalf("outcomes=%+v, want oxipng error + cwebp current", rep.Tools)
	}
	if o := rep.Tools[0]; o.Tool != "oxipng" || o.Status != "error" || !strings.Contains(o.Error, "500") {
		t.Fatalf("oxipng outcome=%+v, want error naming the 500", o)
	}
	if o := rep.Tools[1]; o.Tool != "cwebp" || o.Status != "current" {
		t.Fatalf("cwebp outcome=%+v, want current despite oxipng error", o)
	}
	data, err := os.ReadFile(binPath)
	if err != nil || string(data) != "old body\n" {
		t.Fatalf("binary=%q err=%v, want preserved after failed download", data, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "installed.json"))
	if err != nil {
		t.Fatal(err)
	}
	var records map[string]installedRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	if records["oxipng"].Version != "v9.9.8" {
		t.Fatalf("oxipng record=%+v, want unchanged v9.9.8", records["oxipng"])
	}
}

func pngquantSourcePlatform() bool {
	switch runtime.GOOS + "/" + runtime.GOARCH {
	case "linux/amd64", "windows/amd64", "darwin/amd64", "darwin/arm64":
		return true
	}
	return false
}

func TestUpdateUnversionedPngquantComparesBytes(t *testing.T) {
	t.Parallel()
	if !pngquantSourcePlatform() {
		t.Skipf("no pngquant prebuilt for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	const body = "pngquant body\n"
	srv := &fakeReleaseServer{
		PngquantCode: makeArchive(t, []archiveEntry{{exeName("pngquant"), body}}),
	}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()
	seed := func(t *testing.T, dir, binBody string) (string, time.Time) {
		t.Helper()
		seedRecords(t, dir, map[string]installedRecord{
			"pngquant": {Version: "", Asset: "pngquant.tar.bz2", InstalledAt: "2026-01-01T00:00:00Z"},
		})
		return seedToolBinary(t, dir, "pngquant", binBody)
	}

	t.Run("identical bytes are current and not rewritten", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "tools")
		binPath, mtime := seed(t, dir, body)
		rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "pngquant")
		if code != 0 {
			t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
		}
		if o := findOutcome(t, rep, "pngquant"); o.Status != "current" {
			t.Fatalf("outcome=%+v, want current for byte-identical unversioned download", o)
		}
		if st, err := os.Stat(binPath); err != nil || !st.ModTime().Equal(mtime) {
			t.Fatalf("identical pngquant binary was rewritten")
		}
	})
	t.Run("differing bytes are updated", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "tools")
		binPath, _ := seed(t, dir, "stale pngquant\n")
		rep, _, code := runInstallCLI(t, dir, ts.URL, "", "update", "pngquant")
		if code != 0 {
			t.Fatalf("exit=%d, want 0\nreport=%+v", code, rep)
		}
		if o := findOutcome(t, rep, "pngquant"); o.Status != "updated" {
			t.Fatalf("outcome=%+v, want updated", o)
		}
		data, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != body {
			t.Fatalf("binary=%q, want downloaded %q", data, body)
		}
	})
}

// TestInstallRecordsFilesAndUninstallRemovesThem: install records the exact
// basenames written, and named uninstall deletes only those files from the
// tool directory, dropping the record.
func TestInstallRecordsFilesAndUninstallRemovesThem(t *testing.T) {
	t.Parallel()
	if oxipngAssetName() == "" {
		t.Skipf("no frozen oxipng asset for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	srv := &fakeReleaseServer{Code: oxipngArchive(t, false)}
	ts := httptest.NewServer(srv.handler())
	defer ts.Close()

	dir := filepath.Join(t.TempDir(), "tools")
	if rep, stderr, code := runInstallCLI(t, dir, ts.URL, "", "install", "oxipng"); code != 0 {
		t.Fatalf("install exit=%d stderr=%q report=%+v", code, stderr, rep)
	}
	wantFiles := []string{exeName("oxipng")}
	if got := readInstallRecords(t, dir)["oxipng"].Files; !slices.Equal(got, wantFiles) {
		t.Fatalf("record files=%v, want %v", got, wantFiles)
	}
	binPath := filepath.Join(dir, wantFiles[0])
	keep := filepath.Join(dir, "unrelated.txt")
	if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, stderr, code := runInstallCLI(t, dir, "", "", "uninstall", "oxipng")
	if code != 0 {
		t.Fatalf("uninstall exit=%d stderr=%q report=%+v", code, stderr, rep)
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "uninstalled" || o.Version != "v9.9.9" {
		t.Fatalf("outcome=%+v, want uninstalled v9.9.9", o)
	}
	if _, err := os.Stat(binPath); !os.IsNotExist(err) {
		t.Fatalf("installed binary still exists (err=%v)", err)
	}
	if data, err := os.ReadFile(keep); err != nil || string(data) != "keep\n" {
		t.Fatalf("unrelated tool-dir file=%q err=%v, want untouched", data, err)
	}
	if _, ok := readInstallRecords(t, dir)["oxipng"]; ok {
		t.Fatalf("oxipng record still present after uninstall")
	}
}

func TestUninstallBareIsUsageErrorAndDeletesNothing(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tools")
	bin := filepath.Join(dir, exeName("oxipng"))
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Asset: "oxipng.tar.gz", InstalledAt: "2026-01-01T00:00:00Z", Files: []string{exeName("oxipng")}},
	})
	if err := os.WriteFile(bin, []byte("fake oxipng\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := runCLI(t, dir, "", "", "", "uninstall")
	if code != 1 {
		t.Fatalf("bare uninstall exit=%d, want 1\nstdout=%q stderr=%q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "usage: picrunch uninstall") {
		t.Fatalf("stderr=%q, want uninstall usage", stderr)
	}
	if stdout != "" {
		t.Fatalf("bare uninstall stdout=%q, want no report", stdout)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("bare uninstall removed a tool file: %v", err)
	}
	if _, ok := readInstallRecords(t, dir)["oxipng"]; !ok {
		t.Fatalf("bare uninstall removed the oxipng record")
	}

	stdout, stderr, code = runCLI(t, dir, "", "", "", "uninstall", "-all", "oxipng")
	if code != 1 || !strings.Contains(stderr, "usage: picrunch uninstall") {
		t.Fatalf("-all with a name exit=%d stderr=%q, want usage error", code, stderr)
	}
	if stdout != "" {
		t.Fatalf("-all with a name stdout=%q, want no report", stdout)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("-all with a name removed a tool file: %v", err)
	}
	if _, ok := readInstallRecords(t, dir)["oxipng"]; !ok {
		t.Fatalf("-all with a name removed the oxipng record")
	}
}

func TestUninstallUnknownToolRejectsWholeRequest(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tools")
	bin := filepath.Join(dir, exeName("oxipng"))
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Asset: "oxipng.tar.gz", InstalledAt: "2026-01-01T00:00:00Z", Files: []string{exeName("oxipng")}},
	})
	if err := os.WriteFile(bin, []byte("fake oxipng\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	rep, stderr, code := runInstallCLI(t, dir, "", "", "uninstall", "bogus", "oxipng")
	if code != 1 {
		t.Fatalf("exit=%d, want 1\nreport=%+v stderr=%q", code, rep, stderr)
	}
	if rep.OK {
		t.Fatalf("report ok=true after rejected request")
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "error" || !strings.Contains(o.Error, "not removed") {
		t.Fatalf("known tool outcome=%+v, want blocked error", o)
	}
	if o := findOutcome(t, rep, "bogus"); o.Status != "error" || !strings.Contains(o.Error, "unknown tool") {
		t.Fatalf("unknown tool outcome=%+v, want unknown-tool error", o)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("rejected request removed the oxipng binary: %v", err)
	}
	if _, ok := readInstallRecords(t, dir)["oxipng"]; !ok {
		t.Fatalf("rejected request removed the oxipng record")
	}
}

func TestUninstallAllRemovesEveryRecordedTool(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tools")
	keep := filepath.Join(dir, "unrelated.txt")
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng":   {Version: "v1.0.0", Asset: "oxipng.tar.gz", InstalledAt: "2026-01-01T00:00:00Z", Files: []string{"oxipng-tool"}},
		"pngquant": {Asset: "pngquant.tar.bz2", InstalledAt: "2026-01-01T00:00:00Z", Files: []string{"pngquant-tool"}},
		"legacytool": {Asset: "legacy.tar.gz", InstalledAt: "2026-01-01T00:00:00Z",
			Files: []string{"legacytool.bin"}},
	})
	removed := []string{"oxipng-tool", "pngquant-tool", "legacytool.bin"}
	for _, name := range removed {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("tool\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	rep, stderr, code := runInstallCLI(t, dir, "", "", "uninstall", "-all")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q report=%+v", code, stderr, rep)
	}
	if len(rep.Tools) != 3 {
		t.Fatalf("outcomes=%+v, want 3 recorded tools", rep.Tools)
	}
	for _, name := range []string{"pngquant", "oxipng", "legacytool"} {
		if o := findOutcome(t, rep, name); o.Status != "uninstalled" {
			t.Fatalf("%s outcome=%+v, want uninstalled", name, o)
		}
	}
	for _, name := range removed {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still exists (err=%v)", name, err)
		}
	}
	if data, err := os.ReadFile(keep); err != nil || string(data) != "keep\n" {
		t.Fatalf("unrelated file=%q err=%v, want untouched", data, err)
	}
	if records := readInstallRecords(t, dir); len(records) != 0 {
		t.Fatalf("records=%+v, want empty after -all", records)
	}
}

func TestUninstallSystemManagedToolUntouched(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "tools")
	pathDir := filepath.Join(t.TempDir(), "path")
	if err := os.MkdirAll(pathDir, 0o755); err != nil {
		t.Fatal(err)
	}
	systemBin := filepath.Join(pathDir, exeName("gifsicle"))
	if err := os.WriteFile(systemBin, []byte("system gifsicle\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	rep, stderr, code := runCLIWithPath(t, dir, "", "", pathDir, "uninstall", "gifsicle")
	if code != 2 {
		t.Fatalf("exit=%d, want 2 (system-managed)\nreport=%+v stderr=%q", code, rep, stderr)
	}
	if rep.OK {
		t.Fatalf("report ok=true with a system-managed tool")
	}
	o := findOutcome(t, rep, "gifsicle")
	if o.Status != "system-managed" || o.Path != systemBin {
		t.Fatalf("outcome=%+v, want system-managed at %q", o, systemBin)
	}
	if _, err := os.Stat(systemBin); err != nil {
		t.Fatalf("system-managed binary was removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "installed.json")); !os.IsNotExist(err) {
		t.Fatalf("uninstall of a system-managed tool wrote records (err=%v)", err)
	}
}

// TestUninstallRejectsEscapingRecordedFile: a hand-edited record can never
// delete outside the tool directory; the failure reaches the report and the
// record stays so a corrected run can retry.
func TestUninstallRejectsEscapingRecordedFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dir := filepath.Join(root, "tools")
	victim := filepath.Join(root, "victim.txt")
	if err := os.WriteFile(victim, []byte("do not delete\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedRecords(t, dir, map[string]installedRecord{
		"oxipng": {Asset: "x", InstalledAt: "2026-01-01T00:00:00Z", Files: []string{"../victim.txt"}},
	})

	rep, stderr, code := runInstallCLI(t, dir, "", "", "uninstall", "oxipng")
	if code != 2 {
		t.Fatalf("exit=%d, want 2\nreport=%+v stderr=%q", code, rep, stderr)
	}
	if rep.OK {
		t.Fatalf("report ok=true after escaping filename")
	}
	if o := findOutcome(t, rep, "oxipng"); o.Status != "error" || !strings.Contains(o.Error, "plain filename") {
		t.Fatalf("outcome=%+v, want escaping-filename error", o)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("file outside the tool directory was deleted: %v", err)
	}
	if _, ok := readInstallRecords(t, dir)["oxipng"]; !ok {
		t.Fatalf("record removed despite failed uninstall")
	}
}

// TestLiveInstallOxipng is the one live smoke test: on linux/arm64, with
// PICRUNCH_LIVE_INSTALL=1, install oxipng from the real upstream release.
func TestLiveInstallOxipng(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" || runtime.GOARCH != "arm64" {
		t.Skipf("live install smoke test is linux/arm64 only, not %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	if os.Getenv("PICRUNCH_LIVE_INSTALL") != "1" {
		t.Skip("set PICRUNCH_LIVE_INSTALL=1 to run the live oxipng download smoke test")
	}
	dir := filepath.Join(t.TempDir(), "tools")
	rep, stderr, code := runInstallCLI(t, dir, "", "", "install", "oxipng")
	if code != 0 {
		t.Fatalf("exit=%d stderr=%q report=%+v", code, stderr, rep)
	}
	o := findOutcome(t, rep, "oxipng")
	if o.Status != "installed" {
		t.Fatalf("outcome=%+v, want installed", o)
	}
	if !strings.Contains(o.Asset, "-aarch64-unknown-linux-gnu.tar.gz") {
		t.Fatalf("asset=%q, want the linux/arm64 glibc tarball", o.Asset)
	}
	binPath := filepath.Join(dir, "oxipng")
	out, err := exec.Command(binPath, "--version").CombinedOutput()
	if err != nil {
		t.Fatalf("installed oxipng --version: %v (%s)", err, out)
	}
	if !strings.Contains(string(out), "oxipng") {
		t.Fatalf("installed oxipng --version=%q, want it to name oxipng", out)
	}
}

func makeTarBytes(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Mode: 0o755, Typeflag: tf, Linkname: e.linkname}
		if tf == tar.TypeReg {
			hdr.Size = int64(len(e.body))
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if tf == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type tarTestEntry struct {
	name     string
	body     string
	typeflag byte
	linkname string
}

func makeArArchive(t *testing.T, members []archiveEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.WriteString("!<arch>\n")
	for _, m := range members {
		fmt.Fprintf(&buf, "%-16s%-12d%-6d%-6d%-8o%-10d`\n", m.name, 0, 0, 0, 0o100644, len(m.body))
		buf.WriteString(m.body)
		if len(m.body)%2 == 1 {
			buf.WriteByte('\n')
		}
	}
	return buf.Bytes()
}

func makeDebArchive(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	var xzBuf bytes.Buffer
	xw, err := xz.NewWriter(&xzBuf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := xw.Write(makeTarBytes(t, entries)); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	return makeArArchive(t, []archiveEntry{
		{"debian-binary", "2.0\n"},
		{"pad", "odd"}, // 3 bytes exercises even-offset padding before data.tar.xz
		{"data.tar.xz", xzBuf.String()},
	})
}

func makeLzipMember(t *testing.T, raw []byte) []byte {
	t.Helper()
	const dictSize = 1 << 16 // 64 KiB -> lzip ds code 16
	var lzmaBuf bytes.Buffer
	lw, err := (lzma.WriterConfig{
		Properties: &lzma.Properties{LC: 3, LP: 0, PB: 2},
		DictCap:    dictSize,
		EOSMarker:  true,
	}).NewWriter(&lzmaBuf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := lw.Close(); err != nil {
		t.Fatal(err)
	}
	payload := lzmaBuf.Bytes()[lzma.HeaderLen:]
	var out bytes.Buffer
	out.WriteString("LZIP")
	out.WriteByte(1)  // version
	out.WriteByte(16) // 2^16 = 64 KiB dict
	out.Write(payload)
	var trailer [20]byte
	binary.LittleEndian.PutUint32(trailer[0:4], crc32.ChecksumIEEE(raw))
	binary.LittleEndian.PutUint64(trailer[4:12], uint64(len(raw)))
	binary.LittleEndian.PutUint64(trailer[12:20], uint64(6+len(payload)+20))
	out.Write(trailer[:])
	return out.Bytes()
}

func makeLzipTarArchive(t *testing.T, entries []tarTestEntry) []byte {
	t.Helper()
	return makeLzipMember(t, makeTarBytes(t, entries))
}

func TestExtractWantedDebAndTarLzSafety(t *testing.T) {
	t.Parallel()
	debSrc := installSource{files: []string{"dssim"}}
	deb := makeDebArchive(t, []tarTestEntry{
		{name: "usr/bin/dssim", body: "fake dssim\n"},
		{name: "usr/share/doc/dssim/README", body: "doc"},
	})
	got, err := extractWanted(deb, "dssim_3.4.0-1_amd64.deb", debSrc)
	if err != nil {
		t.Fatalf("extract .deb: %v", err)
	}
	if string(got["dssim"]) != "fake dssim\n" {
		t.Fatalf("dssim=%q, want fake dssim", got["dssim"])
	}

	// .deb without data.tar.xz
	noData := makeArArchive(t, []archiveEntry{{"debian-binary", "2.0\n"}})
	if _, err := extractWanted(noData, "bad.deb", debSrc); err == nil || !strings.Contains(err.Error(), "data.tar.xz") {
		t.Fatalf("missing data.tar.xz err=%v, want data.tar.xz error", err)
	}
	// .deb path escape, symlink, duplicate
	if _, err := extractWanted(makeDebArchive(t, []tarTestEntry{
		{name: "usr/bin/dssim", body: "ok"},
		{name: "../evil", body: "evil"},
	}), "esc.deb", debSrc); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("deb escape err=%v, want escape rejection", err)
	}
	if _, err := extractWanted(makeDebArchive(t, []tarTestEntry{
		{name: "usr/bin/dssim", typeflag: tar.TypeSymlink, linkname: "/bin/sh"},
	}), "sym.deb", debSrc); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("deb symlink err=%v, want link rejection", err)
	}
	if _, err := extractWanted(makeDebArchive(t, []tarTestEntry{
		{name: "usr/bin/dssim", body: "one"},
		{name: "opt/dssim", body: "two"},
	}), "dup.deb", debSrc); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("deb duplicate err=%v, want duplicate rejection", err)
	}

	// .tar.lz single and multi-member
	jxlSrc := installSource{files: []string{"cjxl"}}
	tarBytes := makeTarBytes(t, []tarTestEntry{
		{name: "tools/cjxl", body: "fake cjxl\n"},
		{name: "tools/ssimulacra2", body: "fake ssimulacra2\n"},
	})
	singleLz := makeLzipMember(t, tarBytes)
	got, err = extractWanted(singleLz, "jxl.tar.lz", jxlSrc)
	if err != nil {
		t.Fatalf("extract single-member .tar.lz: %v", err)
	}
	if string(got["cjxl"]) != "fake cjxl\n" {
		t.Fatalf("cjxl=%q, want fake cjxl", got["cjxl"])
	}
	mid := len(tarBytes) / 2
	multiLz := append(makeLzipMember(t, tarBytes[:mid]), makeLzipMember(t, tarBytes[mid:])...)
	got, err = extractWanted(multiLz, "jxl.tar.lz", installSource{files: []string{"ssimulacra2"}})
	if err != nil {
		t.Fatalf("extract multi-member .tar.lz: %v", err)
	}
	if string(got["ssimulacra2"]) != "fake ssimulacra2\n" {
		t.Fatalf("ssimulacra2=%q, want fake ssimulacra2", got["ssimulacra2"])
	}

	// .tar.lz corrupted CRC32
	badCRC := append([]byte(nil), singleLz...)
	badCRC[len(badCRC)-20] ^= 0xff
	if _, err := extractWanted(badCRC, "bad.tar.lz", jxlSrc); err == nil || !strings.Contains(err.Error(), "crc32") {
		t.Fatalf("bad crc err=%v, want crc32 mismatch", err)
	}
	// .tar.gz corrupted trailer checksum (must be caught by shared drain).
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	if _, err := gw.Write(tarBytes); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	badGz := gzBuf.Bytes()
	badGz[len(badGz)-8] ^= 0xff
	if _, err := extractWanted(badGz, "bad.tar.gz", jxlSrc); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("bad gzip trailer err=%v, want checksum error", err)
	}
	// .tar.lz path escape, symlink, duplicate
	if _, err := extractWanted(makeLzipTarArchive(t, []tarTestEntry{
		{name: "tools/cjxl", body: "ok"},
		{name: "../evil", body: "evil"},
	}), "esc.tar.lz", jxlSrc); err == nil || !strings.Contains(err.Error(), "escapes") {
		t.Fatalf("tar.lz escape err=%v, want escape rejection", err)
	}
	if _, err := extractWanted(makeLzipTarArchive(t, []tarTestEntry{
		{name: "tools/cjxl", typeflag: tar.TypeSymlink, linkname: "/bin/sh"},
	}), "sym.tar.lz", jxlSrc); err == nil || !strings.Contains(err.Error(), "link") {
		t.Fatalf("tar.lz symlink err=%v, want link rejection", err)
	}
	if _, err := extractWanted(makeLzipTarArchive(t, []tarTestEntry{
		{name: "tools/cjxl", body: "one"},
		{name: "bin/cjxl", body: "two"},
	}), "dup.tar.lz", jxlSrc); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("tar.lz duplicate err=%v, want duplicate rejection", err)
	}
}

func TestToolManagerNativeArchiveCatalogueCrossPlatform(t *testing.T) {
	t.Parallel()
	dssimDeb := makeDebArchive(t, []tarTestEntry{{name: "usr/bin/dssim", body: "native dssim\n"}})
	jxlLz := makeLzipTarArchive(t, []tarTestEntry{
		{name: "tools/cjxl", body: "native cjxl\n"},
		{name: "tools/ssimulacra2", body: "native ssimulacra2\n"},
	})
	dssimTag := "v3.4.0"
	jxlTag := "v0.13.0"
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/kornelski/dssim/releases/latest":
			v := strings.TrimPrefix(dssimTag, "v")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": dssimTag,
				"assets": []map[string]any{{
					"name":                 "dssim_" + v + "-1_amd64.deb",
					"browser_download_url": "http://" + r.Host + "/dl/dssim.deb",
				}},
			})
		case "/dl/dssim.deb":
			_, _ = w.Write(dssimDeb)
		case "/repos/libjxl/libjxl/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": jxlTag,
				"assets": []map[string]any{
					{"name": "jxl-linux-x86_64-static.tar.lz", "browser_download_url": "http://" + r.Host + "/dl/jxl.tar.lz"},
					{"name": "jxl-linux-aarch64-static.tar.lz", "browser_download_url": "http://" + r.Host + "/dl/jxl.tar.lz"},
				},
			})
		case "/dl/jxl.tar.lz":
			_, _ = w.Write(jxlLz)
		default:
			http.NotFound(w, r)
		}
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	cells := []struct {
		goos, goarch string
		tool         string
		wantAsset    string
		wantVer      string
		wantBody     string
	}{
		{"linux", "amd64", "dssim", "dssim_3.4.0-1_amd64.deb", "v3.4.0", "native dssim\n"},
		{"linux", "amd64", "cjxl", "jxl-linux-x86_64-static.tar.lz", "v0.13.0", "native cjxl\n"},
		{"linux", "arm64", "cjxl", "jxl-linux-aarch64-static.tar.lz", "v0.13.0", "native cjxl\n"},
		{"linux", "amd64", "ssimulacra2", "jxl-linux-x86_64-static.tar.lz", "v0.13.0", "native ssimulacra2\n"},
		{"linux", "arm64", "ssimulacra2", "jxl-linux-aarch64-static.tar.lz", "v0.13.0", "native ssimulacra2\n"},
	}
	for _, c := range cells {
		dir := t.TempDir()
		mgr := newToolManager(toolManagerOptions{
			dir: dir, goos: c.goos, goarch: c.goarch, apiBase: ts.URL, lookup: missingLookup,
		}, nil)
		o := mgr.Install(c.tool)
		if o.Status != "installed" || o.Asset != c.wantAsset || o.Version != c.wantVer {
			t.Fatalf("%s/%s %s install=%+v, want installed %s %s", c.goos, c.goarch, c.tool, o, c.wantVer, c.wantAsset)
		}
		if body, err := os.ReadFile(filepath.Join(dir, c.tool)); err != nil || string(body) != c.wantBody {
			t.Fatalf("%s/%s %s body=%q err=%v", c.goos, c.goarch, c.tool, body, err)
		}
		if o := mgr.Update(c.tool); o.Status != "current" {
			t.Fatalf("%s/%s %s update=%+v, want current", c.goos, c.goarch, c.tool, o)
		}
		if o := mgr.Uninstall(c.tool); o.Status != "uninstalled" {
			t.Fatalf("%s/%s %s uninstall=%+v, want uninstalled", c.goos, c.goarch, c.tool, o)
		}
		assertAbsent(t, filepath.Join(dir, c.tool))
	}

	// Update replaces outdated .deb / .tar.lz installs.
	dir := t.TempDir()
	mgr := newToolManager(toolManagerOptions{dir: dir, goos: "linux", goarch: "amd64", apiBase: ts.URL, lookup: missingLookup}, nil)
	if o := mgr.Install("dssim"); o.Status != "installed" {
		t.Fatalf("install dssim=%+v", o)
	}
	dssimTag = "v3.4.1"
	dssimDeb = makeDebArchive(t, []tarTestEntry{{name: "usr/bin/dssim", body: "updated dssim\n"}})
	mgr2 := newToolManager(toolManagerOptions{dir: dir, goos: "linux", goarch: "amd64", apiBase: ts.URL, lookup: missingLookup}, mgr.records)
	if o := mgr2.Update("dssim"); o.Status != "updated" || o.Version != "v3.4.1" || o.Asset != "dssim_3.4.1-1_amd64.deb" {
		t.Fatalf("update dssim=%+v, want updated v3.4.1", o)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "dssim")); err != nil || string(body) != "updated dssim\n" {
		t.Fatalf("updated dssim body=%q err=%v", body, err)
	}

	// windows/amd64 cjxl and ssimulacra2 stay on Scoop/winget fallbacks (no deflate64 wired).
	winMgr := newToolManager(toolManagerOptions{dir: t.TempDir(), goos: "windows", goarch: "amd64", apiBase: ts.URL, lookup: missingLookup}, nil)
	for _, tool := range []string{"cjxl", "ssimulacra2"} {
		if o := winMgr.Install(tool); o.Status != "unavailable" || !strings.Contains(o.Fallback, "scoop install libjxl") {
			t.Fatalf("windows/amd64 %s=%+v, want unavailable with scoop fallback", tool, o)
		}
	}

	// magick and ffmpeg remain undownloadable on all five platforms.
	for _, plat := range [][2]string{
		{"linux", "amd64"}, {"linux", "arm64"}, {"windows", "amd64"}, {"darwin", "amd64"}, {"darwin", "arm64"},
	} {
		m := newToolManager(toolManagerOptions{dir: t.TempDir(), goos: plat[0], goarch: plat[1], apiBase: ts.URL, lookup: missingLookup}, nil)
		if o := m.Install("magick"); o.Status != "unavailable" {
			t.Fatalf("%s/%s magick=%+v, want unavailable", plat[0], plat[1], o)
		}
		o := m.Install("ffmpeg")
		if o.Status != "unavailable" {
			t.Fatalf("%s/%s ffmpeg=%+v, want unavailable", plat[0], plat[1], o)
		}
		wantHints := map[string][]string{
			"linux":   {"sudo apt install ffmpeg"},
			"darwin":  {"brew install ffmpeg"},
			"windows": {"scoop install ffmpeg", "winget install Gyan.FFmpeg"},
		}[plat[0]]
		for _, want := range wantHints {
			if !strings.Contains(o.Fallback, want) {
				t.Fatalf("%s/%s ffmpeg fallback=%q, want substring %q", plat[0], plat[1], o.Fallback, want)
			}
		}
	}
}

// TestToolManagerWave2WasmFallbackCrossPlatform covers install, update
// (current and updated) and uninstall for the four Wave 2 WASM tools
// (avifdec, dssim, gifsicle, icotool), verifying native-over-WASM
// preference where a downloadable native prebuilt exists (ADR 0002, #25).
func TestToolManagerWave2WasmFallbackCrossPlatform(t *testing.T) {
	t.Parallel()
	dssimDeb := makeDebArchive(t, []tarTestEntry{{name: "usr/bin/dssim", body: "native dssim\n"}})
	makeZip := func(entries []archiveEntry) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		for _, e := range entries {
			w, err := zw.Create(e.name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	avifZips := map[string][]byte{
		"linux-artifacts.zip":   makeZip([]archiveEntry{{"avifdec", "native avifdec\n"}}),
		"macOS-artifacts.zip":   makeZip([]archiveEntry{{"avifdec", "native avifdec\n"}}),
		"windows-artifacts.zip": makeZip([]archiveEntry{{"avifdec.exe", "native avifdec\n"}}),
	}
	dssimZip := makeZip([]archiveEntry{{"mac/dssim", "native dssim\n"}, {"win/dssim.exe", "native dssim\n"}})
	wasmTag := "v2.0.0"
	wasmBody := fakeWasmBody
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/charlesroper/picrunch/releases/latest":
			var assets []map[string]any
			for _, tool := range []string{"avifdec", "dssim", "gifsicle", "icotool"} {
				assets = append(assets, map[string]any{
					"name":                 tool + ".wasm",
					"browser_download_url": "http://" + r.Host + "/dl/" + tool + ".wasm",
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": wasmTag, "assets": assets})
		case "/repos/AOMediaCodec/libavif/releases/latest":
			var assets []map[string]any
			for name := range avifZips {
				assets = append(assets, map[string]any{
					"name":                 name,
					"browser_download_url": "http://" + r.Host + "/dl/" + name,
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"tag_name": "v1.4.2", "assets": assets})
		case "/repos/kornelski/dssim/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "v3.4.0",
				"assets": []map[string]any{
					{"name": "dssim_3.4.0-1_amd64.deb", "browser_download_url": "http://" + r.Host + "/dl/dssim.deb"},
					{"name": "dssim-3.4.0.zip", "browser_download_url": "http://" + r.Host + "/dl/dssim.zip"},
				},
			})
		case "/dl/dssim.deb":
			_, _ = w.Write(dssimDeb)
		case "/dl/dssim.zip":
			_, _ = w.Write(dssimZip)
		default:
			if name := strings.TrimPrefix(r.URL.Path, "/dl/"); strings.HasSuffix(name, ".wasm") {
				_, _ = w.Write([]byte(wasmBody))
				return
			} else if body, ok := avifZips[name]; ok {
				_, _ = w.Write(body)
				return
			}
			http.NotFound(w, r)
		}
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	cells := []struct {
		goos, goarch string
		tool         string
		wantAsset    string
		wantFile     string
		wantVer      string
		wantBody     string
	}{
		// avifdec: native on linux/amd64, darwin/arm64, windows/amd64; WASM on linux/arm64, darwin/amd64.
		{"linux", "amd64", "avifdec", "linux-artifacts.zip", "avifdec", "v1.4.2", "native avifdec\n"},
		{"darwin", "arm64", "avifdec", "macOS-artifacts.zip", "avifdec", "v1.4.2", "native avifdec\n"},
		{"windows", "amd64", "avifdec", "windows-artifacts.zip", "avifdec.exe", "v1.4.2", "native avifdec\n"},
		{"linux", "arm64", "avifdec", "avifdec.wasm", "avifdec.wasm", "v2.0.0", fakeWasmBody},
		{"darwin", "amd64", "avifdec", "avifdec.wasm", "avifdec.wasm", "v2.0.0", fakeWasmBody},
		// dssim: native on linux/amd64 (.deb), darwin/*, windows/amd64; WASM on linux/arm64.
		{"linux", "amd64", "dssim", "dssim_3.4.0-1_amd64.deb", "dssim", "v3.4.0", "native dssim\n"},
		{"darwin", "amd64", "dssim", "dssim-3.4.0.zip", "dssim", "v3.4.0", "native dssim\n"},
		{"darwin", "arm64", "dssim", "dssim-3.4.0.zip", "dssim", "v3.4.0", "native dssim\n"},
		{"windows", "amd64", "dssim", "dssim-3.4.0.zip", "dssim.exe", "v3.4.0", "native dssim\n"},
		{"linux", "arm64", "dssim", "dssim.wasm", "dssim.wasm", "v2.0.0", fakeWasmBody},
		// gifsicle: WASM on all five platforms.
		{"linux", "amd64", "gifsicle", "gifsicle.wasm", "gifsicle.wasm", "v2.0.0", fakeWasmBody},
		{"linux", "arm64", "gifsicle", "gifsicle.wasm", "gifsicle.wasm", "v2.0.0", fakeWasmBody},
		{"darwin", "amd64", "gifsicle", "gifsicle.wasm", "gifsicle.wasm", "v2.0.0", fakeWasmBody},
		{"darwin", "arm64", "gifsicle", "gifsicle.wasm", "gifsicle.wasm", "v2.0.0", fakeWasmBody},
		{"windows", "amd64", "gifsicle", "gifsicle.wasm", "gifsicle.wasm", "v2.0.0", fakeWasmBody},
		// icotool: WASM on all five platforms.
		{"linux", "amd64", "icotool", "icotool.wasm", "icotool.wasm", "v2.0.0", fakeWasmBody},
		{"linux", "arm64", "icotool", "icotool.wasm", "icotool.wasm", "v2.0.0", fakeWasmBody},
		{"darwin", "amd64", "icotool", "icotool.wasm", "icotool.wasm", "v2.0.0", fakeWasmBody},
		{"darwin", "arm64", "icotool", "icotool.wasm", "icotool.wasm", "v2.0.0", fakeWasmBody},
		{"windows", "amd64", "icotool", "icotool.wasm", "icotool.wasm", "v2.0.0", fakeWasmBody},
	}
	for _, c := range cells {
		dir := t.TempDir()
		mgr := newToolManager(toolManagerOptions{
			dir: dir, goos: c.goos, goarch: c.goarch, apiBase: ts.URL, lookup: missingLookup,
		}, nil)
		o := mgr.Install(c.tool)
		if o.Status != "installed" || o.Asset != c.wantAsset || o.Version != c.wantVer {
			t.Fatalf("%s/%s %s install=%+v, want installed %s %s", c.goos, c.goarch, c.tool, o, c.wantVer, c.wantAsset)
		}
		if body, err := os.ReadFile(filepath.Join(dir, c.wantFile)); err != nil || string(body) != c.wantBody {
			t.Fatalf("%s/%s %s body=%q err=%v", c.goos, c.goarch, c.tool, body, err)
		}
		records, err := loadInstallRecords(dir)
		if err != nil {
			t.Fatal(err)
		}
		if rec := records[c.tool]; rec.Asset != c.wantAsset || !slices.Equal(rec.Files, []string{c.wantFile}) {
			t.Fatalf("%s/%s %s record=%+v, want asset=%s files=[%s]", c.goos, c.goarch, c.tool, rec, c.wantAsset, c.wantFile)
		}
		if o := mgr.Update(c.tool); o.Status != "current" {
			t.Fatalf("%s/%s %s update=%+v, want current", c.goos, c.goarch, c.tool, o)
		}
		if o := mgr.Uninstall(c.tool); o.Status != "uninstalled" {
			t.Fatalf("%s/%s %s uninstall=%+v, want uninstalled", c.goos, c.goarch, c.tool, o)
		}
		assertAbsent(t, filepath.Join(dir, c.wantFile))
	}

	// Update replaces outdated Wave 2 WASM installs.
	dir := t.TempDir()
	mgr := newToolManager(toolManagerOptions{dir: dir, goos: "linux", goarch: "arm64", apiBase: ts.URL, lookup: missingLookup}, nil)
	for _, tool := range []string{"avifdec", "dssim", "gifsicle", "icotool"} {
		if o := mgr.Install(tool); o.Status != "installed" {
			t.Fatalf("install %s=%+v", tool, o)
		}
	}
	wasmTag = "v2.0.1"
	wasmBody = "\x00asm updated wasm module\n"
	mgr2 := newToolManager(toolManagerOptions{dir: dir, goos: "linux", goarch: "arm64", apiBase: ts.URL, lookup: missingLookup}, mgr.records)
	for _, tool := range []string{"avifdec", "dssim", "gifsicle", "icotool"} {
		if o := mgr2.Update(tool); o.Status != "updated" || o.Version != "v2.0.1" || o.Asset != tool+".wasm" {
			t.Fatalf("update %s=%+v, want updated v2.0.1 %s.wasm", tool, o, tool)
		}
		if body, err := os.ReadFile(filepath.Join(dir, tool+".wasm")); err != nil || string(body) != wasmBody {
			t.Fatalf("updated %s body=%q err=%v", tool, body, err)
		}
	}
}

func TestToolsReferenceMatrixMatchesCatalogue(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("skills", "picrunch", "references", "tools.md"))
	if err != nil {
		t.Fatalf("read tools.md: %v", err)
	}
	platforms := []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64"}
	inMatrix := false
	seen := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "## Per-platform matrix") {
			inMatrix = true
			continue
		}
		if !inMatrix {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			break
		}
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) != len(platforms)+3 {
			t.Fatalf("unexpected column count in matrix row: %q", line)
		}
		tool := strings.Trim(strings.TrimSpace(parts[1]), "`")
		entry, ok := catalogue[tool]
		if !ok {
			t.Errorf("tools.md matrix lists unknown tool %q", tool)
			continue
		}
		seen[tool] = true
		for i, plat := range platforms {
			got := strings.TrimSpace(parts[i+2])
			_, hasNative := entry.sources[plat]
			hasWasm := entry.wasm.asset != ""
			switch {
			case hasNative:
				if got != "native" {
					t.Errorf("%s %s = %q, want \"native\"", tool, plat, got)
				}
			case hasWasm:
				if got != "WASM" {
					t.Errorf("%s %s = %q, want \"WASM\"", tool, plat, got)
				}
			default:
				if got == "" || got == "native" || got == "WASM" {
					t.Errorf("%s %s = %q, want manual fallback instruction", tool, plat, got)
				}
			}
		}
	}
	for _, tool := range catalogueOrder {
		if !seen[tool] {
			t.Errorf("tools.md matrix missing tool %q", tool)
		}
	}
}
