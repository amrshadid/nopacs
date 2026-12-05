// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package filelock

import (
	"errors"
	"os"
	"syscall"
)

// Take opens path (making it, mode 0600) and takes an exclusive flock(2)
// on it without waiting. It reports held when another process has it. A
// flock belongs to the open file and ends when the process does, so a
// killed process leaves no lock behind. flock on a network file system may
// not lock across machines; what it guards must be on a local disk.
func Take(path string) (f *os.File, held bool, err error) {
	f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // G304: the caller's own lock file.
	if err != nil {
		return nil, false, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, true, nil
		}
		return nil, false, err
	}
	return f, false, nil
}

// Release drops the lock by closing the file, which ends the flock.
func Release(f *os.File) error { return f.Close() }
