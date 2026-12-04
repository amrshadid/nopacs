// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testMoveOwedIdentity guards the list of the identity rewrites a move
// asked for and not yet made (tenant.Moves.OwedIdentityRewrites): a move
// still prepared, or one that asked none, is not listed; a committed one
// that asked is, until IdentityRewritten records it made or IdentityRefused
// records it refused for good with its fixed phrase, which a read answers.
func testMoveOwedIdentity(e *cenv) {
	e.setupMove()
	m := e.p.(tenant.Moves)
	owed := func(when string, want ...string) {
		e.Helper()
		got, err := m.OwedIdentityRewrites(e.ctx, "", 100)
		e.ok("OwedIdentityRewrites "+when, err)
		if len(got) != len(want) {
			e.Fatalf("the rewrites owed %s are %d, want %d", when, len(got), len(want))
		}
		for i, c := range got {
			if c.ID != want[i] || !c.RewriteIdentity {
				e.Fatalf("the rewrite owed %s is %+v, want %s", when, c, want[i])
			}
		}
	}
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}
	p, err := e.p.PreviewMove(e.ctx, target, "pat-02", at(500))
	e.ok("PreviewMove", err)
	c, made, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(500), Kind: record.KindMove, Target: target,
		ToLabel: "pat-02", Reason: "filed under the wrong patient", Confirm: p.Confirm, RewriteIdentity: true, Now: at(501)}, e.audit(), nil)
	e.ok("PrepareCorrection of a move asking its identity rewritten", err)
	if !made || !c.RewriteIdentity {
		e.Fatalf("a new move asking its identity rewritten is %+v", c)
	}
	owed("while the move is prepared")
	e.commitMove(c, 510)
	owed("once the move is published", c.ID)
	_, err = m.OwedIdentityRewrites(e.ctx, "", 0)
	e.wantKind("a limit of none", err, fault.Invalid)
	e.wantKind("a refusal for a phrase of the caller's", m.IdentityRefused(e.ctx, c.ID, "a value"), fault.Invalid)
	owed("after a refusal that was not recorded", c.ID)
	e.ok("IdentityRefused", m.IdentityRefused(e.ctx, c.ID, tenant.IdentityRefusedProfile))
	owed("once the rewrite is refused for good")
	got, err := e.p.Correction(e.ctx, c.ID)
	e.ok("Correction", err)
	if got.RewriteIdentity || got.IdentityRefused != tenant.IdentityRefusedProfile {
		e.Fatalf("a refused rewrite is answered as %+v", got)
	}
	e.wantKind("a refusal of a correction the tenant lacks", m.IdentityRefused(e.ctx, "01jd5x7k2m3n4p5q6r7s8t9v0w",
		tenant.IdentityRefusedProfile), fault.NotFound)
}

