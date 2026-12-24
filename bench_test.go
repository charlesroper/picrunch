//go:build bench

package main

import (
	"bytes"
	"encoding/binary"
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
	"strings"
	"syscall"
	"testing"
	"time"
)

const (
	benchEnvCorpus      = "PICRUNCH_BENCH_CORPUS"
	benchEnvBin         = "PICRUNCH_BENCH_BIN"
	benchEnvBinDir      = "PICRUNCH_BENCH_BIN_DIR"
	benchEnvCacheDir    = "PICRUNCH_BENCH_CACHE_DIR"
	benchEnvBaseline    = "PICRUNCH_BENCH_BASELINE"
	benchEnvOut         = "PICRUNCH_BENCH_OUT"
	benchEnvSingleImage = "PICRUNCH_BENCH_SINGLE_IMAGE"

	benchMaxByteDrift        = 0.01
	benchMaxDSSIMDrift       = 0.0005
	benchMaxSSIMULACRA2Drift = 0.5
)

type benchOutputSnapshot struct {
	Target         string  `json:"target"`
	Format         string  `json:"format"`
	Status         string  `json:"status,omitempty"`
	Path           string  `json:"path,omitempty"`
	BytesOut       int64   `json:"bytes_out"`
	DSSIM          float64 `json:"dssim,omitempty"`
	HasDSSIM       bool    `json:"has_dssim,omitempty"`
	SSIMULACRA2    float64 `json:"ssimulacra2,omitempty"`
	HasSSIMULACRA2 bool    `json:"has_ssimulacra2,omitempty"`
}

const (
	violationExitCode         = "exit-code"
	violationMissingFile      = "missing-file"
	violationMissingOutput    = "missing-output"
	violationStatusMismatch   = "status-mismatch"
	violationEmptyOutput      = "empty-output"
	violationCorruptOutput    = "corrupt-output"
	violationSizeDrift        = "size-drift"
	violationDSSIMDrift       = "dssim-drift"
	violationSSIMULACRA2Drift = "ssimulacra2-drift"
)

type benchFileSnapshot struct {
	Source   string                `json:"source"`
	ExitCode int                   `json:"exit_code"`
	Outputs  []benchOutputSnapshot `json:"outputs"`
	Error    string                `json:"error,omitempty"`
}

type benchSnapshot struct {
	ExitCode int                          `json:"exit_code"`
	Manifest *Summary                     `json:"manifest,omitempty"`
	Files    map[string]benchFileSnapshot `json:"files"`
}

type invariantViolation struct {
	File    string
	Kind    string
	Message string
}

func (v invariantViolation) String() string {
	if v.File != "" {
		return fmt.Sprintf("%s [%s]: %s", v.File, v.Kind, v.Message)
	}
	return fmt.Sprintf("[%s]: %s", v.Kind, v.Message)
}

func validateOutputBytes(format string, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("output is empty")
	}
	switch strings.ToLower(format) {
	case "png":
		if _, err := png.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("undecodable png: %w", err)
		}
	case "jpg", "jpeg":
		if _, err := jpeg.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("undecodable jpeg: %w", err)
		}
	case "gif":
		if _, err := gif.Decode(bytes.NewReader(data)); err != nil {
			return fmt.Errorf("undecodable gif: %w", err)
		}
	case "webp":
		if len(data) < 12 || string(data[0:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
			return fmt.Errorf("corrupt webp header")
		}
	case "avif":
		if len(data) < 12 || string(data[4:8]) != "ftyp" {
			return fmt.Errorf("corrupt avif header")
		}
	case "ico":
		if len(data) < 6 || binary.LittleEndian.Uint16(data[0:2]) != 0 || binary.LittleEndian.Uint16(data[2:4]) != 1 || binary.LittleEndian.Uint16(data[4:6]) == 0 {
			return fmt.Errorf("corrupt ico header")
		}
	}
	return nil
}

func isSkippedStatus(status string) bool {
	return status == statusSkipped || status == statusSkippedLargerWebP
}

