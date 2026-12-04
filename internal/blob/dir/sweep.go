// SPDX-License-Identifier: Apache-2.0

package dir

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// SweepTemp removes the temporary files, under the storage's temporary
// directory, last written before olderThan ago, and answers how many it
// removed. Open removes what a crash left only once, at a process's first
// open of a storage: a file a failed write could not remove, or a crash
// left on a volume remounted while the server runs, stays until the next
// start. A file is removed by its age and never by its being there, since
// every younger file may be a Put in progress of this process; a Put that
// writes nothing for olderThan is dead (a Put's own writes move the file's
// modification time), so olderThan must be longer than any one Put may sit
// between two writes (an hour is generous). A file that is not a regular
// file is left for a person to look at, and a file that vanishes while it is
// examined is another sweep's.
func (s *Store) SweepTemp(ctx context.Context, olderThan time.Duration) (int, error) {
	if err := s.beginWrite(ctx); err != nil {
		return 0, err
	}
	if olderThan <= 0 {
		return 0, fault.New(fault.Invalid, "a sweep of the temporary directory needs an age above zero")
	}
	cutoff := time.Now().Add(-olderThan)
	total := 0
	for {
		n, err := s.sweepTempOnce(ctx, cutoff)
		total += n
		if err != nil {
			return total, s.wrap(fault.Unavailable, err, "the storage could not sweep its temporary directory")
		}
		if n == 0 {
			break
		}
	}
	if total > 0 {
		if err := s.syncDir(s.root, tempDir); err != nil {
			return total, s.wrap(fault.Unavailable, err, "the storage could not sync its temporary directory")
		}
	}
	return total, nil
}

// sweepTempOnce reads the temporary directory once and removes each regular
// file in it last written before cutoff, answering how many it removed. A
// directory read may skip names while names are removed, so the caller
// reads again while a read removed any.
func (s *Store) sweepTempOnce(ctx context.Context, cutoff time.Time) (int, error) {
	f, _, err := s.openChecked(tempDir, true)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }() // Only read.
	removed := 0
	for {
		if err := ctx.Err(); err != nil {
			return removed, err
		}
		entries, rerr := s.readDir(f, readDirChunk)
		for _, d := range entries {
			if !d.Type().IsRegular() {
				continue
			}
			info, err := d.Info()
			if err != nil {
				if notFound(err) {
					continue
				}
				return removed, err
			}
			if !info.ModTime().Before(cutoff) {
				continue
			}
			if err := s.root.Remove(filepath.Join(tempDir, d.Name())); err != nil && !notFound(err) {
				return removed, err
			}
			removed++
		}
		if errors.Is(rerr, io.EOF) {
			return removed, nil
		}
		if rerr != nil {
			return removed, rerr
		}
	}
}
