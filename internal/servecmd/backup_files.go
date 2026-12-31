// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fileerr"
	"github.com/amrshadid/nopacs/internal/secret"
)

// backupStamp is the time in a scheduled backup's name, in UTC to the
// second, so names sort in the order the backups were made.
const backupStamp = "20060102T150405Z"

// backupNames are the names of one installation's scheduled backups. Each
// holds the installation's id, so two installations given one directory
// never take each other's files for their own.
type backupNames struct{ installation string }

// file returns the name of the backup begun at t.
func (n backupNames) file(t time.Time) string {
	return "nopacs-" + n.installation + "-" + t.UTC().Format(backupStamp) + ".backup"
}

// whyFile is fileerr.Why, and also for a rename that failed, whose error
// names two paths.
func whyFile(err error) string {
	var le *os.LinkError
	if errors.As(err, &le) {
		return ": " + le.Err.Error()
	}
	return fileerr.Why(err)
}

// partial returns the name file is written under until it is proven whole.
func (n backupNames) partial(file string) string { return "." + file + ".partial" }

// is reports whether name is one file gives for this installation.
func (n backupNames) is(name string) bool {
	stamp, ok := strings.CutPrefix(name, "nopacs-"+n.installation+"-")
	if !ok {
		return false
	}
	stamp, ok = strings.CutSuffix(stamp, ".backup")
	if !ok {
		return false
	}
	t, err := time.Parse(backupStamp, stamp)
	return err == nil && n.file(t) == name
}

// isPartial reports whether name is one partial gives for this installation.
func (n backupNames) isPartial(name string) bool {
	file, ok := strings.CutPrefix(name, ".")
	if !ok {
		return false
	}
	file, ok = strings.CutSuffix(file, ".partial")
	return ok && n.is(file)
}

// removePartials removes what a crash left in dir of this installation's
// backups: a file under a partial name, which no backup of this server is
// writing when it is called. Nothing else is touched, a directory or a link
// under such a name neither.
func (n backupNames) removePartials(dir *os.Root) error {
	d, err := dir.Open(".")
	if err != nil {
		return fault.Wrap(fault.Unavailable, err, "the backup directory cannot be read"+whyFile(err))
	}
	entries, err := d.ReadDir(-1)
	_ = d.Close()
	if err != nil {
		return fault.Wrap(fault.Unavailable, err, "the backup directory cannot be read"+whyFile(err))
	}
	for _, e := range entries {
		if !e.Type().IsRegular() || !n.isPartial(e.Name()) {
			continue
		}
		if err := dir.Remove(e.Name()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fault.Wrap(fault.Unavailable, err, "an unfinished backup of before cannot be removed"+whyFile(err))
		}
	}
	return nil
}

// backupFile writes through to a backup's file, answering a write the
// system refused with its reason and without the path, which goes to the
// run's record and the log.
type backupFile struct{ f *os.File }

// Write implements io.Writer.
func (w backupFile) Write(p []byte) (int, error) {
	n, err := w.f.Write(p)
	if err != nil {
		err = fault.Wrap(fault.Unavailable, err, "the backup's file cannot be written"+whyFile(err))
	}
	return n, err
}

// writePartial writes a backup by write to the new file name in dir, for its
// owner alone, and syncs it.
func writePartial(dir *os.Root, name string, write func(io.Writer) (backup.Summary, error)) (backup.Summary, error) {
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return backup.Summary{}, fault.Wrap(fault.Unavailable, err, "the backup's file cannot be made"+whyFile(err))
	}
	sum, err := write(backupFile{f})
	if err != nil {
		_ = f.Close()
		return backup.Summary{}, err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return backup.Summary{}, fault.Wrap(fault.Unavailable, err, "the backup's file cannot be written to disk"+whyFile(err))
	}
	return sum, nil
}

// provenBackup is what proveBackup found of a whole file.
type provenBackup struct {
	size   int64
	sha256 []byte
}

// proveBackup reads the file name in from back from its first byte to its
// last and returns its size and SHA-256 once it is proven a whole backup of
// this installation: every chunk authenticated under the key file, every
// count and digest that of its footer (backup.Verify), and every section
// one this binary restores. A system may answer the read of a file from
// memory, so it proves what was written, and not what the disk will give
// back later.
func proveBackup(ctx context.Context, from backupReader, name, installation string, keys *secret.Keys) (provenBackup, error) {
	size, err := from.size(ctx, name)
	if err != nil {
		return provenBackup{}, err
	}
	f, err := from.read(ctx, name)
	if err != nil {
		return provenBackup{}, err
	}
	defer func() { _ = f.Close() }()
	return proveRead(ctx, f, size, installation, keys)
}

