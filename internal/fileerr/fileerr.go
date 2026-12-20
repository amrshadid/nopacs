// SPDX-License-Identifier: Apache-2.0

// Package fileerr words why a file or directory could not be opened or
// read, for a message a person acts on. In a container the process runs as
// a user of the image (often a number with no name, such as 65532), not as
// the person who copied the file in, so "cannot be opened" alone leaves
// them guessing: the message says as which user, and the system's own
// reason.
package fileerr

import (
	"errors"
	"io/fs"
	"os"
	"strconv"
)

// Why returns the end of a message about a path that could not be opened,
// read or checked, to follow "cannot be opened" or its like: " by user
// 65532: permission denied" when the system refused this process, ": " and
// the system's reason (such as "is a directory") for another failure on a
// path, and "" for an error that is not about a path. Only the system's
// short reason is used, never the error's whole text, which repeats the
// path and the operation.
func Why(err error) string {
	var pe *fs.PathError
	if !errors.As(err, &pe) {
		return ""
	}
	if errors.Is(err, fs.ErrPermission) {
		return User() + ": " + pe.Err.Error()
	}
	return ": " + pe.Err.Error()
}

// User returns " by user N", N the process's effective user id, or " by
// this process" on a system without user ids (Windows).
func User() string {
	if id := os.Geteuid(); id >= 0 {
		return " by user " + strconv.Itoa(id)
	}
	return " by this process"
}
