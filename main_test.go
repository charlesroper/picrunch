package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestCalcParallelism(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		files, cores   int
		reqJobs        int
		wantW, wantEnc int
	}{
		{"single core multi file", 10, 1, 0, 1, 1},
		{"multi core single file", 1, 8, 0, 1, 8},
		{"multi core multi file", 12, 8, 0, 8, 1},
		{"fewer files than cores", 3, 8, 0, 3, 1},
		{"explicit jobs=1", 10, 8, 1, 1, 8},
		{"explicit jobs=4", 10, 8, 4, 4, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w, enc := calcParallelism(tc.files, tc.cores, tc.reqJobs)
			if w != tc.wantW || enc != tc.wantEnc {
				t.Fatalf("got (%d, %d), want (%d, %d)", w, enc, tc.wantW, tc.wantEnc)
			}
		})
	}
}

func TestBinarySearchQualitySSIM2(t *testing.T) {
	t.Parallel()
	// Linear mock score: score = float64(q) + 10. Target 82 => lowest q meeting target is 72.
	path, q, score, ok := binarySearchQuality(55, 92, 6, 82.0, false, func(q int) (string, float64, bool) {
		return "cand", float64(q + 10), true
	})
	if !ok || path != "cand" || q != 72 || score < 82.0 {
		t.Fatalf("got (%q, %d, %.1f, %v), want q=72 score>=82", path, q, score, ok)
	}
}

func TestBinarySearchQualityDSSIM(t *testing.T) {
	t.Parallel()
	// Lower DSSIM is better: mock dssim = (100 - q) / 5000. Target <= 0.005 => q >= 75.
	_, q, score, ok := binarySearchQuality(55, 92, 6, 0.005, true, func(q int) (string, float64, bool) {
		return "cand", float64(100-q) / 5000.0, true
	})
	if !ok || q != 75 || score > 0.005 {
		t.Fatalf("got (q=%d, score=%.5f, ok=%v), want q=75 score<=0.005", q, score, ok)
	}
}

func TestParseMetricAndSavedPct(t *testing.T) {
	t.Parallel()
	if v, ok := parseMetric("0.00412\t/tmp/out.png\n"); !ok || math.Abs(v-0.00412) > 1e-6 {
		t.Fatalf("parseMetric dssim failed: %v %v", v, ok)
	}
	if v, ok := parseMetric("84.512\n"); !ok || math.Abs(v-84.512) > 1e-6 {
		t.Fatalf("parseMetric ssim2 failed: %v %v", v, ok)
	}
	if got := savedPct(1000, 625); got != 37.5 {
		t.Fatalf("savedPct got %.1f, want 37.5", got)
	}
}

func TestICORoundTrip(t *testing.T) {
	t.Parallel()
	pngPayload := append(append([]byte{}, pngSig...), []byte("fake-png-body")...)
	bmpPayload := []byte{40, 0, 0, 0, 16, 0, 0, 0, 32, 0, 0, 0}

	in := []icoFrame{
		{Width: 32, Height: 32, ColorCount: 0, Planes: 1, BitCount: 32, Payload: pngPayload},
		{Width: 16, Height: 16, ColorCount: 16, Planes: 1, BitCount: 4, Payload: bmpPayload},
	}
	raw := packICO(in)
	got, err := parseICO(raw)
	if err != nil {
		t.Fatalf("parseICO failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d frames, want 2", len(got))
	}
	if !isPNGPayload(got[0].Payload) || isPNGPayload(got[1].Payload) {
		t.Fatalf("PNG payload detection mismatch")
	}
	if !bytes.Equal(got[0].Payload, pngPayload) || !bytes.Equal(got[1].Payload, bmpPayload) {
		t.Fatalf("payload round-trip mismatch")
	}
}

