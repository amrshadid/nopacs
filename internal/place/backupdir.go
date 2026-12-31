// SPDX-License-Identifier: Apache-2.0

package place

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
)

// CheckBackupDirectory applies the rules of backup.directory that need this
// server's file system, beside the rule of its text
// (settings.ParseBackupDirectory): the path is absolute on this server's
// system (Invalid), and, once every symbolic link in it is followed, it is
// not, does not contain and does not lie inside a storage root, an import
// root or one of the guarded directories (the server's data directory, its
// incoming area, the directory of the installation key file); and it is a
// directory, or one that can be made in a directory that is there
// (Precondition, as each depends on what is on the disk).
//
// A backup inside a storage root could be taken for a tenant's file, or a
// tenant's directory for a backup's; inside an import root it could be read
// by an import. Beside the key file it would lie with the one thing that
// opens it, on the disk whose loss it is kept for. A directory whose parent
// is missing is refused rather than made with it: it is most often a disk
// not mounted, and a backup on the disk below would be one nobody finds.
//
// The server checks this when the setting is changed and again before every
// backup, as a link or a mount can have changed since. No message holds a
// path: the directory is the installation's.
func CheckBackupDirectory(dir string, storage, imports settings.DirectoryRoots, guarded []string) error {
	mine, err := backupApart(dir, storage, imports, guarded)
	if err != nil {
		return err
	}
	return canHold(mine)
}

// CheckBackupApart is CheckBackupDirectory without asking whether the
// directory is there or can be made: what a change of the storage or import
// roots must keep. A backup disk that is not mounted now is no reason to
// refuse a new root.
func CheckBackupApart(dir string, storage, imports settings.DirectoryRoots, guarded []string) error {
	_, err := backupApart(dir, storage, imports, guarded)
	return err
}

// backupApart returns dir with its links followed, once it lies apart from
// every root and guarded directory.
func backupApart(dir string, storage, imports settings.DirectoryRoots, guarded []string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", fault.New(fault.Invalid, "is not a path that is absolute on this server's system")
	}
	mine, err := resolveLoose(dir)
	if err != nil {
		return "", fault.Wrap(fault.Precondition, pathless(err), "is a directory the server cannot examine, so where it leads cannot be known")
	}
	apart := func(p, what string) error {
		if p == "" || !filepath.IsAbs(p) {
			// A root whose path is not absolute here is never opened here.
			return nil
		}
		hit, err := touches(mine, p)
		if err != nil {
			return fault.Wrap(fault.Precondition, pathless(err), "lies beside "+what+", which the server cannot examine, so whether they lie apart cannot be known")
		}
		if hit {
			return fault.New(fault.Precondition, "is in one directory with "+what+", or one inside the other, once their symbolic links are followed on this server; backups are kept apart from what they are kept for")
		}
		return nil
	}
	for _, r := range storage {
		if err := apart(r.Path, "the storage root "+r.Name); err != nil {
			return "", err
		}
	}
	for _, r := range imports {
		if err := apart(r.Path, "the import root "+r.Name); err != nil {
			return "", err
		}
	}
	for _, g := range guarded {
		if err := apart(g, "the server's data directory, its incoming area or the directory of its key file"); err != nil {
			return "", err
		}
	}
	return mine, nil
}

// canHold refuses a path that is not a directory and could not be made one
// in its parent.
func canHold(dir string) error {
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		if info, err = os.Stat(filepath.Dir(dir)); errors.Is(err, fs.ErrNotExist) {
			return fault.New(fault.Precondition, "is not there on this server, and neither is the directory it would be made in: make it, or mount its disk, first")
		}
	}
	if err != nil {
		return fault.Wrap(fault.Precondition, pathless(err), "is a directory the server cannot examine")
	}
	if !info.IsDir() {
		return fault.New(fault.Precondition, "is not a directory on this server, or lies in what is not one")
	}
	return nil
}
