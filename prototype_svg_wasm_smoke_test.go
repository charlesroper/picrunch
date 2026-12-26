//go:build prototype

package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestPrototypeWasmGoSmoke verifies that svgm.wasm runs through picrunch's
// unmodified runWasmModule and produces XML accepted by validateSVG.
func TestPrototypeWasmGoSmoke(t *testing.T) {
	wasmPath := os.Getenv("PROTO_SVGM_WASM")
	if wasmPath == "" {
		t.Skip("PROTO_SVGM_WASM not set")
	}
	srcDir := t.TempDir()
	outDir := t.TempDir()
	inPath := filepath.Join(srcDir, "in.svg")
	outPath := filepath.Join(outDir, "out.svg")
	src := `<svg xmlns="http://www.w3.org/2000/svg" width="100" height="100" viewBox="0 0 100 100"><!-- comment --><rect x="10" y="10" width="80" height="80" fill="#ff0000"/></svg>`
	if err := os.WriteFile(inPath, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	_, stderr, code, err := runWasmModule(wasmPath, "--no-config", "--quiet", "-o", outPath, inPath)
	if err != nil || code != 0 {
		t.Fatalf("runWasmModule failed: code=%d err=%v stderr=%s", code, err, stderr)
	}
	if err := validateSVG(outPath); err != nil {
		t.Fatalf("validateSVG failed: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || len(got) >= len(src) {
		t.Fatalf("unexpected output size: in=%d out=%d body=%q", len(src), len(got), string(got))
	}
	t.Logf("svgm.wasm smoke OK: %d -> %d bytes (%s)", len(src), len(got), string(got))
}
