// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The Series and SOP Instance UIDs of the extra series archiveSeriesForMove
// adds to the MR study (PS3.5 B.2: UUID-derived OIDs, none a corpus file holds).
const (
	seriesBUID  = "2.25.300300300300300301"
	seriesBSOP  = "2.25.300300300300300302"
	seriesCUID  = "2.25.300300300300300303"
	seriesCSOPa = "2.25.300300300300300304"
	seriesCSOPb = "2.25.300300300300300305"
)

// archiveSeriesForMove archives one MR study of three series (the corpus
// file alone, the same study with another series of one instance, and a
// third series of two instances) and the CT patient, and returns the two
// patients. The study holds four instances.
func (r *rig) archiveSeriesForMove() moveRig {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(corpusDir, "MR_small.dcm"))
	if err != nil {
		r.t.Fatal(err)
	}
	variant := func(seriesUID, sop string) []byte {
		out, err := rewriteUIDs(b, map[uint32]string{0x0020000E: seriesUID, 0x00080018: sop})
		if err != nil {
			r.t.Fatal(err)
		}
		return out
	}
	p := r.pipeline()
	r.accept(p, "MR_small.dcm", "ct2n-6293.dcm", "ct2n-6924.dcm")
	r.acceptBytes(p, variant(seriesBUID, seriesBSOP))
	r.acceptBytes(p, variant(seriesCUID, seriesCSOPa))
	r.acceptBytes(p, variant(seriesCUID, seriesCSOPb))
	r.waitEnded()
	if err := p.Stop(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	var m moveRig
	for _, s := range r.seriesList() {
		if s.SeriesUID == seriesBUID {
			m.from, m.study = s.PatientLabel, s.StudyLabel
		}
	}
	for _, s := range r.seriesList() {
		if s.PatientLabel != m.from {
			m.to = s.PatientLabel
		}
	}
	if m.from == "" || m.to == "" {
		r.t.Fatalf("the archive gives no two patients to move between: %+v", r.seriesList())
	}
	return m
}

// seriesMerge archives the three series and merges their patient into the CT
// patient, asking for the identity rewrite and making none. e's edit bound
// is set before the merge.
func (r *rig) seriesMerge(e *Engine, bound int64) (tenant.Correction, []tenant.CorrectionSeries) {
	r.t.Helper()
	m := r.archiveSeriesForMove()
	e.SetEditBound(bound)
	c, err := r.moveNow(e, tenant.CorrectionTarget{Patient: m.from}, m.to, true)
	if err != nil || c.State != record.StateCommitted || !c.RewriteIdentity {
		r.t.Fatalf("the merge = %+v, %v", c, err)
	}
	seriesList, err := r.p.CorrectionSeries(r.ctx, c.ID)
	if err != nil || len(seriesList) != 3 {
		r.t.Fatalf("the merge moved %d series, %v; want 3", len(seriesList), err)
	}
	return c, seriesList
}

// tiedEdits returns the edits made for the move's identity rewrite, by the
// label of the series each changed, oldest first.
func (r *rig) tiedEdits(moveID string) map[string][]tenant.Correction {
	r.t.Helper()
	list, _, err := r.p.ListCorrections(r.ctx, tenant.CorrectionFilter{Kinds: []record.Kind{record.KindEdit}}, pageAll)
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string][]tenant.Correction{}
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].IdentityMove == moveID {
			out[list[i].Target.Series] = append(out[list[i].Target.Series], list[i])
		}
	}
	return out
}

// TestMoveRewriteEditsASessionPastTheBoundAScanAtATime guards a study of
// more instances than one edit changes (the bound lowered to 2 for a study
// of 4): each series gets its own edit tied to the move, found by its labels
// and not as the study's, and every series ends with the destination's
// identity, the rewrite recorded made.
func TestMoveRewriteEditsASessionPastTheBoundAScanAtATime(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		e := r.editEngine()
		c, seriesList := r.seriesMerge(e, 2)
		made, err := e.RewriteIdentity(r.ctx, c.ID)
		if err != nil || len(made) != 3 {
			t.Fatalf("the rewrite made %d edits, %v; want one per series", len(made), err)
		}
		study := seriesList[0].NewPath.Study
		for _, s := range seriesList {
			ed := r.identityEditOf(c.ID, study, s.NewPath.Series)
			if ed.State != record.StateCommitted || ed.Target.Series != s.NewPath.Series || ed.Level != record.LevelSeries {
				t.Fatalf("series %s: the move's edit is %+v, want a committed edit of that series", s.NewPath.Series, ed)
			}
		}
		if _, found, err := r.p.IdentityEdit(r.ctx, c.ID, study, ""); err != nil || found {
			t.Fatalf("an edit of the whole study is found (%v, %v); each series has its own", found, err)
		}
		if got := r.state(c.ID); got.RewriteIdentity || got.IdentityRefused != "" {
			t.Fatalf("the move is owed %v, refused for %q; want made", got.RewriteIdentity, got.IdentityRefused)
		}
		r.wantMovedIdentity(t, e, c.ID)
	})
}