func checkInvariants(baseline, candidate benchSnapshot) []invariantViolation {
	var violations []invariantViolation

	if baseline.ExitCode != candidate.ExitCode {
		violations = append(violations, invariantViolation{
			Kind:    violationExitCode,
			Message: fmt.Sprintf("exit code mismatch: baseline=%d candidate=%d", baseline.ExitCode, candidate.ExitCode),
		})
	}

	for name, bFile := range baseline.Files {
		cFile, ok := candidate.Files[name]
		if !ok {
			violations = append(violations, invariantViolation{
				File:    name,
				Kind:    violationMissingFile,
				Message: "missing from candidate snapshot",
			})
			continue
		}
		if bFile.ExitCode != cFile.ExitCode {
			violations = append(violations, invariantViolation{
				File:    name,
				Kind:    violationExitCode,
				Message: fmt.Sprintf("file exit code mismatch: baseline=%d candidate=%d", bFile.ExitCode, cFile.ExitCode),
			})
		}
		// Exit 99 (pngquant photographic refusal) is an expected terminal outcome.
		if bFile.ExitCode == 99 && cFile.ExitCode == 99 {
			continue
		}

		cByTarget := make(map[string]benchOutputSnapshot, len(cFile.Outputs))
		for _, out := range cFile.Outputs {
			cByTarget[out.Target] = out
		}
		for _, bOut := range bFile.Outputs {
			cOut, ok := cByTarget[bOut.Target]
			if !ok {
				violations = append(violations, invariantViolation{
					File:    name,
					Kind:    violationMissingOutput,
					Message: fmt.Sprintf("missing output %s", bOut.Target),
				})
				continue
			}
			if bOut.Status != cOut.Status {
				violations = append(violations, invariantViolation{
					File:    name,
					Kind:    violationStatusMismatch,
					Message: fmt.Sprintf("output %s status mismatch: baseline=%q candidate=%q", cOut.Target, bOut.Status, cOut.Status),
				})
			}
			if isSkippedStatus(bOut.Status) || isSkippedStatus(cOut.Status) {
				continue
			}
			if cOut.BytesOut <= 0 {
				violations = append(violations, invariantViolation{
					File:    name,
					Kind:    violationEmptyOutput,
					Message: fmt.Sprintf("output %s has %d bytes", cOut.Target, cOut.BytesOut),
				})
				continue
			}
			if cOut.Path != "" {
				data, err := os.ReadFile(cOut.Path)
				if err != nil {
					violations = append(violations, invariantViolation{
						File:    name,
						Kind:    violationCorruptOutput,
						Message: fmt.Sprintf("read output %s: %v", cOut.Target, err),
					})
				} else if err := validateOutputBytes(cOut.Format, data); err != nil {
					violations = append(violations, invariantViolation{
						File:    name,
						Kind:    violationCorruptOutput,
						Message: fmt.Sprintf("output %s: %v", cOut.Target, err),
					})
				}
			}
			if bOut.BytesOut > 0 {
				drift := math.Abs(float64(cOut.BytesOut-bOut.BytesOut)) / float64(bOut.BytesOut)
				if drift > benchMaxByteDrift {
					violations = append(violations, invariantViolation{
						File: name,
						Kind: violationSizeDrift,
						Message: fmt.Sprintf("output %s byte drift %.2f%% exceeds ±%.2f%% (baseline=%d candidate=%d)",
							cOut.Target, drift*100, benchMaxByteDrift*100, bOut.BytesOut, cOut.BytesOut),
					})
				}
			}
			if bOut.HasDSSIM && cOut.HasDSSIM {
				drift := math.Abs(cOut.DSSIM - bOut.DSSIM)
				if drift > benchMaxDSSIMDrift {
					violations = append(violations, invariantViolation{
						File: name,
						Kind: violationDSSIMDrift,
						Message: fmt.Sprintf("output %s DSSIM drift %.6f exceeds ±%.4f (baseline=%.6f candidate=%.6f)",
							cOut.Target, drift, benchMaxDSSIMDrift, bOut.DSSIM, cOut.DSSIM),
					})
				}
			}
			if bOut.HasSSIMULACRA2 && cOut.HasSSIMULACRA2 {
				drift := math.Abs(cOut.SSIMULACRA2 - bOut.SSIMULACRA2)
				if drift > benchMaxSSIMULACRA2Drift {
					violations = append(violations, invariantViolation{
						File: name,
						Kind: violationSSIMULACRA2Drift,
						Message: fmt.Sprintf("output %s SSIMULACRA2 drift %.4f exceeds ±%.1f (baseline=%.4f candidate=%.4f)",
							cOut.Target, drift, benchMaxSSIMULACRA2Drift, bOut.SSIMULACRA2, cOut.SSIMULACRA2),
					})
				}
			}
		}
	}

	return violations
}

func snapshotFromSummary(sum *Summary, exitCode int, metricTool string) benchSnapshot {
	snap := benchSnapshot{
		ExitCode: exitCode,
		Manifest: sum,
		Files:    make(map[string]benchFileSnapshot, len(sum.Items)),
	}
	for _, item := range sum.Items {
		f := benchFileSnapshot{
			Source:   item.Source,
			ExitCode: exitCode,
			Error:    item.Error,
			Outputs:  make([]benchOutputSnapshot, 0, len(item.Outputs)),
		}
		for _, out := range item.Outputs {
			o := benchOutputSnapshot{
				Target:   filepath.Base(out.Target),
				Format:   out.Format,
				Status:   out.Status,
				Path:     out.Target,
				BytesOut: out.BytesOut,
			}
			if out.Metric != 0 {
				switch metricTool {
				case toolDssim:
					o.DSSIM = out.Metric
					o.HasDSSIM = true
				case toolSsimulacra2:
					o.SSIMULACRA2 = out.Metric
					o.HasSSIMULACRA2 = true
				}
			}
			f.Outputs = append(f.Outputs, o)
		}
		snap.Files[item.Source] = f
	}
	return snap
}

