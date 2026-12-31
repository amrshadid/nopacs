// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strconv"

	"github.com/amrshadid/nopacs/internal/blob"
	blobdir "github.com/amrshadid/nopacs/internal/blob/dir"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
)

// backupTarget is where the installation's backups lie: its backup directory
// (directoryTarget) or its backup bucket (bucketTarget). It holds only what
// the two do differently. What a whole backup is, when one is begun, how a
// run left by a stop is judged and which old ones may be removed are the
// schedule's, once for both.
//
// A file is named by the name the installation gives (backupNames); no error
// holds a path, an address or a credential.
type backupTarget interface {
	backupReader

	// where names the target in a run's record: the directory's path, or the
	// bucket's URL. A backup recorded elsewhere is not this target's.
	where() string
	// staged is the directory a backup is written in, under a partial name,
	// and proven in before it is published.
	staged() *os.Root
	// disk describes staged's disk for the check of its room.
	disk() backupDisk
	// clean removes what a backup never finished left here, of this
	// installation alone. The caller knows none is being made.
	clean(ctx context.Context) error
	// unfinished returns nil when a backup whose file size answered as not
	// there is known never to have been whole, and an error when what is seen
	// does not tell.
	unfinished(file string) error
	// publish gives the file partial in staged, proven as proven says, its
	// final name, under which nothing may lie yet. When it returns nil the
	// backup is whole under that name and survives a crash; on an error
	// nothing is left under it, or the error says to remove it by hand, and
	// holds a leftBehind that says it alone.
	publish(ctx context.Context, partial, file string, proven provenBackup) error
	// remove removes the file.
	remove(ctx context.Context, file string) error
	// close lets go of it.
	close()
}

// leftBehind says that a backup that failed left a file or an object under its
// final name, which no later backup removes, and names it. It is in the chain
// of the error, so that a run recorded interrupted, which gives the stop as
// its reason and not the error, still tells a person what to remove.
type leftBehind string

// Error implements error.
func (l leftBehind) Error() string { return string(l) }

// failedLeaving is err, the failure of a backup, saying what it left and why
// that stays.
func failedLeaving(err, why error, left string) error {
	return fault.Wrap(fault.KindOf(err), errors.Join(err, why, leftBehind(left)), fault.Message(err)+"; "+left)
}

// backupReader reads what lies under a backup's name.
type backupReader interface {
	// size returns the size of the file. An error that is fs.ErrNotExist
	// means the target answered that nothing is there; one that is
	// fault.DataLoss that what is there is no file; any other that it could
	// not be told.
	size(ctx context.Context, file string) (int64, error)
	// read opens the file from its first byte.
	read(ctx context.Context, file string) (io.ReadCloser, error)
}

// backupDisk is the disk a backup is written on.
type backupDisk struct {
	// path is a directory on it.
	path string
	// name is what a message calls it, and advice what else to say when it is
	// full.
	name, advice string
}

// backupPlace is the target as the installation's configuration names it,
// not opened yet.
type backupPlace struct {
	// directory is backup.directory, when bucket is nil.
	directory string
	bucket    *master.BackupBucket
}

// where is backupTarget.where of the place.
func (p backupPlace) where() string {
	if p.bucket != nil {
		return p.bucket.Where()
	}
	return p.directory
}

// backupPlace returns where the installation's backups go now, or a
// Precondition when nowhere is set.
func (s *backupSchedule) backupPlace(ctx context.Context) (backupPlace, error) {
	b, err := s.master.BackupBucket(ctx)
	if err == nil {
		return backupPlace{bucket: &b}, nil
	}
	if fault.KindOf(err) != fault.NotFound {
		return backupPlace{}, err
	}
	path, err := s.values.BackupDirectory(ctx)
	if err != nil {
		return backupPlace{}, err
	}
	if path == "" {
		return backupPlace{}, fault.New(fault.Precondition, settings.BackupDirectory+" names no directory and no backup bucket is set, so there is nowhere to write a backup: "+
			"set one of them on the installation first; it needs no "+settings.BackupInterval)
	}
	return backupPlace{directory: path}, nil
}

