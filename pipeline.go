package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	statusOptimised         = "optimised"
	statusSkipped           = "skipped"
	statusSkippedLargerWebP = "skipped-larger-than-webp"
	statusSkippedLargerMP4  = "skipped-larger-than-mp4"
	statusDryRun            = "dry-run"
	statusErrorPrefix       = "error: "
)

type fileTask struct {
	origSrc string
	workSrc string
	destDir string
	stem    string
	ext     string
	tmpDir  string
	bytesIn int64
	cfg     Config
	reg     *toolRegistry
	threads int
}

type formatSpec struct {
	targets func(destDir, stem, ext string, cfg Config, reg *toolRegistry) []string
	run     func(task fileTask) []OutputItem
}

var jpegFormatSpec = formatSpec{
	targets: func(destDir, stem, ext string, cfg Config, reg *toolRegistry) []string {
		targets := []string{filepath.Join(destDir, stem+ext)}
		if cfg.Lossless {
			if reg.Has(toolCjxl) {
				targets = append(targets, filepath.Join(destDir, stem+".jxl"))
			}
			return targets
		}
		if reg.Has(toolCwebp) {
			targets = append(targets, filepath.Join(destDir, stem+".webp"))
		}
		if reg.Has(toolAvifenc) {
			targets = append(targets, filepath.Join(destDir, stem+".avif"))
		}
		return targets
	},
	run: handleJPEG,
}

// formatSpecs maps every supported extension to its planned-target descriptor
// and Lane runner, keeping preflight collision checks and execution aligned.
var formatSpecs = map[string]formatSpec{
	".png": {
		targets: func(destDir, stem, _ string, cfg Config, reg *toolRegistry) []string {
			targets := []string{filepath.Join(destDir, stem+".png")}
			if reg.Has(toolCwebp) {
				targets = append(targets, filepath.Join(destDir, stem+".webp"))
			}
			if cfg.Lossless && reg.Has(toolCjxl) {
				targets = append(targets, filepath.Join(destDir, stem+".jxl"))
			}
			// Whether the image takes the photographic lane (pngquant
			// exit 99, borderline probe, or -photographic) is only known
			// after classification, so preflight assumes the AVIF
			// Variant may be emitted unless -graphic forbids it.
			if !cfg.Lossless && !cfg.Graphic && reg.Has(toolAvifenc) && (cfg.Photographic || reg.Has(toolPngquant)) {
				targets = append(targets, filepath.Join(destDir, stem+".avif"))
			}
			return targets
		},
		run: handlePNG,
	},
	".jpg":  jpegFormatSpec,
	".jpeg": jpegFormatSpec,
	".gif": {
		targets: func(destDir, stem, _ string, cfg Config, reg *toolRegistry) []string {
			var targets []string
			if reg.Has(toolGifsicle) {
				targets = append(targets, filepath.Join(destDir, stem+".gif"))
			}
			if !cfg.Lossless && reg.Has(toolGif2webp) {
				targets = append(targets, filepath.Join(destDir, stem+".webp"))
			}
			if !cfg.Lossless && reg.Has(toolFfmpeg) {
				if cfg.wantsGifMP4() {
					targets = append(targets, filepath.Join(destDir, stem+".mp4"))
				}
				if cfg.wantsGifWebM() {
					targets = append(targets, filepath.Join(destDir, stem+".webm"))
				}
			}
			return targets
		},
		run: handleGIF,
	},
	".svg": {
		targets: func(destDir, stem, _ string, _ Config, reg *toolRegistry) []string {
			if reg.Has(toolSvgo) {
				return []string{filepath.Join(destDir, stem+".svg")}
			}
			return nil
		},
		run: handleSVG,
	},
	".ico": {
		targets: func(destDir, stem, _ string, _ Config, _ *toolRegistry) []string {
			return []string{filepath.Join(destDir, stem+".ico")}
		},
		run: handleICO,
	},
}

func isSupportedExt(ext string) bool {
	_, ok := formatSpecs[strings.ToLower(ext)]
	return ok
}

func plannedTargets(src, baseDir string, cfg Config, reg *toolRegistry) []string {
	destDir, err := destDirFor(src, baseDir, cfg)
	if err != nil {
		return nil
	}
	ext := strings.ToLower(filepath.Ext(src))
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	spec, ok := formatSpecs[ext]
	if !ok {
		return nil
	}
	return spec.targets(destDir, stem, ext, cfg, reg)
}

// collisionErrors maps each file index whose planned outputs clash with
// a different source to its per-file error. Target keys are lowercased
// so same-stem sources cannot overwrite each other on case-insensitive
// filesystems either. Preflight also applies under -dry-run: nothing is
// written either way, and would-be collisions are reported up front.
func collisionErrors(files []string, baseDir string, cfg Config, reg *toolRegistry) map[int]string {
	planned := make([][]string, len(files))
	byTarget := map[string][]int{}
	for i, f := range files {
		planned[i] = plannedTargets(f, baseDir, cfg, reg)
		for _, tgt := range planned[i] {
			key := strings.ToLower(filepath.Clean(tgt))
			byTarget[key] = append(byTarget[key], i)
		}
	}
	errs := map[int]string{}
	for i := range files {
		for _, tgt := range planned[i] {
			idxs := byTarget[strings.ToLower(filepath.Clean(tgt))]
			if len(idxs) < 2 {
				continue
			}
			var others []string
			for _, j := range idxs {
				if j != i {
					others = append(others, files[j])
				}
			}
			errs[i] = fmt.Sprintf("output collision: %s also targeted by %s", tgt, strings.Join(others, ", "))
			break
		}
	}
	return errs
}

