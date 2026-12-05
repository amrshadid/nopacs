// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCatalogOriginals guards how the catalog's lists treat the rows
// archived as received for a caller that may not learn their values
// (tenant.OriginalsHidden): a filter on a value read from the files (a
// modality, a range of study dates, a series description prefix) never
// keeps such a study or series, though it keeps the de-identified ones; an
// order by such a value lists them after the rest, in label order, across
// pages; a cursor of one treatment is refused by the other; and the same
// lists with OriginalsAll are as they were.
func testCatalogOriginals(e *penv) {
	e.createStorage("store")
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	deid := v.Ref()
	for _, s := range []studySpec{
		{receiver: "recv-a", patient: "pat-1", study: "stu-1", studyUID: 1, at: 10, date: "20200105", profile: deid, seriesList: []seriesSpec{
			{label: "ser-a", modality: "MR", description: "Alpha", instances: 1}, {label: "ser-b", modality: "CT", description: "Beta", instances: 1}}},
		{receiver: "recv-a", patient: "pat-2", study: "stu-1", studyUID: 2, at: 20, date: "20210301", seriesList: []seriesSpec{
			{label: "ser-c", modality: "MR", description: "Gamma", instances: 1}, {label: "ser-d", modality: "CT", description: "Delta", instances: 1}}},
		{receiver: "recv-a", patient: "pat-3", study: "stu-1", studyUID: 3, at: 30, date: "20220101", profile: deid, seriesList: []seriesSpec{
			{label: "ser-e", modality: "CT", description: "Epsilon", instances: 1}}},
	} {
		e.archiveStudy(s)
	}
	studies := func(f tenant.StudyFilter, limit int) (labels []string, pages int) {
		e.Helper()
		page := master.Page{Limit: limit}
		for {
			got, err := e.p.ListStudies(e.ctx, f, page)
			e.ok("ListStudies", err)
			for _, s := range got.Items {
				labels = append(labels, s.PatientLabel)
			}
			pages++
			if got.Next == "" || pages > 10 {
				return labels, pages
			}
			page.Cursor = got.Next
		}
	}
	seriesList := func(f tenant.SeriesFilter, limit int) (labels []string) {
		e.Helper()
		page := master.Page{Limit: limit}
		for n := 0; n < 10; n++ {
			got, err := e.p.ListSeries(e.ctx, f, page)
			e.ok("ListSeries", err)
			for _, s := range got.Items {
				labels = append(labels, s.Label)
			}
			if got.Next == "" {
				break
			}
			page.Cursor = got.Next
		}
		return labels
	}
	want := func(what string, got []string, w ...string) {
		e.Helper()
		if !slices.Equal(got, w) {
			e.Errorf("%s: %v, want %v", what, got, w)
		}
	}
	hide := tenant.OriginalsHidden

	// A modality.
	got, _ := studies(tenant.StudyFilter{Modality: "CT"}, 10)
	want("studies with a CT, all", got, "pat-3", "pat-2", "pat-1")
	got, _ = studies(tenant.StudyFilter{Modality: "CT", Originals: hide}, 10)
	want("studies with a CT, hidden", got, "pat-3", "pat-1")
	want("series of CT, all", seriesList(tenant.SeriesFilter{Modality: "CT"}, 10), "ser-e", "ser-d", "ser-b")
	want("series of CT, hidden", seriesList(tenant.SeriesFilter{Modality: "CT", Originals: hide}, 10), "ser-e", "ser-b")
	want("series of CT, hidden, a page of one", seriesList(tenant.SeriesFilter{Modality: "CT", Originals: hide}, 1), "ser-e", "ser-b")

	// A range of study dates, then the order by study date alone.
	got, _ = studies(tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20200101", StudyDateEnd: "20211231"}, 10)
	want("studies of 2020-2021, all", got, "pat-2", "pat-1")
	got, _ = studies(tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20200101", StudyDateEnd: "20211231", Originals: hide}, 10)
	want("studies of 2020-2021, hidden", got, "pat-1")
	got, _ = studies(tenant.StudyFilter{Order: tenant.OrderStudyDate}, 10)
	want("studies by study date, all", got, "pat-3", "pat-2", "pat-1")
	for _, limit := range []int{10, 2, 1} {
		got, _ = studies(tenant.StudyFilter{Order: tenant.OrderStudyDate, Originals: hide}, limit)
		want("studies by study date, hidden, pages of "+strconv.Itoa(limit), got, "pat-3", "pat-1", "pat-2")
	}

	// A series description prefix, then the order by description alone.
	want("series described g, all", seriesList(tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "g"}, 10), "ser-c")
	want("series described g, hidden", seriesList(tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "g", Originals: hide}, 10))
	want("series by description, all", seriesList(tenant.SeriesFilter{Order: tenant.OrderSeriesDescription}, 10), "ser-a", "ser-b", "ser-d", "ser-e", "ser-c")
	for _, limit := range []int{10, 3, 1} {
		want("series by description, hidden, pages of "+strconv.Itoa(limit),
			seriesList(tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, Originals: hide}, limit), "ser-a", "ser-b", "ser-e", "ser-c", "ser-d")
	}

	// A cursor made under one treatment is no page token of the other.
	first, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{Order: tenant.OrderStudyDate, Originals: hide}, master.Page{Limit: 1})
	e.ok("ListStudies", err)
	_, err = e.p.ListStudies(e.ctx, tenant.StudyFilter{Order: tenant.OrderStudyDate}, master.Page{Limit: 1, Cursor: first.Next})
	e.wantKind("a hidden cursor given to a list of all", err, fault.Invalid)
}

