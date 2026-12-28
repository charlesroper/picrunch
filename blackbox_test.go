package main

// Black-box CLI tests: run the compiled picrunch binary as a subprocess in a
// temporary directory and assert only on output files, the JSON manifest,
// stderr and exit code. Fake encoders (testdata/fake) are injected through
// the PICRUNCH_BIN_DIR tool-directory override; PATH points at an empty
// directory so no real system tool can leak in.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// allToolNames derives the fake-tool set from catalogueOrder, the single
// tool inventory, so a newly resolved encoder gets a fake automatically.
func allToolNames() []string {
	names := append([]string(nil), catalogueOrder...)
	sort.Strings(names)
	return names
}

var (
	buildOnce     sync.Once
	buildDir      string
	builtPicrunch string
	builtFake     string
	buildErr      error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if buildDir != "" {
		_ = os.RemoveAll(buildDir)
	}
	os.Exit(code)
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

// blackboxCacheDir returns a cache directory keyed by the hash of every
// source the two black-box binaries are built from, so repeat `go test`
// invocations reuse the previous build instead of recompiling. Any source
// change yields a different directory; stale entries are left for the OS
// temp cleaner (TestMain only removes the per-run build directory).
func blackboxCacheDir() (string, bool) {
	h := sha256.New()
	var files []string
	rootGo, _ := filepath.Glob("*.go")
	for _, f := range rootGo {
		if !strings.HasSuffix(f, "_test.go") {
			files = append(files, f)
		}
	}
	sort.Strings(files)
	files = append(files, "go.mod")
	fakeFiles, _ := filepath.Glob(filepath.Join("testdata", "fake", "*.go"))
	sort.Strings(fakeFiles)
	files = append(files, fakeFiles...)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return "", false
		}
		_, _ = fmt.Fprintf(h, "%s\x00", filepath.ToSlash(f))
		_, _ = h.Write(data)
		_, _ = h.Write([]byte{0})
	}
	sum := hex.EncodeToString(h.Sum(nil))
	return filepath.Join(os.TempDir(), "picrunch-blackbox-"+sum[:16]), true
}

func isRegularFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// publishBlackboxCache copies the just-built binaries into the cache
// directory, each via a pid-unique temp file and rename. Best-effort:
// concurrent publishers write identical content, and any failure just
// leaves the next run to rebuild.
func publishBlackboxCache(cacheDir string) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return
	}
	for _, b := range []struct{ src, name string }{
		{builtPicrunch, exeName("picrunch")},
		{builtFake, exeName("fake")},
	} {
		data, err := os.ReadFile(b.src)
		if err != nil {
			return
		}
		tmp := filepath.Join(cacheDir, fmt.Sprintf(".tmp-%d-%s", os.Getpid(), b.name))
		if err := os.WriteFile(tmp, data, 0o755); err != nil {
			return
		}
		_ = os.Rename(tmp, filepath.Join(cacheDir, b.name))
	}
}

func ensureBuilt(t *testing.T) (picrunch, fake string) {
	t.Helper()
	buildOnce.Do(func() {
		cacheDir, cacheOK := blackboxCacheDir()
		if cacheOK {
			pic := filepath.Join(cacheDir, exeName("picrunch"))
			fake := filepath.Join(cacheDir, exeName("fake"))
			if isRegularFile(pic) && isRegularFile(fake) {
				builtPicrunch, builtFake = pic, fake
				return
			}
		}
		dir, err := os.MkdirTemp("", "picrunch-blackbox-*")
		if err != nil {
			buildErr = err
			return
		}
		buildDir = dir
		builtPicrunch = filepath.Join(dir, exeName("picrunch"))
		builtFake = filepath.Join(dir, exeName("fake"))
		for _, b := range []struct{ out, pkg string }{
			{builtPicrunch, "."},
			{builtFake, "./testdata/fake"},
		} {
			cmd := exec.Command("go", "build", "-o", b.out, b.pkg)
			if out, err := cmd.CombinedOutput(); err != nil {
				buildErr = fmt.Errorf("go build %s: %v: %s", b.pkg, err, out)
				return
			}
		}
		if cacheOK {
			publishBlackboxCache(cacheDir)
		}
	})
	if buildErr != nil {
		t.Fatalf("black-box build: %v", buildErr)
	}
	return builtPicrunch, builtFake
}

// fakeResult/fakeCfg mirror the JSON shape testdata/fake reads; keep in sync.
type fakeResult struct {
	Size      *int64   `json:"size,omitempty"`
	Exit      *int     `json:"exit,omitempty"`
	Metric    *float64 `json:"metric,omitempty"`
	CopyInput bool     `json:"copy_input,omitempty"`
	Content   *string  `json:"content,omitempty"`
	ReadyFile string   `json:"ready_file,omitempty"`
	WaitFile  string   `json:"wait_file,omitempty"`
}

type fakeCfg struct {
	fakeResult
	ByOutput map[string]fakeResult `json:"by_output,omitempty"`
	Sequence []fakeResult          `json:"sequence,omitempty"`
}

func int64p(v int64) *int64     { return &v }
func intp(v int) *int           { return &v }
func floatp(v float64) *float64 { return &v }
func strp(s string) *string     { return &s }

type harness struct {
	t         *testing.T
	picrunch  string
	root      string
	work      string
	binDir    string
	emptyPath string
	cfgPath   string
	logPath   string
	tools     map[string]*fakeCfg
}

// newHarness creates a temp workspace with fake tools in binDir. With no tool
// names it installs fakes for every tool picrunch resolves.
func newHarness(t *testing.T, toolNames ...string) *harness {
	t.Helper()
	if len(toolNames) == 0 {
		toolNames = allToolNames()
	}
	pic, fake := ensureBuilt(t)
	root := t.TempDir()
	h := &harness{
		t:         t,
		picrunch:  pic,
		root:      root,
		work:      filepath.Join(root, "work"),
		binDir:    filepath.Join(root, "tools"),
		emptyPath: filepath.Join(root, "nopath"),
		cfgPath:   filepath.Join(root, "fake.json"),
		logPath:   filepath.Join(root, "fake.log"),
		tools:     map[string]*fakeCfg{},
	}
	for _, d := range []string{h.work, h.binDir, h.emptyPath} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fakeBytes, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range toolNames {
		if err := os.WriteFile(filepath.Join(h.binDir, exeName(name)), fakeBytes, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	h.writeConfig()
	return h
}

func (h *harness) writeConfig() {
	h.t.Helper()
	raw := map[string]any{"tools": h.tools}
	b, err := json.Marshal(raw)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(h.cfgPath, b, 0o644); err != nil {
		h.t.Fatal(err)
	}
	// Rewriting the config restarts per-invocation sequences.
	if err := os.WriteFile(h.logPath, nil, 0o644); err != nil {
		h.t.Fatal(err)
	}
}

// setFake configures one tool's fake behaviour; repeated calls merge.
func (h *harness) setFake(tool string, cfg fakeCfg) {
	h.t.Helper()
	cur := h.tools[tool]
	if cur == nil {
		cur = &fakeCfg{}
		h.tools[tool] = cur
	}
	if cfg.Size != nil {
		cur.Size = cfg.Size
	}
	if cfg.Exit != nil {
		cur.Exit = cfg.Exit
	}
	if cfg.Metric != nil {
		cur.Metric = cfg.Metric
	}
	if cfg.CopyInput {
		cur.CopyInput = true
	}
	if cfg.Content != nil {
		cur.Content = cfg.Content
	}
	if cfg.ReadyFile != "" {
		cur.ReadyFile = cfg.ReadyFile
	}
	if cfg.WaitFile != "" {
		cur.WaitFile = cfg.WaitFile
	}
	if len(cfg.ByOutput) > 0 {
		if cur.ByOutput == nil {
			cur.ByOutput = map[string]fakeResult{}
		}
		for k, v := range cfg.ByOutput {
			cur.ByOutput[k] = v
		}
	}
	if len(cfg.Sequence) > 0 {
		cur.Sequence = cfg.Sequence
	}
	h.writeConfig()
}

func (h *harness) copyFixture(name string) string {
	h.t.Helper()
	return h.copyFixtureTo(name, name)
}

// copyFixtureTo writes fixture bytes to work/dst, creating subdirs.
func (h *harness) copyFixtureTo(dst, fixture string) string {
	h.t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "fixtures", fixture))
	if err != nil {
		h.t.Fatal(err)
	}
	p := filepath.Join(h.work, dst)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func fixtureSize(t *testing.T, path string) int64 {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func (h *harness) command(args ...string) *exec.Cmd {
	h.t.Helper()
	cmd := exec.Command(h.picrunch, args...)
	cmd.Dir = h.work
	env := []string{
		"PICRUNCH_BIN_DIR=" + h.binDir,
		"PICRUNCH_FAKE_CONFIG=" + h.cfgPath,
		"PICRUNCH_FAKE_LOG=" + h.logPath,
		"PATH=" + h.emptyPath,
	}
	if runtime.GOOS == "windows" {
		env = append(env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	}
	cmd.Env = env
	return cmd
}

func (h *harness) run(args ...string) ([]byte, string, int) {
	h.t.Helper()
	cmd := h.command(args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			h.t.Fatalf("run %v: %v", args, err)
		}
	}
	return stdout, stderr.String(), code
}

func (h *harness) runOK(args ...string) Summary {
	h.t.Helper()
	stdout, stderr, code := h.run(args...)
	if code != 0 {
		h.t.Fatalf("picrunch %v exit=%d stderr=%q stdout=%s", args, code, stderr, stdout)
	}
	var sum Summary
	if err := json.Unmarshal(stdout, &sum); err != nil {
		h.t.Fatalf("picrunch %v manifest: %v\nstdout=%s stderr=%q", args, err, stdout, stderr)
	}
	return sum
}

func findOutput(t *testing.T, sum Summary, format string) OutputItem {
	t.Helper()
	for _, item := range sum.Items {
		for _, o := range item.Outputs {
			if o.Format == format {
				return o
			}
		}
	}
	t.Fatalf("no %s output in manifest items=%+v", format, sum.Items)
	return OutputItem{}
}

func assertFileSize(t *testing.T, path string, want int64) {
	t.Helper()
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("expected output file %s: %v", path, err)
	}
	if st.Size() != want {
		t.Fatalf("%s size=%d, want %d", path, st.Size(), want)
	}
}

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file %s exists (err=%v), want absent", path, err)
	}
}

func assertNoFormatOutput(t *testing.T, sum Summary, format string) {
	t.Helper()
	for _, item := range sum.Items {
		for _, o := range item.Outputs {
			if o.Format == format {
				t.Fatalf("unexpected %s output %+v in manifest", format, o)
			}
		}
	}
}

// hasUnexpectedStderr reports whether stderr contains any line other than
// normal per-file progress lines ("picrunch: [done/total] ...").
func hasUnexpectedStderr(stderr string) bool {
	for _, line := range strings.Split(stderr, "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "picrunch: [") && !strings.Contains(line, ": error:") {
			continue
		}
		return true
	}
	return false
}

// assertTotalIsSum checks bytes_out_total equals the sum of the per-output
// bytes_out values (uncommitted Variants report 0).
func assertTotalIsSum(t *testing.T, sum Summary) {
	t.Helper()
	var total int64
	for _, item := range sum.Items {
		for _, o := range item.Outputs {
			total += o.BytesOut
		}
	}
	if sum.BytesOut != total {
		t.Fatalf("bytes_out_total=%d, want sum of outputs %d", sum.BytesOut, total)
	}
}

func TestBlackBoxFlatPNG(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("flat.png")
	srcSize := fixtureSize(t, src)
	if srcSize < 900 {
		t.Fatalf("flat.png fixture too small: %d bytes", srcSize)
	}

	// pngquant: first call 400 bytes, --nofs call 300 (sequence per invocation).
	h.setFake("pngquant", fakeCfg{Sequence: []fakeResult{
		{Size: int64p(400)},
		{Size: int64p(300)},
	}})
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(250)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
	// WebP lanes race at different sizes (keyed by output name): smallest wins.
	h.setFake("cwebp", fakeCfg{ByOutput: map[string]fakeResult{
		"pq-lossless.webp": {Size: int64p(600)},
		"near.webp":        {Size: int64p(450)},
		"pure.webp":        {Size: int64p(550)},
	}})

	sum := h.runOK(src)
	if !sum.OK || sum.Mode != "fast" || sum.Files != 1 {
		t.Fatalf("unexpected summary: %+v", sum)
	}

	pngOut := findOutput(t, sum, "png")
	if pngOut.Status != "optimised" || pngOut.BytesOut != 200 {
		t.Fatalf("png output = %+v, want optimised at 200 bytes", pngOut)
	}
	if !strings.Contains(pngOut.Pipeline, "pngquant-nofs") {
		t.Fatalf("png pipeline %q, want pngquant-nofs lane", pngOut.Pipeline)
	}
	assertFileSize(t, pngOut.Target, 200)

	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.BytesOut != 450 {
		t.Fatalf("webp output = %+v, want optimised at 450 bytes (near-lossless lane)", webpOut)
	}
	if !strings.Contains(webpOut.Pipeline, "near-lossless") {
		t.Fatalf("webp pipeline %q, want near-lossless lane (smallest)", webpOut.Pipeline)
	}
	assertFileSize(t, webpOut.Target, 450)

	if got := fixtureSize(t, src); got != srcSize {
		t.Fatalf("source mutated in separate-output mode: %d -> %d", srcSize, got)
	}
}

func TestBlackBoxDoctorUsesToolDirOverride(t *testing.T) {
	h := newHarness(t, "pngquant")
	// PATH is the empty dir: pngquant can only be found via PICRUNCH_BIN_DIR.
	stdout, stderr, code := h.run("doctor")
	if code != 0 {
		t.Fatalf("doctor exit=%d stderr=%q", code, stderr)
	}
	var rep struct {
		LocalBin    string                `json:"local_bin"`
		MissingCore []string              `json:"missing_core"`
		Tools       map[string]ToolStatus `json:"tools"`
	}
	if err := json.Unmarshal(stdout, &rep); err != nil {
		t.Fatalf("doctor JSON: %v\nstdout=%s", err, stdout)
	}
	if rep.LocalBin != h.binDir {
		t.Fatalf("local_bin=%q, want override dir %q", rep.LocalBin, h.binDir)
	}
	st := rep.Tools["pngquant"]
	if st.Source != "env-override" || st.Path != filepath.Join(h.binDir, exeName("pngquant")) {
		t.Fatalf("pngquant status=%+v, want env-override at %s", st, filepath.Join(h.binDir, exeName("pngquant")))
	}
	if rep.Tools["cwebp"].Source != "missing" {
		t.Fatalf("cwebp status=%+v, want missing", rep.Tools["cwebp"])
	}
	for _, name := range rep.MissingCore {
		if name == "pngquant" {
			t.Fatalf("pngquant wrongly listed in missing_core: %v", rep.MissingCore)
		}
	}

	// A tool absent from the override dir falls through to bin/ beside
	// the executable, rather than straight to PATH.
	picPath, fakePath := ensureBuilt(t)
	exeBin := filepath.Join(filepath.Dir(picPath), "bin")
	if err := os.MkdirAll(exeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeBytes, err := os.ReadFile(fakePath)
	if err != nil {
		t.Fatal(err)
	}
	exeTool := filepath.Join(exeBin, exeName("cwebp"))
	if err := os.WriteFile(exeTool, fakeBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(exeTool) })

	h2 := newHarness(t, "pngquant")
	stdout2, stderr2, code2 := h2.run("doctor")
	if code2 != 0 {
		t.Fatalf("doctor (fallback) exit=%d stderr=%q", code2, stderr2)
	}
	if err := json.Unmarshal(stdout2, &rep); err != nil {
		t.Fatalf("doctor (fallback) JSON: %v\nstdout=%s", err, stdout2)
	}
	if rep.Tools["cwebp"].Source != "local-bin" || rep.Tools["cwebp"].Path != exeTool {
		t.Fatalf("cwebp status=%+v, want local-bin at %s", rep.Tools["cwebp"], exeTool)
	}
	if rep.Tools["pngquant"].Source != "env-override" {
		t.Fatalf("pngquant status=%+v, want env-override to still win", rep.Tools["pngquant"])
	}
}

func TestBlackBoxDoctorReportsVersion(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stdout, _, code := h.run("doctor")
	if code != 0 {
		t.Fatalf("doctor exit=%d", code)
	}
	var rep struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(stdout, &rep); err != nil {
		t.Fatalf("doctor JSON: %v\nstdout=%s", err, stdout)
	}
	// The harness builds without -ldflags stamping, so the default shows.
	if rep.Version != "dev" {
		t.Fatalf("version=%q, want %q for an unstamped build", rep.Version, "dev")
	}
}

func TestBlackBoxPhotographicPNG(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photographic.png")

	// Quantiser refuses the image (exit 99 on its first invocation):
	// photographic pipeline.
	h.setFake("pngquant", fakeCfg{Sequence: []fakeResult{{Exit: intp(99)}}})
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})

	sum := h.runOK(src)
	pngOut := findOutput(t, sum, "png")
	if pngOut.Status != "optimised" || pngOut.BytesOut != 200 {
		t.Fatalf("png output = %+v, want optimised at 200 bytes", pngOut)
	}
	assertFileSize(t, pngOut.Target, 200)

	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.BytesOut != 500 {
		t.Fatalf("webp output = %+v, want optimised at 500 bytes", webpOut)
	}
	assertFileSize(t, webpOut.Target, 500)

	avifOut := findOutput(t, sum, "avif")
	if avifOut.Status != "optimised" || avifOut.BytesOut != 300 {
		t.Fatalf("avif output = %+v, want optimised at 300 bytes", avifOut)
	}
	assertFileSize(t, avifOut.Target, 300)
}

func TestBlackBoxForcedPhotographicPNG(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("flat.png")

	// The quantiser would accept this graphic PNG, but -photographic
	// must not call it at all: lossless PNG + photographic WebP/AVIF.
	h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Size: int64p(100)}})
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})

	sum := h.runOK("-photographic", src)
	pngOut := findOutput(t, sum, "png")
	if pngOut.Status != "optimised" || pngOut.BytesOut != 200 || strings.Contains(pngOut.Pipeline, "pngquant") {
		t.Fatalf("png output=%+v, want lossless-lane optimised at 200 bytes without pngquant", pngOut)
	}
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.BytesOut != 500 || !strings.Contains(webpOut.Pipeline, "cwebp-q80") {
		t.Fatalf("webp output=%+v, want photographic cwebp-q80 at 500 bytes", webpOut)
	}
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Status != "optimised" || avifOut.BytesOut != 300 || !strings.Contains(avifOut.Pipeline, "avifenc-cq24-s6") {
		t.Fatalf("avif output=%+v, want photographic avifenc-cq24-s6 at 300 bytes", avifOut)
	}
	log, err := os.ReadFile(h.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(log), "pngquant\t") {
		t.Fatalf("pngquant was invoked under -photographic:\n%s", log)
	}
}

func TestBlackBoxBorderlinePNG(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name          string
		photoWebP     int64
		avifSize      int64
		wantWebP      int64
		wantWebpIn    string
		wantAvifStat  string
		wantAvifBytes int64
	}{
		{"photo webp smaller", 380, 300, 380, "cwebp-q80", "optimised", 300},
		{"graphic webp smaller", 500, 300, 450, "near-lossless", "optimised", 300},
		// AVIF (420) sits between the winning photo WebP (380) and the
		// graphic WebP (450): judged against the committed winner.
		{"avif larger than winning webp", 380, 420, 380, "cwebp-q80", "skipped-larger-than-webp", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := h.copyFixture("flat.png")

			// Quantiser accepts at 65-85 but refuses the strict probe
			// (keyed by its output name): borderline classification.
			h.setFake("pngquant", fakeCfg{
				Sequence: []fakeResult{{Size: int64p(400)}, {Size: int64p(300)}},
				ByOutput: map[string]fakeResult{"pq-probe.png": {Exit: intp(99)}},
			})
			h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(250)}})
			h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
			h.setFake("cwebp", fakeCfg{ByOutput: map[string]fakeResult{
				"pq-lossless.webp": {Size: int64p(600)},
				"near.webp":        {Size: int64p(450)},
				"pure.webp":        {Size: int64p(550)},
				"photo.webp":       {Size: int64p(tc.photoWebP)},
			}})
			h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.avifSize)}})

			sum := h.runOK(src)
			pngOut := findOutput(t, sum, "png")
			if pngOut.Status != "optimised" || pngOut.BytesOut != 200 || !strings.Contains(pngOut.Pipeline, "pngquant-nofs") {
				t.Fatalf("png output=%+v, want quantised optimised at 200 bytes", pngOut)
			}
			webpOut := findOutput(t, sum, "webp")
			if webpOut.Status != "optimised" || webpOut.BytesOut != tc.wantWebP || !strings.Contains(webpOut.Pipeline, tc.wantWebpIn) {
				t.Fatalf("webp output=%+v, want %s at %d bytes", webpOut, tc.wantWebpIn, tc.wantWebP)
			}
			avifOut := findOutput(t, sum, "avif")
			if avifOut.Status != tc.wantAvifStat || avifOut.BytesOut != tc.wantAvifBytes || !strings.Contains(avifOut.Pipeline, "avifenc-cq24-s6") {
				t.Fatalf("avif output=%+v, want avifenc-cq24-s6 %s at %d bytes", avifOut, tc.wantAvifStat, tc.wantAvifBytes)
			}
			log, err := os.ReadFile(h.logPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(log), "--quality=85-100") {
				t.Fatalf("borderline probe (--quality=85-100) not run:\n%s", log)
			}
		})
	}
}