func processFile(src, baseDir string, cfg Config, reg *toolRegistry, encThreads int) FileResult {
	res := FileResult{
		Source:  src,
		BytesIn: fileSizeOrZero(src),
		Outputs: []OutputItem{},
	}
	ext := strings.ToLower(filepath.Ext(src))
	stem := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))

	destDir, err := destDirFor(src, baseDir, cfg)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	if cfg.DryRun {
		res.Outputs = append(res.Outputs, OutputItem{
			Target: filepath.Join(destDir, filepath.Base(src)),
			Format: strings.TrimPrefix(ext, "."),
			Status: statusDryRun,
		})
		return res
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		res.Error = err.Error()
		return res
	}

	// Stage temp files beside destination so atomic rename stays on the same Windows drive.
	staging, err := createStagingDir(destDir)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer staging.Close()
	tmpDir := staging.path

	workSrc := src
	if cfg.MaxWidth > 0 && ext != ".svg" && ext != ".gif" && ext != ".ico" && reg.Has(toolVipsthumbnail) {
		resized := filepath.Join(tmpDir, "resized"+ext)
		if runToFile(reg, resized, toolVipsthumbnail, src, "--size", fmt.Sprintf("%dx>", cfg.MaxWidth), "-o", resized) {
			workSrc = resized
		}
	}

	if spec, ok := formatSpecs[ext]; ok {
		res.Outputs = spec.run(fileTask{
			origSrc: src,
			workSrc: workSrc,
			destDir: destDir,
			stem:    stem,
			ext:     ext,
			tmpDir:  tmpDir,
			bytesIn: res.BytesIn,
			cfg:     cfg,
			reg:     reg,
			threads: encThreads,
		})
	}
	if res.Outputs == nil {
		res.Outputs = []OutputItem{}
	}
	return res
}

type laneRace struct {
	path string
	pipe string
	size int64
}

func (r *laneRace) consider(path, pipe string) {
	if sz, ok := nonEmptySize(path); ok && (r.path == "" || sz < r.size) {
		r.path, r.pipe, r.size = path, pipe, sz
	}
}

func runToFile(reg *toolRegistry, outPath, tool string, args ...string) bool {
	if !reg.Has(tool) {
		return false
	}
	_, _, code, err := reg.Run(reg.Path(tool), args...)
	if err != nil || code != 0 {
		return false
	}
	_, ok := nonEmptySize(outPath)
	return ok
}

func tryECT(reg *toolRegistry, inFile, outFile, basePipe, level string) (path, pipe string, size int64, ok bool) {
	if !reg.Has(toolEct) {
		return "", "", 0, false
	}
	if err := copyFile(inFile, outFile); err != nil {
		return "", "", 0, false
	}
	if !runToFile(reg, outFile, toolEct, level, "-strip", "-quiet", outFile) {
		return "", "", 0, false
	}
	sz, ok := nonEmptySize(outFile)
	if !ok {
		return "", "", 0, false
	}
	tag := "ect" + level
	if basePipe != "" {
		return outFile, basePipe + "+" + tag, sz, true
	}
	return outFile, tag, sz, true
}

func ectLevelFor(cfg Config) string {
	if cfg.Max {
		return "-9"
	}
	return "-3"
}

// optimisePNG runs the Optimised output PNG Lane shared by PNG files and ICO
// PNG frames. Under default/max Mode it reports photographic when pngquant exits 99.
// pngClass is how a PNG is classified for its WebP/AVIF Variants:
// graphic gets the quantised PNG plus the lossless-family WebP race,
// borderline races both branch families and commits the smallest per
// format, photographic gets lossless-only PNG plus photo WebP/AVIF.
type pngClass int

const (
	pngGraphic pngClass = iota
	pngBorderline
	pngPhotographic
)

