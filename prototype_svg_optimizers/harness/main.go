// Throwaway prototype harness comparing svgo 4.1.0, oxvg v0.0.11, and
// svgm-core (wasm32-wasip1 under wazy) across correctness, byte savings,
// interleaved latency, deep-nesting safety, and oxvg config determinism.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"image"
	_ "image/png"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/samyfodil/wazy"
	"github.com/samyfodil/wazy/imports/wasi_snapshot_preview1"
	"github.com/samyfodil/wazy/sys"
)

const svgNamespace = "http://www.w3.org/2000/svg"

type candidateSpec struct {
	Name   string
	Kind   string // "svgo", "oxvg", "svgm"
	Args   []string
	Preset string
}

var candidates = []candidateSpec{
	{Name: "svgo", Kind: "svgo"},
	{Name: "oxvg", Kind: "oxvg"},
	{Name: "svgm-default", Kind: "svgm", Args: []string{"--no-config", "--quiet", "--preset", "default"}},
	{Name: "svgm-no-merge", Kind: "svgm", Args: []string{"--no-config", "--quiet", "--preset", "default", "--disable", "mergePaths"}},
	{Name: "svgm-safe", Kind: "svgm", Args: []string{"--no-config", "--quiet", "--preset", "safe"}},
}

type pixelDiff struct {
	OK          bool    `json:"ok"`
	Error       string  `json:"error,omitempty"`
	Renderer    string  `json:"renderer"`
	SrcW        int     `json:"src_w"`
	SrcH        int     `json:"src_h"`
	OutW        int     `json:"out_w"`
	OutH        int     `json:"out_h"`
	DimMismatch bool    `json:"dim_mismatch"`
	TotalPx     int     `json:"total_px"`
	DiffPx      int     `json:"diff_px"`
	VisDiffPx   int     `json:"vis_diff_px"`
	VisDiffPct  float64 `json:"vis_diff_pct"`
	MaxDelta    int     `json:"max_delta"`
}

type preservationCheck struct {
	Title          string `json:"title,omitempty"` // "", "pass", "fail"
	CustomDesc     string `json:"custom_desc,omitempty"`
	AriaRole       string `json:"aria_role,omitempty"`
	SMILAnim       string `json:"smil_anim,omitempty"`
	CSSKeyframes   string `json:"css_keyframes,omitempty"`
	ForeignObject  string `json:"foreign_object,omitempty"`
	SymbolIDs      string `json:"symbol_ids,omitempty"`
	MissingDetails string `json:"missing_details,omitempty"`
	AllPass        bool   `json:"all_pass"`
}

type fileResult struct {
	File          string            `json:"file"`
	Candidate     string            `json:"candidate"`
	BytesIn       int               `json:"bytes_in"`
	BytesOut      int               `json:"bytes_out"`
	CappedBytes   int               `json:"capped_bytes"`
	Grew          bool              `json:"grew"`
	RunOK         bool              `json:"run_ok"`
	ExitCode      int               `json:"exit_code"`
	RunError      string            `json:"run_error,omitempty"`
	Stderr        string            `json:"stderr,omitempty"`
	XMLValid      bool              `json:"xml_valid"`
	XMLError      string            `json:"xml_error,omitempty"`
	ResvgDiff     pixelDiff         `json:"resvg_diff"`
	RsvgDiff      *pixelDiff        `json:"rsvg_diff,omitempty"`
	Preservation  preservationCheck `json:"preservation"`
	IdempOK       bool              `json:"idemp_ok"`
	IdempEqual    bool              `json:"idemp_equal"`
	IdempDelta    int               `json:"idemp_delta"`
	IdempXMLValid bool              `json:"idemp_xml_valid"`
	IdempError    string            `json:"idemp_error,omitempty"`
}

type candidateSummary struct {
	Candidate      string  `json:"candidate"`
	Files          int     `json:"files"`
	RunFailures    int     `json:"run_failures"`
	XMLFailures    int     `json:"xml_failures"`
	ResvgVisDiffs  int     `json:"resvg_vis_diffs"`
	ResvgDimMis    int     `json:"resvg_dim_mismatches"`
	ResvgErrors    int     `json:"resvg_errors"`
	RsvgConfirmed  int     `json:"rsvg_confirmed_diffs"`
	PreservFails   int     `json:"preservation_failures"`
	IdempNonEqual  int     `json:"idemp_non_equal"`
	IdempRegressed int     `json:"idemp_regressed"`
	FilesGrown     int     `json:"files_grown"`
	TotalBytesIn   int     `json:"total_bytes_in"`
	TotalBytesOut  int     `json:"total_bytes_out"`
	TotalCapped    int     `json:"total_capped_bytes"`
	SavingsPct     float64 `json:"savings_pct"`
	CappedSavPct   float64 `json:"capped_savings_pct"`
	DeltaVsSvgoPct float64 `json:"delta_vs_svgo_pct"`
	WinsVsSvgo     int     `json:"wins_vs_svgo"`
	LossesVsSvgo   int     `json:"losses_vs_svgo"`
	TiesVsSvgo     int     `json:"ties_vs_svgo"`
}

type nestingResult struct {
	Kind      string  `json:"kind"`
	Depth     int     `json:"depth"`
	Candidate string  `json:"candidate"`
	OK        bool    `json:"ok"`
	ExitCode  int     `json:"exit_code"`
	BytesIn   int     `json:"bytes_in"`
	BytesOut  int     `json:"bytes_out"`
	MS        float64 `json:"ms"`
	Error     string  `json:"error,omitempty"`
}

type timingStats struct {
	Label    string    `json:"label"`
	Samples  []float64 `json:"samples_ms"`
	MedianMS float64   `json:"median_ms"`
	MinMS    float64   `json:"min_ms"`
	MaxMS    float64   `json:"max_ms"`
	MeanMS   float64   `json:"mean_ms"`
}

type configDeterminismResult struct {
	Scenario    string `json:"scenario"`
	Args        string `json:"args"`
	ExitCode    int    `json:"exit_code"`
	BytesIn     int    `json:"bytes_in"`
	BytesOut    int    `json:"bytes_out"`
	Optimized   bool   `json:"optimized"`
	Stderr      string `json:"stderr,omitempty"`
	Error       string `json:"error,omitempty"`
	Observation string `json:"observation"`
}

type artifactInfo struct {
	Path   string `json:"path"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256,omitempty"`
}

type hostInfo struct {
	Timestamp   string            `json:"timestamp"`
	GOOS        string            `json:"goos"`
	GOARCH      string            `json:"goarch"`
	NumCPU      int               `json:"num_cpu"`
	GoVersion   string            `json:"go_version"`
	Uptime      string            `json:"uptime"`
	OSRelease   string            `json:"os_release"`
	Memory      string            `json:"memory"`
	ToolVers    map[string]string `json:"tool_versions"`
	Artifacts   []artifactInfo    `json:"artifacts"`
	CorpusCount int               `json:"corpus_count"`
	CorpusBytes int               `json:"corpus_bytes"`
}

