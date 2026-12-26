package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/samyfodil/wazy"
)

var (
	wasmFixtureOnce sync.Once
	wasmFixturePath string
	wasmFixtureErr  error
)

// buildWasmFixture compiles the tiny WASI Preview 1 fixture under
// testdata/wasmfixture once per test run (disk-cached by source hash)
// and returns its path.
func buildWasmFixture(t *testing.T) string {
	t.Helper()
	wasmFixtureOnce.Do(func() {
		src, err := os.ReadFile(filepath.Join("testdata", "wasmfixture", "main.go"))
		if err != nil {
			wasmFixtureErr = err
			return
		}
		sum := sha256.Sum256(src)
		dir := filepath.Join(os.TempDir(), "picrunch-wasmfixture-"+hex.EncodeToString(sum[:])[:16])
		out := filepath.Join(dir, "fixture.wasm")
		if st, err := os.Stat(out); err == nil && st.Size() > 0 {
			wasmFixturePath = out
			return
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			wasmFixtureErr = err
			return
		}
		tmpOut := filepath.Join(dir, fmt.Sprintf(".tmp-%d.wasm", os.Getpid()))
		out = tmpOut
		cmd := exec.Command("go", "build", "-o", out, "./testdata/wasmfixture")
		cmd.Env = append(os.Environ(), "GOOS=wasip1", "GOARCH=wasm", "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			wasmFixtureErr = err
			t.Logf("wasmfixture build: %s", b)
			return
		}
		final := filepath.Join(dir, "fixture.wasm")
		if err := os.Rename(tmpOut, final); err != nil {
			wasmFixtureErr = err
			return
		}
		wasmFixturePath = final
	})
	if wasmFixtureErr != nil {
		t.Fatalf("build wasmfixture: %v", wasmFixtureErr)
	}
	return wasmFixturePath
}

