// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"fmt"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// searchSetup is tenant t000 with two search attributes, one still being filled,
// 105 series in one study of one patient (so a search needs a second page), a
// study and a patient to list at the other levels, and the count and facet a
// search that asks for them is answered.
func searchSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	f.SetSearchAttributes(&v1.SearchAttribute{Field: "Modality", Ready: true}, &v1.SearchAttribute{Field: "EchoTime", Ready: false, SeriesSkipped: 2})
	seriesList := make([]*v1.Series, 0, 105)
	for i := range 105 {
		seriesList = append(seriesList, &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: fmt.Sprintf("ser-%03d", i), Modality: "MR",
			SeriesDescription: "t1 mprage", InstanceCount: 10, SizeBytes: 2048, ArchiveTime: timestamp(-i)})
	}
	f.SetSearchRows(
		[]*v1.Patient{{Label: "pat-a", StudyCount: 1, InstanceCount: 1050, SizeBytes: 1 << 20}},
		[]*v1.Study{{PatientLabel: "pat-a", Label: "stu-1", StudyDate: "20260301", SeriesCount: 105, InstanceCount: 1050, SizeBytes: 1 << 20}},
		seriesList)
	f.SetSearchCount(105, false, &v1.FacetValue{Value: "MR", Count: 80}, &v1.FacetValue{Value: "CT", Count: 25})
	f.AddSeries("t000", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-000", Modality: "MR", InstanceCount: 10, SizeBytes: 2048, ArchiveTime: timestamp(-1)})
}

// TestSearchListsAttributesAsksFirstAndPagesTheRows guards the search: the
// attributes say which are filled; the form sends the request the command
// sends (level, condition, count, facet); the rows come a page at a time as the
// cursor nears the end; the summary line says how many rows match and the
// facet's values, and v lists them whole.
func TestSearchListsAttributesAsksFirstAndPagesTheRows(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, searchSetup)
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000", "Modality", "yes", "EchoTime", "no: filling", "2")

		r.key("s")
		r.expect("Search t000", "Level", "[series]", "Condition", "Facet")
		r.key("tab")
		r.typeText(`Modality == "MR"`)
		r.key("tab", "right", "tab")
		r.typeText("Modality")
		before := len(r.fake.SearchRequests())
		r.key("enter")
		reqs := r.fake.SearchRequests()
		if len(reqs) != before+1 {
			t.Fatalf("the search was not sent")
		}
		if q := reqs[len(reqs)-1]; q.GetTenant() != "t000" || q.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_SERIES || q.GetQuery() != `Modality == "MR"` ||
			!q.GetCount() || q.GetFacet() != "Modality" || q.GetPageToken() != "" {
			t.Fatalf("the search asked: %v", q)
		}
		r.expect("Search of t000: series", "[100+ rows]", "ser-000", "t1 mprage", "105 rows match", "Modality: MR 80, CT 25")
		// The command that lists the same rows is drawn with the condition as it
		// was typed, quoted for a shell; the heading never holds it.
		r.expect(`$ nopacs search t000 'Modality == "MR"' --count --facet Modality`, "Search of t000: series")

		// The cursor near the end asks for the second page, with the same search.
		r.key("end", "end")
		r.expect("[105 rows]", "ser-104")
		reqs = r.fake.SearchRequests()
		if q := reqs[len(reqs)-1]; q.GetPageToken() == "" || q.GetQuery() != `Modality == "MR"` {
			t.Fatalf("the second page asked: %v", q)
		}
		r.expect("105 rows match")

		r.key("v")
		r.expect("Values of Modality", "─ Values ", "MR ██████████ 80", "CT ███░░░░░░░ 25")
		r.key("esc")

		// Change the search to studies: the form holds what was typed.
		r.key("f")
		r.expect("Search t000", `Modality == "MR"`)
		r.key("right", "enter", "enter", "enter", "enter")
		r.expect("Search of t000: studies", "stu-1", "20260301", "105")
		reqs = r.fake.SearchRequests()
		if q := reqs[len(reqs)-1]; q.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_STUDY {
			t.Fatalf("the search asked: %v", q)
		}
		// A study opens on its series.
		r.key("enter")
		r.expect("ser-000")
	})
}

// TestSearchRefusalIsShownOnTheForm guards a condition the server refuses: its
// reason is on the form beside what was typed, no results screen opens, and a
// value the server withheld from a masked key is drawn as withheld.
func TestSearchRefusalIsShownOnTheForm(t *testing.T) {
	r := newRig(t, 120, 30, searchSetup)
	r.key("enter", "enter", "m", "s", "tab")
	r.typeText("PatientName = 1")
	r.key("enter", "enter", "enter")
	r.expect("Search t000", "a condition may not read who the patient is", "PatientName = 1")
	r.refuse("Search of t000")

	r = newRig(t, 120, 30, func(f *fakeserver.Server) {
		searchSetup(f)
		f.SetSearchRows(nil, nil, []*v1.Series{{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-1", ValuesWithheld: true, Modality: "MR", SeriesDescription: "secret"}})
	})
	r.key("enter", "enter", "m", "s", "enter", "enter", "enter", "enter")
	r.expect("Search of t000: series", "ser-1", "withheld")
	r.refuse("secret")
}

// TestSearchAttributePickedAsFacetAndRoleKey guards the entry: v on an
// attribute opens the form with it as the facet; a reader is offered the search
// and the key shows in the tenant's help.
func TestSearchAttributePickedAsFacetAndRoleKey(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, searchSetup)
	r.key("m")
	r.expect("Search attributes of t000", "Modality")
	r.key("v")
	r.expect("Search t000", "Modality")
	r.key("tab", "tab", "tab", "enter")
	r.expect("Search of t000: series", "Modality: MR 80, CT 25")
	reqs := r.fake.SearchRequests()
	if q := reqs[len(reqs)-1]; q.GetFacet() != "Modality" || q.GetQuery() != "" {
		t.Fatalf("the search asked: %v", q)
	}
}

// TestSearchAttributesSaysHowManySeriesASearchMisses guards the line of the
// attributes screen that says how many series a search may miss until the
// server has read their values again: none is shown when there are none, and
// to a key the server keeps the number from the line says it is withheld.
func TestSearchAttributesSaysHowManySeriesASearchMisses(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			searchSetup(f)
			f.SetSearchOwing(3)
		})
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000", "A search may miss 3 series for now")
		r = newRig(t, w, h, searchSetup)
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000")
		r.refuse("may miss")
		r = newRig(t, w, h, func(f *fakeserver.Server) {
			searchSetup(f)
			f.SetSearchOwing(3)
			f.SetSearchCountsWithheld(true)
		})
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000", "How many series a search may miss for now is withheld")
	})
}
