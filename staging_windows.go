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

const lockShareMode = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE

func createStagingLock(dir string, lockFn func(*os.File) error) (*os.File, error) {
	// Create and lock under a temporary name with FILE_SHARE_DELETE, then
	// rename onto .lock so a concurrent sweeper never observes an unlocked .lock.
	initPath := filepath.Join(dir, ".lock.init")
	lockPath := filepath.Join(dir, stagingLockName)
	p, err := windows.UTF16PtrFromString(initPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE,
		lockShareMode,
		nil,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(h), initPath)
	if err := lockFn(f); err != nil {
		_ = f.Close()
		_ = os.Remove(initPath)
		return nil, err
	}
	if err := os.Rename(initPath, lockPath); err != nil {
		unlockAndClose(f)
		_ = os.Remove(initPath)
		return nil, err
	}
	return f, nil
}

func openLockNoFollow(lockPath string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(lockPath)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE|windows.DELETE,
		lockShareMode,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return nil, err
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		_ = windows.CloseHandle(h)
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != 0 {
		_ = windows.CloseHandle(h)
		return nil, errors.New("lock path is not a regular file")
	}
	return os.NewFile(uintptr(h), lockPath), nil
}

func unlockAndClose(f *os.File) {
	if f == nil {
		return
	}
	var ov windows.Overlapped
	_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
	_ = f.Close()
}

func removeLockedFile(path string, lockFile *os.File) error {
	unlockAndClose(lockFile)
	return os.Remove(path)
}

func removeLockedDir(dir string, lockFile *os.File) error {
	if lockFile == nil {
		return os.RemoveAll(dir)
	}
	// Remove sibling entries while holding the exclusive lock, then mark .lock
	// delete-pending before closing the handle so no concurrent sweeper can
	// re-open .lock between unlock and directory removal.
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.Name() == stagingLockName {
				continue
			}
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
	_ = os.Remove(filepath.Join(dir, stagingLockName))
	unlockAndClose(lockFile)
	return os.RemoveAll(dir)
}
