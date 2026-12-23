// SPDX-License-Identifier: Apache-2.0

package download

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"sync"
)

// mediaConvertWorkers is how many instances are converted at once: each is a
// request and a file written, so a few overlap the server's work and the disk's
// without taking the server's decode places from other readers.
const mediaConvertWorkers = 4

// saveEveryConverted is how many conversions pass between two saves of the
// selection file, so a run that stops half way keeps the copies it made as
// recorded and does not fetch those instances again.
const saveEveryConverted = 25

// convertJob is one instance of the file-set that is not in Explicit VR
// Little Endian: the entry, its place and the UIDs its own header names.
type convertJob struct {
	e                  selFile
	full               string
	study, series, sop string
}

// convertAll asks the server for every instance not yet in Explicit VR Little
// Endian as a copy in it, a few at a time, and counts what it converted and
// names what stayed as stored in rep. The files are read for their syntax
// first, and an instance already in it (converted by an earlier run, whose
// copy the selection file records) is not asked for again. An error other
// than an instance that cannot be converted ends the pass, with the copies
// made so far recorded.
func (r *run) convertAll(ctx context.Context, rep *MediaReport) error {
	var jobs []convertJob
	for _, e := range r.sel.entries() {
		if err := ctx.Err(); err != nil {
			return err
		}
		full := filepath.Join(r.root, filepath.FromSlash(e.Path))
		df, err := readHeader(full)
		if err != nil {
			// Left for the index, which names it as a file it cannot place.
			continue
		}
		ds := df.GetDataset()
		if ds.TransferSyntaxUID() == syntaxExplicitLE {
			continue
		}
		jobs = append(jobs, convertJob{e: e, full: full, study: uidOf(ds, 0x0020, 0x000D), series: uidOf(ds, 0x0020, 0x000E), sop: uidOf(ds, 0x0008, 0x0018)})
	}
	if len(jobs) == 0 {
		return nil
	}
	// A failure stops the handing out of instances, not the conversions
	// already under way, so what they make is kept and recorded.
	stop, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu    sync.Mutex
		first error
		wg    sync.WaitGroup
		next  = make(chan convertJob)
		done  int
	)
	for range min(mediaConvertWorkers, len(jobs)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range next {
				err := r.convert(ctx, j)
				mu.Lock()
				switch {
				case err == nil:
					rep.Converted++
					done++
					if done%saveEveryConverted == 0 {
						_ = r.sel.save()
					}
				case errors.Is(err, errNotConverted):
					rep.Kept = append(rep.Kept, j.e.Path+": "+err.Error())
				case first == nil:
					first = err
					cancel()
				}
				mu.Unlock()
			}
		}()
	}
	for _, j := range jobs {
		select {
		case next <- j:
			continue
		case <-stop.Done():
		}
		break
	}
	close(next)
	wg.Wait()
	// The workers finish in any order; the report names them in the file-set's.
	sort.Strings(rep.Kept)
	// What was converted is recorded whether the pass finished or not.
	_ = r.sel.save()
	if first != nil {
		return first
	}
	return ctx.Err()
}