type measuredRun struct {
	stdout   []byte
	stderr   string
	exitCode int
	wall     time.Duration
	cpu      time.Duration
	peakRSS  int64
}

func peakRSSBytes(ps *os.ProcessState) int64 {
	if ps == nil {
		return 0
	}
	ru, ok := ps.SysUsage().(*syscall.Rusage)
	if !ok || ru == nil {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return ru.Maxrss
	}
	return ru.Maxrss * 1024
}

func runMeasured(bin string, workDir string, env []string, args ...string) (measuredRun, error) {
	cmd := exec.Command(bin, args...)
	cmd.Dir = workDir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	start := time.Now()
	err := cmd.Run()
	wall := time.Since(start)
	res := measuredRun{
		stdout:   stdout.Bytes(),
		stderr:   stderr.String(),
		wall:     wall,
		cpu:      cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime(),
		peakRSS:  peakRSSBytes(cmd.ProcessState),
		exitCode: 0,
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			res.exitCode = ee.ExitCode()
			return res, nil
		}
		return res, err
	}
	return res, nil
}

func isolatedBenchEnv(emptyPath, binDir, configHome, cacheHome string) []string {
	env := []string{
		"PATH=" + emptyPath,
		"XDG_CONFIG_HOME=" + configHome,
		"XDG_CACHE_HOME=" + cacheHome,
	}
	if binDir != "" {
		env = append(env, "PICRUNCH_BIN_DIR="+binDir)
	}
	if runtime.GOOS == "windows" {
		env = append(env, "SYSTEMROOT="+os.Getenv("SYSTEMROOT"))
	}
	return env
}

func benchBinary(tb testing.TB) string {
	tb.Helper()
	if p := os.Getenv(benchEnvBin); p != "" {
		return p
	}
	dir := tb.TempDir()
	bin := filepath.Join(dir, exeName("picrunch"))
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		tb.Fatalf("go build picrunch: %v\n%s", err, out)
	}
	return bin
}

func benchToolRegistry(b *testing.B) *toolRegistry {
	b.Helper()
	if d := os.Getenv(benchEnvBinDir); d != "" {
		b.Setenv(toolDirEnv, d)
		b.Setenv("PATH", "")
	}
	return discoverToolRegistry(nil)
}

func copyFixture(tb testing.TB, srcName, dst string) string {
	tb.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "fixtures", srcName))
	if err != nil {
		tb.Fatalf("read fixture %s: %v", srcName, err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		tb.Fatalf("write fixture %s: %v", dst, err)
	}
	return dst
}

func writeSmallGIF(tb testing.TB, dst string) string {
	tb.Helper()
	pal := color.Palette{color.Black, color.White, color.RGBA{R: 255, A: 255}}
	img := image.NewPaletted(image.Rect(0, 0, 16, 16), pal)
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetColorIndex(x, y, uint8((x+y)%len(pal)))
		}
	}
	var buf bytes.Buffer
	if err := gif.Encode(&buf, img, nil); err != nil {
		tb.Fatalf("encode gif: %v", err)
	}
	if err := os.WriteFile(dst, buf.Bytes(), 0o644); err != nil {
		tb.Fatalf("write gif %s: %v", dst, err)
	}
	return dst
}

// Tier A: per-codec warm single-threaded microbenchmarks (-jobs 1).

func BenchmarkTierAAvifenc(b *testing.B) {
	reg := benchToolRegistry(b)
	if !reg.Has(toolAvifenc) {
		b.Skipf("tool %s not available", toolAvifenc)
	}
	tmp := b.TempDir()
	in := copyFixture(b, "photographic.png", filepath.Join(tmp, "in.png"))
	out := filepath.Join(tmp, "out.avif")
	args := avifArgs(in, out, "6", 24, 1)
	if _, stderr, code, err := reg.Run(reg.Path(toolAvifenc), args...); err != nil || code != 0 {
		b.Fatalf("avifenc warmup failed: code=%d err=%v stderr=%s", code, err, stderr)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, stderr, code, err := reg.Run(reg.Path(toolAvifenc), args...); err != nil || code != 0 {
			b.Fatalf("avifenc failed: code=%d err=%v stderr=%s", code, err, stderr)
		}
	}
}

