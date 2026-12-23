// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maxRetryChain bounds how far back retriedDuplicates walks the receptions
// a retry runs again, so a long chain of retries costs a bounded number of
// reads.
const maxRetryChain = 16

// goneDuplicates counts the received files dropLost found gone because the
// reception a retry runs again let them go as duplicates.
type goneDuplicates struct {
	files, bytes int64
}

// dropLost holds, as incoming_lost, every received file of the groups whose
// incoming copy is gone (removed or lost from the disk outside the server),
// and returns the groups without them; a group left with no file is left
// out. A step that went on with such a file would fail at every attempt
// until its unit gave up and failed the whole reception; holding it says
// what was lost, with the UIDs, size and checksum the record keeps, and
// lets the rest of the study be archived. A file whose bytes were let go
// on purpose, because the catalog holds the same file under its UID (an
// early duplicate), is not lost and stays. A file of a retry that the
// reception it runs again let go as a duplicate is not lost either
// (retriedDuplicates): it leaves the groups and is counted in what this
// returns, for the archive step to count it a duplicate. It runs before
// any claim, so a lost file never leaves a claim behind. The record's id is
// the one holdRecord makes, so a run again writes nothing new.
func (p *Pipeline) dropLost(ctx context.Context, w tenant.Work, r tenant.Reception, groups []seriesUID) ([]seriesUID, goneDuplicates, error) {
	var gone []tenant.ReceivedFile
	out := groups[:0:0]
	for _, g := range groups {
		kept := g.files[:0:0]
		for _, f := range g.files {
			there, err := p.area.Exists(f.Incoming)
			if err != nil {
				return nil, goneDuplicates{}, err
			}
			if there || p.heldElsewhere(ctx, f) {
				kept = append(kept, f)
				continue
			}
			gone = append(gone, f)
		}
		if len(kept) > 0 {
			out = append(out, seriesUID{uid: g.uid, files: kept})
		}
	}
	if len(gone) == 0 {
		return out, goneDuplicates{}, nil
	}
	dups, err := p.retriedDuplicates(ctx, r, gone)
	if err != nil {
		return nil, goneDuplicates{}, err
	}
	var records []tenant.QuarantinedFile
	var counted goneDuplicates
	for _, f := range gone {
		if dups[f.Incoming] {
			counted.files++
			counted.bytes += f.Size
			continue
		}
		q := p.holdRecord(r, f, tenant.QuarantineIncomingLost, nil)
		q.Incoming, q.ContentKept = "", false
		records = append(records, q)
		p.log.Error("a received file's incoming copy is gone; it is held as lost", "reception", r.ID)
	}
	if err := p.hold(ctx, w, records); err != nil {
		return nil, goneDuplicates{}, err
	}
	return out, counted, nil
}

// retriedDuplicates returns the incoming paths of the gone files of a retry
// that the reception it runs again let go as duplicates: that reception was
// verified, removed the copy of each file it counted a duplicate by its
// content under another checksum (removeCopies), then failed before its
// end, and the retry finds those copies gone. A gone file is such a
// duplicate when the catalog holds its instance under another checksum,
// the receptions it runs again, back along the chain of retries (at most
// maxRetryChain), counted duplicates, and no record of any of them names
// its path (a file one held keeps its record, and is no duplicate). The
// chain counted at most so many: when more gone files qualify than it
// counted, something else took them, and none
// is taken for a duplicate, so a file lost from the disk is never passed
// over unrecorded.
func (p *Pipeline) retriedDuplicates(ctx context.Context, r tenant.Reception, gone []tenant.ReceivedFile) (map[string]bool, error) {
	// The receptions this one runs again, back along the chain of retries:
	// a retry that failed before its archive step counted nothing, and the
	// one before it may be the one that let the copies go.
	var counted int64
	recorded := map[string]bool{}
	for id, steps := r.RetryOf, 0; id != "" && steps < maxRetryChain; steps++ {
		retried, _, err := p.store.Reception(ctx, id)
		if err != nil {
			return nil, err
		}
		paths, err := p.recordedPaths(ctx, id)
		if err != nil {
			return nil, err
		}
		for path := range paths {
			recorded[path] = true
		}
		counted += retried.Counts.FilesDuplicate
		id = retried.RetryOf
	}
	if counted == 0 {
		return nil, nil
	}
	qs := make([]tenant.DuplicateQuery, 0, len(gone))
	for _, f := range gone {
		qs = append(qs, tenant.DuplicateQuery{SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID, SHA256: f.SHA256})
	}
	out := map[string]bool{}
	for start := 0; start < len(qs); start += tenant.MaxDuplicateBatch {
		end := min(start+tenant.MaxDuplicateBatch, len(qs))
		ds, err := p.store.CheckDuplicates(ctx, qs[start:end])
		if err != nil {
			return nil, err
		}
		if len(ds) != end-start {
			return nil, fault.New(fault.Internal, "a duplicate check answered another number of files than it was given")
		}
		for i, d := range ds {
			if f := gone[start+i]; d.Kind == tenant.DifferentFile && !recorded[f.Incoming] {
				out[f.Incoming] = true
			}
		}
	}
	// What the chain counted is an upper bound on the copies it let go: a
	// reception counts each duplicate once, and a retry of the same files
	// may count the same ones again, so the sum can only overstate them.
	// More gone files than that means something else took some.
	if int64(len(out)) > counted {
		return nil, nil
	}
	return out, nil
}