func TestToolRegistryMissingAndLazyCjpegProbe(t *testing.T) {
	t.Parallel()
	probes := 0
	reg := newToolRegistry("/fake/bin", func(name string) (string, string) {
		if name == toolCjpeg {
			return "/fake/bin/cjpeg", "env-override"
		}
		return "", "missing"
	}, func(name string, args ...string) (string, string, int, error) {
		probes++
		// Write non-empty probe output to the -outfile arg.
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-outfile" {
				_ = os.WriteFile(args[i+1], []byte("jpg"), 0o644)
			}
		}
		return "", "", 0, nil
	})

	if probes != 0 {
		t.Fatalf("cjpeg probed eagerly (%d times)", probes)
	}
	if got := reg.MissingFor(Config{Lossless: true}); !slices.Contains(got, toolCjxl) || slices.Contains(got, toolSsimulacra2) {
		t.Fatalf("MissingFor(lossless)=%v", got)
	}
	if got := reg.MissingFor(Config{Perceptual: true}); !slices.Contains(got, toolSsimulacra2) || !slices.Contains(got, toolDssim) {
		t.Fatalf("MissingFor(perceptual)=%v", got)
	}
	if got := reg.MissingFor(Config{}); slices.Contains(got, toolFfmpeg) {
		t.Fatalf("MissingFor(default) unexpectedly included ffmpeg: %v", got)
	}
	if got := reg.MissingFor(Config{GifVideo: "mp4"}); !slices.Contains(got, toolFfmpeg) {
		t.Fatalf("MissingFor(gif-video=mp4)=%v, want ffmpeg", got)
	}
	regWithFfmpeg := newToolRegistry("/fake/bin", func(name string) (string, string) {
		if name == toolFfmpeg {
			return "/usr/bin/ffmpeg", "system-path"
		}
		return "", "missing"
	}, nil)
	if got := regWithFfmpeg.MissingFor(Config{GifVideo: "mp4"}); slices.Contains(got, toolFfmpeg) {
		t.Fatalf("MissingFor(gif-video=mp4) with ffmpeg present=%v", got)
	}
	if !reg.CjpegSuitable() || !reg.CjpegSuitable() || probes != 1 {
		t.Fatalf("expected 1 memoized cjpeg probe returning suitable, got probes=%d suit=%s", probes, reg.CjpegSuitability())
	}
	rep := buildDoctorReport(reg)
	if rep.LocalBin != "/fake/bin" || rep.CjpegSuitability != "suitable" || len(rep.Tools) != len(catalogueOrder) {
		t.Fatalf("doctor report mismatch: %+v", rep)
	}
}

func TestPerceptualSessionMemoizesRefAndInvertsAVIF(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	src := filepath.Join(tmpDir, "photo.jpg")
	_ = os.WriteFile(src, []byte("src"), 0o644)

	var vipsCalls, dssimCalls int
	var seenCQ []string
	reg := newToolRegistry("", func(name string) (string, string) {
		switch name {
		case toolVipsthumbnail, toolCwebp, toolDwebp, toolAvifenc, toolAvifdec, toolDssim:
			return "/fake/" + name, "env-override"
		}
		return "", "missing"
	}, func(name string, args ...string) (string, string, int, error) {
		tool := filepath.Base(name)
		switch tool {
		case toolVipsthumbnail:
			vipsCalls++
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-o" {
					_ = os.WriteFile(args[i+1], []byte("png"), 0o644)
				}
			}
		case toolCwebp, toolDwebp:
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "-o" {
					_ = os.WriteFile(args[i+1], []byte("webp-or-png"), 0o644)
				}
			}
		case toolAvifenc:
			for _, a := range args {
				if strings.HasPrefix(a, "cq-level=") {
					seenCQ = append(seenCQ, strings.TrimPrefix(a, "cq-level="))
				}
			}
			_ = os.WriteFile(args[len(args)-1], []byte("avif"), 0o644)
		case toolAvifdec:
			_ = os.WriteFile(args[len(args)-1], []byte("png"), 0o644)
		case toolDssim:
			dssimCalls++
			// Target defaults from 82.0 to 0.005 under dssim; return <=0.005 only at q>=83 (webp) or cq<=27 (avif).
			dec := filepath.Base(args[1])
			score := "0.010"
			if dec == "photo-q83-w.png" || dec == "photo-q80-w.png" || dec == "photo-cq27-a.png" {
				score = "0.004"
			}
			return score + "\t" + args[1] + "\n", "", 0, nil
		}
		return "", "", 0, nil
	})

	sess := newPerceptualSession(Config{Perceptual: true, Target: 82.0}, reg, src, tmpDir)
	wRes := sess.encode(sess.photoWebpSpec(1))
	if wRes.path == "" || wRes.pipe != "cwebp-q80-m4" || math.Abs(wRes.metric-0.004) > 1e-6 {
		t.Fatalf("webp encode got %+v", wRes)
	}
	aRes := sess.encode(sess.photoAvifSpec(1))
	// Initial mid of [30, 60] is q=45 -> cq = 72 - 45 = 27.
	if aRes.path == "" || aRes.pipe != "avifenc-cq27-s6" || !slices.Contains(seenCQ, "27") || math.Abs(aRes.metric-0.004) > 1e-6 {
		t.Fatalf("avif encode got %+v, seenCQ=%v", aRes, seenCQ)
	}
	if vipsCalls != 1 {
		t.Fatalf("expected ref PNG to decode once across lanes, got %d vipsthumbnail calls", vipsCalls)
	}
	if dssimCalls == 0 {
		t.Fatalf("expected dssim fallback when ssimulacra2 missing")
	}

	// Missing decoder triggers preset fallback (cq=24) without touching vipsthumbnail or dssim.
	noDecReg := newToolRegistry("", func(name string) (string, string) {
		if name == toolAvifenc || name == toolDssim {
			return "/fake/" + name, "env-override"
		}
		return "", "missing"
	}, func(name string, args ...string) (string, string, int, error) {
		_ = os.WriteFile(args[len(args)-1], []byte("avif-preset"), 0o644)
		return "", "", 0, nil
	})
	noDecSess := newPerceptualSession(Config{Perceptual: true, Target: 82.0}, noDecReg, src, t.TempDir())
	pRes := noDecSess.encode(noDecSess.photoAvifSpec(1))
	if pRes.path == "" || pRes.pipe != "avifenc-cq24-s6" || pRes.metric != 0 {
		t.Fatalf("preset fallback got %+v, want avifenc-cq24-s6", pRes)
	}
}

