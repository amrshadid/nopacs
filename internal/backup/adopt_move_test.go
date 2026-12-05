// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRestoreAdoptsAMerge guards a merge made after the backup, which the
// restore adopts from its record alone: the rebuilt catalog files every
// study of the merged patient under the destination and holds no row of
// the merged patient; the merge is committed and unresolved; a lookup by
// an old label answers where the data is now; and an admin's purge removes
// the old tree and keeps the objects the catalog names, on each database
// type.
func TestRestoreAdoptsAMerge(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		r := newRig(t, pg)
		r.archive(studyFiles...)
		page, err := r.p.ListSeries(r.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1000})
		if err != nil {
			t.Fatal(err)
		}
		var patients []string
		var from label.Path
		for _, s := range page.Items {
			if !slices.Contains(patients, s.PatientLabel) {
				patients = append(patients, s.PatientLabel)
			}
		}
		if len(patients) < 2 {
			t.Fatalf("the corpus gives %d patients, want two", len(patients))
		}
		for _, s := range page.Items {
			if s.PatientLabel == patients[0] {
				from = label.Path{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label}
			}
		}
		path, _ := r.backup()
		e := r.engine()
		target := tenant.CorrectionTarget{Patient: patients[0]}
		pv, err := e.PreviewMove(r.ctx, target, patients[1])
		if err != nil {
			t.Fatal(err)
		}
		c, err := e.Move(r.ctx, correct.MoveRequest{Target: target, To: patients[1], Reason: "one patient under two ids", Confirm: pv.Confirm,
			Audit: r.audit()})
		if err != nil {
			t.Fatal(err)
		}
		if c, err = e.ContinueRelabel(r.ctx, c.ID); err != nil || c.State != record.StateCommitted {
			t.Fatalf("the merge is %s (%v), want committed", c.State, err)
		}
		if _, err := r.restoreFresh(path); err != nil {
			t.Fatalf("the restore failed: %v", err)
		}
		if err := r.engine().Recover(r.ctx); err != nil {
			t.Fatal(err)
		}
		got, err := r.p.Correction(r.ctx, c.ID)
		if err != nil || got.Kind != record.KindMove || got.State != record.StateCommitted || !got.Unresolved || got.ToLabel != patients[1] {
			t.Fatalf("after the restore the merge is %+v (%v); want committed, unresolved", got, err)
		}
		if _, err := r.p.CatalogPatient(r.ctx, patients[0]); err == nil {
			t.Fatal("after the restore the merged patient is in the catalog")
		}
		to := tenant.MovedPath(from, patients[1])
		if _, err := r.p.CatalogSeries(r.ctx, to); err != nil {
			t.Fatalf("after the restore the merged series is not under the destination: %v", err)
		}
		if p, found, err := r.p.RelabeledTo(r.ctx, from); err != nil || !found || p.To != to {
			t.Fatalf("after the restore a lookup by the old labels answers %+v, %v, %v", p, found, err)
		}
		held, _, err := r.p.ListHeldInstances(r.ctx, to, master.Page{Limit: 1000})
		if err != nil || len(held) == 0 {
			t.Fatalf("the merged series holds %d instances (%v)", len(held), err)
		}
		if p, err := r.engine().PurgeNow(r.ctx, c.ID, r.audit(), nil); err != nil || p.State != record.StatePurged {
			t.Fatalf("the merge's purge is %s (%v), want purged", p.State, err)
		}
		keys := r.storedKeys()
		for _, in := range held {
			old, _ := layout.InstanceKey(from, in.SOPInstanceUID)
			if slices.Contains(keys, old) {
				t.Errorf("the purge left the old object %s", old)
			}
			if !slices.Contains(keys, in.Key) {
				t.Errorf("the purge removed %s, which the catalog names", in.Key)
			}
		}
	})
}