// proveRead is proveBackup of what in gives, of a file of size bytes. What
// gives more or fewer is a disk or a mount that does not answer as it should,
// or a file being changed: Unavailable, whatever the bytes read look like, and
// never taken for a damaged backup.
func proveRead(ctx context.Context, in io.Reader, size int64, installation string, keys *secret.Keys) (provenBackup, error) {
	h := sha256.New()
	r := &countedReader{r: io.TeeReader(in, h), ctx: ctx}
	v, err := backup.Verify(r, keys)
	if r.failed != nil {
		// What gave the bytes, and why it stopped, which Verify, meant for a
		// file on a disk, does not say.
		return provenBackup{}, r.failed
	}
	if err != nil && !secret.BackupDamaged(err) {
		return provenBackup{}, err
	}
	if _, rerr := io.Copy(io.Discard, r); rerr != nil {
		return provenBackup{}, rerr
	}
	if r.n != size {
		return provenBackup{}, fault.New(fault.Unavailable, "the backup's file cannot be read back: "+strconv.FormatInt(r.n, 10)+
			" bytes were read of a file of "+strconv.FormatInt(size, 10))
	}
	if err != nil {
		return provenBackup{}, err
	}
	if err := v.CheckVersions(); err != nil {
		return provenBackup{}, err
	}
	if v.Header.Installation != installation {
		return provenBackup{}, fault.New(fault.DataLoss, "the backup's file is of another installation")
	}
	return provenBackup{size: r.n, sha256: h.Sum(nil)}, nil
}

// same refuses a file read back that is not the one written, as sum has it.
func (p provenBackup) same(sum backup.Summary) error {
	if p.size != sum.Size || !bytes.Equal(p.sha256, sum.SHA256) {
		return fault.New(fault.DataLoss, "the backup's file read back is not what was written")
	}
	return nil
}

// countedReader counts what is read through it, and ends when ctx does, so
// a server that stops does not wait for a large file to be read.
type countedReader struct {
	r   io.Reader
	ctx context.Context //nolint:containedctx // The reader lives for one read of one file, under the caller's context.
	n   int64
	// failed is why a read failed, nil for none.
	failed error
}

// Read implements io.Reader.
func (c *countedReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	c.n += int64(n)
	if err != nil && !errors.Is(err, io.EOF) {
		err = fault.Wrap(fault.Unavailable, err, "the backup's file cannot be read back"+whyRead(err))
		c.failed = err
	}
	return n, err
}

// whyRead is whyFile, and the reason a store of objects gave.
func whyRead(err error) string {
	var fe *fault.Error
	if errors.As(err, &fe) {
		return ": " + fe.Message()
	}
	return whyFile(err)
}

// placeBackup gives a file proven whole its final name, which nothing may
// hold yet, and makes the name survive a crash of the machine.
func placeBackup(dir *os.Root, partial, name string) error {
	if _, err := dir.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		// os.Root.Rename would replace what is there.
		return fault.New(fault.Conflict, "something lies under the backup's name already")
	}
	if err := dir.Rename(partial, name); err != nil {
		return fault.Wrap(fault.Unavailable, err, "the backup's file cannot be given its name"+whyFile(err))
	}
	if err := syncBackupDirectory(dir); err != nil {
		return withdrawBackup(dir, name, fault.Wrap(fault.Unavailable, err, "the backup's name cannot be written to disk"+whyFile(err)))
	}
	return nil
}

// withdrawBackup takes the final name from a backup that failed for err
// after it was given, and returns err, saying so when the file stays: its
// run is then recorded failed with a file no later backup removes.
func withdrawBackup(dir *os.Root, name string, err error) error {
	if rerr := dir.Remove(name); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) {
		return failedLeaving(err, rerr, "its file "+name+" could not be removed either"+whyFile(rerr)+": remove it by hand")
	}
	return err
}

// syncBackupDirectory makes the names in dir survive a crash of the machine:
// on POSIX a file's fsync does not make its directory entry durable
// (fsync(2)). A file system that cannot sync a directory (EINVAL, ENOTSUP),
// and Windows, whose NTFS journals its names, do without: a name lost with
// the machine leaves the partial one, and the run is told interrupted.
func syncBackupDirectory(dir *os.Root) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := dir.Open(".")
	if err != nil {
		return err
	}
	err = errors.Join(f.Sync(), f.Close())
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, errors.ErrUnsupported) {
		return nil
	}
	return err
}