func TestBlackBoxForcedGraphicPNG(t *testing.T) {
	t.Parallel()
	t.Run("overrides pngquant refusal", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("photographic.png")

		// Quantiser refuses every invocation; -graphic must still take
		// the graphic branch (lossless PNG fallback + lossless-family
		// WebP race) and never emit photo WebP or AVIF.
		h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Exit: intp(99)}})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
		h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
		h.setFake("cwebp", fakeCfg{ByOutput: map[string]fakeResult{
			"near.webp": {Size: int64p(450)},
			"pure.webp": {Size: int64p(550)},
		}})
		h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})

		sum := h.runOK("-graphic", src)
		pngOut := findOutput(t, sum, "png")
		if pngOut.Status != "optimised" || pngOut.BytesOut != 200 || strings.Contains(pngOut.Pipeline, "pngquant") {
			t.Fatalf("png output=%+v, want lossless-lane optimised at 200 bytes without pngquant", pngOut)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Status != "optimised" || webpOut.BytesOut != 450 || !strings.Contains(webpOut.Pipeline, "near-lossless") {
			t.Fatalf("webp output=%+v, want graphic near-lossless at 450 bytes", webpOut)
		}
		for _, o := range sum.Items[0].Outputs {
			if o.Format == "avif" {
				t.Fatalf("avif output=%+v emitted under -graphic", o)
			}
		}
	})

	t.Run("suppresses borderline probe", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("flat.png")

		h.setFake("pngquant", fakeCfg{
			Sequence: []fakeResult{{Size: int64p(400)}, {Size: int64p(300)}},
			ByOutput: map[string]fakeResult{"pq-probe.png": {Exit: intp(99)}},
		})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(250)}})
		h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
		h.setFake("cwebp", fakeCfg{ByOutput: map[string]fakeResult{
			"pq-lossless.webp": {Size: int64p(600)},
			"near.webp":        {Size: int64p(450)},
			"pure.webp":        {Size: int64p(550)},
		}})
		h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})

		sum := h.runOK("-graphic", src)
		pngOut := findOutput(t, sum, "png")
		if pngOut.Status != "optimised" || !strings.Contains(pngOut.Pipeline, "pngquant-nofs") {
			t.Fatalf("png output=%+v, want quantised pngquant-nofs lane", pngOut)
		}
		for _, o := range sum.Items[0].Outputs {
			if o.Format == "avif" {
				t.Fatalf("avif output=%+v emitted under -graphic", o)
			}
		}
		log, err := os.ReadFile(h.logPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(log), "--quality=85-100") {
			t.Fatalf("borderline probe ran under -graphic:\n%s", log)
		}
	})
}

func TestBlackBoxPhotographicGraphicConflict(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("flat.png")
	_, stderr, code := h.run("-photographic", "-graphic", src)
	if code != 1 {
		t.Fatalf("exit=%d, want usage error 1 (stderr=%q)", code, stderr)
	}
}

// stockCjpeg configures the cjpeg fake to reject every invocation, as
// stock libjpeg cjpeg rejects JPEG input.
func stockCjpeg(h *harness) {
	h.setFake("cjpeg", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})
}

// jpegPhotoFakes presets the JPEG lanes as fixed proportions of the source
// size: cjpeg 50%, then ect rewriting its copy to 40%, WebP at 30%.
func jpegPhotoFakes(h *harness, srcSize int64) {
	h.setFake("cjpeg", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 2)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize * 2 / 5)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize * 3 / 10)}})
}

func TestBlackBoxJPEGPhoto(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})

	sum := h.runOK(src)
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.BytesOut != srcSize*2/5 {
		t.Fatalf("jpeg output = %+v, want optimised at %d bytes", jpgOut, srcSize*2/5)
	}
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg") || !strings.Contains(jpgOut.Pipeline, "ect-3") {
		t.Fatalf("jpeg pipeline %q, want mozjpeg+ect-3", jpgOut.Pipeline)
	}
	assertFileSize(t, jpgOut.Target, srcSize*2/5)

	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.BytesOut != srcSize*3/10 {
		t.Fatalf("webp output = %+v, want optimised", webpOut)
	}
	assertFileSize(t, webpOut.Target, srcSize*3/10)

	avifOut := findOutput(t, sum, "avif")
	if avifOut.Status != "optimised" || avifOut.BytesOut != srcSize/5 {
		t.Fatalf("avif output = %+v, want optimised", avifOut)
	}
	assertFileSize(t, avifOut.Target, srcSize/5)
}

func TestBlackBoxJPEGAviFVariantSkippedLargerThanWebP(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	// AVIF candidate is larger than the WebP candidate: must not be written.
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize * 7 / 20)}})

	sum := h.runOK(src)
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Status != "skipped-larger-than-webp" {
		t.Fatalf("avif output = %+v, want skipped-larger-than-webp", avifOut)
	}
	if _, err := os.Stat(avifOut.Target); !os.IsNotExist(err) {
		t.Fatalf("avif target %s exists (err=%v), want absent", avifOut.Target, err)
	}
}

func TestBlackBoxSVG(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("image.svg")
	srcSize := fixtureSize(t, src)

	h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 2)}})

	sum := h.runOK(src)
	svgOut := findOutput(t, sum, "svg")
	if svgOut.Status != "optimised" || svgOut.BytesOut != srcSize/2 || svgOut.Pipeline != "svgo" {
		t.Fatalf("svg output = %+v, want optimised svgo at %d bytes", svgOut, srcSize/2)
	}
	assertFileSize(t, svgOut.Target, srcSize/2)
	if got := fixtureSize(t, src); got != srcSize {
		t.Fatalf("source mutated: %d -> %d", srcSize, got)
	}
}

func TestBlackBoxSVGDefaultConfig(t *testing.T) {
	t.Parallel()

	t.Run("passes default config when no user config exists", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		src := h.copyFixture("image.svg")
		h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Size: int64p(fixtureSize(t, src) / 2)}})

		h.runOK(src)
		raw, err := os.ReadFile(h.logPath)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), "\t--config\t") || !strings.Contains(string(raw), "svgo.config.cjs") {
			t.Fatalf("svgo log = %q, want --config .../svgo.config.cjs", raw)
		}
	})

	t.Run("defers to user svgo.config in working tree", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		src := h.copyFixture("image.svg")
		if err := os.WriteFile(filepath.Join(h.work, "svgo.config.mjs"), []byte("export default {};\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Size: int64p(fixtureSize(t, src) / 2)}})

		h.runOK(src)
		raw, err := os.ReadFile(h.logPath)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "--config") {
			t.Fatalf("svgo log = %q, want no --config when user svgo.config.mjs exists", raw)
		}
	})
}

func TestBlackBoxSVGRejectsInvalidOutput(t *testing.T) {
	t.Parallel()

	t.Run("malformed XML", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("image.svg")
		orig, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Content: strp("<svg><rect")}})

		stdout, stderr, code := h.run(src)
		if code != 2 {
			t.Fatalf("exit=%d stderr=%q stdout=%s, want 2", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("manifest json: %v\nstdout=%s", err, stdout)
		}
		if sum.OK {
			t.Fatalf("sum.OK=true, want false: %+v", sum)
		}
		svgOut := findOutput(t, sum, "svg")
		if !strings.HasPrefix(svgOut.Status, "error: ") || svgOut.BytesOut != 0 {
			t.Fatalf("svg output = %+v, want error status with 0 bytes_out", svgOut)
		}
		if _, err := os.Stat(svgOut.Target); !os.IsNotExist(err) {
			t.Fatalf("svg target %s exists (err=%v), want absent", svgOut.Target, err)
		}
		got, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, orig) {
			t.Fatalf("source mutated")
		}
	})

	t.Run("non-SVG root in-place", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("image.svg")
		orig, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Content: strp("<html/>")}})

		stdout, stderr, code := h.run("-in-place", src)
		if code != 2 {
			t.Fatalf("exit=%d stderr=%q stdout=%s, want 2", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("manifest json: %v\nstdout=%s", err, stdout)
		}
		if sum.OK {
			t.Fatalf("sum.OK=true, want false: %+v", sum)
		}
		svgOut := findOutput(t, sum, "svg")
		if !strings.HasPrefix(svgOut.Status, "error: ") {
			t.Fatalf("svg output = %+v, want error status", svgOut)
		}
		got, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, orig) {
			t.Fatalf("in-place source mutated: got %q", got)
		}
	})

	for _, tc := range []struct {
		name    string
		content string
	}{
		{"multiple root elements", "<svg/><junk/>"},
		{"empty output", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := h.copyFixture("image.svg")
			h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Content: strp(tc.content)}})

			stdout, stderr, code := h.run(src)
			if code != 2 {
				t.Fatalf("exit=%d stderr=%q stdout=%s, want 2", code, stderr, stdout)
			}
			var sum Summary
			if err := json.Unmarshal(stdout, &sum); err != nil {
				t.Fatalf("manifest json: %v\nstdout=%s", err, stdout)
			}
			if sum.OK {
				t.Fatalf("sum.OK=true, want false: %+v", sum)
			}
			svgOut := findOutput(t, sum, "svg")
			if !strings.HasPrefix(svgOut.Status, "error: ") {
				t.Fatalf("svg output = %+v, want error status", svgOut)
			}
			if _, err := os.Stat(svgOut.Target); !os.IsNotExist(err) {
				t.Fatalf("svg target %s exists (err=%v), want absent", svgOut.Target, err)
			}
		})
	}

	t.Run("valid smaller SVG with XML prolog", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("image.svg")
		want := `<?xml version="1.0"?><!DOCTYPE svg><!-- ok --><svg xmlns="http://www.w3.org/2000/svg"/>`
		h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Content: strp(want)}})

		sum := h.runOK(src)
		svgOut := findOutput(t, sum, "svg")
		if svgOut.Status != "optimised" || svgOut.BytesOut != int64(len(want)) {
			t.Fatalf("svg output = %+v, want optimised at %d bytes", svgOut, len(want))
		}
		got, err := os.ReadFile(svgOut.Target)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != want {
			t.Fatalf("output content = %q, want %q", got, want)
		}
	})
}

func TestBlackBoxICO(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("multi.ico")
	srcSize := fixtureSize(t, src)

	h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(150)}})
	// BMP frame extraction yields a 400-byte PNG for the PNG pipeline.
	h.setFake("icotool", fakeCfg{fakeResult: fakeResult{Size: int64p(400)}})

	sum := h.runOK(src)
	icoOut := findOutput(t, sum, "ico")
	if icoOut.Status != "optimised" {
		t.Fatalf("ico output = %+v, want optimised", icoOut)
	}
	if icoOut.Pipeline != "ico-bmp-to-png+repack" {
		t.Fatalf("ico pipeline %q, want ico-bmp-to-png+repack", icoOut.Pipeline)
	}
	wantSize := int64(6 + 2*16 + 150 + 150)
	assertFileSize(t, icoOut.Target, wantSize)
	if wantSize >= srcSize {
		t.Fatalf("test setup: repacked %d not smaller than source %d", wantSize, srcSize)
	}

	raw, err := os.ReadFile(icoOut.Target)
	if err != nil {
		t.Fatal(err)
	}
	frames, err := parseICO(raw)
	if err != nil {
		t.Fatalf("output ICO does not parse: %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("output ICO frames=%d, want 2", len(frames))
	}
	for i, f := range frames {
		if !isPNGPayload(f.Payload) {
			t.Fatalf("frame %d payload is not PNG after repack", i)
		}
		if len(f.Payload) != 150 {
			t.Fatalf("frame %d payload=%d bytes, want 150", i, len(f.Payload))
		}
	}
}

func TestBlackBoxPerceptualMetric(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})

	sum := h.runOK("-perceptual", src)
	if !sum.OK {
		t.Fatalf("summary not ok: %+v", sum)
	}
	if sum.MetricTool != "ssimulacra2" {
		t.Fatalf("metric_tool = %q, want ssimulacra2", sum.MetricTool)
	}
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.Metric != 90 {
		t.Fatalf("jpeg output = %+v, want optimised with metric 90", jpgOut)
	}
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg") {
		t.Fatalf("jpeg pipeline %q, want perceptual mozjpeg lane", jpgOut.Pipeline)
	}
	for _, format := range []string{"webp", "avif"} {
		o := findOutput(t, sum, format)
		if o.Status != "optimised" || o.Metric != 90 {
			t.Fatalf("%s output = %+v, want optimised with metric 90", format, o)
		}
	}
}

func TestBlackBoxPerceptualJPEGWithoutVipsthumbnail(t *testing.T) {
	t.Parallel()
	var names []string
	for _, name := range allToolNames() {
		if name != "vipsthumbnail" {
			names = append(names, name)
		}
	}
	h := newHarness(t, names...)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	// Copy the valid input JPEG so Go's stdlib image/jpeg decoder can decode candidates.
	h.setFake("cjpeg", fakeCfg{fakeResult: fakeResult{CopyInput: true}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize * 2 / 5)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize * 3 / 10)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})

	sum := h.runOK("-perceptual", src)
	if !sum.OK {
		t.Fatalf("summary not ok: %+v", sum)
	}
	if sum.MetricTool != "ssimulacra2" {
		t.Fatalf("metric_tool = %q, want ssimulacra2", sum.MetricTool)
	}
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.Metric != 90 {
		t.Fatalf("jpeg output = %+v, want optimised with metric 90", jpgOut)
	}
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg") {
		t.Fatalf("jpeg pipeline %q, want perceptual mozjpeg lane", jpgOut.Pipeline)
	}

	// Corrupt JPEG input without vipsthumbnail falls back cleanly to preset quality.
	h2 := newHarness(t, names...)
	corrupt := filepath.Join(h2.work, "corrupt.jpg")
	if err := os.WriteFile(corrupt, []byte("not a valid jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	jpegPhotoFakes(h2, 1000)
	h2.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
	h2.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})

	sum2 := h2.runOK("-perceptual", corrupt)
	if !sum2.OK {
		t.Fatalf("corrupt summary not ok: %+v", sum2)
	}
	jpgOut2 := findOutput(t, sum2, "jpeg")
	if jpgOut2.Metric != 0 {
		t.Fatalf("corrupt jpeg output = %+v, want metric 0 (preset fallback)", jpgOut2)
	}
	if !strings.Contains(jpgOut2.Pipeline, "mozjpeg-q80") {
		t.Fatalf("corrupt jpeg pipeline %q, want mozjpeg-q80 fallback", jpgOut2.Pipeline)
	}
}

func TestBlackBoxPerceptualMetricToolFailureDegrades(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	// Metric tool always fails: search must degrade to fixed-preset lanes.
	h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Exit: intp(1)}})

	sum := h.runOK("-perceptual", src)
	if !sum.OK {
		t.Fatalf("summary not ok: %+v", sum)
	}
	if sum.MetricTool != "" {
		t.Fatalf("metric_tool = %q, want empty when metric tool fails", sum.MetricTool)
	}
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.Metric != 0 {
		t.Fatalf("jpeg output = %+v, want optimised without metric", jpgOut)
	}
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg-q80") {
		t.Fatalf("jpeg pipeline %q, want mozjpeg-q80 fallback", jpgOut.Pipeline)
	}
	webpOut := findOutput(t, sum, "webp")
	if !strings.Contains(webpOut.Pipeline, "cwebp-q80") {
		t.Fatalf("webp pipeline %q, want cwebp-q80 fallback", webpOut.Pipeline)
	}
}

func TestBlackBoxPerceptualDSSIMMetric(t *testing.T) {
	t.Parallel()
	// No ssimulacra2 fake: perceptual search must fall back to dssim.
	var names []string
	for _, name := range allToolNames() {
		if name != "ssimulacra2" {
			names = append(names, name)
		}
	}
	h := newHarness(t, names...)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("dssim", fakeCfg{fakeResult: fakeResult{Metric: floatp(0.001)}})

	sum := h.runOK("-perceptual", src)
	if !sum.OK {
		t.Fatalf("summary not ok: %+v", sum)
	}
	if sum.MetricTool != "dssim" {
		t.Fatalf("metric_tool = %q, want dssim", sum.MetricTool)
	}
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.Metric != 0.001 {
		t.Fatalf("jpeg output = %+v, want optimised with dssim metric 0.001", jpgOut)
	}
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg") {
		t.Fatalf("jpeg pipeline %q, want perceptual mozjpeg lane", jpgOut.Pipeline)
	}
}

// metricByCandidate builds per-candidate metric scores keyed by the decoded
// candidate's basename, so a fake metric tool can score each quality the
// four-step search evaluates. jpgWebp scores unified quality 55-92 (JPEG
// and photographic WebP); avif scores unified quality 12-42, whose decoded
// candidates are named by cq-level (54-q).
func metricByCandidate(jpgWebp, avif func(q int) float64) map[string]fakeResult {
	m := map[string]fakeResult{}
	for q := 55; q <= 92; q++ {
		m[fmt.Sprintf("jpg-q%d.png", q)] = fakeResult{Metric: floatp(jpgWebp(q))}
		m[fmt.Sprintf("photo-q%d-w.png", q)] = fakeResult{Metric: floatp(jpgWebp(q))}
	}
	for q := 12; q <= 42; q++ {
		m[fmt.Sprintf("photo-cq%d-a.png", 54-q)] = fakeResult{Metric: floatp(avif(q))}
	}
	return m
}

// allToolNamesExcluding is allToolNames minus the named tools, for
// harnesses that must run without a given metric tool.
func allToolNamesExcluding(exclude ...string) []string {
	skip := map[string]bool{}
	for _, name := range exclude {
		skip[name] = true
	}
	var names []string
	for _, name := range allToolNames() {
		if !skip[name] {
			names = append(names, name)
		}
	}
	return names
}

// DSSIM scorers for the perceptual tests: JPEG/WebP scores meet the
// 0.005 default iff q>=83; AVIF scores iff unified q>=27.
func dssimScoreJPEGWebP(q int) float64 { return 0.005 + float64(83-q)*0.0001 }
func dssimScoreAVIF(q int) float64     { return 0.005 + float64(27-q)*0.0001 }

// assertMetricCalls pins the metric tool's invocation sequence: exactly
// len(wantDecoded) calls (four per searched lane), each scoring the
// decoded candidate wantDecoded[i] against refBase.
func assertMetricCalls(t *testing.T, h *harness, tool, refBase string, wantDecoded []string) {
	t.Helper()
	var lines []string
	for _, line := range strings.Split(fakeLog(t, h), "\n") {
		if strings.HasPrefix(line, tool+"\t") {
			lines = append(lines, line)
		}
	}
	if len(lines) != len(wantDecoded) {
		t.Fatalf("%s calls=%d %q, want %d calls scoring %q", tool, len(lines), lines, len(wantDecoded), wantDecoded)
	}
	for i, line := range lines {
		f := strings.Split(line, "\t")
		if len(f) != 3 || filepath.Base(f[1]) != refBase || filepath.Base(f[2]) != wantDecoded[i] {
			t.Fatalf("%s call %d=%q, want ref %q decoded %q", tool, i, line, refBase, wantDecoded[i])
		}
	}
}

