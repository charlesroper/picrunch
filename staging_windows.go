//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func isCrossDeviceErr(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SAME_DEVICE)
}

func crossDeviceErr() error {
	return windows.ERROR_NOT_SAME_DEVICE
}

func tryLockExclusive(f *os.File) error {
	var ov windows.Overlapped
	err := windows.LockFileEx(
		windows.Handle(f.Fd()),
		windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY,
		0, 1, 0, &ov,
	)
	if err == nil {
		return nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errLockBusy
	}
	if errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_FUNCTION) {
		return errLockUnsupported
	}
	return err
}

func createStagingLock(dir string, lockFn func(*os.File) error) (*os.File, error) {
	lockPath := filepath.Join(dir, stagingLockName)
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lockFn(f); err != nil {
		_ = f.Close()
		_ = os.Remove(lockPath)
		return nil, err
	}
	return f, nil
}

func openLockNoFollow(lockPath string) (*os.File, error) {
	// Callers verify via os.Lstat that lockPath is a regular file (not a
	// symlink/reparse point) before opening.
	return os.OpenFile(lockPath, os.O_RDWR, 0)
}

func unlockAndClose(f *os.File) {
	if f == nil {
		return
	}
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
	_ = f.Close()
}

func removeLockedDir(dir string, lockFile *os.File) error {
	// Windows cannot remove a directory while a file handle inside it is open.
	unlockAndClose(lockFile)
	return os.RemoveAll(dir)
}
