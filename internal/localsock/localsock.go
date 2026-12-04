// SPDX-License-Identifier: Apache-2.0

// Package localsock holds the one rule about the path of the server's local
// socket that the server, its init command and the command line all apply,
// so each says the same thing about a data directory whose path is too long.
package localsock

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
)

// MaxPathLength is the longest socket path every system accepts: sun_path
// holds 104 bytes on macOS and 108 on Linux, with the terminating NUL. A
// longer path fails on listen or connect with "invalid argument", which
// names no cause, so it is refused first.
const MaxPathLength = 103

// CheckPath returns an Invalid error, in words that name the cause and the
// remedy, unless path fits in a socket address.
func CheckPath(path string) error {
	if len(path) <= MaxPathLength {
		return nil
	}
	return fault.New(fault.Invalid, "the local socket's path "+path+" is "+strconv.Itoa(len(path))+" bytes, longer than the "+
		strconv.Itoa(MaxPathLength)+" a system accepts; use a data directory with a shorter path")
}