type report struct {
	Host              hostInfo                  `json:"host"`
	Summaries         []candidateSummary        `json:"summaries"`
	Results           []fileResult              `json:"results"`
	SkippedCorpus     []string                  `json:"skipped_corpus,omitempty"`
	Nesting           []nestingResult           `json:"nesting"`
	ColdTimings       []timingStats             `json:"cold_timings"`
	PerFileSubset     []string                  `json:"per_file_subset"`
	PerFileTimings    []timingStats             `json:"per_file_timings"`
	CorpusRoundTiming []timingStats             `json:"corpus_round_timings"`
	BatchTimings      []timingStats             `json:"batch_timings"`
	OxvgDeterminism   []configDeterminismResult `json:"oxvg_determinism"`
	RawArtifactsDir   string                    `json:"raw_artifacts_dir,omitempty"`
}

// wasmRunner executes svgm.wasm through wazy using the same mount policy as wasm.go.
type wasmRunner struct {
	runtime  wazy.Runtime
	compiled wazy.CompiledModule
	toolName string
}

func newWasmRunner(wasmPath, cacheDir string) (*wasmRunner, error) {
	ctx := context.Background()
	cfg := wazy.NewRuntimeConfig()
	if cacheDir != "" {
		cache, err := wazy.NewCompilationCacheWithDir(cacheDir)
		if err != nil {
			return nil, err
		}
		cfg = cfg.WithCompilationCache(cache)
	}
	r := wazy.NewRuntimeWithConfig(ctx, cfg)
	wasi_snapshot_preview1.MustInstantiate(ctx, r)
	bin, err := os.ReadFile(wasmPath)
	if err != nil {
		return nil, err
	}
	compiled, err := r.CompileModule(ctx, bin)
	if err != nil {
		return nil, err
	}
	return &wasmRunner{runtime: r, compiled: compiled, toolName: "svgm"}, nil
}

func (wr *wasmRunner) Run(ctx context.Context, args []string, inPath, outPath string) (string, string, int, error) {
	inDir := filepath.Dir(inPath)
	outDir := filepath.Dir(outPath)
	fsConfig := wazy.NewFSConfig().
		WithReadOnlyDirMount(inDir, "/src").
		WithDirMount(outDir, "/tmp")
	guestIn := path.Join("/src", filepath.Base(inPath))
	guestOut := path.Join("/tmp", filepath.Base(outPath))
	argv := make([]string, 0, len(args)+4)
	argv = append(argv, wr.toolName)
	argv = append(argv, args...)
	argv = append(argv, "-o", guestOut, guestIn)

	var stdout, stderr bytes.Buffer
	mcfg := wazy.NewModuleConfig().
		WithName("").
		WithArgs(argv...).
		WithStdin(bytes.NewReader(nil)).
		WithStdout(&stdout).
		WithStderr(&stderr).
		WithFSConfig(fsConfig)
	mod, err := wr.runtime.InstantiateModule(ctx, wr.compiled, mcfg)
	if mod != nil {
		defer func() { _ = mod.Close(ctx) }()
	}
	if err != nil {
		var exitErr *sys.ExitError
		if errors.As(err, &exitErr) {
			code := int(exitErr.ExitCode())
			if code == 0 {
				return stdout.String(), stderr.String(), 0, nil
			}
			return stdout.String(), stderr.String(), code, err
		}
		return stdout.String(), stderr.String(), -1, err
	}
	return stdout.String(), stderr.String(), 0, nil
}

// validateSVGStrict mirrors pipeline.go's validateSVG and additionally rejects
// undeclared XML namespace prefixes (other than xml/xmlns).
func validateSVGStrict(filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open: %w", err)
	}
	defer f.Close()

	dec := xml.NewDecoder(f)
	depth := 0
	rootSeen := false
	// Stack of declared prefixes per element level.
	var nsStack []map[string]bool
	hasPrefix := func(pfx string) bool {
		if pfx == "" || pfx == "xml" || pfx == "xmlns" {
			return true
		}
		for i := len(nsStack) - 1; i >= 0; i-- {
			if nsStack[i][pfx] {
				return true
			}
		}
		return false
	}

	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("xml: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			scope := map[string]bool{}
			for _, a := range t.Attr {
				if a.Name.Space == "xmlns" {
					scope[a.Name.Local] = true
				}
			}
			nsStack = append(nsStack, scope)
			if t.Name.Space != "" && !hasPrefix(t.Name.Space) {
				return fmt.Errorf("undeclared namespace prefix %q on <%s:%s>", t.Name.Space, t.Name.Space, t.Name.Local)
			}
			for _, a := range t.Attr {
				if a.Name.Space != "" && !hasPrefix(a.Name.Space) {
					return fmt.Errorf("undeclared namespace prefix %q on attr %s:%s", a.Name.Space, a.Name.Space, a.Name.Local)
				}
			}
			if depth == 0 {
				if rootSeen {
					return errors.New("multiple root elements")
				}
				if t.Name.Local != "svg" {
					return fmt.Errorf("unexpected root element <%s>", t.Name.Local)
				}
				// Verify default xmlns if present
				for _, a := range t.Attr {
					if a.Name.Space == "" && a.Name.Local == "xmlns" && a.Value != svgNamespace {
						return fmt.Errorf("unexpected root xmlns %q", a.Value)
					}
				}
				rootSeen = true
			}
			depth++
		case xml.EndElement:
			depth--
			if len(nsStack) > 0 {
				nsStack = nsStack[:len(nsStack)-1]
			}
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) > 0 {
				return errors.New("unexpected text outside root element")
			}
		}
	}
	if !rootSeen {
		return errors.New("missing <svg> root element")
	}
	// Second pass with cooked tokens to enforce entity/namespace/tag semantics like pipeline.go.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	dec2 := xml.NewDecoder(f)
	for {
		_, err := dec2.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("xml-strict: %w", err)
		}
	}
	return nil
}

type features struct {
	Titles        []string
	CustomDescs   []string
	AriaCount     int
	RoleCount     int
	SMILCount     int
	HasKeyframes  bool
	ForeignObjCnt int
	SymbolIDs     map[string]bool
}

var keyframesRe = regexp.MustCompile(`(?i)@keyframes\b`)

func extractFeatures(filePath string) (features, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return features{}, err
	}
	ft := features{SymbolIDs: map[string]bool{}}
	dec := xml.NewDecoder(bytes.NewReader(data))
	var stack []string
	var curTitle, curDesc strings.Builder
	inTitle, inDesc, inStyle := 0, 0, 0

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ft, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			stack = append(stack, name)
			switch name {
			case "title":
				inTitle++
				if inTitle == 1 {
					curTitle.Reset()
				}
			case "desc":
				inDesc++
				if inDesc == 1 {
					curDesc.Reset()
				}
			case "style":
				inStyle++
			case "animate", "animatetransform", "animatemotion", "set":
				ft.SMILCount++
			case "foreignobject":
				ft.ForeignObjCnt++
			case "symbol":
				for _, a := range t.Attr {
					if a.Name.Local == "id" && a.Value != "" {
						ft.SymbolIDs[a.Value] = true
					}
				}
			}
			for _, a := range t.Attr {
				al := strings.ToLower(a.Name.Local)
				if strings.HasPrefix(al, "aria-") {
					ft.AriaCount++
				} else if al == "role" && a.Value != "" {
					ft.RoleCount++
				}
			}
		case xml.CharData:
			if inTitle > 0 {
				curTitle.Write(t)
			}
			if inDesc > 0 {
				curDesc.Write(t)
			}
			if inStyle > 0 && keyframesRe.Match(t) {
				ft.HasKeyframes = true
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if name == "title" && inTitle > 0 {
				inTitle--
				if inTitle == 0 {
					s := strings.TrimSpace(curTitle.String())
					if s != "" {
						ft.Titles = append(ft.Titles, s)
					}
				}
			} else if name == "desc" && inDesc > 0 {
				inDesc--
				if inDesc == 0 {
					s := strings.TrimSpace(curDesc.String())
					low := strings.ToLower(s)
					if s != "" && !strings.HasPrefix(low, "created with") && !strings.HasPrefix(low, "created using") {
						ft.CustomDescs = append(ft.CustomDescs, s)
					}
				}
			} else if name == "style" && inStyle > 0 {
				inStyle--
			}
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		}
	}
	return ft, nil
}

