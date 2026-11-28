package correct

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The Series and SOP Instance UIDs of the extra scans archiveScansForMove
// adds to the MR study (PS3.5 B.2: UUID-derived OIDs, none a corpus file holds).
const (
	scanBSeries = "2.25.300300300300300301"
	scanBSOP    = "2.25.300300300300300302"
	scanCSeries = "2.25.300300300300300303"
	scanCSOPa   = "2.25.300300300300300304"
	scanCSOPb   = "2.25.300300300300300305"
)

// archiveScansForMove archives one MR session of three scans (the corpus
// file alone, the same study with another series of one instance, and a
// third series of two instances) and the CT subject, and returns the two
// subjects. The session holds four instances.
func (r *rig) archiveScansForMove() moveRig {
	r.t.Helper()
	b, err := os.ReadFile(filepath.Join(corpusDir, "MR_small.dcm"))
	if err != nil {
		r.t.Fatal(err)
	}
	variant := func(series, sop string) []byte {
		out, err := rewriteUIDs(b, map[uint32]string{0x0020000E: series, 0x00080018: sop})
		if err != nil {
			r.t.Fatal(err)
		}
		return out
	}
	p := r.pipeline()
	r.accept(p, "MR_small.dcm", "ct2n-6293.dcm", "ct2n-6924.dcm")
	r.acceptBytes(p, variant(scanBSeries, scanBSOP))
	r.acceptBytes(p, variant(scanCSeries, scanCSOPa))
	r.acceptBytes(p, variant(scanCSeries, scanCSOPb))
	r.waitEnded()
	if err := p.Stop(r.ctx); err != nil {
		r.t.Fatal(err)
	}
	var m moveRig
	for _, s := range r.scans() {
		if s.SeriesUID == scanBSeries {
			m.from, m.session = s.SubjectLabel, s.SessionLabel
		}
	}
	for _, s := range r.scans() {
		if s.SubjectLabel != m.from {
			m.to = s.SubjectLabel
		}
	}
	if m.from == "" || m.to == "" {
		r.t.Fatalf("the archive gives no two subjects to move between: %+v", r.scans())
	}
	return m
}

// scanMerge archives the three scans and merges their subject into the CT
// subject, asking for the identity rewrite and making none. e's edit bound
// is set before the merge.
func (r *rig) scanMerge(e *Engine, bound int64) (tenant.Correction, []tenant.CorrectionScan) {
	r.t.Helper()
	m := r.archiveScansForMove()
	e.SetEditBound(bound)
	c, err := r.moveNow(e, tenant.CorrectionTarget{Subject: m.from}, m.to, true)
	if err != nil || c.State != record.StateCommitted || !c.RewriteIdentity {
		r.t.Fatalf("the merge = %+v, %v", c, err)
	}
	scans, err := r.p.CorrectionScans(r.ctx, c.ID)
	if err != nil || len(scans) != 3 {
		r.t.Fatalf("the merge moved %d scans, %v; want 3", len(scans), err)
	}
	return c, scans
}

// tiedEdits returns the edits made for the move's identity rewrite, by the
// label of the scan each changed, oldest first.
func (r *rig) tiedEdits(moveID string) map[string][]tenant.Correction {
	r.t.Helper()
	list, _, err := r.p.ListCorrections(r.ctx, tenant.CorrectionFilter{Kinds: []record.Kind{record.KindEdit}}, pageAll)
	if err != nil {
		r.t.Fatal(err)
	}
	out := map[string][]tenant.Correction{}
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].IdentityMove == moveID {
			out[list[i].Target.Scan] = append(out[list[i].Target.Scan], list[i])
		}
	}
	return out
}

// TestMoveRewriteEditsASessionPastTheBoundAScanAtATime guards a session of
// more instances than one edit changes (the bound lowered to 2 for a session
// of 4): each scan gets its own edit tied to the move, found by its labels
// and not as the session's, and every scan ends with the destination's
// identity, the rewrite recorded made.
func TestMoveRewriteEditsASessionPastTheBoundAScanAtATime(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		e := r.editEngine()
		c, scans := r.scanMerge(e, 2)
		made, err := e.RewriteIdentity(r.ctx, c.ID)
		if err != nil || len(made) != 3 {
			t.Fatalf("the rewrite made %d edits, %v; want one per scan", len(made), err)
		}
		session := scans[0].NewPath.Session
		for _, s := range scans {
			ed := r.identityEditOf(c.ID, session, s.NewPath.Scan)
			if ed.State != record.StateCommitted || ed.Target.Scan != s.NewPath.Scan || ed.Level != record.LevelScan {
				t.Fatalf("scan %s: the move's edit is %+v, want a committed edit of that scan", s.NewPath.Scan, ed)
			}
		}
		if _, found, err := r.p.IdentityEdit(r.ctx, c.ID, session, ""); err != nil || found {
			t.Fatalf("an edit of the whole session is found (%v, %v); each scan has its own", found, err)
		}
		if got := r.state(c.ID); got.RewriteIdentity || got.IdentityRefused != "" {
			t.Fatalf("the move is owed %v, refused for %q; want made", got.RewriteIdentity, got.IdentityRefused)
		}
		r.wantMovedIdentity(t, e, c.ID)
	})
}