func TestCommitRulesAndSummarizeRun(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	orig := filepath.Join(tmpDir, "orig.png")
	_ = os.WriteFile(orig, bytes.Repeat([]byte("x"), 100), 0o644)

	larger := filepath.Join(tmpDir, "larger.png")
	_ = os.WriteFile(larger, bytes.Repeat([]byte("y"), 120), 0o644)
	sepDest := filepath.Join(tmpDir, "out", "orig.png")
	_ = os.MkdirAll(filepath.Dir(sepDest), 0o755)
	sk := commitOrKeep(orig, larger, sepDest, tmpDir, "png", "oxipng", 100, 0, false)
	if sk.Status != statusSkipped || sk.BytesOut != 100 {
		t.Fatalf("separate skip got %+v, want skipped with BytesOut=100", sk)
	}

	inPlaceSk := commitOrKeep(orig, larger, orig, tmpDir, "png", "oxipng", 100, 0, true)
	if inPlaceSk.Status != statusSkipped || inPlaceSk.BytesOut != 0 {
		t.Fatalf("in-place skip got %+v, want skipped with BytesOut=0", inPlaceSk)
	}

	avifCand := filepath.Join(tmpDir, "cand.avif")
	_ = os.WriteFile(avifCand, bytes.Repeat([]byte("a"), 50), 0o644)
	avifItem, ok := commitAVIF(avifCand, filepath.Join(tmpDir, "out", "orig.avif"), "avifenc-cq24-s6", 100, 40, true, 0)
	if !ok || avifItem.Status != statusSkippedLargerWebP || avifItem.BytesOut != 0 {
		t.Fatalf("commitAVIF larger-than-webp got (%+v, %v)", avifItem, ok)
	}

	var errBuf bytes.Buffer
	sum := summarizeRun("fast", 1, 1, []FileResult{
		{BytesIn: 100, Outputs: []OutputItem{sk, avifItem, {Target: "/bad", Format: "png", Status: statusErrorPrefix + "disk full"}}},
	}, nil, &errBuf)
	if sum.OK || sum.BytesOut != 100 || !strings.Contains(errBuf.String(), "/bad: disk full") {
		t.Fatalf("summarizeRun got (%+v, stderr=%q)", sum, errBuf.String())
	}
}

func TestOptimisePNGPhotoExit99AndTryECT(t *testing.T) {
	t.Parallel()
	tmpDir := t.TempDir()
	src := filepath.Join(tmpDir, "photo.png")
	_ = os.WriteFile(src, bytes.Repeat([]byte("p"), 200), 0o644)

	reg := newToolRegistry("", func(name string) (string, string) {
		switch name {
		case toolPngquant, toolOxipng, toolEct:
			return "/fake/" + name, "env-override"
		}
		return "", "missing"
	}, func(name string, args ...string) (string, string, int, error) {
		switch filepath.Base(name) {
		case toolPngquant:
			return "", "", 99, nil
		case toolOxipng:
			for i := 0; i+1 < len(args); i++ {
				if args[i] == "--out" {
					_ = os.WriteFile(args[i+1], bytes.Repeat([]byte("o"), 150), 0o644)
				}
			}
		case toolEct:
			_ = os.WriteFile(args[len(args)-1], bytes.Repeat([]byte("e"), 120), 0o644)
		}
		return "", "", 0, nil
	})

	best, pipe, class := optimisePNG(src, tmpDir, Config{}, reg, 1, true)
	if class != pngPhotographic || best == "" || pipe != "oxipng+ect-3" {
		t.Fatalf("optimisePNG got (%q, %q, class=%v)", best, pipe, class)
	}
}