func checkPreservation(src, out features) preservationCheck {
	pc := preservationCheck{AllPass: true}
	var missing []string

	if len(src.Titles) > 0 {
		if len(out.Titles) >= len(src.Titles) {
			pc.Title = "pass"
		} else {
			pc.Title = "fail"
			pc.AllPass = false
			missing = append(missing, fmt.Sprintf("title(%d->%d)", len(src.Titles), len(out.Titles)))
		}
	}
	if len(src.CustomDescs) > 0 {
		if len(out.CustomDescs) >= len(src.CustomDescs) {
			pc.CustomDesc = "pass"
		} else {
			pc.CustomDesc = "fail"
			pc.AllPass = false
			missing = append(missing, fmt.Sprintf("desc(%d->%d)", len(src.CustomDescs), len(out.CustomDescs)))
		}
	}
	if src.AriaCount > 0 || src.RoleCount > 0 {
		if out.AriaCount >= src.AriaCount && out.RoleCount >= src.RoleCount {
			pc.AriaRole = "pass"
		} else {
			pc.AriaRole = "fail"
			pc.AllPass = false
			missing = append(missing, fmt.Sprintf("aria(%d->%d),role(%d->%d)", src.AriaCount, out.AriaCount, src.RoleCount, out.RoleCount))
		}
	}
	if src.SMILCount > 0 {
		if out.SMILCount >= src.SMILCount {
			pc.SMILAnim = "pass"
		} else {
			pc.SMILAnim = "fail"
			pc.AllPass = false
			missing = append(missing, fmt.Sprintf("smil(%d->%d)", src.SMILCount, out.SMILCount))
		}
	}
	if src.HasKeyframes {
		if out.HasKeyframes {
			pc.CSSKeyframes = "pass"
		} else {
			pc.CSSKeyframes = "fail"
			pc.AllPass = false
			missing = append(missing, "css-keyframes")
		}
	}
	if src.ForeignObjCnt > 0 {
		if out.ForeignObjCnt >= src.ForeignObjCnt {
			pc.ForeignObject = "pass"
		} else {
			pc.ForeignObject = "fail"
			pc.AllPass = false
			missing = append(missing, fmt.Sprintf("foreignObject(%d->%d)", src.ForeignObjCnt, out.ForeignObjCnt))
		}
	}
	if len(src.SymbolIDs) > 0 {
		// cleanupIds may rename IDs; check count of <symbol id=...> preserved.
		if len(out.SymbolIDs) >= len(src.SymbolIDs) {
			pc.SymbolIDs = "pass"
		} else {
			pc.SymbolIDs = "fail"
			pc.AllPass = false
			missing = append(missing, fmt.Sprintf("symbolIds(%d->%d)", len(src.SymbolIDs), len(out.SymbolIDs)))
		}
	}
	if len(missing) > 0 {
		pc.MissingDetails = strings.Join(missing, ", ")
	}
	return pc
}