// TestMoveRewriteLeavesAScanThatHoldsTheIdentity guards a scan of a split
// session that already holds the destination's identity (its edit was made
// before): the rewrite edits the other two and edits that one no more.
func TestMoveRewriteLeavesAScanThatHoldsTheIdentity(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		e := r.editEngine()
		c, scans := r.scanMerge(e, 2)
		dest, err := e.destinationIdentity(r.ctx, c.ToLabel, scans)
		if err != nil {
			t.Fatal(err)
		}
		changes := []EditChange{{Tag: tagPatientID, Value: dest.id}, {Tag: tagIssuer, Remove: true}}
		done := scans[1]
		if _, err := e.editIdentity(r.ctx, c, tenant.CorrectionTarget{Subject: c.ToLabel, Session: done.NewPath.Session, Scan: done.NewPath.Scan},
			changes); err != nil {
			t.Fatal(err)
		}
		made, err := e.RewriteIdentity(r.ctx, c.ID)
		if err != nil || len(made) != 2 {
			t.Fatalf("the rewrite made %d edits, %v; want the two scans left", len(made), err)
		}
		if n := len(r.tiedEdits(c.ID)[done.NewPath.Scan]); n != 1 {
			t.Fatalf("the scan that held the identity has %d edits, want its one", n)
		}
		r.wantMovedIdentity(t, e, c.ID)
	})
}

// TestMoveRewriteOfSplitSessionResumesAfterAStop guards a rewrite of a split
// session that stops with one scan's edit prepared: the restart abandons that
// edit and the pass makes it again, while the scans edited before and after
// the stop are not edited twice.
func TestMoveRewriteOfSplitSessionResumesAfterAStop(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		c, _ := r.scanMerge(r.editEngine(), 2)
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
		for scan, eds := range r.tiedEdits(c.ID) {
			total += len(eds)
			last := eds[len(eds)-1]
			if last.State != record.StateCommitted {
				t.Fatalf("scan %s: the last edit is %s, want committed", scan, last.State)
			}
			if len(eds) == 2 {
				redone++
				if eds[0].State != record.StateAbandoned {
					t.Fatalf("scan %s: the stopped edit is %s, want abandoned", scan, eds[0].State)
				}
			}
		}
		if redone != 1 || total != 4 {
			t.Fatalf("%d scans were edited twice and %d edits were made; want one scan twice and 4 edits", redone, total)
		}
		r.wantMovedIdentity(t, next, c.ID)
	})
}

// TestMoveRewriteRefusesAScanPastTheBound guards a split session with one
// scan of more instances than one edit changes (the bound lowered to 1, the
// third scan holding 2): the other two scans are rewritten, that one keeps its
// identity, and the move records the refusal with its fixed phrase.
func TestMoveRewriteRefusesAScanPastTheBound(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		e := r.editEngine()
		c, scans := r.scanMerge(e, 1)
		made, err := e.RewriteIdentity(r.ctx, c.ID)
		if err != nil || len(made) != 2 {
			t.Fatalf("the rewrite made %d edits, %v; want the two small scans", len(made), err)
		}
		if got := r.state(c.ID); got.RewriteIdentity || got.IdentityRefused != tenant.IdentityRefusedTooLarge {
			t.Fatalf("the move is owed %v, refused for %q; want not owed, refused for %q", got.RewriteIdentity, got.IdentityRefused,
				tenant.IdentityRefusedTooLarge)
		}
		for _, s := range scans {
			id, err := e.identityOf(r.ctx, s.Storage, s.NewPath)
			if err != nil {
				t.Fatal(err)
			}
			large := s.SeriesUID == scanCSeries
			if (id.id == ctPatientID) == large {
				t.Fatalf("scan %s (large %v) holds the Patient ID %q; only the small scans take %s", s.NewPath.Scan, large, id.id, ctPatientID)
			}
			if _, found, err := r.p.IdentityEdit(r.ctx, c.ID, s.NewPath.Session, s.NewPath.Scan); err != nil || found == large {
				t.Fatalf("scan %s (large %v): an edit found %v, %v", s.NewPath.Scan, large, found, err)
			}
		}
	})
}
