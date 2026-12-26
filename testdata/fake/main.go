// Fake encoder/metric tools for picrunch's black-box tests (see blackbox_test.go).
//
// One binary is copied under every tool name picrunch resolves; behaviour is
// keyed by os.Args[0]. A JSON config at $PICRUNCH_FAKE_CONFIG selects, per tool,
// the output size, exit code and metric score. Per-invocation overrides are
// supported via "sequence" (consumed in invocation order, counted from the log
// at $PICRUNCH_FAKE_LOG) and "by_output" (keyed by output file basename).
// Every invocation is appended to the log as "tool\targ1\targ2...".
// Sequence indexing counts prior log lines, so it is exact for single-file
// runs; prefer by_output for parallel lanes. The harness truncates the log
// whenever it rewrites the config, restarting sequences. Adding a new
// invocation of a sequenced tool shifts later entries, so prefer
// by_output for new calls (it keys on the output the call writes).
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type result struct {
	Size      *int64   `json:"size,omitempty"`
	Exit      *int     `json:"exit,omitempty"`
	Metric    *float64 `json:"metric,omitempty"`
	CopyInput bool     `json:"copy_input,omitempty"`
	Content   *string  `json:"content,omitempty"`
	ReadyFile string   `json:"ready_file,omitempty"`
	WaitFile  string   `json:"wait_file,omitempty"`
}

type toolConfig struct {
	result
	ByOutput map[string]result `json:"by_output,omitempty"`
	Sequence []result          `json:"sequence,omitempty"`
}