// TestMoveRewriteLeavesAScanThatHoldsTheIdentity guards a series of a split
// study that already holds the destination's identity (its edit was made
// before): the rewrite edits the other two and edits that one no more.
func TestMoveRewriteLeavesAScanThatHoldsTheIdentity(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		e := r.editEngine()
		c, seriesList := r.seriesMerge(e, 2)
		dest, err := e.destinationIdentity(r.ctx, c.ToLabel, seriesList)
		if err != nil {
			t.Fatal(err)
		}
		changes := []EditChange{{Tag: tagPatientID, Value: dest.id}, {Tag: tagIssuer, Remove: true}}
		done := seriesList[1]
		if _, err := e.editIdentity(r.ctx, c, tenant.CorrectionTarget{Patient: c.ToLabel, Study: done.NewPath.Study, Series: done.NewPath.Series},
			changes); err != nil {
			t.Fatal(err)
		}
		made, err := e.RewriteIdentity(r.ctx, c.ID)
		if err != nil || len(made) != 2 {
			t.Fatalf("the rewrite made %d edits, %v; want the two series left", len(made), err)
		}
		if n := len(r.tiedEdits(c.ID)[done.NewPath.Series]); n != 1 {
			t.Fatalf("the series that held the identity has %d edits, want its one", n)
		}
		r.wantMovedIdentity(t, e, c.ID)
	})
}

// TestMoveRewriteOfSplitStudyResumesAfterAStop guards a rewrite of a split
// study that stops with one series' edit prepared: the restart abandons that
// edit and the pass makes it again, while the series edited before and after
// the stop are not edited twice.
func TestMoveRewriteOfSplitStudyResumesAfterAStop(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		c, _ := r.seriesMerge(r.editEngine(), 2)
		stopped := r.editEngine()
		stopped.SetEditBound(2)
		objects := 0
		stopped.SetCrashAt(func(step string) error {
			if step == "object" {
				objects++
				if objects == 2 {
					return fault.New(fault.Unavailable, "storage does not answer")
				}
			}
			return nil
		})
		if _, err := stopped.RewriteIdentity(r.ctx, c.ID); fault.KindOf(err) != fault.Unavailable {
			t.Fatalf("the rewrite with a storage that stops = %v, want unavailable", err)
		}
		if !r.state(c.ID).RewriteIdentity {
			t.Fatal("the rewrite is recorded made though an edit stopped")
		}
		next := r.editEngine()
		next.SetEditBound(2)
		if err := next.Recover(r.ctx); err != nil {
			t.Fatal(err)
		}
		if err := next.RewriteOwed(r.ctx); err != nil {
			t.Fatal(err)
		}
		if r.state(c.ID).RewriteIdentity {
			t.Fatal("the pass after the restart left the rewrite owed")
		}
		redone, total := 0, 0
		for series, eds := range r.tiedEdits(c.ID) {
			total += len(eds)
			last := eds[len(eds)-1]
			if last.State != record.StateCommitted {
				t.Fatalf("series %s: the last edit is %s, want committed", series, last.State)
			}
			if len(eds) == 2 {
				redone++
				if eds[0].State != record.StateAbandoned {
					t.Fatalf("series %s: the stopped edit is %s, want abandoned", series, eds[0].State)
				}
			}
		}
		if redone != 1 || total != 4 {
			t.Fatalf("%d series were edited twice and %d edits were made; want one series twice and 4 edits", redone, total)
		}
		r.wantMovedIdentity(t, next, c.ID)
	})
}

// TestMoveRewriteRefusesAScanPastTheBound guards a split study with one
// series of more instances than one edit changes (the bound lowered to 1, the
// third series holding 2): the other two series are rewritten, that one keeps its
// identity, and the move records the refusal with its fixed phrase.
func TestMoveRewriteRefusesAScanPastTheBound(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		e := r.editEngine()
		c, seriesList := r.seriesMerge(e, 1)
		made, err := e.RewriteIdentity(r.ctx, c.ID)
		if err != nil || len(made) != 2 {
			t.Fatalf("the rewrite made %d edits, %v; want the two small series", len(made), err)
		}
		if got := r.state(c.ID); got.RewriteIdentity || got.IdentityRefused != tenant.IdentityRefusedTooLarge {
			t.Fatalf("the move is owed %v, refused for %q; want not owed, refused for %q", got.RewriteIdentity, got.IdentityRefused,
				tenant.IdentityRefusedTooLarge)
		}
		for _, s := range seriesList {
			id, err := e.identityOf(r.ctx, s.Storage, s.NewPath)
			if err != nil {
				t.Fatal(err)
			}
			large := s.SeriesUID == seriesCUID
			if (id.id == ctPatientID) == large {
				t.Fatalf("series %s (large %v) holds the Patient ID %q; only the small series take %s", s.NewPath.Series, large, id.id, ctPatientID)
			}
			if _, found, err := r.p.IdentityEdit(r.ctx, c.ID, s.NewPath.Study, s.NewPath.Series); err != nil || found == large {
				t.Fatalf("series %s (large %v): an edit found %v, %v", s.NewPath.Series, large, found, err)
			}
		}
	})
}
