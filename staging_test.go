package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestAtomicCommitPreservesExistingDestOnSameFSFailure(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()

	dest := filepath.Join(dir, "existing.png")
	want := []byte("original-content-must-survive")
	if err := os.WriteFile(dest, want, 0o644); err != nil {
		t.Fatal(err)
	}

	// Missing source causes same-filesystem rename to fail; atomicCommit must
	// never remove dest before retrying.
	if err := atomicCommit(filepath.Join(dir, "does-not-exist.png"), dest); err == nil {
		t.Fatalf("atomicCommit with missing source succeeded, want error")
	}
	got, err := os.ReadFile(dest)
	if err != nil {
		t.Fatalf("existing dest lost after failed atomicCommit: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("existing dest content = %q, want %q", got, want)
	}

	// Destination is an existing non-empty directory: rename fails and must
	// leave the directory and its contents intact.
	destDir := filepath.Join(dir, "existing-dir")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(destDir, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "cand.png")
	if err := os.WriteFile(src, []byte("new-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := atomicCommit(src, destDir); err == nil {
		t.Fatalf("atomicCommit onto non-empty dir succeeded, want error")
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "keep" {
		t.Fatalf("sentinel in destDir disturbed: content=%q err=%v", b, err)
	}
}

func TestCommitOrKeepSeparateOutputStagesAtomically(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	orig := filepath.Join(dir, "orig.png")
	origBytes := bytes.Repeat([]byte("a"), 100)
	if err := os.WriteFile(orig, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	larger := filepath.Join(dir, "larger.png")
	if err := os.WriteFile(larger, bytes.Repeat([]byte("b"), 120), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(dir, "out")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(outDir, "orig.png")
	if err := os.WriteFile(dest, []byte("prior-destination"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}

	staging := filepath.Join(outDir, ".picrunch-stage")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatal(err)
	}
	item := commitOrKeep(orig, larger, dest, staging, "png", "oxipng", int64(len(origBytes)), 0, false)
	if item.Status != statusSkipped || item.BytesOut != int64(len(origBytes)) {
		t.Fatalf("got %+v, want skipped with BytesOut=%d", item, len(origBytes))
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, origBytes) {
		t.Fatalf("dest content mismatch: len=%d err=%v", len(got), err)
	}
	if runtime.GOOS != "windows" {
		after, err := os.Stat(dest)
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(before, after) {
			t.Fatalf("dest kept same inode: copy truncated destination in place instead of atomic rename")
		}
	}

	// Copy failure (missing source) leaves existing dest intact and cleans up staged file.
	missingItem := commitOrKeep(filepath.Join(dir, "missing.png"), larger, dest, staging, "png", "oxipng", 100, 0, false)
	if !strings.HasPrefix(missingItem.Status, statusErrorPrefix) {
		t.Fatalf("missing source status = %q, want error prefix", missingItem.Status)
	}
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, origBytes) {
		t.Fatalf("existing dest disturbed after copy failure: len=%d err=%v", len(got), err)
	}
	if _, err := os.Stat(filepath.Join(staging, "keep.png")); !os.IsNotExist(err) {
		t.Fatalf("staged copy file left behind on copy failure: %v", err)
	}

	// Commit failure (non-empty directory at dest) leaves dir intact and cleans up staged file.
	blockingDir := filepath.Join(outDir, "blocked.png")
	if err := os.MkdirAll(blockingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(blockingDir, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	commitFail := commitOrKeep(orig, larger, blockingDir, staging, "png", "oxipng", int64(len(origBytes)), 0, false)
	if !strings.HasPrefix(commitFail.Status, statusErrorPrefix) {
		t.Fatalf("blocked dest status = %q, want error prefix", commitFail.Status)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "keep" {
		t.Fatalf("blockingDir disturbed after commit failure: %q err=%v", got, err)
	}
	if _, err := os.Stat(filepath.Join(staging, "keep.png")); !os.IsNotExist(err) {
		t.Fatalf("staged copy file left behind on commit failure: %v", err)
	}
}

func TestAtomicCommitCrossDeviceStagesAndRenames(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	src := filepath.Join(dir, "src.png")
	want := []byte("cross-device-payload")
	if err := os.WriteFile(src, want, 0o644); err != nil {
		t.Fatal(err)
	}
	destDir := filepath.Join(dir, "dest")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(destDir, "out.png")
	if err := os.WriteFile(dest, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(dest)
	if err != nil {
		t.Fatal(err)
	}

	calls := 0
	err = atomicCommitWith(src, dest, func(oldpath, newpath string) error {
		calls++
		if calls == 1 {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: crossDeviceErr()}
		}
		if filepath.Dir(oldpath) != destDir {
			t.Errorf("staged file %q not in destDir %q", oldpath, destDir)
		}
		return os.Rename(oldpath, newpath)
	})
	if err != nil {
		t.Fatalf("atomicCommitWith cross-device: %v", err)
	}
	if calls != 2 {
		t.Fatalf("rename calls = %d, want 2", calls)
	}
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("dest = %q err=%v, want %q", got, err, want)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatalf("src still exists after cross-device commit: %v", err)
	}
	if runtime.GOOS != "windows" {
		after, err := os.Stat(dest)
		if err != nil {
			t.Fatal(err)
		}
		if os.SameFile(before, after) {
			t.Fatalf("cross-device commit mutated dest in place instead of renaming")
		}
	}

	// Failed second rename removes its staged temp file and leaves dest intact.
	src2 := filepath.Join(dir, "src2.png")
	if err := os.WriteFile(src2, []byte("new-attempt"), 0o644); err != nil {
		t.Fatal(err)
	}
	calls = 0
	err = atomicCommitWith(src2, dest, func(oldpath, newpath string) error {
		calls++
		if calls == 1 {
			return crossDeviceErr()
		}
		return errors.New("simulated rename failure")
	})
	if err == nil {
		t.Fatalf("expected error on failed staged rename")
	}
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("dest disturbed after failed staged rename: %q err=%v", got, err)
	}
	entries, err := os.ReadDir(destDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".picrunch-tmp-") {
			t.Fatalf("leftover temp file after failed cross-device rename: %s", e.Name())
		}
	}
}

func TestStagingDirLocksAndCleansUp(t *testing.T) {
	t.Parallel()
	destDir := t.TempDir()

	st, err := createStagingDir(destDir)
	if err != nil {
		t.Fatalf("createStagingDir: %v", err)
	}
	if !strings.HasPrefix(filepath.Base(st.path), ".picrunch-") {
		t.Fatalf("unexpected staging dir name: %s", st.path)
	}
	lockPath := filepath.Join(st.path, ".lock")
	info, err := os.Lstat(lockPath)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("expected regular .lock file, got info=%v err=%v", info, err)
	}

	// Opening .lock separately while stagingDir is live must fail to lock with errLockBusy.
	other, err := openLockNoFollow(lockPath)
	if err != nil {
		t.Fatalf("openLockNoFollow: %v", err)
	}
	defer other.Close()
	if err := tryLockExclusive(other); !errors.Is(err, errLockBusy) {
		t.Fatalf("tryLockExclusive while held = %v, want errLockBusy", err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("stagingDir.Close: %v", err)
	}
	if _, err := os.Stat(st.path); !os.IsNotExist(err) {
		t.Fatalf("staging dir still exists after Close: %v", err)
	}
}

func TestStagingDirUnsupportedLockProceedsWithoutLockMarker(t *testing.T) {
	t.Parallel()
	destDir := t.TempDir()

	st, err := createStagingDirWith(destDir, func(*os.File) error {
		return errLockUnsupported
	})
	if err != nil {
		t.Fatalf("createStagingDirWith unsupported lock: %v", err)
	}
	if st.lockFile != nil {
		t.Fatalf("expected nil lockFile on unsupported filesystem")
	}
	if _, err := os.Lstat(filepath.Join(st.path, ".lock")); !os.IsNotExist(err) {
		t.Fatalf(".lock should be removed when locking is unsupported, got err=%v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close on unlocked stagingDir: %v", err)
	}
	if _, err := os.Stat(st.path); !os.IsNotExist(err) {
		t.Fatalf("staging dir still exists after Close: %v", err)
	}

	// Unexpected lock failure removes the newly created staging directory and returns the error.
	if _, err := createStagingDirWith(destDir, func(*os.File) error {
		return errors.New("unexpected lock failure")
	}); err == nil {
		t.Fatalf("expected error on unexpected lock failure")
	}
	entries, err := os.ReadDir(destDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("leftover entries after lock failure: %v", entries)
	}
}

func TestSweepStagingDirSafetyAndDiagnostics(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	destDir := filepath.Join(root, "out")
	outsideDir := filepath.Join(root, "outside")
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Stale staging dir (unlocked .lock + leftover candidate) -> must be removed.
	staleDir := filepath.Join(destDir, ".picrunch-stale1")
	if err := os.MkdirAll(staleDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, ".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleDir, "cand.png"), []byte("partial"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Live staging dir (lock held) -> must NOT be removed.
	live, err := createStagingDir(destDir)
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()

	// 3. Legacy .picrunch-* dir without .lock -> must NOT be removed.
	noLockDir := filepath.Join(destDir, ".picrunch-legacy")
	if err := os.MkdirAll(noLockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(noLockDir, "keep.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 4. Regular file matching .picrunch-* -> must NOT be removed.
	dotFile := filepath.Join(destDir, ".picrunch-tmp-123")
	if err := os.WriteFile(dotFile, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5. Unrelated directory and file -> must NOT be removed.
	unrelatedDir := filepath.Join(destDir, "keep-dir")
	if err := os.MkdirAll(unrelatedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	unrelatedFile := filepath.Join(destDir, "notes.txt")
	if err := os.WriteFile(unrelatedFile, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 6. Symlink .picrunch-dirlink -> outsideDir (which even has .lock) -> never followed or deleted.
	outsideTargetDir := filepath.Join(outsideDir, "victim-dir")
	if err := os.MkdirAll(outsideTargetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideTargetDir, ".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(destDir, ".picrunch-dirlink")
	hasSymlinks := true
	if err := os.Symlink(outsideTargetDir, dirLink); err != nil {
		if runtime.GOOS == "windows" {
			hasSymlinks = false
		} else {
			t.Fatalf("symlink dir: %v", err)
		}
	}

	// 7. .picrunch-locklink dir whose .lock is a symlink to an outside file -> never followed or deleted.
	outsideTargetFile := filepath.Join(outsideDir, "victim-file")
	if err := os.WriteFile(outsideTargetFile, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockLinkDir := filepath.Join(destDir, ".picrunch-locklink")
	if err := os.MkdirAll(lockLinkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if hasSymlinks {
		if err := os.Symlink(outsideTargetFile, filepath.Join(lockLinkDir, ".lock")); err != nil {
			t.Fatalf("symlink .lock: %v", err)
		}
	}

	var stderr bytes.Buffer
	sweepStagingDir(destDir, &stderr)
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr on normal sweep: %q", stderr.String())
	}

	if _, err := os.Lstat(staleDir); !os.IsNotExist(err) {
		t.Fatalf("stale staging dir was not removed: err=%v", err)
	}
	keepPaths := []string{
		live.path,
		noLockDir,
		dotFile,
		unrelatedDir,
		unrelatedFile,
		outsideTargetDir,
		lockLinkDir,
		outsideTargetFile,
	}
	if hasSymlinks {
		keepPaths = append(keepPaths, dirLink)
	}
	for _, keep := range keepPaths {
		if _, err := os.Lstat(keep); err != nil {
			t.Fatalf("entry %s should not have been removed: %v", keep, err)
		}
	}

	// Non-existent target directory is a silent no-op and is not created.
	missingDir := filepath.Join(root, "does-not-exist")
	sweepStagingDir(missingDir, &stderr)
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr on missing dir: %q", stderr.String())
	}
	if _, err := os.Lstat(missingDir); !os.IsNotExist(err) {
		t.Fatalf("sweep should not create missing dir: %v", err)
	}

	// Concurrent removal race (fs.ErrNotExist) is silent on stderr.
	staleGone := filepath.Join(destDir, ".picrunch-stale-gone")
	if err := os.MkdirAll(staleGone, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleGone, ".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sweepStagingDirWith(destDir, &stderr, func(dir string, lockFile *os.File) error {
		unlockAndClose(lockFile)
		return os.ErrNotExist
	})
	if stderr.Len() != 0 {
		t.Fatalf("fs.ErrNotExist from concurrent removal should be silent, got %q", stderr.String())
	}
	_ = os.RemoveAll(staleGone)

	// Unexpected removal failure emits a non-fatal diagnostic line to stderr.
	staleFail := filepath.Join(destDir, ".picrunch-stale-err")
	if err := os.MkdirAll(staleFail, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staleFail, ".lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sweepStagingDirWith(destDir, &stderr, func(dir string, lockFile *os.File) error {
		unlockAndClose(lockFile)
		return errors.New("permission denied")
	})
	if !strings.Contains(stderr.String(), staleFail) || !strings.Contains(stderr.String(), "permission denied") {
		t.Fatalf("expected diagnostic line on stderr, got %q", stderr.String())
	}
}

func TestSweepDestDirsDeduplicatesAndHandlesSubdirs(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	srcRoot := filepath.Join(root, "src")
	outRoot := filepath.Join(root, "out")
	files := []string{
		filepath.Join(srcRoot, "a.png"),
		filepath.Join(srcRoot, "b.png"),
		filepath.Join(srcRoot, "sub", "c.png"),
	}
	staleTop := filepath.Join(outRoot, ".picrunch-top")
	staleSub := filepath.Join(outRoot, "sub", ".picrunch-sub")
	for _, d := range []string{staleTop, staleSub} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, ".lock"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stderr bytes.Buffer
	sweepDestDirs(files, srcRoot, Config{OutDir: outRoot}, &stderr)
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
	for _, d := range []string{staleTop, staleSub} {
		if _, err := os.Lstat(d); !os.IsNotExist(err) {
			t.Fatalf("stale dir %s not swept: err=%v", d, err)
		}
	}
}
