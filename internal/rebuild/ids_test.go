// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"sync/atomic"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRebuildRestoresTheIDs guards the stable ids across a rebuild from the
// storage: with every catalog row of the tenant's database gone, a replace
// gives each patient, study and series the id it had, read from the series'
// metadata file, so each id still names the same labels and a platform's
// references hold.
func TestRebuildRestoresTheIDs(t *testing.T) {
	drivers(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres)
		r.archive(studyFiles...)
		before := map[tenant.CatalogIDs]string{}
		for _, p := range r.seriesPaths() {
			sc, err := r.p.CatalogSeries(r.ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			ids := tenant.CatalogIDs{Patient: sc.PatientID, Study: sc.StudyID, Series: sc.ID}
			if ids.Validate() != nil || ids.IsZero() {
				t.Fatalf("the series %v was archived with the ids %+v", p, ids)
			}
			before[ids] = p.Patient + "/" + p.Study + "/" + p.Series
		}
		r.forgetCatalog()
		var writes atomic.Int64
		if j, _ := r.run(r.config(&writes), tenant.RebuildReplace); j.State != tenant.JobDone {
			t.Fatalf("the replace ended %+v", j)
		}
		if len(before) == 0 {
			t.Fatal("the rig archived no series")
		}
		for ids, path := range before {
			for _, id := range []string{ids.Patient, ids.Study, ids.Series} {
				ref, err := r.p.ResolveCatalogID(r.ctx, id)
				if err != nil {
					t.Fatalf("after the rebuild the id %s of %s answers %v", id, path, err)
				}
				if ref.IDs.Patient != ids.Patient || (ref.Level != "patient" && ref.IDs.Study != ids.Study) {
					t.Errorf("after the rebuild the id %s names %+v, want a row of %s with the ids %+v", id, ref, path, ids)
				}
			}
			ref, _ := r.p.ResolveCatalogID(r.ctx, ids.Series)
			if got := ref.Path.Patient + "/" + ref.Path.Study + "/" + ref.Path.Series; got != path {
				t.Errorf("after the rebuild the series id %s names %s, want %s", ids.Series, got, path)
			}
		}
	})
}