func fakeLog(t *testing.T, h *harness) string {
	t.Helper()
	b, err := os.ReadFile(h.logPath)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestBlackBoxPerceptualSearchSelectsLowestSSIM2Quality: with scores
// controlled per candidate (score = q-1, default target 82), the four-step
// search lands exactly on q83 for JPEG/WebP (the lowest quality whose score
// meets 82) and unified q27 (cq27) for AVIF, and the manifest metric equals
// each final score.
func TestBlackBoxPerceptualSearchSelectsLowestSSIM2Quality(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("ssimulacra2", fakeCfg{ByOutput: metricByCandidate(
		func(q int) float64 { return float64(q - 1) },
		func(q int) float64 { return float64(q + 55) },
	)})

	sum := h.runOK("-perceptual", src)
	if sum.Mode != "perceptual" {
		t.Fatalf("mode=%q, want perceptual", sum.Mode)
	}
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.Metric != 82 || !strings.Contains(jpgOut.Pipeline, "mozjpeg-q83") {
		t.Fatalf("jpeg output=%+v, want mozjpeg-q83 with metric 82", jpgOut)
	}
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.Metric != 82 || webpOut.Pipeline != "cwebp-q83-m4" {
		t.Fatalf("webp output=%+v, want cwebp-q83-m4 with metric 82", webpOut)
	}
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Status != "optimised" || avifOut.Metric != 82 || avifOut.Pipeline != "avifenc-cq27-s6" {
		t.Fatalf("avif output=%+v, want avifenc-cq27-s6 with metric 82", avifOut)
	}
	// Four metric calls per lane, each scoring that lane's decoded
	// candidates against the reference decode (ref.png), in search order.
	assertMetricCalls(t, h, "ssimulacra2", "ref.png", []string{
		"jpg-q73.png", "jpg-q83.png", "jpg-q78.png", "jpg-q80.png",
		"photo-q73-w.png", "photo-q83-w.png", "photo-q78-w.png", "photo-q80-w.png",
		"photo-cq27-a.png", "photo-cq35-a.png", "photo-cq31-a.png", "photo-cq29-a.png",
	})
}

func assertMetricApprox(t *testing.T, out OutputItem, want float64) {
	t.Helper()
	if math.Abs(out.Metric-want) > 1e-9 {
		t.Fatalf("%s output=%+v, want metric %v", out.Format, out, want)
	}
}

func assertNoMetricCalls(t *testing.T, h *harness) {
	t.Helper()
	for _, line := range strings.Split(fakeLog(t, h), "\n") {
		if strings.HasPrefix(line, "ssimulacra2\t") || strings.HasPrefix(line, "dssim\t") {
			t.Fatalf("metric tool invoked (%q), want none", line)
		}
	}
}

// TestBlackBoxPerceptualSearchDSSIMDefaultTarget: with only dssim present
// and no -target flag, the DSSIM default (0.005) applies: scores
// 0.005+(83-q)*0.0001 meet it iff q>=83, so JPEG/WebP land on q83 and AVIF
// (score 0.005+(27-q)*0.0001) on unified q27.
func TestBlackBoxPerceptualSearchDSSIMDefaultTarget(t *testing.T) {
	t.Parallel()
	h := newHarness(t, allToolNamesExcluding("ssimulacra2")...)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("dssim", fakeCfg{ByOutput: metricByCandidate(dssimScoreJPEGWebP, dssimScoreAVIF)})

	sum := h.runOK("-perceptual", src)
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || !strings.Contains(jpgOut.Pipeline, "mozjpeg-q83") {
		t.Fatalf("jpeg output=%+v, want mozjpeg-q83", jpgOut)
	}
	assertMetricApprox(t, jpgOut, 0.005)
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.Pipeline != "cwebp-q83-m4" {
		t.Fatalf("webp output=%+v, want cwebp-q83-m4", webpOut)
	}
	assertMetricApprox(t, webpOut, 0.005)
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Status != "optimised" || avifOut.Pipeline != "avifenc-cq27-s6" {
		t.Fatalf("avif output=%+v, want avifenc-cq27-s6", avifOut)
	}
	assertMetricApprox(t, avifOut, 0.005)
	assertMetricCalls(t, h, "dssim", "ref.png", []string{
		"jpg-q73.png", "jpg-q83.png", "jpg-q78.png", "jpg-q80.png",
		"photo-q73-w.png", "photo-q83-w.png", "photo-q78-w.png", "photo-q80-w.png",
		"photo-cq27-a.png", "photo-cq35-a.png", "photo-cq31-a.png", "photo-cq29-a.png",
	})
}

// TestBlackBoxPerceptualExplicitDSSIMTarget: an explicit sub-1.0 -target
// is honoured when only dssim is present.
func TestBlackBoxPerceptualExplicitDSSIMTarget(t *testing.T) {
	t.Parallel()
	// -target 0.006: scores 0.005+(83-q)*0.0001 meet it iff q>=73;
	// AVIF scores meet it iff unified q>=17 (cq37).
	h := newHarness(t, allToolNamesExcluding("ssimulacra2")...)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)
	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("dssim", fakeCfg{ByOutput: metricByCandidate(dssimScoreJPEGWebP, dssimScoreAVIF)})
	sum := h.runOK("-perceptual", "-target", "0.006", src)
	jpgOut := findOutput(t, sum, "jpeg")
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg-q73") {
		t.Fatalf("dssim jpeg output=%+v, want mozjpeg-q73 at explicit target 0.006", jpgOut)
	}
	assertMetricApprox(t, jpgOut, 0.006)
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Pipeline != "cwebp-q73-m4" {
		t.Fatalf("dssim webp output=%+v, want cwebp-q73-m4 at explicit target 0.006", webpOut)
	}
	assertMetricApprox(t, webpOut, 0.006)
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Pipeline != "avifenc-cq37-s6" {
		t.Fatalf("dssim avif output=%+v, want avifenc-cq37-s6 at explicit target 0.006", avifOut)
	}
	assertMetricApprox(t, avifOut, 0.006)
}

// TestBlackBoxPerceptualExplicitSSIM2Target: an explicit SSIMULACRA2
// target is honoured when ssimulacra2 is present.
func TestBlackBoxPerceptualExplicitSSIM2Target(t *testing.T) {
	t.Parallel()
	// -target 79: scores q-1 meet it iff q>=80; AVIF scores q+52 meet
	// it iff unified q>=27.
	h2 := newHarness(t)
	src2 := h2.copyFixture("photo.jpg")
	srcSize2 := fixtureSize(t, src2)
	jpegPhotoFakes(h2, srcSize2)
	h2.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize2 / 5)}})
	h2.setFake("ssimulacra2", fakeCfg{ByOutput: metricByCandidate(
		func(q int) float64 { return float64(q - 1) },
		func(q int) float64 { return float64(q + 52) },
	)})
	sum2 := h2.runOK("-perceptual", "-target", "79", src2)
	jpgOut2 := findOutput(t, sum2, "jpeg")
	if jpgOut2.Metric != 79 || !strings.Contains(jpgOut2.Pipeline, "mozjpeg-q80") {
		t.Fatalf("ssim2 jpeg output=%+v, want mozjpeg-q80 with metric 79", jpgOut2)
	}
	webpOut2 := findOutput(t, sum2, "webp")
	if webpOut2.Metric != 79 || webpOut2.Pipeline != "cwebp-q80-m4" {
		t.Fatalf("ssim2 webp output=%+v, want cwebp-q80-m4 with metric 79", webpOut2)
	}
	avifOut2 := findOutput(t, sum2, "avif")
	if avifOut2.Metric != 79 || avifOut2.Pipeline != "avifenc-cq27-s6" {
		t.Fatalf("ssim2 avif output=%+v, want avifenc-cq27-s6 with metric 79", avifOut2)
	}
}

// TestBlackBoxPerceptualFallbackBestEvaluated: when no evaluated candidate
// meets the target (scores q/10, all below 82), the best evaluated
// candidate — the highest score reached, at the highest quality the
// search evaluated — is used for each lane.
func TestBlackBoxPerceptualFallbackBestEvaluated(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("ssimulacra2", fakeCfg{ByOutput: metricByCandidate(
		func(q int) float64 { return float64(q) / 10 },
		func(q int) float64 { return float64(q) / 10 },
	)})

	sum := h.runOK("-perceptual", src)
	jpgOut := findOutput(t, sum, "jpeg")
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg-q90") {
		t.Fatalf("jpeg output=%+v, want fallback mozjpeg-q90", jpgOut)
	}
	assertMetricApprox(t, jpgOut, 9)
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Pipeline != "cwebp-q90-m4" {
		t.Fatalf("webp output=%+v, want fallback cwebp-q90-m4", webpOut)
	}
	assertMetricApprox(t, webpOut, 9)
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Pipeline != "avifenc-cq13-s6" {
		t.Fatalf("avif output=%+v, want fallback avifenc-cq13-s6 (unified q41)", avifOut)
	}
	assertMetricApprox(t, avifOut, 4.1)
}

// TestBlackBoxPerceptualPhotographicPNGSearch: a Photographic PNG source
// receives photographic WebP/AVIF perceptual searches under -perceptual.
func TestBlackBoxPerceptualPhotographicPNGSearch(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photographic.png")

	h.setFake("pngquant", fakeCfg{Sequence: []fakeResult{{Exit: intp(99)}}})
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
	h.setFake("ssimulacra2", fakeCfg{ByOutput: metricByCandidate(
		func(q int) float64 { return float64(q - 1) },
		func(q int) float64 { return float64(q + 55) },
	)})

	sum := h.runOK("-perceptual", src)
	pngOut := findOutput(t, sum, "png")
	if pngOut.Status != "optimised" || pngOut.Metric != 0 {
		t.Fatalf("png output=%+v, want optimised without metric", pngOut)
	}
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Metric != 82 || webpOut.Pipeline != "cwebp-q83-m4" {
		t.Fatalf("webp output=%+v, want photographic cwebp-q83-m4 with metric 82", webpOut)
	}
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Metric != 82 || avifOut.Pipeline != "avifenc-cq27-s6" {
		t.Fatalf("avif output=%+v, want photographic avifenc-cq27-s6 with metric 82", avifOut)
	}
	assertNoFormatOutput(t, sum, "jpeg")
	// The reference is the PNG source itself; four calls per lane.
	assertMetricCalls(t, h, "ssimulacra2", "photographic.png", []string{
		"photo-q73-w.png", "photo-q83-w.png", "photo-q78-w.png", "photo-q80-w.png",
		"photo-cq27-a.png", "photo-cq35-a.png", "photo-cq31-a.png", "photo-cq29-a.png",
	})
}

// TestBlackBoxPerceptualMaxMode: -perceptual with -max reports mode
// perceptual+max and searches with the thorough presets (cwebp -m 6,
// avifenc -s 4, ect -9), landing on the same qualities as -perceptual
// alone under the scores of the SSIMULACRA2 search test.
func TestBlackBoxPerceptualMaxMode(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
	h.setFake("ssimulacra2", fakeCfg{ByOutput: metricByCandidate(
		func(q int) float64 { return float64(q - 1) },
		func(q int) float64 { return float64(q + 55) },
	)})

	sum := h.runOK("-perceptual", "-max", src)
	if sum.Mode != "perceptual+max" {
		t.Fatalf("mode=%q, want perceptual+max", sum.Mode)
	}
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Metric != 82 || !strings.Contains(jpgOut.Pipeline, "mozjpeg-q83+ect-9") {
		t.Fatalf("jpeg output=%+v, want mozjpeg-q83+ect-9 with metric 82", jpgOut)
	}
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Metric != 82 || webpOut.Pipeline != "cwebp-q83-m6" {
		t.Fatalf("webp output=%+v, want thorough cwebp-q83-m6 with metric 82", webpOut)
	}
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Metric != 82 || avifOut.Pipeline != "avifenc-cq27-s4" {
		t.Fatalf("avif output=%+v, want thorough avifenc-cq27-s4 with metric 82", avifOut)
	}
}

// TestBlackBoxPerceptualLeavesOtherLanesAlone: flat PNG, ICO, GIF and SVG
// outputs are unaffected by -perceptual — same pipelines as a default run
// and no metric tool is ever invoked.
func TestBlackBoxPerceptualLeavesOtherLanesAlone(t *testing.T) {
	t.Parallel()
	t.Run("flat PNG", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("flat.png")
		h.setFake("pngquant", fakeCfg{Sequence: []fakeResult{{Size: int64p(400)}, {Size: int64p(300)}}})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(250)}})
		h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
		h.setFake("cwebp", fakeCfg{ByOutput: map[string]fakeResult{
			"pq-lossless.webp": {Size: int64p(600)},
			"near.webp":        {Size: int64p(450)},
			"pure.webp":        {Size: int64p(550)},
		}})
		h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})

		sum := h.runOK("-perceptual", src)
		pngOut := findOutput(t, sum, "png")
		if pngOut.Metric != 0 || !strings.Contains(pngOut.Pipeline, "pngquant-nofs") {
			t.Fatalf("png output=%+v, want pngquant-nofs without metric", pngOut)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Metric != 0 || !strings.Contains(webpOut.Pipeline, "near-lossless") {
			t.Fatalf("webp output=%+v, want near-lossless without metric", webpOut)
		}
		assertNoMetricCalls(t, h)
	})

	t.Run("ICO", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("multi.ico")
		h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
		h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(150)}})
		h.setFake("icotool", fakeCfg{fakeResult: fakeResult{Size: int64p(400)}})
		h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})

		sum := h.runOK("-perceptual", src)
		icoOut := findOutput(t, sum, "ico")
		if icoOut.Pipeline != "ico-bmp-to-png+repack" || icoOut.Metric != 0 {
			t.Fatalf("ico output=%+v, want ico-bmp-to-png+repack without metric", icoOut)
		}
		assertNoMetricCalls(t, h)
	})

	t.Run("GIF", func(t *testing.T) {
		h := newHarness(t)
		src := filepath.Join(h.work, "anim.gif")
		data := make([]byte, 1000)
		copy(data, "GIF89a")
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(400)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
		h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})

		sum := h.runOK("-perceptual", src)
		gifOut := findOutput(t, sum, "gif")
		if gifOut.Pipeline != "gifsicle-O3-lossy30" || gifOut.Metric != 0 {
			t.Fatalf("gif output=%+v, want gifsicle-O3-lossy30 without metric", gifOut)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Pipeline != "gif2webp-mixed" || webpOut.Metric != 0 {
			t.Fatalf("webp output=%+v, want gif2webp-mixed without metric", webpOut)
		}
		assertNoMetricCalls(t, h)
	})

	t.Run("SVG", func(t *testing.T) {
		h := newHarness(t)
		src := h.copyFixture("image.svg")
		srcSize := fixtureSize(t, src)
		h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 2)}})
		h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})

		sum := h.runOK("-perceptual", src)
		svgOut := findOutput(t, sum, "svg")
		if svgOut.Pipeline != "svgo" || svgOut.Metric != 0 {
			t.Fatalf("svg output=%+v, want svgo without metric", svgOut)
		}
		assertNoMetricCalls(t, h)
	})
}

// TestBlackBoxPerceptualWithoutMetricToolsDegrades: with neither metric
// tool present, -perceptual completes without error using the fixed
// presets, names both missing tools in the manifest, and never attempts a
// perceptual candidate encode on the photographic-PNG lane.
func TestBlackBoxPerceptualWithoutMetricToolsDegrades(t *testing.T) {
	t.Parallel()
	names := allToolNamesExcluding("ssimulacra2", "dssim")
	assertBothMissing := func(sum Summary) {
		seen := map[string]bool{}
		for _, m := range sum.MissingNote {
			seen[m] = true
		}
		if !seen["ssimulacra2"] || !seen["dssim"] {
			t.Fatalf("missing_tools=%v, want ssimulacra2 and dssim listed", sum.MissingNote)
		}
	}

	h := newHarness(t, names...)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)
	jpegPhotoFakes(h, srcSize)
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})

	sum := h.runOK("-perceptual", src)
	if sum.Mode != "perceptual" {
		t.Fatalf("mode=%q, want perceptual", sum.Mode)
	}
	assertBothMissing(sum)
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Metric != 0 || !strings.Contains(jpgOut.Pipeline, "mozjpeg-q80") {
		t.Fatalf("jpeg output=%+v, want fixed mozjpeg-q80 without metric", jpgOut)
	}
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Metric != 0 || webpOut.Pipeline != "cwebp-q80-m4" {
		t.Fatalf("webp output=%+v, want fixed cwebp-q80-m4 without metric", webpOut)
	}
	avifOut := findOutput(t, sum, "avif")
	if avifOut.Metric != 0 || avifOut.Pipeline != "avifenc-cq24-s6" {
		t.Fatalf("avif output=%+v, want fixed avifenc-cq24-s6 without metric", avifOut)
	}

	// Photographic PNG lane: fixed presets only, one encode per encoder.
	h2 := newHarness(t, names...)
	src2 := h2.copyFixture("photographic.png")
	h2.setFake("pngquant", fakeCfg{Sequence: []fakeResult{{Exit: intp(99)}}})
	h2.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
	h2.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
	h2.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
	h2.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})

	sum2 := h2.runOK("-perceptual", src2)
	assertBothMissing(sum2)
	webpOut2 := findOutput(t, sum2, "webp")
	if webpOut2.Metric != 0 || webpOut2.Pipeline != "cwebp-q80-m4" {
		t.Fatalf("photographic webp output=%+v, want fixed cwebp-q80-m4 without metric", webpOut2)
	}
	avifOut2 := findOutput(t, sum2, "avif")
	if avifOut2.Metric != 0 || avifOut2.Pipeline != "avifenc-cq24-s6" {
		t.Fatalf("photographic avif output=%+v, want fixed avifenc-cq24-s6 without metric", avifOut2)
	}
	calls := map[string]int{}
	for _, line := range strings.Split(fakeLog(t, h2), "\n") {
		for _, tool := range []string{"cwebp", "avifenc"} {
			if strings.HasPrefix(line, tool+"\t") {
				calls[tool]++
			}
		}
	}
	for _, tool := range []string{"cwebp", "avifenc"} {
		if calls[tool] != 1 {
			t.Fatalf("%s calls=%d, want 1 fixed-preset encode (no perceptual candidate attempted)", tool, calls[tool])
		}
	}
}

func TestBlackBoxDoctorReportsCjpegSuitability(t *testing.T) {
	t.Parallel()
	doctorCjpeg := func(t *testing.T, h *harness) string {
		t.Helper()
		stdout, stderr, code := h.run("doctor")
		if code != 0 {
			t.Fatalf("doctor exit=%d stderr=%q", code, stderr)
		}
		var rep struct {
			CjpegSuitability string `json:"cjpeg_suitability"`
		}
		if err := json.Unmarshal(stdout, &rep); err != nil {
			t.Fatalf("doctor JSON: %v\nstdout=%s", err, stdout)
		}
		return rep.CjpegSuitability
	}

	// Default fake cjpeg accepts JPEG input: suitable (MozJPEG lane).
	h := newHarness(t)
	if got := doctorCjpeg(t, h); got != "suitable" {
		t.Fatalf("cjpeg_suitability=%q, want suitable", got)
	}

	// Fake cjpeg rejecting every invocation stands in for stock libjpeg
	// cjpeg, which cannot accept JPEG input.
	stockCjpeg(h)
	if got := doctorCjpeg(t, h); got != "stock" {
		t.Fatalf("cjpeg_suitability=%q, want stock", got)
	}

	// No cjpeg resolved at all.
	h2 := newHarness(t, "pngquant")
	if got := doctorCjpeg(t, h2); got != "missing" {
		t.Fatalf("cjpeg_suitability=%q, want missing", got)
	}
}

func TestBlackBoxJPEGStockCjpegFallsBackToLosslessRace(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	// Stock cjpeg: rejects the JPEG probe and every encode attempt.
	stockCjpeg(h)
	// Lossless race: jpegtran at 1000 bytes vs ect-9 rewrite at 800 bytes.
	h.setFake("jpegtran", fakeCfg{fakeResult: fakeResult{Size: int64p(1000)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(800)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 3)}})
	h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 4)}})

	sum := h.runOK(src)
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.BytesOut != 800 {
		t.Fatalf("jpeg output = %+v, want optimised at 800 bytes", jpgOut)
	}
	if jpgOut.Pipeline != "ect-9" {
		t.Fatalf("jpeg pipeline %q, want lossless race winner ect-9 (no mozjpeg)", jpgOut.Pipeline)
	}
	assertFileSize(t, jpgOut.Target, 800)
}

func TestBlackBoxLosslessPerceptualCombinationRejected(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	stdout, stderr, code := h.run("-lossless", "-perceptual", src)
	if code != 1 {
		t.Fatalf("exit=%d, want 1 (stdout=%s stderr=%q)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "-lossless") || !strings.Contains(stderr, "-perceptual") {
		t.Fatalf("stderr %q, want reason naming -lossless and -perceptual", stderr)
	}
	if strings.TrimSpace(string(stdout)) != "" {
		t.Fatalf("stdout %q, want empty on usage error", stdout)
	}
	if got := fixtureSize(t, src); got != srcSize {
		t.Fatalf("source mutated: %d -> %d", srcSize, got)
	}
	if _, err := os.Stat(filepath.Join(h.work, "optimised")); !os.IsNotExist(err) {
		t.Fatalf("rejected run created optimised dir (err=%v)", err)
	}
	entries, err := os.ReadDir(h.work)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "photo.jpg" {
		t.Fatalf("work dir entries=%v, want only photo.jpg (nothing written)", entries)
	}
	log, err := os.ReadFile(h.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 0 {
		t.Fatalf("fake tool log %q, want empty (no encoder ran)", log)
	}
}

func TestBlackBoxLosslessMaxAndPerceptualMaxModes(t *testing.T) {
	t.Parallel()
	// -lossless with -max keeps the lossless mode name and lane.
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)
	jpegPhotoFakes(h, srcSize)
	sum := h.runOK("-lossless", "-max", src)
	if sum.Mode != "lossless" {
		t.Fatalf("mode=%q, want lossless", sum.Mode)
	}
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Pipeline != "ect-9" {
		t.Fatalf("jpeg pipeline %q, want lossless ect-9 (no mozjpeg)", jpgOut.Pipeline)
	}

	// -perceptual with -max combines into perceptual+max.
	h2 := newHarness(t)
	src2 := h2.copyFixture("photo.jpg")
	srcSize2 := fixtureSize(t, src2)
	jpegPhotoFakes(h2, srcSize2)
	h2.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize2 / 5)}})
	h2.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})
	sum2 := h2.runOK("-perceptual", "-max", src2)
	if sum2.Mode != "perceptual+max" {
		t.Fatalf("mode=%q, want perceptual+max", sum2.Mode)
	}
	jpgOut2 := findOutput(t, sum2, "jpeg")
	if !strings.Contains(jpgOut2.Pipeline, "mozjpeg") {
		t.Fatalf("jpeg pipeline %q, want perceptual mozjpeg lane", jpgOut2.Pipeline)
	}
}

func TestBlackBoxLosslessAndDryRunJPEGSkipCjpegProbe(t *testing.T) {
	t.Parallel()
	cjpegCalls := func(t *testing.T, h *harness) []string {
		t.Helper()
		b, err := os.ReadFile(h.logPath)
		if err != nil {
			t.Fatal(err)
		}
		var calls []string
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "cjpeg\t") {
				calls = append(calls, line)
			}
		}
		return calls
	}

	// -lossless guarantees no lossy encoding step runs anywhere (spec
	// story 35), so the cjpeg probe must not run either.
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)
	jpegPhotoFakes(h, srcSize)
	sum := h.runOK("-lossless", src)
	if sum.Mode != "lossless" {
		t.Fatalf("mode=%q, want lossless", sum.Mode)
	}
	if jpgOut := findOutput(t, sum, "jpeg"); jpgOut.Pipeline != "ect-9" {
		t.Fatalf("jpeg pipeline %q, want lossless ect-9", jpgOut.Pipeline)
	}
	if calls := cjpegCalls(t, h); len(calls) != 0 {
		t.Fatalf("cjpeg invoked under -lossless: %v, want no probe or encode", calls)
	}

	// -dry-run reports planned outputs without encoding at all.
	h2 := newHarness(t)
	src2 := h2.copyFixture("photo.jpg")
	h2.runOK("-dry-run", src2)
	if calls := cjpegCalls(t, h2); len(calls) != 0 {
		t.Fatalf("cjpeg invoked under -dry-run: %v, want no probe or encode", calls)
	}
}

