// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// backupStagingDir is the directory, in the server's data directory, a
// backup for a bucket is written and proven in before it is uploaded.
const backupStagingDir = "backup-staging"

// uploadParts is the most parts a backup is cut into: below the 10,000 an S3
// upload takes, so a size rounded up to a whole MiB a part always fits.
const uploadParts = 9000

const (
	// backupReadBacks is how often an uploaded backup is read back while the
	// bucket does not answer, and backupReadBackWait the wait before each time
	// after the first: a connection cut near the end of a large object must not
	// throw away an upload of hours.
	backupReadBacks    = 3
	backupReadBackWait = 10 * time.Second
)

// bucketTarget is the backup bucket. A backup is made in the server's data
// directory, proven there, and uploaded under its final key in one atomic
// put, a multipart upload past one part; then the object is read back whole.
//
// It is staged on the disk and not in the bucket because a bucket has no
// rename: a partial key would have to be copied to the final one, which one
// request does for 5 GB at most, and which leaves a second object that has to
// be read back again. The price is disk space for one backup.
type bucketTarget struct {
	blob.Store
	url    string
	stage  *os.Root
	path   string
	names  backupNames
	log    *slog.Logger
	reopen func(ctx context.Context, partSize int64) (blob.Store, error)
	proves func(ctx context.Context, t backupReader, file string) (provenBackup, error)
	// wait is the wait before a read back is tried again.
	wait time.Duration
}

// bucketApart refuses a backup bucket that shares keys with a tenant's
// storage: a tenant brought in by an import, or a change made by another
// server of the database, is seen here and not when either was set.
func (s *backupSchedule) bucketApart(ctx context.Context, b master.BackupBucket) error {
	tenants, err := s.maker.Tenants(ctx)
	if err != nil {
		return err
	}
	for _, t := range tenants {
		st, ok := t.DB.(interface {
			ListStorages(ctx context.Context, page master.Page) ([]tenant.Storage, string, error)
		})
		if !ok {
			return fault.New(fault.Internal, "backup: the storages of the tenant "+t.Tenant+" cannot be listed")
		}
		page := master.Page{Limit: master.MaxPageLimit}
		for {
			list, next, err := st.ListStorages(ctx, page)
			if err != nil {
				return err
			}
			for _, one := range list {
				if place.InBackupBucket(b, one) {
					return fault.New(fault.Precondition, "the backup bucket and prefix are in one place with the storage "+one.Name+" of the tenant "+t.Tenant+
						", or one inside the other; backups are kept apart from what they are kept for")
				}
			}
			if next == "" {
				break
			}
			page.Cursor = next
		}
	}
	return nil
}

// openBucket opens the backup bucket b as the installation allows it now,
// and the staging directory.
func (s *backupSchedule) openBucket(ctx context.Context, b master.BackupBucket) (backupTarget, error) {
	entries, err := s.values.S3Endpoints(ctx)
	if err != nil {
		return nil, err
	}
	if err := place.CheckBackupBucket(entries, b); err != nil {
		return nil, fault.Wrap(fault.KindOf(err), err, "the backup bucket cannot be used: "+fault.Message(err))
	}
	open := func(ctx context.Context, partSize int64) (blob.Store, error) {
		// No probe object: the bucket was tried when it was set, and one may
		// not be removable where an object lock holds every object. Unfinished
		// uploads are removed by name (clean), others' never.
		opener := place.Opener{Values: s.values, Keys: s.maker.Keys, StaleUploadAge: -1, NoProbe: true, PartSize: partSize}
		st, err := opener.Open(ctx, place.BackupOwner(s.master), place.BackupStorage(b))
		if err != nil {
			return nil, fault.Wrap(fault.KindOf(err), err, "the backup bucket cannot be opened: "+fault.Message(err))
		}
		return st, nil
	}
	st, err := open(ctx, 0)
	if err != nil {
		return nil, err
	}
	stage, err := madeDirectory(s.staging, "the directory a backup is made in, "+backupStagingDir+" in the server's data directory,")
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	wait := s.readBackWait
	if wait == 0 {
		wait = backupReadBackWait
	}
	return &bucketTarget{Store: st, url: b.Where(), stage: stage, path: s.staging, names: s.names(), log: s.log, reopen: open, proves: s.prove, wait: wait}, nil
}

func (t *bucketTarget) where() string    { return t.url }
func (t *bucketTarget) staged() *os.Root { return t.stage }

func (t *bucketTarget) close() {
	_ = t.stage.Close()
	_ = t.Close()
}

func (t *bucketTarget) disk() backupDisk {
	return backupDisk{path: t.path, name: "the disk of the server's data directory, where a backup is made before it is uploaded,"}
}

// clean aborts the uploads of this installation's backups that were never
// finished: no key shows them, and the store keeps and charges their parts.
// Credentials that may not list or abort uploads leave them, told in the log.
func (t *bucketTarget) clean(ctx context.Context) error {
	if a, ok := t.Store.(blob.UploadAborter); ok {
		if err := a.AbortUploads(ctx, t.names.is); err != nil && ctx.Err() == nil {
			t.log.Warn("backups: unfinished uploads of before could not be looked for or aborted in the backup bucket; they are tried again at the next backup",
				"kind", fault.KindOf(err).String(), "reason", fault.Message(err))
		}
	}
	return ctx.Err()
}

func (t *bucketTarget) size(ctx context.Context, file string) (int64, error) {
	info, err := t.Stat(ctx, file)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return 0, fault.Wrap(fault.NotFound, errors.Join(fs.ErrNotExist, err), "the backup is not in the backup bucket")
	case err != nil:
		return 0, fault.Wrap(fault.Unavailable, err, "the backup in the backup bucket cannot be looked at: "+fault.Message(err))
	}
	return info.Size, nil
}

