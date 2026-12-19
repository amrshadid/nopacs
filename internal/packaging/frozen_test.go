// SPDX-License-Identifier: Apache-2.0

package packaging_test

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/packaging"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// oneSeries answers the catalog's reads with one series that holds held.
type oneSeries struct {
	packaging.Reads
	held []tenant.SeriesInstance
}

func (s oneSeries) CatalogSeries(_ context.Context, p label.Path) (tenant.CatalogSeries, error) {
	return tenant.CatalogSeries{PatientLabel: p.Patient, StudyLabel: p.Study, Label: p.Series}, nil
}

func (s oneSeries) ListHeldInstances(context.Context, label.Path, master.Page) ([]tenant.SeriesInstance, string, error) {
	return s.held, "", nil
}

// TestFrozenMembersAreTheirBytes guards a set named with its bytes against a
// catalog that changed after they were read: an instance that has other bytes
// by now, or is gone, is left out and named, the one that has them is taken,
// and an instance the set does not name never joins it.
func TestFrozenMembersAreTheirBytes(t *testing.T) {
	t.Parallel()
	p := label.Path{Patient: "p", Study: "s", Series: "e"}
	sum := func(b byte) tenant.SHA256 { return tenant.SHA256{b} }
	got, err := packaging.Resolve(t.Context(), oneSeries{held: []tenant.SeriesInstance{
		{SOPInstanceUID: "1.1", ArchivedSHA256: sum(1), Length: 10},
		{SOPInstanceUID: "1.2", ArchivedSHA256: sum(9), Length: 10},
		{SOPInstanceUID: "1.9", ArchivedSHA256: sum(5), Length: 10},
	}}, packaging.Spec{Frozen: []packaging.FrozenMember{{Path: p, UID: "1.1", SHA256: sum(1)}, {Path: p, UID: "1.2", SHA256: sum(2)}, {Path: p, UID: "1.3", SHA256: sum(3)}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].Instance.SOPInstanceUID != "1.1" {
		t.Errorf("the set holds %+v, want 1.1 alone", got.Items)
	}
	if len(got.LeftOut) != 2 || got.LeftOut[0].Ref != "1.2" || got.LeftOut[1].Ref != "1.3" || got.LeftOut[0].Reason != packaging.FrozenReason {
		t.Errorf("left out %+v, want 1.2 and 1.3 with why", got.LeftOut)
	}
}