func renderSVG(renderer, svgPath, pngPath string) error {
	var cmd *exec.Cmd
	switch renderer {
	case "resvg":
		cmd = exec.Command("resvg", "--width", "512", svgPath, pngPath)
	case "rsvg-convert":
		cmd = exec.Command("rsvg-convert", "-w", "512", "-o", pngPath, svgPath)
	default:
		return fmt.Errorf("unknown renderer %s", renderer)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %v: %s", renderer, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func comparePNGs(renderer, srcPNG, outPNG string) pixelDiff {
	pd := pixelDiff{Renderer: renderer}
	load := func(p string) (image.Image, error) {
		f, err := os.Open(p)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		img, _, err := image.Decode(f)
		return img, err
	}
	a, err := load(srcPNG)
	if err != nil {
		pd.Error = "decode src: " + err.Error()
		return pd
	}
	b, err := load(outPNG)
	if err != nil {
		pd.Error = "decode out: " + err.Error()
		return pd
	}
	ab, bb := a.Bounds(), b.Bounds()
	pd.SrcW, pd.SrcH = ab.Dx(), ab.Dy()
	pd.OutW, pd.OutH = bb.Dx(), bb.Dy()
	pd.OK = true
	if pd.SrcW != pd.OutW || pd.SrcH != pd.OutH {
		pd.DimMismatch = true
		pd.TotalPx = pd.SrcW * pd.SrcH
		pd.VisDiffPx = pd.TotalPx
		pd.VisDiffPct = 100
		return pd
	}
	pd.TotalPx = pd.SrcW * pd.SrcH
	for y := 0; y < pd.SrcH; y++ {
		for x := 0; x < pd.SrcW; x++ {
			r1, g1, b1, a1 := a.At(ab.Min.X+x, ab.Min.Y+y).RGBA()
			r2, g2, b2, a2 := b.At(bb.Min.X+x, bb.Min.Y+y).RGBA()
			d := maxInt(
				absInt(int(r1>>8)-int(r2>>8)),
				absInt(int(g1>>8)-int(g2>>8)),
				absInt(int(b1>>8)-int(b2>>8)),
				absInt(int(a1>>8)-int(a2>>8)),
			)
			if d > pd.MaxDelta {
				pd.MaxDelta = d
			}
			if d > 0 {
				pd.DiffPx++
			}
			if d > 2 {
				pd.VisDiffPx++
			}
		}
	}
	if pd.TotalPx > 0 {
		pd.VisDiffPct = 100.0 * float64(pd.VisDiffPx) / float64(pd.TotalPx)
	}
	return pd
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func maxInt(vals ...int) int {
	m := vals[0]
	for _, v := range vals[1:] {
		if v > m {
			m = v
		}
	}
	return m
}

func cmdOut(name string, args ...string) string {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return fmt.Sprintf("ERR(%v): %s", err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out))
}

func sha256File(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func runCandidate(ctx context.Context, cand candidateSpec, svgoBin, oxvgBin string, wr *wasmRunner, inPath, outPath string) (string, int, error) {
	switch cand.Kind {
	case "svgo":
		cmd := exec.CommandContext(ctx, svgoBin, "-q", "--input", inPath, "--output", outPath)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		return strings.TrimSpace(stderr.String()), code, err
	case "oxvg":
		cmd := exec.CommandContext(ctx, oxvgBin, "optimise", "--extends", "default", "--quiet", "-o", outPath, inPath)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		return strings.TrimSpace(stderr.String()), code, err
	case "svgm":
		_, stderr, code, err := wr.Run(ctx, cand.Args, inPath, outPath)
		return strings.TrimSpace(stderr), code, err
	default:
		return "", -1, fmt.Errorf("unknown kind %s", cand.Kind)
	}
}

func computeStats(label string, samples []float64) timingStats {
	cp := append([]float64(nil), samples...)
	sort.Float64s(cp)
	n := len(cp)
	if n == 0 {
		return timingStats{Label: label}
	}
	var med float64
	if n%2 == 1 {
		med = cp[n/2]
	} else {
		med = (cp[n/2-1] + cp[n/2]) / 2
	}
	sum := 0.0
	for _, s := range cp {
		sum += s
	}
	return timingStats{
		Label:    label,
		Samples:  samples,
		MedianMS: math.Round(med*1000) / 1000,
		MinMS:    math.Round(cp[0]*1000) / 1000,
		MaxMS:    math.Round(cp[n-1]*1000) / 1000,
		MeanMS:   math.Round((sum/float64(n))*1000) / 1000,
	}
}

func genNestedSVG(kind string, depth int) string {
	var b strings.Builder
	b.WriteString(`<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100" viewBox="0 0 100 100">`)
	if kind == "tspan" {
		b.WriteString(`<text x="10" y="50">`)
		for i := 0; i < depth; i++ {
			b.WriteString(`<tspan>`)
		}
		b.WriteString("x")
		for i := 0; i < depth; i++ {
			b.WriteString(`</tspan>`)
		}
		b.WriteString(`</text>`)
	} else {
		for i := 0; i < depth; i++ {
			b.WriteString(`<g>`)
		}
		b.WriteString(`<rect width="10" height="10" fill="red"/>`)
		for i := 0; i < depth; i++ {
			b.WriteString(`</g>`)
		}
	}
	b.WriteString(`</svg>`)
	return b.String()
}

func runOxvgDeterminism(oxvgBin string) []configDeterminismResult {
	sampleSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100" viewBox="0 0 100 100">
  <!-- removable comment -->
  <title>Test</title>
  <rect x="10.0000" y="10.0000" width="80.0000" height="80.0000" fill="#ff0000"/>
</svg>`
	var out []configDeterminismResult

	runCase := func(scenario, cwd string, env []string, args []string, svgPath string) configDeterminismResult {
		tmpOut := filepath.Join(filepath.Dir(svgPath), "out-"+fmt.Sprintf("%d", time.Now().UnixNano())+".svg")
		fullArgs := append([]string{"optimise", "--quiet", "-o", tmpOut}, args...)
		fullArgs = append(fullArgs, svgPath)
		cmd := exec.Command(oxvgBin, fullArgs...)
		cmd.Dir = cwd
		cmd.Env = env
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		code := 0
		errStr := ""
		if err != nil {
			errStr = err.Error()
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		inBytes := len(sampleSVG)
		outBytes := 0
		if st, serr := os.Stat(tmpOut); serr == nil {
			outBytes = int(st.Size())
		}
		data, _ := os.ReadFile(tmpOut)
		optimized := code == 0 && outBytes > 0 && !bytes.Contains(data, []byte("removable comment"))
		return configDeterminismResult{
			Scenario:  scenario,
			Args:      strings.Join(args, " "),
			ExitCode:  code,
			BytesIn:   inBytes,
			BytesOut:  outBytes,
			Optimized: optimized,
			Stderr:    strings.TrimSpace(stderr.String()),
			Error:     errStr,
		}
	}

	baseEnv := func(xdg string) []string {
		var e []string
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "XDG_CONFIG_HOME=") {
				continue
			}
			e = append(e, kv)
		}
		if xdg != "" {
			e = append(e, "XDG_CONFIG_HOME="+xdg)
		}
		return e
	}

	// 1. Clean dir, no config, no --extends
	{
		d, _ := os.MkdirTemp("", "oxvg-det1-*")
		defer os.RemoveAll(d)
		xdg, _ := os.MkdirTemp("", "oxvg-xdg1-*")
		defer os.RemoveAll(xdg)
		svg := filepath.Join(d, "in.svg")
		_ = os.WriteFile(svg, []byte(sampleSVG), 0o600)
		r := runCase("1. Clean dir, no config, no --extends", d, baseEnv(xdg), nil, svg)
		r.Observation = "Baseline default behaviour with no config files present"
		out = append(out, r)
	}
	// 2. Stray valid oxvgrc.json (jobs:{}), NO --extends
	{
		d, _ := os.MkdirTemp("", "oxvg-det2-*")
		defer os.RemoveAll(d)
		xdg, _ := os.MkdirTemp("", "oxvg-xdg2-*")
		defer os.RemoveAll(xdg)
		_ = os.WriteFile(filepath.Join(d, "oxvgrc.json"), []byte(`{"optimise":{"jobs":{}}}`), 0o600)
		svg := filepath.Join(d, "in.svg")
		_ = os.WriteFile(svg, []byte(sampleSVG), 0o600)
		r := runCase("2. Stray oxvgrc.json (jobs:{}), no --extends", d, baseEnv(xdg), nil, svg)
		if !r.Optimized {
			r.Observation = "AUTO-LOADED stray oxvgrc.json (comment NOT stripped)"
		} else {
			r.Observation = "Ignored stray oxvgrc.json"
		}
		out = append(out, r)
	}
	// 3. Stray valid oxvgrc.json (jobs:{}), WITH --extends default
	{
		d, _ := os.MkdirTemp("", "oxvg-det3-*")
		defer os.RemoveAll(d)
		xdg, _ := os.MkdirTemp("", "oxvg-xdg3-*")
		defer os.RemoveAll(xdg)
		_ = os.WriteFile(filepath.Join(d, "oxvgrc.json"), []byte(`{"optimise":{"jobs":{}}}`), 0o600)
		svg := filepath.Join(d, "in.svg")
		_ = os.WriteFile(svg, []byte(sampleSVG), 0o600)
		r := runCase("3. Stray oxvgrc.json (jobs:{}), --extends default", d, baseEnv(xdg), []string{"--extends", "default"}, svg)
		if r.Optimized {
			r.Observation = "--extends default overrode valid stray oxvgrc.json"
		} else {
			r.Observation = "Stray oxvgrc.json STILL took effect despite --extends default"
		}
		out = append(out, r)
	}
	// 4a & 4b. Stray valid $XDG_CONFIG_HOME/oxvg/config.json (jobs:{})
	{
		d, _ := os.MkdirTemp("", "oxvg-det4-*")
		defer os.RemoveAll(d)
		xdg, _ := os.MkdirTemp("", "oxvg-xdg4-*")
		defer os.RemoveAll(xdg)
		_ = os.MkdirAll(filepath.Join(xdg, "oxvg"), 0o700)
		_ = os.WriteFile(filepath.Join(xdg, "oxvg", "config.json"), []byte(`{"optimise":{"jobs":{}}}`), 0o600)
		svg := filepath.Join(d, "in.svg")
		_ = os.WriteFile(svg, []byte(sampleSVG), 0o600)

		r1 := runCase("4a. Stray XDG config.json (jobs:{}), no --extends", d, baseEnv(xdg), nil, svg)
		if !r1.Optimized {
			r1.Observation = "AUTO-LOADED stray XDG config.json (comment NOT stripped)"
		} else {
			r1.Observation = "Ignored stray XDG config.json"
		}
		out = append(out, r1)

		r2 := runCase("4b. Stray XDG config.json (jobs:{}), --extends default", d, baseEnv(xdg), []string{"--extends", "default"}, svg)
		if r2.Optimized {
			r2.Observation = "--extends default overrode valid stray XDG config.json"
		} else {
			r2.Observation = "Stray XDG config.json STILL took effect despite --extends default"
		}
		out = append(out, r2)
	}
	// 5a & 5b. Stray malformed oxvgrc.json ({not-json) in CWD
	{
		d, _ := os.MkdirTemp("", "oxvg-det5-*")
		defer os.RemoveAll(d)
		xdg, _ := os.MkdirTemp("", "oxvg-xdg5-*")
		defer os.RemoveAll(xdg)
		_ = os.WriteFile(filepath.Join(d, "oxvgrc.json"), []byte(`{not-json`), 0o600)
		validCfg := filepath.Join(xdg, "valid.json")
		_ = os.WriteFile(validCfg, []byte(`{"optimise":{"extends":"default","jobs":{}}}`), 0o600)
		svg := filepath.Join(d, "in.svg")
		_ = os.WriteFile(svg, []byte(sampleSVG), 0o600)

		r1 := runCase("5a. Malformed oxvgrc.json, --extends default", d, baseEnv(xdg), []string{"--extends", "default"}, svg)
		if r1.ExitCode != 0 {
			r1.Observation = "CRASHED/FAILED because main() calls Config::load() unconditionally before --extends"
		} else {
			r1.Observation = "Succeeded despite malformed oxvgrc.json"
		}
		out = append(out, r1)

		r2 := runCase("5b. Malformed oxvgrc.json, --config valid.json", d, baseEnv(xdg), []string{"--config", validCfg}, svg)
		if r2.ExitCode != 0 {
			r2.Observation = "CRASHED/FAILED because main() calls Config::load() unconditionally before --config"
		} else {
			r2.Observation = "Succeeded despite malformed oxvgrc.json"
		}
		out = append(out, r2)
	}
	// 6a & 6b. Input SVG inside .gitignored subdir of a git repo
	{
		d, _ := os.MkdirTemp("", "oxvg-det6-*")
		defer os.RemoveAll(d)
		xdg, _ := os.MkdirTemp("", "oxvg-xdg6-*")
		defer os.RemoveAll(xdg)
		_ = exec.Command("git", "init", "-q", d).Run()
		_ = os.WriteFile(filepath.Join(d, ".gitignore"), []byte("ignored/\n"), 0o600)
		ign := filepath.Join(d, "ignored")
		_ = os.MkdirAll(ign, 0o700)
		svg := filepath.Join(ign, "in.svg")
		_ = os.WriteFile(svg, []byte(sampleSVG), 0o600)

		r1 := runCase("6a. .gitignored input dir, default (no --no-ignore)", d, baseEnv(xdg), []string{"--extends", "default"}, ign)
		if r1.ExitCode == 0 && r1.BytesOut == 0 {
			r1.Observation = "Silently skipped .gitignored directory!"
		} else {
			r1.Observation = fmt.Sprintf("exit=%d bytes_out=%d", r1.ExitCode, r1.BytesOut)
		}
		out = append(out, r1)

		r2 := runCase("6b. .gitignored input dir, WITH --no-ignore", d, baseEnv(xdg), []string{"--extends", "default", "--no-ignore"}, ign)
		r2.Observation = fmt.Sprintf("exit=%d bytes_out=%d (dir mode)", r2.ExitCode, r2.BytesOut)
		out = append(out, r2)
		// Also test single explicit file path inside .gitignored subdir
		r3 := runCase("6c. .gitignored single file path, default", d, baseEnv(xdg), []string{"--extends", "default"}, svg)
		if r3.Optimized {
			r3.Observation = "Explicit file path processed despite .gitignore"
		} else {
			r3.Observation = "Explicit file path SKIPPED/FAILED due to .gitignore!"
		}
		out = append(out, r3)
	}

	return out
}

func main() {
	corpusDir := flag.String("corpus", "prototype_svg_optimizers/corpus", "corpus directory")
	wasmPath := flag.String("wasm", "", "path to svgm.wasm")
	optWasmPath := flag.String("wasm-opt", "", "optional path to wasm-opt'd svgm.opt.wasm for size recording")
	oxvgBin := flag.String("oxvg", "", "path to oxvg binary")
	svgoBin := flag.String("svgo", "svgo", "path to svgo binary")
	outJSON := flag.String("out", "prototype_svg_optimizers/results.json", "output JSON path")
	workDir := flag.String("work", "", "optional scratch directory for rendered outputs")
	rounds := flag.Int("rounds", 5, "number of interleaved timing rounds")
	flag.Parse()

	if *wasmPath == "" || *oxvgBin == "" {
		fmt.Fprintln(os.Stderr, "usage: harness -wasm <svgm.wasm> -oxvg <oxvg> [-corpus dir] [-out results.json]")
		os.Exit(2)
	}

	tmpRoot := *workDir
	if tmpRoot == "" {
		var err error
		tmpRoot, err = os.MkdirTemp("", "proto-svg-harness-*")
		if err != nil {
			panic(err)
		}
		defer os.RemoveAll(tmpRoot)
	} else {
		_ = os.MkdirAll(tmpRoot, 0o755)
	}

	// Discover corpus SVGs and verify source validity with validateSVGStrict + resvg.
	entries, err := os.ReadDir(*corpusDir)
	if err != nil {
		panic(err)
	}
	var corpusFiles []string
	var skipped []string
	corpusBytes := 0
	srcPNGDir := filepath.Join(tmpRoot, "src-png-resvg")
	srcRsvgDir := filepath.Join(tmpRoot, "src-png-rsvg")
	_ = os.MkdirAll(srcPNGDir, 0o755)
	_ = os.MkdirAll(srcRsvgDir, 0o755)

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".svg") {
			continue
		}
		p := filepath.Join(*corpusDir, e.Name())
		if err := validateSVGStrict(p); err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: source invalid XML: %v", e.Name(), err))
			continue
		}
		if err := renderSVG("resvg", p, filepath.Join(srcPNGDir, e.Name()+".png")); err != nil {
			skipped = append(skipped, fmt.Sprintf("%s: source resvg failed: %v", e.Name(), err))
			continue
		}
		st, _ := os.Stat(p)
		corpusBytes += int(st.Size())
		corpusFiles = append(corpusFiles, e.Name())
	}
	sort.Strings(corpusFiles)
	fmt.Printf("Corpus: %d valid SVGs (%d bytes), %d skipped\n", len(corpusFiles), corpusBytes, len(skipped))
	for _, s := range skipped {
		fmt.Println("  SKIP:", s)
	}

	// Record host & tool metadata.
	artifacts := []artifactInfo{
		{Path: *oxvgBin, SHA256: sha256File(*oxvgBin)},
		{Path: *wasmPath, SHA256: sha256File(*wasmPath)},
	}
	if *optWasmPath != "" {
		artifacts = append(artifacts, artifactInfo{Path: *optWasmPath, SHA256: sha256File(*optWasmPath)})
	}
	for i := range artifacts {
		if st, err := os.Stat(artifacts[i].Path); err == nil {
			artifacts[i].Bytes = st.Size()
		}
	}

	rep := report{
		Host: hostInfo{
			Timestamp: time.Now().UTC().Format(time.RFC3339),
			GOOS:      runtime.GOOS,
			GOARCH:    runtime.GOARCH,
			NumCPU:    runtime.NumCPU(),
			GoVersion: runtime.Version(),
			Uptime:    cmdOut("uptime"),
			OSRelease: cmdOut("sh", "-c", "grep PRETTY_NAME /etc/os-release || true"),
			Memory:    cmdOut("free", "-h"),
			ToolVers: map[string]string{
				"svgo":         cmdOut(*svgoBin, "--version"),
				"node":         cmdOut("node", "--version"),
				"oxvg":         cmdOut(*oxvgBin, "--version"),
				"resvg":        cmdOut("resvg", "--version"),
				"rsvg-convert": cmdOut("rsvg-convert", "--version"),
				"wasm-opt":     cmdOut("wasm-opt", "--version"),
			},
			Artifacts:       artifacts,
			CorpusCount:     len(corpusFiles),
			CorpusBytes:     corpusBytes,
		},
		SkippedCorpus:   skipped,
		RawArtifactsDir: tmpRoot,
	}

	fmt.Println("Host load:", rep.Host.Uptime)

	// Compile warm wazy module (disk cache inside tmpRoot).
	cacheDir := filepath.Join(tmpRoot, "wazy-cache")
	_ = os.MkdirAll(cacheDir, 0o755)
	wr, err := newWasmRunner(*wasmPath, cacheDir)
	if err != nil {
		panic(fmt.Errorf("compile svgm.wasm: %w", err))
	}

	// --- GATE 1: Correctness, preservation, pixel equivalence, idempotency ---
	fmt.Println("=== Gate 1: Correctness ===")
	svgoOutSize := map[string]int{}
	byCand := map[string][]fileResult{}
	ctx := context.Background()

	// Cache source features
	srcFeats := map[string]features{}
	for _, fname := range corpusFiles {
		ft, err := extractFeatures(filepath.Join(*corpusDir, fname))
		if err == nil {
			srcFeats[fname] = ft
		}
	}

	for _, cand := range candidates {
		outDir := filepath.Join(tmpRoot, "out-"+cand.Name)
		out2Dir := filepath.Join(tmpRoot, "out2-"+cand.Name)
		pngDir := filepath.Join(tmpRoot, "png-resvg-"+cand.Name)
		rsvgDir := filepath.Join(tmpRoot, "png-rsvg-"+cand.Name)
		_ = os.MkdirAll(outDir, 0o755)
		_ = os.MkdirAll(out2Dir, 0o755)
		_ = os.MkdirAll(pngDir, 0o755)
		_ = os.MkdirAll(rsvgDir, 0o755)

		for _, fname := range corpusFiles {
			inPath := filepath.Join(*corpusDir, fname)
			inData, _ := os.ReadFile(inPath)
			outPath := filepath.Join(outDir, fname)

			fr := fileResult{
				File:      fname,
				Candidate: cand.Name,
				BytesIn:   len(inData),
			}
			stderr, code, runErr := runCandidate(ctx, cand, *svgoBin, *oxvgBin, wr, inPath, outPath)
			fr.ExitCode = code
			fr.Stderr = stderr
			if runErr != nil || code != 0 {
				if runErr != nil {
					fr.RunError = runErr.Error()
				}
				rep.Results = append(rep.Results, fr)
				byCand[cand.Name] = append(byCand[cand.Name], fr)
				continue
			}
			outData, rerr := os.ReadFile(outPath)
			if rerr != nil || len(outData) == 0 {
				fr.RunError = "empty or unreadable output"
				rep.Results = append(rep.Results, fr)
				byCand[cand.Name] = append(byCand[cand.Name], fr)
				continue
			}
			fr.RunOK = true
			fr.BytesOut = len(outData)
			fr.CappedBytes = fr.BytesOut
			if fr.BytesOut > fr.BytesIn {
				fr.Grew = true
				fr.CappedBytes = fr.BytesIn
			}
			if cand.Name == "svgo" {
				svgoOutSize[fname] = fr.BytesOut
			}

			// XML validity
			if err := validateSVGStrict(outPath); err != nil {
				fr.XMLError = err.Error()
			} else {
				fr.XMLValid = true
			}

			// Pixel equivalence via resvg
			srcPNG := filepath.Join(srcPNGDir, fname+".png")
			outPNG := filepath.Join(pngDir, fname+".png")
			if err := renderSVG("resvg", outPath, outPNG); err != nil {
				fr.ResvgDiff = pixelDiff{Renderer: "resvg", Error: err.Error()}
			} else {
				fr.ResvgDiff = comparePNGs("resvg", srcPNG, outPNG)
			}

			// Cross-check with rsvg-convert whenever resvg shows any visual diff, dim mismatch, or error
			if !fr.ResvgDiff.OK || fr.ResvgDiff.DimMismatch || fr.ResvgDiff.VisDiffPx > 0 {
				srcR := filepath.Join(srcRsvgDir, fname+".png")
				if _, serr := os.Stat(srcR); serr != nil {
					_ = renderSVG("rsvg-convert", inPath, srcR)
				}
				outR := filepath.Join(rsvgDir, fname+".png")
				if err := renderSVG("rsvg-convert", outPath, outR); err != nil {
					pd := pixelDiff{Renderer: "rsvg-convert", Error: err.Error()}
					fr.RsvgDiff = &pd
				} else {
					pd := comparePNGs("rsvg-convert", srcR, outR)
					fr.RsvgDiff = &pd
				}
			}

			// Feature/a11y/animation preservation
			if outFt, err := extractFeatures(outPath); err == nil {
				fr.Preservation = checkPreservation(srcFeats[fname], outFt)
			} else {
				fr.Preservation = preservationCheck{AllPass: false, MissingDetails: "parse error: " + err.Error()}
			}

			// Idempotency (pass 2)
			out2Path := filepath.Join(out2Dir, fname)
			_, code2, err2 := runCandidate(ctx, cand, *svgoBin, *oxvgBin, wr, outPath, out2Path)
			if err2 != nil || code2 != 0 {
				if err2 != nil {
					fr.IdempError = err2.Error()
				} else {
					fr.IdempError = fmt.Sprintf("exit %d", code2)
				}
			} else {
				out2Data, rerr2 := os.ReadFile(out2Path)
				if rerr2 != nil {
					fr.IdempError = rerr2.Error()
				} else {
					fr.IdempOK = true
					fr.IdempEqual = bytes.Equal(outData, out2Data)
					fr.IdempDelta = len(out2Data) - len(outData)
					if err := validateSVGStrict(out2Path); err == nil {
						fr.IdempXMLValid = true
					} else {
						fr.IdempError = "xml: " + err.Error()
					}
				}
			}

			rep.Results = append(rep.Results, fr)
			byCand[cand.Name] = append(byCand[cand.Name], fr)
		}
	}

	// Build candidate summaries
	svgoSavPct := 0.0
	for _, cand := range candidates {
		rows := byCand[cand.Name]
		s := candidateSummary{Candidate: cand.Name, Files: len(rows)}
		for _, r := range rows {
			s.TotalBytesIn += r.BytesIn
			if !r.RunOK {
				s.RunFailures++
				s.TotalBytesOut += r.BytesIn
				s.TotalCapped += r.BytesIn
				continue
			}
			s.TotalBytesOut += r.BytesOut
			s.TotalCapped += r.CappedBytes
			if r.Grew {
				s.FilesGrown++
			}
			if !r.XMLValid {
				s.XMLFailures++
			}
			if !r.ResvgDiff.OK {
				s.ResvgErrors++
			} else {
				if r.ResvgDiff.DimMismatch {
					s.ResvgDimMis++
				}
				if r.ResvgDiff.VisDiffPx > 0 {
					s.ResvgVisDiffs++
				}
			}
			if r.RsvgDiff != nil && r.RsvgDiff.OK && (r.RsvgDiff.DimMismatch || r.RsvgDiff.VisDiffPx > 0) {
				s.RsvgConfirmed++
			}
			if !r.Preservation.AllPass {
				s.PreservFails++
			}
			if !r.IdempEqual {
				s.IdempNonEqual++
			}
			if !r.IdempOK || !r.IdempXMLValid || r.IdempDelta > 0 {
				s.IdempRegressed++
			}
			if cand.Name != "svgo" {
				if sv, ok := svgoOutSize[r.File]; ok {
					switch {
					case r.BytesOut < sv:
						s.WinsVsSvgo++
					case r.BytesOut > sv:
						s.LossesVsSvgo++
					default:
						s.TiesVsSvgo++
					}
				}
			}
		}
		if s.TotalBytesIn > 0 {
			s.SavingsPct = math.Round((100.0*float64(s.TotalBytesIn-s.TotalBytesOut)/float64(s.TotalBytesIn))*100) / 100
			s.CappedSavPct = math.Round((100.0*float64(s.TotalBytesIn-s.TotalCapped)/float64(s.TotalBytesIn))*100) / 100
		}
		if cand.Name == "svgo" {
			svgoSavPct = s.SavingsPct
		} else {
			s.DeltaVsSvgoPct = math.Round((s.SavingsPct-svgoSavPct)*100) / 100
		}
		rep.Summaries = append(rep.Summaries, s)
	}

	// --- Deep-nesting stress test ---
	fmt.Println("=== Deep-nesting stress test ===")
	nestDir := filepath.Join(tmpRoot, "nesting")
	_ = os.MkdirAll(nestDir, 0o755)
	for _, kind := range []string{"tspan", "g"} {
		for _, depth := range []int{200, 1000, 5000, 15000} {
			svg := genNestedSVG(kind, depth)
			inP := filepath.Join(nestDir, fmt.Sprintf("%s-%d.svg", kind, depth))
			_ = os.WriteFile(inP, []byte(svg), 0o600)
			for _, cand := range candidates {
				outP := filepath.Join(nestDir, fmt.Sprintf("%s-%d-%s.svg", kind, depth, cand.Name))
				tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
				start := time.Now()
				stderr, code, err := runCandidate(tctx, cand, *svgoBin, *oxvgBin, wr, inP, outP)
				ms := float64(time.Since(start).Microseconds()) / 1000.0
				cancel()
				nr := nestingResult{
					Kind:      kind,
					Depth:     depth,
					Candidate: cand.Name,
					ExitCode:  code,
					BytesIn:   len(svg),
					MS:        math.Round(ms*100) / 100,
				}
				if err == nil && code == 0 {
					if st, serr := os.Stat(outP); serr == nil && st.Size() > 0 {
						nr.OK = true
						nr.BytesOut = int(st.Size())
					} else {
						nr.Error = "empty output"
					}
				} else {
					if tctx.Err() == context.DeadlineExceeded {
						nr.Error = "timeout (15s)"
					} else if err != nil {
						nr.Error = err.Error()
					}
					if stderr != "" {
						if len(stderr) > 160 {
							stderr = stderr[:160]
						}
						nr.Error = strings.TrimSpace(nr.Error + " | " + stderr)
					}
				}
				rep.Nesting = append(rep.Nesting, nr)
				fmt.Printf("  %-6s d=%5d %-14s ok=%-5v code=%d %.1fms %s\n", kind, depth, cand.Name, nr.OK, nr.ExitCode, nr.MS, nr.Error)
			}
		}
	}

	// --- GATE 2: Interleaved timing ---
	fmt.Printf("=== Gate 2: Interleaved Timing (%d rounds) ===\n", *rounds)
	timeDir := filepath.Join(tmpRoot, "timing")
	_ = os.MkdirAll(timeDir, 0o755)

	// 1. Cold & disk-cached single-file startup for svgm.wasm
	repFile := corpusFiles[0]
	for _, f := range corpusFiles {
		if strings.HasPrefix(f, "icon-devicon-") {
			repFile = f
			break
		}
	}
	repIn := filepath.Join(*corpusDir, repFile)
	coldSamples := make([]float64, 0, *rounds)
	diskSamples := make([]float64, 0, *rounds)
	// Warm disk cache once first
	warmInit, err := newWasmRunner(*wasmPath, cacheDir)
	if err != nil {
		panic(err)
	}
	_ = warmInit
	for r := 0; r < *rounds; r++ {
		outP := filepath.Join(timeDir, fmt.Sprintf("cold-%d.svg", r))
		if r%2 == 0 {
			// Fresh runtime, NO disk cache
			t0 := time.Now()
			cr, err := newWasmRunner(*wasmPath, "")
			if err == nil {
				_, _, _, err = cr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default"}, repIn, outP)
			}
			if err != nil {
				panic(err)
			}
			coldSamples = append(coldSamples, float64(time.Since(t0).Microseconds())/1000.0)

			// Fresh runtime WITH populated disk cache
			t1 := time.Now()
			dr, err := newWasmRunner(*wasmPath, cacheDir)
			if err == nil {
				_, _, _, err = dr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default"}, repIn, outP)
			}
			if err != nil {
				panic(err)
			}
			diskSamples = append(diskSamples, float64(time.Since(t1).Microseconds())/1000.0)
		} else {
			t1 := time.Now()
			dr, err := newWasmRunner(*wasmPath, cacheDir)
			if err == nil {
				_, _, _, err = dr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default"}, repIn, outP)
			}
			if err != nil {
				panic(err)
			}
			diskSamples = append(diskSamples, float64(time.Since(t1).Microseconds())/1000.0)

			t0 := time.Now()
			cr, err := newWasmRunner(*wasmPath, "")
			if err == nil {
				_, _, _, err = cr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default"}, repIn, outP)
			}
			if err != nil {
				panic(err)
			}
			coldSamples = append(coldSamples, float64(time.Since(t0).Microseconds())/1000.0)
		}
	}
	rep.ColdTimings = append(rep.ColdTimings,
		computeStats("svgm-wasm-cold-nocache ("+repFile+")", coldSamples),
		computeStats("svgm-wasm-cold-diskcache ("+repFile+")", diskSamples),
	)

	// 2. Interleaved per-file subset (up to 10 representative SVGs)
	var subset []string
	prefer := []string{
		"svgm-test-1.svg", "svgm-test-7-transforms.svg", "icon-devicon-rust.svg",
		"icon-devicon-kubernetes.svg", "icon-simple-github.svg", "feat-style-css.svg",
		"feat-masks-clippath.svg", "feat-arcs-curves.svg", "w3c-svg11-pservers-grad-01.svg",
		"w3c-svg11-text-tspan-01.svg",
	}
	have := map[string]bool{}
	for _, f := range corpusFiles {
		have[f] = true
	}
	for _, p := range prefer {
		if have[p] && len(subset) < 10 {
			subset = append(subset, p)
		}
	}
	for _, f := range corpusFiles {
		if len(subset) >= 10 {
			break
		}
		found := false
		for _, s := range subset {
			if s == f {
				found = true
				break
			}
		}
		if !found {
			subset = append(subset, f)
		}
	}
	rep.PerFileSubset = subset

	pfVariants := []struct {
		Name string
		Run  func(inP, outP string) error
	}{
		{"svgo", func(inP, outP string) error {
			return exec.Command(*svgoBin, "-q", "--input", inP, "--output", outP).Run()
		}},
		{"oxvg", func(inP, outP string) error {
			return exec.Command(*oxvgBin, "optimise", "--extends", "default", "--quiet", "-o", outP, inP).Run()
		}},
		{"oxvg-t1", func(inP, outP string) error {
			return exec.Command(*oxvgBin, "optimise", "--extends", "default", "-t", "1", "--quiet", "-o", outP, inP).Run()
		}},
		{"svgm-wasm-warm-default", func(inP, outP string) error {
			_, _, code, err := wr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default"}, inP, outP)
			if err != nil || code != 0 {
				return fmt.Errorf("code=%d err=%v", code, err)
			}
			return nil
		}},
		{"svgm-wasm-warm-no-merge", func(inP, outP string) error {
			_, _, code, err := wr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default", "--disable", "mergePaths"}, inP, outP)
			if err != nil || code != 0 {
				return fmt.Errorf("code=%d err=%v", code, err)
			}
			return nil
		}},
		{"svgm-wasm-warm-safe", func(inP, outP string) error {
			_, _, code, err := wr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "safe"}, inP, outP)
			if err != nil || code != 0 {
				return fmt.Errorf("code=%d err=%v", code, err)
			}
			return nil
		}},
	}

	pfSamples := map[string][]float64{}
	for r := 0; r < *rounds; r++ {
		for fi, fname := range subset {
			inP := filepath.Join(*corpusDir, fname)
			for vi := range pfVariants {
				idx := (vi + r + fi) % len(pfVariants)
				v := pfVariants[idx]
				outP := filepath.Join(timeDir, fmt.Sprintf("pf-%s.svg", v.Name))
				t0 := time.Now()
				_ = v.Run(inP, outP)
				ms := float64(time.Since(t0).Microseconds()) / 1000.0
				pfSamples[v.Name] = append(pfSamples[v.Name], ms)
			}
		}
	}
	for _, v := range pfVariants {
		rep.PerFileTimings = append(rep.PerFileTimings, computeStats(v.Name, pfSamples[v.Name]))
	}

	// 3. Full-corpus interleaved round timing (per-file sequential loop)
	roundSamples := map[string][]float64{}
	for r := 0; r < *rounds; r++ {
		for vi := range pfVariants {
			idx := (vi + r) % len(pfVariants)
			v := pfVariants[idx]
			outD := filepath.Join(timeDir, "round-"+v.Name)
			_ = os.MkdirAll(outD, 0o755)
			t0 := time.Now()
			for _, fname := range corpusFiles {
				_ = v.Run(filepath.Join(*corpusDir, fname), filepath.Join(outD, fname))
			}
			ms := float64(time.Since(t0).Microseconds()) / 1000.0
			roundSamples[v.Name] = append(roundSamples[v.Name], ms)
		}
	}
	for _, v := range pfVariants {
		rep.CorpusRoundTiming = append(rep.CorpusRoundTiming, computeStats(v.Name, roundSamples[v.Name]))
	}

	// 4. Interleaved batch timing (single process / folder vs per-file vs in-process parallel wazy)
	batchInDir := filepath.Join(timeDir, "batch-in")
	_ = os.MkdirAll(batchInDir, 0o755)
	for _, fname := range corpusFiles {
		b, _ := os.ReadFile(filepath.Join(*corpusDir, fname))
		_ = os.WriteFile(filepath.Join(batchInDir, fname), b, 0o600)
	}

	batchVariants := []struct {
		Name string
		Run  func(outD string) error
	}{
		{"svgo-per-file", func(outD string) error {
			for _, fname := range corpusFiles {
				_ = exec.Command(*svgoBin, "-q", "--input", filepath.Join(batchInDir, fname), "--output", filepath.Join(outD, fname)).Run()
			}
			return nil
		}},
		{"svgo-batch", func(outD string) error {
			return exec.Command(*svgoBin, "-q", "-f", batchInDir, "-o", outD).Run()
		}},
		{"oxvg-per-file", func(outD string) error {
			for _, fname := range corpusFiles {
				_ = exec.Command(*oxvgBin, "optimise", "--extends", "default", "--quiet", "-o", filepath.Join(outD, fname), filepath.Join(batchInDir, fname)).Run()
			}
			return nil
		}},
		{"oxvg-batch", func(outD string) error {
			return exec.Command(*oxvgBin, "optimise", "--extends", "default", "--quiet", "-o", outD, batchInDir).Run()
		}},
		{"svgm-wasm-warm-seq", func(outD string) error {
			for _, fname := range corpusFiles {
				_, _, _, _ = wr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default"}, filepath.Join(batchInDir, fname), filepath.Join(outD, fname))
			}
			return nil
		}},
		{"svgm-wasm-warm-par4", func(outD string) error {
			jobs := make(chan string, len(corpusFiles))
			for _, fname := range corpusFiles {
				jobs <- fname
			}
			close(jobs)
			var wg sync.WaitGroup
			for w := 0; w < 4; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for fname := range jobs {
						_, _, _, _ = wr.Run(ctx, []string{"--no-config", "--quiet", "--preset", "default"}, filepath.Join(batchInDir, fname), filepath.Join(outD, fname))
					}
				}()
			}
			wg.Wait()
			return nil
		}},
	}

	batchSamples := map[string][]float64{}
	for r := 0; r < *rounds; r++ {
		for vi := range batchVariants {
			idx := (vi + r) % len(batchVariants)
			v := batchVariants[idx]
			outD := filepath.Join(timeDir, fmt.Sprintf("batch-out-%s-%d", v.Name, r))
			_ = os.MkdirAll(outD, 0o755)
			t0 := time.Now()
			_ = v.Run(outD)
			ms := float64(time.Since(t0).Microseconds()) / 1000.0
			batchSamples[v.Name] = append(batchSamples[v.Name], ms)
		}
	}
	for _, v := range batchVariants {
		rep.BatchTimings = append(rep.BatchTimings, computeStats(v.Name, batchSamples[v.Name]))
	}

	// --- GATE 3: oxvg config determinism ---
	fmt.Println("=== Gate 3: oxvg config determinism ===")
	rep.OxvgDeterminism = runOxvgDeterminism(*oxvgBin)
	for _, r := range rep.OxvgDeterminism {
		fmt.Printf("  %-52s exit=%d opt=%-5v out=%d %s\n", r.Scenario, r.ExitCode, r.Optimized, r.BytesOut, r.Observation)
	}

	// Write results JSON
	_ = os.MkdirAll(filepath.Dir(*outJSON), 0o755)
	js, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(*outJSON, js, 0o644); err != nil {
		panic(err)
	}
	fmt.Printf("\nWrote %s (%d bytes)\n", *outJSON, len(js))
	fmt.Println("\n=== SUMMARY ===")
	for _, s := range rep.Summaries {
		fmt.Printf("%-14s runFail=%d xmlFail=%d resvgDiff=%d rsvgConf=%d presFail=%d idempNE=%d grown=%d sav=%.2f%% (cap=%.2f%%, dSvgo=%+.2fpp, W/L/T=%d/%d/%d)\n",
			s.Candidate, s.RunFailures, s.XMLFailures, s.ResvgVisDiffs, s.RsvgConfirmed, s.PreservFails, s.IdempNonEqual, s.FilesGrown, s.SavingsPct, s.CappedSavPct, s.DeltaVsSvgoPct, s.WinsVsSvgo, s.LossesVsSvgo, s.TiesVsSvgo)
	}
}
