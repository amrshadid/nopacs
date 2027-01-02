// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"
	"time"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestListSearchAttributesSaysHowManySeriesASearchMisses guards the number
// of series whose search values are still to be read again: none at first,
// one after a delete whose next file's values were not read. A masked key is
// answered none of it, and told so, while the tenant's mask is off, since
// the number counts series archived as received too; with the mask on it is
// answered it. The count of series a backfill skipped is withheld the same
// way, on the attributes of series and on those of instances.
func TestListSearchAttributesSaysHowManySeriesASearchMisses(t *testing.T) {
	t.Parallel()
	f, a, path, _ := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	want := func(when string, as caller, owing int64, withheld bool) {
		t.Helper()
		r := mustCall[*v1.ListSearchAttributesResponse](t, "ListSearchAttributes",
			call(f.as(as).search.ListSearchAttributes, &v1.ListSearchAttributesRequest{Tenant: "lab1"}))
		if r.GetSeriesOwing() != owing || r.GetCountsWithheld() != withheld {
			t.Errorf("%s: %d series owing, withheld %v, want %d, %v", when, r.GetSeriesOwing(), r.GetCountsWithheld(), owing, withheld)
		}
		for _, a := range append(r.GetAttributes(), r.GetInstanceAttributes()...) {
			if a.GetCountsWithheld() != withheld {
				t.Errorf("%s: %s says its count is withheld: %v, want %v", when, a.GetField(), a.GetCountsWithheld(), withheld)
			}
		}
	}
	want("before the delete", f.lab1Reader, 0, false)

	target := tenant.CorrectionTarget{Patient: path.Patient, Study: path.Study, Series: path.Series, Instance: a.held(t, path)[0].SOPInstanceUID}
	now := time.Now()
	preview, err := a.p.PreviewDelete(ctx, target, now)
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := a.p.PrepareCorrection(ctx, tenant.CorrectionPrepare{ID: "01ktest0000000000000000001", Kind: record.KindDelete, Target: target,
		Confirm: preview.Confirm, Reason: "the wrong image", Now: now},
		master.AuditEntry{ID: "owing-1", Time: now, Method: "Test", TenantName: "lab1", Outcome: master.OutcomeDone}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.p.CommitCorrection(ctx, tenant.CorrectionCommit{ID: c.ID, Now: now, Grace: time.Hour, SearchUnread: true}); err != nil {
		t.Fatal(err)
	}
	want("after the delete", f.lab1Reader, 1, false)
	want("after the delete, a masked key", masked, 0, true)
	f.setSetting(tenantScope("lab1"), settings.Mask, settings.MaskOn)
	want("after the delete, a masked key behind the mask", masked, 1, false)
}
