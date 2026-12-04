// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"path/filepath"
	"slices"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestADateRangeFindsNoRowWithoutADate guards a range of dates over the
// search tables: a study with no Study Date (and no Acquisition Date, the
// date a search of series matches on) is not found by one (PS3.4
// C.2.2.2.5), though its empty value, compared as text, is less than every
// bound; the studies with a date in the range are; and "study.date
// absent" finds that study alone, "present" every other. The search service
// answers the tables' rows as they are; a QIDO-RS search, at each level,
// also matches each row again.
func TestADateRangeFindsNoRowWithoutADate(t *testing.T) {
	t.Parallel()
	made := testkit.SearchFiles(t, filepath.Join("..", "receive", "testdata"), 1)
	dateless := testkit.DatelessSearchFile(t, filepath.Join("..", "receive", "testdata"))
	files := [][]byte{dateless.Bytes}
	dated := map[string]bool{}
	for _, m := range made {
		files = append(files, m.Bytes)
		dated[m.Study] = true
	}
	f := newPlaceFixture(t)
	receiveArchive(t, f, files)
	s := serveWeb(t, f.env)
	for _, c := range []struct{ rest, key string }{
		{"studies?limit=1000&StudyDate=-29991231", "0020000D"},
		{"series?limit=1000&AcquisitionDate=-29991231&includefield=0020000D", "0020000D"},
		{"instances?limit=1000&StudyDate=-29991231&includefield=0020000D", "0020000D"},
	} {
		studyUIDs := valuesOf(t, s.get(t, "GET", webPath(c.rest), f.lab1Reader), c.key)
		if slices.Contains(studyUIDs, dateless.Study) {
			t.Errorf("%s found the study with no date", c.rest)
		}
		for st := range dated {
			if !slices.Contains(studyUIDs, st) {
				t.Errorf("%s did not find the study %s, dated in the range", c.rest, st)
				break
			}
		}
	}
	r := mustCall[*v1.SearchResponse](t, "Search", call(f.as(f.lab1Reader).search.Search, &v1.SearchRequest{
		Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_STUDY, Query: "study.date <= 2999-12-31", PageSize: 1000}))
	found := map[string]bool{}
	for _, se := range r.GetStudies() {
		found[se.GetStudyInstanceUid()] = true
	}
	if found[dateless.Study] || len(found) != len(dated) {
		t.Errorf("the search service found %d studies (the one with no date: %v), want the %d dated", len(found), found[dateless.Study], len(dated))
	}
	// A study with no date is the one absent finds, and present does not.
	for q, want := range map[string]int{"study.date absent": 1, "study.date present": len(dated)} {
		r := mustCall[*v1.SearchResponse](t, "Search", call(f.as(f.lab1Reader).search.Search, &v1.SearchRequest{
			Tenant: "lab1", Level: v1.SearchLevel_SEARCH_LEVEL_STUDY, Query: q, PageSize: 1000}))
		got := map[string]bool{}
		for _, se := range r.GetStudies() {
			got[se.GetStudyInstanceUid()] = true
		}
		if len(got) != want || got[dateless.Study] != (q == "study.date absent") {
			t.Errorf("%s found %d studies (the one with no date: %v), want %d", q, len(got), got[dateless.Study], want)
		}
	}
	if all := valuesOf(t, s.get(t, "GET", webPath("studies?limit=1000"), f.lab1Reader), "0020000D"); !slices.Contains(all, dateless.Study) {
		t.Fatal("the study with no date was not archived")
	}
}
