//go:build unix

package main

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func isCrossDeviceErr(err error) bool {
	return errors.Is(err, unix.EXDEV)
}

func crossDeviceErr() error {
	return unix.EXDEV
}

func tryLockExclusive(f *os.File) error {
	for {
		err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return nil
		}
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if errors.Is(err, unix.EWOULDBLOCK) || errors.Is(err, unix.EAGAIN) {
			return errLockBusy
		}
		if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOLCK) {
			return errLockUnsupported
		}
		return err
	}
}

func createStagingLock(dir string, lockFn func(*os.File) error) (*os.File, error) {
	// Lock under a temporary name first and rename onto .lock so a concurrent
	// sweeper never observes an unlocked .lock marker.
	initPath := filepath.Join(dir, ".lock.init")
	lockPath := filepath.Join(dir, stagingLockName)
	f, err := os.OpenFile(initPath, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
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
	return os.OpenFile(lockPath, os.O_RDWR|unix.O_NOFOLLOW, 0)
}

func unlockAndClose(f *os.File) {
	if f == nil {
		return
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	_ = f.Close()
}

func removeLockedFile(path string, lockFile *os.File) error {
	err := os.Remove(path)
	unlockAndClose(lockFile)
	return err
}

func removeLockedDir(dir string, lockFile *os.File) error {
	// Keep the lock held while removing the directory so a concurrent sweeper
	// cannot race with cleanup. Retry once after closing if an NFS silly-rename
	// left the directory temporarily non-empty while lockFile was open.
	err := os.RemoveAll(dir)
	unlockAndClose(lockFile)
	if err != nil {
		err = os.RemoveAll(dir)
	}
	return err
}