func BenchmarkTierAAvifdec(b *testing.B) {
	reg := benchToolRegistry(b)
	if !reg.Has(toolAvifenc) || !reg.Has(toolAvifdec) {
		b.Skipf("tools %s/%s not available", toolAvifenc, toolAvifdec)
	}
	tmp := b.TempDir()
	src := copyFixture(b, "photographic.png", filepath.Join(tmp, "in.png"))
	cand := filepath.Join(tmp, "cand.avif")
	if _, stderr, code, err := reg.Run(reg.Path(toolAvifenc), avifArgs(src, cand, "6", 24, 1)...); err != nil || code != 0 {
		b.Fatalf("avifenc setup failed: code=%d err=%v stderr=%s", code, err, stderr)
	}
	out := filepath.Join(tmp, "dec.png")
	if _, stderr, code, err := reg.Run(reg.Path(toolAvifdec), cand, out); err != nil || code != 0 {
		b.Fatalf("avifdec warmup failed: code=%d err=%v stderr=%s", code, err, stderr)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, stderr, code, err := reg.Run(reg.Path(toolAvifdec), cand, out); err != nil || code != 0 {
			b.Fatalf("avifdec failed: code=%d err=%v stderr=%s", code, err, stderr)
		}
	}
}

func BenchmarkTierADssim(b *testing.B) {
	reg := benchToolRegistry(b)
	if !reg.Has(toolDssim) {
		b.Skipf("tool %s not available", toolDssim)
	}
	tmp := b.TempDir()
	ref := copyFixture(b, "photographic.png", filepath.Join(tmp, "ref.png"))
	cand := copyFixture(b, "photographic.png", filepath.Join(tmp, "cand.png"))
	if stdout, stderr, code, err := reg.Run(reg.Path(toolDssim), ref, cand); err != nil || code != 0 {
		b.Fatalf("dssim warmup failed: code=%d err=%v stderr=%s stdout=%s", code, err, stderr, stdout)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		stdout, stderr, code, err := reg.Run(reg.Path(toolDssim), ref, cand)
		if err != nil || code != 0 {
			b.Fatalf("dssim failed: code=%d err=%v stderr=%s", code, err, stderr)
		}
		if _, ok := parseMetric(stdout); !ok {
			b.Fatalf("dssim returned unparseable score: %q", stdout)
		}
	}
}

func BenchmarkTierAPngquant(b *testing.B) {
	reg := benchToolRegistry(b)
	if !reg.Has(toolPngquant) {
		b.Skipf("tool %s not available", toolPngquant)
	}
	tmp := b.TempDir()
	in := copyFixture(b, "flat.png", filepath.Join(tmp, "in.png"))
	out := filepath.Join(tmp, "out.png")
	args := []string{"--quality=65-85", "--speed", "3", "--force", "--output", out, "--", in}
	if _, stderr, code, err := reg.Run(reg.Path(toolPngquant), args...); code != 0 && code != 99 || (err != nil && code != 99) {
		b.Fatalf("pngquant warmup failed: code=%d err=%v stderr=%s", code, err, stderr)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, stderr, code, err := reg.Run(reg.Path(toolPngquant), args...)
		if code != 0 && code != 99 {
			b.Fatalf("pngquant failed: code=%d err=%v stderr=%s", code, err, stderr)
		}
		_ = err
	}
}

func BenchmarkTierACjpeg(b *testing.B) {
	reg := benchToolRegistry(b)
	if !reg.Has(toolCjpeg) {
		b.Skipf("tool %s not available", toolCjpeg)
	}
	tmp := b.TempDir()
	// MozJPEG cjpeg.wasm disables PNG decoding; feed JPEG input directly.
	in := copyFixture(b, "photo.jpg", filepath.Join(tmp, "in.jpg"))
	out := filepath.Join(tmp, "out.jpg")
	args := cjpegArgs("80", out, in)
	if _, stderr, code, err := reg.Run(reg.Path(toolCjpeg), args...); err != nil || code != 0 {
		b.Fatalf("cjpeg warmup failed: code=%d err=%v stderr=%s", code, err, stderr)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, stderr, code, err := reg.Run(reg.Path(toolCjpeg), args...); err != nil || code != 0 {
			b.Fatalf("cjpeg failed: code=%d err=%v stderr=%s", code, err, stderr)
		}
	}
}

func BenchmarkTierAGifsicle(b *testing.B) {
	reg := benchToolRegistry(b)
	if !reg.Has(toolGifsicle) {
		b.Skipf("tool %s not available", toolGifsicle)
	}
	tmp := b.TempDir()
	in := writeSmallGIF(b, filepath.Join(tmp, "in.gif"))
	out := filepath.Join(tmp, "out.gif")
	args := []string{"-O3", "-o", out, in}
	if _, stderr, code, err := reg.Run(reg.Path(toolGifsicle), args...); err != nil || code != 0 {
		b.Fatalf("gifsicle warmup failed: code=%d err=%v stderr=%s", code, err, stderr)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, stderr, code, err := reg.Run(reg.Path(toolGifsicle), args...); err != nil || code != 0 {
			b.Fatalf("gifsicle failed: code=%d err=%v stderr=%s", code, err, stderr)
		}
	}
}

