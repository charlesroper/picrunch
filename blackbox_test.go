package main

// Black-box CLI tests: run the compiled picrunch binary as a subprocess in a
// temporary directory and assert only on output files, the JSON manifest,
// stderr and exit code. Fake encoders (testdata/fake) are injected through
// the PICRUNCH_BIN_DIR tool-directory override; PATH points at an empty
// directory so no real system tool can leak in.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"
)

// allToolNames derives the fake-tool set from discoverTools(), the tool
// inventory, so a newly resolved encoder gets a fake automatically.
func allToolNames() []string {
	_, _, status := discoverTools()
	names := make([]string, 0, len(status))
	for name := range status {
		names = append(names, name)
	}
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

func ensureBuilt(t *testing.T) (picrunch, fake string) {
	t.Helper()
	buildOnce.Do(func() {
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
	})
	if buildErr != nil {
		t.Fatalf("black-box build: %v", buildErr)
	}
	return builtPicrunch, builtFake
}

// fakeResult/fakeCfg mirror the JSON shape testdata/fake reads; keep in sync.
type fakeResult struct {
	Size   *int64   `json:"size,omitempty"`
	Exit   *int     `json:"exit,omitempty"`
	Metric *float64 `json:"metric,omitempty"`
}

type fakeCfg struct {
	fakeResult
	ByOutput map[string]fakeResult `json:"by_output,omitempty"`
	Sequence []fakeResult          `json:"sequence,omitempty"`
}

func int64p(v int64) *int64     { return &v }
func intp(v int) *int           { return &v }
func floatp(v float64) *float64 { return &v }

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
	b, err := os.ReadFile(filepath.Join("testdata", "fixtures", name))
	if err != nil {
		h.t.Fatal(err)
	}
	p := filepath.Join(h.work, name)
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

func (h *harness) run(args ...string) ([]byte, string, int) {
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

func TestBlackBoxFlatPNG(t *testing.T) {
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

func TestBlackBoxPhotographicPNG(t *testing.T) {
	h := newHarness(t)
	src := h.copyFixture("photographic.png")

	// Quantiser refuses the image (exit 99 on its first invocation):
	// photographic PNG track.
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

// jpegPhotoFakes presets the JPEG lanes as fixed proportions of the source
// size: cjpeg 50%, then ect rewriting its copy to 40%, WebP at 30%.
func jpegPhotoFakes(h *harness, srcSize int64) {
	h.setFake("cjpeg", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize / 2)}})
	h.setFake("ect", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize * 2 / 5)}})
	h.setFake("cwebp", fakeCfg{fakeResult: fakeResult{Size: int64p(srcSize * 3 / 10)}})
}

func TestBlackBoxJPEGPhoto(t *testing.T) {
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

func TestBlackBoxICO(t *testing.T) {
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

func TestBlackBoxPerceptualMetricToolFailureDegrades(t *testing.T) {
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
	jpgOut := findOutput(t, sum, "jpeg")
	if jpgOut.Status != "optimised" || jpgOut.Metric != 0.001 {
		t.Fatalf("jpeg output = %+v, want optimised with dssim metric 0.001", jpgOut)
	}
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg") {
		t.Fatalf("jpeg pipeline %q, want perceptual mozjpeg lane", jpgOut.Pipeline)
	}
}

func TestBlackBoxDryRunWritesNothing(t *testing.T) {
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
