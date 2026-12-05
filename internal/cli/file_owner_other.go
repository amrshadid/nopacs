// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package cli

import "os"

// ownedByCaller is true where files carry no user id this program reads: the
// directory that holds the contexts is the person's own (its access list is
// checked when it is used).
func ownedByCaller(os.FileInfo) bool { return true }