// Tier B: cold vs warm CLI startup on a single small image.

func benchTierBStartup(b *testing.B, cold bool) {
	bin := benchBinary(b)
	root := b.TempDir()
	emptyPath := filepath.Join(root, "empty")
	cfgHome := filepath.Join(root, "cfg")
	cacheHome := os.Getenv(benchEnvCacheDir)
	if cacheHome == "" {
		cacheHome = filepath.Join(root, "cache")
	}
	for _, d := range []string{emptyPath, cfgHome, cacheHome} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			b.Fatal(err)
		}
	}
	img := os.Getenv(benchEnvSingleImage)
	if img == "" {
		img = copyFixture(b, "flat.png", filepath.Join(root, "flat.png"))
	}
	env := isolatedBenchEnv(emptyPath, os.Getenv(benchEnvBinDir), cfgHome, cacheHome)
	if !cold {
		outDir := filepath.Join(root, "warmup-out")
		if res, err := runMeasured(bin, root, env, "-out", outDir, img); err != nil || res.exitCode != 0 {
			b.Fatalf("warmup failed: code=%d err=%v stderr=%s", res.exitCode, err, res.stderr)
		}
	}
	var totalCPU time.Duration
	var maxRSS int64
	var lastOutBytes int64
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		if cold {
			_ = os.RemoveAll(cacheHome)
			if err := os.MkdirAll(cacheHome, 0o755); err != nil {
				b.Fatal(err)
			}
		}
		outDir := filepath.Join(root, fmt.Sprintf("out-%d", i))
		b.StartTimer()
		res, err := runMeasured(bin, root, env, "-out", outDir, img)
		b.StopTimer()
		if err != nil {
			b.Fatalf("runMeasured: %v", err)
		}
		if res.exitCode != 0 {
			b.Fatalf("picrunch exit=%d stderr=%s", res.exitCode, res.stderr)
		}
		totalCPU += res.cpu
		if res.peakRSS > maxRSS {
			maxRSS = res.peakRSS
		}
		var sum Summary
		if err := json.Unmarshal(res.stdout, &sum); err != nil {
			b.Fatalf("decode summary: %v\nstdout=%s", err, res.stdout)
		}
		lastOutBytes = sum.BytesOut
	}
	b.ReportMetric(float64(totalCPU.Nanoseconds())/float64(b.N), "cpu-ns/op")
	b.ReportMetric(float64(maxRSS), "peak-rss-bytes")
	b.ReportMetric(float64(lastOutBytes), "out-bytes")
}

func BenchmarkTierBCold(b *testing.B) { benchTierBStartup(b, true) }
func BenchmarkTierBWarm(b *testing.B) { benchTierBStartup(b, false) }

// Tier C: end-to-end -perceptual batch run across the corpus (default -jobs 0).

func BenchmarkTierCBatch(b *testing.B) {
	corpus := os.Getenv(benchEnvCorpus)
	if corpus == "" {
		b.Skipf("%s not set", benchEnvCorpus)
	}
	bin := benchBinary(b)
	root := b.TempDir()
	emptyPath := filepath.Join(root, "empty")
	cfgHome := filepath.Join(root, "cfg")
	cacheHome := os.Getenv(benchEnvCacheDir)
	if cacheHome == "" {
		cacheHome = filepath.Join(root, "cache")
	}
	for _, d := range []string{emptyPath, cfgHome, cacheHome} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			b.Fatal(err)
		}
	}
	env := isolatedBenchEnv(emptyPath, os.Getenv(benchEnvBinDir), cfgHome, cacheHome)

	var totalCPU time.Duration
	var maxRSS int64
	var lastSum Summary
	var lastSnap benchSnapshot
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		outDir := filepath.Join(root, fmt.Sprintf("batch-%d", i))
		b.StartTimer()
		res, err := runMeasured(bin, root, env, "-perceptual", "-out", outDir, corpus)
		b.StopTimer()
		if err != nil {
			b.Fatalf("runMeasured: %v", err)
		}
		var sum Summary
		if err := json.Unmarshal(res.stdout, &sum); err != nil {
			b.Fatalf("decode summary (exit=%d stderr=%s): %v", res.exitCode, res.stderr, err)
		}
		totalCPU += res.cpu
		if res.peakRSS > maxRSS {
			maxRSS = res.peakRSS
		}
		lastSum = sum
		lastSnap = snapshotFromSummary(&sum, res.exitCode, sum.MetricTool)
	}
	b.ReportMetric(float64(totalCPU.Nanoseconds())/float64(b.N), "cpu-ns/op")
	b.ReportMetric(float64(maxRSS), "peak-rss-bytes")
	b.ReportMetric(float64(lastSum.BytesOut), "out-bytes")
	b.ReportMetric(float64(lastSum.Files), "files/op")

	if outPath := os.Getenv(benchEnvOut); outPath != "" {
		data, err := json.MarshalIndent(lastSnap, "", "  ")
		if err != nil {
			b.Fatalf("marshal snapshot: %v", err)
		}
		if err := os.WriteFile(outPath, data, 0o644); err != nil {
			b.Fatalf("write snapshot %s: %v", outPath, err)
		}
	}
	if basePath := os.Getenv(benchEnvBaseline); basePath != "" {
		raw, err := os.ReadFile(basePath)
		if err != nil {
			b.Fatalf("read baseline %s: %v", basePath, err)
		}
		var base benchSnapshot
		if err := json.Unmarshal(raw, &base); err != nil {
			b.Fatalf("decode baseline %s: %v", basePath, err)
		}
		if violations := checkInvariants(base, lastSnap); len(violations) > 0 {
			for _, v := range violations {
				b.Error(v.String())
			}
		}
	}
}

