// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"os"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// longFrames makes a data set longer than a line of the metadata keeps.
const longFrames = 6000

// TestMoveRewritesTheIdentityOfALongHeader guards the identity rewrite of a
// move when the line it is read from omitted its data set for its length, of
// the study moved or of the destination: it is read from the file and the
// moved files are given the destination's Patient ID, where the rewrite
// stayed owed for good and they kept the old patient's.
func TestMoveRewritesTheIdentityOfALongHeader(t *testing.T) {
	for _, long := range []string{"moved", "destination"} {
		t.Run(long, func(t *testing.T) {
			r := newRig(t, false)
			m, e := r.archiveLongMove(long)
			c, err := r.moveNow(e, tenant.CorrectionTarget{Patient: m.from, Study: m.study}, m.to, true)
			if err != nil {
				t.Fatal(err)
			}
			edits, err := e.RewriteIdentity(r.ctx, c.ID)
			if err != nil || len(edits) != 1 || edits[0].State != record.StateCommitted {
				t.Fatalf("the identity rewrite = %+v, %v; want one edit made", edits, err)
			}
			if got := r.state(c.ID); got.RewriteIdentity || got.IdentityRefused != "" {
				t.Fatalf("the rewrite is owed %v, refused %q; want it made", got.RewriteIdentity, got.IdentityRefused)
			}
			s := r.seriesOf(secondSeriesUID)
			if got, err := e.identityOf(r.ctx, s.Storage, pathOf(s)); err != nil || got.id != ctPatientID {
				t.Fatalf("the moved files name the identity %+v, %v; want %s", got, err, ctPatientID)
			}
		})
	}
}

// TestMoveRewriteIsRefusedWhenNoHeaderAnswers guards the end of a rewrite
// whose identity no file can give: it is recorded refused with its reason,
// which the move answers, and not tried again at every pass.
func TestMoveRewriteIsRefusedWhenNoHeaderAnswers(t *testing.T) {
	for _, long := range []string{"moved", "destination"} {
		t.Run(long, func(t *testing.T) {
			r := newRig(t, false)
			m, e := r.archiveLongMove(long)
			c, err := r.moveNow(e, tenant.CorrectionTarget{Patient: m.from, Study: m.study}, m.to, true)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range r.seriesList() {
				if (s.SeriesUID == secondSeriesUID) != (long == "moved") || s.PatientLabel != m.to {
					continue
				}
				for _, in := range r.held(pathOf(s)) {
					if err := os.Remove(pathUnder(r.root, in.Key)); err != nil {
						t.Fatal(err)
					}
				}
			}
			if edits, err := e.RewriteIdentity(r.ctx, c.ID); err != nil || len(edits) != 0 {
				t.Fatalf("the identity rewrite = %+v, %v; want none made and no error", edits, err)
			}
			if got := r.state(c.ID); got.RewriteIdentity || got.IdentityRefused != tenant.IdentityRefusedUnreadable {
				t.Fatalf("the rewrite is owed %v, refused %q; want it refused as unreadable", got.RewriteIdentity, got.IdentityRefused)
			}
		})
	}
}

// archiveLongMove is archiveForMove with the headers of the study moved, or
// of the destination's files, too long for their lines.
func (r *rig) archiveLongMove(long string) (moveRig, *Engine) {
	r.t.Helper()
	others, moves := corpusBytes(r.t, "MR_small.dcm", "ct2n-6293.dcm", "ct2n-6924.dcm"), secondStudy(r.t)
	if long == "moved" {
		moves = testkit.LongHeader(r.t, moves, longFrames)
	} else {
		others[1], others[2] = testkit.LongHeader(r.t, others[1], longFrames), testkit.LongHeader(r.t, others[2], longFrames)
	}
	return r.archiveMoveOf(others, moves), r.engineWith(func(c *Config) { c.Judge = passAllJudge{} })
}
