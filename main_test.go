package main

import (
	"bytes"
	"math"
	"os"
	"slices"
	"testing"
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
	if !reg.CjpegSuitable() || !reg.CjpegSuitable() || probes != 1 {
		t.Fatalf("expected 1 memoized cjpeg probe returning suitable, got probes=%d suit=%s", probes, reg.CjpegSuitability())
	}
	rep := buildDoctorReport(reg)
	if rep.LocalBin != "/fake/bin" || rep.CjpegSuitability != "suitable" || len(rep.Tools) != len(catalogueOrder) {
		t.Fatalf("doctor report mismatch: %+v", rep)
	}
}