func main() {
	tool := strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe")
	args := os.Args[1:]

	cfg := loadConfig()
	tc := cfg[tool]

	idx := countLog(tool)
	appendLog(tool, args)

	res := tc.result
	if idx < len(tc.Sequence) {
		res = merge(res, tc.Sequence[idx])
	}
	out := outputPath(tool, args)
	if out != "" {
		if r, ok := tc.ByOutput[filepath.Base(out)]; ok {
			res = merge(res, r)
		}
	}

	if res.ReadyFile != "" {
		_ = os.WriteFile(res.ReadyFile, []byte("ready"), 0o644)
	}
	if res.WaitFile != "" {
		deadline := time.Now().Add(30 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(res.WaitFile); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	if res.Exit != nil && *res.Exit != 0 {
		os.Exit(*res.Exit)
	}

	switch tool {
	case "ssimulacra2":
		fmt.Println(strconv.FormatFloat(metric(res, 90), 'g', -1, 64))
	case "dssim":
		fmt.Printf("%s\t%s\n", strconv.FormatFloat(metric(res, 0.001), 'g', -1, 64), lastArg(args))
	case "ect":
		// ect rewrites its file argument in place.
		target := lastArg(args)
		if target != "" {
			writeSized(target, target, sizeFor(res, target, extOf(target)))
		}
	case "icotool":
		// icotool -x -o DIR single.ico writes DIR/<stem>.png.
		dir := flagValue(args, "-o")
		in := lastArg(args)
		if dir != "" && in != "" {
			name := strings.TrimSuffix(filepath.Base(in), filepath.Ext(in)) + ".png"
			writeSized(filepath.Join(dir, name), in, sizeFor(res, in, ".png"))
		}
	case "ffmpeg":
		// 2-pass VP9 pass 1 writes to -f null <devnull>; skip file output.
		if flagValue(args, "-f") == "null" {
			return
		}
		if out != "" {
			in := inputPath(args)
			writeSized(out, in, sizeFor(res, in, extOf(out)))
		}
	default:
		if out != "" {
			in := inputPath(args)
			if res.Content != nil {
				_ = os.WriteFile(out, []byte(*res.Content), 0o644)
				break
			}
			if res.CopyInput && in != "" {
				if b, err := os.ReadFile(in); err == nil {
					_ = os.WriteFile(out, b, 0o644)
					break
				}
			}
			writeSized(out, in, sizeFor(res, in, extOf(out)))
		}
	}
}

func merge(base, over result) result {
	if over.Size != nil {
		base.Size = over.Size
	}
	if over.Exit != nil {
		base.Exit = over.Exit
	}
	if over.Metric != nil {
		base.Metric = over.Metric
	}
	if over.CopyInput {
		base.CopyInput = true
	}
	if over.Content != nil {
		base.Content = over.Content
	}
	if over.ReadyFile != "" {
		base.ReadyFile = over.ReadyFile
	}
	if over.WaitFile != "" {
		base.WaitFile = over.WaitFile
	}
	return base
}

func metric(res result, def float64) float64 {
	if res.Metric != nil {
		return *res.Metric
	}
	return def
}

// sizeFor resolves the output size: configured size wins, otherwise half the
// input file (so defaults shrink), otherwise 64 bytes.
func sizeFor(res result, input, outExt string) int64 {
	if res.Size != nil {
		return *res.Size
	}
	if st, err := os.Stat(input); err == nil && st.Size() > 16 {
		return st.Size() / 2
	}
	return 64
}

func extOf(p string) string { return strings.ToLower(filepath.Ext(p)) }

// writeSized writes exactly size bytes to out with a header plausible for the
// extension. ect passes out == input, preserving the input prefix instead.
func writeSized(out, input string, size int64) {
	if size < 1 {
		size = 1
	}
	if out == input && input != "" {
		if b, err := os.ReadFile(input); err == nil {
			buf := make([]byte, size)
			copy(buf, b)
			_ = os.WriteFile(out, buf, 0o644)
			return
		}
	}
	if extOf(out) == ".svg" && out != input {
		const svgOpen = `<svg xmlns="http://www.w3.org/2000/svg">`
		const svgClose = `</svg>`
		if size >= int64(len(svgOpen)+len(svgClose)) {
			pad := strings.Repeat(" ", int(size)-len(svgOpen)-len(svgClose))
			_ = os.WriteFile(out, []byte(svgOpen+pad+svgClose), 0o644)
			return
		}
		if size >= 11 {
			pad := strings.Repeat(" ", int(size)-11)
			_ = os.WriteFile(out, []byte("<svg>"+pad+"</svg>"), 0o644)
			return
		}
	}
	buf := make([]byte, size)
	head := header(extOf(out), size)
	copy(buf, head)
	_ = os.WriteFile(out, buf, 0o644)
}

func header(ext string, size int64) []byte {
	switch ext {
	case ".png":
		return []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	case ".jpg", ".jpeg":
		return []byte{0xff, 0xd8, 0xff, 0xe0, 0, 0, 'J', 'F', 'I', 'F', 0, 0xff, 0xd9}
	case ".webp":
		b := make([]byte, 12)
		copy(b, "RIFF")
		binary.LittleEndian.PutUint32(b[4:], uint32(size-4))
		copy(b[8:], "WEBP")
		return b
	case ".avif":
		b := make([]byte, 12)
		binary.LittleEndian.PutUint32(b, 12)
		copy(b[4:], "ftypavif")
		return b
	case ".jxl":
		return []byte{0xff, 0x0a, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
	case ".svg":
		return []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`)
	case ".gif":
		return []byte("GIF89a")
	case ".mp4":
		b := make([]byte, 12)
		binary.BigEndian.PutUint32(b, 12)
		copy(b[4:], "ftypisom")
		return b
	case ".webm":
		return []byte{0x1a, 0x45, 0xdf, 0xa3, 0, 0, 0, 0}
	default:
		return []byte("fake")
	}
}

func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func lastArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[len(args)-1]
}

// inputPath is the first existing file among the arguments.
func inputPath(args []string) string {
	for _, a := range args {
		if st, err := os.Stat(a); err == nil && !st.IsDir() {
			return a
		}
	}
	return ""
}

// outputPath finds where picrunch expects this tool to write, per tool's CLI.
func outputPath(tool string, args []string) string {
	switch tool {
	case "pngquant", "svgo":
		return flagValue(args, "--output")
	case "oxipng":
		return flagValue(args, "--out")
	case "cwebp", "dwebp", "gifsicle", "gif2webp", "vipsthumbnail":
		return flagValue(args, "-o")
	case "cjpeg", "jpegtran":
		return flagValue(args, "-outfile")
	case "avifenc", "avifdec", "magick", "ect", "cjxl", "ssimulacra2", "dssim", "ffmpeg":
		// Encoders: last argument is the output. Metric tools write
		// nothing; by_output keys on the decoded candidate (also last).
		return lastArg(args)
	}
	return ""
}

func loadConfig() map[string]toolConfig {
	cfg := map[string]toolConfig{}
	p := os.Getenv("PICRUNCH_FAKE_CONFIG")
	if p == "" {
		return cfg
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return cfg
	}
	var raw struct {
		Tools map[string]toolConfig `json:"tools"`
	}
	if json.Unmarshal(b, &raw) == nil && raw.Tools != nil {
		cfg = raw.Tools
	}
	return cfg
}

func logLines() []string {
	p := os.Getenv("PICRUNCH_FAKE_LOG")
	if p == "" {
		return nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil
	}
	return strings.Split(string(b), "\n")
}

func countLog(tool string) int {
	n := 0
	for _, l := range logLines() {
		if strings.HasPrefix(l, tool+"\t") {
			n++
		}
	}
	return n
}

func appendLog(tool string, args []string) {
	p := os.Getenv("PICRUNCH_FAKE_LOG")
	if p == "" {
		return
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\t%s\n", tool, strings.Join(args, "\t"))
}
