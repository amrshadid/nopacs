// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package obs

import (
	"io/fs"
	"os"
	"syscall"
)

// noFollow makes opening a link at the log file's path fail.
const noFollow = syscall.O_NOFOLLOW

// ownedByAnother reports whether the file or folder belongs to a user other
// than the one running, and the owner's id.
func ownedByAnother(st fs.FileInfo) (uid int, other bool) {
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return int(sys.Uid), int(sys.Uid) != os.Getuid()
}