// wasmToolCopy installs the fixture under dir/<tool>.wasm and returns its path.
func wasmToolCopy(t *testing.T, dir, tool string) string {
	t.Helper()
	dst := filepath.Join(dir, tool+".wasm")
	b, err := os.ReadFile(buildWasmFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dst
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestWasmRunnerCopyAcrossMounts: the guest reads an input from the
// read-only source mount and writes its output to the read-write
// staging mount, with host paths rewritten to virtual POSIX paths.
func TestWasmRunnerCopyAcrossMounts(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	tmpDir := filepath.Join(root, "staging")
	in := filepath.Join(srcDir, "input.bin")
	writeTestFile(t, in, "hello wasm")
	wasm := wasmToolCopy(t, root, "pngquant")
	out := filepath.Join(tmpDir, "sub", "out.bin")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatal(err)
	}

	stdout, _, code, err := runWasmModule(wasm, "--output", out, "--", in)
	if err != nil || code != 0 {
		t.Fatalf("run code=%d err=%v stdout=%q", code, err, stdout)
	}
	if stdout != "wasmfixture ok\n" {
		t.Fatalf("stdout=%q, want guest stdout", stdout)
	}
	got, err := os.ReadFile(out)
	if err != nil || string(got) != "hello wasm" {
		t.Fatalf("output=%q err=%v, want copied input", got, err)
	}

	// GOTCHA guard: when the input comes from staging it is already a
	// copied work file, so the run should still work.
	staged := filepath.Join(tmpDir, "staged.bin")
	writeTestFile(t, staged, "staged bytes")
	out2 := filepath.Join(tmpDir, "out2.bin")
	_, _, code, err = runWasmModule(wasm, "--output", out2, "--", staged)
	if err != nil || code != 0 {
		t.Fatalf("staging-input run code=%d err=%v", code, err)
	}
	if got, _ := os.ReadFile(out2); string(got) != "staged bytes" {
		t.Fatalf("staging output=%q", got)
	}
}

// TestWasmRunnerArgvRewritingAndSingleThreaded: the guest sees virtual
// POSIX paths (no host separators or roots) and single-threaded flags
// (--jobs pinned to 1, -mt dropped) for a wasm avifenc invocation.
func TestWasmRunnerArgvRewritingAndSingleThreaded(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	tmpDir := filepath.Join(root, "staging")
	in := filepath.Join(srcDir, "argvdump.bin")
	writeTestFile(t, in, "ignored")
	wasm := wasmToolCopy(t, root, "avifenc")
	out := filepath.Join(tmpDir, "photo.avif")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// avifenc positional shape with thread flags the host would pass natively.
	_, _, code, err := runWasmModule(wasm, "-s", "6", "--jobs", "4", "-mt", in, out)
	if err != nil || code != 0 {
		t.Fatalf("run code=%d err=%v", code, err)
	}
	dump, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	argv := string(dump)
	for _, want := range []string{"/src/argvdump.bin", "/tmp/photo.avif", "--jobs 1"} {
		if !strings.Contains(argv, want) {
			t.Fatalf("guest argv %q missing %q", argv, want)
		}
	}
	for _, bad := range []string{srcDir, tmpDir, "-mt", "--jobs 4"} {
		if strings.Contains(argv, bad) {
			t.Fatalf("guest argv %q leaks %q", argv, bad)
		}
	}
}

// TestWasmRunnerReadOnlySourceMount: a guest write beside its read-only
// input must fail (exit 9 is the fixture's "write succeeded" signal),
// and no file may appear in the host source directory.
func TestWasmRunnerReadOnlySourceMount(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	tmpDir := filepath.Join(root, "staging")
	in := filepath.Join(srcDir, "readonly.bin")
	writeTestFile(t, in, "do not touch")
	wasm := wasmToolCopy(t, root, "jpegtran")
	out := filepath.Join(tmpDir, "out.jpg")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}

	_, _, code, err := runWasmModule(wasm, "-outfile", out, in)
	if err != nil || code != 0 {
		t.Fatalf("run code=%d err=%v, want 0 (guest write to source must fail silently)", code, err)
	}
	if _, err := os.Stat(filepath.Join(srcDir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("guest wrote into read-only source dir (err=%v)", err)
	}
}

// TestWasmRunnerExitCodePropagation: a guest proc_exit(7) surfaces as
// exit code 7 through the commandRunner seam, like a native process.
func TestWasmRunnerExitCodePropagation(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	tmpDir := filepath.Join(root, "staging")
	in := filepath.Join(srcDir, "exit7.bin")
	writeTestFile(t, in, "boom")
	wasm := wasmToolCopy(t, root, "cjpeg")
	out := filepath.Join(tmpDir, "out.jpg")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}

	_, _, code, err := runWasmModule(wasm, "-outfile", out, in)
	if code != 7 || err == nil {
		t.Fatalf("run code=%d err=%v, want 7 from proc_exit", code, err)
	}
}

// TestWasmRunnerConcurrentWorkers: concurrent invocations of the same
// compiled module (shared cache, fresh instance per call) all succeed.
func TestWasmRunnerConcurrentWorkers(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	tmpDir := filepath.Join(root, "staging")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wasm := wasmToolCopy(t, root, "pngquant")

	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			in := filepath.Join(srcDir, fmt.Sprintf("in%d.bin", i))
			out := filepath.Join(tmpDir, fmt.Sprintf("out%d.bin", i))
			content := fmt.Sprintf("payload-%d", i)
			if err := os.MkdirAll(srcDir, 0o755); err != nil {
				errs <- err
				return
			}
			if err := os.WriteFile(in, []byte(content), 0o644); err != nil {
				errs <- err
				return
			}
			_, _, code, err := runWasmModule(wasm, "--output", out, "--", in)
			if err != nil || code != 0 {
				errs <- err
				return
			}
			got, err := os.ReadFile(out)
			if err != nil || string(got) != content {
				errs <- err
				return
			}
			errs <- nil
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent run: %v", err)
		}
	}
}

