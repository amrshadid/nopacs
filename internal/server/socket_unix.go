// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package server

import (
	"io/fs"
	"os"

	"github.com/amrshadid/nopacs/internal/fault"
)

// restrictSocket makes the socket file readable and writable by its owner
// only. Linux checks write permission on the socket file at connect
// (unix(7)); other systems may not, which is why the directory is the
// guard everywhere.
func restrictSocket(path string) error {
	if err := os.Chmod(path, 0o600); err != nil {
		return fault.Wrap(fault.Internal, err, "server: cannot set the mode of the local socket "+path)
	}
	return nil
}

// isSocketFile reports whether info is a socket.
func isSocketFile(info fs.FileInfo) bool { return info.Mode()&fs.ModeSocket != 0 }

// dirGuard says how the local socket's directory is kept private on this
// system.
const dirGuard = "mode 0700, owned by the server's user"
