//go:build release

package main

// Release-pipeline tests (build tag `release`, excluded from the default
// `go test ./...` in `make check` because eleven cross-compiles are slow
// on the maintainer's phone; run via `make check-release` locally and by
// CI's release job): run release.sh as a subprocess in a temporary
// git repository (committed and tagged) and assert on the files it leaves
// in the skill folder, the checksum manifest, and the stamped version the
// native binary reports through doctor. The script is a maintainer tool
// run on Unix; CI's release job exercises it on Linux.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

var releaseBinaryNames = map[string]bool{
	"picrunch-linux-amd64":   true,
	"picrunch-linux-arm64":   true,
	"picrunch-windows-amd64": true,
	"picrunch-darwin-amd64":  true,
	"picrunch-darwin-arm64":  true,
}

// pinnedToolchain reads the toolchain line script enforcement compares
// against, and skips the test when the local Go is not that exact pin.
func pinnedToolchain(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("release.sh is a Unix maintainer tool")
	}
	gomod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	var pin string
	for _, line := range strings.Split(string(gomod), "\n") {
		if strings.HasPrefix(line, "toolchain ") {
			pin = strings.TrimSpace(strings.TrimPrefix(line, "toolchain "))
		}
	}
	if pin == "" {
		t.Fatal("go.mod has no toolchain line for release.sh to pin against")
	}
	out, err := exec.Command("go", "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if local := strings.Fields(string(out))[2]; local != pin {
		t.Skipf("local Go %s != pinned %s; release builds need the pin", local, pin)
	}
}

// setupReleaseRepo copies the source tree (without .git or any previous
// release output) into a fresh tagged git repository.
func setupReleaseRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	skip := map[string]bool{".git": true, "skills": true, "optimised": true, "bin": true}
	err := filepath.WalkDir(".", func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skip[d.Name()] && path != "." {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		dst := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, data, info.Mode().Perm())
	})
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	git("config", "user.email", "test@example.com")
	git("config", "user.name", "test")
	git("add", "-A")
	git("commit", "-qm", "init")
	git("tag", "v9.9.9")
	return dir
}

func runRelease(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("./release.sh", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatal(err)
		}
	}
	return string(out), code
}

func sha256Hex(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func releaseFileName(name string) string {
	if strings.HasPrefix(name, "picrunch-windows") {
		return name + ".exe"
	}
	return name
}

// readManifest parses checksums.txt, returning name -> hash.
func readManifest(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	var names []string
	for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("manifest line %q: want '<sha256>  <name>'", line)
		}
		hashes[fields[1]] = fields[0]
		names = append(names, fields[1])
	}
	if !slices.IsSorted(names) {
		t.Fatalf("manifest not sorted by name: %v", names)
	}
	return hashes
}