// Offline tests using the existing fake-tool harness.

func TestBenchInvariantsPassIdentical(t *testing.T) {
	t.Parallel()
	snap := benchSnapshot{
		ExitCode: 0,
		Files: map[string]benchFileSnapshot{
			"photo.jpg": {
				Source:   "photo.jpg",
				ExitCode: 0,
				Outputs: []benchOutputSnapshot{
					{Target: "photo.avif", Format: "avif", BytesOut: 1000, DSSIM: 0.0040, HasDSSIM: true},
				},
			},
		},
	}
	if v := checkInvariants(snap, snap); len(v) != 0 {
		t.Fatalf("expected no violations, got %v", v)
	}
}

func TestBenchInvariantsExitCodeMismatch(t *testing.T) {
	t.Parallel()
	base := benchSnapshot{
		ExitCode: 0,
		Files: map[string]benchFileSnapshot{
			"photo.png": {Source: "photo.png", ExitCode: 0},
		},
	}
	cand := benchSnapshot{
		ExitCode: 2,
		Files: map[string]benchFileSnapshot{
			"photo.png": {Source: "photo.png", ExitCode: 2},
		},
	}
	vs := checkInvariants(base, cand)
	if len(vs) < 2 {
		t.Fatalf("expected top-level and per-file exit-code violations, got %v", vs)
	}
	for _, v := range vs {
		if v.Kind != violationExitCode {
			t.Fatalf("unexpected violation kind: %v", v)
		}
	}
}

func TestBenchInvariantsPreservesPngquantExit99(t *testing.T) {
	t.Parallel()
	baseSum := &Summary{
		Items: []FileResult{
			{
				Source: "photographic.png",
				Outputs: []OutputItem{
					{Target: filepath.Join(t.TempDir(), "photographic.png"), Format: "png", Status: statusSkipped, BytesOut: 0},
				},
			},
		},
	}
	candSkipSum := &Summary{
		Items: []FileResult{
			{
				Source: "photographic.png",
				Outputs: []OutputItem{
					{Target: filepath.Join(t.TempDir(), "photographic.png"), Format: "png", Status: statusSkipped, BytesOut: 0},
				},
			},
		},
	}
	base := snapshotFromSummary(baseSum, 0, toolDssim)
	candSkip := snapshotFromSummary(candSkipSum, 0, toolDssim)
	// Both skipped: preserved, must pass without empty/corrupt violations.
	if vs := checkInvariants(base, candSkip); len(vs) != 0 {
		t.Fatalf("expected matching skipped status to pass, got %v", vs)
	}
	// Mismatch (skipped vs optimised): must fail with status-mismatch.
	candOptSum := &Summary{
		Items: []FileResult{
			{
				Source: "photographic.png",
				Outputs: []OutputItem{
					{Target: filepath.Join(t.TempDir(), "photographic.png"), Format: "png", Status: statusOptimised, BytesOut: 100},
				},
			},
		},
	}
	vs := checkInvariants(base, snapshotFromSummary(candOptSum, 0, toolDssim))
	if len(vs) != 1 || vs[0].Kind != violationStatusMismatch {
		t.Fatalf("expected status-mismatch violation when skipped differs, got %v", vs)
	}
	// File-level exit 99 mismatch must still fail with exit-code.
	exitBase := benchSnapshot{
		ExitCode: 0,
		Files:    map[string]benchFileSnapshot{"photographic.png": {Source: "photographic.png", ExitCode: 99}},
	}
	exitCand := benchSnapshot{
		ExitCode: 0,
		Files:    map[string]benchFileSnapshot{"photographic.png": {Source: "photographic.png", ExitCode: 0}},
	}
	vs = checkInvariants(exitBase, exitCand)
	if len(vs) != 1 || vs[0].Kind != violationExitCode {
		t.Fatalf("expected exit-code violation when exit 99 differs, got %v", vs)
	}
}