func TestBlackBoxHelpDocumentsCombinationAndCjpegSuitability(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, stderr, code := h.run("-h")
	if code != 0 {
		t.Fatalf("help exit=%d stderr=%q", code, stderr)
	}
	for _, want := range []string{"-lossless", "-perceptual", "cannot be combined", "cjpeg", "stock", "suitable"} {
		if !strings.Contains(stderr, want) {
			t.Fatalf("help stderr missing %q:\n%s", want, stderr)
		}
	}
}

func TestBlackBoxHelpMatchesSkillDefinition(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	_, stderr, code := h.run("-h")
	if code != 0 {
		t.Fatalf("help exit=%d stderr=%q", code, stderr)
	}
	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		return string(data)
	}
	skillDir := filepath.Join("skills", "picrunch")
	skillPath := filepath.Join(skillDir, "SKILL.md")
	skill := read(skillPath)
	readme := read("README.md")

	refPaths, err := filepath.Glob(filepath.Join(skillDir, "references", "*.md"))
	if err != nil {
		t.Fatalf("glob references: %v", err)
	}
	var skillAndRefs strings.Builder
	skillAndRefs.WriteString(skill)
	for _, p := range refPaths {
		skillAndRefs.WriteByte('\n')
		skillAndRefs.WriteString(read(p))
	}
	skillAll := skillAndRefs.String()

	refLinkRE := regexp.MustCompile(`references/[A-Za-z0-9._-]+\.md`)
	seenRefs := map[string]bool{}
	for _, rel := range refLinkRE.FindAllString(skill, -1) {
		if seenRefs[rel] {
			continue
		}
		seenRefs[rel] = true
		if _, err := os.Stat(filepath.Join(skillDir, filepath.FromSlash(rel))); err != nil {
			t.Errorf("%s references missing file %s: %v", skillPath, rel, err)
		}
	}

	readmeLinkRE := regexp.MustCompile(`\]\(([^)#\s]+\.md)(?:#[^)\s]*)?\)`)
	for _, m := range readmeLinkRE.FindAllStringSubmatch(readme, -1) {
		target := m[1]
		if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
			continue
		}
		if _, err := os.Stat(filepath.FromSlash(target)); err != nil {
			t.Errorf("README.md references missing file %s: %v", target, err)
		}
	}

	// Exact token boundaries: -max must not be satisfied by -max-width.
	mentions := func(text, token string) bool {
		re := regexp.MustCompile(`(^|[^a-z0-9_-])` + regexp.QuoteMeta(token) + `($|[^a-z0-9_-])`)
		return re.MatchString(text)
	}

	for _, line := range []string{"0  success", "1  usage or fatal error", "2  partial failure"} {
		if !strings.Contains(stderr, line) {
			t.Errorf("help does not document exit code %q", line)
		}
		if !strings.Contains(skill, line) {
			t.Errorf("%s does not document exit code %q", skillPath, line)
		}
	}

	flagRE := regexp.MustCompile(`(?m)^  (-[a-z][a-z-]*)(?: |$)`)
	flags := flagRE.FindAllStringSubmatch(stderr, -1)
	if len(flags) == 0 {
		t.Fatalf("no flags found in help:\n%s", stderr)
	}
	for _, m := range flags {
		if !mentions(skill, m[1]) {
			t.Errorf("%s does not document help flag %s", skillPath, m[1])
		}
	}
	skillFlagRE := regexp.MustCompile("`(-[a-z][a-z-]*)`")
	for _, m := range skillFlagRE.FindAllStringSubmatch(skill, -1) {
		if !strings.Contains(stderr, m[1]) {
			t.Errorf("%s documents unknown flag %s", skillPath, m[1])
		}
	}

	subRE := regexp.MustCompile(`(?m)^  picrunch ([a-z]+)(?:[ \t]|$)`)
	subs := subRE.FindAllStringSubmatch(stderr, -1)
	if len(subs) == 0 {
		t.Fatalf("no subcommands found in help:\n%s", stderr)
	}
	for _, m := range subs {
		if !mentions(skill, m[1]) {
			t.Errorf("%s does not document subcommand %s", skillPath, m[1])
		}
	}

	for _, tool := range catalogueOrder {
		if !mentions(skillAll, tool) {
			t.Errorf("%s (or references/*.md) does not document tool %s", skillPath, tool)
		}
		if !mentions(readme, tool) {
			t.Errorf("README.md does not document tool %s", tool)
		}
	}

	entries, err := os.ReadDir(skillDir)
	if err != nil {
		t.Fatalf("read %s: %v", skillDir, err)
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "picrunch-") || strings.HasSuffix(name, ".exe") || name == "checksums.txt" {
			t.Errorf("%s must not contain committed binary or checksum manifest: %s", skillDir, name)
		}
	}
}

func TestBlackBoxDryRunWritesNothing(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("flat.png")

	sum := h.runOK("-dry-run", src)
	out := findOutput(t, sum, "png")
	if out.Status != "dry-run" {
		t.Fatalf("output = %+v, want dry-run", out)
	}
	if _, err := os.Stat(filepath.Join(h.work, "optimised")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created optimised dir (err=%v)", err)
	}
	entries, err := os.ReadDir(h.work)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "flat.png" {
		t.Fatalf("dry-run work dir entries=%v, want only flat.png", entries)
	}
}

func fixtureStatSize(t *testing.T, name string) int64 {
	t.Helper()
	st, err := os.Stat(filepath.Join("testdata", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

// TestBlackBoxPNGWebPVariantCommitRules: the quantised-PNG WebP Variant is
// written only when strictly smaller than the source; equal/larger are
// reported skipped with zero bytes written and no file.
func TestBlackBoxPNGWebPVariantCommitRules(t *testing.T) {
	t.Parallel()
	srcSize := fixtureStatSize(t, "flat.png")
	cases := []struct {
		name       string
		webpSize   int64
		wantStatus string
		wantBytes  int64
	}{
		{"smaller", 450, "optimised", 450},
		{"equal", srcSize, "skipped", 0},
		{"larger", srcSize + 100, "skipped", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := h.copyFixture("flat.png")
			h.setFake("pngquant", fakeCfg{Sequence: []fakeResult{
				{Size: int64p(400)},
				{Size: int64p(300)},
			}})
			h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(250)}})
			h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
			h.setFake("cwebp", fakeCfg{ByOutput: map[string]fakeResult{
				"pq-lossless.webp": {Size: int64p(tc.webpSize)},
				"near.webp":        {Size: int64p(tc.webpSize)},
				"pure.webp":        {Size: int64p(tc.webpSize)},
			}})

			sum := h.runOK(src)
			pngOut := findOutput(t, sum, "png")
			if pngOut.Status != "optimised" || pngOut.BytesOut != 200 {
				t.Fatalf("png output = %+v, want optimised at 200 bytes", pngOut)
			}
			webpOut := findOutput(t, sum, "webp")
			if webpOut.Status != tc.wantStatus || webpOut.BytesOut != tc.wantBytes {
				t.Fatalf("webp output = %+v, want %s at %d bytes", webpOut, tc.wantStatus, tc.wantBytes)
			}
			if tc.wantStatus == "optimised" {
				assertFileSize(t, webpOut.Target, tc.webpSize)
			} else {
				assertAbsent(t, webpOut.Target)
			}
			if sum.BytesOut != 200+tc.wantBytes {
				t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, 200+tc.wantBytes)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxLosslessPNGWebPVariantCommitRules: the -lossless mode WebP
// Variant follows the same strictly-smaller rule.
func TestBlackBoxLosslessPNGWebPVariantCommitRules(t *testing.T) {
	t.Parallel()
	srcSize := fixtureStatSize(t, "flat.png")
	cases := []struct {
		name       string
		webpSize   int64
		wantStatus string
		wantBytes  int64
	}{
		{"smaller", 450, "optimised", 450},
		{"equal", srcSize, "skipped", 0},
		{"larger", srcSize + 100, "skipped", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var names []string
			for _, name := range allToolNames() {
				if name != "cjxl" {
					names = append(names, name)
				}
			}
			h := newHarness(t, names...)
			src := h.copyFixture("flat.png")
			h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(600)}})
			h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(700)}})
			h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.webpSize)}})

			sum := h.runOK("-lossless", src)
			pngOut := findOutput(t, sum, "png")
			if pngOut.Status != "optimised" || pngOut.BytesOut != 600 {
				t.Fatalf("png output = %+v, want optimised at 600 bytes", pngOut)
			}
			webpOut := findOutput(t, sum, "webp")
			if webpOut.Status != tc.wantStatus || webpOut.BytesOut != tc.wantBytes {
				t.Fatalf("webp output = %+v, want %s at %d bytes", webpOut, tc.wantStatus, tc.wantBytes)
			}
			if tc.wantStatus == "optimised" {
				assertFileSize(t, webpOut.Target, tc.webpSize)
			} else {
				assertAbsent(t, webpOut.Target)
			}
			if sum.BytesOut != 600+tc.wantBytes {
				t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, 600+tc.wantBytes)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxSameFormatSkipCopyAndInPlace: a same-format candidate equal
// to or larger than the source is skipped; separate-output mode copies the
// original at source size (counted in the total), in-place mode leaves the
// original untouched. The smaller WebP Variant still commits either way.
func TestBlackBoxSameFormatSkipCopyAndInPlace(t *testing.T) {
	t.Parallel()
	srcSize := fixtureStatSize(t, "flat.png")

	setup := func(t *testing.T, candSize int64) (*harness, string, []byte) {
		t.Helper()
		h := newHarness(t)
		src := h.copyFixture("flat.png")
		orig, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		h.setFake("pngquant", fakeCfg{Sequence: []fakeResult{
			{Size: int64p(candSize)},
			{Size: int64p(candSize)},
		}})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(candSize)}})
		h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(candSize + 100)}})
		h.setFake("cwebp", fakeCfg{ByOutput: map[string]fakeResult{
			"pq-lossless.webp": {Size: int64p(450)},
			"near.webp":        {Size: int64p(450)},
			"pure.webp":        {Size: int64p(450)},
		}})
		return h, src, orig
	}

	for _, tc := range []struct {
		name     string
		candSize int64
	}{
		{"equal separate", srcSize},
		{"larger separate", srcSize + 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, src, orig := setup(t, tc.candSize)
			sum := h.runOK(src)
			pngOut := findOutput(t, sum, "png")
			if pngOut.Status != "skipped" || pngOut.BytesOut != srcSize {
				t.Fatalf("png output = %+v, want skipped at source size %d", pngOut, srcSize)
			}
			got, err := os.ReadFile(pngOut.Target)
			if err != nil {
				t.Fatalf("skipped copy missing: %v", err)
			}
			if !bytes.Equal(got, orig) {
				t.Fatalf("skipped copy contents differ from source (%d vs %d bytes)", len(got), len(orig))
			}
			webpOut := findOutput(t, sum, "webp")
			if webpOut.Status != "optimised" || webpOut.BytesOut != 450 {
				t.Fatalf("webp output = %+v, want optimised at 450 bytes", webpOut)
			}
			if sum.BytesOut != srcSize+450 {
				t.Fatalf("bytes_out_total=%d, want %d (skipped copy + variant)", sum.BytesOut, srcSize+450)
			}
			assertTotalIsSum(t, sum)
		})
	}

	for _, tc := range []struct {
		name     string
		candSize int64
	}{
		{"equal in-place", srcSize},
		{"larger in-place", srcSize + 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, src, orig := setup(t, tc.candSize)
			sum := h.runOK("-in-place", src)
			pngOut := findOutput(t, sum, "png")
			// Nothing is written for an in-place skip, so zero bytes count.
			if pngOut.Status != "skipped" || pngOut.BytesOut != 0 {
				t.Fatalf("png output = %+v, want skipped at 0 bytes", pngOut)
			}
			got, err := os.ReadFile(src)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, orig) {
				t.Fatalf("in-place original mutated on skip (%d vs %d bytes)", len(got), len(orig))
			}
			webpOut := findOutput(t, sum, "webp")
			if webpOut.Status != "optimised" || webpOut.BytesOut != 450 {
				t.Fatalf("webp output = %+v, want optimised at 450 bytes", webpOut)
			}
			assertFileSize(t, webpOut.Target, 450)
			if sum.BytesOut != 450 {
				t.Fatalf("bytes_out_total=%d, want 450 (variant only; in-place skip writes nothing)", sum.BytesOut)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxGIFWebPVariantCommitRules: the GIF WebP Variant is written
// only when strictly smaller than the source; equal/larger are reported
// skipped (not silently omitted) with zero bytes written and no file.
func TestBlackBoxGIFWebPVariantCommitRules(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		webpSize   int64
		wantStatus string
		wantBytes  int64
	}{
		{"smaller", 300, "optimised", 300},
		{"equal", 1000, "skipped", 0},
		{"larger", 1100, "skipped", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := filepath.Join(h.work, "anim.gif")
			data := make([]byte, 1000)
			copy(data, "GIF89a")
			if err := os.WriteFile(src, data, 0o644); err != nil {
				t.Fatal(err)
			}
			h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(400)}})
			h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.webpSize)}})

			sum := h.runOK(src)
			gifOut := findOutput(t, sum, "gif")
			if gifOut.Status != "optimised" || gifOut.BytesOut != 400 {
				t.Fatalf("gif output = %+v, want optimised at 400 bytes", gifOut)
			}
			webpOut := findOutput(t, sum, "webp")
			if webpOut.Status != tc.wantStatus || webpOut.BytesOut != tc.wantBytes {
				t.Fatalf("webp output = %+v, want %s at %d bytes", webpOut, tc.wantStatus, tc.wantBytes)
			}
			if tc.wantStatus == "optimised" {
				assertFileSize(t, webpOut.Target, tc.webpSize)
			} else {
				assertAbsent(t, webpOut.Target)
			}
			if sum.BytesOut != 400+tc.wantBytes {
				t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, 400+tc.wantBytes)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

func TestBlackBoxGifFlags(t *testing.T) {
	t.Parallel()
	makeGIF := func(t *testing.T, h *harness) string {
		t.Helper()
		src := filepath.Join(h.work, "anim.gif")
		data := make([]byte, 1000)
		copy(data, "GIF89a")
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(400)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
		return src
	}

	cases := []struct {
		name     string
		flags    []string
		wantPipe string
		wantArgs []string
		noArgs   []string
	}{
		{
			name:     "custom lossy and colors",
			flags:    []string{"-gif-lossy", "80", "-gif-colors", "128"},
			wantPipe: "gifsicle-O3-lossy80-c128",
			wantArgs: []string{"--lossy=80", "--colors\t128"},
		},
		{
			name:     "lossy disabled",
			flags:    []string{"-gif-lossy", "0"},
			wantPipe: "gifsicle-O3",
			noArgs:   []string{"--lossy", "--colors"},
		},
		{
			name:     "colors only with lossy disabled",
			flags:    []string{"-gif-lossy", "0", "-gif-colors", "64"},
			wantPipe: "gifsicle-O3-c64",
			wantArgs: []string{"--colors\t64"},
			noArgs:   []string{"--lossy"},
		},
		{
			name:     "lossless alone ignores default lossy",
			flags:    []string{"-lossless"},
			wantPipe: "gifsicle-O3",
			noArgs:   []string{"--lossy", "--colors"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			src := makeGIF(t, h)
			sum := h.runOK(append(tc.flags, src)...)
			gifOut := findOutput(t, sum, "gif")
			if gifOut.Pipeline != tc.wantPipe {
				t.Fatalf("pipeline=%q, want %q", gifOut.Pipeline, tc.wantPipe)
			}
			log := fakeLog(t, h)
			for _, want := range tc.wantArgs {
				if !strings.Contains(log, want) {
					t.Fatalf("fake log missing %q:\n%s", want, log)
				}
			}
			for _, bad := range tc.noArgs {
				if strings.Contains(log, bad) {
					t.Fatalf("fake log unexpectedly contains %q:\n%s", bad, log)
				}
			}
		})
	}

	errCases := []struct {
		name  string
		flags []string
		want  string
	}{
		{"negative lossy", []string{"-gif-lossy", "-1"}, "-gif-lossy must be >= 0"},
		{"colors too low", []string{"-gif-colors", "1"}, "-gif-colors must be 0"},
		{"colors too high", []string{"-gif-colors", "257"}, "-gif-colors must be 0"},
		{"lossless with lossy", []string{"-lossless", "-gif-lossy", "80"}, "cannot be combined"},
		{"lossless with colors", []string{"-lossless", "-gif-colors", "128"}, "cannot be combined"},
	}
	for _, tc := range errCases {
		t.Run("error/"+tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			src := makeGIF(t, h)
			_, stderr, code := h.run(append(tc.flags, src)...)
			if code != 1 {
				t.Fatalf("exit=%d, want 1; stderr=%q", code, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr=%q, want substring %q", stderr, tc.want)
			}
		})
	}
}

func TestBlackBoxGifVideoFlagValidation(t *testing.T) {
	t.Parallel()
	writeGIF := func(h *harness) string {
		src := filepath.Join(h.work, "anim.gif")
		data := make([]byte, 1000)
		copy(data, "GIF89a")
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(400)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
		return src
	}

	errCases := []struct {
		name  string
		flags []string
		want  string
	}{
		{"invalid value", []string{"-gif-video=avi"}, "-gif-video"},
		{"lossless with mp4", []string{"-lossless", "-gif-video=mp4"}, "cannot be combined"},
		{"lossless with webm", []string{"-lossless", "-gif-video=webm"}, "cannot be combined"},
		{"lossless with both", []string{"-lossless", "-gif-video=both"}, "cannot be combined"},
	}
	for _, tc := range errCases {
		t.Run("error/"+tc.name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			src := writeGIF(h)
			_, stderr, code := h.run(append(tc.flags, src)...)
			if code != 1 {
				t.Fatalf("exit=%d, want 1; stderr=%q", code, stderr)
			}
			if !strings.Contains(stderr, tc.want) {
				t.Fatalf("stderr=%q, want substring %q", stderr, tc.want)
			}
		})
	}

	t.Run("missing ffmpeg continues and reports missing_tools", func(t *testing.T) {
		t.Parallel()
		var tools []string
		for _, name := range allToolNames() {
			if name != "ffmpeg" {
				tools = append(tools, name)
			}
		}
		h := newHarness(t, tools...)
		src := writeGIF(h)
		sum := h.runOK("-gif-video=both", src)
		foundMissing := false
		for _, m := range sum.MissingNote {
			if m == "ffmpeg" {
				foundMissing = true
				break
			}
		}
		if !foundMissing {
			t.Fatalf("missing_tools=%v, want ffmpeg", sum.MissingNote)
		}
		if gifOut := findOutput(t, sum, "gif"); gifOut.Status != "optimised" {
			t.Fatalf("gif output=%+v, want optimised", gifOut)
		}
		if webpOut := findOutput(t, sum, "webp"); webpOut.Status != "optimised" {
			t.Fatalf("webp output=%+v, want optimised", webpOut)
		}
		for _, item := range sum.Items {
			for _, o := range item.Outputs {
				if o.Format == "mp4" || o.Format == "webm" {
					t.Fatalf("unexpected video output without ffmpeg: %+v", o)
				}
			}
		}
	})
}