// open opens the target at p, checked as it is now: the roots, the
// endpoints, a tenant's storages, a link or a mount can have changed since it
// was set.
func (s *backupSchedule) open(ctx context.Context, p backupPlace) (backupTarget, error) {
	if p.bucket != nil {
		if err := s.bucketApart(ctx, *p.bucket); err != nil {
			return nil, err
		}
		return s.openBucket(ctx, *p.bucket)
	}
	return s.openDirectory(ctx, p.directory)
}

// openRecorded opens the target run's record names, to look at what is
// there. A bucket that is no longer the one set is not opened: its
// credentials are gone with it.
func (s *backupSchedule) openRecorded(ctx context.Context, run master.BackupRun) (backupTarget, error) {
	where := run.Directory
	if !run.InBucket() {
		dir, err := os.OpenRoot(where)
		if err != nil {
			return nil, fault.Wrap(fault.Unavailable, err, "the backup directory cannot be opened"+whyFile(err))
		}
		return directoryTarget{dir: dir, path: where, names: s.names()}, nil
	}
	b, err := s.master.BackupBucket(ctx)
	if fault.KindOf(err) == fault.NotFound || (err == nil && b.Where() != where) {
		return nil, fault.New(fault.Unavailable, "the backup bucket it went to is not the one set now")
	}
	if err != nil {
		return nil, err
	}
	return s.openBucket(ctx, b)
}

// cleanStaging removes what a backup never finished left in the directory a
// backup for a bucket is made in, whether or not a bucket is still the target
// or answers: the file is as large as the archive's databases and on the
// server's own disk. It is called under busy, before a target is opened, and
// decides nothing about a run left by a stop, which is judged by its bucket.
// What it cannot remove is told, and stops no backup.
func (s *backupSchedule) cleanStaging() {
	if s.staging == "" {
		return
	}
	dir, err := os.OpenRoot(s.staging)
	if errors.Is(err, fs.ErrNotExist) {
		return
	}
	if err != nil {
		err = fault.Wrap(fault.Unavailable, err, "the directory cannot be opened"+whyFile(err))
	} else {
		err = s.names().removePartials(dir)
		_ = dir.Close()
	}
	if err != nil {
		s.log.Warn("backups: an unfinished backup's file could not be removed from the server's data directory; the next backup removes it", "reason", fault.Message(err))
	}
}

// checkRoom refuses to begin a backup on a disk with less free space than
// the last whole backup took and the reserve of storage.reserve: it would
// fill the disk, for whatever else is on it, and fail at its end. A disk
// whose space cannot be told is written to: the write says if it is full.
func (s *backupSchedule) checkRoom(ctx context.Context, disk backupDisk) error {
	reserve, err := s.values.Reserve(ctx)
	if err != nil {
		return err
	}
	last, _, err := s.master.ListBackupRuns(ctx, master.BackupRunFilter{State: master.BackupWhole}, master.Page{Limit: 1})
	if err != nil {
		return err
	}
	usage := s.usage
	if usage == nil {
		usage = diskUsage
	}
	u, err := usage(ctx, disk.path)
	if err != nil || !u.Known {
		return nil //nolint:nilerr // Space that is not known refuses nothing.
	}
	need := reserve.Of(u.Total)
	if len(last) > 0 {
		need += last[0].Size
	}
	if u.Free >= need {
		return nil
	}
	if len(last) == 0 {
		return fault.New(fault.Exhausted, disk.name+" has "+strconv.FormatInt(u.Free, 10)+" bytes free, and "+
			strconv.FormatInt(need, 10)+" must stay free, the reserve of "+settings.StorageReserve+", beside the backup, whose size is not known before the first: "+
			"free space there or give it a larger disk")
	}
	return fault.New(fault.Exhausted, disk.name+" has "+strconv.FormatInt(u.Free, 10)+" bytes free, and a backup needs "+
		strconv.FormatInt(need, 10)+", the size of the last whole one and the reserve of "+settings.StorageReserve+": free space there or give it a larger disk"+disk.advice)
}

