// SPDX-License-Identifier: Apache-2.0

package scrub

import (
	"context"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A correction record on a storage whose MAC is missing, or does not verify
// under the installation key for the tenant, was not written by this
// installation or was changed since (record.ErrUnauthenticated): anyone who
// can write to a storage can put one there, and a rebuild or a restore that
// believed it would hide a live series, or bring withdrawn data back. It
// explains nothing, and is counted (tenant.TallyCorrectionUnauthenticated);
// it is also a finding of its own (tenant.FindingRecordUnauthenticated), so a person
// sees which record, on which storage, until it is gone or verifies again.
// A finding names the record by its key, an operation id, and holds no
// reason: why it does not verify is not told to whoever wrote it.

// recordUnauthenticated records a finding for each correction record of
// the storage named that did not verify, keys, and clears each open one of
// the storage whose record now verifies or is gone: the walk just read
// every record of the storage that no row explains.
func (u *unitRun) recordUnauthenticated(storage string, keys []string) outcome {
	now := map[string]bool{}
	for _, k := range keys {
		now[k] = true
		f := tenant.ScrubFinding{Kind: tenant.FindingRecordUnauthenticated, Storage: storage, Key: k}
		f.ID = tenant.ScrubFindingID(u.job.ID, storage, k, f.Kind)
		ctx, cancel := context.WithTimeout(u.ctx, opTimeout)
		_, _, err := u.p.RecordScrubFinding(ctx, tenant.ScrubFindingRecord{Fence: u.fence, Finding: f, Now: u.sup.cfg.Now()})
		cancel()
		if err != nil {
			return u.failure(err, reasonDatabase)
		}
		u.sup.cfg.Wake(u.t.name)
	}
	filter := tenant.ScrubFindingFilter{Kinds: []tenant.ScrubFindingKind{tenant.FindingRecordUnauthenticated}, Storage: storage}
	page := master.Page{Limit: master.MaxPageLimit}
	var stale []string
	for range maxListPages {
		ctx, cancel := context.WithTimeout(u.ctx, opTimeout)
		rows, next, err := u.p.ListScrubFindings(ctx, filter, page)
		cancel()
		if err != nil {
			return u.failure(err, reasonDatabase)
		}
		for _, f := range rows {
			if !now[f.Key] {
				stale = append(stale, f.ID)
			}
		}
		if next == "" {
			break
		}
		page.Cursor = next
	}
	for _, id := range stale {
		ctx, cancel := context.WithTimeout(u.ctx, opTimeout)
		_, _, err := u.p.ClearScrubFinding(ctx, u.fence, id, u.sup.cfg.Now())
		cancel()
		if err != nil {
			return u.failure(err, reasonDatabase)
		}
	}
	return outcome{}
}