// quantiseGraphicPNGWithEffort runs pngquant (--quality=65-85) plus --nofs and
// a lossless pass, using suffix on staging filenames so normal and escalated
// passes do not clobber each other. Returns refused=true when pngquant exits 99.
func quantiseGraphicPNGWithEffort(workSrc, tmpDir, suffix, pqSpeed string, reg *toolRegistry, threads int, thorough bool) (r laneRace, refused bool) {
	if !reg.Has(toolPngquant) {
		return r, false
	}
	pqOut := filepath.Join(tmpDir, "pq"+suffix+".png")
	_, _, code, err := reg.Run(reg.Path(toolPngquant), "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqOut, "--", workSrc)
	if code == 99 {
		return r, true
	}
	if err != nil || code != 0 {
		return r, false
	}
	r.consider(pqOut, "pngquant")
	if r.path == "" {
		return r, false
	}
	// Also test --nofs for flat graphics and keep whichever is smaller.
	pqNoFS := filepath.Join(tmpDir, "pq-nofs"+suffix+".png")
	if runToFile(reg, pqNoFS, toolPngquant, "--nofs", "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqNoFS, "--", workSrc) {
		r.consider(pqNoFS, "pngquant-nofs")
	}
	if optPNG, optPipe := losslessPNGNamed(r.path, tmpDir, suffix, reg, threads, thorough); optPNG != "" {
		if optSz, ok := nonEmptySize(optPNG); ok && optSz <= r.size {
			r.path = optPNG
			r.pipe = r.pipe + "+" + optPipe
			r.size = optSz
		}
	}
	return r, false
}

func optimisePNG(workSrc, tmpDir string, cfg Config, reg *toolRegistry, threads int, probe bool) (bestPath, pipe string, class pngClass) {
	if cfg.Lossless {
		best, p := losslessPNG(workSrc, tmpDir, reg, threads, true)
		return best, p, pngGraphic
	}
	if cfg.Photographic {
		// User-asserted photographic: quantisation is not attempted,
		// exactly as after a natural pngquant refusal (exit 99).
		best, p := losslessPNG(workSrc, tmpDir, reg, threads, cfg.Max)
		return best, p, pngPhotographic
	}

	pqSpeed := "3"
	if cfg.Max {
		pqSpeed = "1"
	}

	class = pngGraphic
	r, refused := quantiseGraphicPNGWithEffort(workSrc, tmpDir, "", pqSpeed, reg, threads, cfg.Max)
	if refused {
		if !cfg.Graphic {
			class = pngPhotographic
		}
	} else if r.path != "" && probe && !cfg.Graphic {
		// Borderline probe: refusal at a stricter quality floor while accepted
		// at 65-85 races both branch families (see handleBorderlinePNG). Probe
		// output is discarded; skipped when probe is false (ICO frames).
		probeOut := filepath.Join(tmpDir, "pq-probe.png")
		if _, _, code, _ := reg.Run(reg.Path(toolPngquant), "--quality=85-100", "--speed", pqSpeed, "--force", "--output", probeOut, "--", workSrc); code == 99 {
			class = pngBorderline
		}
	}

	if r.path == "" {
		r.path, r.pipe = losslessPNG(workSrc, tmpDir, reg, threads, cfg.Max)
	}
	return r.path, r.pipe, class
}

func handlePNG(task fileTask) []OutputItem {
	var outs []OutputItem
	pngDest := filepath.Join(task.destDir, task.stem+".png")
	webpDest := filepath.Join(task.destDir, task.stem+".webp")

	bestPNG, pngPipe, class := optimisePNG(task.workSrc, task.tmpDir, task.cfg, task.reg, task.threads, true)
	pngRes := laneEncodeResult{path: bestPNG, pipe: pngPipe}
	budgetActive := task.cfg.MaxBytes > 0 && !task.cfg.Lossless && class != pngPhotographic
	if budgetActive {
		pngRes = optimisePNGBudget(task, bestPNG, pngPipe)
	}
	pngItem := commitOrKeep(task.origSrc, pngRes.path, pngDest, task.tmpDir, "png", pngRes.pipe, task.bytesIn, 0, task.cfg.InPlace)
	if budgetActive {
		pngItem = applySameFormatLaneFlags(pngItem, pngRes, task.bytesIn, task.cfg.MaxBytes)
	}
	outs = append(outs, pngItem)

	if task.cfg.Lossless {
		wOut := filepath.Join(task.tmpDir, "lossless.webp")
		if runToFile(task.reg, wOut, toolCwebp, cwebpLosslessArgs(task.workSrc, wOut, 9, task.threads)...) {
			outs = append(outs, commitNew(wOut, webpDest, "webp", "cwebp-lossless-z9", task.bytesIn, 0))
		}
		jxlOut := filepath.Join(task.tmpDir, "lossless.jxl")
		if runToFile(task.reg, jxlOut, toolCjxl, "-d", "0", task.workSrc, jxlOut) {
			outs = append(outs, commitNew(jxlOut, filepath.Join(task.destDir, task.stem+".jxl"), "jxl", "cjxl-lossless", task.bytesIn, 0))
		}
		return outs
	}

	if class == pngPhotographic {
		// Photographic PNG: emit photographic WebP + AVIF.
		sess := newPerceptualSession(task.cfg, task.reg, task.workSrc, task.tmpDir)
		outs = append(outs, encodePhotoModern(sess, task.destDir, task.stem, task.bytesIn, task.threads)...)
		return outs
	}

	if class == pngBorderline {
		return append(outs, handleBorderlinePNG(task)...)
	}

	if webpRes := graphicWebpBudget(task); webpRes.path != "" {
		item := commitNew(webpRes.path, webpDest, "webp", webpRes.pipe, task.bytesIn, 0)
		outs = append(outs, applyVariantLaneFlags(item, webpRes))
	}
	return outs
}

// optimisePNGBudget applies Byte budget steering to a graphic PNG Optimised
// output: first escalating lossless effort (when not already in -max), then
// binary-searching pngquant palette size ncolors in [16, 256] without the
// --quality=65-85 floor if still over budget.
func optimisePNGBudget(task fileTask, bestPath, bestPipe string) laneEncodeResult {
	var r laneRace
	r.consider(bestPath, bestPipe)
	if r.path != "" && r.size <= task.cfg.MaxBytes {
		return laneEncodeResult{path: r.path, pipe: r.pipe}
	}

	// Step 1: escalate lossless effort (when not already run at -max).
	if !task.cfg.Max {
		esc, _ := quantiseGraphicPNGWithEffort(task.workSrc, task.tmpDir, "-esc", "1", task.reg, task.threads, true)
		if esc.path == "" {
			// If pngquant --speed 1 refused after --speed 3 succeeded, escalate
			// thorough lossless on the already-quantised bestPath rather than
			// falling back to unquantised workSrc.
			src := task.workSrc
			if bestPath != "" {
				src = bestPath
			}
			esc.path, esc.pipe = losslessPNGNamed(src, task.tmpDir, "-esc", task.reg, task.threads, true)
			if esc.path != "" && bestPath != "" && bestPipe != "" {
				esc.pipe = bestPipe + "+" + esc.pipe
			}
		}
		r.consider(esc.path, esc.pipe)
		if r.path != "" && r.size <= task.cfg.MaxBytes {
			return laneEncodeResult{path: r.path, pipe: r.pipe}
		}
	}

	// Step 2: binary-search pngquant palette size ncolors in [16, 256].
	if task.reg.Has(toolPngquant) {
		pqSpeed := "3"
		if task.cfg.Max {
			pqSpeed = "1"
		}
		pqPaths := map[int]string{}
		stepPipes := map[int]string{}
		found, ok := binarySearchBudget(16, 256, task.cfg.MaxBytes, func(n int) (string, int64, bool) {
			pqOut := filepath.Join(task.tmpDir, fmt.Sprintf("pq-c%d.png", n))
			if !runToFile(task.reg, pqOut, toolPngquant, strconv.Itoa(n), "--speed", pqSpeed, "--force", "--output", pqOut, "--", task.workSrc) {
				return "", 0, false
			}
			pqPaths[n] = pqOut
			candPath := pqOut
			candPipe := fmt.Sprintf("pngquant-c%d", n)
			candSz, ok := nonEmptySize(pqOut)
			if !ok {
				return "", 0, false
			}
			if optPNG, optPipe := losslessPNGNamed(pqOut, task.tmpDir, fmt.Sprintf("-c%d", n), task.reg, task.threads, false); optPNG != "" {
				if optSz, ok := nonEmptySize(optPNG); ok && optSz <= candSz {
					candPath, candPipe, candSz = optPNG, candPipe+"+"+optPipe, optSz
				}
			}
			stepPipes[n] = candPipe
			return candPath, candSz, true
		})
		if ok {
			finalPath, finalPipe, finalSz := found.path, stepPipes[found.param], found.size
			if pqSrc := pqPaths[found.param]; pqSrc != "" {
				if optPNG, optPipe := losslessPNGNamed(pqSrc, task.tmpDir, "-win", task.reg, task.threads, true); optPNG != "" {
					if optSz, ok := nonEmptySize(optPNG); ok && optSz <= finalSz {
						finalPath, finalPipe, finalSz = optPNG, fmt.Sprintf("pngquant-c%d+%s", found.param, optPipe), optSz
					}
				}
			}
			if finalSz <= task.cfg.MaxBytes {
				return laneEncodeResult{path: finalPath, pipe: finalPipe}
			}
			r.consider(finalPath, finalPipe)
		}
	}

	return laneEncodeResult{
		path:           r.path,
		pipe:           r.pipe,
		budgetExceeded: r.path != "" && r.size > task.cfg.MaxBytes,
	}
}

// graphicWebpCandidate races the graphic-branch WebP lanes (quantised
// -> lossless, near-lossless, pure lossless) and returns the smallest
// candidate without committing it.
func graphicWebpCandidate(task fileTask) (string, string) {
	zLevel := 6
	pqSpeed := "3"
	if task.cfg.Max {
		zLevel = 9
		pqSpeed = "1"
	}
	return graphicWebpCandidateWithEffort(task, "", zLevel, pqSpeed)
}

func graphicWebpCandidateWithEffort(task fileTask, suffix string, zLevel int, pqSpeed string) (string, string) {
	if !task.reg.Has(toolCwebp) {
		return "", ""
	}
	var wRace laneRace

	// Lane 1: pngquant --nofs -> cwebp -lossless
	if task.reg.Has(toolPngquant) {
		qSrc := filepath.Join(task.tmpDir, "pq-nofs"+suffix+".png")
		if _, ok := nonEmptySize(qSrc); !ok {
			_, _, _, _ = task.reg.Run(task.reg.Path(toolPngquant), "--nofs", "--quality=65-85", "--speed", pqSpeed, "--force", "--output", qSrc, "--", task.workSrc)
		}
		if _, ok := nonEmptySize(qSrc); ok {
			w1 := filepath.Join(task.tmpDir, "pq-lossless"+suffix+".webp")
			if runToFile(task.reg, w1, toolCwebp, cwebpLosslessArgs(qSrc, w1, zLevel, task.threads)...) {
				wRace.consider(w1, fmt.Sprintf("pngquant-nofs+cwebp-lossless-z%d", zLevel))
			}
		}
	}

	// Lane 2: cwebp -near_lossless 60
	w2 := filepath.Join(task.tmpDir, "near"+suffix+".webp")
	nlArgs := []string{"-near_lossless", "60", "-z", strconv.Itoa(zLevel), "-quiet"}
	if task.threads > 1 {
		nlArgs = append(nlArgs, "-mt")
	}
	nlArgs = append(nlArgs, task.workSrc, "-o", w2)
	if runToFile(task.reg, w2, toolCwebp, nlArgs...) {
		wRace.consider(w2, fmt.Sprintf("cwebp-near-lossless-z%d", zLevel))
	}

	// Lane 3: pure cwebp -lossless
	w3 := filepath.Join(task.tmpDir, "pure"+suffix+".webp")
	if runToFile(task.reg, w3, toolCwebp, cwebpLosslessArgs(task.workSrc, w3, zLevel, task.threads)...) {
		wRace.consider(w3, fmt.Sprintf("cwebp-lossless-z%d", zLevel))
	}

	return wRace.path, wRace.pipe
}

// graphicWebpBudget runs the graphic WebP race and, under -max-bytes,
// escalates lossless effort before binary-searching Indexed WebP palette
// size ncolors in [16, 256].
func graphicWebpBudget(task fileTask) laneEncodeResult {
	var r laneRace
	p, pipe := graphicWebpCandidate(task)
	r.consider(p, pipe)
	if task.cfg.MaxBytes <= 0 || (r.path != "" && r.size <= task.cfg.MaxBytes) {
		return laneEncodeResult{path: r.path, pipe: r.pipe}
	}

	// Step 1: escalate lossless effort (when not already run at -max).
	if !task.cfg.Max {
		ep, epipe := graphicWebpCandidateWithEffort(task, "-esc", 9, "1")
		r.consider(ep, epipe)
		if r.path != "" && r.size <= task.cfg.MaxBytes {
			return laneEncodeResult{path: r.path, pipe: r.pipe}
		}
	}

	// Step 2: binary-search Indexed WebP palette size ncolors in [16, 256].
	if task.reg.Has(toolPngquant) && task.reg.Has(toolCwebp) {
		pqSpeed := "3"
		searchZ := 6
		if task.cfg.Max {
			pqSpeed = "1"
			searchZ = 9
		}
		pqPaths := map[int]string{}
		found, ok := binarySearchBudget(16, 256, task.cfg.MaxBytes, func(n int) (string, int64, bool) {
			qSrc := filepath.Join(task.tmpDir, fmt.Sprintf("pq-nofs-c%d.png", n))
			if !runToFile(task.reg, qSrc, toolPngquant, strconv.Itoa(n), "--nofs", "--speed", pqSpeed, "--force", "--output", qSrc, "--", task.workSrc) {
				return "", 0, false
			}
			pqPaths[n] = qSrc
			wOut := filepath.Join(task.tmpDir, fmt.Sprintf("pq-lossless-c%d.webp", n))
			if !runToFile(task.reg, wOut, toolCwebp, cwebpLosslessArgs(qSrc, wOut, searchZ, task.threads)...) {
				return "", 0, false
			}
			sz, ok := nonEmptySize(wOut)
			return wOut, sz, ok
		})
		if ok {
			finalPath := found.path
			finalPipe := fmt.Sprintf("pngquant-nofs-c%d+cwebp-lossless-z%d", found.param, searchZ)
			finalSz := found.size
			if !task.cfg.Max {
				if qSrc := pqPaths[found.param]; qSrc != "" {
					wWin := filepath.Join(task.tmpDir, "pq-lossless-win.webp")
					if runToFile(task.reg, wWin, toolCwebp, cwebpLosslessArgs(qSrc, wWin, 9, task.threads)...) {
						if sz, ok := nonEmptySize(wWin); ok && sz <= finalSz {
							finalPath, finalPipe, finalSz = wWin, fmt.Sprintf("pngquant-nofs-c%d+cwebp-lossless-z9", found.param), sz
						}
					}
				}
			}
			if finalSz <= task.cfg.MaxBytes {
				return laneEncodeResult{path: finalPath, pipe: finalPipe}
			}
			r.consider(finalPath, finalPipe)
		}
	}

	return laneEncodeResult{
		path:           r.path,
		pipe:           r.pipe,
		budgetExceeded: r.path != "" && r.size > task.cfg.MaxBytes,
	}
}

// handleBorderlinePNG races both branch families for a borderline PNG:
// the smallest WebP candidate (graphic lossless race vs photographic
// lossy) is committed, and the AVIF Variant is judged against it by the
// usual commitAVIF rule. Under -max-bytes, a candidate meeting the budget
// beats one that does not. The PNG Optimised output is already committed.
func handleBorderlinePNG(task fileTask) []OutputItem {
	sess := newPerceptualSession(task.cfg, task.reg, task.workSrc, task.tmpDir)
	photo := collectPhotoCandidates(sess, task.threads)
	gRes := graphicWebpBudget(task)
	webpRes := chooseBorderlineWebP(photo.webp, gRes, task.cfg.MaxBytes)
	return commitPhotoOutputs(photo, webpRes, task.destDir, task.stem, task.bytesIn)
}

func chooseBorderlineWebP(photo, graphic laneEncodeResult, maxBytes int64) laneEncodeResult {
	if graphic.path == "" {
		return photo
	}
	if photo.path == "" {
		return graphic
	}
	pSz, pOK := nonEmptySize(photo.path)
	gSz, gOK := nonEmptySize(graphic.path)
	if !gOK {
		return photo
	}
	if !pOK {
		return graphic
	}
	if maxBytes > 0 {
		pFits := pSz <= maxBytes
		gFits := gSz <= maxBytes
		if gFits && !pFits {
			return graphic
		}
		if pFits && !gFits {
			return photo
		}
	}
	if gSz < pSz {
		return graphic
	}
	return photo
}

func losslessPNG(inFile, tmpDir string, reg *toolRegistry, threads int, thorough bool) (string, string) {
	return losslessPNGNamed(inFile, tmpDir, "", reg, threads, thorough)
}

func losslessPNGNamed(inFile, tmpDir, suffix string, reg *toolRegistry, threads int, thorough bool) (string, string) {
	var r laneRace
	if reg.Has(toolOxipng) {
		oxiOut := filepath.Join(tmpDir, "oxi"+suffix+".png")
		args := []string{"--strip", "safe", "-t", strconv.Itoa(threads), "--out", oxiOut}
		if thorough {
			args = append([]string{"-o", "max", "-Z"}, args...)
		} else {
			args = append([]string{"-o", "2"}, args...)
		}
		args = append(args, inFile)
		if runToFile(reg, oxiOut, toolOxipng, args...) {
			r.consider(oxiOut, "oxipng")
		}
	}

	ectLevel := "-3"
	if thorough {
		ectLevel = "-9"
	}
	srcForEct := inFile
	if r.path != "" {
		srcForEct = r.path
	}
	if p, pipe, _, ok := tryECT(reg, srcForEct, filepath.Join(tmpDir, "ect"+suffix+".png"), r.pipe, ectLevel); ok {
		r.consider(p, pipe)
	}
	return r.path, r.pipe
}

func handleJPEG(task fileTask) []OutputItem {
	var outs []OutputItem
	jpgDest := filepath.Join(task.destDir, task.stem+task.ext)

	if task.cfg.Lossless {
		bestPath, pipe := losslessJPEG(task.workSrc, task.tmpDir, task.reg)
		outs = append(outs, commitOrKeep(task.origSrc, bestPath, jpgDest, task.tmpDir, "jpeg", pipe, task.bytesIn, 0, task.cfg.InPlace))
		// Lossless JPEG XL transcode Variant, only when strictly smaller.
		jxlOut := filepath.Join(task.tmpDir, "lossless.jxl")
		if runToFile(task.reg, jxlOut, toolCjxl, "--lossless_jpeg=1", task.workSrc, jxlOut) {
			outs = append(outs, commitNew(jxlOut, filepath.Join(task.destDir, task.stem+".jxl"), "jxl", "cjxl-lossless", task.bytesIn, 0))
		}
		return outs
	}

	sess := newPerceptualSession(task.cfg, task.reg, task.workSrc, task.tmpDir)

	// 1. Optimised JPEG (suitable MozJPEG cjpeg, else the lossless
	// jpegtran/ect race below, whose pipeline name reports the path taken).
	var jpgRes laneEncodeResult
	if task.reg.Has(toolCjpeg) && task.reg.CjpegSuitable() {
		jpgRes = sess.encode(sess.mozjpegSpec())
	}
	if jpgRes.path == "" {
		jpgRes.path, jpgRes.pipe = losslessJPEG(task.workSrc, task.tmpDir, task.reg)
		if task.cfg.MaxBytes > 0 {
			if sz, ok := nonEmptySize(jpgRes.path); ok && sz > task.cfg.MaxBytes {
				jpgRes.budgetExceeded = true
			}
		}
	} else if bestSz, ok := nonEmptySize(jpgRes.path); ok {
		if p, pipe, sz, ok := tryECT(task.reg, jpgRes.path, filepath.Join(task.tmpDir, "post-ect.jpg"), jpgRes.pipe, ectLevelFor(task.cfg)); ok && sz < bestSz {
			jpgRes.path, jpgRes.pipe = p, pipe
			if task.cfg.MaxBytes > 0 {
				jpgRes.budgetExceeded = sz > task.cfg.MaxBytes
			}
		}
	}
	jpgItem := commitOrKeep(task.origSrc, jpgRes.path, jpgDest, task.tmpDir, "jpeg", jpgRes.pipe, task.bytesIn, jpgRes.metric, task.cfg.InPlace)
	jpgItem = applySameFormatLaneFlags(jpgItem, jpgRes, task.bytesIn, task.cfg.MaxBytes)
	outs = append(outs, jpgItem)

	// 2. Photographic WebP + AVIF.
	outs = append(outs, encodePhotoModern(sess, task.destDir, task.stem, task.bytesIn, task.threads)...)
	return outs
}

func losslessJPEG(inFile, tmpDir string, reg *toolRegistry) (string, string) {
	var r laneRace
	out := filepath.Join(tmpDir, "jt.jpg")
	if runToFile(reg, out, toolJpegtran, "-copy", "none", "-optimize", "-progressive", "-outfile", out, inFile) {
		r.consider(out, "jpegtran")
	}
	if p, pipe, _, ok := tryECT(reg, inFile, filepath.Join(tmpDir, "ect.jpg"), "", "-9"); ok {
		r.consider(p, pipe)
	}
	return r.path, r.pipe
}

type photoCandidates struct {
	webp laneEncodeResult
	avif laneEncodeResult
}

// collectPhotoCandidates encodes the photographic WebP and AVIF
// candidates without committing them, so borderline PNGs can race the
// WebP against the graphic branch before committing.
func collectPhotoCandidates(sess *perceptualSession, threads int) photoCandidates {
	var c photoCandidates
	if sess.hasTool(toolCwebp) {
		if res := sess.encode(sess.photoWebpSpec(threads)); res.path != "" {
			if _, ok := nonEmptySize(res.path); ok {
				c.webp = res
			}
		}
	}
	if sess.hasTool(toolAvifenc) {
		if res := sess.encode(sess.photoAvifSpec(threads)); res.path != "" {
			if _, ok := nonEmptySize(res.path); ok {
				c.avif = res
			}
		}
	}
	return c
}

func encodePhotoModern(sess *perceptualSession, destDir, stem string, bytesIn int64, threads int) []OutputItem {
	c := collectPhotoCandidates(sess, threads)
	return commitPhotoOutputs(c, c.webp, destDir, stem, bytesIn)
}

// commitPhotoOutputs commits the chosen WebP candidate (against the
// photographic candidates in c) and then the AVIF candidate, judged
// against the committed WebP size by the usual rule.
func commitPhotoOutputs(c photoCandidates, webpRes laneEncodeResult, destDir, stem string, bytesIn int64) []OutputItem {
	var outs []OutputItem
	var webpSize int64
	var hasWebP bool
	if webpRes.path != "" {
		if sz, ok := nonEmptySize(webpRes.path); ok {
			webpSize, hasWebP = sz, true
			item := commitNew(webpRes.path, filepath.Join(destDir, stem+".webp"), "webp", webpRes.pipe, bytesIn, webpRes.metric)
			outs = append(outs, applyVariantLaneFlags(item, webpRes))
		}
	}
	if item, ok := commitAVIF(c.avif.path, filepath.Join(destDir, stem+".avif"), c.avif.pipe, bytesIn, webpSize, hasWebP, c.avif.metric); ok {
		outs = append(outs, applyVariantLaneFlags(item, c.avif))
	}
	return outs
}

// applyVariantLaneFlags attaches budget/perceptual warning flags only when the
// Variant was actually committed (unwritten skipped Variants emit no warnings).
func applyVariantLaneFlags(item OutputItem, res laneEncodeResult) OutputItem {
	if item.Status != statusOptimised {
		return item
	}
	item.BudgetExceeded = res.budgetExceeded
	item.TargetMissed = res.targetMissed
	return item
}

// applySameFormatLaneFlags attaches budget/perceptual warning flags for a
// same-format Optimised output. When the candidate was rejected and the
// untouched source was kept (statusSkipped), BudgetExceeded reflects the kept
// source rather than the discarded candidate, and TargetMissed is not set.
func applySameFormatLaneFlags(item OutputItem, res laneEncodeResult, bytesIn, maxBytes int64) OutputItem {
	switch item.Status {
	case statusOptimised:
		item.BudgetExceeded = res.budgetExceeded
		item.TargetMissed = res.targetMissed
	case statusSkipped:
		if maxBytes > 0 && bytesIn > maxBytes {
			item.BudgetExceeded = true
		}
	}
	return item
}

type gifInfo struct {
	width       int
	height      int
	animated    bool
	transparent bool
}

// inspectGIF decodes metadata and simulates 1-bit frame opacity across GIF
// disposals so delta-compressed opaque animations and unused transparent
// palette entries are not misclassified as transparent.
func inspectGIF(path string) (gifInfo, bool) {
	f, err := os.Open(path)
	if err != nil {
		return gifInfo{}, false
	}
	defer f.Close()
	cfg, err := gif.DecodeConfig(f)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 64<<20 {
		return gifInfo{}, false
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return gifInfo{}, false
	}
	g, err := gif.DecodeAll(f)
	if err != nil {
		return gifInfo{}, false
	}
	width, height := g.Config.Width, g.Config.Height
	if (width <= 0 || height <= 0) && len(g.Image) > 0 {
		b := g.Image[0].Bounds()
		width, height = b.Max.X, b.Max.Y
	}
	animated := len(g.Image) > 1
	if !animated || width < 2 || height < 2 {
		return gifInfo{width: width, height: height, animated: animated}, true
	}

	canvas := image.Rect(0, 0, width, height)
	opaque := make([]bool, width*height)
	var saved []bool
	for k, img := range g.Image {
		if k > 0 && k-1 < len(g.Disposal) {
			switch g.Disposal[k-1] {
			case gif.DisposalBackground:
				rect := g.Image[k-1].Bounds().Intersect(canvas)
				for y := rect.Min.Y; y < rect.Max.Y; y++ {
					row := opaque[y*width:]
					for x := rect.Min.X; x < rect.Max.X; x++ {
						row[x] = false
					}
				}
			case gif.DisposalPrevious:
				if saved != nil {
					copy(opaque, saved)
				} else {
					clear(opaque)
				}
			}
		}
		if k < len(g.Disposal) && g.Disposal[k] == gif.DisposalPrevious {
			if saved == nil {
				saved = make([]bool, len(opaque))
			}
			copy(saved, opaque)
		}
		b := img.Bounds()
		rect := b.Intersect(canvas)
		for y := rect.Min.Y; y < rect.Max.Y; y++ {
			row := opaque[y*width:]
			pixRow := img.Pix[(y-b.Min.Y)*img.Stride:]
			for x := rect.Min.X; x < rect.Max.X; x++ {
				idx := int(pixRow[x-b.Min.X])
				if idx < len(img.Palette) {
					if _, _, _, a := img.Palette[idx].RGBA(); a == 0xffff {
						row[x] = true
					}
				}
			}
		}
		for _, op := range opaque {
			if !op {
				return gifInfo{width: width, height: height, animated: true, transparent: true}, true
			}
		}
	}
	return gifInfo{width: width, height: height, animated: true, transparent: false}, true
}

func handleGIF(task fileTask) []OutputItem {
	var outs []OutputItem
	if task.reg.Has(toolGifsicle) {
		out := filepath.Join(task.tmpDir, "opt.gif")
		args := []string{"-O3"}
		pipe := "gifsicle-O3"
		if !task.cfg.Lossless && task.cfg.GifLossy > 0 {
			args = append(args, fmt.Sprintf("--lossy=%d", task.cfg.GifLossy))
			pipe += fmt.Sprintf("-lossy%d", task.cfg.GifLossy)
		}
		if !task.cfg.Lossless && task.cfg.GifColors > 0 {
			args = append(args, "--colors", strconv.Itoa(task.cfg.GifColors))
			pipe += fmt.Sprintf("-c%d", task.cfg.GifColors)
		}
		args = append(args, "-o", out, task.workSrc)
		if _, _, code, err := task.reg.Run(task.reg.Path(toolGifsicle), args...); err == nil && code == 0 {
			outs = append(outs, commitOrKeep(task.origSrc, out, filepath.Join(task.destDir, task.stem+".gif"), task.tmpDir, "gif", pipe, task.bytesIn, 0, task.cfg.InPlace))
		}
	}
	if !task.cfg.Lossless {
		out := filepath.Join(task.tmpDir, "anim.webp")
		if runToFile(task.reg, out, toolGif2webp, "-mixed", "-quiet", task.workSrc, "-o", out) {
			outs = append(outs, commitNew(out, filepath.Join(task.destDir, task.stem+".webp"), "webp", "gif2webp-mixed", task.bytesIn, 0))
		}
		if (task.cfg.wantsGifMP4() || task.cfg.wantsGifWebM()) && task.reg.Has(toolFfmpeg) {
			outs = append(outs, encodeGIFVideo(task)...)
		}
	}
	return outs
}

func encodeGIFVideo(task fileTask) []OutputItem {
	info, ok := inspectGIF(task.workSrc)
	if !ok || !info.animated || info.transparent || info.width < 2 || info.height < 2 {
		return nil
	}
	baseArgs := []string{"-v", "error", "-y", "-i", task.workSrc, "-an", "-sn", "-dn"}
	if info.width%2 != 0 || info.height%2 != 0 {
		// Literal \, escapes the comma inside FFmpeg's filtergraph parser.
		baseArgs = append(baseArgs, "-vf", `crop=iw-mod(iw\,2):ih-mod(ih\,2):0:0`)
	}
	threads := strconv.Itoa(task.threads)
	var outs []OutputItem
	var mp4Size int64
	var hasMP4 bool

	if task.cfg.wantsGifMP4() {
		preset, pipe := "medium", "ffmpeg-h264-crf24"
		if task.cfg.Max {
			preset, pipe = "slow", "ffmpeg-h264-crf24-slow"
		}
		mp4Out := filepath.Join(task.tmpDir, "video.mp4")
		args := append([]string(nil), baseArgs...)
		args = append(args, "-c:v", "libx264", "-pix_fmt", "yuv420p", "-crf", "24", "-preset", preset, "-fps_mode", "passthrough", "-movflags", "+faststart", "-threads", threads, mp4Out)
		if runToFile(task.reg, mp4Out, toolFfmpeg, args...) {
			if sz, ok := nonEmptySize(mp4Out); ok {
				mp4Size, hasMP4 = sz, true
				outs = append(outs, commitNew(mp4Out, filepath.Join(task.destDir, task.stem+".mp4"), "mp4", pipe, task.bytesIn, 0))
			}
		}
	}

	if task.cfg.wantsGifWebM() {
		webmOut := filepath.Join(task.tmpDir, "video.webm")
		vp9Base := append([]string(nil), baseArgs...)
		cpuUsed, pipe := "2", "ffmpeg-vp9-crf32"
		if task.cfg.Max {
			cpuUsed, pipe = "1", "ffmpeg-vp9-crf32-2pass"
		}
		vp9Base = append(vp9Base, "-c:v", "libvpx-vp9", "-b:v", "0", "-crf", "32", "-pix_fmt", "yuv420p", "-row-mt", "1", "-cpu-used", cpuUsed, "-fps_mode", "passthrough", "-threads", threads)
		var encoded bool
		if task.cfg.Max {
			passLog := filepath.Join(task.tmpDir, "vp9-2pass")
			pass1 := append(append([]string(nil), vp9Base...), "-pass", "1", "-passlogfile", passLog, "-f", "null", os.DevNull)
			if _, _, code, err := task.reg.Run(task.reg.Path(toolFfmpeg), pass1...); err == nil && code == 0 {
				pass2 := append(append([]string(nil), vp9Base...), "-pass", "2", "-passlogfile", passLog, webmOut)
				encoded = runToFile(task.reg, webmOut, toolFfmpeg, pass2...)
			}
		} else {
			args := append(vp9Base, webmOut)
			encoded = runToFile(task.reg, webmOut, toolFfmpeg, args...)
		}
		if encoded {
			if item, ok := commitSecondaryVariant(webmOut, filepath.Join(task.destDir, task.stem+".webm"), "webm", pipe, task.bytesIn, mp4Size, hasMP4, statusSkippedLargerMP4, 0); ok {
				outs = append(outs, item)
			}
		}
	}
	return outs
}

const svgNamespace = "http://www.w3.org/2000/svg"

func validateSVG(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("invalid svg output: %w", err)
	}
	defer f.Close()

	dec := xml.NewDecoder(f)
	depth := 0
	rootSeen := false
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("invalid svg xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if depth == 0 {
				if rootSeen {
					return errors.New("invalid svg xml: multiple root elements")
				}
				if t.Name.Local != "svg" || (t.Name.Space != "" && t.Name.Space != svgNamespace) {
					return fmt.Errorf("invalid svg xml: unexpected root element <%s>", t.Name.Local)
				}
				rootSeen = true
			}
			depth++
		case xml.EndElement:
			depth--
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
				return errors.New("invalid svg xml: unexpected text outside root element")
			}
		}
	}
	if !rootSeen {
		return errors.New("invalid svg xml: missing <svg> root element")
	}
	return nil
}