// TestLookToolNativeThenWasmPrecedence: every native tier (including
// system PATH) beats a .wasm module in any tool directory; .wasm is
// only a fallback when no native binary exists anywhere. Not parallel:
// it isolates PATH with t.Setenv.
func TestLookToolNativeThenWasmPrecedence(t *testing.T) {
	// Isolate system PATH so no host tool leaks into the earlier tiers.
	t.Setenv("PATH", t.TempDir())
	envDir := t.TempDir()
	userDir := t.TempDir()
	localDir := t.TempDir()
	dirs := []toolDir{{envDir, toolSourceEnv}, {userDir, toolSourceUser}, {localDir, toolSourceLocal}}

	wasm := func(dir, name string) string {
		p := filepath.Join(dir, name+".wasm")
		writeTestFile(t, p, "wasm")
		return p
	}
	native := func(dir, name string) string {
		p := filepath.Join(dir, exeName(name))
		writeTestFile(t, p, "native")
		return p
	}

	// Wasm-only falls back with source "wasm".
	wasm(envDir, toolPngquant)
	if p, src := lookToolNativeThenWasm(dirs, toolPngquant); src != toolSourceWasm || p != filepath.Join(envDir, "pngquant.wasm") {
		t.Fatalf("wasm fallback got (%q,%q)", p, src)
	}

	// Native in the lowest tool tier beats wasm in the env tier.
	wasm(envDir, toolAvifenc)
	wantNative := native(localDir, toolAvifenc)
	if p, src := lookToolNativeThenWasm(dirs, toolAvifenc); p != wantNative || src != toolSourceLocal {
		t.Fatalf("native-over-wasm got (%q,%q), want (%q,%q)", p, src, wantNative, toolSourceLocal)
	}

	// Native in the same dir beats wasm beside it.
	native(envDir, toolPngquant)
	if p, src := lookToolNativeThenWasm(dirs, toolPngquant); src != toolSourceEnv || p != filepath.Join(envDir, exeName(toolPngquant)) {
		t.Fatalf("same-dir native got (%q,%q)", p, src)
	}

	// System PATH native beats wasm in a tool dir.
	sysDir := t.TempDir()
	sysTool := filepath.Join(sysDir, exeName(toolCwebp))
	writeTestFile(t, sysTool, "sys")
	if err := os.Chmod(sysTool, 0o755); err != nil {
		t.Fatal(err)
	}
	wasm(envDir, toolCwebp)
	t.Setenv("PATH", sysDir)
	if p, src := lookToolNativeThenWasm(dirs, toolCwebp); src != toolSourceSystem || p != filepath.Join(sysDir, exeName(toolCwebp)) {
		t.Fatalf("system-over-wasm got (%q,%q)", p, src)
	}

	// Nothing anywhere is missing (PATH is the isolated sysDir here).
	if p, src := lookToolNativeThenWasm(dirs, toolOxipng); p != "" || src != toolSourceMissing {
		t.Fatalf("absent tool got (%q,%q)", p, src)
	}
}

