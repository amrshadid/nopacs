// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// auditMethodGathered is the method of the audit entry of a held part the
// pipeline releases into a reception of the rest of its series
// (gatherDefaceParts).
const auditMethodGathered = "reception.deface_gathered"

// gatherReason is the reason a release made by gatherDefaceParts records.
const gatherReason = "released by the pipeline to be defaced with the rest of its series"

// gatherDefaceParts releases into r, a reception still receiving whose
// sender has gone quiet, every file held deface_failed at r's receiver for
// a series r holds files of, under a cause a later part could change
// (tenant.DefaceGathers), and every RT Structure Set held there awaiting a
// series r holds files of, and returns how many it released. The archive
// step then decides on the series' parts as one volume: defaced together,
// or held again together.
//
// Without it, defacing judges each reception alone: a series that comes in
// two receptions, its first part too short to be a volume, would have that
// part held for ever where defacing is required, or archived with its face
// where it is on while the rest is defaced; and a person releasing held
// parts one at a time would see each judged alone again.
//
// Each release is the store's (tenant.QuarantineReleases.ReleaseFile),
// recorded with its audit entry, so a restart in between loses nothing: a
// part released is a received file of r, and one not yet released is
// released by the next run of the quiet step. Only files held at r's own
// receiver are taken, and only those that can join r as received
// (tenant.QuarantinedFile.JoinsAt): a part released through another
// receiver by a person runs by that receiver's choice, which takes no other
// file with it. Nothing is read unless defacing is wired and the study has
// a part held so.
func (p *Pipeline) gatherDefaceParts(ctx context.Context, r tenant.Reception) (int, error) {
	if p.cfg.Deface == nil {
		return 0, nil
	}
	candidates, err := p.heldDefaceParts(ctx, r)
	if err != nil || len(candidates) == 0 {
		return 0, err
	}
	rcv, err := p.receivers.get(ctx, r.Receiver)
	if fault.KindOf(err) == fault.NotFound {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// A series r holds a file of released to be archived as it came takes no
	// other part in: the admin released that file alone, and parts gathered
	// with it would only be held again, as short as they were.
	series, undefaced := map[string]bool{}, map[string]bool{}
	if err := p.eachReceived(ctx, r.ID, func(f tenant.ReceivedFile) error {
		series[f.SeriesUID] = true
		if releasedUndefaced(r, f) {
			undefaced[f.SeriesUID] = true
		}
		return nil
	}); err != nil {
		return 0, err
	}
	n := 0
	for _, q := range candidates {
		// Contours held awaiting the series they are drawn on join the
		// reception of that series, which the archive step decides first
		// (contoursLast); a held part of a series joins one of its own.
		of := q.SeriesUID
		if q.Cause() == tenant.DefaceCauseAwaitingReferenced {
			of = q.Details["series_instance_uid"]
		}
		if !series[of] || undefaced[of] || !q.JoinsAt(rcv.Deidentifies()) {
			continue
		}
		joined, err := p.gatherOne(ctx, r, q)
		if err != nil {
			return n, err
		}
		if joined {
			n++
		}
	}
	return n, nil
}

// heldDefaceParts lists the files held deface_failed at r's receiver for
// r's study whose bytes are kept and whose cause a later part could change.
func (p *Pipeline) heldDefaceParts(ctx context.Context, r tenant.Reception) ([]tenant.QuarantinedFile, error) {
	var out []tenant.QuarantinedFile
	filter := tenant.QuarantineFilter{State: tenant.QuarantineHeld, Reason: tenant.QuarantineDefaceFailed, StudyUID: r.StudyUID, Receiver: r.Receiver}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		qs, next, err := p.store.ListQuarantined(ctx, filter, page)
		if err != nil {
			return nil, err
		}
		for _, q := range qs {
			if q.ContentKept && q.ReceptionID != r.ID && validUID(q.SeriesUID) && tenant.DefaceGathers(q.Cause()) {
				out = append(out, q)
			}
		}
		if next == "" {
			return out, nil
		}
		page.Cursor = next
	}
}

// gatherOne releases one held part into r, as Release does with the
// record's bytes, and reports whether it joined r. A record decided
// meanwhile, or one the store will not release, is left as it is: it is
// not this step's to force.
//
// Its audit entry names the cause as a masked key reads it
// (tenant.MaskedDefaceCause): such a key that is an admin reads the audit
// log, and an exported log is sealed as the entry was written. The record
// keeps the true cause for who may read it.
func (p *Pipeline) gatherOne(ctx context.Context, r tenant.Reception, q tenant.QuarantinedFile) (bool, error) {
	now := p.now()
	audit := master.AuditEntry{ID: newID(), Time: now, LocalUser: "server", Method: auditMethodGathered, TenantName: p.cfg.Tenant,
		Object: "quarantine/" + q.ID, Outcome: master.OutcomeDone, Reason: gatherReason,
		Details: map[string]string{"receiver": r.Receiver, "cause": tenant.MaskedDefaceCause(q.Cause())}}
	before, after, err := p.releaseNamed(ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs, ReceptionID: r.ID, Reason: gatherReason, Now: now},
		audit, nil)
	if fault.KindOf(err) == fault.Precondition || fault.KindOf(err) == fault.NotFound {
		p.log.Warn("receive: a held part of a series could not be released to be defaced with the rest", "reason", fault.Message(err))
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if before.State != tenant.QuarantineHeld {
		return false, nil
	}
	if after.ReleaseReception != r.ID {
		// It joined another reception, or none: it goes on as any release.
		return false, p.afterRelease(ctx, before, after)
	}
	if err := p.area.Commit(before.Incoming); err != nil {
		p.log.Warn("a released file keeps its landed name until a restart", "reason", safe(err))
	}
	p.at("quiet.after-gather")
	return true, nil
}
