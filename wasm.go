package main

// WASI Preview 1 execution of <tool>.wasm fallback modules behind the
// commandRunner seam (see registry.go). Modules are compiled once per
// path into a goroutine-safe cache; every call instantiates a fresh
// module instance (not goroutine-safe) and closes it on return, so
// parallel workers can share one compiled module safely.
//
// Filesystem scope: only directories named by argv file paths are
// mounted. For picrunch's lanes those are exactly the source
// directory (inputs, read-only at /src…) and the staging directory
// (outputs, read-write at /tmp…); argv paths are rewritten to those
// virtual POSIX paths, so POSIX and Windows host paths behave
// identically.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
	"github.com/tetratelabs/wazero/sys"
)

func isWasmPath(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".wasm")
}

// wasmToolName derives the tool name from a module path (<tool>.wasm, or
// <tool>.exe.wasm in theory): the basename without those suffixes.
func wasmToolName(modulePath string) string {
	base := filepath.Base(modulePath)
	base = strings.TrimSuffix(strings.ToLower(base), ".wasm")
	return strings.TrimSuffix(base, ".exe")
}

var (
	wasmRuntimeOnce sync.Once
	wasmRuntimeInst wazero.Runtime
)

// defaultWasmCacheDir returns the OS user cache directory for compiled
// WASM modules (<UserCacheDir>/picrunch/wasm-cache).
func defaultWasmCacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "picrunch", "wasm-cache"), nil
}

// newWasmRuntime constructs a wazero runtime with WASI Preview 1
// instantiated. When cacheDir is non-empty, compiled modules are
// persisted there; any cache setup error falls back silently to
// in-memory compilation so read-only or sandboxed hosts still run.
func newWasmRuntime(ctx context.Context, cacheDir string) wazero.Runtime {
	cfg := wazero.NewRuntimeConfig()
	if cacheDir != "" {
		if cache, err := wazero.NewCompilationCacheWithDir(cacheDir); err == nil {
			cfg = cfg.WithCompilationCache(cache)
		}
	}
	r := wazero.NewRuntimeWithConfig(ctx, cfg)
	wasi_snapshot_preview1.MustInstantiate(ctx, r)
	return r
}

// wasmRuntime is the process-wide wazero runtime with WASI Preview 1
// instantiated. It is never closed; compiled modules and instances are.
func wasmRuntime() wazero.Runtime {
	wasmRuntimeOnce.Do(func() {
		cacheDir, _ := defaultWasmCacheDir()
		wasmRuntimeInst = newWasmRuntime(context.Background(), cacheDir)
	})
	return wasmRuntimeInst
}

// wasmCompiled caches one compiled module per .wasm path. Compile
// failures are not cached, so a replaced file can succeed on retry.
// The mutex serializes compilation: concurrent compiles of the same
// bytes share one engine entry in wazero, so a duplicate must never
// be compiled (closing it would uncompile the cached winner).
var (
	wasmCompiled  sync.Map // path -> wazero.CompiledModule
	wasmCompileMu sync.Mutex
)

func compileWasmModule(ctx context.Context, modulePath string) (wazero.CompiledModule, error) {
	wasmCompileMu.Lock()
	defer wasmCompileMu.Unlock()
	if v, ok := wasmCompiled.Load(modulePath); ok {
		return v.(wazero.CompiledModule), nil
	}
	bin, err := os.ReadFile(modulePath)
	if err != nil {
		return nil, err
	}
	compiled, err := wasmRuntime().CompileModule(ctx, bin)
	if err != nil {
		return nil, err
	}
	wasmCompiled.Store(modulePath, compiled)
	return compiled, nil
}

// rewriteSingleThreaded pins known thread-count flags to 1 for WASM
// guests: wazero has no WASI threads, so encoders are built
// single-threaded (parallelism comes from Go worker goroutines).
// Manifest pipeline names never see argv, so they stay unchanged.
func rewriteSingleThreaded(tool string, args []string) []string {
	out := append([]string(nil), args...)
	// No WASM guest takes -mt (cwebp's multithread flag); drop it for any tool.
	filtered := out[:0]
	for _, a := range out {
		if a != "-mt" {
			filtered = append(filtered, a)
		}
	}
	out = filtered
	switch tool {
	case toolAvifenc:
		for i, a := range out {
			if a == "--jobs" && i+1 < len(out) {
				out[i+1] = "1"
			}
			if strings.HasPrefix(a, "--jobs=") {
				out[i] = "--jobs=1"
			}
		}
	case toolOxipng:
		for i, a := range out {
			if a == "-t" && i+1 < len(out) {
				out[i+1] = "1"
			}
		}
	}
	return out
}

// outputFlags are argv flags whose following value is a file the guest
// writes.
var outputFlags = map[string]bool{
	"-o": true, "--output": true, "-outfile": true, "--out": true,
}

