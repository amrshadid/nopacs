// SPDX-License-Identifier: Apache-2.0

//go:build unix

package pack

import (
	"os"
	"syscall"
)

// diskBytes returns the bytes a file occupies on disk, which for a sparse
// file is less than its length.
func diskBytes(fi os.FileInfo) (int64, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return st.Blocks * 512, true
}
