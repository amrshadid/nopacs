// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
)

// FileConfig is a log file NoPACs writes and rotates itself, so a person who
// runs the server on their own computer needs no helper to keep it bounded.
type FileConfig struct {
	// Path is the file. Its folder is made with mode 0700 when it does not
	// exist.
	Path string
	// MaxBytes is the size at which the file is rotated; it must be positive.
	MaxBytes int64
	// Keep is how many rotated files (Path.1 to Path.Keep, the newest first)
	// are kept; the oldest is removed. Zero keeps none.
	Keep int
}

// rotatingFile appends lines to a file and, when the next line would take it
// past its bound, renames it and starts a new one. Only a queue's goroutine
// writes to it, so it needs no lock.
type rotatingFile struct {
	cfg  FileConfig
	f    *os.File
	size int64

	// seams holds what a test replaces.
	seams struct {
		// beforeReopen runs after the renames of a rotation, before the new
		// file is opened.
		beforeReopen func()
	}
}

// logFileMode is the mode of the log and of every rotated file: a log may
// quote the archive's identifiers, so only the owner reads it
// (OWASP Logging Cheat Sheet: protect log files).
const (
	logFileMode = 0o600
	logDirMode  = 0o700
)

// openRotating opens the file for appending and refuses one that other users
// can read.
func openRotating(cfg FileConfig) (*rotatingFile, error) {
	if cfg.Path == "" {
		return nil, errors.New("the log file has no path")
	}
	if cfg.MaxBytes <= 0 {
		return nil, errors.New("the log file's size bound must be positive")
	}
	if cfg.Keep < 0 {
		return nil, errors.New("the number of rotated log files to keep cannot be negative")
	}
	if err := checkLogFile(cfg.Path); err != nil {
		return nil, err
	}
	dir := filepath.Dir(cfg.Path)
	if err := os.MkdirAll(dir, logDirMode); err != nil {
		return nil, fmt.Errorf("make the log file's folder: %w", err)
	}
	if err := checkLogDir(dir); err != nil {
		return nil, err
	}
	for i := 1; i <= cfg.Keep; i++ {
		if err := checkLogFile(numbered(cfg.Path, i)); err != nil {
			return nil, err
		}
	}
	r := &rotatingFile{cfg: cfg}
	if err := r.open(); err != nil {
		return nil, err
	}
	return r, nil
}

// checkLogDir refuses a folder that group or others can write, where one
// could replace the log with a file or a link of their own, or that another
// user owns, saying how to fix it. Windows has neither mode bits nor user
// ids in this form, so nothing is checked there.
func checkLogDir(dir string) error {
	st, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("look at the log file's folder %s: %w", dir, err)
	}
	if !st.IsDir() {
		return fmt.Errorf("the log file's folder %s is not a folder", dir)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if st.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("the log file's folder %s can be written by other users (mode %04o); restrict it first with: chmod 700 %s", dir, st.Mode().Perm(), dir)
	}
	if uid, other := ownedByAnother(st); other {
		return fmt.Errorf("the log file's folder %s is owned by another user (id %d); give it to the user that runs the server with: chown $(id -un) %s", dir, uid, dir)
	}
	return nil
}

// checkLogFile refuses an existing log file that is not a plain file or that
// group or others can read or write, or that another user owns, saying how
// to fix it. A file that does not exist passes.
func checkLogFile(path string) error {
	st, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("look at the log file %s: %w", path, err)
	}
	return checkLogInfo(path, st)
}

// checkLogInfo applies the rules of checkLogFile to what a file's status
// says; it is also applied to the opened file, so a file swapped in between
// the look and the open is caught.
func checkLogInfo(path string, st fs.FileInfo) error {
	if !st.Mode().IsRegular() {
		return fmt.Errorf("the log file %s is not a plain file (a link or a device is never written to)", path)
	}
	if runtime.GOOS == "windows" {
		return nil
	}
	if st.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("the log file %s can be read by other users (mode %04o); restrict it first with: chmod 600 %s", path, st.Mode().Perm(), path)
	}
	if uid, other := ownedByAnother(st); other {
		return fmt.Errorf("the log file %s is owned by another user (id %d); give it to the user that runs the server with: chown $(id -un) %s", path, uid, path)
	}
	return nil
}

// open opens the file, refusing it when it is not as checkLogInfo requires,
// and reads its size. It runs again after each rotation, so a file another
// user planted in the place of the one just renamed is never written to; the
// line is then lost and counted, and the next line tries again. O_NOFOLLOW
// refuses a link at the path.
func (r *rotatingFile) open() error {
	f, err := os.OpenFile(r.cfg.Path, os.O_WRONLY|os.O_CREATE|os.O_APPEND|noFollow, logFileMode) //nolint:gosec // G304: the path is the operator's own setting.
	if err != nil {
		return fmt.Errorf("open the log file: %w", err)
	}
	st, err := f.Stat()
	if err == nil {
		err = checkLogInfo(r.cfg.Path, st)
	}
	if err != nil {
		_ = f.Close()
		return err
	}
	r.f, r.size = f, st.Size()
	return nil
}

// write appends a line, rotating first when the line would pass the bound.
// A file that holds nothing yet is never rotated, so a line longer than the
// bound is still written.
func (r *rotatingFile) write(it item) error {
	if r.f == nil {
		if err := r.open(); err != nil {
			return err
		}
	}
	if r.size > 0 && r.size+int64(len(it.line)) > r.cfg.MaxBytes {
		if err := r.rotate(); err != nil {
			return err
		}
	}
	n, err := r.f.Write(it.line)
	r.size += int64(n)
	return err
}

// rotate closes the file, shifts Path.1 to Path.2 and so on (the oldest one,
// Path.Keep, goes), renames the file to Path.1 and opens a new one. The file
// is closed before it is renamed because Windows refuses to rename an open
// file.
func (r *rotatingFile) rotate() error {
	closeErr := r.f.Close()
	r.f = nil
	if closeErr != nil {
		return fmt.Errorf("close the log file to rotate it: %w", closeErr)
	}
	path := r.cfg.Path
	if r.cfg.Keep == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove the full log file: %w", err)
		}
		return r.open()
	}
	if err := os.Remove(numbered(path, r.cfg.Keep)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove the oldest log file: %w", err)
	}
	for i := r.cfg.Keep - 1; i >= 1; i-- {
		if err := os.Rename(numbered(path, i), numbered(path, i+1)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("rotate the log files: %w", err)
		}
	}
	if err := os.Rename(path, numbered(path, 1)); err != nil {
		return fmt.Errorf("rotate the log file: %w", err)
	}
	if r.seams.beforeReopen != nil {
		r.seams.beforeReopen()
	}
	return r.open()
}

// numbered returns the name of the n-th rotated file.
func numbered(path string, n int) string { return path + "." + strconv.Itoa(n) }

// close closes the file.
func (r *rotatingFile) close() error {
	if r.f == nil {
		return nil
	}
	err := r.f.Close()
	r.f = nil
	return err
}