// positionalOutputTools take their output as the final positional
// argument (avifenc/avifdec/magick/cjxl in/out, ect in place).
var positionalOutputTools = map[string]bool{
	toolAvifenc: true, toolAvifdec: true, toolMagick: true, toolCjxl: true, toolEct: true,
}

type wasmMount struct {
	hostDir  string
	guestDir string
	readOnly bool
}

// isPathArg reports whether an argv token is a host file path picrunch
// would pass: absolute, containing a separator, or an existing file.
// Bare flag values (numbers, "100x>", "cq-level=24") never qualify.
//
// shortcut: a bare relative output filename (no separator, not yet
// existing) is not mounted; picrunch lanes always pass joined paths.
func isPathArg(a string) bool {
	if a == "" || strings.HasPrefix(a, "-") {
		return false
	}
	if filepath.IsAbs(a) || strings.ContainsRune(a, os.PathSeparator) {
		return true
	}
	if st, err := os.Stat(a); err == nil && !st.IsDir() {
		return true
	}
	return false
}

// planWasmMounts classifies argv path arguments, mounts their
// directories (inputs read-only, outputs read-write), and rewrites the
// arguments to virtual POSIX paths under those mounts.
func planWasmMounts(tool string, args []string) ([]string, []wasmMount) {
	// Mark output argument indexes.
	isOutput := make([]bool, len(args))
	for i, a := range args {
		if outputFlags[a] && i+1 < len(args) {
			isOutput[i+1] = true
		}
	}
	if positionalOutputTools[tool] && len(args) > 0 {
		last := len(args) - 1
		if !strings.HasPrefix(args[last], "-") && !isOutput[last] {
			// Not a flag value: the token before it is not a lone flag
			// expecting a value unless outputFlags already claimed it.
			isOutput[last] = true
		}
	}

	// Collect mount dirs: output wins read-write over read-only input.
	dirs := map[string]bool{} // dir -> readOnly
	absOf := make([]string, len(args))
	for i, a := range args {
		if !isPathArg(a) {
			continue
		}
		abs, err := filepath.Abs(a)
		if err != nil {
			continue
		}
		absOf[i] = abs
		dir := abs
		if st, err := os.Stat(abs); err != nil || !st.IsDir() {
			dir = filepath.Dir(abs)
		}
		if _, ok := dirs[dir]; !ok {
			dirs[dir] = true
		}
		if isOutput[i] {
			dirs[dir] = false
		}
	}

	// Assign guest roots deterministically: /src, /src2… and /tmp, /tmp2….
	var roDirs, rwDirs []string
	for d, readOnly := range dirs {
		if readOnly {
			roDirs = append(roDirs, d)
		} else {
			rwDirs = append(rwDirs, d)
		}
	}
	sort.Strings(roDirs)
	sort.Strings(rwDirs)
	var mounts []wasmMount
	for i, d := range roDirs {
		guest := "/src"
		if i > 0 {
			guest = "/src" + strconv.Itoa(i+1)
		}
		mounts = append(mounts, wasmMount{d, guest, true})
	}
	for i, d := range rwDirs {
		guest := "/tmp"
		if i > 0 {
			guest = "/tmp" + strconv.Itoa(i+1)
		}
		mounts = append(mounts, wasmMount{d, guest, false})
	}
	// Longest host dir first so prefix rewriting picks the innermost mount.
	sort.Slice(mounts, func(i, j int) bool { return len(mounts[i].hostDir) > len(mounts[j].hostDir) })

	guestArgs := append([]string(nil), args...)
	for i, abs := range absOf {
		if abs == "" {
			continue
		}
		for _, m := range mounts {
			rel, err := filepath.Rel(m.hostDir, abs)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
				continue
			}
			guest := m.guestDir
			if rel != "." {
				guest = path.Join(guest, filepath.ToSlash(rel))
			}
			guestArgs[i] = guest
			break
		}
	}
	return guestArgs, mounts
}

func runWasmModule(name string, args ...string) (string, string, int, error) {
	ctx := context.Background()
	tool := wasmToolName(name)
	guestArgs, mounts := planWasmMounts(tool, rewriteSingleThreaded(tool, args))

	compiled, err := compileWasmModule(ctx, name)
	if err != nil {
		return "", "", -1, err
	}

	fsConfig := wazero.NewFSConfig()
	for _, m := range mounts {
		if m.readOnly {
			fsConfig = fsConfig.WithReadOnlyDirMount(m.hostDir, m.guestDir)
		} else {
			fsConfig = fsConfig.WithDirMount(m.hostDir, m.guestDir)
		}
	}
	var stdout, stderr bytes.Buffer
	cfg := wazero.NewModuleConfig().
		WithName("").
		WithArgs(append([]string{tool}, guestArgs...)...).
		WithStdin(bytes.NewReader(nil)).
		WithStdout(&stdout).
		WithStderr(&stderr).
		WithFSConfig(fsConfig)

	mod, err := wasmRuntime().InstantiateModule(ctx, compiled, cfg)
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
