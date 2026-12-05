// SPDX-License-Identifier: Apache-2.0

//go:build unix

package tui

import (
	"os"
	"syscall"
)

// ownedByCaller says the file belongs to the user running the program, so a
// sweep of a temporary directory shared with other users, or run by a user
// with privilege, never removes what is another user's.
func ownedByCaller(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(st.Uid) == int64(os.Getuid())
}