func TestToolManagerCrossPlatformAndUpdateLifecycle(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range []struct{ name, body string }{
		{"vips-dev-8.16/bin/vipsthumbnail.exe", "vips-exe"},
		{"vips-dev-8.16/bin/libvips-42.dll", "vips-dll"},
		{"dssim", "dssim-mac"},
	} {
		w, err := zw.Create(entry.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(entry.body))
	}
	_ = zw.Close()
	zipBytes := buf.Bytes()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/libvips/build-win64-mxe/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "v8.16.0",
				Assets:  []githubAsset{{Name: "vips-dev-x64-web-8.16.0.zip", BrowserDownloadURL: "http://" + r.Host + "/vips.zip"}},
			})
		case "/repos/kornelski/dssim/releases/latest":
			_ = json.NewEncoder(w).Encode(githubRelease{
				TagName: "3.4.0",
				Assets:  []githubAsset{{Name: "dssim-3.4.0.zip", BrowserDownloadURL: "http://" + r.Host + "/dssim.zip"}},
			})
		case "/vips.zip", "/dssim.zip":
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Cross-platform cell: windows/amd64 vipsthumbnail + bin/ companions.
	winDir := t.TempDir()
	var out, errOut bytes.Buffer
	code := runToolSubcommand(toolSubcommandSpec{
		verb:       "install",
		usageLine:  "usage",
		blockedMsg: "blocked",
		apply:      (*toolManager).Install,
	}, []string{"vipsthumbnail"}, toolManagerOptions{
		dir:     winDir,
		goos:    "windows",
		goarch:  "amd64",
		apiBase: srv.URL,
		now:     func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) },
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("win install exit=%d stderr=%q out=%s", code, errOut.String(), out.String())
	}
	if _, err := os.Stat(filepath.Join(winDir, "libvips-42.dll")); err != nil {
		t.Fatalf("expected windows companion DLL alongside vipsthumbnail.exe: %v", err)
	}
	winRecords, err := loadInstallRecords(winDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := winRecords["vipsthumbnail"].Files; !slices.Contains(got, "vipsthumbnail.exe") || !slices.Contains(got, "libvips-42.dll") {
		t.Fatalf("vipsthumbnail record files=%v, want exe and companion DLL", got)
	}
	un := newToolManager(toolManagerOptions{dir: winDir, goos: "windows", goarch: "amd64", lookup: missingLookup}, winRecords)
	if o := un.Uninstall("vipsthumbnail"); o.Status != "uninstalled" {
		t.Fatalf("vipsthumbnail uninstall got %+v", o)
	}
	if _, err := os.Stat(filepath.Join(winDir, "libvips-42.dll")); !os.IsNotExist(err) {
		t.Fatalf("companion DLL left after uninstall (err=%v)", err)
	}

	// Cross-platform update: darwin/arm64 dssim transitions installed -> updated -> current,
	// and a system-path tool returns system-managed with partial exit code 2.
	macDir := t.TempDir()
	mgr := newToolManager(toolManagerOptions{
		dir:     macDir,
		goos:    "darwin",
		goarch:  "arm64",
		apiBase: srv.URL,
		lookup: func(name string) (string, string) {
			if name == toolGifsicle {
				return "/opt/homebrew/bin/gifsicle", "system-path"
			}
			return filepath.Join(macDir, name), "user-tools"
		},
	}, map[string]installRecord{
		toolDssim: {Version: "3.3.0", Asset: "dssim-3.3.0.zip", InstalledAt: "2026-01-01T00:00:00Z"},
	})
	up := mgr.Update(toolDssim)
	if up.Status != "updated" || up.Version != "3.4.0" {
		t.Fatalf("dssim update got %+v, want updated to 3.4.0", up)
	}
	cur := mgr.Update(toolDssim)
	if cur.Status != "current" {
		t.Fatalf("second dssim update got %+v, want current", cur)
	}
	sys := mgr.Update(toolGifsicle)
	if sys.Status != "system-managed" || sys.Fallback != "brew install gifsicle" {
		t.Fatalf("system-managed update got %+v", sys)
	}
}

// missingLookup makes every tool resolve as absent, so these in-process
// tests never consult the host PATH.
func missingLookup(string) (string, string) { return "", toolSourceMissing }