// TestCjpegWasmOverridesStockNative: when the resolved native cjpeg
// probes as stock and a cjpeg.wasm candidate exists, the registry
// swaps to the wasm module (source "wasm") and reports suitable,
// probing the real fixture module through wazy.
func TestCjpegWasmOverridesStockNative(t *testing.T) {
	t.Parallel()
	wasmPath := wasmToolCopy(t, t.TempDir(), toolCjpeg)
	nativeProbes := 0
	reg := newToolRegistry("", func(name string) (string, string) {
		if name == toolCjpeg {
			return "/fake/bin/cjpeg", toolSourceEnv
		}
		return "", toolSourceMissing
	}, func(name string, args ...string) (string, string, int, error) {
		nativeProbes++
		return "", "", 1, nil // stock libjpeg stand-in: rejects JPEG input
	})
	reg.cjpegWasmPath = wasmPath

	if nativeProbes != 0 {
		t.Fatalf("cjpeg probed eagerly (%d times)", nativeProbes)
	}
	if got := reg.CjpegSuitability(); got != cjpegSuitable {
		t.Fatalf("suitability=%q, want suitable via cjpeg.wasm", got)
	}
	if reg.Path(toolCjpeg) != wasmPath {
		t.Fatalf("cjpeg path=%q, want wasm %q", reg.Path(toolCjpeg), wasmPath)
	}
	if st := reg.Status()[toolCjpeg]; st.Source != toolSourceWasm || st.Path != wasmPath {
		t.Fatalf("cjpeg status=%+v, want source wasm at %q", st, wasmPath)
	}
	if !reg.CjpegSuitable() || nativeProbes != 1 {
		t.Fatalf("expected one memoized native probe, got %d", nativeProbes)
	}
}

// TestCjpegSuitableNativeBeatsWasm: a suitable native cjpeg keeps
// winning over an installed cjpeg.wasm.
func TestCjpegSuitableNativeBeatsWasm(t *testing.T) {
	t.Parallel()
	reg := newToolRegistry("", func(name string) (string, string) {
		if name == toolCjpeg {
			return "/fake/bin/cjpeg", toolSourceEnv
		}
		return "", toolSourceMissing
	}, func(name string, args ...string) (string, string, int, error) {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-outfile" {
				_ = os.WriteFile(args[i+1], []byte("jpg"), 0o644)
			}
		}
		return "", "", 0, nil
	})
	reg.cjpegWasmPath = wasmToolCopy(t, t.TempDir(), toolCjpeg)

	if got := reg.CjpegSuitability(); got != cjpegSuitable {
		t.Fatalf("suitability=%q, want suitable", got)
	}
	if reg.Path(toolCjpeg) != "/fake/bin/cjpeg" {
		t.Fatalf("cjpeg path=%q, want native", reg.Path(toolCjpeg))
	}
	if st := reg.Status()[toolCjpeg]; st.Source != toolSourceEnv {
		t.Fatalf("cjpeg status=%+v, want native env-override", st)
	}
}

func removeFakeTool(t *testing.T, h *harness, tool string) {
	t.Helper()
	if err := os.Remove(filepath.Join(h.binDir, exeName(tool))); err != nil {
		t.Fatal(err)
	}
}

func installWasmTool(t *testing.T, h *harness, tool string) string {
	t.Helper()
	return wasmToolCopy(t, h.binDir, tool)
}

func doctorReport(t *testing.T, h *harness) doctorReportData {
	t.Helper()
	stdout, stderr, code := h.run("doctor")
	if code != 0 {
		t.Fatalf("doctor exit=%d stderr=%q", code, stderr)
	}
	var rep doctorReportData
	if err := json.Unmarshal(stdout, &rep); err != nil {
		t.Fatalf("doctor JSON: %v\nstdout=%s", err, stdout)
	}
	return rep
}

