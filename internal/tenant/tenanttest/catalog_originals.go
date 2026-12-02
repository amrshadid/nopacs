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
// keeps such a session or scan, though it keeps the de-identified ones; an
// order by such a value lists them after the rest, in label order, across
// pages; a cursor of one treatment is refused by the other; and the same
// lists with OriginalsAll are as they were.
func testCatalogOriginals(e *penv) {
	e.createStorage("store")
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	deid := v.Ref()
	for _, s := range []studySpec{
		{receiver: "recv-a", subject: "sub-1", session: "ses-1", study: 1, at: 10, date: "20200105", profile: deid, scans: []scanSpec{
			{label: "scan-a", modality: "MR", description: "Alpha", instances: 1}, {label: "scan-b", modality: "CT", description: "Beta", instances: 1}}},
		{receiver: "recv-a", subject: "sub-2", session: "ses-1", study: 2, at: 20, date: "20210301", scans: []scanSpec{
			{label: "scan-c", modality: "MR", description: "Gamma", instances: 1}, {label: "scan-d", modality: "CT", description: "Delta", instances: 1}}},
		{receiver: "recv-a", subject: "sub-3", session: "ses-1", study: 3, at: 30, date: "20220101", profile: deid, scans: []scanSpec{
			{label: "scan-e", modality: "CT", description: "Epsilon", instances: 1}}},
	} {
		e.archiveStudy(s)
	}
	sessions := func(f tenant.SessionFilter, limit int) (labels []string, pages int) {
		e.Helper()
		page := master.Page{Limit: limit}
		for {
			got, err := e.p.ListSessions(e.ctx, f, page)
			e.ok("ListSessions", err)
			for _, s := range got.Items {
				labels = append(labels, s.SubjectLabel)
			}
			pages++
			if got.Next == "" || pages > 10 {
				return labels, pages
			}
			page.Cursor = got.Next
		}
	}
	scans := func(f tenant.ScanFilter, limit int) (labels []string) {
		e.Helper()
		page := master.Page{Limit: limit}
		for n := 0; n < 10; n++ {
			got, err := e.p.ListScans(e.ctx, f, page)
			e.ok("ListScans", err)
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
	got, _ := sessions(tenant.SessionFilter{Modality: "CT"}, 10)
	want("sessions with a CT, all", got, "sub-3", "sub-2", "sub-1")
	got, _ = sessions(tenant.SessionFilter{Modality: "CT", Originals: hide}, 10)
	want("sessions with a CT, hidden", got, "sub-3", "sub-1")
	want("scans of CT, all", scans(tenant.ScanFilter{Modality: "CT"}, 10), "scan-e", "scan-d", "scan-b")
	want("scans of CT, hidden", scans(tenant.ScanFilter{Modality: "CT", Originals: hide}, 10), "scan-e", "scan-b")
	want("scans of CT, hidden, a page of one", scans(tenant.ScanFilter{Modality: "CT", Originals: hide}, 1), "scan-e", "scan-b")

	// A range of study dates, then the order by study date alone.
	got, _ = sessions(tenant.SessionFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20200101", StudyDateEnd: "20211231"}, 10)
	want("sessions of 2020-2021, all", got, "sub-2", "sub-1")
	got, _ = sessions(tenant.SessionFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20200101", StudyDateEnd: "20211231", Originals: hide}, 10)
	want("sessions of 2020-2021, hidden", got, "sub-1")
	got, _ = sessions(tenant.SessionFilter{Order: tenant.OrderStudyDate}, 10)
	want("sessions by study date, all", got, "sub-3", "sub-2", "sub-1")
	for _, limit := range []int{10, 2, 1} {
		got, _ = sessions(tenant.SessionFilter{Order: tenant.OrderStudyDate, Originals: hide}, limit)
		want("sessions by study date, hidden, pages of "+strconv.Itoa(limit), got, "sub-3", "sub-1", "sub-2")
	}

	// A series description prefix, then the order by description alone.
	want("scans described g, all", scans(tenant.ScanFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "g"}, 10), "scan-c")
	want("scans described g, hidden", scans(tenant.ScanFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "g", Originals: hide}, 10))
	want("scans by description, all", scans(tenant.ScanFilter{Order: tenant.OrderSeriesDescription}, 10), "scan-a", "scan-b", "scan-d", "scan-e", "scan-c")
	for _, limit := range []int{10, 3, 1} {
		want("scans by description, hidden, pages of "+strconv.Itoa(limit),
			scans(tenant.ScanFilter{Order: tenant.OrderSeriesDescription, Originals: hide}, limit), "scan-a", "scan-b", "scan-e", "scan-c", "scan-d")
	}

	// A cursor made under one treatment is no page token of the other.
	first, err := e.p.ListSessions(e.ctx, tenant.SessionFilter{Order: tenant.OrderStudyDate, Originals: hide}, master.Page{Limit: 1})
	e.ok("ListSessions", err)
	_, err = e.p.ListSessions(e.ctx, tenant.SessionFilter{Order: tenant.OrderStudyDate}, master.Page{Limit: 1, Cursor: first.Next})
	e.wantKind("a hidden cursor given to a list of all", err, fault.Invalid)
}

// testCatalogOriginalsOmitted guards tenant.OriginalsOmitted, which a search
// that answers a row's values whole gives for a caller that may not learn
// them: whichever filter and order the list takes, it lists no session and no
// scan archived as received, the pages are full (each but the last holds
// the limit), the cursor goes on, and the list has no count. The tenant
// holds, besides rows archived de-identified, a scan archived as received, a
// scan that holds a de-identified instance and one as received (made by a
// second reception into it) and the session of each.
func testCatalogOriginalsOmitted(e *penv) {
	e.createStorage("store")
	e.createReceiver("recv-a", "store", 11112)
	v, _ := e.create(newVersion("research", "one"), 1)
	deid := v.Ref()
	for _, s := range []studySpec{
		{receiver: "recv-a", subject: "sub-1", session: "ses-1", study: 1, at: 10, date: "20200105", profile: deid, scans: []scanSpec{
			{label: "scan-a", modality: "MR", description: "Alpha", instances: 1}, {label: "scan-b", modality: "CT", description: "Beta", instances: 1}}},
		{receiver: "recv-a", subject: "sub-2", session: "ses-1", study: 2, at: 20, date: "20210301", scans: []scanSpec{
			{label: "scan-c", modality: "MR", description: "Gamma", instances: 1}, {label: "scan-d", modality: "CT", description: "Delta", instances: 1}}},
		{receiver: "recv-a", subject: "sub-3", session: "ses-1", study: 3, at: 30, date: "20220101", profile: deid, scans: []scanSpec{
			{label: "scan-e", modality: "CT", description: "Epsilon", instances: 1}}},
		{receiver: "recv-a", subject: "sub-4", session: "ses-1", study: 4, at: 40, date: "20230101", profile: deid, scans: []scanSpec{
			{label: "scan-f", modality: "MR", description: "Zeta", instances: 1}, {label: "scan-g", modality: "MR", description: "Eta", instances: 1}}},
	} {
		e.archiveStudy(s)
	}
	// An instance archived as received joins scan-a of sub-1, whose first
	// instance was de-identified: the port's own writes make the mixed scan.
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
		SubjectLabel: "sub-1", SessionLabel: "ses-1", Storage: "store"}, nil)
	e.ok("StepReception identify", err)
	e.commitValues(r, label.Path{Subject: "sub-1", Session: "ses-1", Scan: "scan-a"}, 60, tenant.ScanValuesOf("20200105", "MR", "Alpha", ""),
		[]tenant.ReceivedFile{extra})
	if sc, err := e.p.CatalogScan(e.ctx, label.Path{Subject: "sub-1", Session: "ses-1", Scan: "scan-a"}); err != nil || !sc.AsReceived || sc.Instances != 2 {
		e.Fatalf("the mixed scan: %+v, %v; want two instances and flagged as received", sc, err)
	}

	sessionFilters := map[string]tenant.SessionFilter{
		"newest": {}, "label": {Order: tenant.OrderLabel}, "subject": {SubjectLabel: "sub-1"}, "subject by label": {SubjectLabel: "sub-2", Order: tenant.OrderLabel},
		"modality": {Modality: "CT"}, "receiver": {Receiver: "recv-a"}, "study date": {Order: tenant.OrderStudyDate},
		"study date range": {Order: tenant.OrderStudyDate, StudyDateStart: "20200101", StudyDateEnd: "20221231"},
	}
	for name, f := range sessionFilters {
		var want []string
		all, _ := listSessions(e, f, 1000)
		for _, s := range all {
			if !s.AsReceived {
				want = append(want, s.SubjectLabel)
			}
		}
		omitted := f
		omitted.Originals = tenant.OriginalsOmitted
		if omitted.Total() != tenant.TotalUnknown {
			e.Errorf("sessions %s: Total is %v, want unknown", name, omitted.Total())
		}
		for _, limit := range []int{1000, 2, 1} {
			rows, short := listSessions(e, omitted, limit)
			got := make([]string, 0, len(rows))
			for _, s := range rows {
				got = append(got, s.SubjectLabel)
			}
			if !slices.Equal(got, want) || short {
				e.Errorf("sessions %s, pages of %d: %v (a short page before the last: %v), want %v", name, limit, got, short, want)
			}
		}
	}
	scanFilters := map[string]tenant.ScanFilter{
		"newest": {}, "label": {Order: tenant.OrderLabel}, "session": {SubjectLabel: "sub-4", SessionLabel: "ses-1"},
		"session by label": {SubjectLabel: "sub-4", SessionLabel: "ses-1", Order: tenant.OrderLabel}, "subject by label": {SubjectLabel: "sub-1", Order: tenant.OrderLabel},
		"modality": {Modality: "MR"}, "receiver": {Receiver: "recv-a"}, "description": {Order: tenant.OrderSeriesDescription},
		"description prefix": {Order: tenant.OrderSeriesDescription, DescriptionPrefix: "e"},
	}
	for name, f := range scanFilters {
		var want []string
		all, _ := listScans(e, f, 1000)
		for _, s := range all {
			if !s.AsReceived {
				want = append(want, s.Label)
			}
		}
		omitted := f
		omitted.Originals = tenant.OriginalsOmitted
		if omitted.Total() != tenant.TotalUnknown {
			e.Errorf("scans %s: Total is %v, want unknown", name, omitted.Total())
		}
		for _, limit := range []int{1000, 2, 1} {
			rows, short := listScans(e, omitted, limit)
			got := make([]string, 0, len(rows))
			for _, s := range rows {
				got = append(got, s.Label)
			}
			if !slices.Equal(got, want) || short {
				e.Errorf("scans %s, pages of %d: %v (a short page before the last: %v), want %v", name, limit, got, short, want)
			}
		}
	}
	// What is left is not nothing: the wholly de-identified rows.
	rows, _ := listSessions(e, tenant.SessionFilter{Originals: tenant.OriginalsOmitted}, 1000)
	if len(rows) != 2 || rows[0].SubjectLabel != "sub-4" || rows[1].SubjectLabel != "sub-3" {
		e.Errorf("sessions with the rows as received omitted: %v, want sub-4 and sub-3", rows)
	}
	scanRows, _ := listScans(e, tenant.ScanFilter{Originals: tenant.OriginalsOmitted}, 1000)
	var labels []string
	for _, s := range scanRows {
		labels = append(labels, s.Label)
	}
	if !slices.Equal(labels, []string{"scan-g", "scan-f", "scan-e", "scan-b"}) {
		e.Errorf("scans with the rows as received omitted: %v, want scan-g, scan-f, scan-e, scan-b", labels)
	}
}

// listSessions lists every page of ListSessions with f at limit, and says
// whether a page before the last held fewer than limit rows.
func listSessions(e *penv, f tenant.SessionFilter, limit int) (rows []tenant.CatalogSession, short bool) {
	e.Helper()
	page := master.Page{Limit: limit}
	for n := 0; n < 100; n++ {
		got, err := e.p.ListSessions(e.ctx, f, page)
		e.ok("ListSessions", err)
		rows = append(rows, got.Items...)
		if got.Next == "" {
			return rows, short
		}
		short = short || len(got.Items) != limit
		page.Cursor = got.Next
	}
	return rows, short
}

// listScans is listSessions for ListScans.
func listScans(e *penv, f tenant.ScanFilter, limit int) (rows []tenant.CatalogScan, short bool) {
	e.Helper()
	page := master.Page{Limit: limit}
	for n := 0; n < 100; n++ {
		got, err := e.p.ListScans(e.ctx, f, page)
		e.ok("ListScans", err)
		rows = append(rows, got.Items...)
		if got.Next == "" {
			return rows, short
		}
		short = short || len(got.Items) != limit
		page.Cursor = got.Next
	}
	return rows, short
}
