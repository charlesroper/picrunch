package main

// Real-encoder integration tests: run the compiled binary against the
// system tools on PATH (no PICRUNCH_BIN_DIR override, no fakes), so
// fake-tool green also means real-tool green on linux/arm64. Each test
// skips when a tool it needs is unavailable; the fake-tool black-box
// suite in blackbox_test.go covers the same lanes everywhere.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

var realFixtures = []string{"flat.png", "photographic.png", "photo.jpg", "multi.ico", "image.svg"}

// requireFullSuite skips the real-encoder suites under -short
// (`make check-fast` on the maintainer's phone, where the tools are
// installed and the exhaustive mode matrix costs ~17s; CI runs the
// full suite via `make check`).
func requireFullSuite(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping real-encoder suite in -short mode; full run via make check")
	}
}

func requireRealTool(t *testing.T, name string) string {
	t.Helper()
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("real tool %s not on PATH", name)
	}
	return p
}

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join("testdata", "fixtures", name)
	if _, err := os.Stat(p); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

// runReal runs the compiled picrunch in work with the ambient PATH and
// no PICRUNCH_* overrides, returning the parsed manifest sketch, exit
// code and stderr. The manifest must always be valid JSON.
func runReal(t *testing.T, work string, args ...string) (Summary, int, string) {
	t.Helper()
	pic, _ := ensureBuilt(t)
	cmd := exec.Command(pic, args...)
	cmd.Dir = work
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "PICRUNCH_") {
			env = append(env, kv)
		}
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
	if len(bytes.TrimSpace(stdout)) == 0 {
		t.Fatalf("run %v: empty stdout (stderr=%q)", args, stderr.String())
	}
	var sum Summary
	if err := json.Unmarshal(stdout, &sum); err != nil {
		t.Fatalf("run %v: manifest is not valid JSON: %v\nstdout=%s stderr=%q", args, err, stdout, stderr.String())
	}
	return sum, code, stderr.String()
}