func TestBenchInvariantsNormalizesTargetAcrossTempDirs(t *testing.T) {
	t.Parallel()
	dirA := t.TempDir()
	dirB := t.TempDir()
	candAVIF := filepath.Join(dirB, "photo.avif")
	if err := os.WriteFile(candAVIF, []byte{0, 0, 0, 20, 'f', 't', 'y', 'p', 'a', 'v', 'i', 'f'}, 0o644); err != nil {
		t.Fatal(err)
	}
	baseSum := &Summary{
		MetricTool: toolDssim,
		Items: []FileResult{
			{
				Source: "photo.jpg",
				Outputs: []OutputItem{
					{Target: filepath.Join(dirA, "photo.avif"), Format: "avif", Status: statusOptimised, BytesOut: 1000, Metric: 0.0040},
				},
			},
		},
	}
	candSum := &Summary{
		MetricTool: toolDssim,
		Items: []FileResult{
			{
				Source: "photo.jpg",
				Outputs: []OutputItem{
					{Target: candAVIF, Format: "avif", Status: statusOptimised, BytesOut: 1000, Metric: 0.0040},
				},
			},
		},
	}
	base := snapshotFromSummary(baseSum, 0, toolDssim)
	cand := snapshotFromSummary(candSum, 0, toolDssim)
	if vs := checkInvariants(base, cand); len(vs) != 0 {
		t.Fatalf("expected snapshots from different temp dirs to match, got %v", vs)
	}

	// Drift must still be caught across different temp dirs.
	driftSum := &Summary{
		MetricTool: toolDssim,
		Items: []FileResult{
			{
				Source: "photo.jpg",
				Outputs: []OutputItem{
					{Target: filepath.Join(dirB, "photo.avif"), Format: "avif", Status: statusOptimised, BytesOut: 1200, Metric: 0.0050},
				},
			},
		},
	}
	vs := checkInvariants(base, snapshotFromSummary(driftSum, 0, toolDssim))
	kinds := map[string]bool{}
	for _, v := range vs {
		kinds[v.Kind] = true
	}
	if !kinds[violationSizeDrift] || !kinds[violationDSSIMDrift] {
		t.Fatalf("expected size-drift and dssim-drift across temp dirs, got %v", vs)
	}
}