// diskUsage reads the space of the disk the directory at path is on.
func diskUsage(ctx context.Context, path string) (blob.Usage, error) {
	st, err := blobdir.OpenForReading(path)
	if err != nil {
		return blob.Usage{}, err
	}
	defer func() { _ = st.Close() }()
	return st.Usage(ctx)
}

// directoryTarget is the backup directory. A backup is written beside the
// whole ones, so its name is given by a rename and nothing is copied.
type directoryTarget struct {
	dir  *os.Root
	path string
	// names are the installation's.
	names backupNames
}

// openDirectory returns the directory backups go to, checked as it is now.
// It is made, for its owner alone, when only it is missing.
func (s *backupSchedule) openDirectory(ctx context.Context, path string) (backupTarget, error) {
	storage, err := s.values.DirectoryRoots(ctx)
	if err != nil {
		return nil, err
	}
	imports, err := s.values.ImportRoots(ctx)
	if err != nil {
		return nil, err
	}
	if err := place.CheckBackupDirectory(path, storage, imports, s.guarded); err != nil {
		return nil, fault.Wrap(fault.Precondition, err, "the directory "+settings.BackupDirectory+" names "+fault.Message(err))
	}
	dir, err := madeDirectory(path, "the backup directory")
	if err != nil {
		return nil, err
	}
	return directoryTarget{dir: dir, path: path, names: s.names()}, nil
}

// madeDirectory opens the directory at path, which name names in an error,
// and makes it, for its owner alone, when only it is missing.
func madeDirectory(path, name string) (*os.Root, error) {
	if err := os.Mkdir(path, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, fault.Wrap(fault.Unavailable, err, name+" cannot be made"+whyFile(err))
	}
	dir, err := os.OpenRoot(path)
	if err != nil {
		return nil, fault.Wrap(fault.Unavailable, err, name+" cannot be opened"+whyFile(err))
	}
	return dir, nil
}

func (t directoryTarget) where() string    { return t.path }
func (t directoryTarget) staged() *os.Root { return t.dir }
func (t directoryTarget) close()           { _ = t.dir.Close() }

func (t directoryTarget) disk() backupDisk {
	return backupDisk{path: t.path, name: "the backup directory's disk",
		advice: "; " + settings.BackupKeep + " says how many backups are kept, and a lower one takes effect after the next whole backup"}
}

func (t directoryTarget) clean(context.Context) error { return t.names.removePartials(t.dir) }

func (t directoryTarget) size(_ context.Context, file string) (int64, error) {
	info, err := t.dir.Lstat(file)
	if err != nil {
		return 0, fault.Wrap(fault.Unavailable, err, "the backup's file cannot be read back"+whyFile(err))
	}
	if !info.Mode().IsRegular() {
		return 0, fault.New(fault.DataLoss, "what lies under the backup's name is not a file")
	}
	return info.Size(), nil
}

func (t directoryTarget) read(_ context.Context, file string) (io.ReadCloser, error) {
	f, err := t.dir.Open(file)
	if err != nil {
		return nil, fault.Wrap(fault.Unavailable, err, "the backup's file cannot be read back"+whyFile(err))
	}
	return f, nil
}

// unfinished asks for the partial file: with neither it nor the whole one
// there, another disk or none is mounted.
func (t directoryTarget) unfinished(file string) error {
	if _, err := t.dir.Lstat(t.names.partial(file)); err != nil {
		return fault.New(fault.Unavailable, "neither the backup nor its unfinished file is in the backup directory")
	}
	return nil
}

func (t directoryTarget) publish(_ context.Context, partial, file string, _ provenBackup) error {
	return placeBackup(t.dir, partial, file)
}

func (t directoryTarget) remove(_ context.Context, file string) error {
	if err := t.dir.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fault.Wrap(fault.Unavailable, err, "it cannot be removed"+whyFile(err))
	}
	return nil
}
