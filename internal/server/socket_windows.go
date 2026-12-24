// SPDX-License-Identifier: Apache-2.0

//go:build windows

package server

import "io/fs"

// restrictSocket does nothing on Windows: the socket file inherits the
// directory's private access list.
func restrictSocket(string) error { return nil }

// isSocketFile reports whether info may be a socket. Windows reports an
// AF_UNIX socket file as a reparse point, which Go has shown as different
// modes across releases, so anything that is not a directory counts; the
// dial before removal is what protects a live socket.
func isSocketFile(info fs.FileInfo) bool { return !info.IsDir() }

// dirGuard says how the local socket's directory is kept private on this
// system.
const dirGuard = "a protected access list granting the server's user alone"