func TestBenchInvariantsEmptyAndCorruptOutputs(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	corruptPNG := filepath.Join(dir, "corrupt.png")
	if err := os.WriteFile(corruptPNG, []byte("not a png"), 0o644); err != nil {
		t.Fatal(err)
	}
	corruptICO := filepath.Join(dir, "multi.ico")
	if err := os.WriteFile(corruptICO, []byte{0, 0, 2, 0, 1, 0, 0, 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateOutputBytes("ico", []byte{0, 0, 1, 0, 1, 0, 16, 16}); err != nil {
		t.Fatalf("expected valid ico header to pass: %v", err)
	}
	base := benchSnapshot{
		ExitCode: 0,
		Files: map[string]benchFileSnapshot{
			"empty.png": {
				Source:   "empty.png",
				ExitCode: 0,
				Outputs:  []benchOutputSnapshot{{Target: "out.png", Format: "png", BytesOut: 100}},
			},
			"corrupt.png": {
				Source:   "corrupt.png",
				ExitCode: 0,
				Outputs:  []benchOutputSnapshot{{Target: "out.png", Format: "png", BytesOut: 100}},
			},
			"multi.ico": {
				Source:   "multi.ico",
				ExitCode: 0,
				Outputs:  []benchOutputSnapshot{{Target: "multi.ico", Format: "ico", BytesOut: 100}},
			},
		},
	}
	cand := benchSnapshot{
		ExitCode: 0,
		Files: map[string]benchFileSnapshot{
			"empty.png": {
				Source:   "empty.png",
				ExitCode: 0,
				Outputs:  []benchOutputSnapshot{{Target: "out.png", Format: "png", BytesOut: 0}},
			},
			"corrupt.png": {
				Source:   "corrupt.png",
				ExitCode: 0,
				Outputs:  []benchOutputSnapshot{{Target: "out.png", Format: "png", Path: corruptPNG, BytesOut: 9}},
			},
			"multi.ico": {
				Source:   "multi.ico",
				ExitCode: 0,
				Outputs:  []benchOutputSnapshot{{Target: "multi.ico", Format: "ico", Path: corruptICO, BytesOut: 8}},
			},
		},
	}
	vs := checkInvariants(base, cand)
	kinds := map[string]int{}
	for _, v := range vs {
		kinds[v.Kind]++
	}
	if kinds[violationEmptyOutput] != 1 {
		t.Fatalf("expected 1 empty-output violation, got %v", vs)
	}
	if kinds[violationCorruptOutput] != 2 {
		t.Fatalf("expected 2 corrupt-output violations (png + ico), got %v", vs)
	}
}

func TestBenchInvariantsByteSizeDrift(t *testing.T) {
	t.Parallel()
	base := benchSnapshot{
		Files: map[string]benchFileSnapshot{
			"a.png": {
				Source:  "a.png",
				Outputs: []benchOutputSnapshot{{Target: "a.png", Format: "png", BytesOut: 1000}},
			},
		},
	}
	// Exactly +1%: must pass.
	okCand := benchSnapshot{
		Files: map[string]benchFileSnapshot{
			"a.png": {
				Source:  "a.png",
				Outputs: []benchOutputSnapshot{{Target: "a.png", Format: "png", BytesOut: 1010}},
			},
		},
	}
	if vs := checkInvariants(base, okCand); len(vs) != 0 {
		t.Fatalf("expected 1%% drift to pass, got %v", vs)
	}
	// +1.1%: must fail.
	badCand := benchSnapshot{
		Files: map[string]benchFileSnapshot{
			"a.png": {
				Source:  "a.png",
				Outputs: []benchOutputSnapshot{{Target: "a.png", Format: "png", BytesOut: 1011}},
			},
		},
	}
	vs := checkInvariants(base, badCand)
	if len(vs) != 1 || vs[0].Kind != violationSizeDrift {
		t.Fatalf("expected size-drift violation, got %v", vs)
	}
}

func TestBenchInvariantsPerceptualDrift(t *testing.T) {
	t.Parallel()
	base := benchSnapshot{
		Files: map[string]benchFileSnapshot{
			"photo.jpg": {
				Source: "photo.jpg",
				Outputs: []benchOutputSnapshot{
					{
						Target:         "photo.avif",
						Format:         "avif",
						BytesOut:       1000,
						DSSIM:          0.0050,
						HasDSSIM:       true,
						SSIMULACRA2:    80.0,
						HasSSIMULACRA2: true,
					},
				},
			},
		},
	}
	bad := benchSnapshot{
		Files: map[string]benchFileSnapshot{
			"photo.jpg": {
				Source: "photo.jpg",
				Outputs: []benchOutputSnapshot{
					{
						Target:         "photo.avif",
						Format:         "avif",
						BytesOut:       1000,
						DSSIM:          0.0056,
						HasDSSIM:       true,
						SSIMULACRA2:    79.4,
						HasSSIMULACRA2: true,
					},
				},
			},
		},
	}
	vs := checkInvariants(base, bad)
	kinds := map[string]bool{}
	for _, v := range vs {
		kinds[v.Kind] = true
	}
	if !kinds[violationDSSIMDrift] || !kinds[violationSSIMULACRA2Drift] {
		t.Fatalf("expected both dssim-drift and ssimulacra2-drift, got %v", vs)
	}
}

func TestBenchFakeHarnessAndBenchstatFormat(t *testing.T) {
	t.Parallel()
	h := newHarness(t, toolDssim, toolPngquant, toolOxipng)
	h.setFake(toolDssim, fakeCfg{fakeResult: fakeResult{Metric: floatp(0.0042)}})
	h.setFake(toolPngquant, fakeCfg{fakeResult: fakeResult{Exit: intp(99)}})
	h.setFake(toolOxipng, fakeCfg{fakeResult: fakeResult{CopyInput: true}})
	in := copyFixture(t, "photographic.png", filepath.Join(h.work, "photo.png"))
	outDir := filepath.Join(h.work, "out")
	sum := h.runOK("-perceptual", "-out", outDir, in)
	snap := snapshotFromSummary(&sum, 0, sum.MetricTool)
	if len(snap.Files) == 0 {
		t.Fatalf("expected non-empty snapshot files from fake harness run")
	}
	if vs := checkInvariants(snap, snap); len(vs) != 0 {
		t.Fatalf("expected self-comparison to pass, got %v", vs)
	}

	// Verify testing.Benchmark output with custom metrics matches benchstat format.
	res := testing.Benchmark(func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = len(snap.Files)
		}
		b.ReportMetric(1234.0, "cpu-ns/op")
		b.ReportMetric(4096.0, "peak-rss-bytes")
		b.ReportMetric(float64(sum.BytesOut), "out-bytes")
	})
	line := "BenchmarkTierCBatch-4\t" + res.String()
	benchstatLine := regexp.MustCompile(`^Benchmark\S+\s+\d+\s+[\d.]+\s+ns/op(\s+[\d.]+\s+\S+)*$`)
	if !benchstatLine.MatchString(line) {
		t.Fatalf("output %q does not match benchstat grammar", line)
	}
	for _, unit := range []string{"cpu-ns/op", "peak-rss-bytes", "out-bytes"} {
		if !strings.Contains(line, unit) {
			t.Fatalf("expected metric unit %q in %q", unit, line)
		}
	}
}