func writeTestGIF(t *testing.T, path string, width, height, frames int, transparent, unusedAlpha, deltaOpaque bool, padTo int) int64 {
	t.Helper()
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	trans := color.RGBA{}
	fill := func(pal color.Palette, idx uint8) *image.Paletted {
		img := image.NewPaletted(image.Rect(0, 0, width, height), pal)
		for i := range img.Pix {
			img.Pix[i] = idx
		}
		return img
	}
	g := &gif.GIF{Config: image.Config{Width: width, Height: height}}
	for i := 0; i < frames; i++ {
		var img *image.Paletted
		switch {
		case transparent && i == 0:
			img = fill(color.Palette{trans, red}, 1)
			img.SetColorIndex(0, 0, 0)
		case deltaOpaque && i > 0:
			img = fill(color.Palette{trans, blue}, 0)
			img.SetColorIndex(0, 0, 1)
		case unusedAlpha:
			img = fill(color.Palette{trans, red, blue}, uint8(1+(i%2)))
		default:
			img = fill(color.Palette{red, blue}, uint8(i%2))
		}
		g.Image = append(g.Image, img)
		g.Delay = append(g.Delay, 10)
		g.Disposal = append(g.Disposal, gif.DisposalNone)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatalf("encode gif %s: %v", path, err)
	}
	if buf.Len() < padTo {
		// Pad inside a GIF comment extension before the 0x3b trailer so the file remains valid.
		raw := buf.Bytes()
		if len(raw) > 0 && raw[len(raw)-1] == 0x3b {
			rem := padTo - len(raw)
			padded := append([]byte(nil), raw[:len(raw)-1]...)
			if rem >= 3 {
				padded = append(padded, 0x21, 0xfe)
				rem -= 2
				for rem > 1 {
					chunk := min(rem-1, 255)
					padded = append(padded, byte(chunk))
					padded = append(padded, make([]byte, chunk)...)
					rem -= chunk + 1
				}
				padded = append(padded, 0x00)
			}
			padded = append(padded, 0x3b)
			raw = padded
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return int64(len(raw))
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return int64(buf.Len())
}

func TestBlackBoxGifVideo(t *testing.T) {
	t.Parallel()

	ffmpegLines := func(t *testing.T, h *harness) []string {
		t.Helper()
		var out []string
		for _, line := range strings.Split(fakeLog(t, h), "\n") {
			if strings.HasPrefix(line, "ffmpeg\t") {
				out = append(out, line)
			}
		}
		return out
	}

	assertNoOutput := func(t *testing.T, sum Summary, format string) {
		t.Helper()
		for _, item := range sum.Items {
			for _, o := range item.Outputs {
				if o.Format == format {
					t.Fatalf("unexpected %s output: %+v", format, o)
				}
			}
		}
	}

	t.Run("default modes and flags", func(t *testing.T) {
		t.Parallel()
		for _, mode := range []string{"mp4", "webm", "both"} {
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				src := filepath.Join(h.work, "anim.gif")
				srcSize := writeTestGIF(t, src, 12, 8, 2, false, false, false, 1000)
				h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(800)}})
				h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(700)}})
				h.setFake("ffmpeg", fakeCfg{
					ByOutput: map[string]fakeResult{
						"video.mp4":  {Size: int64p(400)},
						"video.webm": {Size: int64p(300)},
					},
				})
				sum := h.runOK("-gif-video="+mode, src)
				lines := ffmpegLines(t, h)
				if mode == "mp4" || mode == "both" {
					mp4 := findOutput(t, sum, "mp4")
					if mp4.Status != "optimised" || mp4.Pipeline != "ffmpeg-h264-crf24" || mp4.BytesOut != 400 {
						t.Fatalf("mp4=%+v", mp4)
					}
					if mp4.SavedPct != savedPct(srcSize, 400) {
						t.Fatalf("mp4 saved_pct=%v, want %v", mp4.SavedPct, savedPct(srcSize, 400))
					}
					assertFileSize(t, mp4.Target, 400)
				} else {
					assertNoOutput(t, sum, "mp4")
				}
				if mode == "webm" || mode == "both" {
					webm := findOutput(t, sum, "webm")
					if webm.Status != "optimised" || webm.Pipeline != "ffmpeg-vp9-crf32" || webm.BytesOut != 300 {
						t.Fatalf("webm=%+v", webm)
					}
					assertFileSize(t, webm.Target, 300)
				} else {
					assertNoOutput(t, sum, "webm")
				}
				assertTotalIsSum(t, sum)
				joined := strings.Join(lines, "\n")
				for _, want := range []string{"-v\terror\t-y\t-i\t", "-an\t-sn\t-dn", "-fps_mode\tpassthrough", fmt.Sprintf("-threads\t%d", sum.EncThreads)} {
					if !strings.Contains(joined, want) {
						t.Fatalf("ffmpeg log missing %q:\n%s", want, joined)
					}
				}
				if strings.Contains(joined, "\t-vf\t") {
					t.Fatalf("even-dimension GIF must not pass -vf:\n%s", joined)
				}
				if mode == "mp4" || mode == "both" {
					for _, want := range []string{"-c:v\tlibx264", "-pix_fmt\tyuv420p", "-crf\t24", "-preset\tmedium", "-movflags\t+faststart"} {
						if !strings.Contains(joined, want) {
							t.Fatalf("mp4 ffmpeg log missing %q:\n%s", want, joined)
						}
					}
				}
				if mode == "webm" || mode == "both" {
					for _, want := range []string{"-c:v\tlibvpx-vp9", "-b:v\t0", "-crf\t32", "-pix_fmt\tyuv420p", "-row-mt\t1", "-cpu-used\t2"} {
						if !strings.Contains(joined, want) {
							t.Fatalf("webm ffmpeg log missing %q:\n%s", want, joined)
						}
					}
				}
			})
		}
	})

	t.Run("strictly smaller skip when candidate >= source", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		src := filepath.Join(h.work, "anim.gif")
		srcSize := writeTestGIF(t, src, 12, 8, 2, false, false, false, 1000)
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("ffmpeg", fakeCfg{
			ByOutput: map[string]fakeResult{
				"video.mp4":  {Size: int64p(srcSize)},
				"video.webm": {Size: int64p(srcSize + 50)},
			},
		})
		sum := h.runOK("-gif-video=both", src)
		mp4 := findOutput(t, sum, "mp4")
		if mp4.Status != "skipped" || mp4.BytesOut != 0 {
			t.Fatalf("mp4=%+v, want skipped/0", mp4)
		}
		assertAbsent(t, mp4.Target)
		webm := findOutput(t, sum, "webm")
		if webm.Status != "skipped-larger-than-mp4" || webm.BytesOut != 0 {
			t.Fatalf("webm=%+v, want skipped-larger-than-mp4/0", webm)
		}
		assertAbsent(t, webm.Target)
		assertTotalIsSum(t, sum)
	})

	t.Run("both WebM vs MP4 commit rules", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			mp4Size   int64
			mp4Exit   int
			webmSize  int64
			wantMP4   string
			wantWebM  string
			wantWebMB int64
			wantNoMP4 bool
		}{
			{"webm smaller than mp4", 500, 0, 300, "optimised", "optimised", 300, false},
			{"webm equal to mp4", 400, 0, 400, "optimised", "skipped-larger-than-mp4", 0, false},
			{"webm larger than mp4", 350, 0, 450, "optimised", "skipped-larger-than-mp4", 0, false},
			{"mp4 fails webm evaluated against source", 0, 1, 600, "", "optimised", 600, true},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				src := filepath.Join(h.work, "anim.gif")
				writeTestGIF(t, src, 12, 8, 2, false, false, false, 1000)
				h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
				h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
				mp4Res := fakeResult{Size: int64p(tc.mp4Size)}
				if tc.mp4Exit != 0 {
					mp4Res = fakeResult{Exit: intp(tc.mp4Exit)}
				}
				h.setFake("ffmpeg", fakeCfg{
					ByOutput: map[string]fakeResult{
						"video.mp4":  mp4Res,
						"video.webm": {Size: int64p(tc.webmSize)},
					},
				})
				sum := h.runOK("-gif-video=both", src)
				if tc.wantNoMP4 {
					assertNoOutput(t, sum, "mp4")
				} else {
					mp4 := findOutput(t, sum, "mp4")
					if mp4.Status != tc.wantMP4 {
						t.Fatalf("mp4=%+v, want %s", mp4, tc.wantMP4)
					}
				}
				webm := findOutput(t, sum, "webm")
				if webm.Status != tc.wantWebM || webm.BytesOut != tc.wantWebMB {
					t.Fatalf("webm=%+v, want %s/%d", webm, tc.wantWebM, tc.wantWebMB)
				}
				if tc.wantWebM == "optimised" {
					assertFileSize(t, webm.Target, tc.wantWebMB)
				} else {
					assertAbsent(t, webm.Target)
				}
				assertTotalIsSum(t, sum)
			})
		}
	})

	t.Run("max mode uses slow x264 and 2-pass VP9", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		src := filepath.Join(h.work, "anim.gif")
		writeTestGIF(t, src, 12, 8, 2, false, false, false, 1000)
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("ffmpeg", fakeCfg{
			ByOutput: map[string]fakeResult{
				"video.mp4":  {Size: int64p(400)},
				"video.webm": {Size: int64p(300)},
			},
		})
		sum := h.runOK("-max", "-gif-video=both", src)
		mp4 := findOutput(t, sum, "mp4")
		if mp4.Pipeline != "ffmpeg-h264-crf24-slow" {
			t.Fatalf("mp4 pipeline=%q", mp4.Pipeline)
		}
		webm := findOutput(t, sum, "webm")
		if webm.Pipeline != "ffmpeg-vp9-crf32-2pass" {
			t.Fatalf("webm pipeline=%q", webm.Pipeline)
		}
		lines := ffmpegLines(t, h)
		if len(lines) != 3 {
			t.Fatalf("got %d ffmpeg calls, want 3 (mp4 + vp9 pass1 + vp9 pass2):\n%s", len(lines), strings.Join(lines, "\n"))
		}
		if !strings.Contains(lines[0], "-preset\tslow") {
			t.Fatalf("mp4 missing -preset slow: %s", lines[0])
		}
		if !strings.Contains(lines[1], "-pass\t1\t-passlogfile\t") || !strings.Contains(lines[1], "-f\tnull\t"+os.DevNull) || !strings.Contains(lines[1], "-cpu-used\t1") {
			t.Fatalf("vp9 pass1 bad args: %s", lines[1])
		}
		if !strings.Contains(lines[2], "-pass\t2\t-passlogfile\t") || !strings.Contains(lines[2], "-cpu-used\t1") {
			t.Fatalf("vp9 pass2 bad args: %s", lines[2])
		}
		// Ensure passlogfile lives inside the staging dir beside destination.
		outDir := filepath.Join(h.work, "optimised")
		if !strings.Contains(lines[1], filepath.Join(outDir, ".picrunch-")) {
			t.Fatalf("vp9 passlogfile not in staging dir %s: %s", outDir, lines[1])
		}
	})

	t.Run("max mode VP9 pass 1 failure skips pass 2", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		src := filepath.Join(h.work, "anim.gif")
		writeTestGIF(t, src, 12, 8, 2, false, false, false, 1000)
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("ffmpeg", fakeCfg{
			ByOutput: map[string]fakeResult{
				"video.mp4":               {Size: int64p(400)},
				filepath.Base(os.DevNull): {Exit: intp(1)},
				"video.webm":              {Size: int64p(300)},
			},
		})
		sum := h.runOK("-max", "-gif-video=both", src)
		mp4 := findOutput(t, sum, "mp4")
		if mp4.Status != "optimised" {
			t.Fatalf("mp4=%+v, want optimised", mp4)
		}
		assertNoOutput(t, sum, "webm")
		if lines := ffmpegLines(t, h); len(lines) != 2 {
			t.Fatalf("got %d ffmpeg calls, want 2 (mp4 + failed pass1):\n%s", len(lines), strings.Join(lines, "\n"))
		}
	})

	t.Run("preflight skips and opaque edge cases", func(t *testing.T) {
		t.Parallel()
		skipCases := []struct {
			name   string
			create func(p string)
		}{
			{"single frame", func(p string) { writeTestGIF(t, p, 12, 8, 1, false, false, false, 1000) }},
			{"transparent", func(p string) { writeTestGIF(t, p, 12, 8, 2, true, false, false, 1000) }},
			{"1x1 animated", func(p string) { writeTestGIF(t, p, 1, 1, 2, false, false, false, 200) }},
			{"corrupt", func(p string) {
				if err := os.WriteFile(p, []byte("not a gif"), 0o644); err != nil {
					t.Fatal(err)
				}
			}},
		}
		for _, tc := range skipCases {
			t.Run("skip/"+tc.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				src := filepath.Join(h.work, "anim.gif")
				tc.create(src)
				h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(100)}})
				h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(100)}})
				sum := h.runOK("-gif-video=both", src)
				assertNoOutput(t, sum, "mp4")
				assertNoOutput(t, sum, "webm")
				if lines := ffmpegLines(t, h); len(lines) != 0 {
					t.Fatalf("expected 0 ffmpeg calls, got:\n%s", strings.Join(lines, "\n"))
				}
			})
		}

		for _, tc := range []struct {
			name        string
			unusedAlpha bool
			deltaOpaque bool
		}{
			{"unused transparent palette entry", true, false},
			{"delta-compressed opaque", false, true},
		} {
			t.Run("encode/"+tc.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t)
				src := filepath.Join(h.work, "anim.gif")
				writeTestGIF(t, src, 12, 8, 2, false, tc.unusedAlpha, tc.deltaOpaque, 1000)
				h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
				h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
				h.setFake("ffmpeg", fakeCfg{
					ByOutput: map[string]fakeResult{
						"video.mp4":  {Size: int64p(400)},
						"video.webm": {Size: int64p(300)},
					},
				})
				sum := h.runOK("-gif-video=both", src)
				if mp4 := findOutput(t, sum, "mp4"); mp4.Status != "optimised" {
					t.Fatalf("mp4=%+v", mp4)
				}
				if webm := findOutput(t, sum, "webm"); webm.Status != "optimised" {
					t.Fatalf("webm=%+v", webm)
				}
			})
		}
	})

	t.Run("odd dimensions crop consistently on MP4 and WebM", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		src := filepath.Join(h.work, "odd.gif")
		writeTestGIF(t, src, 11, 7, 2, false, false, false, 1000)
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("ffmpeg", fakeCfg{
			ByOutput: map[string]fakeResult{
				"video.mp4":  {Size: int64p(400)},
				"video.webm": {Size: int64p(300)},
			},
		})
		h.runOK("-gif-video=both", src)
		lines := ffmpegLines(t, h)
		if len(lines) != 2 {
			t.Fatalf("got %d ffmpeg calls, want 2", len(lines))
		}
		const wantCrop = "-vf\t" + `crop=iw-mod(iw\,2):ih-mod(ih\,2):0:0`
		for i, line := range lines {
			if !strings.Contains(line, wantCrop) {
				t.Fatalf("ffmpeg call %d missing %q:\n%s", i, wantCrop, line)
			}
		}
	})

	t.Run("default without gif-video never invokes ffmpeg", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t)
		src := filepath.Join(h.work, "anim.gif")
		writeTestGIF(t, src, 12, 8, 2, false, false, false, 1000)
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}})
		sum := h.runOK(src)
		assertNoOutput(t, sum, "mp4")
		assertNoOutput(t, sum, "webm")
		if lines := ffmpegLines(t, h); len(lines) != 0 {
			t.Fatalf("expected 0 ffmpeg calls, got:\n%s", strings.Join(lines, "\n"))
		}
	})

	t.Run("collision preflight catches mp4 and webm targets", func(t *testing.T) {
		t.Parallel()
		for _, dryRun := range []bool{false, true} {
			name := "normal"
			args := []string{"-gif-video=both", "."}
			if dryRun {
				name = "dry-run"
				args = []string{"-dry-run", "-gif-video=both", "."}
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				// Install only ffmpeg so .mp4/.webm targets (not .gif/.webp) prove collision detection.
				h := newHarness(t, "ffmpeg")
				writeTestGIF(t, filepath.Join(h.work, "anim.gif"), 12, 8, 2, false, false, false, 1000)
				writeTestGIF(t, filepath.Join(h.work, "ANIM.GIF"), 12, 8, 2, false, false, false, 1000)
				if entries, err := os.ReadDir(h.work); err == nil && len(entries) < 2 {
					t.Skip("case-insensitive filesystem cannot hold both anim.gif and ANIM.GIF")
				}
				stdout, stderr, code := h.run(args...)
				if code != 2 {
					t.Fatalf("exit=%d, want 2 (stdout=%s stderr=%q)", code, stdout, stderr)
				}
				var sum Summary
				if err := json.Unmarshal(stdout, &sum); err != nil {
					t.Fatalf("manifest: %v\nstdout=%s", err, stdout)
				}
				if sum.OK || len(sum.Items) != 2 {
					t.Fatalf("summary=%+v, want ok=false and 2 items", sum)
				}
				for _, item := range sum.Items {
					if !strings.Contains(item.Error, "output collision:") || !strings.Contains(item.Error, ".mp4") {
						t.Fatalf("item %s error=%q, want output collision naming .mp4", item.Source, item.Error)
					}
				}
				assertAbsent(t, filepath.Join(h.work, "optimised", "anim.mp4"))
				assertAbsent(t, filepath.Join(h.work, "optimised", "anim.webm"))
				if lines := ffmpegLines(t, h); len(lines) != 0 {
					t.Fatalf("expected 0 ffmpeg calls on collision, got:\n%s", strings.Join(lines, "\n"))
				}
			})
		}
		t.Run("webm-only", func(t *testing.T) {
			t.Parallel()
			h := newHarness(t, "ffmpeg")
			writeTestGIF(t, filepath.Join(h.work, "anim.gif"), 12, 8, 2, false, false, false, 1000)
			writeTestGIF(t, filepath.Join(h.work, "ANIM.GIF"), 12, 8, 2, false, false, false, 1000)
			if entries, err := os.ReadDir(h.work); err == nil && len(entries) < 2 {
				t.Skip("case-insensitive filesystem cannot hold both anim.gif and ANIM.GIF")
			}
			stdout, stderr, code := h.run("-gif-video=webm", ".")
			if code != 2 {
				t.Fatalf("exit=%d, want 2 (stdout=%s stderr=%q)", code, stdout, stderr)
			}
			var sum Summary
			if err := json.Unmarshal(stdout, &sum); err != nil {
				t.Fatalf("manifest: %v\nstdout=%s", err, stdout)
			}
			for _, item := range sum.Items {
				if !strings.Contains(item.Error, "output collision:") || !strings.Contains(item.Error, ".webm") {
					t.Fatalf("item %s error=%q, want output collision naming .webm", item.Source, item.Error)
				}
			}
		})
	})
}

// TestBlackBoxAVIFVariantCommitRules: AVIF commits only when strictly
// smaller than both the source and any WebP candidate; skipped-larger-
// than-webp is reported only when a WebP candidate exists, otherwise AVIF
// is judged against the source alone. Skipped AVIFs write zero bytes.
func TestBlackBoxAVIFVariantCommitRules(t *testing.T) {
	t.Parallel()
	srcSize := fixtureStatSize(t, "photo.jpg")
	jpgBytes := srcSize * 2 / 5
	cases := []struct {
		name           string
		noWebp         bool
		webpSize       int64
		avifSize       int64
		wantWebpStatus string
		wantWebpBytes  int64
		wantAvifStatus string
		wantAvifBytes  int64
	}{
		{"smaller than webp", false, srcSize * 3 / 10, srcSize / 5, "optimised", srcSize * 3 / 10, "optimised", srcSize / 5},
		{"equal to webp", false, srcSize * 3 / 10, srcSize * 3 / 10, "optimised", srcSize * 3 / 10, "skipped-larger-than-webp", 0},
		{"larger than webp smaller than source", false, srcSize * 3 / 10, srcSize * 7 / 20, "optimised", srcSize * 3 / 10, "skipped-larger-than-webp", 0},
		{"equal to source no webp", true, 0, srcSize, "", 0, "skipped", 0},
		{"larger than source no webp", true, 0, srcSize + 100, "", 0, "skipped", 0},
		{"smaller than source no webp", true, 0, srcSize / 5, "", 0, "optimised", srcSize / 5},
		{"between source and webp", false, srcSize + srcSize/2, srcSize + 100, "skipped", 0, "skipped", 0},
		// A WebP candidate counts once encoded, even when the WebP itself is
		// skipped against the source: AVIF at or above it is larger-than-webp,
		// AVIF below the source still commits.
		{"webp and avif both over source", false, srcSize + 100, srcSize + 200, "skipped", 0, "skipped-larger-than-webp", 0},
		{"avif under source webp over source", false, srcSize + 100, srcSize - 100, "skipped", 0, "optimised", srcSize - 100},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var names []string
			for _, name := range allToolNames() {
				if tc.noWebp && name == "cwebp" {
					continue
				}
				names = append(names, name)
			}
			h := newHarness(t, names...)
			src := h.copyFixture("photo.jpg")
			jpegPhotoFakes(h, srcSize)
			if !tc.noWebp {
				h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.webpSize)}})
			}
			h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.avifSize)}})

			sum := h.runOK(src)
			jpgOut := findOutput(t, sum, "jpeg")
			if jpgOut.Status != "optimised" || jpgOut.BytesOut != jpgBytes {
				t.Fatalf("jpeg output = %+v, want optimised at %d bytes", jpgOut, jpgBytes)
			}
			if tc.noWebp {
				for _, item := range sum.Items {
					for _, o := range item.Outputs {
						if o.Format == "webp" {
							t.Fatalf("unexpected webp output %+v with no cwebp tool", o)
						}
					}
				}
			} else {
				webpOut := findOutput(t, sum, "webp")
				if webpOut.Status != tc.wantWebpStatus || webpOut.BytesOut != tc.wantWebpBytes {
					t.Fatalf("webp output = %+v, want %s at %d bytes", webpOut, tc.wantWebpStatus, tc.wantWebpBytes)
				}
				if tc.wantWebpStatus == "optimised" {
					assertFileSize(t, webpOut.Target, tc.webpSize)
				} else {
					assertAbsent(t, webpOut.Target)
				}
			}
			avifOut := findOutput(t, sum, "avif")
			if avifOut.Status != tc.wantAvifStatus || avifOut.BytesOut != tc.wantAvifBytes {
				t.Fatalf("avif output = %+v, want %s at %d bytes", avifOut, tc.wantAvifStatus, tc.wantAvifBytes)
			}
			if tc.wantAvifStatus == "optimised" {
				assertFileSize(t, avifOut.Target, tc.avifSize)
			} else {
				assertAbsent(t, avifOut.Target)
			}
			wantTotal := jpgBytes + tc.wantWebpBytes + tc.wantAvifBytes
			if sum.BytesOut != wantTotal {
				t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, wantTotal)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxLosslessJPEGXLVariant: in -lossless mode with cjxl present, a
// strictly smaller JPEG XL lossless transcode is written as a .jxl Variant
// whose pipeline identifies the cjxl lossless transcode.
func TestBlackBoxLosslessJPEGXLVariant(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)
	h.setFake("cjxl", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 3)}})

	sum := h.runOK("-lossless", src)
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.BytesOut != srcSize*2/5 || jpgOut.Pipeline != "ect-9" {
		t.Fatalf("jpeg output = %+v, want optimised lossless ect-9 at %d bytes", jpgOut, srcSize*2/5)
	}
	jxlOut := findOutput(t, sum, "jxl")
	if jxlOut.Status != "optimised" || jxlOut.BytesOut != srcSize/3 || jxlOut.Pipeline != "cjxl-lossless" {
		t.Fatalf("jxl output = %+v, want optimised cjxl-lossless at %d bytes", jxlOut, srcSize/3)
	}
	assertFileSize(t, jxlOut.Target, srcSize/3)
	if sum.BytesOut != srcSize*2/5+srcSize/3 {
		t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, srcSize*2/5+srcSize/3)
	}
	assertTotalIsSum(t, sum)
}

