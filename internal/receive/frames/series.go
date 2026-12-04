// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"context"
	"encoding/hex"
	"errors"
	"io"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/blob/readat"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/receive/sidecar"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// found is the table read for one line, with what names the file it was
// read from, so it is given only to a line that still names that file.
type found struct {
	key    string
	size   int64
	sha256 string
	frames [][]sidecar.Range
	sums   []string
}

// matches reports whether the table was read from the file the line names.
func (f found) matches(in sidecar.Instance) bool {
	return f.key == in.Key && f.size == in.Size && f.sha256 == in.SHA256
}

// series checks one series and, when its sidecar is of version 1, gives every
// line that lacks a table its table, a batch at a time, the last batch
// making the sidecar complete.
func (r *runner) series(ctx context.Context, storage string, path label.Path, seriesUID string) error {
	store, err := r.storage(ctx, storage)
	if err != nil {
		return err
	}
	key, err := metadataKey(path)
	if err != nil {
		return err
	}
	at := r.cfg.Clock.Now()
	head, ok, err := readHead(ctx, store, key, sidecar.HeadLength)
	if err != nil {
		return err
	}
	r.rep.SeriesChecked++
	if err := r.pause(ctx, r.cfg.Clock.Now().Sub(at)); err != nil {
		return err
	}
	if !ok {
		// The metadata service reports a series without its metadata as data
		// loss; there is nothing here to give tables to.
		r.cfg.Logger.Warn("frames: a series has no metadata on its storage", "patient", path.Patient, "study", path.Study, "series", path.Series)
		return nil
	}
	switch sidecar.VersionOf(head) {
	case sidecar.VersionFrames, sidecar.Version:
		return r.settleDigest(ctx, r.cfg.Catalog, storage, path, key)
	case 1:
	default:
		r.cfg.Logger.Warn("frames: a series' metadata is not in a form this version reads; it is left as it is",
			"patient", path.Patient, "study", path.Study, "series", path.Series)
		return nil
	}
	total := int64(0)
	for {
		tables, last, err := r.collect(ctx, store, key)
		if err != nil {
			return r.leave(path, err)
		}
		n, err := r.rewrite(ctx, storage, path, seriesUID, key, tables, last)
		if err != nil {
			if err := r.leave(path, err); err != nil {
				return err
			}
			// A rewrite cut off after it dropped the file's digest left the
			// file as it was: its digest is recorded again.
			return r.settleDigest(ctx, r.cfg.Catalog, storage, path, key)
		}
		total += n
		if last {
			break
		}
		if n == 0 {
			// A batch that gave no line a table would be read again and
			// again; the next pass tries the series anew.
			r.rep.SeriesLeft++
			return nil
		}
	}
	r.rep.SeriesDone++
	r.rep.InstancesDone += total
	r.event(ctx, &tenant.FramesAdded{PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series,
		Instances: total, SeriesDone: r.rep.SeriesDone, InstancesDone: r.rep.InstancesDone}, key)
	return nil
}

// leave returns a series' failure for the pass to stop on, or nil for one
// that leaves only this series for the next pass: a sidecar not in its form,
// or one that changed under the pass so a line it was to complete has no
// table.
func (r *runner) leave(path label.Path, err error) error {
	if errors.Is(err, sidecar.ErrFormat) || errors.Is(err, sidecar.ErrOrder) || errors.Is(err, sidecar.ErrIncomplete) || errors.Is(err, errNotSealed) {
		r.cfg.Logger.Warn("frames: a series' metadata is left as it is for the next pass", "patient", path.Patient,
			"study", path.Study, "series", path.Series, "reason", err.Error())
		r.rep.SeriesLeft++
		return nil
	}
	return err
}

