// Tiny WASI Preview 1 test fixture for picrunch's wazero runner tests
// (see wasm_test.go). Built with GOOS=wasip1 GOARCH=wasm and invoked
// through the same commandRunner seam as a real encoder module.
//
// Behaviour: copy the input file to the output file, recognising the
// output flags picrunch's lanes use (-o, --output, -outfile, --out) or a
// trailing positional output (avifenc style). Test hooks keyed by input
// basename: "exit7" exits 7 after reading; "readonly" tries to create a
// sibling file (exit 9 if that write succeeds); "argvdump" writes the
// guest argv instead of the input bytes.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func main() {
	args := os.Args[1:]
	out := ""
	for i, a := range args {
		switch a {
		case "-o", "--output", "-outfile", "--out":
			if i+1 < len(args) {
				out = args[i+1]
			}
		}
	}
	in := ""
	for _, a := range args {
		if a == out || strings.HasPrefix(a, "-") {
			continue
		}
		if st, err := os.Stat(a); err == nil && !st.IsDir() {
			in = a
			break
		}
	}
	if out == "" && in != "" {
		if last := args[len(args)-1]; last != in && !strings.HasPrefix(last, "-") {
			out = last
		} else {
			out = in
		}
	}
	if in == "" {
		fmt.Fprintln(os.Stderr, "wasmfixture: no input")
		os.Exit(2)
	}
	data, err := os.ReadFile(in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "wasmfixture: read input:", err)
		os.Exit(3)
	}
	base := filepath.Base(in)
	if strings.Contains(base, "exit7") {
		os.Exit(7)
	}
	if strings.Contains(base, "readonly") {
		evil := filepath.Join(filepath.Dir(in), "evil.txt")
		if err := os.WriteFile(evil, []byte("evil"), 0o644); err == nil {
			os.Exit(9)
		}
	}
	if out == "" {
		os.Exit(4)
	}
	payload := data
	if strings.Contains(base, "argvdump") {
		payload = []byte(strings.Join(os.Args, " "))
	}
	if err := os.WriteFile(out, payload, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "wasmfixture: write output:", err)
		os.Exit(5)
	}
	fmt.Fprint(os.Stdout, "wasmfixture ok\n")
}