// TestBlackBoxLosslessJPEGXLWithoutCjxl: with cjxl absent, no Variant is
// attempted, cjxl is named in missing_tools, and the lossless JPEG output
// is still produced.
func TestBlackBoxLosslessJPEGXLWithoutCjxl(t *testing.T) {
	t.Parallel()
	var names []string
	for _, name := range allToolNames() {
		if name != "cjxl" {
			names = append(names, name)
		}
	}
	h := newHarness(t, names...)
	src := h.copyFixture("photo.jpg")
	srcSize := fixtureSize(t, src)

	jpegPhotoFakes(h, srcSize)

	sum := h.runOK("-lossless", src)
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.BytesOut != srcSize*2/5 {
		t.Fatalf("jpeg output = %+v, want optimised lossless at %d bytes", jpgOut, srcSize*2/5)
	}
	assertNoFormatOutput(t, sum, "jxl")
	found := false
	for _, m := range sum.MissingNote {
		if m == "cjxl" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing_tools=%v, want cjxl listed", sum.MissingNote)
	}
	if sum.BytesOut != srcSize*2/5 {
		t.Fatalf("bytes_out_total=%d, want %d (jpeg only)", sum.BytesOut, srcSize*2/5)
	}
	assertTotalIsSum(t, sum)
}

// TestBlackBoxLosslessJPEGXLCommitRules: the .jxl Variant is written only
// when strictly smaller than the source JPEG; equal/larger are skipped
// with zero bytes written and no file.
func TestBlackBoxLosslessJPEGXLCommitRules(t *testing.T) {
	t.Parallel()
	srcSize := fixtureStatSize(t, "photo.jpg")
	for _, tc := range []struct {
		name    string
		jxlSize int64
	}{
		{"equal", srcSize},
		{"larger", srcSize + 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := h.copyFixture("photo.jpg")
			jpegPhotoFakes(h, srcSize)
			h.setFake("cjxl", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.jxlSize)}})

			sum := h.runOK("-lossless", src)
			jxlOut := findOutput(t, sum, "jxl")
			if jxlOut.Status != "skipped" || jxlOut.BytesOut != 0 {
				t.Fatalf("jxl output = %+v, want skipped at 0 bytes", jxlOut)
			}
			assertAbsent(t, jxlOut.Target)
			if sum.BytesOut != srcSize*2/5 {
				t.Fatalf("bytes_out_total=%d, want %d (jpeg only)", sum.BytesOut, srcSize*2/5)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxJPEGXLOnlyInLosslessMode: default, -max and -perceptual runs
// never attempt a JPEG XL Variant, even with cjxl present.
func TestBlackBoxJPEGXLOnlyInLosslessMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"default", nil},
		{"max", []string{"-max"}},
		{"perceptual", []string{"-perceptual"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := h.copyFixture("photo.jpg")
			srcSize := fixtureSize(t, src)
			jpegPhotoFakes(h, srcSize)
			h.setFake("avifenc", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 5)}})
			h.setFake("cjxl", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 3)}})
			if tc.name == "perceptual" {
				h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(90)}})
			}

			sum := h.runOK(append(tc.args, src)...)
			assertNoFormatOutput(t, sum, "jxl")
			log, err := os.ReadFile(h.logPath)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(log), "cjxl\t") {
				t.Fatalf("cjxl invoked in %s mode:\n%s", tc.name, log)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxLosslessJPEGXLRealPixelMatch: with real cjxl/djxl on PATH
// (linux/arm64 integration), the .jxl Variant decodes to the source JPEG's
// pixels. Skipped when the real tools are unavailable; the fake seam above
// covers the lane's manifest behaviour everywhere.
func TestBlackBoxLosslessJPEGXLRealPixelMatch(t *testing.T) {
	t.Parallel()
	cjxl, err := exec.LookPath("cjxl")
	if err != nil {
		t.Skip("cjxl not on PATH")
	}
	djxl, err := exec.LookPath("djxl")
	if err != nil {
		t.Skip("djxl not on PATH")
	}
	pic, _ := ensureBuilt(t)
	root := t.TempDir()
	work := filepath.Join(root, "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(filepath.Join("testdata", "fixtures", "photo.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(work, "photo.jpg")
	if err := os.WriteFile(src, fixture, 0o644); err != nil {
		t.Fatal(err)
	}
	env := []string{}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PICRUNCH_") {
			env = append(env, kv)
		}
	}
	cmd := exec.Command(pic, "-lossless", src)
	cmd.Dir = work
	cmd.Env = env
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("picrunch -lossless with real cjxl (%s): %v\nstdout=%s", cjxl, err, stdout)
	}
	var sum Summary
	if err := json.Unmarshal(stdout, &sum); err != nil {
		t.Fatalf("manifest: %v\nstdout=%s", err, stdout)
	}
	jxlOut := findOutput(t, sum, "jxl")
	if jxlOut.Status != "optimised" {
		t.Fatalf("jxl output = %+v, want optimised with real cjxl", jxlOut)
	}
	decPNG := filepath.Join(work, "decoded.png")
	if out, err := exec.Command(djxl, jxlOut.Target, decPNG).CombinedOutput(); err != nil {
		t.Fatalf("djxl decode: %v\n%s", err, out)
	}
	srcImg, err := jpeg.Decode(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("decode source JPEG: %v", err)
	}
	pf, err := os.Open(decPNG)
	if err != nil {
		t.Fatal(err)
	}
	defer pf.Close()
	decImg, err := png.Decode(pf)
	if err != nil {
		t.Fatalf("decode djxl PNG: %v", err)
	}
	if srcImg.Bounds() != decImg.Bounds() {
		t.Fatalf("bounds differ: jpeg %v vs jxl-decoded %v", srcImg.Bounds(), decImg.Bounds())
	}
	b := srcImg.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r1, g1, b1, _ := srcImg.At(x, y).RGBA()
			r2, g2, b2, _ := decImg.At(x, y).RGBA()
			// Lossless transcode: decoded pixels match (allow a few
			// units of IDCT/colour rounding between the independent
			// Go JPEG and djxl decoders).
			const tol = 0x808 // ≈8/255 in 16-bit RGBA() channel values
			for i, d := range []uint32{r1, g1, b1} {
				e := []uint32{r2, g2, b2}[i]
				if d > e+tol || e > d+tol {
					t.Fatalf("pixel (%d,%d) channel %d differs: jpeg %#x vs jxl %#x", x, y, i, d, e)
				}
			}
		}
	}
}

// TestBlackBoxLosslessPNGJPEGXLVariant: in -lossless mode with cjxl present,
// a strictly smaller lossless JPEG XL Variant is written for a PNG input with
// distance 0 and a pipeline name that identifies the lossless encode.
func TestBlackBoxLosslessPNGJPEGXLVariant(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("flat.png")
	srcSize := fixtureSize(t, src)
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(600)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(700)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(450)}})
	h.setFake("cjxl", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 2)}})

	sum := h.runOK("-lossless", src)
	pngOut := findOutput(t, sum, "png")
	if pngOut.Status != "optimised" || pngOut.BytesOut != 600 {
		t.Fatalf("png output = %+v, want optimised at 600 bytes", pngOut)
	}
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.BytesOut != 450 {
		t.Fatalf("webp output = %+v, want optimised at 450 bytes", webpOut)
	}
	jxlOut := findOutput(t, sum, "jxl")
	if jxlOut.Status != "optimised" || jxlOut.BytesOut != srcSize/2 || jxlOut.Pipeline != "cjxl-lossless" {
		t.Fatalf("jxl output = %+v, want optimised cjxl-lossless at %d bytes", jxlOut, srcSize/2)
	}
	assertFileSize(t, jxlOut.Target, srcSize/2)
	log, err := os.ReadFile(h.logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "cjxl\t-d\t0\t") {
		t.Fatalf("cjxl did not run with -d 0:\n%s", log)
	}
	if sum.BytesOut != 600+450+srcSize/2 {
		t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, 600+450+srcSize/2)
	}
	assertTotalIsSum(t, sum)
}

// TestBlackBoxLosslessPNGJPEGXLCommitRules: the PNG .jxl Variant follows the
// strictly-smaller rule; equal or larger outputs are skipped with no file.
func TestBlackBoxLosslessPNGJPEGXLCommitRules(t *testing.T) {
	t.Parallel()
	srcSize := fixtureStatSize(t, "flat.png")
	for _, tc := range []struct {
		name    string
		jxlSize int64
	}{
		{"equal", srcSize},
		{"larger", srcSize + 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := h.copyFixture("flat.png")
			h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(600)}})
			h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(700)}})
			h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(450)}})
			h.setFake("cjxl", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.jxlSize)}})

			sum := h.runOK("-lossless", src)
			jxlOut := findOutput(t, sum, "jxl")
			if jxlOut.Status != "skipped" || jxlOut.BytesOut != 0 {
				t.Fatalf("jxl output = %+v, want skipped at 0 bytes", jxlOut)
			}
			assertAbsent(t, jxlOut.Target)
			if sum.BytesOut != 600+450 {
				t.Fatalf("bytes_out_total=%d, want %d (png+webp only)", sum.BytesOut, 600+450)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxLosslessPNGJPEGXLWithoutCjxl: with cjxl absent, no .jxl
// Variant is attempted, cjxl is named in missing_tools, and the lossless
// PNG and WebP outputs still complete.
func TestBlackBoxLosslessPNGJPEGXLWithoutCjxl(t *testing.T) {
	t.Parallel()
	var names []string
	for _, name := range allToolNames() {
		if name != "cjxl" {
			names = append(names, name)
		}
	}
	h := newHarness(t, names...)
	src := h.copyFixture("flat.png")
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(600)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(700)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(450)}})

	sum := h.runOK("-lossless", src)
	pngOut := findOutput(t, sum, "png")
	if pngOut.Status != "optimised" || pngOut.BytesOut != 600 {
		t.Fatalf("png output = %+v, want optimised at 600 bytes", pngOut)
	}
	webpOut := findOutput(t, sum, "webp")
	if webpOut.Status != "optimised" || webpOut.BytesOut != 450 {
		t.Fatalf("webp output = %+v, want optimised at 450 bytes", webpOut)
	}
	assertNoFormatOutput(t, sum, "jxl")
	found := false
	for _, m := range sum.MissingNote {
		if m == "cjxl" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing_tools=%v, want cjxl listed", sum.MissingNote)
	}
	if sum.BytesOut != 600+450 {
		t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, 600+450)
	}
	assertTotalIsSum(t, sum)
}

// TestBlackBoxPNGJPEGXLOnlyInLosslessMode: default, -max and -perceptual
// runs never attempt a JPEG XL Variant for PNG, even with cjxl present.
func TestBlackBoxPNGJPEGXLOnlyInLosslessMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"default", nil},
		{"max", []string{"-max"}},
		{"perceptual", []string{"-perceptual"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			src := h.copyFixture("flat.png")
			h.setFake("cjxl", fakeCfg{fakeResult: fakeResult{Size: int64p(1)}})

			sum := h.runOK(append(tc.args, src)...)
			assertNoFormatOutput(t, sum, "jxl")
			log, err := os.ReadFile(h.logPath)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(log), "cjxl\t") {
				t.Fatalf("cjxl invoked in %s mode:\n%s", tc.name, log)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxLosslessMaxPNGJPEGXL: -lossless -max keeps the lossless Mode
// and runs the PNG .jxl Lane alongside the escalated PNG optimiser.
func TestBlackBoxLosslessMaxPNGJPEGXL(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	src := h.copyFixture("flat.png")
	srcSize := fixtureSize(t, src)
	h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(600)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(700)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(450)}})
	h.setFake("cjxl", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 2)}})

	sum := h.runOK("-lossless", "-max", src)
	if sum.Mode != "lossless" {
		t.Fatalf("mode=%q, want lossless", sum.Mode)
	}
	if jxlOut := findOutput(t, sum, "jxl"); jxlOut.Status != "optimised" || jxlOut.Pipeline != "cjxl-lossless" {
		t.Fatalf("jxl output = %+v, want optimised cjxl-lossless", jxlOut)
	}
	log, err := os.ReadFile(h.logPath)
	if err != nil {
		t.Fatal(err)
	}
	logStr := string(log)
	for _, want := range []string{"oxipng\t-o\tmax\t-Z", "ect\t-9", "cjxl\t-d\t0"} {
		if !strings.Contains(logStr, want) {
			t.Fatalf("expected %q in log:\n%s", want, logStr)
		}
	}
}

// TestBlackBoxPhotographicWebPVariantCommitRules: same rule on the
// photographic-PNG pipeline, isolated from the AVIF lane (no avifenc fake).
func TestBlackBoxPhotographicWebPVariantCommitRules(t *testing.T) {
	t.Parallel()
	srcSize := fixtureStatSize(t, "photographic.png")
	var names []string
	for _, name := range allToolNames() {
		if name != "avifenc" {
			names = append(names, name)
		}
	}
	cases := []struct {
		name       string
		webpSize   int64
		wantStatus string
		wantBytes  int64
	}{
		{"smaller", 500, "optimised", 500},
		{"equal", srcSize, "skipped", 0},
		{"larger", srcSize + 100, "skipped", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, names...)
			src := h.copyFixture("photographic.png")
			h.setFake("pngquant", fakeCfg{Sequence: []fakeResult{{Exit: intp(99)}}})
			h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}})
			h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(200)}})
			h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(tc.webpSize)}})

			sum := h.runOK(src)
			pngOut := findOutput(t, sum, "png")
			if pngOut.Status != "optimised" || pngOut.BytesOut != 200 {
				t.Fatalf("png output = %+v, want optimised at 200 bytes", pngOut)
			}
			webpOut := findOutput(t, sum, "webp")
			if webpOut.Status != tc.wantStatus || webpOut.BytesOut != tc.wantBytes {
				t.Fatalf("webp output = %+v, want %s at %d bytes", webpOut, tc.wantStatus, tc.wantBytes)
			}
			if tc.wantStatus == "optimised" {
				assertFileSize(t, webpOut.Target, tc.webpSize)
			} else {
				assertAbsent(t, webpOut.Target)
			}
			if sum.BytesOut != 200+tc.wantBytes {
				t.Fatalf("bytes_out_total=%d, want %d", sum.BytesOut, 200+tc.wantBytes)
			}
			assertTotalIsSum(t, sum)
		})
	}
}

// TestBlackBoxOutputErrorFailsRun: a per-output write error is a partial
// failure, so ok is false and the exit code is 2 even when the file item
// itself carries no error.
func TestBlackBoxOutputErrorFailsRun(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.copyFixture("flat.png")
	blocked := filepath.Join(h.work, "optimised", "flat.png")
	if err := os.MkdirAll(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "keep"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := h.run("flat.png")
	if code != 2 {
		t.Fatalf("exit=%d, want 2 (stdout=%s stderr=%q)", code, stdout, stderr)
	}
	var sum Summary
	if err := json.Unmarshal(stdout, &sum); err != nil {
		t.Fatalf("manifest: %v\nstdout=%s", err, stdout)
	}
	if sum.OK {
		t.Fatalf("summary ok=true with a per-output error: %+v", sum)
	}
	var outputErr bool
	for _, item := range sum.Items {
		for _, o := range item.Outputs {
			if strings.HasPrefix(o.Status, "error:") {
				outputErr = true
			}
		}
	}
	if !outputErr {
		t.Fatalf("no output error reported: %+v", sum)
	}
}

// TestBlackBoxOutputCollisionPreflight: photo.png and photo.jpg in one
// directory both target photo.webp. Both are reported as per-file errors
// with no writes for either, the unrelated multi.ico succeeds, and the
// exit code is 2.
func TestBlackBoxOutputCollisionPreflight(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.copyFixtureTo("photo.png", "flat.png")
	h.copyFixtureTo("photo.jpg", "photo.jpg")
	h.copyFixtureTo("multi.ico", "multi.ico")
	srcSizes := map[string]int64{}
	for _, name := range []string{"photo.png", "photo.jpg", "multi.ico"} {
		srcSizes[name] = fixtureSize(t, filepath.Join(h.work, name))
	}

	stdout, stderr, code := h.run(".")
	if code != 2 {
		t.Fatalf("exit=%d, want 2 (stdout=%s stderr=%q)", code, stdout, stderr)
	}
	var sum Summary
	if err := json.Unmarshal(stdout, &sum); err != nil {
		t.Fatalf("manifest: %v\nstdout=%s", err, stdout)
	}
	if sum.OK || sum.Files != 3 {
		t.Fatalf("summary ok=%v files=%d, want ok=false files=3: %+v", sum.OK, sum.Files, sum)
	}
	byBase := map[string]FileResult{}
	for _, item := range sum.Items {
		byBase[filepath.Base(item.Source)] = item
	}
	for _, name := range []string{"photo.png", "photo.jpg"} {
		item := byBase[name]
		if item.Error == "" || !strings.Contains(item.Error, "collision") || !strings.Contains(item.Error, "photo.webp") {
			t.Fatalf("%s error=%q, want a collision error naming photo.webp", name, item.Error)
		}
		if len(item.Outputs) != 0 {
			t.Fatalf("%s outputs=%+v, want none for a colliding source", name, item.Outputs)
		}
	}
	if item := byBase["multi.ico"]; item.Error != "" {
		t.Fatalf("multi.ico error=%q, want success for the remaining file", item.Error)
	} else if len(item.Outputs) != 1 || item.Outputs[0].Status != "optimised" {
		t.Fatalf("multi.ico outputs=%+v, want one optimised output", item.Outputs)
	}
	for _, name := range []string{"photo.png", "photo.jpg", "photo.webp", "photo.avif"} {
		assertAbsent(t, filepath.Join(h.work, "optimised", name))
	}
	assertFileSize(t, filepath.Join(h.work, "optimised", "multi.ico"), byBase["multi.ico"].Outputs[0].BytesOut)
	for name, want := range srcSizes {
		if got := fixtureSize(t, filepath.Join(h.work, name)); got != want {
			t.Fatalf("source %s mutated: %d -> %d bytes", name, want, got)
		}
	}
	assertTotalIsSum(t, sum)
}

// TestBlackBoxSameStemDifferentDirsNoCollision: same-stem sources in
// different subdirectories target different outputs, so neither is a
// collision.
func TestBlackBoxSameStemDifferentDirsNoCollision(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.copyFixtureTo(filepath.Join("a", "photo.png"), "flat.png")
	h.copyFixtureTo(filepath.Join("b", "photo.jpg"), "photo.jpg")

	sum := h.runOK(".")
	if !sum.OK || sum.Files != 2 {
		t.Fatalf("summary ok=%v files=%d, want ok=true files=2: %+v", sum.OK, sum.Files, sum)
	}
	for _, item := range sum.Items {
		if item.Error != "" {
			t.Fatalf("%s error=%q, want no collision across subdirectories", item.Source, item.Error)
		}
	}
	assertFileSize(t, filepath.Join(h.work, "optimised", "a", "photo.webp"), findOutput(t, sum, "webp").BytesOut)
}

// TestBlackBoxOutputCollisionModes: preflight is mode-aware — in-place
// and lossless collisions (photo.jpg/photo.jpeg share photo.jxl) are
// per-file errors with no writes, -dry-run reports would-be collisions
// while writing nothing, and target keys are case-insensitive so
// Photo.png/photo.jpg cannot overwrite each other on any filesystem.
func TestBlackBoxOutputCollisionModes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		args   []string
		files  [][2]string // dst, fixture
		wantIn string      // substring every colliding error must name
		absent []string    // paths under work that must not exist
	}{
		{
			name:   "in-place",
			args:   []string{"-in-place"},
			files:  [][2]string{{"photo.png", "flat.png"}, {"photo.jpg", "photo.jpg"}},
			wantIn: "photo.webp",
			absent: []string{"photo.webp", "photo.avif", "optimised"},
		},
		{
			name:   "lossless-jxl",
			args:   []string{"-lossless"},
			files:  [][2]string{{"photo.jpg", "photo.jpg"}, {"photo.jpeg", "photo.jpg"}},
			wantIn: "photo.jxl",
			absent: []string{"optimised/photo.jxl", "optimised/photo.jpg", "optimised/photo.jpeg"},
		},
		{
			name:   "lossless-png-jxl",
			args:   []string{"-lossless"},
			files:  [][2]string{{"photo.png", "flat.png"}, {"photo.jpg", "photo.jpg"}},
			wantIn: "photo.jxl",
			absent: []string{"optimised/photo.jxl", "optimised/photo.png", "optimised/photo.jpg"},
		},
		{
			name:   "dry-run",
			args:   []string{"-dry-run"},
			files:  [][2]string{{"photo.png", "flat.png"}, {"photo.jpg", "photo.jpg"}},
			wantIn: "photo.webp",
			absent: []string{"optimised", "photo.webp"},
		},
		{
			name:   "case-insensitive",
			files:  [][2]string{{"Photo.png", "flat.png"}, {"photo.jpg", "photo.jpg"}},
			wantIn: ".webp",
			absent: []string{"optimised/Photo.webp", "optimised/photo.webp", "optimised/photo.png", "optimised/photo.jpg"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			for _, f := range tc.files {
				h.copyFixtureTo(f[0], f[1])
			}
			stdout, stderr, code := h.run(append(append([]string{}, tc.args...), ".")...)
			if code != 2 {
				t.Fatalf("exit=%d, want 2 (stdout=%s stderr=%q)", code, stdout, stderr)
			}
			var sum Summary
			if err := json.Unmarshal(stdout, &sum); err != nil {
				t.Fatalf("manifest: %v\nstdout=%s", err, stdout)
			}
			if sum.OK || sum.Files != len(tc.files) {
				t.Fatalf("summary ok=%v files=%d, want ok=false files=%d: %+v", sum.OK, sum.Files, len(tc.files), sum)
			}
			for _, item := range sum.Items {
				if !strings.Contains(item.Error, "collision") || !strings.Contains(item.Error, tc.wantIn) {
					t.Fatalf("%s error=%q, want a collision naming %s", item.Source, item.Error, tc.wantIn)
				}
				if len(item.Outputs) != 0 {
					t.Fatalf("%s outputs=%+v, want none for a colliding source", item.Source, item.Outputs)
				}
			}
			for _, rel := range tc.absent {
				assertAbsent(t, filepath.Join(h.work, rel))
			}
		})
	}
}

