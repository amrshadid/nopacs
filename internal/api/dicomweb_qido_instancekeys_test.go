// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/search"
)

// studiesOf returns the Study Instance UIDs of a search's answer, sorted.
func studiesOf(t *testing.T, a httpAnswer) []string {
	t.Helper()
	var out []string
	for _, r := range results(t, a) {
		out = append(out, value(r, "0020000D"))
	}
	slices.Sort(out)
	return out
}

// TestQIDOInstanceKeysAboveTheInstanceLevel guards the keys a search of
// series or of studies takes beyond the ones PS3.18 10.6.1.2.1 requires of
// them (it allows the composite instance attributes as keys of the instance
// resources only, so matching them above is an optional extra): the SOP
// Instance UID at the series level finds the series that holds the
// instance, and nothing for a UID no instance has; the Image Type at the
// study level finds the studies of the series the series level finds for
// it.
func TestQIDOInstanceKeysAboveTheInstanceLevel(t *testing.T) {
	t.Parallel()
	st := newSeriesTenant(t)
	reader := st.f.lab1Reader
	for _, se := range st.seriesUID {
		a := st.get(t, reader, "series?SOPInstanceUID="+url.QueryEscape(st.lowest[se]))
		if a.status != http.StatusOK {
			t.Fatalf("series by the SOP Instance UID of a file of %s: %d %s", se, a.status, a.body)
		}
		if got := seriesOf(t, a); !slices.Equal(got, []string{se}) {
			t.Errorf("series by the SOP Instance UID of a file of %s = %v, want that series alone", se, got)
		}
	}
	a := st.get(t, reader, "series?SOPInstanceUID=1.2.3.4.5.6.7.8.9")
	if a.status != http.StatusNoContent && a.status != http.StatusOK || len(results(t, a)) != 0 {
		t.Errorf("series by a SOP Instance UID no instance has: %d %s, want none", a.status, a.body)
	}

	var imageType search.Attribute
	for _, at := range search.Attributes() {
		if at.Keyword == "ImageType" {
			imageType = at
		}
	}
	if imageType.Keyword == "" {
		t.Fatal("the search tables hold no Image Type")
	}
	found := 0
	for _, v := range st.values(t, imageType) {
		param := "ImageType=" + url.QueryEscape(v)
		bySeries := st.get(t, reader, "series?limit=1000&"+param)
		byStudy := st.get(t, reader, "studies?limit=1000&"+param)
		if bySeries.status == http.StatusBadRequest {
			continue
		}
		if byStudy.status != http.StatusOK && byStudy.status != http.StatusNoContent {
			t.Errorf("studies by %s: %d %s; the series level answers %d", param, byStudy.status, byStudy.body, bySeries.status)
			continue
		}
		var want []string
		for _, se := range seriesOf(t, bySeries) {
			if !slices.Contains(want, st.studyUID[se]) {
				want = append(want, st.studyUID[se])
			}
		}
		slices.Sort(want)
		if got := studiesOf(t, byStudy); !slices.Equal(got, want) {
			t.Errorf("studies by %s = %v, want the studies of the series found by it, %v", param, got, want)
		}
		found += len(want)
	}
	if found == 0 {
		t.Error("no Image Type value found a study: the test compared nothing")
	}
}