func TestReleaseScriptBuildsFiveTargets(t *testing.T) {
	pinnedToolchain(t)
	dir := setupReleaseRepo(t)
	if out, code := runRelease(t, dir); code != 0 {
		t.Fatalf("release.sh exit=%d\n%s", code, out)
	}
	skillDir := filepath.Join(dir, "skills", "picrunch")
	// Release outputs must be committable: .gitignore must not swallow
	// the skill folder (regression guard for the bare picrunch pattern,
	// which once ignored skills/picrunch/ itself).
	committable := []string{filepath.Join("skills", "picrunch", "checksums.txt")}
	for name := range releaseBinaryNames {
		committable = append(committable, filepath.Join("skills", "picrunch", releaseFileName(name)))
	}
	for _, p := range committable {
		cmd := exec.Command("git", "check-ignore", "-q", p)
		cmd.Dir = dir
		if err := cmd.Run(); err == nil {
			t.Fatalf("%s is git-ignored; release outputs must be committable", p)
		} else if _, ok := err.(*exec.ExitError); !ok {
			t.Fatalf("git check-ignore %s: %v", p, err)
		}
	}
	hashes := readManifest(t, filepath.Join(skillDir, "checksums.txt"))
	if len(hashes) != len(releaseBinaryNames) {
		t.Fatalf("manifest has %d entries, want %d", len(hashes), len(releaseBinaryNames))
	}
	nativeName := "picrunch-" + runtime.GOOS + "-" + runtime.GOARCH
	for name := range releaseBinaryNames {
		file := releaseFileName(name)
		path := filepath.Join(skillDir, file)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("missing release binary %s: %v", file, err)
		}
		if info.Size() == 0 {
			t.Fatalf("release binary %s is empty", file)
		}
		if got, want := sha256Hex(t, path), hashes[file]; got != want {
			t.Fatalf("%s sha256=%s, manifest says %s", file, got, want)
		}
	}
	// The manifest verifies from a clean copy of the skill folder alone.
	clean := filepath.Join(t.TempDir(), "picrunch")
	if err := os.Mkdir(clean, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(skillDir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(clean, e.Name()), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, hash := range readManifest(t, filepath.Join(clean, "checksums.txt")) {
		if got := sha256Hex(t, filepath.Join(clean, name)); got != hash {
			t.Fatalf("clean copy %s sha256=%s, want %s", name, got, hash)
		}
	}
	// doctor on the native release binary reports the stamped tag.
	// Windows hosts skip via pinnedToolchain, so no .exe suffix here.
	native := filepath.Join(skillDir, nativeName)
	out, err := exec.Command(native, "doctor").Output()
	if err != nil {
		t.Fatalf("native doctor: %v", err)
	}
	var rep struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &rep); err != nil {
		t.Fatalf("doctor JSON: %v\n%s", err, out)
	}
	if rep.Version != "v9.9.9" {
		t.Fatalf("doctor version=%q, want stamped tag v9.9.9", rep.Version)
	}
}

func TestReleaseScriptRefusesDirtyTree(t *testing.T) {
	pinnedToolchain(t)
	dir := setupReleaseRepo(t)
	f, err := os.OpenFile(filepath.Join(dir, "main.go"), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString("\n// uncommitted\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out, code := runRelease(t, dir)
	if code == 0 {
		t.Fatalf("release.sh on dirty tree exit=0, want refusal\n%s", out)
	}
	if !strings.Contains(out, "dirty") {
		t.Fatalf("refusal should say the tree is dirty, got:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "picrunch", "picrunch-linux-amd64")); !os.IsNotExist(err) {
		t.Fatalf("dirty-tree refusal still built binaries (stat err=%v)", err)
	}
}

func TestReleaseBuildsAreReproducible(t *testing.T) {
	pinnedToolchain(t)
	manifests := make([]string, 2)
	for i := range manifests {
		dir := setupReleaseRepo(t)
		if out, code := runRelease(t, dir); code != 0 {
			t.Fatalf("release.sh (copy %d) exit=%d\n%s", i, code, out)
		}
		data, err := os.ReadFile(filepath.Join(dir, "skills", "picrunch", "checksums.txt"))
		if err != nil {
			t.Fatal(err)
		}
		manifests[i] = string(data)
	}
	if manifests[0] != manifests[1] {
		t.Fatalf("rebuilds at different paths disagree:\nfirst:\n%ssecond:\n%s", manifests[0], manifests[1])
	}
}

func TestReleaseScriptRequiresExactTag(t *testing.T) {
	pinnedToolchain(t)
	dir := setupReleaseRepo(t)
	cmd := exec.Command("git", "tag", "-d", "v9.9.9")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git tag -d: %v\n%s", err, out)
	}
	out, code := runRelease(t, dir)
	if code == 0 {
		t.Fatalf("release.sh with no version arg and no tag exit=0, want refusal\n%s", out)
	}
	if !strings.Contains(out, "tag") {
		t.Fatalf("refusal should mention the missing tag, got:\n%s", out)
	}
}

func TestReleaseScriptRejectsNonSemVerVersion(t *testing.T) {
	pinnedToolchain(t)
	dir := setupReleaseRepo(t)
	out, code := runRelease(t, dir, "v1.2")
	if code == 0 {
		t.Fatalf("release.sh v1.2 exit=0, want refusal\n%s", out)
	}
	if !strings.Contains(out, "SemVer") {
		t.Fatalf("refusal should mention SemVer, got:\n%s", out)
	}
}