// collect reads the series' sidecar and, for its lines that lack a table,
// up to a batch of them, reads each one's table from its file. last says
// the batch holds every line that lacks one.
func (r *runner) collect(ctx context.Context, store blob.Store, key string) (map[string]found, bool, error) {
	rc, err := store.Read(ctx, key, 0, -1)
	if err != nil {
		return nil, false, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = rc.Close() }()
	rd := sidecar.NewReader(rc)
	tables := map[string]found{}
	ranges := 0
	for {
		in, _, err := rd.Next()
		if errors.Is(err, io.EOF) {
			return tables, true, nil
		}
		if err != nil {
			return nil, false, err
		}
		if !in.NeedsFrames() {
			continue
		}
		limit := batchInstances
		if r.cfg.seams.batchInstances > 0 {
			limit = r.cfg.seams.batchInstances
		}
		if len(tables) >= limit || ranges >= batchRanges {
			return tables, false, nil
		}
		at := r.cfg.Clock.Now()
		t, sums, err := r.table(ctx, store, in)
		if err != nil {
			return nil, false, err
		}
		tables[in.SOPInstanceUID] = found{key: in.Key, size: in.Size, sha256: in.SHA256, frames: t, sums: sums}
		for _, f := range t {
			ranges += len(f)
		}
		if err := r.pause(ctx, r.cfg.Clock.Now().Sub(at)); err != nil {
			return nil, false, err
		}
	}
}

// table reads the frame table of the instance a line names from its file
// on the storage, by bounded ranged reads: its header, then the items of
// its pixel data; and then, for a table that is not empty, each frame's
// checksum, from one streamed read of the file that is checked against the
// line's checksum. A file that is not what the line says (missing,
// shorter, not DICOM, a header past the bound, no pixel data, other bytes
// than it was archived with) gets an empty table: that is a fact of the
// file, which the metadata and data services report on their own, and a
// reader of its frames is told they cannot be read by range, so a frame of
// a changed file is never answered unchecked.
func (r *runner) table(ctx context.Context, store blob.Store, in sidecar.Instance) ([][]sidecar.Range, []string, error) {
	limit := int64(header.MaxHeader)
	if r.cfg.HeaderLimit != nil {
		limit = r.cfg.HeaderLimit(ctx)
	}
	// A line names its instance's object by key and no offset in it: the
	// object is read as the instance's file, which it is while each
	// instance is one object. A layout that packs instances records each
	// one's place in its line before this pass may read it.
	ra := readat.New(ctx, store, in.Key, in.Size)
	// The frame table reads the top level only, so a header past the bound
	// is read as its outline (header.ReadOutline).
	h, err := header.ReadOutline(ra, in.Size, limit)
	if err == nil {
		var t [][]sidecar.Range
		if t, err = Table(h, ra); err == nil {
			if len(t) == 0 {
				return [][]sidecar.Range{}, nil, nil
			}
			var sums []string
			if sums, err = r.checksums(ctx, store, in, t); err == nil {
				if sums == nil {
					return [][]sidecar.Range{}, nil, nil
				}
				return t, sums, nil
			}
		}
	}
	var notDICOM *header.NotDICOMError
	var tooLarge *header.TooLargeError
	switch {
	case ctx.Err() != nil:
		return nil, nil, ctx.Err()
	case errors.As(err, &notDICOM), errors.As(err, &tooLarge), fault.KindOf(err) == fault.NotFound,
		errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, io.EOF):
		return [][]sidecar.Range{}, nil, nil
	}
	return nil, nil, storageError(err, "an instance's file cannot be read")
}

// checksums reads the instance's file once, streamed, and returns each
// frame's checksum, or nil when the file is not the one the line names:
// not its size, or not its checksum.
func (r *runner) checksums(ctx context.Context, store blob.Store, in sidecar.Instance, t [][]sidecar.Range) ([]string, error) {
	rc, err := store.Read(ctx, in.Key, 0, -1)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }() // Only read from.
	counted := &countReader{r: io.LimitReader(rc, in.Size+1)}
	sums, whole, err := Checksums(counted, t)
	if err != nil {
		return nil, err
	}
	if counted.n != in.Size || hex.EncodeToString(whole[:]) != in.SHA256 {
		return nil, nil
	}
	return sums, nil
}

