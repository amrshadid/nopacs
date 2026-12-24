// SPDX-License-Identifier: Apache-2.0

//go:build windows

package incoming

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// syncDirectory flushes the directory dir below root, as far as Windows
// lets a program that is not an administrator: through a handle opened for
// writing with FILE_FLAG_BACKUP_SEMANTICS, the one way to open a directory
// so that FlushFileBuffers takes it (the os package opens a directory for
// reading, and FlushFileBuffers refuses such a handle). Microsoft does not
// document that the flush makes a name made in the directory durable, so it
// is best effort: PostgreSQL, in durable_rename (fd.c), opens the directory
// for reading there and ignores the error, and this goes one step further
// with the same promise. A handle refused for its access (a service
// account without the right), or a file system that cannot flush a
// directory, is not an error: the landing goes on, and the refusal is
// logged once, since every later flush would be refused the same way. Any
// other failure is returned and the file is not acknowledged. A file whose
// rename a power loss undid is found at start under its first name and
// kept, never removed (the package documentation).
func syncDirectory(root *os.Root, dir string) error {
	path, err := extendedPath(filepath.Join(root.Name(), filepath.FromSlash(dir)))
	if err != nil {
		return err
	}
	return flushDirectory(path, syscall.FlushFileBuffers)
}

// extendedPath makes path absolute and gives it the \\?\ prefix (\\?\UNC\
// for a share), as the os package does to a long path, so CreateFile takes
// a path past MAX_PATH (260 characters) that the os package itself made and
// opened; without it the directory of a deep incoming area could not be
// opened for its flush. A path that already has the prefix is kept.
func extendedPath(path string) (string, error) {
	if strings.HasPrefix(path, `\\?\`) {
		return path, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(abs, `\\`) {
		return `\\?\UNC\` + abs[2:], nil
	}
	return `\\?\` + abs, nil
}

// syncLanded flushes the landed file name below root under its new name, as
// PostgreSQL flushes a file again after its rename (durable_rename in
// fd.c): a rename on Windows has no flag that writes it through, and the
// flush of the file under the name it now has is the one more thing a
// program can ask for. A refusal of its access is ignored as
// syncDirectory's is. A virus scanner or an indexer that holds the new name
// open without sharing it refuses the open for a moment
// (ERROR_SHARING_VIOLATION), so the open is tried a few times, over about a
// tenth of a second, before the landing fails.
func syncLanded(root *os.Root, name string) error {
	f, err := openSharing(func() (*os.File, error) { return root.OpenFile(name, os.O_WRONLY, 0) })
	if err != nil {
		if refusedFlush(err) {
			flushRefused()
			return nil
		}
		return err
	}
	serr := f.Sync()
	if refusedFlush(serr) {
		flushRefused()
		serr = nil
	}
	return errors.Join(serr, f.Close())
}

// sharingTries and sharingWait bound openSharing: five tries 25 ms apart,
// about a tenth of a second, the time a scanner holds a new file.
const (
	sharingTries = 5
	sharingWait  = 25 * time.Millisecond
)

// errorSharingViolation is ERROR_SHARING_VIOLATION, which package syscall
// does not name.
const errorSharingViolation syscall.Errno = 32

// openSharing calls open until it is not refused for another program's hold
// on the file, at most sharingTries times, and returns its last answer.
func openSharing(open func() (*os.File, error)) (*os.File, error) {
	for try := 1; ; try++ {
		f, err := open()
		if !errors.Is(err, errorSharingViolation) || try == sharingTries {
			return f, err
		}
		time.Sleep(sharingWait)
	}
}

// flushDirectory opens the directory at path and calls flush on its handle.
// The path is the root's own joined with a directory this package made and
// checked; it is opened by name, not through the os.Root, since the os
// package has no way to open a directory for writing. The handle is used
// for the flush alone, which writes nothing a caller gave, so a name an
// outside program swapped for a link reaches nothing it could change.
func flushDirectory(path string, flush func(syscall.Handle) error) error {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	h, err := syscall.CreateFile(name, syscall.GENERIC_WRITE,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		if refusedFlush(err) {
			flushRefused()
			return nil
		}
		return &os.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	if err := flush(h); err != nil {
		if refusedFlush(err) {
			flushRefused()
			return nil
		}
		return &os.PathError{Op: "sync", Path: path, Err: err}
	}
	return nil
}

// errorInvalidFunction is ERROR_INVALID_FUNCTION, which package syscall
// does not name: the answer of a file system that cannot do what was asked,
// such as flushing a directory.
const errorInvalidFunction syscall.Errno = 1

// refusedFlush reports whether err is Windows refusing a flush for what the
// process may do or what the file system can do, not a failure of the disk.
func refusedFlush(err error) bool {
	return errors.Is(err, syscall.ERROR_ACCESS_DENIED) || errors.Is(err, errorInvalidFunction)
}

// refusedOnce logs the first refused flush of the process.
var refusedOnce sync.Once

// flushRefused logs, once, that the incoming area's flushes are refused.
func flushRefused() {
	refusedOnce.Do(func() {
		slog.Warn("Windows refuses to flush the incoming area's directories for this account or file system; " +
			"a file acknowledged just before a power loss may be lost with it")
	})
}

// openNonblock is nothing on Windows, where a name in a directory cannot be
// a FIFO that blocks its open.
const openNonblock = 0
