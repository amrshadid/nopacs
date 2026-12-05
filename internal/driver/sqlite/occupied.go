// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"errors"
	"io/fs"
	"os"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TenantOccupied reports whether path already holds a tenant's database: a
// regular file that is not empty, or a -wal file beside it, which holds
// committed changes the main file may not have yet (sqlite.org/wal.html).
// An empty file is not a database: SQLite makes its header on the first
// write, so opening it changes nothing that was there. Anything at path that
// is not a regular file (a link, a directory) is left to OpenTenant, which
// refuses it as Invalid. Removing a tenant leaves its file where it was, so
// a tenant created later under the same name asks this first and is refused
// rather than given the removed tenant's catalog, storages and settings. It
// also reports whether anything at all was at path (existed), which
// DiscardTenant needs: what was there before a creation is not the
// creation's to remove. A path that cannot be looked at is Unavailable.
func TenantOccupied(path string) (occupied, existed bool, err error) {
	fi, err := os.Lstat(path)
	switch {
	case err == nil:
		existed = true
		if fi.Mode().IsRegular() && fi.Size() > 0 {
			return true, true, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return false, false, lookFailed(err)
	}
	if _, err := os.Lstat(path + "-wal"); err == nil {
		return true, existed, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, false, lookFailed(err)
	}
	return false, existed, nil
}

// DiscardTenant removes the database file at path with its -wal and -shm
// files, for a creation that failed after opening it: opening writes the
// file's header before the database is checked and migrated, so a failure
// after it would leave a file that refuses every later creation of the
// name. existed is TenantOccupied's answer before the creation began. Only
// a file the creation made is removed: when anything was at path before (an
// empty file, an operator's link, a directory), or what is there now is not
// a regular file, nothing is removed and the answer is Precondition, since
// os.Remove would take away a link or a file that was never the creation's.
// A path where nothing is now has nothing to remove.
func DiscardTenant(path string, existed bool) error {
	if existed {
		return fault.New(fault.Precondition, "the tenant's database file was there before the creation; it is left in place")
	}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return lookFailed(err)
	case !fi.Mode().IsRegular():
		return fault.New(fault.Precondition, "the tenant's database path is not a regular file; it is left in place")
	}
	for _, suffix := range []string{"-wal", "-shm", ""} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return lookFailed(err)
		}
	}
	return nil
}

// lookFailed is the error of a tenant's file that cannot be looked at or
// removed: the system's reason (permission denied, an I/O error), which is
// what an operator acts on, without the path, which no failure of a tenant's
// database carries (the registry builds reasons and log lines from it).
func lookFailed(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return fault.Wrap(fault.Unavailable, pathErr.Err, "the tenant's database file cannot be looked at or removed: "+pathErr.Err.Error())
	}
	return fault.New(fault.Unavailable, "the tenant's database file cannot be looked at or removed")
}
