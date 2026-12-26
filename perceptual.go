package main

import (
	"fmt"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// qualityLaneSpec parameterises a quality-tunable encoder Lane (MozJPEG,
// photographic WebP, photographic AVIF) so perceptual search, byte-budget
// search, and preset fallback share one argument builder and pipeline formatter.
type qualityLaneSpec struct {
	presetFile         string
	lo, hi             int
	budgetLo, budgetHi int
	steps              int
	presetQ            int
	canDecode          func(reg *toolRegistry) bool
	candName           func(q int) string
	// Decoded temp names (jpg-q%d.png, photo-q%d-w.png, photo-cq%d-a.png) are keyed by blackbox_test.go's metricByCandidate.
	decName  func(q int) string
	encode   func(q int, out string) bool
	decode   func(cand, outPNG string) bool
	pipeline func(q int) string
}

type laneEncodeResult struct {
	path           string
	pipe           string
	metric         float64
	budgetExceeded bool
	targetMissed   bool
}

type budgetSearchResult struct {
	path     string
	param    int
	size     int64
	exceeded bool
}

// perceptualSession owns reference-PNG decoding, metric tool selection,
// perceptual and byte-budget quality binary search, and preset fallback for one
// source file.
type perceptualSession struct {
	cfg     Config
	reg     *toolRegistry
	workSrc string
	tmpDir  string

	refOnce sync.Once
	refPNG  string
}

func newPerceptualSession(cfg Config, reg *toolRegistry, workSrc, tmpDir string) *perceptualSession {
	return &perceptualSession{
		cfg:     cfg,
		reg:     reg,
		workSrc: workSrc,
		tmpDir:  tmpDir,
	}
}

func (s *perceptualSession) ref() string {
	s.refOnce.Do(func() {
		// ref.png is asserted by blackbox_test.go's assertMetricCalls.
		s.refPNG = decodeToPNG(s.workSrc, filepath.Join(s.tmpDir, "ref.png"), s.reg)
	})
	return s.refPNG
}

func (s *perceptualSession) hasTool(name string) bool {
	return s.reg.Has(name)
}

func metricToolName(reg *toolRegistry) string {
	if reg.Has(toolSsimulacra2) {
		return toolSsimulacra2
	}
	if reg.Has(toolDssim) {
		return toolDssim
	}
	return ""
}

func hasMeasuredMetric(items []FileResult) bool {
	for _, r := range items {
		for _, o := range r.Outputs {
			if o.Metric != 0 {
				return true
			}
		}
	}
	return false
}

func (s *perceptualSession) hasMetricTool() bool {
	return metricToolName(s.reg) != ""
}

func (s *perceptualSession) encode(spec qualityLaneSpec) laneEncodeResult {
	if s.cfg.MaxBytes > 0 {
		found, ok := binarySearchBudget(spec.budgetLo, spec.budgetHi, s.cfg.MaxBytes, func(q int) (string, int64, bool) {
			out := filepath.Join(s.tmpDir, spec.candName(q))
			if !spec.encode(q, out) {
				return "", 0, false
			}
			sz, ok := nonEmptySize(out)
			return out, sz, ok
		})
		if ok {
			res := laneEncodeResult{
				path:           found.path,
				pipe:           spec.pipeline(found.param),
				budgetExceeded: found.exceeded,
			}
			if s.cfg.Perceptual && s.hasMetricTool() && spec.canDecode(s.reg) {
				if ref := s.ref(); ref != "" {
					dec := filepath.Join(s.tmpDir, spec.decName(found.param))
					if spec.decode(found.path, dec) {
						if score, meets, ok := scoreCandidate(s.cfg, s.reg, ref, dec); ok {
							res.metric = score
							res.targetMissed = !meets
						}
					}
				}
			}
			return res
		}
	} else if s.cfg.Perceptual && s.hasMetricTool() && spec.canDecode(s.reg) {
		if ref := s.ref(); ref != "" {
			p, q, score, ok := searchPerceptual(spec.lo, spec.hi, spec.steps, s.cfg, s.reg, ref, func(q int) (string, string) {
				out := filepath.Join(s.tmpDir, spec.candName(q))
				if !spec.encode(q, out) {
					return "", ""
				}
				if _, ok := nonEmptySize(out); !ok {
					return "", ""
				}
				dec := filepath.Join(s.tmpDir, spec.decName(q))
				if !spec.decode(out, dec) {
					return "", ""
				}
				return out, dec
			})
			if ok {
				return laneEncodeResult{path: p, pipe: spec.pipeline(q), metric: score}
			}
		}
	}
	out := filepath.Join(s.tmpDir, spec.presetFile)
	if spec.encode(spec.presetQ, out) {
		if sz, ok := nonEmptySize(out); ok {
			return laneEncodeResult{
				path:           out,
				pipe:           spec.pipeline(spec.presetQ),
				budgetExceeded: s.cfg.MaxBytes > 0 && sz > s.cfg.MaxBytes,
			}
		}
	}
	return laneEncodeResult{}
}

func (s *perceptualSession) mozjpegSpec() qualityLaneSpec {
	return qualityLaneSpec{
		presetFile: "moz.jpg",
		lo:         55,
		hi:         92,
		budgetLo:   15,
		budgetHi:   95,
		steps:      4,
		presetQ:    80,
		canDecode: func(*toolRegistry) bool {
			return true
		},
		candName: func(q int) string { return fmt.Sprintf("jpg-q%d.jpg", q) },
		decName:  func(q int) string { return fmt.Sprintf("jpg-q%d.png", q) },
		encode: func(q int, out string) bool {
			_, _, code, err := s.reg.Run(s.reg.Path(toolCjpeg), cjpegArgs(strconv.Itoa(q), out, s.workSrc)...)
			return err == nil && code == 0
		},
		decode: func(cand, outPNG string) bool {
			return decodeToPNG(cand, outPNG, s.reg) != ""
		},
		pipeline: func(q int) string {
			return fmt.Sprintf("mozjpeg-q%d", q)
		},
	}
}

func (s *perceptualSession) photoWebpSpec(threads int) qualityLaneSpec {
	m := "4"
	if s.cfg.Max {
		m = "6"
	}
	return qualityLaneSpec{
		presetFile: "photo.webp",
		lo:         55,
		hi:         92,
		budgetLo:   15,
		budgetHi:   95,
		steps:      4,
		presetQ:    80,
		canDecode: func(reg *toolRegistry) bool {
			return reg.Has(toolDwebp)
		},
		candName: func(q int) string { return fmt.Sprintf("photo-q%d.webp", q) },
		decName:  func(q int) string { return fmt.Sprintf("photo-q%d-w.png", q) },
		encode: func(q int, out string) bool {
			args := []string{"-q", strconv.Itoa(q), "-m", m, "-quiet"}
			if threads > 1 {
				args = append(args, "-mt")
			}
			args = append(args, s.workSrc, "-o", out)
			_, _, code, err := s.reg.Run(s.reg.Path(toolCwebp), args...)
			return err == nil && code == 0
		},
		decode: func(cand, outPNG string) bool {
			_, _, code, err := s.reg.Run(s.reg.Path(toolDwebp), "-quiet", cand, "-o", outPNG)
			return err == nil && code == 0
		},
		pipeline: func(q int) string {
			return fmt.Sprintf("cwebp-q%d-m%s", q, m)
		},
	}
}

func (s *perceptualSession) photoAvifSpec(threads int) qualityLaneSpec {
	speed := "6"
	if s.cfg.Max {
		speed = "4"
	}
	// Map unified q to cq-level = 72 - q (higher q = lower cq = higher quality):
	// perceptual [30, 60] -> cq [42, 12] (preset q=48 -> cq=24); budget [12, 60] -> cq [60, 12].
	cqFor := func(q int) int { return 72 - q }
	return qualityLaneSpec{
		presetFile: "photo.avif",
		lo:         30,
		hi:         60,
		budgetLo:   12,
		budgetHi:   60,
		steps:      4,
		presetQ:    48,
		canDecode: func(reg *toolRegistry) bool {
			return reg.Has(toolAvifdec)
		},
		candName: func(q int) string { return fmt.Sprintf("photo-cq%d.avif", cqFor(q)) },
		decName:  func(q int) string { return fmt.Sprintf("photo-cq%d-a.png", cqFor(q)) },
		encode: func(q int, out string) bool {
			_, _, code, err := s.reg.Run(s.reg.Path(toolAvifenc), avifArgs(s.workSrc, out, speed, cqFor(q), threads)...)
			return err == nil && code == 0
		},
		decode: func(cand, outPNG string) bool {
			_, _, code, err := s.reg.Run(s.reg.Path(toolAvifdec), cand, outPNG)
			return err == nil && code == 0
		},
		pipeline: func(q int) string {
			return fmt.Sprintf("avifenc-cq%d-s%s", cqFor(q), speed)
		},
	}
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

func decodeToPNG(src, outPNG string, reg *toolRegistry) string {
	ext := strings.ToLower(filepath.Ext(src))
	if ext == ".png" {
		return src
	}
	if reg.Has(toolVipsthumbnail) {
		if _, _, code, err := reg.Run(reg.Path(toolVipsthumbnail), src, "--size", "100000x>", "-o", outPNG); err == nil && code == 0 {
			return outPNG
		}
	}
	if ext == ".jpg" || ext == ".jpeg" {
		if decodeJPEGToPNG(src, outPNG) {
			return outPNG
		}
	}
	return ""
}

func decodeJPEGToPNG(src, outPNG string) bool {
	in, err := os.Open(src)
	if err != nil {
		return false
	}
	defer in.Close()
	img, err := jpeg.Decode(in)
	if err != nil {
		return false
	}
	out, err := os.Create(outPNG)
	if err != nil {
		return false
	}
	if err := png.Encode(out, img); err != nil {
		_ = out.Close()
		_ = os.Remove(outPNG)
		return false
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(outPNG)
		return false
	}
	return true
}

func metricTargetFor(metricTool string, cfg Config) (target float64, lowerIsBetter bool) {
	if metricTool == toolDssim {
		t := cfg.Target
		if t >= 1.0 {
			t = 0.005
		}
		return t, true
	}
	return cfg.Target, false
}

func scoreCandidate(cfg Config, reg *toolRegistry, refPNG, decPNG string) (score float64, meets bool, ok bool) {
	metricTool := metricToolName(reg)
	if metricTool == "" {
		return 0, false, false
	}
	stdout, _, code, err := reg.Run(reg.Path(metricTool), refPNG, decPNG)
	if err != nil || code != 0 {
		return 0, false, false
	}
	score, ok = parseMetric(stdout)
	if !ok {
		return 0, false, false
	}
	target, lowerIsBetter := metricTargetFor(metricTool, cfg)
	if lowerIsBetter {
		return score, score <= target, true
	}
	return score, score >= target, true
}

func searchPerceptual(lo, hi, steps int, cfg Config, reg *toolRegistry, refPNG string, encode func(q int) (candPath, decPNG string)) (string, int, float64, bool) {
	metricTool := metricToolName(reg)
	if metricTool == "" {
		return "", 0, 0, false
	}
	target, useDSSIM := metricTargetFor(metricTool, cfg)
	eval := func(q int) (string, float64, bool) {
		cand, dec := encode(q)
		if cand == "" || dec == "" {
			return "", 0, false
		}
		score, _, ok := scoreCandidate(cfg, reg, refPNG, dec)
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

// binarySearchBudget finds the highest parameter in [lo, hi] whose output fits
// within maxBytes. When no candidate fits, it returns the smallest evaluated
// candidate with exceeded=true.
func binarySearchBudget(lo, hi int, maxBytes int64, eval func(param int) (string, int64, bool)) (budgetSearchResult, bool) {
	var best budgetSearchResult
	found := false

	var fallback budgetSearchResult

	for lo <= hi {
		mid := (lo + hi) / 2
		path, sz, ok := eval(mid)
		if !ok {
			break
		}
		if fallback.path == "" || sz < fallback.size || (sz == fallback.size && mid > fallback.param) {
			fallback = budgetSearchResult{path: path, param: mid, size: sz, exceeded: true}
		}
		if sz <= maxBytes {
			if !found || mid > best.param {
				best = budgetSearchResult{path: path, param: mid, size: sz}
				found = true
			}
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	if found {
		return best, true
	}
	if fallback.path != "" {
		return fallback, true
	}
	return budgetSearchResult{}, false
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