// defaultSVGOConfig keeps ARIA role attributes (SVGO strips role="img" by
// default) when the user has not provided their own svgo.config.* file.
const defaultSVGOConfig = `module.exports = {
  plugins: [
    {
      name: 'preset-default',
      params: {
        overrides: {
          removeUnknownsAndDefaults: { keepRoleAttr: true },
        },
      },
    },
  ],
};
`

func hasUserSVGOConfig(dir string) bool {
	for {
		for _, name := range []string{"svgo.config.mjs", "svgo.config.cjs", "svgo.config.js"} {
			if st, err := os.Stat(filepath.Join(dir, name)); err == nil && !st.IsDir() {
				return true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func handleSVG(task fileTask) []OutputItem {
	if !task.reg.Has(toolSvgo) {
		return nil
	}
	out := filepath.Join(task.tmpDir, "opt.svg")
	dest := filepath.Join(task.destDir, task.stem+".svg")
	args := []string{"-q", "--input", task.origSrc, "--output", out}
	if wd, err := os.Getwd(); err != nil || !hasUserSVGOConfig(wd) {
		cfgPath := filepath.Join(task.tmpDir, "svgo.config.cjs")
		if err := os.WriteFile(cfgPath, []byte(defaultSVGOConfig), 0o600); err == nil {
			args = append(args, "--config", cfgPath)
		}
	}
	if _, _, code, err := task.reg.Run(task.reg.Path(toolSvgo), args...); err == nil && code == 0 {
		if err := validateSVG(out); err != nil {
			return []OutputItem{outputError(dest, "svg", "svgo", err)}
		}
		return []OutputItem{commitOrKeep(task.origSrc, out, dest, task.tmpDir, "svg", "svgo", task.bytesIn, 0, task.cfg.InPlace)}
	}
	return nil
}

func cwebpLosslessArgs(in, out string, zLevel, threads int) []string {
	args := []string{"-lossless", "-z", strconv.Itoa(zLevel), "-quiet"}
	if threads > 1 {
		args = append(args, "-mt")
	}
	return append(args, in, "-o", out)
}

func outputError(target, format, pipe string, err error) OutputItem {
	return OutputItem{Target: target, Format: format, Pipeline: pipe, Status: statusErrorPrefix + err.Error()}
}

func commitSmaller(candPath, destPath, format, pipe string, bytesIn, candSize int64, metric float64) OutputItem {
	if err := atomicCommit(candPath, destPath); err != nil {
		return outputError(destPath, format, pipe, err)
	}
	return OutputItem{
		Target:   destPath,
		Format:   format,
		Pipeline: pipe,
		BytesOut: candSize,
		SavedPct: savedPct(bytesIn, candSize),
		Metric:   metric,
		Status:   statusOptimised,
	}
}

func commitOrKeep(origSrc, candPath, destPath, tmpDir, format, pipe string, bytesIn int64, metric float64, inPlace bool) OutputItem {
	candSize, ok := nonEmptySize(candPath)
	if !ok || candSize >= bytesIn {
		// Bytes actually written: the source-size copy in separate-output
		// mode, nothing in place (original left untouched).
		written := int64(0)
		if !inPlace && origSrc != destPath {
			staged := filepath.Join(tmpDir, "keep"+filepath.Ext(destPath))
			if err := copyFile(origSrc, staged); err != nil {
				_ = os.Remove(staged)
				return outputError(destPath, format, pipe, err)
			}
			if err := atomicCommit(staged, destPath); err != nil {
				_ = os.Remove(staged)
				return outputError(destPath, format, pipe, err)
			}
			written = bytesIn
		}
		return OutputItem{
			Target:   destPath,
			Format:   format,
			Pipeline: pipe,
			BytesOut: written,
			SavedPct: 0,
			Metric:   metric,
			Status:   statusSkipped,
		}
	}
	return commitSmaller(candPath, destPath, format, pipe, bytesIn, candSize, metric)
}

func commitNew(candPath, destPath, format, pipe string, bytesIn int64, metric float64) OutputItem {
	candSize, ok := nonEmptySize(candPath)
	// Variants commit only when strictly smaller than the source.
	if !ok || candSize >= bytesIn {
		return OutputItem{
			Target:   destPath,
			Format:   format,
			Pipeline: pipe,
			BytesOut: 0,
			Metric:   metric,
			Status:   statusSkipped,
		}
	}
	return commitSmaller(candPath, destPath, format, pipe, bytesIn, candSize, metric)
}

func commitSecondaryVariant(candPath, destPath, format, pipe string, bytesIn, baselineSize int64, hasBaseline bool, largerStatus string, metric float64) (OutputItem, bool) {
	candSize, ok := nonEmptySize(candPath)
	if !ok {
		return OutputItem{}, false
	}
	if hasBaseline && candSize >= baselineSize {
		return OutputItem{
			Target:   destPath,
			Format:   format,
			Pipeline: pipe,
			BytesOut: 0,
			Status:   largerStatus,
		}, true
	}
	return commitNew(candPath, destPath, format, pipe, bytesIn, metric), true
}

func commitAVIF(candPath, destPath, pipe string, bytesIn, webpSize int64, hasWebP bool, metric float64) (OutputItem, bool) {
	return commitSecondaryVariant(candPath, destPath, "avif", pipe, bytesIn, webpSize, hasWebP, statusSkippedLargerWebP, metric)
}

func summarizeRun(mode string, workers, encThreads int, results []FileResult, missing []string, errOut io.Writer) Summary {
	sum := Summary{
		OK:          true,
		Mode:        mode,
		Workers:     workers,
		EncThreads:  encThreads,
		Files:       len(results),
		Items:       results,
		MissingNote: missing,
	}
	for _, r := range results {
		sum.BytesIn += r.BytesIn
		if r.Error != "" {
			sum.OK = false
		}
		for _, o := range r.Outputs {
			if msg, isErr := strings.CutPrefix(o.Status, statusErrorPrefix); isErr {
				sum.OK = false
				if errOut != nil {
					fmt.Fprintf(errOut, "picrunch: %s: %s\n", o.Target, msg)
				}
			}
			if o.BudgetExceeded && errOut != nil {
				if o.BytesOut > 0 {
					fmt.Fprintf(errOut, "picrunch: warning: %s exceeds byte budget (%d bytes)\n", o.Target, o.BytesOut)
				} else {
					fmt.Fprintf(errOut, "picrunch: warning: %s exceeds byte budget\n", o.Target)
				}
			}
			if o.TargetMissed && errOut != nil {
				fmt.Fprintf(errOut, "picrunch: warning: %s missed perceptual target (metric %g)\n", o.Target, o.Metric)
			}
			if o.Status == statusOptimised || o.Status == statusSkipped {
				sum.BytesOut += o.BytesOut
			}
		}
	}
	return sum
}

func savedPct(in, out int64) float64 {
	if in <= 0 {
		return 0
	}
	return math.Round((float64(in-out)/float64(in))*1000) / 10
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func nonEmptySize(p string) (int64, bool) {
	if p == "" {
		return 0, false
	}
	st, err := os.Stat(p)
	if err != nil || st.Size() <= 0 {
		return 0, false
	}
	return st.Size(), true
}

func fileSizeOrZero(p string) int64 {
	st, err := os.Stat(p)
	if err != nil {
		return 0
	}
	return st.Size()
}
