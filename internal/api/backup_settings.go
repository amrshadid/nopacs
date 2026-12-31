// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
)

// checkBackupPlace applies the rules that hold the settings of the scheduled
// backups together, for a change of one of them or of the roots their
// directory must lie apart from, value being what would apply after it: a
// backup is scheduled only once there is a directory or a bucket for it, never
// both, the directory is not taken away while one is, and it lies apart from
// every storage and import root and from the server's own directories
// (place.CheckBackupDirectory); a change of the roots asks only the last, not
// whether the backup disk is there now (place.CheckBackupApart). The caller
// holds core.places for writing, so none of the others changes meanwhile. The
// server checks the directory again before each backup.
func (c *core) checkBackupPlace(ctx context.Context, name, value string) error {
	v := c.values()
	switch name {
	case settings.BackupInterval:
		dir, err := v.BackupDirectory(ctx)
		if err != nil {
			return err
		}
		if value == "0" || dir != "" {
			return nil
		}
		b, err := c.backupBucket(ctx)
		if err != nil {
			return err
		}
		if b == nil {
			return precondition(settings.BackupDirectory + " names no directory and no backup bucket is set: set one of them before a backup is scheduled")
		}
		return nil
	case settings.BackupDirectory, settings.StorageDirectoryRoots, settings.ImportRoots:
	default:
		return nil
	}
	dir, err := v.BackupDirectory(ctx)
	if name == settings.BackupDirectory {
		dir, err = value, nil
	}
	if err != nil {
		return err
	}
	var bucket *master.BackupBucket
	if name == settings.BackupDirectory {
		if bucket, err = c.backupBucket(ctx); err != nil {
			return err
		}
	}
	if dir == "" {
		if name != settings.BackupDirectory || bucket != nil {
			return nil
		}
		days, err := v.BackupInterval(ctx)
		if err != nil {
			return err
		}
		if days != 0 {
			return precondition("backups are scheduled into this directory: set " + settings.BackupInterval + " to 0 before it is taken away")
		}
		return nil
	}
	if bucket != nil {
		return precondition("backups go to the backup bucket, and an installation has one place for them: remove the bucket before a directory is set")
	}
	storage, err := v.DirectoryRoots(ctx)
	if name == settings.StorageDirectoryRoots {
		storage, err = settings.ParseDirectoryRoots(value)
	}
	if err != nil {
		return err
	}
	imports, err := v.ImportRoots(ctx)
	if name == settings.ImportRoots {
		imports, err = settings.ParseImportRoots(value)
	}
	if err != nil {
		return err
	}
	check := place.CheckBackupDirectory
	if name != settings.BackupDirectory {
		check = place.CheckBackupApart
	}
	err = check(dir, storage, imports, c.importGuarded)
	switch {
	case err == nil:
		return nil
	case name != settings.BackupDirectory && fault.KindOf(err) == fault.Precondition:
		return fault.Wrap(fault.Precondition, err, "the directory "+settings.BackupDirectory+" names "+fault.Message(err))
	case fault.KindOf(err) == fault.Invalid:
		return invalid("setting.value", fault.Message(err))
	}
	return fault.Wrap(fault.KindOf(err), err, "setting.value: "+fault.Message(err))
}
