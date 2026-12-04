// SPDX-License-Identifier: Apache-2.0

//go:build !unix

package registry

// peakRSS is not read on systems without getrusage.
func peakRSS() int64 { return -1 }
