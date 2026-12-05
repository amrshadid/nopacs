// SPDX-License-Identifier: Apache-2.0

// Package filelock takes an operating system lock on a file for the life of
// a process, so a second process that would write the same files is
// refused instead of overwriting the first one's: flock(2) on Linux and
// macOS, an open that shares only reading on Windows. The system drops the
// lock when the process ends, however it ends, so it is never left stale.
// The server takes it on its data directory, and the MCP gateway on its
// table of approvals.
package filelock