func (t *bucketTarget) read(ctx context.Context, file string) (io.ReadCloser, error) {
	r, err := t.Read(ctx, file, 0, -1)
	if err != nil {
		return nil, fault.Wrap(fault.Unavailable, err, "the backup in the backup bucket cannot be read back: "+fault.Message(err))
	}
	return r, nil
}

// unfinished: the bucket itself answered that the key holds nothing, and a
// put shows an object whole or not at all.
func (t *bucketTarget) unfinished(string) error { return nil }

// publish uploads the staged file and reads it back. The object lies under
// its final key a while before it is proven, so a reader of the bucket may
// see it; the record says whole only after, and a server stopped in between
// proves it again when it starts.
func (t *bucketTarget) publish(ctx context.Context, partial, file string, proven provenBackup) error {
	if _, err := t.size(ctx, file); err == nil {
		return fault.New(fault.Conflict, "something lies under the backup's name already")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	err := t.upload(ctx, partial, file, proven)
	// Another writer's object, or this very one, when the answer to a first
	// request was lost and the request repeated: the read back tells.
	taken := errors.Is(err, blob.ErrKeyTaken)
	if err != nil && !taken {
		return t.withdraw(ctx, file, err)
	}
	back, err := t.readBack(ctx, file)
	if err == nil && (back.size != proven.size || !bytes.Equal(back.sha256, proven.sha256)) {
		err = fault.New(fault.DataLoss, "the backup read back from the backup bucket is not what was uploaded")
	}
	if err != nil && taken {
		return failedLeaving(fault.New(fault.Conflict, "something came to lie under the backup's name in the backup bucket while it was uploaded"), err,
			"the object "+file+" is left there, and is not known to be this backup: "+fault.Message(err)+": look at it by hand")
	}
	if err != nil {
		return t.withdraw(ctx, file, err)
	}
	if err := t.stage.Remove(partial); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.log.Warn("backups: an uploaded backup's file could not be removed from the server's data directory; the next backup removes it",
			"reason", "it cannot be removed"+whyFile(err))
	}
	return nil
}

// readBack proves the object uploaded, again while the bucket does not give
// it back whole. One proven damaged is not read again: it was given back, and
// is not what was uploaded.
func (t *bucketTarget) readBack(ctx context.Context, file string) (provenBackup, error) {
	for try := 1; ; try++ {
		back, err := t.proves(ctx, t, file)
		if fault.KindOf(err) != fault.Unavailable || try == backupReadBacks || ctx.Err() != nil {
			return back, err
		}
		t.log.Warn("backups: an uploaded backup could not be read back from the backup bucket; it is read again", "backup_file", file, "reason", fault.Message(err))
		select {
		case <-ctx.Done():
			return back, err
		case <-time.After(t.wait):
		}
	}
}

// upload puts the staged file under its final key, only if nothing lies
// there where the store can hold the put to it.
func (t *bucketTarget) upload(ctx context.Context, partial, file string, proven provenBackup) error {
	st := t.Store
	if size := partSizeOf(proven.size); size > 0 {
		large, err := t.reopen(ctx, size)
		if err != nil {
			return err
		}
		defer func() { _ = large.Close() }()
		st = large
	}
	f, err := t.stage.Open(partial)
	if err != nil {
		return fault.Wrap(fault.Unavailable, err, "the backup's file cannot be read back"+whyFile(err))
	}
	defer func() { _ = f.Close() }()
	put := st.Put
	if n, ok := st.(blob.NewPutter); ok {
		put = n.PutNew
	}
	w, err := put(ctx, file, f)
	if err != nil {
		return fault.Wrap(fault.KindOf(err), err, "the backup could not be uploaded to the backup bucket: "+fault.Message(err))
	}
	if w.Size != proven.size || !bytes.Equal(w.SHA256[:], proven.sha256) {
		return fault.New(fault.DataLoss, "the backup's file changed while it was uploaded")
	}
	return nil
}

// partSizeOf returns the size of the parts a file of size bytes is uploaded
// in, or 0 when the client's own is enough.
func partSizeOf(size int64) int64 {
	const mib = 1 << 20
	if size <= uploadParts*8*mib {
		return 0
	}
	return (size/uploadParts/mib + 1) * mib
}

// withdraw removes the object of a backup that failed for err after its
// upload began, even as the server stops, and returns err, saying so when an
// object may stay: its run is then recorded failed, and no later backup
// removes it. An upload whose answer was lost can have left one.
func (t *bucketTarget) withdraw(ctx context.Context, file string, err error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), backupRecordTimeout)
	defer cancel()
	_, rerr := t.size(ctx, file)
	if errors.Is(rerr, fs.ErrNotExist) {
		return err
	}
	if rerr == nil {
		if rerr = t.remove(ctx, file); rerr == nil {
			return err
		}
	}
	return failedLeaving(err, rerr, "the object "+file+" could not be removed from the backup bucket, if it is there: "+fault.Message(rerr)+": remove it by hand")
}

// remove deletes the object. On a versioned bucket that leaves a delete
// marker, and the bucket keeps the bytes for as long as its own rules say.
func (t *bucketTarget) remove(ctx context.Context, file string) error {
	if err := t.Delete(ctx, file); err != nil {
		return fault.Wrap(fault.Unavailable, err, "the backup bucket refused the delete or did not answer: "+fault.Message(err))
	}
	return nil
}
