// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// orderSetup is tenant t000 whose search tables hold four attributes (one a
// header value that has several values a row and so cannot sort), three
// series with different numbers and modalities, and two studies of different
// dates.
func orderSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	f.SetSearchAttributes(
		&v1.SearchAttribute{Field: "Modality", Ready: true},
		&v1.SearchAttribute{Field: "SeriesNumber", Ready: true},
		&v1.SearchAttribute{Field: "SeriesDescription", Ready: true},
		&v1.SearchAttribute{Field: "ImageType", Ready: true})
	n := func(v int32) *int32 { return &v }
	f.SetSearchRows(nil,
		[]*v1.Study{{PatientLabel: "pat-a", Label: "stu-old", StudyDate: "20200101"}, {PatientLabel: "pat-a", Label: "stu-new", StudyDate: "20260301"}},
		[]*v1.Series{
			{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-one", Modality: "MR", SeriesNumber: n(1)},
			{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-three", Modality: "CT", SeriesNumber: n(3)},
			{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-two", Modality: "CT", SeriesNumber: n(2)},
		})
	f.SetSearchCount(3, false)
}

// addOrder adds one field to the order of the search screen on top: a opens
// the form, the field and the direction are picked, enter adds it.
func (r *rig) addOrder(field, direction string) {
	r.t.Helper()
	r.key("a")
	r.expect("Add a field to sort by")
	r.pick("Field", field)
	r.pick("Direction", direction)
	r.submit()
}

// builderOrder is the order the search screen on top holds, as --order writes
// it.
func builderOrder(r *rig) string {
	r.t.Helper()
	l, ok := r.m.top().(listScreen)
	if !ok {
		r.t.Fatalf("the screen on top is %T, not the search screen", r.m.top())
	}
	return orderWords(l.params.(searchBuild).order)
}

// lastSearch is the search the fake received last.
func lastSearch(t *testing.T, r *rig) *v1.SearchRequest {
	t.Helper()
	reqs := r.fake.SearchRequests()
	if len(reqs) == 0 {
		t.Fatal("no search reached the server")
	}
	return reqs[len(reqs)-1]
}

// TestSearchBuilderSortsByPickedFields guards the order of a search on the
// search screen: a offers only the fields the server marks sortable at the
// level (never a multi-valued one, never one already in the order), the
// direction is picked, the pane says the order and the command that does the
// same, a fourth field is refused, d removes the last, running sends the
// order and the rows come in it with the results naming it, and another level
// starts without an order the level could not sort by.
func TestSearchBuilderSortsByPickedFields(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, orderSetup)
		r.key("enter", "enter", "m")
		r.expect("Search attributes of t000", "Order: as archived")

		r.key("a")
		r.expect("Add a field to sort by", "Field", "Direction")
		offered := r.formOnTop().fields[0].choices
		if slices.Contains(offered, "ImageType") || !slices.Contains(offered, "SeriesNumber") || !slices.Contains(offered, "Modality") {
			t.Fatalf("the form offers %v: want the single-valued fields and not ImageType", offered)
		}
		r.key("esc")

		r.addOrder("SeriesNumber", "largest first")
		r.expect("Order: SeriesNumber largest first")
		r.key("a")
		if slices.Contains(r.formOnTop().fields[0].choices, "SeriesNumber") {
			t.Fatalf("SeriesNumber is offered twice")
		}
		r.key("esc")
		r.addOrder("Modality", "smallest first")
		r.addOrder("SeriesDescription", "smallest first")
		if got := builderOrder(r); got != "SeriesNumber desc, Modality, SeriesDescription" {
			t.Fatalf("the screen holds the order %q", got)
		}
		r.key("a")
		r.refuse("Add a field to sort by")
		r.expect("at most three fields")
		r.key("d")
		if got := builderOrder(r); got != "SeriesNumber desc, Modality" {
			t.Fatalf("after d the screen holds the order %q, want the last field removed", got)
		}
		r.expect("Order: SeriesNumber largest first")

		r.key("r")
		if got := orderWords(lastSearch(t, r).GetOrder()); got != "SeriesNumber desc, Modality" {
			t.Fatalf("the search sent the order %q, want SeriesNumber desc, Modality", got)
		}
		r.expect("Search of t000: series", "sorted by SeriesNumber desc, Modality")
		if !r.before("ser-three", "ser-two") || !r.before("ser-two", "ser-one") {
			t.Errorf("the rows are not in the order sent:\n%s", r.screen())
		}
		r.key("esc")

		// A level of its own: the study's fields are not the series'.
		r.key("l")
		r.expect("Order: as archived")
		r.addOrder("study.date", "largest first")
		r.key("r")
		r.expect("Search of t000: studies", "sorted by study.date desc")
		if got := lastSearch(t, r); got.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_STUDY || orderWords(got.GetOrder()) != "study.date desc" {
			t.Fatalf("the search asked %v", got)
		}
		if !r.before("stu-new", "stu-old") {
			t.Errorf("the studies are not newest first:\n%s", r.screen())
		}
	})
}

