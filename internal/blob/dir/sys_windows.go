// SPDX-License-Identifier: Apache-2.0

//go:build windows

package dir

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// syncDirectory flushes the directory dir below root, as far as Windows
// lets a program that is not an administrator: through a handle opened for
// writing with FILE_FLAG_BACKUP_SEMANTICS, the one way to open a directory
// so that FlushFileBuffers takes it (the os package opens a directory for
// reading, and FlushFileBuffers refuses such a handle). NTFS journals its
// changes of names, so a rename is done or not after a crash, never half
// done; Microsoft does not document that the flush makes the last one
// durable, so it is best effort: PostgreSQL, in durable_rename (fd.c),
// opens the directory for reading there and ignores the error, and this
// goes one step further with the same promise. A handle refused for its
// access (a service account without the right), or a file system that
// cannot flush a directory, is not an error, and is logged once, since
// every later flush would be refused the same way; any other failure is
// returned. What is still not promised is that the last rename before a
// power loss survives it, the gap against Unix, where the directory's fsync
// promises it.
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
// opened; without it the directory of a deep key could not be opened for
// its flush. A path that already has the prefix is kept.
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

// flushDirectory opens the directory at path and calls flush on its handle.
// The path is the root's own joined with a directory of a key the store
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
		return &fs.PathError{Op: "open", Path: path, Err: err}
	}
	defer func() { _ = syscall.CloseHandle(h) }()
	if err := flush(h); err != nil {
		if refusedFlush(err) {
			flushRefused()
			return nil
		}
		return &fs.PathError{Op: "sync", Path: path, Err: err}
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

// flushRefused logs, once, that the directory storage's flushes are
// refused.
func flushRefused() {
	refusedOnce.Do(func() {
		slog.Warn("Windows refuses to flush a directory storage's directories for this account or file system; " +
			"an object written just before a power loss may be lost with it")
	})
}

// errorHandleDiskFull and errorDiskFull are ERROR_HANDLE_DISK_FULL and
// ERROR_DISK_FULL, which package syscall does not name.
const (
	errorHandleDiskFull syscall.Errno = 39
	errorDiskFull       syscall.Errno = 112
)

// isFull reports whether err says the volume has no space left.
func isFull(err error) bool {
	return errors.Is(err, errorDiskFull) || errors.Is(err, errorHandleDiskFull)
}

// errorSharingViolation is ERROR_SHARING_VIOLATION, which package syscall
// does not name.
const errorSharingViolation syscall.Errno = 32

// isBusy reports whether err is Windows saying another program holds the
// file open in a way that forbids the change: a virus scanner or an indexer
// does that for moments at a time, and a second try usually succeeds. Go
// opens files with FILE_SHARE_DELETE and renames with POSIX semantics, so
// nopacs' own readers never cause it.
func isBusy(err error) bool {
	return errors.Is(err, errorSharingViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}

// sameFileSystem cannot tell on Windows: the volume a file is on is not in
// what os.Lstat returns there, so Open does not compare the temporary
// directory's volume with the root's. A temporary directory that is a
// mount point or a junction is still refused, since Go reports it as a
// link or an irregular file and not as a plain directory. What is left
// unchecked, a volume mounted below the root, makes a Put into it fail at
// its rename with ERROR_NOT_SAME_DEVICE, which Put reports as such.
func sameFileSystem(fs.FileInfo, fs.FileInfo) (same, known bool) { return false, false }

// errorNotSameDevice is ERROR_NOT_SAME_DEVICE, which package syscall does
// not name.
const errorNotSameDevice syscall.Errno = 17

// isCrossDevice reports whether err is a rename refused because it would
// cross volumes.
func isCrossDevice(err error) bool { return errors.Is(err, errorNotSameDevice) }

// openNonblock is nothing on Windows, where a name in a directory cannot be
// a FIFO that blocks its open.
const openNonblock = 0

// isUnsupported is always false on Windows, where a flush the file system
// cannot do is ignored by syncDirectory itself.
func isUnsupported(error) bool { return false }

// isVanished is false on Windows, where a removed directory is reported as
// not found.
func isVanished(error) bool { return false }