// testCatalogOriginalsOmitted guards tenant.OriginalsOmitted, which a search
// that answers a row's values whole gives for a caller that may not learn
// them: whichever filter and order the list takes, it lists no study and no
// series archived as received, the pages are full (each but the last holds
// the limit), the cursor goes on, and the list has no count. The tenant
// holds, besides rows archived de-identified, a series archived as received, a
// series that holds a de-identified instance and one as received (made by a
// second reception into it) and the study of each.
func testCatalogOriginalsOmitted(e *penv) {
	e.createStorage("store")
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	deid := v.Ref()
	for _, s := range []studySpec{
		{receiver: "recv-a", patient: "pat-1", study: "stu-1", studyUID: 1, at: 10, date: "20200105", profile: deid, seriesList: []seriesSpec{
			{label: "ser-a", modality: "MR", description: "Alpha", instances: 1}, {label: "ser-b", modality: "CT", description: "Beta", instances: 1}}},
		{receiver: "recv-a", patient: "pat-2", study: "stu-1", studyUID: 2, at: 20, date: "20210301", seriesList: []seriesSpec{
			{label: "ser-c", modality: "MR", description: "Gamma", instances: 1}, {label: "ser-d", modality: "CT", description: "Delta", instances: 1}}},
		{receiver: "recv-a", patient: "pat-3", study: "stu-1", studyUID: 3, at: 30, date: "20220101", profile: deid, seriesList: []seriesSpec{
			{label: "ser-e", modality: "CT", description: "Epsilon", instances: 1}}},
		{receiver: "recv-a", patient: "pat-4", study: "stu-1", studyUID: 4, at: 40, date: "20230101", profile: deid, seriesList: []seriesSpec{
			{label: "ser-f", modality: "MR", description: "Zeta", instances: 1}, {label: "ser-g", modality: "MR", description: "Eta", instances: 1}}},
	} {
		e.archiveStudy(s)
	}
	// An instance archived as received joins ser-a of pat-1, whose first
	// instance was de-identified: the port's own writes make the mixed series.
	r, _, err := e.p.OpenReception(e.ctx, "recv-a", uidOf(1, 1), e.id("rc"), at(55))
	e.ok("OpenReception", err)
	extra := tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: instanceOf(1, 0, 50), SeriesUID: seriesOf(1, 0), StudyUID: r.StudyUID,
		SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 777, SHA256: sum(4243),
		Incoming: r.ID + "/extra.dcm", Association: "assoc2"}
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{extra}, at(56), nil)
	e.ok("AddReceivedFiles", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Quiet, At: at(57)}, nil)
	e.ok("StepReception quiet", err)
	r, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Identify, At: at(58),
		PatientLabel: "pat-1", StudyLabel: "stu-1", Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	e.commitValues(r, label.Path{Patient: "pat-1", Study: "stu-1", Series: "ser-a"}, 60, tenant.SeriesValuesOf("20200105", "MR", "Alpha", ""),
		[]tenant.ReceivedFile{extra})
	if sc, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-1", Study: "stu-1", Series: "ser-a"}); err != nil || !sc.AsReceived || sc.Instances != 2 {
		e.Fatalf("the mixed series: %+v, %v; want two instances and flagged as received", sc, err)
	}

	studyFilters := map[string]tenant.StudyFilter{
		"newest": {}, "label": {Order: tenant.OrderLabel}, "patient": {PatientLabel: "pat-1"}, "patient by label": {PatientLabel: "pat-2", Order: tenant.OrderLabel},
		"modality": {Modality: "CT"}, "receiver": {Receiver: "recv-a"}, "study date": {Order: tenant.OrderStudyDate},
		"study date range": {Order: tenant.OrderStudyDate, StudyDateStart: "20200101", StudyDateEnd: "20221231"},
	}
	for name, f := range studyFilters {
		var want []string
		all, _ := listStudies(e, f, 1000)
		for _, s := range all {
			if !s.AsReceived {
				want = append(want, s.PatientLabel)
			}
		}
		omitted := f
		omitted.Originals = tenant.OriginalsOmitted
		if omitted.Total() != tenant.TotalUnknown {
			e.Errorf("studies %s: Total is %v, want unknown", name, omitted.Total())
		}
		for _, limit := range []int{1000, 2, 1} {
			rows, short := listStudies(e, omitted, limit)
			got := make([]string, 0, len(rows))
			for _, s := range rows {
				got = append(got, s.PatientLabel)
			}
			if !slices.Equal(got, want) || short {
				e.Errorf("studies %s, pages of %d: %v (a short page before the last: %v), want %v", name, limit, got, short, want)
			}
		}
	}
	seriesFilters := map[string]tenant.SeriesFilter{
		"newest": {}, "label": {Order: tenant.OrderLabel}, "study": {PatientLabel: "pat-4", StudyLabel: "stu-1"},
		"study by label": {PatientLabel: "pat-4", StudyLabel: "stu-1", Order: tenant.OrderLabel}, "patient by label": {PatientLabel: "pat-1", Order: tenant.OrderLabel},
		"modality": {Modality: "MR"}, "receiver": {Receiver: "recv-a"}, "description": {Order: tenant.OrderSeriesDescription},
		"description prefix": {Order: tenant.OrderSeriesDescription, DescriptionPrefix: "e"},
	}
	for name, f := range seriesFilters {
		var want []string
		all, _ := listSeries(e, f, 1000)
		for _, s := range all {
			if !s.AsReceived {
				want = append(want, s.Label)
			}
		}
		omitted := f
		omitted.Originals = tenant.OriginalsOmitted
		if omitted.Total() != tenant.TotalUnknown {
			e.Errorf("series %s: Total is %v, want unknown", name, omitted.Total())
		}
		for _, limit := range []int{1000, 2, 1} {
			rows, short := listSeries(e, omitted, limit)
			got := make([]string, 0, len(rows))
			for _, s := range rows {
				got = append(got, s.Label)
			}
			if !slices.Equal(got, want) || short {
				e.Errorf("series %s, pages of %d: %v (a short page before the last: %v), want %v", name, limit, got, short, want)
			}
		}
	}
	// What is left is not nothing: the wholly de-identified rows.
	rows, _ := listStudies(e, tenant.StudyFilter{Originals: tenant.OriginalsOmitted}, 1000)
	if len(rows) != 2 || rows[0].PatientLabel != "pat-4" || rows[1].PatientLabel != "pat-3" {
		e.Errorf("studies with the rows as received omitted: %v, want pat-4 and pat-3", rows)
	}
	seriesRows, _ := listSeries(e, tenant.SeriesFilter{Originals: tenant.OriginalsOmitted}, 1000)
	var labels []string
	for _, s := range seriesRows {
		labels = append(labels, s.Label)
	}
	if !slices.Equal(labels, []string{"ser-g", "ser-f", "ser-e", "ser-b"}) {
		e.Errorf("series with the rows as received omitted: %v, want ser-g, ser-f, ser-e, ser-b", labels)
	}
}

// listStudies lists every page of ListStudies with f at limit, and says
// whether a page before the last held fewer than limit rows.
func listStudies(e *penv, f tenant.StudyFilter, limit int) (rows []tenant.CatalogStudy, short bool) {
	e.Helper()
	page := master.Page{Limit: limit}
	for n := 0; n < 100; n++ {
		got, err := e.p.ListStudies(e.ctx, f, page)
		e.ok("ListStudies", err)
		rows = append(rows, got.Items...)
		if got.Next == "" {
			return rows, short
		}
		short = short || len(got.Items) != limit
		page.Cursor = got.Next
	}
	return rows, short
}

// listSeries is listStudies for ListSeries.
func listSeries(e *penv, f tenant.SeriesFilter, limit int) (rows []tenant.CatalogSeries, short bool) {
	e.Helper()
	page := master.Page{Limit: limit}
	for n := 0; n < 100; n++ {
		got, err := e.p.ListSeries(e.ctx, f, page)
		e.ok("ListSeries", err)
		rows = append(rows, got.Items...)
		if got.Next == "" {
			return rows, short
		}
		short = short || len(got.Items) != limit
		page.Cursor = got.Next
	}
	return rows, short
}