// countReader counts the bytes read through it.
type countReader struct {
	r io.Reader
	n int64
}

// Read reads and counts.
func (c *countReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

// rewrite gives the lines of the series' sidecar the tables found, admitted
// by the gate of writes to the storage and under the series' lock: through
// sidecar.Complete when the tables are the last batch, which makes the
// sidecar complete, and through sidecar.Merge otherwise, which keeps it at
// version 1 with this batch's lines done. It returns how many lines took a
// table. The storage is opened once the gate admits the rewrite, and the
// sidecar is read as it is there under the lock, so a line a reception
// replaced meanwhile, which has its own table, is kept as the reception
// wrote it, and a table is given only to a line that still names the file
// it was read from (its key, size and checksum: the same bytes on whichever
// place they were read from). The digest of the file it replaces is
// dropped before the put (forgetDigest), and the file put is recorded with
// the catalog (recordRewrite) before the lock is let go, so no reception's
// commit of the series comes between the two.
func (r *runner) rewrite(ctx context.Context, storage string, path label.Path, seriesUID, key string,
	tables map[string]found, last bool) (int64, error) {
	store, release, err := r.admit(ctx, storage)
	if err != nil {
		return 0, err
	}
	defer release()
	unlock := r.cfg.Lock(storage, path)
	defer unlock()
	head, ok, err := readHead(ctx, store, key, sidecar.HeadLength)
	if err != nil {
		return 0, err
	}
	if !ok || sidecar.VersionOf(head) != 1 {
		// Completed or removed meanwhile: nothing is left to give.
		return 0, nil
	}
	// The manifest is taken only when it is the catalog's, and the metadata
	// file's two reads are each read through a digest and checked against
	// it before the put ends (reseal.go).
	reseal, err := r.beginReseal(ctx, r.cfg.Catalog, store, storage, path)
	if err != nil {
		return 0, err
	}
	oldRead, err := store.Read(ctx, key, 0, -1)
	if err != nil {
		return 0, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = oldRead.Close() }()
	linesRead, err := store.Read(ctx, key, 0, -1)
	if err != nil {
		return 0, storageError(err, "the series' metadata cannot be read")
	}
	defer func() { _ = linesRead.Close() }()
	old, lines := hashed(oldRead), hashed(linesRead)
	rd := sidecar.NewReader(lines)
	given := int64(0)
	added := func() (sidecar.Instance, bool, error) {
		for {
			in, _, err := rd.Next()
			if errors.Is(err, io.EOF) {
				return sidecar.Instance{}, false, nil
			}
			if err != nil {
				return sidecar.Instance{}, false, err
			}
			f, ok := tables[in.SOPInstanceUID]
			if in.NeedsFrames() && ok && f.matches(in) {
				in.Frames, in.FrameSHA256 = f.frames, f.sums
				given++
				return in, true, nil
			}
		}
	}
	if err := forgetDigest(ctx, r.cfg.Catalog, seriesUID, storage); err != nil {
		return 0, err
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		var err error
		if last {
			_, err = sidecar.Complete(pw, old, added)
		} else {
			_, err = sidecar.Merge(pw, old, added, nil)
		}
		if err == nil {
			err = reseal.check(old, lines)
		}
		_ = pw.CloseWithError(err)
		done <- err
	}()
	w, perr := store.Put(ctx, key, pr)
	_ = pr.CloseWithError(errors.New("the storage stopped reading"))
	if merr := <-done; merr != nil && !errors.Is(merr, io.ErrClosedPipe) {
		return 0, merr
	}
	if perr != nil {
		return 0, storageError(perr, "the series' metadata cannot be written")
	}
	manifest, err := reseal.finish(ctx, store, tenant.SHA256(w.SHA256))
	if err != nil {
		return 0, err
	}
	if err := recordRewrite(ctx, r.cfg.Catalog, r.cfg.Logger, r.cfg.Clock.Now(), path, seriesUID, storage, w, reseal.was(), manifest); err != nil {
		return 0, err
	}
	return given, nil
}