// TestToolManagerUninstallLegacyRecordFallsBackToCatalogue: a record written
// before per-tool file tracking has no files list, so uninstall removes the
// catalogued filenames for the platform and drops the record.
func TestToolManagerUninstallLegacyRecordFallsBackToCatalogue(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	records := map[string]installRecord{
		"oxipng": {Version: "v1.0.0", Asset: "oxipng.tar.gz", InstalledAt: "2026-01-01T00:00:00Z"},
	}
	if err := saveInstallRecords(dir, records); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "oxipng")
	keep := filepath.Join(dir, "unrelated.txt")
	if err := os.WriteFile(bin, []byte("fake oxipng\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr := newToolManager(toolManagerOptions{dir: dir, goos: "linux", goarch: "amd64", lookup: missingLookup}, records)
	o := mgr.Uninstall("oxipng")
	if o.Status != "uninstalled" || o.Version != "v1.0.0" {
		t.Fatalf("outcome=%+v, want uninstalled v1.0.0", o)
	}
	if _, err := os.Stat(bin); !os.IsNotExist(err) {
		t.Fatalf("legacy catalogued binary still exists (err=%v)", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("unrelated file removed: %v", err)
	}
	if onDisk, err := loadInstallRecords(dir); err != nil || len(onDisk) != 0 {
		t.Fatalf("records on disk=%+v err=%v, want empty", onDisk, err)
	}
}

// TestToolManagerUninstallRemovesRecordedCompanions covers multi-file tools
// (vipsthumbnail and its DLLs) and an already-missing recorded file.
func TestToolManagerUninstallRemovesRecordedCompanions(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	records := map[string]installRecord{
		"vipsthumbnail": {Asset: "vips.zip", InstalledAt: "2026-01-01T00:00:00Z",
			Files: []string{"vipsthumbnail.exe", "libvips-42.dll", "already-gone.dll"}},
	}
	if err := saveInstallRecords(dir, records); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"vipsthumbnail.exe", "libvips-42.dll"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("fake\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	mgr := newToolManager(toolManagerOptions{dir: dir, goos: "windows", goarch: "amd64", lookup: missingLookup}, records)
	if o := mgr.Uninstall("vipsthumbnail"); o.Status != "uninstalled" {
		t.Fatalf("outcome=%+v, want uninstalled", o)
	}
	for _, name := range []string{"vipsthumbnail.exe", "libvips-42.dll"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatalf("%s still exists (err=%v)", name, err)
		}
	}
	if onDisk, err := loadInstallRecords(dir); err != nil || len(onDisk) != 0 {
		t.Fatalf("records on disk=%+v err=%v, want empty", onDisk, err)
	}
}

func TestDecodeToPNGJPEGStdlibFallback(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	// Create a valid 8x6 sRGB JPEG fixture in dir.
	jpgPath := filepath.Join(dir, "sample.jpg")
	img := image.NewRGBA(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 40), B: 120, A: 255})
		}
	}
	f, err := os.Create(jpgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: 90}); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// 1. Without vipsthumbnail, decodeToPNG decodes JPEG to a valid PNG and mozjpegSpec allows search.
	noVipsReg := newToolRegistry("", missingLookup, nil)
	sess := newPerceptualSession(Config{Perceptual: true, Target: 82.0}, noVipsReg, jpgPath, dir)
	if !sess.mozjpegSpec().canDecode(noVipsReg) {
		t.Fatalf("mozjpegSpec().canDecode without vipsthumbnail = false, want true")
	}
	outNoVips := filepath.Join(dir, "no-vips.png")
	if got := decodeToPNG(jpgPath, outNoVips, noVipsReg); got != outNoVips {
		t.Fatalf("decodeToPNG without vipsthumbnail = %q, want %q", got, outNoVips)
	}
	decFile, err := os.Open(outNoVips)
	if err != nil {
		t.Fatalf("open decoded PNG: %v", err)
	}
	defer decFile.Close()
	decoded, err := png.Decode(decFile)
	if err != nil {
		t.Fatalf("decode output PNG: %v", err)
	}
	if decoded.Bounds().Dx() != 8 || decoded.Bounds().Dy() != 6 {
		t.Fatalf("decoded bounds = %v, want 8x6", decoded.Bounds())
	}

	// 2. With vipsthumbnail present and succeeding, vipsthumbnail is preferred.
	vipsCalls := 0
	vipsOKReg := newToolRegistry("", func(name string) (string, string) {
		if name == toolVipsthumbnail {
			return "/fake/" + name, "env-override"
		}
		return "", "missing"
	}, func(name string, args ...string) (string, string, int, error) {
		vipsCalls++
		for i := 0; i+1 < len(args); i++ {
			if args[i] == "-o" {
				_ = os.WriteFile(args[i+1], []byte("from-vips"), 0o644)
			}
		}
		return "", "", 0, nil
	})
	outVips := filepath.Join(dir, "from-vips.png")
	if got := decodeToPNG(jpgPath, outVips, vipsOKReg); got != outVips {
		t.Fatalf("decodeToPNG with vipsthumbnail = %q, want %q", got, outVips)
	}
	if vipsCalls != 1 {
		t.Fatalf("vipsthumbnail calls = %d, want 1", vipsCalls)
	}
	if b, err := os.ReadFile(outVips); err != nil || string(b) != "from-vips" {
		t.Fatalf("vipsthumbnail output = %q err=%v, want from-vips", string(b), err)
	}

	// 3. When vipsthumbnail fails, decodeToPNG falls back to Go stdlib.
	vipsFailReg := newToolRegistry("", func(name string) (string, string) {
		if name == toolVipsthumbnail {
			return "/fake/" + name, "env-override"
		}
		return "", "missing"
	}, func(string, ...string) (string, string, int, error) {
		return "", "boom", 1, errors.New("exit 1")
	})
	outFallback := filepath.Join(dir, "fallback.png")
	if got := decodeToPNG(jpgPath, outFallback, vipsFailReg); got != outFallback {
		t.Fatalf("decodeToPNG with failing vipsthumbnail = %q, want %q", got, outFallback)
	}
	fbFile, err := os.Open(outFallback)
	if err != nil {
		t.Fatalf("open fallback PNG: %v", err)
	}
	defer fbFile.Close()
	if _, err := png.Decode(fbFile); err != nil {
		t.Fatalf("decode fallback PNG: %v", err)
	}

	// 4. Corrupt JPEG returns "" and leaves no output file.
	corruptPath := filepath.Join(dir, "corrupt.jpg")
	if err := os.WriteFile(corruptPath, []byte("not a jpeg"), 0o644); err != nil {
		t.Fatal(err)
	}
	outCorrupt := filepath.Join(dir, "corrupt.png")
	if got := decodeToPNG(corruptPath, outCorrupt, noVipsReg); got != "" {
		t.Fatalf("decodeToPNG on corrupt JPEG = %q, want empty", got)
	}
	if _, err := os.Stat(outCorrupt); !os.IsNotExist(err) {
		t.Fatalf("corrupt JPEG output file exists (err=%v)", err)
	}
}

