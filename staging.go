package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const (
	stagingDirPrefix = ".picrunch-"
	stagingLockName  = ".lock"
)

var (
	errLockBusy        = errors.New("lock held by another process")
	errLockUnsupported = errors.New("advisory file locking unsupported")
)

type stagingDir struct {
	path     string
	lockFile *os.File
}

// createStagingDir creates a per-file .picrunch-* directory inside destDir and
// holds a non-blocking exclusive advisory lock on .lock inside it. If the
// underlying filesystem does not support advisory locking, .lock is removed
// and the run proceeds fail-safely without aborting.
func createStagingDir(destDir string) (*stagingDir, error) {
	return createStagingDirWith(destDir, tryLockExclusive)
}

func createStagingDirWith(destDir string, lockFn func(*os.File) error) (*stagingDir, error) {
	for attempt := 0; attempt < 3; attempt++ {
		dir, err := os.MkdirTemp(destDir, stagingDirPrefix+"*")
		if err != nil {
			return nil, err
		}
		f, err := createStagingLock(dir, lockFn)
		if err == nil {
			return &stagingDir{path: dir, lockFile: f}, nil
		}
		if errors.Is(err, errLockUnsupported) {
			return &stagingDir{path: dir}, nil
		}
		_ = os.RemoveAll(dir)
		if errors.Is(err, errLockBusy) {
			continue
		}
		return nil, err
	}
	return nil, errLockBusy
}

func (s *stagingDir) Close() error {
	if s == nil {
		return nil
	}
	err := removeLockedDir(s.path, s.lockFile)
	s.lockFile = nil
	return err
}

// sweepDestDirs sweeps each unique existing target destination directory for
// stale .picrunch-* staging directories left behind by dead runs.
func sweepDestDirs(files []string, baseDir string, cfg Config, errOut io.Writer) {
	seen := make(map[string]struct{})
	for _, f := range files {
		destDir, err := destDirFor(f, baseDir, cfg)
		if err != nil {
			continue
		}
		destDir = filepath.Clean(destDir)
		if _, dup := seen[destDir]; dup {
			continue
		}
		seen[destDir] = struct{}{}
		sweepStagingDir(destDir, errOut)
	}
}

func sweepStagingDir(destDir string, errOut io.Writer) {
	sweepStagingDirWith(destDir, errOut, removeLockedDir)
}

func sweepStagingDirWith(destDir string, errOut io.Writer, removeFn func(dir string, lockFile *os.File) error) {
	entries, err := os.ReadDir(destDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, stagingDirPrefix) {
			continue
		}
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() {
			continue
		}
		candDir := filepath.Join(destDir, name)
		info, err := os.Lstat(candDir)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		lockPath := filepath.Join(candDir, stagingLockName)
		linfo, err := os.Lstat(lockPath)
		if err != nil || !linfo.Mode().IsRegular() {
			continue
		}
		f, err := openLockNoFollow(lockPath)
		if err != nil {
			continue
		}
		if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
			_ = f.Close()
			continue
		}
		if err := tryLockExclusive(f); err != nil {
			_ = f.Close()
			continue
		}
		// Re-check that candDir is still a real directory before removal.
		if cinfo, err := os.Lstat(candDir); err != nil || cinfo.Mode()&os.ModeSymlink != 0 || !cinfo.IsDir() {
			unlockAndClose(f)
			continue
		}
		if err := removeFn(candDir, f); err != nil && !errors.Is(err, fs.ErrNotExist) && errOut != nil {
			fmt.Fprintf(errOut, "picrunch: sweep %s: %v\n", candDir, err)
		}
	}
}

func atomicCommit(tmpFile, destFile string) error {
	return atomicCommitWith(tmpFile, destFile, os.Rename)
}

// atomicCommitWith moves tmpFile onto destFile via atomic rename. On the same
// filesystem a rename failure returns immediately, leaving any existing
// destFile untouched. Only an explicit cross-device rename error falls back to
// staging a temp file inside filepath.Dir(destFile) and renaming it into place.
func atomicCommitWith(tmpFile, destFile string, renameFn func(oldpath, newpath string) error) error {
	destDir := filepath.Dir(destFile)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return err
	}
	err := renameFn(tmpFile, destFile)
	if err == nil {
		return nil
	}
	if !isCrossDeviceErr(err) {
		return err
	}
	return atomicCopyThenRename(tmpFile, destFile, renameFn)
}

func atomicCopyThenRename(src, dest string, renameFn func(oldpath, newpath string) error) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	perm := fs.FileMode(0o644)
	if st, err := in.Stat(); err == nil {
		perm = st.Mode().Perm()
	}

	tmp, err := os.CreateTemp(filepath.Dir(dest), ".picrunch-tmp-*")
	if err != nil {
		return err
	}
	staged := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(staged)
		}
	}()

	if _, err := io.Copy(tmp, in); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := renameFn(staged, dest); err != nil {
		return err
	}
	cleanup = false
	_ = in.Close()
	_ = os.Remove(src)
	return nil
}
