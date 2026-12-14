// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package pack

import "os"

// diskBytes reports that the disk use of a file is not known here.
func diskBytes(os.FileInfo) (int64, bool) { return 0, false }
