// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin && !windows

package filelock

import (
	"errors"
	"os"
)

// Take refuses on a system no release targets: without a lock written
// for it, two processes could share what the lock guards.
func Take(string) (*os.File, bool, error) {
	return nil, false, errors.New("locking a file is not written for this system")
}

// Release closes f.
func Release(f *os.File) error { return f.Close() }
