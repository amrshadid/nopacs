// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// adoptDelete adopts the record of a delete committed at second s, of
// instance uid of series s0 of rejectionWorld (seriesPath), with the reason
// given and the rejection the record names ("" for a record written before
// records named it), and returns its id.
func (e *xenv) adoptDelete(sec, s0 int, uid, reason, rejection string, manual bool) string {
	e.Helper()
	p := seriesPath(s0)
	id := e.newID(sec)
	rec := record.Correction{Format: record.Format, ID: id, Kind: record.KindDelete, Level: record.LevelInstance, State: record.StateCommitted,
		ReasonSHA256: record.ReasonDigest(reason), Created: at(sec), CommittedAt: at(sec + 1), PurgeAfter: at(sec + 1).Add(grace),
		Series:    []record.Series{{Patient: p.Patient, Study: p.Study, Series: p.Series, StudyUID: uidOf(1, 1), SeriesUID: uidOf(2, 100+s0)}},
		Instances: []string{uid}, RejectionID: rejection, ManualPurge: manual}
	got, err := e.rs.AdoptCorrection(e.ctx, rec, "store", at(sec+2))
	e.ok("AdoptCorrection", err)
	if got != tenant.AdoptedAdded {
		e.Fatalf("the record of %s was adopted as %v, want added", id, got)
	}
	return id
}

// testRestoredRejectionDeletes guards a restore whose backup was taken
// between rejection notes and their deletes (IHE RAD-66): each delete is
// adopted from its record, and at the restore's end (RelinkHidden) each
// target of a rejection is linked to its delete as the delete's prepare
// would have linked it, so the rejection's next pass settles it applied
// rather than matching it against a catalog whose instance the delete
// hides (and ending it not_found); a retention note's own delete is linked
// to its rejection by the note's UID. A delete whose record names no
// rejection is a person's, even with the reason a rejection's deletes
// carry: it is linked to nothing, and its target is left to be matched.
func testRestoredRejectionDeletes(e *xenv) {
	w := e.rejectionWorld()
	a, b := w.a, w.b
	quality := tenant.TitleQuality.DeleteReason()
	named := e.adoptDelete(100, 0, rejectionRef(0, 1).InstanceUID, quality, a.ID, true)
	alike := e.adoptDelete(110, 0, rejectionRef(0, 2).InstanceUID, quality, "", false)
	person := e.adoptDelete(120, 0, rejectionRef(0, 3).InstanceUID, "the scanner sent a test image", "", false)
	note := e.adoptDelete(130, 1, b.NoteInstanceUID, tenant.TitleRetention.DeleteReason(), b.ID, false)

	for _, x := range []struct {
		id, rejection string
		manual        bool
	}{{named, a.ID, true}, {alike, "", false}, {person, "", false}, {note, b.ID, false}} {
		c, err := e.p.Correction(e.ctx, x.id)
		e.ok("Correction", err)
		if c.RejectionID != x.rejection || c.ManualPurge != x.manual {
			e.Errorf("the adopted delete %s is the rejection %q's (manual purge %v), want %q's (%v)", x.id, c.RejectionID, c.ManualPurge,
				x.rejection, x.manual)
		}
	}

	if _, err := e.rs.RelinkHidden(e.ctx); err != nil {
		e.Fatalf("RelinkHidden: %v", err)
	}
	if _, err := e.rej().SettleRejectionTargets(e.ctx, a.ID, at(200)); err != nil {
		e.Fatalf("SettleRejectionTargets: %v", err)
	}
	targets, err := e.rej().RejectionTargets(e.ctx, a.ID, 0, 10)
	e.ok("RejectionTargets", err)
	want := []struct {
		correction string
		outcome    tenant.RejectionOutcome
	}{{named, tenant.RejectionTargetApplied}, {"", tenant.RejectionUndecided}, {"", tenant.RejectionUndecided}, {"", tenant.RejectionUndecided}}
	if len(targets) != len(want) {
		e.Fatalf("rejection a has %d targets, want %d", len(targets), len(want))
	}
	for i, t := range targets {
		if t.Correction != want[i].correction || t.Outcome != want[i].outcome {
			e.Errorf("target %d of rejection a is %q with the delete %q, want %q with %q", t.Ord, t.Outcome, t.Correction, want[i].outcome,
				want[i].correction)
		}
	}
	got, err := e.rej().Rejection(e.ctx, b.ID)
	e.ok("Rejection", err)
	if got.NoteCorrection != note {
		e.Errorf("the retention note's rejection names its own delete %q, want %q", got.NoteCorrection, note)
	}
	// Run again, it links nothing more.
	if n, err := e.rs.RelinkHidden(e.ctx); err != nil || n != 0 {
		e.Errorf("RelinkHidden run again changed %d rows (%v), want none", n, err)
	}
}