// TestBlackBoxDoctorWasmFallback: a tool present only as <tool>.wasm
// resolves with source "wasm" and is not missing; a native binary
// beside it wins.
func TestBlackBoxDoctorWasmFallback(t *testing.T) {
	t.Parallel()
	h := newHarness(t, toolPngquant)
	removeFakeTool(t, h, toolPngquant)
	wasmPath := installWasmTool(t, h, toolPngquant)

	rep := doctorReport(t, h)
	st := rep.Tools[toolPngquant]
	if st.Source != toolSourceWasm || st.Path != wasmPath {
		t.Fatalf("pngquant status=%+v, want wasm at %q", st, wasmPath)
	}
	for _, name := range rep.MissingCore {
		if name == toolPngquant {
			t.Fatalf("pngquant wrongly missing with wasm present: %v", rep.MissingCore)
		}
	}

	// Native beside the wasm wins.
	if err := os.WriteFile(filepath.Join(h.binDir, exeName(toolPngquant)), []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	st = doctorReport(t, h).Tools[toolPngquant]
	if st.Source != toolSourceEnv {
		t.Fatalf("pngquant status=%+v, want native env-override over wasm", st)
	}
}

// TestBlackBoxCjpegWasmOverridesStock: stock native cjpeg plus
// cjpeg.wasm gives doctor source "wasm" / suitability "suitable" and
// the JPEG lane keeps its native pipeline name "mozjpeg-q80" while
// running through wazy. A suitable native cjpeg keeps winning.
func TestBlackBoxCjpegWasmOverridesStock(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stockCjpeg(h)
	wasmPath := installWasmTool(t, h, toolCjpeg)
	removeFakeTool(t, h, toolEct)

	rep := doctorReport(t, h)
	st := rep.Tools[toolCjpeg]
	if st.Source != toolSourceWasm || st.Path != wasmPath {
		t.Fatalf("cjpeg status=%+v, want wasm at %q", st, wasmPath)
	}
	if rep.CjpegSuitability != cjpegSuitable {
		t.Fatalf("cjpeg_suitability=%q, want suitable via cjpeg.wasm", rep.CjpegSuitability)
	}

	src := h.copyFixture("photo.jpg")
	sum := h.runOK(src)
	jpgOut := findOutput(t, sum, "jpeg")
	if !strings.Contains(jpgOut.Pipeline, "mozjpeg-q80") {
		t.Fatalf("jpeg pipeline=%q, want mozjpeg-q80 lane through wasm", jpgOut.Pipeline)
	}

	// Suitable native cjpeg (default fake accepts JPEG) beats cjpeg.wasm.
	h2 := newHarness(t)
	installWasmTool(t, h2, toolCjpeg)
	rep2 := doctorReport(t, h2)
	st2 := rep2.Tools[toolCjpeg]
	if st2.Source != toolSourceEnv || rep2.CjpegSuitability != cjpegSuitable {
		t.Fatalf("suitable native status=%+v suitability=%q, want env-override/suitable", st2, rep2.CjpegSuitability)
	}
}

// runFixtureOnce compiles bin on r and instantiates it with stdout captured.
func runFixtureOnce(t *testing.T, ctx context.Context, r wazy.Runtime, bin []byte) string {
	t.Helper()
	compiled, err := r.CompileModule(ctx, bin)
	if err != nil {
		t.Fatalf("CompileModule: %v", err)
	}
	dir := t.TempDir()
	writeTestFile(t, filepath.Join(dir, "in.bin"), "cache-test")
	var stdout bytes.Buffer
	cfg := wazy.NewModuleConfig().
		WithName("").
		WithArgs("fixture", "-o", "/tmp/out.bin", "/tmp/in.bin").
		WithStdout(&stdout).
		WithFSConfig(wazy.NewFSConfig().WithDirMount(dir, "/tmp"))
	mod, err := r.InstantiateModule(ctx, compiled, cfg)
	if mod != nil {
		_ = mod.Close(ctx)
	}
	if err != nil {
		t.Fatalf("InstantiateModule: %v", err)
	}
	return stdout.String()
}

// TestWasmRuntimeDiskCache verifies that newWasmRuntime populates the cache
// directory, reuses it across fresh runtimes, and falls back silently to
// in-memory compilation when the cache path cannot be created (e.g., ENOTDIR
// beneath a regular file, which fails even as root).
func TestWasmRuntimeDiskCache(t *testing.T) {
	t.Parallel()
	bin, err := os.ReadFile(buildWasmFixture(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	cacheDir := filepath.Join(t.TempDir(), "wasm-cache")
	r1 := newWasmRuntime(ctx, cacheDir)
	defer func() { _ = r1.Close(ctx) }()
	if got := runFixtureOnce(t, ctx, r1, bin); got != "wasmfixture ok\n" {
		t.Fatalf("r1 stdout=%q, want %q", got, "wasmfixture ok\n")
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("cacheDir %q not populated: entries=%d err=%v", cacheDir, len(entries), err)
	}

	r2 := newWasmRuntime(ctx, cacheDir)
	defer func() { _ = r2.Close(ctx) }()
	if got := runFixtureOnce(t, ctx, r2, bin); got != "wasmfixture ok\n" {
		t.Fatalf("r2 stdout=%q, want %q", got, "wasmfixture ok\n")
	}

	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	writeTestFile(t, blocker, "x")
	badCache := filepath.Join(blocker, "wasm-cache")
	r3 := newWasmRuntime(ctx, badCache)
	defer func() { _ = r3.Close(ctx) }()
	if got := runFixtureOnce(t, ctx, r3, bin); got != "wasmfixture ok\n" {
		t.Fatalf("r3 fallback stdout=%q, want %q", got, "wasmfixture ok\n")
	}
	if _, err := os.Stat(badCache); err == nil {
		t.Fatalf("expected badCache %q not to exist", badCache)
	}
}

func runWithCacheEnv(t *testing.T, h *harness, xdgCache string, args ...string) Summary {
	t.Helper()
	cmd := exec.Command(h.picrunch, args...)
	cmd.Dir = h.work
	env := []string{
		"PICRUNCH_BIN_DIR=" + h.binDir,
		"PICRUNCH_FAKE_CONFIG=" + h.cfgPath,
		"PICRUNCH_FAKE_LOG=" + h.logPath,
		"PATH=" + h.emptyPath,
		"XDG_CACHE_HOME=" + xdgCache,
	}
	if runtime.GOOS == "windows" {
		env = append(env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"), "LOCALAPPDATA="+xdgCache)
	}
	cmd.Env = env
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	if err != nil {
		t.Fatalf("picrunch %v (XDG_CACHE_HOME=%s) failed: %v stderr=%q", args, xdgCache, err, stderr.String())
	}
	var sum Summary
	if err := json.Unmarshal(stdout, &sum); err != nil {
		t.Fatalf("picrunch %v manifest: %v\nstdout=%s stderr=%q", args, err, stdout, stderr.String())
	}
	return sum
}

// TestBlackBoxWasmDiskCache verifies that running a .wasm tool populates
// $XDG_CACHE_HOME/picrunch/wasm-cache, and an unwritable XDG_CACHE_HOME
// falls back silently to in-memory compilation with exit 0 and valid Manifest.
func TestBlackBoxWasmDiskCache(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	stockCjpeg(h)
	installWasmTool(t, h, toolCjpeg)
	removeFakeTool(t, h, toolEct)
	src := h.copyFixture("photo.jpg")

	cacheHome := t.TempDir()
	sum := runWithCacheEnv(t, h, cacheHome, src)
	if jpgOut := findOutput(t, sum, "jpeg"); !strings.Contains(jpgOut.Pipeline, "mozjpeg-q80") {
		t.Fatalf("jpeg pipeline=%q, want mozjpeg-q80 lane through wasm", jpgOut.Pipeline)
	}
	wasmCacheDir := filepath.Join(cacheHome, "picrunch", "wasm-cache")
	entries, err := os.ReadDir(wasmCacheDir)
	if err != nil || len(entries) == 0 {
		t.Fatalf("wasmCacheDir %q not populated: entries=%d err=%v", wasmCacheDir, len(entries), err)
	}

	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	writeTestFile(t, blocker, "x")
	sumFallback := runWithCacheEnv(t, h, blocker, src)
	if jpgOut := findOutput(t, sumFallback, "jpeg"); !strings.Contains(jpgOut.Pipeline, "mozjpeg-q80") {
		t.Fatalf("fallback jpeg pipeline=%q, want mozjpeg-q80 lane through wasm", jpgOut.Pipeline)
	}
}