func waitForFile(t *testing.T, path string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", path)
}

func findStagingDirs(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".picrunch-") && e.Type()&os.ModeSymlink == 0 && e.IsDir() {
			dirs = append(dirs, filepath.Join(dir, e.Name()))
		}
	}
	return dirs
}

func TestBlackBoxStagingCleanup(t *testing.T) {
	t.Parallel()

	t.Run("SIGKILL leaves staging swept on next run with no partial output", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "oxipng")
		src := h.copyFixture("flat.png")
		outDir := filepath.Join(h.work, "out")
		readyFile := filepath.Join(h.root, "ready")
		waitFile := filepath.Join(h.root, "wait")
		defer func() { _ = os.WriteFile(waitFile, []byte("release"), 0o644) }()

		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{
			ReadyFile: readyFile,
			WaitFile:  waitFile,
			Exit:      intp(1),
		}})

		cmd := h.command("-out", outDir, src)
		if err := cmd.Start(); err != nil {
			t.Fatalf("start picrunch: %v", err)
		}
		waitForFile(t, readyFile, 10*time.Second)

		// While running, a locked staging dir exists and no destination file is written yet.
		staleDirs := findStagingDirs(t, outDir)
		if len(staleDirs) != 1 {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatalf("expected 1 active staging dir in %s, got %v", outDir, staleDirs)
		}
		if _, err := os.Lstat(filepath.Join(staleDirs[0], ".lock")); err != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
			t.Fatalf("expected .lock inside active staging dir: %v", err)
		}

		// Abruptly kill picrunch (SIGKILL on Unix, TerminateProcess on Windows).
		if err := cmd.Process.Kill(); err != nil {
			t.Fatalf("kill picrunch: %v", err)
		}
		_ = cmd.Wait()
		// Release the fake child so it exits immediately without writing files.
		_ = os.WriteFile(waitFile, []byte("release"), 0o644)

		// Killed run left staging dir behind and zero partial destination files.
		if _, err := os.Stat(staleDirs[0]); err != nil {
			t.Fatalf("expected killed run staging dir %s to remain before sweep: %v", staleDirs[0], err)
		}
		assertAbsent(t, filepath.Join(outDir, "flat.png"))

		// Subsequent normal run sweeps the stale staging dir and emits an unchanged Manifest.
		h.tools = map[string]*fakeCfg{}
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(50)}})
		stdout, stderr, code := h.run("-out", outDir, src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("second run failed: code=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v\nstdout=%s", err, stdout)
		}
		if !sum.OK || sum.Files != 1 || sum.BytesOut != 50 {
			t.Fatalf("unexpected manifest after sweep: %+v", sum)
		}
		if rem := findStagingDirs(t, outDir); len(rem) != 0 {
			t.Fatalf("stale staging dirs left after sweep: %v", rem)
		}
	})

	t.Run("live concurrent run staging dir is untouched while stale dir is swept", func(t *testing.T) {
		t.Parallel()
		h1 := newHarness(t, "oxipng")
		src1 := h1.copyFixtureTo("a.png", "flat.png")
		src2 := h1.copyFixtureTo("b.png", "flat.png")
		outDir := filepath.Join(h1.work, "shared-out")
		readyFile := filepath.Join(h1.root, "ready")
		waitFile := filepath.Join(h1.root, "wait")
		defer func() { _ = os.WriteFile(waitFile, []byte("release"), 0o644) }()

		h1.setFake("oxipng", fakeCfg{fakeResult: fakeResult{
			ReadyFile: readyFile,
			WaitFile:  waitFile,
			Size:      int64p(50),
		}})

		cmd1 := h1.command("-out", outDir, src1)
		var stdout1, stderr1 bytes.Buffer
		cmd1.Stdout = &stdout1
		cmd1.Stderr = &stderr1
		if err := cmd1.Start(); err != nil {
			t.Fatalf("start run 1: %v", err)
		}
		waitForFile(t, readyFile, 10*time.Second)

		liveDirs := findStagingDirs(t, outDir)
		if len(liveDirs) != 1 {
			_ = os.WriteFile(waitFile, []byte("release"), 0o644)
			_ = cmd1.Wait()
			t.Fatalf("expected 1 live staging dir, got %v", liveDirs)
		}
		liveDir := liveDirs[0]

		// Plant a stale dir (unlocked .lock), a legacy dir (no .lock), and a symlink in outDir.
		staleDir := filepath.Join(outDir, ".picrunch-dead")
		if err := os.MkdirAll(staleDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staleDir, ".lock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		legacyDir := filepath.Join(outDir, ".picrunch-legacy")
		if err := os.MkdirAll(legacyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideDir := filepath.Join(h1.root, "outside-target")
		if err := os.MkdirAll(outsideDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outsideDir, ".lock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		symDir := filepath.Join(outDir, ".picrunch-symlink")
		hasSymlink := true
		if err := os.Symlink(outsideDir, symDir); err != nil {
			if runtime.GOOS == "windows" {
				hasSymlink = false
			} else {
				t.Fatal(err)
			}
		}

		// Run a second picrunch process targeting the exact same outDir while run 1 is live.
		h2 := newHarness(t, "oxipng")
		h2.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(60)}})
		stdout2, stderr2, code2 := h2.run("-out", outDir, src2)
		if code2 != 0 || hasUnexpectedStderr(stderr2) {
			_ = os.WriteFile(waitFile, []byte("release"), 0o644)
			_ = cmd1.Wait()
			t.Fatalf("concurrent run 2 failed: code=%d stderr=%q stdout=%s", code2, stderr2, stdout2)
		}
		var sum2 Summary
		if err := json.Unmarshal(stdout2, &sum2); err != nil {
			t.Fatalf("parse run 2 manifest: %v", err)
		}
		if !sum2.OK || sum2.BytesOut != 60 {
			t.Fatalf("unexpected run 2 manifest: %+v", sum2)
		}

		// Stale dir was swept; live dir, legacy dir, and symlink target were untouched.
		assertAbsent(t, staleDir)
		keep := []string{liveDir, legacyDir, outsideDir}
		if hasSymlink {
			keep = append(keep, symDir)
		}
		for _, p := range keep {
			if _, err := os.Lstat(p); err != nil {
				t.Fatalf("entry %s should still exist while run 1 is live: %v", p, err)
			}
		}

		// Unblock run 1 and verify it completes cleanly and removes its own staging dir.
		if err := os.WriteFile(waitFile, []byte("release"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := cmd1.Wait(); err != nil {
			t.Fatalf("run 1 failed after concurrent run 2: %v (stderr=%q stdout=%s)", err, stderr1.String(), stdout1.String())
		}
		var sum1 Summary
		if err := json.Unmarshal(stdout1.Bytes(), &sum1); err != nil {
			t.Fatalf("parse run 1 manifest: %v", err)
		}
		if !sum1.OK || sum1.BytesOut != 50 {
			t.Fatalf("unexpected run 1 manifest: %+v", sum1)
		}
		assertAbsent(t, liveDir)
		if st, err := os.Stat(filepath.Join(outDir, "a.png")); err != nil || st.Size() != 50 {
			t.Fatalf("run 1 output missing or wrong size: st=%v err=%v", st, err)
		}
	})

	t.Run("dry-run never sweeps stale staging dirs", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "oxipng")
		src := h.copyFixture("flat.png")
		outDir := filepath.Join(h.work, "out")
		staleOut := filepath.Join(outDir, ".picrunch-stale-out")
		staleInPlace := filepath.Join(h.work, ".picrunch-stale-inplace")
		for _, d := range []string{staleOut, staleInPlace} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, ".lock"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		if _, stderr, code := h.run("-dry-run", "-out", outDir, src); code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("dry-run -out failed: code=%d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(staleOut); err != nil {
			t.Fatalf("dry-run -out removed stale staging dir: %v", err)
		}
		assertAbsent(t, filepath.Join(outDir, "flat.png"))

		if _, stderr, code := h.run("-dry-run", "-in-place", src); code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("dry-run -in-place failed: code=%d stderr=%q", code, stderr)
		}
		if _, err := os.Stat(staleInPlace); err != nil {
			t.Fatalf("dry-run -in-place removed stale staging dir: %v", err)
		}
	})

	t.Run("in-place run sweeps stale staging dir in source directory", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "oxipng")
		src := h.copyFixture("flat.png")
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(50)}})
		staleInPlace := filepath.Join(h.work, ".picrunch-stale-inplace")
		if err := os.MkdirAll(staleInPlace, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(staleInPlace, ".lock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}

		stdout, stderr, code := h.run("-in-place", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("in-place run failed: code=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		assertAbsent(t, staleInPlace)
	})

	t.Run("skipped-copy commit failure reports ok=false exit 2 and preserves dest", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "oxipng")
		src := h.copyFixture("flat.png")
		// Candidate larger than source triggers the separate-output skipped-copy path.
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(fixtureSize(t, src) + 500)}})
		outDir := filepath.Join(h.work, "out")
		destDir := filepath.Join(outDir, "flat.png")
		if err := os.MkdirAll(destDir, 0o755); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(destDir, "keep.txt")
		if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
			t.Fatal(err)
		}

		stdout, stderr, code := h.run("-out", outDir, src)
		if code != 2 {
			t.Fatalf("exit=%d, want 2 (stderr=%q stdout=%s)", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v\nstdout=%s", err, stdout)
		}
		if sum.OK {
			t.Fatalf("expected sum.OK=false on skipped-copy commit failure: %+v", sum)
		}
		if len(sum.Items) != 1 || len(sum.Items[0].Outputs) != 1 || !strings.HasPrefix(sum.Items[0].Outputs[0].Status, statusErrorPrefix) {
			t.Fatalf("expected error output status, got %+v", sum.Items)
		}
		if b, err := os.ReadFile(sentinel); err != nil || string(b) != "keep" {
			t.Fatalf("obstructing dest dir disturbed: %q err=%v", b, err)
		}
		if rem := findStagingDirs(t, outDir); len(rem) != 0 {
			t.Fatalf("staging dirs left behind after error: %v", rem)
		}
	})
}

func TestBlackBoxMaxBytesFlagValidationAndModes(t *testing.T) {
	t.Parallel()

	t.Run("rejects invalid and non-positive values", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg")
		src := h.copyFixture("photo.jpg")
		for _, bad := range []string{"0", "-100", "abc", "10GB", "1.5MB"} {
			_, stderr, code := h.run("-max-bytes", bad, src)
			if code != 1 {
				t.Fatalf("-max-bytes %q: exit=%d, want 1 (stderr=%q)", bad, code, stderr)
			}
			if !strings.Contains(stderr, "max-bytes") {
				t.Fatalf("-max-bytes %q: expected error naming max-bytes, got %q", bad, stderr)
			}
		}
	})

	t.Run("rejects lossless combined with max-bytes", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg")
		src := h.copyFixture("photo.jpg")
		_, stderr, code := h.run("-lossless", "-max-bytes", "150KB", src)
		if code != 1 {
			t.Fatalf("-lossless -max-bytes: exit=%d, want 1 (stderr=%q)", code, stderr)
		}
		if !strings.Contains(stderr, "-lossless") || !strings.Contains(stderr, "-max-bytes") {
			t.Fatalf("expected error naming both flags, got %q", stderr)
		}
	})

	t.Run("reports budget mode names and max_bytes in manifest", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg")
		src := h.copyFixture("photo.jpg")
		cases := []struct {
			args     []string
			wantMode string
			wantMax  int64
		}{
			{[]string{"-dry-run", "-max-bytes", "150KB", src}, "budget", 150_000},
			{[]string{"-dry-run", "-max-bytes", "100KiB", "-max", src}, "budget+max", 102_400},
			{[]string{"-dry-run", "-max-bytes", "1MB", "-perceptual", src}, "budget+perceptual", 1_000_000},
			{[]string{"-dry-run", "-max-bytes", "1MiB", "-perceptual", "-max", src}, "budget+perceptual+max", 1_048_576},
		}
		for _, tc := range cases {
			sum := h.runOK(tc.args...)
			if sum.Mode != tc.wantMode || sum.MaxBytes != tc.wantMax {
				t.Fatalf("args=%v: got mode=%q max_bytes=%d, want mode=%q max_bytes=%d",
					tc.args, sum.Mode, sum.MaxBytes, tc.wantMode, tc.wantMax)
			}
		}
		// Default mode omits max_bytes from JSON.
		stdout, stderr, code := h.run("-dry-run", src)
		if code != 0 {
			t.Fatalf("default dry-run failed: code=%d stderr=%q", code, stderr)
		}
		if strings.Contains(string(stdout), `"max_bytes"`) {
			t.Fatalf("expected max_bytes omitted in default mode, got: %s", stdout)
		}
	})
}

func fakeSizeCurve(pattern string, lo, hi int, sizeFn func(int) int64) map[string]fakeResult {
	m := make(map[string]fakeResult, hi-lo+1)
	for v := lo; v <= hi; v++ {
		m[fmt.Sprintf(pattern, v)] = fakeResult{Size: int64p(sizeFn(v))}
	}
	return m
}

func TestBlackBoxMaxBytesPhotographic(t *testing.T) {
	t.Parallel()

	t.Run("independent binary search across widened JPEG WebP AVIF bounds", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "avifenc", "ect")
		src := h.copyFixture("photo.jpg")
		// Budget = 500 bytes (source fixture is larger).
		// JPEG: size(q) = 200 + q*10 -> highest q <= 500 is q=30 (500 bytes, below old perceptual floor 55).
		// WebP: size(q) = 406 + q    -> highest q <= 500 is q=94 (500 bytes, above old perceptual ceiling 92).
		// AVIF: size(cq) = 495 - (cq-55)*10 -> lowest cq <= 500 is cq=55 (495 bytes, above old ceiling 42; < WebP 500).
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)}, // cjpeg probe
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return int64(200 + q*10) }),
		})
		// ect post-pass shaves 10 bytes off the winning JPEG candidate.
		h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(490)}})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(406 + q) }),
		})
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(495 + (55-cq)*10) }),
		})

		stdout, stderr, code := h.run("-max-bytes", "500", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("unexpected failure: code=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v\nstdout=%s", err, stdout)
		}
		if !sum.OK || sum.Mode != "budget" || sum.MaxBytes != 500 {
			t.Fatalf("unexpected summary: %+v", sum)
		}
		jpg := findOutput(t, sum, "jpeg")
		if jpg.Status != statusOptimised || jpg.Pipeline != "mozjpeg-q30+ect-3" || jpg.BytesOut != 490 || jpg.BudgetExceeded {
			t.Fatalf("jpeg output = %+v, want mozjpeg-q30+ect-3 490B optimised", jpg)
		}
		webp := findOutput(t, sum, "webp")
		if webp.Status != statusOptimised || webp.Pipeline != "cwebp-q94-m4" || webp.BytesOut != 500 || webp.BudgetExceeded {
			t.Fatalf("webp output = %+v, want cwebp-q94-m4 500B optimised", webp)
		}
		avif := findOutput(t, sum, "avif")
		if avif.Status != statusOptimised || avif.Pipeline != "avifenc-cq55-s6" || avif.BytesOut != 495 || avif.BudgetExceeded {
			t.Fatalf("avif output = %+v, want avifenc-cq55-s6 495B optimised", avif)
		}
		assertTotalIsSum(t, sum)
	})

	t.Run("AVIF still skipped when not smaller than WebP under budget", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "avifenc")
		src := h.copyFixture("photo.jpg")
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)},
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return int64(300 + q) }),
		})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(300 + q) }),
		})
		// AVIF at highest quality cq=12 is 450B (<= 500), WebP at q=95 is 395B -> AVIF >= WebP -> skipped.
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(450) }),
		})
		sum := h.runOK("-max-bytes", "500", src)
		avif := findOutput(t, sum, "avif")
		if avif.Status != statusSkippedLargerWebP || avif.BytesOut != 0 || avif.BudgetExceeded {
			t.Fatalf("avif = %+v, want skipped-larger-than-webp", avif)
		}
	})

	t.Run("best-effort commit and warning when min quality still exceeds budget", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "avifenc")
		src := h.copyFixture("photo.jpg")
		// Budget = 250B, but min quality produces: JPEG q=15 -> 400B, WebP q=15 -> 350B, AVIF cq=60 -> 300B.
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)},
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return int64(385 + q) }),
		})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(335 + q) }),
		})
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(300 + (60-cq)*5) }),
		})

		stdout, stderr, code := h.run("-max-bytes", "250", src)
		if code != 0 {
			t.Fatalf("over-budget should exit 0, got %d (stderr=%q)", code, stderr)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v\nstdout=%s", err, stdout)
		}
		if !sum.OK {
			t.Fatalf("expected ok=true on over-budget warning, got %+v", sum)
		}
		jpg := findOutput(t, sum, "jpeg")
		if jpg.Status != statusOptimised || jpg.Pipeline != "mozjpeg-q15" || jpg.BytesOut != 400 || !jpg.BudgetExceeded {
			t.Fatalf("jpeg = %+v, want mozjpeg-q15 400B budget_exceeded=true", jpg)
		}
		webp := findOutput(t, sum, "webp")
		if webp.Status != statusOptimised || webp.Pipeline != "cwebp-q15-m4" || webp.BytesOut != 350 || !webp.BudgetExceeded {
			t.Fatalf("webp = %+v, want cwebp-q15-m4 350B budget_exceeded=true", webp)
		}
		avif := findOutput(t, sum, "avif")
		if avif.Status != statusOptimised || avif.Pipeline != "avifenc-cq60-s6" || avif.BytesOut != 300 || !avif.BudgetExceeded {
			t.Fatalf("avif = %+v, want avifenc-cq60-s6 300B budget_exceeded=true", avif)
		}
		if !strings.Contains(stderr, "budget") {
			t.Fatalf("expected stderr warning mentioning budget, got %q", stderr)
		}
		assertTotalIsSum(t, sum)
	})

	t.Run("combines with -max and -max-width", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "avifenc", "ect", "vipsthumbnail")
		src := h.copyFixture("photo.jpg")
		h.setFake("vipsthumbnail", fakeCfg{fakeResult: fakeResult{CopyInput: true}})
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)},
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return int64(200 + q*2) }),
		})
		h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(350)}})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(200 + q*2) }),
		})
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(200 + (60-cq)*2) }),
		})

		sum := h.runOK("-max-bytes", "500", "-max", "-max-width", "800", src)
		if sum.Mode != "budget+max" {
			t.Fatalf("mode = %q, want budget+max", sum.Mode)
		}
		jpg := findOutput(t, sum, "jpeg")
		if !strings.Contains(jpg.Pipeline, "+ect-9") {
			t.Fatalf("jpeg pipeline = %q, want +ect-9 under -max", jpg.Pipeline)
		}
		webp := findOutput(t, sum, "webp")
		if !strings.Contains(webp.Pipeline, "-m6") {
			t.Fatalf("webp pipeline = %q, want -m6 under -max", webp.Pipeline)
		}
		avif := findOutput(t, sum, "avif")
		if !strings.Contains(avif.Pipeline, "-s4") {
			t.Fatalf("avif pipeline = %q, want -s4 under -max", avif.Pipeline)
		}
		logBytes, _ := os.ReadFile(h.logPath)
		if !strings.Contains(string(logBytes), "vipsthumbnail\t") {
			t.Fatalf("expected vipsthumbnail to run when -max-width set; log:\n%s", logBytes)
		}
	})
}