// testMoveIdentityEdit guards how a move's identity rewrite finds its own
// edits (tenant.Moves.IdentityEdit): by the move's id and the study and
// series an edit changed, among any number of edits made for nothing to do
// with it; the latest of them is answered in whatever state it is; an edit
// is tied to a committed move only, and of the patient the move filed its
// studies under; only an edit of a patient, study or series is.
func testMoveIdentityEdit(e *cenv) {
	e.setupMove()
	m := e.p.(tenant.Moves)
	c, made, err := e.prepareMove(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "pat-02", 500)
	e.ok("PrepareCorrection of a move", err)
	if !made {
		e.Fatal("a new move was not made")
	}
	moved := tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-1"}
	e.commitMove(c, 510)

	find := func(when, move, study, series string) (tenant.Correction, bool) {
		e.Helper()
		got, found, err := m.IdentityEdit(e.ctx, move, study, series)
		e.ok("IdentityEdit "+when, err)
		return got, found
	}
	if _, found := find("before any edit", c.ID, "stu-1", ""); found {
		e.Fatal("an edit is answered for a move nothing was edited for")
	}

	// Many edits that are none of the move's: made and abandoned.
	other := tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-9"}
	for i := 0; i < 30; i++ {
		u, _, err := e.prepareEdit(other, 520+i)
		e.ok("PrepareCorrection of an unrelated edit", err)
		_, err = e.p.AbandonCorrection(e.ctx, u.ID, "left for the test", at(520+i))
		e.ok("AbandonCorrection", err)
	}
	if _, found := find("among unrelated edits", c.ID, "stu-1", ""); found {
		e.Fatal("an unrelated edit is answered as the move's")
	}

	first, _, err := e.prepareEditFor(moved, c.ID, 600)
	e.ok("PrepareCorrection of an edit made for the move", err)
	if first.IdentityMove != c.ID {
		e.Fatalf("an edit made for a move answers IdentityMove %q, want %s", first.IdentityMove, c.ID)
	}
	got, found := find("of a prepared edit", c.ID, "stu-1", "")
	if !found || got.ID != first.ID || got.State != record.StatePrepared || got.IdentityMove != c.ID {
		e.Fatalf("the move's edit of its study is %+v (found %v), want %s prepared", got, found, first.ID)
	}
	if _, found := find("of another series", c.ID, "stu-1", "ser-x"); found {
		e.Fatal("an edit of a study is answered for one of its series")
	}
	if _, found := find("of another study", c.ID, "stu-9", ""); found {
		e.Fatal("an edit of one study is answered for another")
	}
	if _, found := find("of another move", e.newID(601), "stu-1", ""); found {
		e.Fatal("an edit is answered for a move it was not made for")
	}
	_, _, err = m.IdentityEdit(e.ctx, "not-an-id", "stu-1", "")
	e.wantKind("IdentityEdit of a malformed id", err, fault.Invalid)

	// The latest, whatever its state: an abandoned edit, then its successor.
	_, err = e.p.AbandonCorrection(e.ctx, first.ID, "the storage did not answer", at(605))
	e.ok("AbandonCorrection", err)
	if got, found := find("of an abandoned edit", c.ID, "stu-1", ""); !found || got.ID != first.ID || got.State != record.StateAbandoned ||
		got.StateReason != "the storage did not answer" {
		e.Fatalf("the move's abandoned edit is %+v (found %v)", got, found)
	}
	second, targets, err := e.prepareEditFor(moved, c.ID, 610)
	e.ok("PrepareCorrection of the next edit", err)
	if got, found := find("of the next edit", c.ID, "stu-1", ""); !found || got.ID != second.ID {
		e.Fatalf("the move's latest edit is %+v (found %v), want %s", got, found, second.ID)
	}
	e.commitEdit(second, targets, 620)
	if got, found := find("of a committed edit", c.ID, "stu-1", ""); !found || got.ID != second.ID || got.State != record.StateCommitted {
		e.Fatalf("the move's committed edit is %+v (found %v)", got, found)
	}

	// An edit of one series, as a study of many instances is rewritten.
	seriesLevel := tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-9", Series: "ser-a"}
	seriesEdit, _, err := e.prepareEditFor(seriesLevel, c.ID, 630)
	e.ok("PrepareCorrection of a series' edit made for the move", err)
	if got, found := find("of a series' edit", c.ID, "stu-9", "ser-a"); !found || got.ID != seriesEdit.ID {
		e.Fatalf("the move's edit of a series is %+v (found %v), want %s", got, found, seriesEdit.ID)
	}
	if _, found := find("of the study of a series' edit", c.ID, "stu-9", ""); found {
		e.Fatal("an edit of a series is answered for its study")
	}
	_, err = e.p.AbandonCorrection(e.ctx, seriesEdit.ID, "left for the test", at(635))
	e.ok("AbandonCorrection", err)

	// What an edit made for a move may not be.
	_, _, err = e.prepareEditFor(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, c.ID, 700)
	e.wantKind("an edit of another patient than the move's destination", err, fault.Precondition)
	_, _, err = e.prepareEditFor(tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-9", Series: "ser-a"}, e.newID(701), 702)
	e.wantKind("an edit made for a move the tenant lacks", err, fault.NotFound)
	_, _, err = e.prepareEditFor(tenant.CorrectionTarget{Patient: "pat-02", Study: "stu-9", Series: "ser-a"}, second.ID, 703)
	e.wantKind("an edit made for a correction that is no move", err, fault.Precondition)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(704), Kind: record.KindRelabel,
		Target: tenant.CorrectionTarget{Patient: "pat-02"}, ToLabel: "pat-03", Reason: "r", IdentityMove: c.ID, Now: at(704)}, e.audit(), nil)
	e.wantKind("a relabel made for a move's identity rewrite", err, fault.Invalid)
}
