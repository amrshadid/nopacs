// SPDX-License-Identifier: Apache-2.0

package commitment

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// errNotNow marks a failure to read what a report's classes are checked
// against, which a later attempt may not meet.
var errNotNow = errors.New("the stored classes cannot be read now")

// verifyClasses checks the instances a decision committed against the SOP
// Class each is stored under, and returns the decisions as they stand after:
// a reference whose SOP Instance UID the archive holds under another SOP
// Class UID than the one the reference names is not committed but failed
// with 0119H, "Class / Instance conflict" (PS3.4 J.3.3, Failed SOP Sequence),
// since the requestor asked about an object the archive does not hold. The
// catalog keeps no class per instance: it is read from the series' metadata
// file (Config.StoredClasses), once per series, at the moment a report is
// built, so it costs nothing while a request waits and is the class the
// stored file carries.
//
// What cannot be checked is never committed: a series whose metadata file is
// missing or unreadable as a file, or that holds no line for the instance,
// or an instance the catalog no longer holds, fails with 0110H, since the
// archive cannot vouch for it.
// A line that records no class (one that left its data set out for its
// length) is read from the instance's search row instead; where that holds
// none either, there is nothing to contradict the reference, and the instance
// stays committed. A failure to read now (the storage, the
// database) is returned, and the report is built again later: nothing is
// reported, or recorded, on a class that was not read.
//
// Each change is written to the commitment before the decisions are
// returned, so what the requestor is told and what the row ends with agree.
// Without Config.StoredClasses the decisions are returned as they are.
func (s *Service) verifyClasses(ctx context.Context, p tenant.Pipeline, rec tenant.CommitmentRecord, refs []Reference) ([]tenant.CommitmentDecision, error) {
	if s.cfg.StoredClasses == nil || len(refs) != len(rec.Decisions) || !slices.ContainsFunc(rec.Decisions, func(d tenant.CommitmentDecision) bool { return d.Committed }) {
		return rec.Decisions, nil
	}
	committed, err := p.CommittedInstances(ctx, rec.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errNotNow, err)
	}
	bySeries := map[label.Path][]tenant.CommittedInstance{}
	var order []label.Path
	var conflicts, unvouched []int
	present := make(map[int]bool, len(committed))
	for _, c := range committed {
		if c.Seq < 0 || c.Seq >= len(refs) {
			continue
		}
		present[c.Seq] = true
		if _, seen := bySeries[c.Series]; !seen {
			order = append(order, c.Series)
		}
		bySeries[c.Series] = append(bySeries[c.Series], c)
	}
	// A decision that said committed for an instance the store no longer
	// lists (deleted from the catalog after the decision, while the report
	// waited) is not vouched for either: the archive no longer holds it, and
	// the decision is not the report's to repeat.
	for seq, d := range rec.Decisions {
		if d.Committed && !present[seq] {
			unvouched = append(unvouched, seq)
		}
	}
	for _, path := range order {
		classes, found, err := s.cfg.StoredClasses(ctx, path)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", errNotNow, err)
		}
		var rows map[string]string
		for _, c := range bySeries[path] {
			stored, has := classes[c.SOPInstanceUID]
			if has && stored == "" && found {
				// A line that left its data set out for its length records no
				// class; the instance's search row holds the one its header
				// gave.
				if rows == nil {
					if rows, err = seriesRowClasses(ctx, p, path); err != nil {
						return nil, fmt.Errorf("%w: %w", errNotNow, err)
					}
				}
				stored = rows[c.SOPInstanceUID]
			}
			switch {
			case !found || !has:
				unvouched = append(unvouched, c.Seq)
			case stored != "" && stored != refs[c.Seq].SOPClassUID:
				conflicts = append(conflicts, c.Seq)
			}
		}
	}
	out := slices.Clone(rec.Decisions)
	for _, f := range []struct {
		seqs   []int
		reason uint16
	}{{conflicts, tenant.CommitmentClassConflict}, {unvouched, tenant.CommitmentProcessingFailure}} {
		if len(f.seqs) == 0 {
			continue
		}
		if err := p.FailCommitmentInstances(ctx, rec.ID, f.seqs, f.reason); err != nil {
			return nil, fmt.Errorf("%w: %w", errNotNow, err)
		}
		for _, seq := range f.seqs {
			out[seq] = tenant.CommitmentDecision{Reason: f.reason}
		}
	}
	return out, nil
}

// seriesRowClasses reads the SOP Classes the series' instance search rows
// hold, when the tenant's database keeps them (tenant.SeriesClasses); none
// otherwise.
func seriesRowClasses(ctx context.Context, p tenant.Pipeline, path label.Path) (map[string]string, error) {
	rc, ok := any(p).(tenant.SeriesClasses)
	if !ok {
		return map[string]string{}, nil
	}
	return rc.SeriesSOPClasses(ctx, path)
}