func TestValidateSVG(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	valid := []struct {
		name    string
		content string
	}{
		{"minimal", `<svg></svg>`},
		{"namespaced path", `<svg xmlns="http://www.w3.org/2000/svg"><path d="M0 0"/></svg>`},
		{"prefixed svg namespace", `<svg:svg xmlns:svg="http://www.w3.org/2000/svg"/>`},
		{"xml prolog", `<?xml version="1.0" encoding="UTF-8"?><!DOCTYPE svg><!-- c --><svg/> `},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.name, func(t *testing.T) {
			p := filepath.Join(dir, strings.ReplaceAll(tc.name, " ", "_")+".svg")
			if err := os.WriteFile(p, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := validateSVG(p); err != nil {
				t.Fatalf("validateSVG(%q) = %v, want nil", tc.content, err)
			}
		})
	}
	t.Run("valid/fixture", func(t *testing.T) {
		if err := validateSVG(filepath.Join("testdata", "fixtures", "image.svg")); err != nil {
			t.Fatalf("validateSVG(image.svg) = %v, want nil", err)
		}
	})

	invalid := []struct {
		name    string
		content string
	}{
		{"empty", ""},
		{"comment only", "<!-- only comment -->"},
		{"declaration only", `<?xml version="1.0"?>`},
		{"unclosed", "<svg><g>"},
		{"mismatched", "<svg></g>"},
		{"wrong root", "<html/>"},
		{"uppercase root", "<SVG/>"},
		{"wrong namespace", `<svg xmlns="http://example.com/ns"/>`},
		{"multiple roots", "<svg/><svg/>"},
		{"leading text", "junk<svg/>"},
		{"trailing text", "<svg/>junk"},
		{"nul byte", "<svg/>\x00"},
		{"undeclared html entity", "<svg>&nbsp;</svg>"},
	}
	for _, tc := range invalid {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			p := filepath.Join(dir, "bad_"+strings.ReplaceAll(tc.name, " ", "_")+".svg")
			if err := os.WriteFile(p, []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := validateSVG(p); err == nil {
				t.Fatalf("validateSVG(%q) = nil, want error", tc.content)
			}
		})
	}
}

