// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package tui

import "os"

// ownedByCaller is true: the temporary directory is the user's own, so what
// is in it is theirs.
func ownedByCaller(os.FileInfo) bool { return true }