func copyRealFixtures(t *testing.T, work string) {
	t.Helper()
	for _, name := range realFixtures {
		b, err := os.ReadFile(fixturePath(t, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	snap := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		snap[rel] = hex.EncodeToString(h.Sum(nil))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func assertNoStagingDirs(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.HasPrefix(d.Name(), ".picrunch-") {
			t.Fatalf("staging directory left behind: %s", p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// decodeAsClaimed decodes path with a decoder independent of the
// encoder that produced it: Go's stdlib for PNG/JPEG/GIF, the sibling
// decoder from the same tool family for WebP/AVIF/JXL, an XML token
// scan for SVG, and native frame parsing for ICO.
func decodeAsClaimed(t *testing.T, path, format string) {
	t.Helper()
	switch format {
	case "png", "jpeg", "jpg", "gif":
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		defer f.Close()
		var img image.Image
		switch format {
		case "png":
			img, err = png.Decode(f)
		case "gif":
			img, err = gif.Decode(f)
		default:
			img, err = jpeg.Decode(f)
		}
		if err != nil {
			t.Fatalf("%s does not decode as %s: %v", path, format, err)
		}
		if img.Bounds().Dx() <= 0 || img.Bounds().Dy() <= 0 {
			t.Fatalf("%s decoded with empty bounds %v", path, img.Bounds())
		}
	case "svg":
		if magick, err := exec.LookPath("magick"); err == nil {
			if combined, err := exec.Command(magick, "identify", path).CombinedOutput(); err != nil {
				t.Fatalf("magick cannot decode SVG %s: %v\n%s", path, err, combined)
			}
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		defer f.Close()
		dec := xml.NewDecoder(f)
		for {
			if _, err := dec.Token(); err != nil {
				if err == io.EOF {
					return
				}
				t.Fatalf("%s is not well-formed SVG/XML: %v", path, err)
			}
		}
	case "webp", "avif", "jxl":
		decTool := map[string]struct {
			tool string
			args func(in, out string) []string
		}{
			"webp": {"dwebp", func(in, out string) []string { return []string{"-quiet", in, "-o", out} }},
			"avif": {"avifdec", func(in, out string) []string { return []string{in, out} }},
			"jxl":  {"djxl", func(in, out string) []string { return []string{in, out} }},
		}[format]
		p := requireRealTool(t, decTool.tool)
		out := filepath.Join(t.TempDir(), "decoded.png")
		if combined, err := exec.Command(p, decTool.args(path, out)...).CombinedOutput(); err != nil {
			t.Fatalf("%s cannot decode %s (%s): %v\n%s", decTool.tool, path, format, err, combined)
		}
		f, err := os.Open(out)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := png.Decode(f); err != nil {
			t.Fatalf("%s decoded by %s is not a valid PNG: %v", path, decTool.tool, err)
		}
	case "ico":
		if magick, err := exec.LookPath("magick"); err == nil {
			if combined, err := exec.Command(magick, "identify", path).CombinedOutput(); err != nil {
				t.Fatalf("magick cannot decode ICO %s: %v\n%s", path, err, combined)
			}
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		frames, err := parseICO(raw)
		if err != nil {
			t.Fatalf("%s does not parse as ICO: %v", path, err)
		}
		for i, fr := range frames {
			if !isPNGPayload(fr.Payload) {
				continue // BMP payload: frame geometry is checked by the ICO assertions.
			}
			if _, err := png.Decode(strings.NewReader(string(fr.Payload))); err != nil {
				t.Fatalf("%s frame %d PNG payload does not decode: %v", path, i, err)
			}
		}
	default:
		t.Fatalf("no independent decoder for claimed format %q (%s)", format, path)
	}
}

// assertICOReal checks the ICO fixture contract against a produced
// file: every frame size preserved, a frame payload replaced only
// when strictly smaller, and the repack committed only when strictly
// smaller overall (or reported skipped).
func assertICOReal(t *testing.T, srcFrames []icoFrame, srcSize int64, out OutputItem) {
	t.Helper()
	raw, err := os.ReadFile(out.Target)
	if err != nil {
		t.Fatalf("read ICO output %s: %v", out.Target, err)
	}
	if out.Status == "optimised" && int64(len(raw)) >= srcSize {
		t.Fatalf("optimised ICO %d bytes not strictly smaller than source %d", len(raw), srcSize)
	}
	if out.Status == "skipped" && int64(len(raw)) != srcSize {
		t.Fatalf("skipped ICO %d bytes, want untouched source %d", len(raw), srcSize)
	}
	frames, err := parseICO(raw)
	if err != nil {
		t.Fatalf("parse ICO output: %v", err)
	}
	if len(frames) != len(srcFrames) {
		t.Fatalf("ICO frames=%d, want %d (source frame count)", len(frames), len(srcFrames))
	}
	for i := range frames {
		if frames[i].Width != srcFrames[i].Width || frames[i].Height != srcFrames[i].Height {
			t.Fatalf("frame %d size=%dx%d, want %dx%d from source", i, frames[i].Width, frames[i].Height, srcFrames[i].Width, srcFrames[i].Height)
		}
		replaced := string(frames[i].Payload) != string(srcFrames[i].Payload)
		// Covers BMP→PNG replacement too: a replaced payload differs
		// from the source, so it must be strictly smaller.
		if replaced && len(frames[i].Payload) >= len(srcFrames[i].Payload) {
			t.Fatalf("frame %d replaced with %d bytes, not strictly smaller than source payload %d", i, len(frames[i].Payload), len(srcFrames[i].Payload))
		}
	}
}

// TestRealEncodersAllFixturesAllModes: every committed fixture runs
// under default, -max, -perceptual, -lossless, -in-place and -dry-run
// with the real encoders, emitting a valid JSON manifest each time,
// leaving no staging directories, and every produced file decodes as
// its claimed format under an independent decoder. -dry-run leaves the
// whole tree byte-identical.
func TestRealEncodersAllFixturesAllModes(t *testing.T) {
	requireFullSuite(t)
	for _, tool := range []string{"pngquant", "oxipng", "ect", "cwebp", "dwebp", "avifenc", "avifdec", "jpegtran", "cjxl", "djxl"} {
		requireRealTool(t, tool)
	}
	_, svgoErr := exec.LookPath("svgo")
	hasSvgo := svgoErr == nil

	srcICOBytes, err := os.ReadFile(fixturePath(t, "multi.ico"))
	if err != nil {
		t.Fatal(err)
	}
	srcICOFrames, err := parseICO(srcICOBytes)
	if err != nil {
		t.Fatal(err)
	}

	modes := []struct {
		name string
		args []string
		mode string
	}{
		{"default", nil, "fast"},
		{"max", []string{"-max"}, "max"},
		{"perceptual", []string{"-perceptual"}, "perceptual"},
		{"lossless", []string{"-lossless"}, "lossless"},
		{"in-place", []string{"-in-place"}, "fast"},
		{"dry-run", []string{"-dry-run"}, "fast"},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			work := filepath.Join(t.TempDir(), "work")
			if err := os.MkdirAll(work, 0o755); err != nil {
				t.Fatal(err)
			}
			copyRealFixtures(t, work)
			before := snapshotTree(t, work)

			sum, code, stderr := runReal(t, work, append(append([]string{}, m.args...), ".")...)
			if code != 0 {
				t.Fatalf("exit=%d, want 0 (stderr=%q manifest=%+v)", code, stderr, sum)
			}
			if !sum.OK || sum.Mode != m.mode || sum.Files != len(realFixtures) {
				t.Fatalf("summary ok=%v mode=%q files=%d, want ok=true mode=%q files=%d: %+v", sum.OK, sum.Mode, sum.Files, m.mode, len(realFixtures), sum)
			}
			assertTotalIsSum(t, sum)
			assertNoStagingDirs(t, work)

			if m.name == "dry-run" {
				after := snapshotTree(t, work)
				if len(after) != len(before) {
					t.Fatalf("dry-run changed the tree: before=%v after=%v", before, after)
				}
				for rel, hash := range before {
					if after[rel] != hash {
						t.Fatalf("dry-run changed %s", rel)
					}
				}
				if _, err := os.Stat(filepath.Join(work, "optimised")); !os.IsNotExist(err) {
					t.Fatalf("dry-run created the output tree (err=%v)", err)
				}
				for _, item := range sum.Items {
					if item.Error != "" || len(item.Outputs) != 1 || item.Outputs[0].Status != "dry-run" {
						t.Fatalf("dry-run item=%+v, want one dry-run output and no error", item)
					}
				}
				return
			}

			byBase := map[string]FileResult{}
			for _, item := range sum.Items {
				if item.Error != "" {
					t.Fatalf("item %s error=%q, want success with real encoders", item.Source, item.Error)
				}
				byBase[filepath.Base(item.Source)] = item
				for _, out := range item.Outputs {
					if out.Status == "optimised" {
						assertFileSize(t, out.Target, out.BytesOut)
					}
					if _, err := os.Stat(out.Target); err == nil {
						decodeAsClaimed(t, out.Target, out.Format)
					} else if out.Status == "optimised" {
						t.Fatalf("optimised output %s missing: %v", out.Target, err)
					}
				}
			}
			if m.name != "in-place" {
				for _, name := range realFixtures {
					want := before[name]
					st, err := os.Stat(filepath.Join(work, name))
					if err != nil {
						t.Fatal(err)
					}
					if st.Size() == 0 || want == "" {
						t.Fatalf("source %s missing from snapshot", name)
					}
					b, err := os.ReadFile(filepath.Join(work, name))
					if err != nil {
						t.Fatal(err)
					}
					h := sha256.Sum256(b)
					if hex.EncodeToString(h[:]) != want {
						t.Fatalf("source %s mutated in separate-output mode", name)
					}
				}
			}

			// The Photographic PNG takes the photographic pipeline (AVIF item
			// present) in every non-lossless mode; lossless has none.
			photoFormats := map[string]bool{}
			for _, out := range byBase["photographic.png"].Outputs {
				photoFormats[out.Format] = true
			}
			if m.name == "lossless" {
				if photoFormats["avif"] {
					t.Fatalf("lossless photographic PNG produced an AVIF item: %+v", byBase["photographic.png"].Outputs)
				}
			} else if !photoFormats["avif"] {
				t.Fatalf("photographic PNG did not take the exit-99 photographic pipeline (no AVIF item): %+v", byBase["photographic.png"].Outputs)
			}

			if m.name == "lossless" {
				for _, name := range []string{"photo.jpg", "flat.png", "photographic.png"} {
					foundJXL := false
					for _, out := range byBase[name].Outputs {
						if out.Format == "jxl" {
							foundJXL = true
						}
					}
					if !foundJXL {
						t.Fatalf("lossless %s produced no JPEG XL item: %+v", name, byBase[name].Outputs)
					}
				}
			} else {
				for _, item := range sum.Items {
					for _, out := range item.Outputs {
						if out.Format == "jxl" {
							t.Fatalf("%s mode produced JPEG XL item for %s: %+v", m.name, item.Source, out)
						}
					}
				}
			}

			icoOuts := byBase["multi.ico"].Outputs
			if len(icoOuts) != 1 {
				t.Fatalf("ICO outputs=%+v, want exactly one", icoOuts)
			}
			assertICOReal(t, srcICOFrames, int64(len(srcICOBytes)), icoOuts[0])

			if hasSvgo {
				svgItem := byBase["image.svg"]
				if len(svgItem.Outputs) != 1 || svgItem.Outputs[0].Format != "svg" {
					t.Fatalf("SVG outputs=%+v, want one svgo output with real svgo present", svgItem.Outputs)
				}
			}
		})
	}
}

// TestRealLosslessPNGJPEGXLPixelMatch: with real cjxl/djxl on PATH, the
// lossless .jxl Variant for a PNG input decodes to the exact source pixels.
func TestRealLosslessPNGJPEGXLPixelMatch(t *testing.T) {
	requireFullSuite(t)
	requireRealTool(t, "cjxl")
	djxl := requireRealTool(t, "djxl")

	work := filepath.Join(t.TempDir(), "work")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	fixture, err := os.ReadFile(fixturePath(t, "flat.png"))
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(work, "flat.png")
	if err := os.WriteFile(src, fixture, 0o644); err != nil {
		t.Fatal(err)
	}

	sum, code, stderr := runReal(t, work, "-lossless", src)
	if code != 0 || !sum.OK {
		t.Fatalf("exit=%d ok=%v stderr=%q manifest=%+v", code, sum.OK, stderr, sum)
	}
	jxlOut := findOutput(t, sum, "jxl")
	if jxlOut.Status != "optimised" {
		t.Fatalf("jxl output = %+v, want optimised with real cjxl", jxlOut)
	}
	decPNG := filepath.Join(work, "decoded.png")
	if out, err := exec.Command(djxl, jxlOut.Target, decPNG).CombinedOutput(); err != nil {
		t.Fatalf("djxl decode: %v\n%s", err, out)
	}
	srcImg, err := png.Decode(bytes.NewReader(fixture))
	if err != nil {
		t.Fatalf("decode source PNG: %v", err)
	}
	f, err := os.Open(decPNG)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decImg, err := png.Decode(f)
	if err != nil {
		t.Fatalf("decode djxl PNG: %v", err)
	}
	if srcImg.Bounds() != decImg.Bounds() {
		t.Fatalf("bounds differ: png %v vs jxl-decoded %v", srcImg.Bounds(), decImg.Bounds())
	}
	b := srcImg.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r1, g1, b1, a1 := srcImg.At(x, y).RGBA()
			r2, g2, b2, a2 := decImg.At(x, y).RGBA()
			if r1 != r2 || g1 != g2 || b1 != b2 || a1 != a2 {
				t.Fatalf("pixel (%d,%d) differs: png (%#x,%#x,%#x,%#x) vs jxl (%#x,%#x,%#x,%#x)", x, y, r1, g1, b1, a1, r2, g2, b2, a2)
			}
		}
	}
}

// TestRealSVGPreservesRoleAttr verifies that picrunch's default SVGO config
// keeps role="img" while still shrinking an unoptimised SVG.
func TestRealSVGPreservesRoleAttr(t *testing.T) {
	requireFullSuite(t)
	if _, err := exec.LookPath("svgo"); err != nil {
		t.Skip("real svgo not on PATH")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "icon.svg")
	in := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100" role="img" aria-label="icon"><!-- strip me --><title>Icon</title><rect x="0" y="0" width="100" height="100" fill="#ff0000"/></svg>`
	if err := os.WriteFile(src, []byte(in), 0o644); err != nil {
		t.Fatal(err)
	}
	sum, code, stderr := runReal(t, dir, "-out", filepath.Join(dir, "out"), src)
	if code != 0 {
		t.Fatalf("picrunch exit=%d stderr=%q", code, stderr)
	}
	svgOut := findOutput(t, sum, "svg")
	if svgOut.Status != "optimised" {
		t.Fatalf("status=%q, want optimised", svgOut.Status)
	}
	got, err := os.ReadFile(svgOut.Target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), `role="img"`) {
		t.Fatalf("output SVG stripped role=\"img\": %s", got)
	}
}

// TestRealPhotographicPNGQuantiserExit99: with real pngquant at the
// lane's own arguments, the Photographic PNG fixture is refused with
// exit 99 (the photographic pipeline), while the flat PNG quantises.
func TestRealPhotographicPNGQuantiserExit99(t *testing.T) {
	requireFullSuite(t)
	pq := requireRealTool(t, "pngquant")
	for _, tc := range []struct {
		fixture string
		want    int
	}{
		{"photographic.png", 99},
		{"flat.png", 0},
	} {
		out := filepath.Join(t.TempDir(), "pq.png")
		cmd := exec.Command(pq, "--quality=65-85", "--speed", "3", "--force", "--output", out, "--", fixturePath(t, tc.fixture))
		err := cmd.Run()
		code := 0
		if err != nil {
			ee, ok := err.(*exec.ExitError)
			if !ok {
				t.Fatalf("pngquant %s: %v", tc.fixture, err)
			}
			code = ee.ExitCode()
		}
		if code != tc.want {
			t.Fatalf("pngquant on %s exit=%d, want %d", tc.fixture, code, tc.want)
		}
	}
}

// TestRealEncodersGIFVideo: with real ffmpeg on PATH, an odd-dimension opaque
// animated GIF encodes cleanly under -gif-video=both in default and -max modes,
// producing valid MP4/WebM container headers and leaving no staging dirs.
func TestRealEncodersGIFVideo(t *testing.T) {
	requireFullSuite(t)
	requireRealTool(t, "ffmpeg")

	const w, h, frames = 65, 49, 4
	pal := color.Palette{
		color.RGBA{R: 220, G: 40, B: 40, A: 255},
		color.RGBA{R: 40, G: 120, B: 220, A: 255},
		color.RGBA{R: 40, G: 200, B: 90, A: 255},
		color.RGBA{R: 240, G: 220, B: 60, A: 255},
	}
	g := &gif.GIF{Config: image.Config{Width: w, Height: h}}
	for f := 0; f < frames; f++ {
		img := image.NewPaletted(image.Rect(0, 0, w, h), pal)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				img.SetColorIndex(x, y, uint8(((x/4)+(y/4)+f)%len(pal)))
			}
		}
		g.Image = append(g.Image, img)
		g.Delay = append(g.Delay, 12)
		g.Disposal = append(g.Disposal, gif.DisposalNone)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatalf("encode gif: %v", err)
	}

	for _, tc := range []struct {
		name string
		args []string
		mode string
	}{
		{"default", []string{"-gif-video=both", "anim.gif"}, "fast"},
		{"max", []string{"-max", "-gif-video=both", "anim.gif"}, "max"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := filepath.Join(t.TempDir(), "work")
			if err := os.MkdirAll(work, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, "anim.gif"), buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
			sum, code, stderr := runReal(t, work, tc.args...)
			if code != 0 || !sum.OK || sum.Mode != tc.mode {
				t.Fatalf("exit=%d ok=%v mode=%q stderr=%q manifest=%+v", code, sum.OK, sum.Mode, stderr, sum)
			}
			assertNoStagingDirs(t, work)
			assertTotalIsSum(t, sum)
			for _, out := range sum.Items[0].Outputs {
				if out.Status != "optimised" {
					continue
				}
				assertFileSize(t, out.Target, out.BytesOut)
				data, err := os.ReadFile(out.Target)
				if err != nil {
					t.Fatal(err)
				}
				switch out.Format {
				case "mp4":
					if len(data) < 8 || string(data[4:8]) != "ftyp" {
						t.Fatalf("mp4 %s missing ftyp box", out.Target)
					}
				case "webm":
					if len(data) < 4 || !bytes.Equal(data[:4], []byte{0x1a, 0x45, 0xdf, 0xa3}) {
						t.Fatalf("webm %s missing EBML header", out.Target)
					}
				}
			}
		})
	}
}

func TestRealEncodersMaxBytes(t *testing.T) {
	requireFullSuite(t)
	requireRealTool(t, "cwebp")

	t.Run("photographic search fits photo.jpg and flags over-budget photographic.png WebP", func(t *testing.T) {
		work := filepath.Join(t.TempDir(), "work")
		if err := os.MkdirAll(work, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"photographic.png", "photo.jpg"} {
			b, err := os.ReadFile(fixturePath(t, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(work, name), b, 0o644); err != nil {
				t.Fatal(err)
			}
		}

		// 1KB fits photo.jpg (WebP/JPEG) and photographic.png AVIF within budget
		// while forcing photographic.png WebP (min ~1.5KB) to commit best-effort.
		sum, code, stderr := runReal(t, work, "-max-bytes", "1KB", work)
		if code != 0 || !sum.OK || sum.Mode != "budget" || sum.MaxBytes != 1000 {
			t.Fatalf("exit=%d ok=%v mode=%q max_bytes=%d stderr=%q manifest=%+v", code, sum.OK, sum.Mode, sum.MaxBytes, stderr, sum)
		}
		assertNoStagingDirs(t, work)
		assertTotalIsSum(t, sum)

		fitCount := 0
		for _, item := range sum.Items {
			base := filepath.Base(item.Source)
			for _, out := range item.Outputs {
				if out.Status != statusOptimised {
					continue
				}
				assertFileSize(t, out.Target, out.BytesOut)
				if base == "photographic.png" && out.Format == "png" {
					if out.BudgetExceeded {
						t.Fatalf("photographic.png .png output should stay lossless without budget_exceeded: %+v", out)
					}
					continue
				}
				if !out.BudgetExceeded {
					if out.BytesOut > sum.MaxBytes {
						t.Fatalf("output %s reported within budget but bytes_out=%d > max_bytes=%d", out.Target, out.BytesOut, sum.MaxBytes)
					}
					fitCount++
				}
			}
		}
		if fitCount == 0 {
			t.Fatalf("expected at least one photographic output fitting <= 1KB; manifest=%+v", sum)
		}
	})

	t.Run("graphic PNG exercises escalation and real pngquant palette search", func(t *testing.T) {
		requireRealTool(t, "pngquant")
		work := filepath.Join(t.TempDir(), "work")
		if err := os.MkdirAll(work, 0o755); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(fixturePath(t, "flat.png"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, "flat.png"), b, 0o644); err != nil {
			t.Fatal(err)
		}

		// 50 bytes is below flat.png's normal quantised .png (~83B), forcing
		// lossless escalation and pngquant ncolors search on the real binary.
		sum, code, stderr := runReal(t, work, "-max-bytes", "50", work)
		if code != 0 || !sum.OK || sum.Mode != "budget" || sum.MaxBytes != 50 {
			t.Fatalf("exit=%d ok=%v mode=%q max_bytes=%d stderr=%q manifest=%+v", code, sum.OK, sum.Mode, sum.MaxBytes, stderr, sum)
		}
		assertNoStagingDirs(t, work)
		assertTotalIsSum(t, sum)
		pngOut := findOutput(t, sum, "png")
		if pngOut.Status != statusOptimised {
			t.Fatalf("flat.png output = %+v, want optimised", pngOut)
		}
		assertFileSize(t, pngOut.Target, pngOut.BytesOut)
		if !pngOut.BudgetExceeded && pngOut.BytesOut > 50 {
			t.Fatalf("flat.png reported within budget but bytes_out=%d > 50", pngOut.BytesOut)
		}
		if !strings.Contains(pngOut.Pipeline, "pngquant-c") && !pngOut.BudgetExceeded {
			t.Fatalf("expected flat.png to run pngquant palette search or exceed budget; got %+v", pngOut)
		}
	})
}