func TestInspectGIF(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	red := color.RGBA{R: 255, A: 255}
	blue := color.RGBA{B: 255, A: 255}
	trans := color.RGBA{}

	fill := func(r image.Rectangle, pal color.Palette, idx uint8) *image.Paletted {
		img := image.NewPaletted(r, pal)
		for i := range img.Pix {
			img.Pix[i] = idx
		}
		return img
	}
	save := func(name string, g *gif.GIF) string {
		p := filepath.Join(dir, name)
		var buf bytes.Buffer
		if err := gif.EncodeAll(&buf, g); err != nil {
			t.Fatalf("encode %s: %v", name, err)
		}
		if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	deltaFrame := fill(image.Rect(0, 0, 8, 6), color.Palette{trans, blue}, 0)
	deltaFrame.SetColorIndex(0, 0, 1)

	stickerFrame := fill(image.Rect(0, 0, 8, 6), color.Palette{trans, red}, 1)
	stickerFrame.SetColorIndex(2, 2, 0)

	cases := []struct {
		name string
		gif  *gif.GIF
		want gifInfo
	}{
		{
			name: "opaque even animated",
			gif: &gif.GIF{
				Config: image.Config{Width: 8, Height: 6},
				Image:  []*image.Paletted{fill(image.Rect(0, 0, 8, 6), color.Palette{red, blue}, 0), fill(image.Rect(0, 0, 8, 6), color.Palette{red, blue}, 1)},
				Delay:  []int{10, 10},
			},
			want: gifInfo{width: 8, height: 6, animated: true, transparent: false},
		},
		{
			name: "opaque odd animated",
			gif: &gif.GIF{
				Config: image.Config{Width: 7, Height: 5},
				Image:  []*image.Paletted{fill(image.Rect(0, 0, 7, 5), color.Palette{red}, 0), fill(image.Rect(0, 0, 7, 5), color.Palette{blue}, 0)},
				Delay:  []int{10, 10},
			},
			want: gifInfo{width: 7, height: 5, animated: true, transparent: false},
		},
		{
			name: "delta-compressed opaque animated",
			gif: &gif.GIF{
				Config:   image.Config{Width: 8, Height: 6},
				Image:    []*image.Paletted{fill(image.Rect(0, 0, 8, 6), color.Palette{red}, 0), deltaFrame},
				Delay:    []int{10, 10},
				Disposal: []byte{gif.DisposalNone, gif.DisposalNone},
			},
			want: gifInfo{width: 8, height: 6, animated: true, transparent: false},
		},
		{
			name: "unused transparent palette entry",
			gif: &gif.GIF{
				Config: image.Config{Width: 8, Height: 6},
				Image:  []*image.Paletted{fill(image.Rect(0, 0, 8, 6), color.Palette{trans, red}, 1), fill(image.Rect(0, 0, 8, 6), color.Palette{trans, blue}, 1)},
				Delay:  []int{10, 10},
			},
			want: gifInfo{width: 8, height: 6, animated: true, transparent: false},
		},
		{
			name: "transparent sticker",
			gif: &gif.GIF{
				Config: image.Config{Width: 8, Height: 6},
				Image:  []*image.Paletted{stickerFrame, fill(image.Rect(0, 0, 8, 6), color.Palette{red}, 0)},
				Delay:  []int{10, 10},
			},
			want: gifInfo{width: 8, height: 6, animated: true, transparent: true},
		},
		{
			name: "sub-rectangle frame 0 leaves uncovered canvas",
			gif: &gif.GIF{
				Config: image.Config{Width: 8, Height: 6},
				Image:  []*image.Paletted{fill(image.Rect(0, 0, 4, 6), color.Palette{red}, 0), fill(image.Rect(0, 0, 8, 6), color.Palette{blue}, 0)},
				Delay:  []int{10, 10},
			},
			want: gifInfo{width: 8, height: 6, animated: true, transparent: true},
		},
		{
			name: "disposal background exposes canvas on frame 1",
			gif: &gif.GIF{
				Config:   image.Config{Width: 8, Height: 6},
				Image:    []*image.Paletted{fill(image.Rect(0, 0, 8, 6), color.Palette{red}, 0), fill(image.Rect(0, 0, 4, 6), color.Palette{blue}, 0)},
				Delay:    []int{10, 10},
				Disposal: []byte{gif.DisposalBackground, gif.DisposalNone},
			},
			want: gifInfo{width: 8, height: 6, animated: true, transparent: true},
		},
		{
			name: "disposal previous restores opaque canvas",
			gif: &gif.GIF{
				Config:   image.Config{Width: 8, Height: 6},
				Image:    []*image.Paletted{fill(image.Rect(0, 0, 8, 6), color.Palette{red}, 0), fill(image.Rect(0, 0, 8, 6), color.Palette{blue}, 0), deltaFrame},
				Delay:    []int{10, 10, 10},
				Disposal: []byte{gif.DisposalNone, gif.DisposalPrevious, gif.DisposalNone},
			},
			want: gifInfo{width: 8, height: 6, animated: true, transparent: false},
		},
		{
			name: "single-frame static",
			gif: &gif.GIF{
				Config: image.Config{Width: 8, Height: 6},
				Image:  []*image.Paletted{fill(image.Rect(0, 0, 8, 6), color.Palette{red}, 0)},
				Delay:  []int{0},
			},
			want: gifInfo{width: 8, height: 6, animated: false, transparent: false},
		},
		{
			name: "1x1 animated",
			gif: &gif.GIF{
				Config: image.Config{Width: 1, Height: 1},
				Image:  []*image.Paletted{fill(image.Rect(0, 0, 1, 1), color.Palette{red}, 0), fill(image.Rect(0, 0, 1, 1), color.Palette{blue}, 0)},
				Delay:  []int{10, 10},
			},
			want: gifInfo{width: 1, height: 1, animated: true, transparent: false},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := save(strings.ReplaceAll(tc.name, " ", "_")+".gif", tc.gif)
			got, ok := inspectGIF(p)
			if !ok {
				t.Fatalf("inspectGIF returned ok=false")
			}
			if got != tc.want {
				t.Fatalf("inspectGIF() = %+v, want %+v", got, tc.want)
			}
		})
	}

	t.Run("corrupt bytes", func(t *testing.T) {
		p := filepath.Join(dir, "corrupt.gif")
		if err := os.WriteFile(p, []byte("not a gif"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, ok := inspectGIF(p); ok {
			t.Fatalf("inspectGIF(corrupt) returned ok=true, want false")
		}
	})
}

func TestParseByteSize(t *testing.T) {
	t.Parallel()
	valid := []struct {
		in   string
		want int64
	}{
		{"150000", 150000},
		{"150000B", 150000},
		{"150000b", 150000},
		{" 2048 ", 2048},
		{"150K", 150_000},
		{"150k", 150_000},
		{"150KB", 150_000},
		{"150kb", 150_000},
		{"2M", 2_000_000},
		{"2m", 2_000_000},
		{"2MB", 2_000_000},
		{"2mb", 2_000_000},
		{"100KiB", 102_400},
		{"100kib", 102_400},
		{"1MiB", 1_048_576},
		{"2mib", 2_097_152},
	}
	for _, tc := range valid {
		t.Run("valid/"+tc.in, func(t *testing.T) {
			got, err := parseByteSize(tc.in)
			if err != nil {
				t.Fatalf("parseByteSize(%q) err=%v, want %d", tc.in, err, tc.want)
			}
			if got != tc.want {
				t.Fatalf("parseByteSize(%q) = %d, want %d", tc.in, got, tc.want)
			}
		})
	}

	invalid := []string{
		"",
		"   ",
		"0",
		"0B",
		"0KB",
		"-1",
		"-100KB",
		"abc",
		"KB",
		"1.5MB",
		"10GB",
		"10Ki",
		"10 KB",
		"9999999999999999999MB",
	}
	for _, in := range invalid {
		t.Run("invalid/"+in, func(t *testing.T) {
			if got, err := parseByteSize(in); err == nil {
				t.Fatalf("parseByteSize(%q) = %d, want error", in, got)
			}
		})
	}
}

func TestBinarySearchBudget(t *testing.T) {
	t.Parallel()

	t.Run("exact hit picks highest quality fitting budget", func(t *testing.T) {
		path, q, sz, exceeded, ok := binarySearchBudget(15, 95, 6000, func(q int) (string, int64, bool) {
			return "cand", int64(q) * 100, true
		})
		if !ok || exceeded || path != "cand" || q != 60 || sz != 6000 {
			t.Fatalf("got (%q, q=%d, sz=%d, exceeded=%v, ok=%v), want q=60 sz=6000 exceeded=false", path, q, sz, exceeded, ok)
		}
	})

	t.Run("all fit picks hi", func(t *testing.T) {
		_, q, sz, exceeded, ok := binarySearchBudget(15, 95, 20000, func(q int) (string, int64, bool) {
			return "cand", int64(q) * 100, true
		})
		if !ok || exceeded || q != 95 || sz != 9500 {
			t.Fatalf("got (q=%d, sz=%d, exceeded=%v, ok=%v), want q=95 sz=9500 exceeded=false", q, sz, exceeded, ok)
		}
	})

	t.Run("only lo fits picks lo", func(t *testing.T) {
		_, q, sz, exceeded, ok := binarySearchBudget(15, 95, 1550, func(q int) (string, int64, bool) {
			return "cand", int64(q) * 100, true
		})
		if !ok || exceeded || q != 15 || sz != 1500 {
			t.Fatalf("got (q=%d, sz=%d, exceeded=%v, ok=%v), want q=15 sz=1500 exceeded=false", q, sz, exceeded, ok)
		}
	})

	t.Run("none fit picks smallest candidate with exceeded=true", func(t *testing.T) {
		_, q, sz, exceeded, ok := binarySearchBudget(15, 95, 1000, func(q int) (string, int64, bool) {
			return "cand", int64(q) * 100, true
		})
		if !ok || !exceeded || q != 15 || sz != 1500 {
			t.Fatalf("got (q=%d, sz=%d, exceeded=%v, ok=%v), want q=15 sz=1500 exceeded=true", q, sz, exceeded, ok)
		}
	})

	t.Run("all over budget prefers smallest size even if not at lo", func(t *testing.T) {
		_, q, sz, exceeded, ok := binarySearchBudget(15, 95, 1000, func(q int) (string, int64, bool) {
			if q == 55 {
				return "cand-55", 1200, true
			}
			return "cand", 2000 + int64(q), true
		})
		if !ok || !exceeded || q != 55 || sz != 1200 {
			t.Fatalf("got (q=%d, sz=%d, exceeded=%v, ok=%v), want q=55 sz=1200 exceeded=true", q, sz, exceeded, ok)
		}
	})
}