// TestSearchBuilderOrderReachesTheFormAndTheExport guards that the order set
// on the search screen is kept when a condition is typed in the search form
// (the form says it and sends it) and is written into the export's request
// and the command shown for it.
func TestSearchBuilderOrderReachesTheFormAndTheExport(t *testing.T) {
	var got string
	r := newRig(t, 140, 40, orderSetup)
	r.fake.ExportHandler = func(w http.ResponseWriter, req *http.Request) {
		got = req.URL.Query().Get("order")
		w.Header().Set("Content-Type", "text/csv; charset=utf-8; header=present")
		w.Header().Set("Trailer", "Nopacs-Rows, Nopacs-Complete")
		_, _ = w.Write([]byte("patient,study,series\r\npat-a,stu-1,ser-three\r\n"))
		w.Header().Set("Nopacs-Rows", "1")
		w.Header().Set("Nopacs-Complete", "true")
	}
	r.key("enter", "enter", "m")
	r.addOrder("SeriesNumber", "largest first")
	r.addOrder("Modality", "smallest first")
	r.key("s")
	r.expect("Search t000", "Sorted by SeriesNumber desc, Modality")
	r.key("enter", "enter", "enter", "enter")
	r.expect("Search of t000: series", "sorted by SeriesNumber desc, Modality")
	if o := orderWords(lastSearch(t, r).GetOrder()); o != "SeriesNumber desc, Modality" {
		t.Fatalf("the form sent the order %q", o)
	}
	r.key("E")
	r.expect("--order 'SeriesNumber desc, Modality'")
	file := filepath.Join(t.TempDir(), "rows.csv")
	r.key("ctrl+u")
	r.typeText(file)
	r.key("enter", "enter", "enter")
	r.expect("exported 1 row (readable by you only) to")
	if got != "SeriesNumber desc, Modality" {
		t.Errorf("the export asked for the order %q, want SeriesNumber desc, Modality", got)
	}
}

// TestSearchBuilderCommandNamesTheOrder guards the command the builder shows:
// an order is written as --order, a quote in a field name escaped for a shell.
func TestSearchBuilderCommandNamesTheOrder(t *testing.T) {
	b := searchBuild{level: v1.SearchLevel_SEARCH_LEVEL_STUDY, order: []*v1.SearchOrder{{Field: "study.date", Descending: true}, {Field: "calling_ae"}}}
	if got, want := b.command("lab1"), "nopacs search lab1 --level study --order 'study.date desc, calling_ae' --count"; got != want {
		t.Errorf("the command is %q, want %q", got, want)
	}
	if got, want := (searchBuild{}).command("lab1"), "nopacs search lab1 --count"; got != want {
		t.Errorf("without an order the command is %q, want %q", got, want)
	}
	if !strings.Contains(exportCommand("lab1", searchParams{order: b.order}, "csv", ""), "--order 'study.date desc, calling_ae'") {
		t.Error("the export command does not carry the order")
	}
}

// TestSearchRequestFieldsAreTheContractsWhole guards the program's request
// builder: with every input set it fills every field of the contract's
// search request, so a field added to the contract is either taken or listed
// by the surfaces test with a reason.
func TestSearchRequestFieldsAreTheContractsWhole(t *testing.T) {
	var want []string
	fields := (&v1.SearchRequest{}).ProtoReflect().Descriptor().Fields()
	for i := range fields.Len() {
		want = append(want, string(fields.Get(i).Name()))
	}
	slices.Sort(want)
	if got := SearchRequestFields(); !slices.Equal(got, want) {
		t.Errorf("the program sets %v of the search request, the contract has %v", got, want)
	}
}

// TestOrderFormAndPaneSayWhatEachFieldHolds guards the words of the order: the
// form draws each field with what it holds (not the bare field name) while its
// value stays the field the server knows, and the pane words the order the same
// way.
func TestOrderFormAndPaneSayWhatEachFieldHolds(t *testing.T) {
	r := newRig(t, 160, 40, orderSetup)
	r.key("enter", "enter", "m")
	r.expect("Search attributes of t000")
	r.key("a")
	r.expect("Add a field to sort by")
	f := r.formOnTop()
	fld := f.fields[0]
	i := slices.Index(fld.choices, "SeriesNumber")
	if i < 0 || !strings.HasPrefix(fld.labels[i], "SeriesNumber (") || strings.TrimSpace(fld.hint) == "" {
		t.Fatalf("the Field choice %d is labeled %q (choices %v), want the field with what it holds", i, fld.labels, fld.choices)
	}
	r.pick("Field", "SeriesNumber")
	r.expect("[" + fld.labels[i] + "]")
	r.key("esc")
	r.addOrder("SeriesNumber", "largest first")
	r.expect("Order: SeriesNumber largest first (")
	if got := builderOrder(r); got != "SeriesNumber desc" {
		t.Fatalf("the order sent is %q: the label must not reach the server", got)
	}
}
