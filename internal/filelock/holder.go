// SPDX-License-Identifier: Apache-2.0

package filelock

import (
	"bytes"
	"os"
	"strconv"
)

// maxHolder bounds what is read of a lock file to name its holder: a
// process id is a few bytes.
const maxHolder = 64

// Mark writes this process's id into a lock file Take returned, so a
// process refused the lock can name the one that holds it. The id only
// names; it decides nothing, and a failure to write it is not an error of
// the lock.
func Mark(f *os.File) {
	if err := f.Truncate(0); err == nil {
		_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	}
}

// Holder returns the process id written in a lock file by Mark, or "" when
// it cannot be read or is not a number. The holder's lock still lets
// others read the file (Take).
func Holder(path string) string {
	f, err := os.Open(path) //nolint:gosec // G304: a lock file the caller names, read to name its holder.
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, maxHolder)
	n, _ := f.Read(buf)
	s := string(bytes.TrimSpace(buf[:n]))
	if _, err := strconv.ParseUint(s, 10, 32); err != nil {
		return ""
	}
	return s
}
