// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// searchSeriesOf answers a search of every series of lab1 as c, counted.
func searchSeriesOf(t *testing.T, f *placeFixture, c caller) *v1.SearchResponse {
	t.Helper()
	return mustCall[*v1.SearchResponse](t, "Search", call(f.as(c).search.Search, &v1.SearchRequest{Tenant: "lab1", Count: true, PageSize: 100}))
}

// seriesLabels returns the labels of the series of a search's answer, in
// order.
func seriesLabels(res *v1.SearchResponse) []string {
	var out []string
	for _, s := range res.GetSeries() {
		out = append(out, s.GetPatientLabel()+"/"+s.GetStudyLabel()+"/"+s.GetLabel())
	}
	slices.Sort(out)
	return out
}

// TestMaskedSearchSaysRowsMayBeLeftOut guards originals_may_be_omitted: a
// masked key's search of a tenant whose mask is off, which holds a series
// archived as received and one de-identified, answers the de-identified one
// alone, counted alone, with the field set, so a short or empty answer is
// not read as all there is; a plain reader's answers both with it unset;
// with the tenant's mask on, the masked key's answer holds both rows (the
// one archived as received masked) and the field unset. The field is one
// boolean of the answer, never of a row and never a count.
func TestMaskedSearchSaysRowsMayBeLeftOut(t *testing.T) {
	t.Parallel()
	f, _, raw, clean := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))

	got := searchSeriesOf(t, f, masked)
	want := []string{clean.Patient + "/" + clean.Study + "/" + clean.Series}
	if !got.GetOriginalsMayBeOmitted() || !slices.Equal(seriesLabels(got), want) || got.GetTotalCount() != 1 {
		t.Errorf("a masked key's search answers %v counting %d, originals_may_be_omitted %t; want %v, 1 and true",
			seriesLabels(got), got.GetTotalCount(), got.GetOriginalsMayBeOmitted(), want)
	}
	plain := searchSeriesOf(t, f, f.lab1Reader)
	if plain.GetOriginalsMayBeOmitted() || len(plain.GetSeries()) != 2 || plain.GetTotalCount() != 2 {
		t.Errorf("a plain reader's search answers %v counting %d, originals_may_be_omitted %t; want both series and false",
			seriesLabels(plain), plain.GetTotalCount(), plain.GetOriginalsMayBeOmitted())
	}
	if !slices.Contains(seriesLabels(plain), raw.Patient+"/"+raw.Study+"/"+raw.Series) {
		t.Errorf("a plain reader's search %v lacks the series archived as received", seriesLabels(plain))
	}

	f.setSetting(tenantScope("lab1"), settings.Mask, "on")
	on := mustCall[*v1.SearchResponse](t, "Search", call(f.as(masked).search.Search, &v1.SearchRequest{Tenant: "lab1", PageSize: 100}))
	if on.GetOriginalsMayBeOmitted() || len(on.GetSeries()) != 2 || on.GetMaskNotice() == nil {
		t.Errorf("with the mask on, a masked key's search answers %v, originals_may_be_omitted %t, notice %v; want both series, false and a notice",
			seriesLabels(on), on.GetOriginalsMayBeOmitted(), on.GetMaskNotice())
	}
}

// TestMaskedSearchMaySayRowsAreLeftOutOfAWholeTenant guards the meaning of
// originals_may_be_omitted where the tenant holds no series archived as
// received: the field says rows may have been left out, not that they were,
// and is set from the key and the tenant's mask alone, so a masked key's
// search of a tenant whose every series was de-identified answers every
// series with it set; that it is set whether or not such a row exists is
// what keeps it from telling whether one does.
func TestMaskedSearchMaySayRowsAreLeftOutOfAWholeTenant(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	deid := f.deidReceiver(t, "deid1", 11121, basicDocument())
	a := receiveArchiveAt(t, f, deid, [][]byte{corpusFile(t, "MR_small.dcm")})
	a.settle(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	got, plain := searchSeriesOf(t, f, masked), searchSeriesOf(t, f, f.lab1Reader)
	if !got.GetOriginalsMayBeOmitted() || len(got.GetSeries()) != 1 || !slices.Equal(seriesLabels(got), seriesLabels(plain)) {
		t.Errorf("a masked key's search answers %v, originals_may_be_omitted %t; want the one series %v and true",
			seriesLabels(got), got.GetOriginalsMayBeOmitted(), seriesLabels(plain))
	}
	if plain.GetOriginalsMayBeOmitted() {
		t.Error("a plain reader's search says rows may be left out")
	}
}

// TestSearchAnswersASeriesDefacing guards Series.defacing in a search's
// answer: a series whose reception recorded its defacing is answered with
// it by a search of series, the same record ListSeries answers for the same
// series, to a plain reader and to a masked key (what defacing did names no
// value of a file); without withDefacing in the search the field stays
// empty.
func TestSearchAnswersASeriesDefacing(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	files, _ := metaFiles(t)
	receiveArchiveVia(t, f, files, func(p tenant.Pipeline) tenant.Pipeline { return defacingInjector{Pipeline: p} })
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	f.setSetting(tenantScope("lab1"), settings.Mask, "on")
	for name, as := range map[string]caller{"a plain reader": f.lab1Reader, "a masked key": masked} {
		listed := map[string]*v1.Defacing{}
		for _, s := range mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(f.as(as).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", PageSize: 100})).GetSeries() {
			listed[s.GetId()] = s.GetDefacing()
		}
		found := mustCall[*v1.SearchResponse](t, "Search", call(f.as(as).search.Search, &v1.SearchRequest{Tenant: "lab1", PageSize: 100})).GetSeries()
		if len(found) == 0 || len(found) != len(listed) {
			t.Fatalf("%s: a search answers %d series, ListSeries %d", name, len(found), len(listed))
		}
		for _, s := range found {
			d := s.GetDefacing()
			if !d.GetDefaced() || d.GetVoxelsChanged() != 1234 || d.GetHeadOverlap() != 0.97 || d.GetMethod() != listed[s.GetId()].GetMethod() ||
				d.GetVoxelsChanged() != listed[s.GetId()].GetVoxelsChanged() {
				t.Errorf("%s: the search answers series %s defacing %v, ListSeries %v", name, s.GetLabel(), d, listed[s.GetId()])
			}
		}
	}
}
