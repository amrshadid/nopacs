// SPDX-License-Identifier: Apache-2.0

package frames

import (
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPassFillsTheValuesOfSeriesListedWithout guards the pass's fill of the
// catalog's header values: a series the catalog lists without a modality,
// whether its sidecar is of version 1 or already of this version, is given
// the values the header of its sidecar's first line's file holds (as
// pydicom reads them: SC_rgb_rle_2frame.dcm Study Date 20170101, Modality
// OT, Series Number 1; MR_small.dcm 20040826, MR, 1, no description); a
// series listed with its values is not asked for and its file not read; a
// series whose file is missing is left as it is without failing the pass;
// and a pass run again asks nothing of the series filled.
func TestPassFillsTheValuesOfSeriesListedWithout(t *testing.T) {
	a := newArchive(t)
	seriesD := label.Path{Patient: "S3", Study: "E1", Series: "D"}
	a.series(seriesA, true, filesA...)
	a.unvalued(seriesA)
	a.series(seriesB, false, file{name: "MR_small.dcm", uid: "1.2.4.1"})
	a.unvalued(seriesB)
	a.series(seriesC, false, file{name: "MR_small.dcm", uid: "1.2.6.1"})
	a.series(seriesD, false, file{name: "MR_small.dcm", uid: "1.2.7.1", missing: true})
	a.unvalued(seriesD)

	rep, err := Run(a.ctx, a.config())
	if err != nil {
		t.Fatal(err)
	}
	if rep.SeriesFilled != 2 || rep.SeriesDone != 1 {
		t.Errorf("report %+v, want two series filled and the one of version 1 given its tables", rep)
	}
	want := []fillAsked{
		{seriesUID: seriesUIDOf(0), values: tenant.SeriesValues{StudyDate: "20170101", Modality: "OT", SeriesNumber: 1, HasSeriesNumber: true}},
		{seriesUID: seriesUIDOf(1), values: tenant.SeriesValues{StudyDate: "20040826", Modality: "MR", SeriesNumber: 1, HasSeriesNumber: true}},
	}
	if !slices.Equal(a.cat.fills, want) {
		t.Errorf("fills asked %+v, want %+v", a.cat.fills, want)
	}
	key, _ := layout.InstanceKey(seriesC, "1.2.6.1")
	if n := len(a.store.reads[key]); n != 0 {
		t.Errorf("the file of a series listed with its values was read %d times", n)
	}

	a.cat.fills = nil
	rep, err = Run(a.ctx, a.config())
	if err != nil || rep.SeriesFilled != 0 || len(a.cat.fills) != 0 {
		t.Errorf("a pass run again: %+v, %v, fills %+v", rep, err, a.cat.fills)
	}
}