func TestBlackBoxMaxBytesWithPerceptual(t *testing.T) {
	t.Parallel()

	countToolCalls := func(logStr, tool string) int {
		n := 0
		for _, line := range strings.Split(logStr, "\n") {
			if strings.HasPrefix(line, tool+"\t") {
				n++
			}
		}
		return n
	}

	t.Run("scores budget winner once with ssimulacra2 and flags target_missed", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "avifenc", "dwebp", "avifdec", "vipsthumbnail", "ssimulacra2")
		src := h.copyFixture("photo.jpg")
		// Budget = 500: JPEG wins q=30 (500B), WebP wins q=85 (500B), AVIF wins cq=40 (490B).
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)},
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return int64(200 + q*10) }),
		})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(415 + q) }),
		})
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(490 + (40-cq)*20) }),
		})
		h.setFake("ssimulacra2", fakeCfg{
			ByOutput: map[string]fakeResult{
				"jpg-q30.png":      {Metric: floatp(74.5)},
				"photo-q85-w.png":  {Metric: floatp(88.0)},
				"photo-cq40-a.png": {Metric: floatp(79.0)},
			},
		})

		stdout, stderr, code := h.run("-max-bytes", "500", "-perceptual", src)
		if code != 0 {
			t.Fatalf("exit=%d, want 0 (stderr=%q stdout=%s)", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v\nstdout=%s", err, stdout)
		}
		if !sum.OK || sum.Mode != "budget+perceptual" || sum.MetricTool != "ssimulacra2" {
			t.Fatalf("unexpected summary: %+v", sum)
		}
		jpg := findOutput(t, sum, "jpeg")
		if jpg.Pipeline != "mozjpeg-q30" || jpg.Metric != 74.5 || !jpg.TargetMissed {
			t.Fatalf("jpeg = %+v, want q30 metric=74.5 target_missed=true", jpg)
		}
		webp := findOutput(t, sum, "webp")
		if webp.Pipeline != "cwebp-q85-m4" || webp.Metric != 88.0 || webp.TargetMissed {
			t.Fatalf("webp = %+v, want q85 metric=88 target_missed=false", webp)
		}
		avif := findOutput(t, sum, "avif")
		if avif.Pipeline != "avifenc-cq40-s6" || avif.Metric != 79.0 || !avif.TargetMissed {
			t.Fatalf("avif = %+v, want cq40 metric=79 target_missed=true", avif)
		}
		if !strings.Contains(stderr, "target") {
			t.Fatalf("expected stderr warning mentioning target, got %q", stderr)
		}
		logBytes, _ := os.ReadFile(h.logPath)
		logStr := string(logBytes)
		if got := countToolCalls(logStr, "dwebp"); got != 1 {
			t.Fatalf("dwebp calls = %d, want 1 (single decode on budget winner)", got)
		}
		if got := countToolCalls(logStr, "avifdec"); got != 1 {
			t.Fatalf("avifdec calls = %d, want 1 (single decode on budget winner)", got)
		}
		if got := countToolCalls(logStr, "ssimulacra2"); got != 3 {
			t.Fatalf("ssimulacra2 calls = %d, want 3 (one per lane)", got)
		}
	})

	t.Run("scores budget winner with dssim fallback and flags target_missed", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "dwebp", "vipsthumbnail", "dssim")
		src := h.copyFixture("photo.jpg")
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)},
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return int64(200 + q*10) }),
		})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(415 + q) }),
		})
		h.setFake("dssim", fakeCfg{
			ByOutput: map[string]fakeResult{
				"jpg-q30.png":     {Metric: floatp(0.009)}, // > 0.005 default -> missed
				"photo-q85-w.png": {Metric: floatp(0.003)}, // <= 0.005 -> met
			},
		})

		stdout, stderr, code := h.run("-max-bytes", "500", "-perceptual", src)
		if code != 0 {
			t.Fatalf("exit=%d, want 0 (stderr=%q)", code, stderr)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		if !sum.OK || sum.MetricTool != "dssim" {
			t.Fatalf("unexpected summary: %+v", sum)
		}
		jpg := findOutput(t, sum, "jpeg")
		if jpg.Metric != 0.009 || !jpg.TargetMissed {
			t.Fatalf("jpeg = %+v, want metric=0.009 target_missed=true", jpg)
		}
		webp := findOutput(t, sum, "webp")
		if webp.Metric != 0.003 || webp.TargetMissed {
			t.Fatalf("webp = %+v, want metric=0.003 target_missed=false", webp)
		}
	})

	t.Run("degrades gracefully via missing_tools when no metric tool installed", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "avifenc")
		src := h.copyFixture("photo.jpg")
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)},
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return int64(200 + q*10) }),
		})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(415 + q) }),
		})
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(490 + (40-cq)*20) }),
		})

		stdout, stderr, code := h.run("-max-bytes", "500", "-perceptual", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("exit=%d stderr=%q, want exit 0 empty stderr", code, stderr)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		if !sum.OK || sum.MetricTool != "" {
			t.Fatalf("unexpected summary: %+v", sum)
		}
		if !strings.Contains(strings.Join(sum.MissingNote, ","), "ssimulacra2") || !strings.Contains(strings.Join(sum.MissingNote, ","), "dssim") {
			t.Fatalf("missing_tools = %v, want ssimulacra2 and dssim", sum.MissingNote)
		}
		jpg := findOutput(t, sum, "jpeg")
		if jpg.Pipeline != "mozjpeg-q30" || jpg.Metric != 0 || jpg.TargetMissed {
			t.Fatalf("jpeg = %+v, want q30 metric=0 target_missed=false", jpg)
		}
	})

	t.Run("skipped kept source within budget and skipped variants do not emit false warnings", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "cjpeg", "cwebp", "dwebp", "vipsthumbnail", "ssimulacra2")
		src := h.copyFixture("photo.jpg")
		srcSz := fixtureSize(t, src)
		budget := srcSz + 100 // source itself fits within budget
		// Every candidate exceeds both source and budget, and scores below -target.
		h.setFake("cjpeg", fakeCfg{
			fakeResult: fakeResult{Size: int64p(64)},
			ByOutput:   fakeSizeCurve("jpg-q%d.jpg", 15, 95, func(q int) int64 { return budget + 500 + int64(q) }),
		})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return budget + 500 + int64(q) }),
		})
		h.setFake("ssimulacra2", fakeCfg{fakeResult: fakeResult{Metric: floatp(60.0)}})

		stdout, stderr, code := h.run("-max-bytes", fmt.Sprintf("%d", budget), "-perceptual", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("expected exit 0 and no warnings, got code=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		jpg := findOutput(t, sum, "jpeg")
		if jpg.Status != statusSkipped || jpg.BudgetExceeded || jpg.TargetMissed {
			t.Fatalf("jpeg = %+v, want skipped without budget_exceeded or target_missed", jpg)
		}
		webp := findOutput(t, sum, "webp")
		if webp.Status != statusSkipped || webp.BudgetExceeded || webp.TargetMissed {
			t.Fatalf("webp = %+v, want skipped without budget_exceeded or target_missed", webp)
		}
	})
}

func TestBlackBoxMaxBytesGraphicPNGAndUntouched(t *testing.T) {
	t.Parallel()

	t.Run("escalates lossless effort before reducing palette", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "pngquant", "oxipng", "ect", "cwebp")
		src := h.copyFixture("flat.png")
		h.setFake("pngquant", fakeCfg{
			fakeResult: fakeResult{Size: int64p(500)},
			ByOutput: map[string]fakeResult{
				"pq.png":          {Size: int64p(460)},
				"pq-nofs.png":     {Size: int64p(470)},
				"pq-esc.png":      {Size: int64p(420)},
				"pq-nofs-esc.png": {Size: int64p(420)},
			},
		})
		h.setFake("oxipng", fakeCfg{
			ByOutput: map[string]fakeResult{
				"oxi.png":     {Size: int64p(450)},
				"oxi-esc.png": {Size: int64p(390)},
			},
		})
		h.setFake("ect", fakeCfg{
			ByOutput: map[string]fakeResult{
				"ect.png":     {Size: int64p(445)},
				"ect-esc.png": {Size: int64p(380)},
			},
		})
		h.setFake("cwebp", fakeCfg{
			ByOutput: map[string]fakeResult{
				"pq-lossless.webp":     {Size: int64p(440)},
				"near.webp":            {Size: int64p(460)},
				"pure.webp":            {Size: int64p(470)},
				"pq-lossless-esc.webp": {Size: int64p(370)},
				"near-esc.webp":        {Size: int64p(430)},
				"pure-esc.webp":        {Size: int64p(440)},
			},
		})

		stdout, stderr, code := h.run("-max-bytes", "400", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("exit=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		pngOut := findOutput(t, sum, "png")
		if pngOut.Status != statusOptimised || pngOut.BytesOut != 380 || pngOut.BudgetExceeded {
			t.Fatalf("png = %+v, want 380B optimised within budget", pngOut)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Status != statusOptimised || webpOut.BytesOut != 370 || webpOut.BudgetExceeded {
			t.Fatalf("webp = %+v, want 370B optimised within budget", webpOut)
		}
		logBytes, _ := os.ReadFile(h.logPath)
		logStr := string(logBytes)
		if !strings.Contains(logStr, "oxipng\t-o\tmax\t-Z") || !strings.Contains(logStr, "ect\t-9") || !strings.Contains(logStr, "cwebp\t-lossless\t-z\t9") {
			t.Fatalf("expected escalated lossless tool flags in log:\n%s", logStr)
		}
		if strings.Contains(logStr, "pq-c") || strings.Contains(logStr, "pq-nofs-c") {
			t.Fatalf("expected no palette search after escalation fit budget; log:\n%s", logStr)
		}
	})

	t.Run("binary searches ncolors independently for PNG and Indexed WebP", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "pngquant", "oxipng", "ect", "cwebp")
		src := h.copyFixture("flat.png")
		pqMap := fakeSizeCurve("pq-c%d.png", 16, 256, func(n int) int64 { return int64(150 + n) })
		for k, v := range fakeSizeCurve("pq-nofs-c%d.png", 16, 256, func(n int) int64 { return int64(250 + n) }) {
			pqMap[k] = v
		}
		pqMap["pq.png"] = fakeResult{Size: int64p(500)}
		pqMap["pq-nofs.png"] = fakeResult{Size: int64p(500)}
		pqMap["pq-esc.png"] = fakeResult{Size: int64p(460)}
		pqMap["pq-nofs-esc.png"] = fakeResult{Size: int64p(460)}
		h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Size: int64p(500)}, ByOutput: pqMap})

		oxiMap := fakeSizeCurve("oxi-c%d.png", 16, 256, func(n int) int64 { return int64(140 + n) })
		oxiMap["oxi.png"] = fakeResult{Size: int64p(450)}
		oxiMap["oxi-esc.png"] = fakeResult{Size: int64p(420)}
		oxiMap["oxi-win.png"] = fakeResult{Size: int64p(295)}
		h.setFake("oxipng", fakeCfg{ByOutput: oxiMap})

		ectMap := fakeSizeCurve("ect-c%d.png", 16, 256, func(n int) int64 { return int64(140 + n) })
		ectMap["ect.png"] = fakeResult{Size: int64p(445)}
		ectMap["ect-esc.png"] = fakeResult{Size: int64p(410)}
		ectMap["ect-win.png"] = fakeResult{Size: int64p(290)}
		h.setFake("ect", fakeCfg{ByOutput: ectMap})

		// Indexed WebP: size(n) = 220 + n -> highest n <= 300 is n=80 (300B); thorough winner = 285B.
		webpMap := fakeSizeCurve("pq-lossless-c%d.webp", 16, 256, func(n int) int64 { return int64(220 + n) })
		webpMap["pq-lossless.webp"] = fakeResult{Size: int64p(450)}
		webpMap["near.webp"] = fakeResult{Size: int64p(460)}
		webpMap["pure.webp"] = fakeResult{Size: int64p(470)}
		webpMap["pq-lossless-esc.webp"] = fakeResult{Size: int64p(410)}
		webpMap["near-esc.webp"] = fakeResult{Size: int64p(420)}
		webpMap["pure-esc.webp"] = fakeResult{Size: int64p(430)}
		webpMap["pq-lossless-win.webp"] = fakeResult{Size: int64p(285)}
		h.setFake("cwebp", fakeCfg{ByOutput: webpMap})

		stdout, stderr, code := h.run("-max-bytes", "300", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("exit=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		pngOut := findOutput(t, sum, "png")
		if pngOut.Status != statusOptimised || pngOut.BytesOut != 290 || pngOut.BudgetExceeded || !strings.Contains(pngOut.Pipeline, "pngquant-c160") {
			t.Fatalf("png = %+v, want pngquant-c160 290B within budget", pngOut)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Status != statusOptimised || webpOut.BytesOut != 285 || webpOut.BudgetExceeded || !strings.Contains(webpOut.Pipeline, "pngquant-nofs-c80") {
			t.Fatalf("webp = %+v, want pngquant-nofs-c80 285B within budget", webpOut)
		}
		// Palette-search pngquant calls must omit --quality=65-85.
		logBytes, _ := os.ReadFile(h.logPath)
		for _, line := range strings.Split(string(logBytes), "\n") {
			if strings.HasPrefix(line, "pngquant\t") && (strings.Contains(line, "pq-c") || strings.Contains(line, "pq-nofs-c")) {
				if strings.Contains(line, "--quality=") {
					t.Fatalf("palette search call must not pass --quality: %s", line)
				}
			}
		}
	})

	t.Run("graphic PNG over budget at min ncolors commits best-effort with warning", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "pngquant", "oxipng", "cwebp")
		src := h.copyFixture("flat.png")
		pqMap := fakeSizeCurve("pq-c%d.png", 16, 256, func(n int) int64 { return int64(200 + n) })
		for k, v := range fakeSizeCurve("pq-nofs-c%d.png", 16, 256, func(n int) int64 { return int64(200 + n) }) {
			pqMap[k] = v
		}
		pqMap["pq.png"] = fakeResult{Size: int64p(450)}
		pqMap["pq-nofs.png"] = fakeResult{Size: int64p(450)}
		pqMap["pq-esc.png"] = fakeResult{Size: int64p(420)}
		pqMap["pq-nofs-esc.png"] = fakeResult{Size: int64p(420)}
		h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Size: int64p(450)}, ByOutput: pqMap})

		oxiMap := fakeSizeCurve("oxi-c%d.png", 16, 256, func(n int) int64 { return int64(180 + n) })
		oxiMap["oxi.png"] = fakeResult{Size: int64p(430)}
		oxiMap["oxi-esc.png"] = fakeResult{Size: int64p(400)}
		oxiMap["oxi-win.png"] = fakeResult{Size: int64p(196)}
		h.setFake("oxipng", fakeCfg{ByOutput: oxiMap})

		webpMap := fakeSizeCurve("pq-lossless-c%d.webp", 16, 256, func(n int) int64 { return int64(180 + n) })
		webpMap["pq-lossless.webp"] = fakeResult{Size: int64p(430)}
		webpMap["near.webp"] = fakeResult{Size: int64p(440)}
		webpMap["pure.webp"] = fakeResult{Size: int64p(450)}
		webpMap["pq-lossless-esc.webp"] = fakeResult{Size: int64p(400)}
		webpMap["near-esc.webp"] = fakeResult{Size: int64p(410)}
		webpMap["pure-esc.webp"] = fakeResult{Size: int64p(420)}
		webpMap["pq-lossless-win.webp"] = fakeResult{Size: int64p(196)}
		h.setFake("cwebp", fakeCfg{ByOutput: webpMap})

		stdout, stderr, code := h.run("-max-bytes", "150", src)
		if code != 0 {
			t.Fatalf("exit=%d, want 0 (stderr=%q)", code, stderr)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		if !sum.OK {
			t.Fatalf("expected ok=true, got %+v", sum)
		}
		pngOut := findOutput(t, sum, "png")
		if pngOut.Status != statusOptimised || pngOut.BytesOut != 196 || !pngOut.BudgetExceeded {
			t.Fatalf("png = %+v, want 196B budget_exceeded=true", pngOut)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Status != statusOptimised || webpOut.BytesOut != 196 || !webpOut.BudgetExceeded {
			t.Fatalf("webp = %+v, want 196B budget_exceeded=true", webpOut)
		}
		if !strings.Contains(stderr, "budget") {
			t.Fatalf("expected stderr budget warning, got %q", stderr)
		}
	})

	t.Run("photographic PNG keeps PNG lossless while WebP and AVIF use photo budget search", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "pngquant", "oxipng", "cwebp", "avifenc")
		src := h.copyFixture("photographic.png")
		// pngquant exits 99 -> photographic PNG.
		h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Exit: intp(99)}})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(900)}})
		h.setFake("cwebp", fakeCfg{
			ByOutput: fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(200 + q*5) }),
		})
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(380 + (50-cq)*25) }),
		})

		stdout, stderr, code := h.run("-max-bytes", "400", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("exit=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		pngOut := findOutput(t, sum, "png")
		if pngOut.Pipeline != "oxipng" || pngOut.BytesOut != 900 || pngOut.BudgetExceeded {
			t.Fatalf("png = %+v, want lossless oxipng 900B unaffected by budget", pngOut)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Pipeline != "cwebp-q40-m4" || webpOut.BytesOut != 400 || webpOut.BudgetExceeded {
			t.Fatalf("webp = %+v, want cwebp-q40-m4 400B", webpOut)
		}
		avifOut := findOutput(t, sum, "avif")
		if avifOut.Pipeline != "avifenc-cq50-s6" || avifOut.BytesOut != 380 || avifOut.BudgetExceeded {
			t.Fatalf("avif = %+v, want avifenc-cq50-s6 380B", avifOut)
		}
	})

	t.Run("borderline PNG prefers WebP candidate that meets budget over one that exceeds", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "pngquant", "oxipng", "cwebp", "avifenc")
		src := h.copyFixture("flat.png")
		// Borderline: pq.png succeeds (65-85), pq-probe.png exits 99 (85-100).
		h.setFake("pngquant", fakeCfg{
			fakeResult: fakeResult{Size: int64p(300)},
			ByOutput: map[string]fakeResult{
				"pq-probe.png": {Exit: intp(99)},
			},
		})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(280)}})
		// Graphic WebP fits <= 400 (390B), while photo WebP even at q=15 is 450B (> 400).
		webpMap := fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(435 + q) })
		webpMap["pq-lossless.webp"] = fakeResult{Size: int64p(390)}
		webpMap["near.webp"] = fakeResult{Size: int64p(420)}
		webpMap["pure.webp"] = fakeResult{Size: int64p(430)}
		h.setFake("cwebp", fakeCfg{ByOutput: webpMap})
		// AVIF at cq=60 is 395B (>= winning graphic WebP 390B -> skipped-larger-than-webp).
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(395 + (60-cq)*5) }),
		})

		stdout, stderr, code := h.run("-max-bytes", "400", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("exit=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Status != statusOptimised || webpOut.BytesOut != 390 || webpOut.BudgetExceeded || !strings.Contains(webpOut.Pipeline, "pngquant-nofs") {
			t.Fatalf("webp = %+v, want graphic 390B meeting budget", webpOut)
		}
		avifOut := findOutput(t, sum, "avif")
		if avifOut.Status != statusSkippedLargerWebP {
			t.Fatalf("avif = %+v, want skipped-larger-than-webp", avifOut)
		}
	})

	t.Run("borderline PNG picks photo WebP when photo meets budget and graphic exceeds", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "pngquant", "oxipng", "cwebp", "avifenc")
		src := h.copyFixture("flat.png")
		pqMap := fakeSizeCurve("pq-nofs-c%d.png", 16, 256, func(n int) int64 { return int64(420 + n) })
		pqMap["pq-probe.png"] = fakeResult{Exit: intp(99)}
		h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Size: int64p(300)}, ByOutput: pqMap})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(280)}})
		// Graphic WebP even at min ncolors is 416B (> 400); photo WebP fits at 395B (<= 400).
		webpMap := fakeSizeCurve("photo-q%d.webp", 15, 95, func(q int) int64 { return int64(395 + (q-60)*20) })
		for k, v := range fakeSizeCurve("pq-lossless-c%d.webp", 16, 256, func(n int) int64 { return int64(400 + n) }) {
			webpMap[k] = v
		}
		webpMap["pq-lossless.webp"] = fakeResult{Size: int64p(450)}
		webpMap["near.webp"] = fakeResult{Size: int64p(460)}
		webpMap["pure.webp"] = fakeResult{Size: int64p(470)}
		webpMap["pq-lossless-esc.webp"] = fakeResult{Size: int64p(440)}
		webpMap["near-esc.webp"] = fakeResult{Size: int64p(450)}
		webpMap["pure-esc.webp"] = fakeResult{Size: int64p(460)}
		webpMap["pq-lossless-win.webp"] = fakeResult{Size: int64p(416)}
		h.setFake("cwebp", fakeCfg{ByOutput: webpMap})
		h.setFake("avifenc", fakeCfg{
			ByOutput: fakeSizeCurve("photo-cq%d.avif", 12, 60, func(cq int) int64 { return int64(350 + (40-cq)*60) }),
		})

		stdout, stderr, code := h.run("-max-bytes", "400", src)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("exit=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		webpOut := findOutput(t, sum, "webp")
		if webpOut.Status != statusOptimised || webpOut.BytesOut != 395 || webpOut.BudgetExceeded || !strings.HasPrefix(webpOut.Pipeline, "cwebp-q") {
			t.Fatalf("webp = %+v, want photo 395B meeting budget", webpOut)
		}
		avifOut := findOutput(t, sum, "avif")
		if avifOut.Status != statusOptimised || avifOut.BytesOut != 350 {
			t.Fatalf("avif = %+v, want 350B optimised", avifOut)
		}
	})

	t.Run("GIF SVG and ICO are unaffected by -max-bytes", func(t *testing.T) {
		t.Parallel()
		h := newHarness(t, "gifsicle", "gif2webp", "svgo", "oxipng", "pngquant", "icotool")
		h.copyFixture("image.svg")
		h.copyFixture("multi.ico")
		// Create a tiny valid GIF in work dir.
		gifPath := filepath.Join(h.work, "anim.gif")
		g := &gif.GIF{
			Config: image.Config{Width: 4, Height: 4},
			Image: []*image.Paletted{
				image.NewPaletted(image.Rect(0, 0, 4, 4), color.Palette{color.RGBA{255, 0, 0, 255}}),
			},
			Delay: []int{0},
		}
		var gb bytes.Buffer
		if err := gif.EncodeAll(&gb, g); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(gifPath, gb.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		h.setFake("gifsicle", fakeCfg{fakeResult: fakeResult{Size: int64p(30)}})
		h.setFake("gif2webp", fakeCfg{fakeResult: fakeResult{Size: int64p(25)}})
		h.setFake("svgo", fakeCfg{fakeResult: fakeResult{Size: int64p(80)}})
		h.setFake("pngquant", fakeCfg{fakeResult: fakeResult{Size: int64p(50)}})
		h.setFake("oxipng", fakeCfg{fakeResult: fakeResult{Size: int64p(40)}})

		stdout, stderr, code := h.run("-max-bytes", "10", h.work)
		if code != 0 || hasUnexpectedStderr(stderr) {
			t.Fatalf("exit=%d stderr=%q stdout=%s", code, stderr, stdout)
		}
		var sum Summary
		if err := json.Unmarshal(stdout, &sum); err != nil {
			t.Fatalf("parse manifest: %v", err)
		}
		for _, item := range sum.Items {
			for _, o := range item.Outputs {
				if o.BudgetExceeded || o.TargetMissed {
					t.Fatalf("untouched format output unexpectedly flagged: %+v", o)
				}
			}
		}
	})
}
