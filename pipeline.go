package main

import (
	"fmt"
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
	statusDryRun            = "dry-run"
	statusErrorPrefix       = "error: "
)

type formatSpec struct {
	targets func(destDir, stem, ext string, cfg Config, reg *toolRegistry) []string
	run     func(origSrc, workSrc, destDir, stem, ext, tmpDir string, bytesIn int64, cfg Config, reg *toolRegistry, threads int) []OutputItem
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
			// Whether pngquant refuses the image (exit 99) is only known after
			// it runs, so preflight assumes the AVIF Variant may be emitted.
			if !cfg.Lossless && reg.Has(toolPngquant) && reg.Has(toolAvifenc) {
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
	tmpDir, err := os.MkdirTemp(destDir, ".picrunch-*")
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer os.RemoveAll(tmpDir)

	workSrc := src
	if cfg.MaxWidth > 0 && ext != ".svg" && ext != ".gif" && ext != ".ico" && reg.Has(toolVipsthumbnail) {
		resized := filepath.Join(tmpDir, "resized"+ext)
		if runToFile(reg, resized, toolVipsthumbnail, src, "--size", fmt.Sprintf("%dx>", cfg.MaxWidth), "-o", resized) {
			workSrc = resized
		}
	}

	if spec, ok := formatSpecs[ext]; ok {
		res.Outputs = spec.run(src, workSrc, destDir, stem, ext, tmpDir, res.BytesIn, cfg, reg, encThreads)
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
// PNG frames. Under default/max Mode it reports photoLike when pngquant exits 99.
func optimisePNG(workSrc, tmpDir string, cfg Config, reg *toolRegistry, threads int) (bestPath, pipe string, photoLike bool) {
	if cfg.Lossless {
		best, p := losslessPNG(workSrc, tmpDir, reg, threads, true)
		return best, p, false
	}

	pqSpeed := "3"
	if cfg.Max {
		pqSpeed = "1"
	}

	var r laneRace
	if reg.Has(toolPngquant) {
		pqOut := filepath.Join(tmpDir, "pq.png")
		_, _, code, err := reg.Run(reg.Path(toolPngquant), "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqOut, "--", workSrc)
		if code == 99 {
			photoLike = true
		} else if err == nil && code == 0 {
			r.consider(pqOut, "pngquant")
			if r.path != "" {
				// Also test --nofs for flat graphics and keep whichever is smaller.
				pqNoFS := filepath.Join(tmpDir, "pq-nofs.png")
				if runToFile(reg, pqNoFS, toolPngquant, "--nofs", "--quality=65-85", "--speed", pqSpeed, "--force", "--output", pqNoFS, "--", workSrc) {
					r.consider(pqNoFS, "pngquant-nofs")
				}
				if optPNG, optPipe := losslessPNG(r.path, tmpDir, reg, threads, cfg.Max); optPNG != "" {
					if optSz, ok := nonEmptySize(optPNG); ok && optSz <= r.size {
						r.path = optPNG
						r.pipe = r.pipe + "+" + optPipe
					}
				}
			}
		}
	}

	if r.path == "" {
		r.path, r.pipe = losslessPNG(workSrc, tmpDir, reg, threads, cfg.Max)
	}
	return r.path, r.pipe, photoLike
}

func handlePNG(origSrc, workSrc, destDir, stem, _, tmpDir string, bytesIn int64, cfg Config, reg *toolRegistry, threads int) []OutputItem {
	var outs []OutputItem
	pngDest := filepath.Join(destDir, stem+".png")
	webpDest := filepath.Join(destDir, stem+".webp")

	bestPNG, pngPipe, photoLike := optimisePNG(workSrc, tmpDir, cfg, reg, threads)
	outs = append(outs, commitOrKeep(origSrc, bestPNG, pngDest, "png", pngPipe, bytesIn, 0, cfg.InPlace))

	if cfg.Lossless {
		wOut := filepath.Join(tmpDir, "lossless.webp")
		if runToFile(reg, wOut, toolCwebp, cwebpLosslessArgs(workSrc, wOut, 9, threads)...) {
			outs = append(outs, commitNew(wOut, webpDest, "webp", "cwebp-lossless-z9", bytesIn, 0))
		}
		return outs
	}

	if photoLike {
		// Photographic PNG: emit photographic WebP + AVIF.
		sess := newPerceptualSession(cfg, reg, workSrc, tmpDir)
		outs = append(outs, encodePhotoModern(sess, destDir, stem, bytesIn, threads)...)
		return outs
	}

	// Non-photo PNG: race quantised -> lossless WebP, near-lossless WebP and pure lossless WebP.
	if reg.Has(toolCwebp) {
		zLevel := 6
		pqSpeed := "3"
		if cfg.Max {
			zLevel = 9
			pqSpeed = "1"
		}
		var wRace laneRace

		// Lane 1: pngquant --nofs -> cwebp -lossless
		if reg.Has(toolPngquant) {
			qSrc := filepath.Join(tmpDir, "pq-nofs.png")
			if _, ok := nonEmptySize(qSrc); !ok {
				_, _, _, _ = reg.Run(reg.Path(toolPngquant), "--nofs", "--quality=65-85", "--speed", pqSpeed, "--force", "--output", qSrc, "--", workSrc)
			}
			if _, ok := nonEmptySize(qSrc); ok {
				w1 := filepath.Join(tmpDir, "pq-lossless.webp")
				if runToFile(reg, w1, toolCwebp, cwebpLosslessArgs(qSrc, w1, zLevel, threads)...) {
					wRace.consider(w1, fmt.Sprintf("pngquant-nofs+cwebp-lossless-z%d", zLevel))
				}
			}
		}

		// Lane 2: cwebp -near_lossless 60
		w2 := filepath.Join(tmpDir, "near.webp")
		nlArgs := []string{"-near_lossless", "60", "-z", strconv.Itoa(zLevel), "-quiet"}
		if threads > 1 {
			nlArgs = append(nlArgs, "-mt")
		}
		nlArgs = append(nlArgs, workSrc, "-o", w2)
		if runToFile(reg, w2, toolCwebp, nlArgs...) {
			wRace.consider(w2, fmt.Sprintf("cwebp-near-lossless-z%d", zLevel))
		}

		// Lane 3: pure cwebp -lossless
		w3 := filepath.Join(tmpDir, "pure.webp")
		if runToFile(reg, w3, toolCwebp, cwebpLosslessArgs(workSrc, w3, zLevel, threads)...) {
			wRace.consider(w3, fmt.Sprintf("cwebp-lossless-z%d", zLevel))
		}

		if wRace.path != "" {
			outs = append(outs, commitNew(wRace.path, webpDest, "webp", wRace.pipe, bytesIn, 0))
		}
	}
	return outs
}

func losslessPNG(inFile, tmpDir string, reg *toolRegistry, threads int, thorough bool) (string, string) {
	var r laneRace
	if reg.Has(toolOxipng) {
		oxiOut := filepath.Join(tmpDir, "oxi.png")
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
	if p, pipe, _, ok := tryECT(reg, srcForEct, filepath.Join(tmpDir, "ect.png"), r.pipe, ectLevel); ok {
		r.consider(p, pipe)
	}
	return r.path, r.pipe
}

func handleJPEG(origSrc, workSrc, destDir, stem, ext, tmpDir string, bytesIn int64, cfg Config, reg *toolRegistry, threads int) []OutputItem {
	var outs []OutputItem
	jpgDest := filepath.Join(destDir, stem+ext)

	if cfg.Lossless {
		bestPath, pipe := losslessJPEG(workSrc, tmpDir, reg)
		outs = append(outs, commitOrKeep(origSrc, bestPath, jpgDest, "jpeg", pipe, bytesIn, 0, cfg.InPlace))
		// Lossless JPEG XL transcode Variant, only when strictly smaller.
		jxlOut := filepath.Join(tmpDir, "lossless.jxl")
		if runToFile(reg, jxlOut, toolCjxl, "--lossless_jpeg=1", workSrc, jxlOut) {
			outs = append(outs, commitNew(jxlOut, filepath.Join(destDir, stem+".jxl"), "jxl", "cjxl-lossless", bytesIn, 0))
		}
		return outs
	}

	sess := newPerceptualSession(cfg, reg, workSrc, tmpDir)

	// 1. Optimised JPEG (suitable MozJPEG cjpeg, else the lossless
	// jpegtran/ect race below, whose pipeline name reports the path taken).
	var bestJPG, jpgPipe string
	var jpgMetric float64
	if reg.Has(toolCjpeg) && reg.CjpegSuitable() {
		bestJPG, jpgPipe, jpgMetric = sess.encode(sess.mozjpegSpec())
	}
	if bestJPG == "" {
		bestJPG, jpgPipe = losslessJPEG(workSrc, tmpDir, reg)
	} else if bestSz, ok := nonEmptySize(bestJPG); ok {
		if p, pipe, sz, ok := tryECT(reg, bestJPG, filepath.Join(tmpDir, "post-ect.jpg"), jpgPipe, ectLevelFor(cfg)); ok && sz < bestSz {
			bestJPG, jpgPipe = p, pipe
		}
	}
	outs = append(outs, commitOrKeep(origSrc, bestJPG, jpgDest, "jpeg", jpgPipe, bytesIn, jpgMetric, cfg.InPlace))

	// 2. Photographic WebP + AVIF.
	outs = append(outs, encodePhotoModern(sess, destDir, stem, bytesIn, threads)...)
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

func encodePhotoModern(sess *perceptualSession, destDir, stem string, bytesIn int64, threads int) []OutputItem {
	var outs []OutputItem
	webpDest := filepath.Join(destDir, stem+".webp")
	avifDest := filepath.Join(destDir, stem+".avif")

	var webpSize int64
	var hasWebP bool
	if sess.reg.Has(toolCwebp) {
		bestW, pipe, metric := sess.encode(sess.photoWebpSpec(threads))
		if sz, ok := nonEmptySize(bestW); ok {
			webpSize, hasWebP = sz, true
			outs = append(outs, commitNew(bestW, webpDest, "webp", pipe, bytesIn, metric))
		}
	}

	if sess.reg.Has(toolAvifenc) {
		bestA, pipe, metric := sess.encode(sess.photoAvifSpec(threads))
		if item, ok := commitAVIF(bestA, avifDest, pipe, bytesIn, webpSize, hasWebP, metric); ok {
			outs = append(outs, item)
		}
	}
	return outs
}

func handleGIF(origSrc, workSrc, destDir, stem, _, tmpDir string, bytesIn int64, cfg Config, reg *toolRegistry, _ int) []OutputItem {
	var outs []OutputItem
	if reg.Has(toolGifsicle) {
		out := filepath.Join(tmpDir, "opt.gif")
		args := []string{"-O3"}
		pipe := "gifsicle-O3"
		if !cfg.Lossless {
			args = append(args, "--lossy=30")
			pipe = "gifsicle-O3-lossy30"
		}
		args = append(args, "-o", out, workSrc)
		if _, _, code, err := reg.Run(reg.Path(toolGifsicle), args...); err == nil && code == 0 {
			outs = append(outs, commitOrKeep(origSrc, out, filepath.Join(destDir, stem+".gif"), "gif", pipe, bytesIn, 0, cfg.InPlace))
		}
	}
	if !cfg.Lossless {
		out := filepath.Join(tmpDir, "anim.webp")
		if runToFile(reg, out, toolGif2webp, "-mixed", "-quiet", workSrc, "-o", out) {
			outs = append(outs, commitNew(out, filepath.Join(destDir, stem+".webp"), "webp", "gif2webp-mixed", bytesIn, 0))
		}
	}
	return outs
}

func handleSVG(origSrc, _, destDir, stem, _, tmpDir string, bytesIn int64, cfg Config, reg *toolRegistry, _ int) []OutputItem {
	if !reg.Has(toolSvgo) {
		return nil
	}
	out := filepath.Join(tmpDir, "opt.svg")
	if _, _, code, err := reg.Run(reg.Path(toolSvgo), "-q", "--input", origSrc, "--output", out); err == nil && code == 0 {
		return []OutputItem{commitOrKeep(origSrc, out, filepath.Join(destDir, stem+".svg"), "svg", "svgo", bytesIn, 0, cfg.InPlace)}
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

func commitOrKeep(origSrc, candPath, destPath, format, pipe string, bytesIn int64, metric float64, inPlace bool) OutputItem {
	candSize, ok := nonEmptySize(candPath)
	if !ok || candSize >= bytesIn {
		// Bytes actually written: the source-size copy in separate-output
		// mode, nothing in place (original left untouched).
		written := int64(0)
		if !inPlace && origSrc != destPath {
			if err := copyFile(origSrc, destPath); err != nil {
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

func commitAVIF(candPath, destPath, pipe string, bytesIn, webpSize int64, hasWebP bool, metric float64) (OutputItem, bool) {
	aSize, ok := nonEmptySize(candPath)
	if !ok {
		return OutputItem{}, false
	}
	if hasWebP && aSize >= webpSize {
		return OutputItem{
			Target:   destPath,
			Format:   "avif",
			Pipeline: pipe,
			BytesOut: 0,
			Status:   statusSkippedLargerWebP,
		}, true
	}
	return commitNew(candPath, destPath, "avif", pipe, bytesIn, metric), true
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

func atomicCommit(tmpFile, destFile string) error {
	if err := os.MkdirAll(filepath.Dir(destFile), 0o755); err != nil {
		return err
	}
	if err := os.Rename(tmpFile, destFile); err == nil {
		return nil
	}
	// Fallback if destination exists and OS rejects overwrite rename.
	_ = os.Remove(destFile)
	if err := os.Rename(tmpFile, destFile); err == nil {
		return nil
	}
	if err := copyFile(tmpFile, destFile); err != nil {
		return err
	}
	_ = os.Remove(tmpFile)
	return nil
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
