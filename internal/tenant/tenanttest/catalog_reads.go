// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testCatalogGets guards the catalog's gets: a patient, a study and a
// series found by their labels compared exactly (a label in another case is
// not found, never taken as the one held), each with its running totals,
// times, receiver, storage and header values as its commits left them, a
// study's modalities each once in byte order, and NotFound for what the
// tenant does not hold.
func testCatalogGets(e *penv) {
	e.catalogTenant()
	sub, err := e.p.CatalogPatient(e.ctx, "pat-a")
	e.ok("CatalogPatient", err)
	// Its id is the one its row was given when first made: a patient's id,
	// never a value of the data, answered beside its label.
	if err := tenant.ValidateCatalogID("patient", sub.ID); err != nil {
		e.Errorf("CatalogPatient pat-a has the id %q: %v", sub.ID, err)
	}
	want := tenant.CatalogPatient{ID: sub.ID, Label: "pat-a", Studies: 2, Instances: 7, Bytes: 3*510 + 3 + 2*513 + 1 + 2*520 + 1,
		Created: at(10), Updated: at(20)}
	if sub != want {
		e.Errorf("CatalogPatient pat-a = %+v, want %+v", sub, want)
	}
	if _, err := e.p.CatalogPatient(e.ctx, "pat-b"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("CatalogPatient of a label held only in another case: %v, want NotFound", err)
	}
	if _, err := e.p.CatalogPatient(e.ctx, "pat-none"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("CatalogPatient of a label not held: %v, want NotFound", err)
	}
	_, err = e.p.CatalogPatient(e.ctx, "not a label")
	e.wantKind("CatalogPatient of text that is not a label", err, fault.Invalid)

	ses, err := e.p.CatalogStudy(e.ctx, "Pat-B", "Stu-X")
	e.ok("CatalogStudy", err)
	if ses.StudyUID != uidOf(1, 3) || ses.StudyDate != "" || !slices.Equal(ses.Modalities, []string{"MR", "SR"}) ||
		ses.Series != 2 || ses.Instances != 5 || ses.Storage != "store" || ses.Receiver != "recv-a" ||
		!ses.Created.Equal(at(30)) || !ses.Updated.Equal(at(31)) {
		e.Errorf("CatalogStudy Pat-B/Stu-X = %+v", ses)
	}
	ses, err = e.p.CatalogStudy(e.ctx, "pat-a", "stu-2")
	e.ok("CatalogStudy", err)
	if ses.StudyDate != "20210301" || ses.Receiver != "recv-b" || !slices.Equal(ses.Modalities, []string{"CT"}) {
		e.Errorf("CatalogStudy pat-a/stu-2 = %+v", ses)
	}
	for _, p := range [][2]string{{"Pat-B", "stu-x"}, {"pat-b", "Stu-X"}, {"pat-a", "stu-3"}, {"pat-c", "stu-2"}} {
		if _, err := e.p.CatalogStudy(e.ctx, p[0], p[1]); fault.KindOf(err) != fault.NotFound {
			e.Errorf("CatalogStudy %s/%s: %v, want NotFound", p[0], p[1], err)
		}
	}

	series, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-c", Study: "stu-1", Series: "ser-pt"})
	e.ok("CatalogSeries", err)
	wantValues := tenant.SeriesValues{Modality: "PT", SeriesDescription: "PET Äbrain", SeriesNumber: -5, HasSeriesNumber: true}
	if series.SeriesUID != seriesOf(4, 0) || series.Values != wantValues || series.Instances != 2 || series.Bytes != 540+541 ||
		series.Storage != "store" || series.Receiver != "recv-b" || series.ManifestSHA256 != sum(40+7000) || !series.Created.Equal(at(40)) {
		e.Errorf("CatalogSeries pat-c/stu-1/ser-pt = %+v", series)
	}
	series, err = e.p.CatalogSeries(e.ctx, label.Path{Patient: "Pat-B", Study: "Stu-X", Series: "ser-sr"})
	e.ok("CatalogSeries", err)
	if series.Values != (tenant.SeriesValues{Modality: "SR"}) {
		e.Errorf("a series whose files held no description or number: %+v", series.Values)
	}
	for _, p := range []label.Path{{Patient: "pat-a", Study: "stu-1", Series: "ser-T1"}, {Patient: "pat-a", Study: "stu-2", Series: "ser-t1"},
		{Patient: "pat-c", Study: "stu-1", Series: "ser-none"}} {
		if _, err := e.p.CatalogSeries(e.ctx, p); fault.KindOf(err) != fault.NotFound {
			e.Errorf("CatalogSeries %v: %v, want NotFound", p, err)
		}
	}
	_, err = e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-a", Study: "", Series: "ser-t1"})
	e.wantKind("CatalogSeries with an empty label", err, fault.Invalid)
}

// testCatalogLists guards each combination of filter and order the lists
// serve: the rows each keeps, in the order it names (newest first by time
// then id; parent first by folded label; study date latest first; series
// description by its folded text), whole when read a row a page at a time,
// with a count only where a running total gives it.
func testCatalogLists(e *penv) {
	e.catalogTenant()
	patients := func(what string, f tenant.PatientFilter, want []string, total int64) {
		e.Helper()
		for _, limit := range []int{1000, 1} {
			got, tot := catalogPages(e, limit, func(p master.Page) (tenant.CatalogPage[tenant.CatalogPatient], error) {
				return e.p.ListPatients(e.ctx, f, p)
			})
			e.wantList(what, patientLabels(got), want)
			e.wantTotal(what, tot, total)
		}
	}
	patients("patients newest first", tenant.PatientFilter{}, []string{"pat-c", "Pat-B", "pat-a"}, 3)
	patients("patients first archived from 30 s", tenant.PatientFilter{Range: tenant.TimeRange{Start: at(30)}}, []string{"pat-c", "Pat-B"}, -1)
	patients("patients first archived before 30 s", tenant.PatientFilter{Range: tenant.TimeRange{End: at(30)}}, []string{"pat-a"}, -1)
	patients("patients by label", tenant.PatientFilter{Order: tenant.OrderLabel}, []string{"pat-a", "Pat-B", "pat-c"}, 3)
	patients("patients by a label prefix in another case", tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: "PAT-B"}, []string{"Pat-B"}, -1)
	patients("patients by a prefix of all", tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: "pat-"}, []string{"pat-a", "Pat-B", "pat-c"}, -1)
	patients("patients by a prefix of none", tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: "x"}, []string{}, -1)

	studies := func(what string, f tenant.StudyFilter, want []string, total int64) {
		e.Helper()
		for _, limit := range []int{1000, 1} {
			got, tot := catalogPages(e, limit, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
				return e.p.ListStudies(e.ctx, f, p)
			})
			e.wantList(what, studyPaths(got), want)
			e.wantTotal(what, tot, total)
		}
	}
	studies("studies newest first", tenant.StudyFilter{}, []string{"pat-c/stu-1", "Pat-B/Stu-X", "pat-a/stu-2", "pat-a/stu-1"}, 4)
	studies("a patient's studies newest first", tenant.StudyFilter{PatientLabel: "pat-a"}, []string{"pat-a/stu-2", "pat-a/stu-1"}, 2)
	studies("a receiver's studies", tenant.StudyFilter{Receiver: "recv-a"}, []string{"Pat-B/Stu-X", "pat-a/stu-1"}, -1)
	studies("the studies of a removed or unknown receiver", tenant.StudyFilter{Receiver: "recv-gone"}, []string{}, -1)
	studies("a modality's studies", tenant.StudyFilter{Modality: "MR"}, []string{"Pat-B/Stu-X", "pat-a/stu-1"}, -1)
	studies("another modality's studies", tenant.StudyFilter{Modality: "CT"}, []string{"pat-a/stu-2"}, -1)
	studies("a modality's studies in a time range", tenant.StudyFilter{Modality: "MR", Range: tenant.TimeRange{End: at(30)}},
		[]string{"pat-a/stu-1"}, -1)
	studies("studies in a time range", tenant.StudyFilter{Range: tenant.TimeRange{Start: at(20), End: at(40)}},
		[]string{"Pat-B/Stu-X", "pat-a/stu-2"}, -1)
	studies("studies by label", tenant.StudyFilter{Order: tenant.OrderLabel},
		[]string{"pat-a/stu-1", "pat-a/stu-2", "Pat-B/Stu-X", "pat-c/stu-1"}, 4)
	studies("a patient's studies by label", tenant.StudyFilter{Order: tenant.OrderLabel, PatientLabel: "Pat-B"}, []string{"Pat-B/Stu-X"}, 1)
	studies("a patient's studies by a label prefix", tenant.StudyFilter{Order: tenant.OrderLabel, PatientLabel: "pat-a", LabelPrefix: "STU-2"},
		[]string{"pat-a/stu-2"}, -1)
	studies("studies by study date", tenant.StudyFilter{Order: tenant.OrderStudyDate}, []string{"pat-a/stu-2", "pat-c/stu-1", "pat-a/stu-1"}, -1)
	studies("studies by study date in a range", tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20200105", StudyDateEnd: "20201231"},
		[]string{"pat-c/stu-1", "pat-a/stu-1"}, -1)
	studies("studies by study date on one day", tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20210301", StudyDateEnd: "20210301"},
		[]string{"pat-a/stu-2"}, -1)
	studies("a patient's studies by study date", tenant.StudyFilter{Order: tenant.OrderStudyDate, PatientLabel: "pat-a"},
		[]string{"pat-a/stu-2", "pat-a/stu-1"}, -1)
	page, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{Modality: "MR"}, master.Page{Limit: 10})
	e.ok("ListStudies", err)
	if len(page.Items) != 2 || !slices.Equal(page.Items[0].Modalities, []string{"MR", "SR"}) || page.Items[0].Series != 2 {
		e.Errorf("a study listed by modality: %+v, want its whole row and every modality", page.Items)
	}
	_, err = e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: "pat-B"}, master.Page{Limit: 10})
	e.wantKind("the studies of a patient not held (another case)", err, fault.NotFound)

	seriesList := func(what string, f tenant.SeriesFilter, want []string, total int64) {
		e.Helper()
		for _, limit := range []int{1000, 1} {
			got, tot := catalogPages(e, limit, func(p master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
				return e.p.ListSeries(e.ctx, f, p)
			})
			e.wantList(what, seriesPaths(got), want)
			e.wantTotal(what, tot, total)
		}
	}
	seriesList("series newest first", tenant.SeriesFilter{}, []string{"pat-c/stu-1/ser-pt", "Pat-B/Stu-X/ser-dwi", "Pat-B/Stu-X/ser-sr",
		"pat-a/stu-2/ser-ct", "pat-a/stu-1/ser-loc", "pat-a/stu-1/ser-t1"}, 6)
	seriesList("a study's series newest first", tenant.SeriesFilter{PatientLabel: "pat-a", StudyLabel: "stu-1"},
		[]string{"pat-a/stu-1/ser-loc", "pat-a/stu-1/ser-t1"}, 2)
	seriesList("a modality's series", tenant.SeriesFilter{Modality: "MR"}, []string{"Pat-B/Stu-X/ser-dwi", "pat-a/stu-1/ser-loc", "pat-a/stu-1/ser-t1"}, -1)
	seriesList("a receiver's series", tenant.SeriesFilter{Receiver: "recv-b"}, []string{"pat-c/stu-1/ser-pt", "pat-a/stu-2/ser-ct"}, -1)
	seriesList("series in a time range", tenant.SeriesFilter{Range: tenant.TimeRange{Start: at(11), End: at(31)}},
		[]string{"Pat-B/Stu-X/ser-sr", "pat-a/stu-2/ser-ct", "pat-a/stu-1/ser-loc"}, -1)
	seriesList("series by label", tenant.SeriesFilter{Order: tenant.OrderLabel}, []string{"pat-a/stu-1/ser-loc", "pat-a/stu-1/ser-t1",
		"pat-a/stu-2/ser-ct", "Pat-B/Stu-X/ser-dwi", "Pat-B/Stu-X/ser-sr", "pat-c/stu-1/ser-pt"}, 6)
	seriesList("a patient's series by label", tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: "pat-a"},
		[]string{"pat-a/stu-1/ser-loc", "pat-a/stu-1/ser-t1", "pat-a/stu-2/ser-ct"}, -1)
	seriesList("a study's series by label", tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: "Pat-B", StudyLabel: "Stu-X"},
		[]string{"Pat-B/Stu-X/ser-dwi", "Pat-B/Stu-X/ser-sr"}, 2)
	seriesList("a study's series by a label prefix", tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: "pat-a", StudyLabel: "stu-1",
		LabelPrefix: "SER-T"}, []string{"pat-a/stu-1/ser-t1"}, -1)
	seriesList("series by series description", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription}, []string{"pat-a/stu-2/ser-ct",
		"Pat-B/Stu-X/ser-dwi", "pat-a/stu-1/ser-loc", "pat-c/stu-1/ser-pt", "pat-a/stu-1/ser-t1"}, -1)
	seriesList("series by a description prefix in another case", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "LOC"},
		[]string{"pat-a/stu-1/ser-loc"}, -1)
	seriesList("series by a description prefix outside ASCII", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "pet Ä"},
		[]string{"pat-c/stu-1/ser-pt"}, -1)
	// A description is folded as the search tables fold it: in full case
	// and without its accents, so another case and no accent find it too.
	seriesList("series by a description prefix outside ASCII in another case", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription,
		DescriptionPrefix: "pet ä"}, []string{"pat-c/stu-1/ser-pt"}, -1)
	seriesList("series by a description prefix without its accent", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription,
		DescriptionPrefix: "PET A"}, []string{"pat-c/stu-1/ser-pt"}, -1)
	// A prefix is folded, not trimmed: its spaces are part of it.
	seriesList("series by a description prefix that ends in a space", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription,
		DescriptionPrefix: "T1 "}, []string{"pat-a/stu-1/ser-t1"}, -1)
	seriesList("series by a description prefix whose space no description has", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription,
		DescriptionPrefix: "Abdomen "}, []string{}, -1)
	seriesList("series by a description prefix of spaces alone", tenant.SeriesFilter{Order: tenant.OrderSeriesDescription,
		DescriptionPrefix: "   "}, []string{}, -1)
	_, err = e.p.ListSeries(e.ctx, tenant.SeriesFilter{PatientLabel: "pat-a", StudyLabel: "stu-9"}, master.Page{Limit: 10})
	e.wantKind("the series of a study not held", err, fault.NotFound)
	_, err = e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: "pat-z"}, master.Page{Limit: 10})
	e.wantKind("the series of a patient not held", err, fault.NotFound)
}

// testCatalogRefusals guards that a list refuses, as Invalid, every
// combination of filter and order no index serves, and a malformed value,
// rather than reading a table to answer it.
func testCatalogRefusals(e *penv) {
	e.catalogTenant()
	page := master.Page{Limit: 10}
	for what, f := range map[string]tenant.PatientFilter{
		"a label prefix with the newest order": {LabelPrefix: "pat"},
		"a time range with the label order":    {Order: tenant.OrderLabel, Range: tenant.TimeRange{Start: at(1)}},
		"the study date order":                 {Order: tenant.OrderStudyDate},
		"a prefix that is not a label's start": {Order: tenant.OrderLabel, LabelPrefix: "sub a"},
		"a time range ending at its start":     {Range: tenant.TimeRange{Start: at(5), End: at(5)}},
	} {
		_, err := e.p.ListPatients(e.ctx, f, page)
		e.wantKind("ListPatients with "+what, err, fault.Invalid)
	}
	for what, f := range map[string]tenant.StudyFilter{
		"a patient and a modality":                 {PatientLabel: "pat-a", Modality: "MR"},
		"a modality and a receiver":                {Modality: "MR", Receiver: "recv-a"},
		"a label prefix with no patient":           {Order: tenant.OrderLabel, LabelPrefix: "stu"},
		"a label prefix with the newest order":     {PatientLabel: "pat-a", LabelPrefix: "stu"},
		"a study date range with the newest order": {StudyDateStart: "20200101"},
		"a time range with the study date order":   {Order: tenant.OrderStudyDate, Range: tenant.TimeRange{Start: at(1)}},
		"a modality with the label order":          {Order: tenant.OrderLabel, Modality: "MR"},
		"a study date range ending before it":      {Order: tenant.OrderStudyDate, StudyDateStart: "20200102", StudyDateEnd: "20200101"},
		"a study date that does not exist":         {Order: tenant.OrderStudyDate, StudyDateStart: "20200230"},
		"a modality in lower case":                 {Modality: "mr"},
		"the series description order":             {Order: tenant.OrderSeriesDescription},
	} {
		_, err := e.p.ListStudies(e.ctx, f, page)
		e.wantKind("ListStudies with "+what, err, fault.Invalid)
	}
	for what, f := range map[string]tenant.SeriesFilter{
		"a study with no patient":                      {StudyLabel: "stu-1"},
		"a patient alone with the newest order":        {PatientLabel: "pat-a"},
		"a study and a modality":                       {PatientLabel: "pat-a", StudyLabel: "stu-1", Modality: "MR"},
		"a label prefix with a patient alone":          {Order: tenant.OrderLabel, PatientLabel: "pat-a", LabelPrefix: "ser"},
		"a description prefix with the newest order":   {DescriptionPrefix: "t1"},
		"a modality with the series description order": {Order: tenant.OrderSeriesDescription, Modality: "MR"},
		"a study with the series description order":    {Order: tenant.OrderSeriesDescription, PatientLabel: "pat-a", StudyLabel: "stu-1"},
		"the study date order":                         {Order: tenant.OrderStudyDate},
		"a description prefix too long": {Order: tenant.OrderSeriesDescription,
			DescriptionPrefix: string(make([]byte, tenant.MaxFoldedDescriptionLength+1))},
	} {
		_, err := e.p.ListSeries(e.ctx, f, page)
		e.wantKind("ListSeries with "+what, err, fault.Invalid)
	}
	_, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{}, master.Page{Limit: 0})
	e.wantKind("ListPatients with a limit of 0", err, fault.Invalid)
}

// testCatalogCursors guards the lists' cursors: opaque and bound to their
// list, order and filter and the tenant (one used elsewhere is Invalid),
// and stable under archives made between pages, a row archived after the
// first page appearing on a later one only when it sorts after the rows
// already answered.
func testCatalogCursors(e *penv) {
	e.catalogTenant()
	first, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{}, master.Page{Limit: 1})
	e.ok("ListPatients", err)
	byLabel, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, master.Page{Limit: 2})
	e.ok("ListPatients", err)
	e.wantList("the first page by label", patientLabels(byLabel.Items), []string{"pat-a", "Pat-B"})
	studies, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: "pat-a"}, master.Page{Limit: 1})
	e.ok("ListStudies", err)
	seriesList, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderSeriesDescription}, master.Page{Limit: 1})
	e.ok("ListSeries", err)

	// Archived between pages: a patient newer than all, one that sorts
	// before the label cursor and one after it.
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-d", study: "stu-1", studyUID: 5, at: 50,
		seriesList: []seriesSpec{{label: "ser-1", modality: "MR", description: "T2", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-aa", study: "stu-1", studyUID: 6, at: 60,
		seriesList: []seriesSpec{{label: "ser-1", modality: "MR", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-z", study: "stu-1", studyUID: 7, at: 70,
		seriesList: []seriesSpec{{label: "ser-1", modality: "MR", instances: 1}}})

	rest, _ := catalogPages(e, 1000, func(p master.Page) (tenant.CatalogPage[tenant.CatalogPatient], error) {
		if p.Cursor == "" {
			p.Cursor = first.Next
		}
		return e.p.ListPatients(e.ctx, tenant.PatientFilter{}, p)
	})
	e.wantList("patients newest first after its first page, with newer ones archived", patientLabels(rest), []string{"Pat-B", "pat-a"})
	rest, _ = catalogPages(e, 1000, func(p master.Page) (tenant.CatalogPage[tenant.CatalogPatient], error) {
		if p.Cursor == "" {
			p.Cursor = byLabel.Next
		}
		return e.p.ListPatients(e.ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, p)
	})
	e.wantList("patients by label after its first page, with others archived", patientLabels(rest), []string{"pat-c", "pat-d", "pat-z"})
	next, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderSeriesDescription}, master.Page{Limit: 10, Cursor: seriesList.Next})
	e.ok("ListSeries", err)
	e.wantList("the first page by description", seriesPaths(seriesList.Items), []string{"pat-a/stu-2/ser-ct"})
	e.wantList("series by description after the first page, with one archived after it", seriesPaths(next.Items),
		[]string{"Pat-B/Stu-X/ser-dwi", "pat-a/stu-1/ser-loc", "pat-c/stu-1/ser-pt", "pat-a/stu-1/ser-t1", "pat-d/stu-1/ser-1"})

	for what, call := range map[string]func() error{
		"a newest cursor with the label order": func() error {
			_, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, master.Page{Limit: 1, Cursor: first.Next})
			return err
		},
		"a cursor with another filter": func() error {
			_, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{Order: tenant.OrderLabel, LabelPrefix: "pat"},
				master.Page{Limit: 1, Cursor: byLabel.Next})
			return err
		},
		"a patient list's cursor in the study list": func() error {
			_, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{}, master.Page{Limit: 1, Cursor: first.Next})
			return err
		},
		"a cursor with another patient": func() error {
			_, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: "pat-c"}, master.Page{Limit: 1, Cursor: studies.Next})
			return err
		},
		"a cursor cut short": func() error {
			_, err := e.p.ListPatients(e.ctx, tenant.PatientFilter{}, master.Page{Limit: 1, Cursor: first.Next[:len(first.Next)-2]})
			return err
		},
		"a cursor of the instance list in the series list": func() error {
			_, c, err := e.p.ListHeldInstances(e.ctx, label.Path{Patient: "pat-a", Study: "stu-1", Series: "ser-t1"}, master.Page{Limit: 1})
			e.ok("ListHeldInstances", err)
			_, err = e.p.ListSeries(e.ctx, tenant.SeriesFilter{}, master.Page{Limit: 1, Cursor: c})
			return err
		},
	} {
		e.wantKind(what, call(), fault.Invalid)
	}
	other := e.open(e.T, "other-tenant")
	_, err = other.ListPatients(e.ctx, tenant.PatientFilter{}, master.Page{Limit: 1, Cursor: first.Next})
	e.wantKind("a cursor of another tenant", err, fault.Invalid)
}

// testCatalogInstances guards the reads of a series' instances by its
// labels: every instance held, whichever reception confirmed it, in order
// of SOP Instance UID and paged, never a claim not confirmed; one instance
// by the series' labels and its UID, NotFound when the series does not hold
// it (held in another series, only claimed, or not there) and when the series
// is not there.
func testCatalogInstances(e *penv) {
	e.catalogTenant()
	t1 := label.Path{Patient: "pat-a", Study: "stu-1", Series: "ser-t1"}
	// A later arrival of the study adds one instance to ser-t1 and claims
	// another without confirming it.
	r, _, err := e.p.OpenReception(e.ctx, "recv-a", uidOf(1, 1), e.id("rc"), at(90))
	e.ok("OpenReception", err)
	more := func(k int) tenant.ReceivedFile {
		uid := instanceOf(1, 0, k)
		return tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: uid, SeriesUID: seriesOf(1, 0), StudyUID: r.StudyUID,
			SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 900 + int64(k), SHA256: sum(9000 + k),
			Incoming: r.ID + "/" + uid + ".dcm", Association: "assoc2"}
	}
	held, claimed := more(7), more(8)
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{held, claimed}, at(91), nil)
	e.ok("AddReceivedFiles", err)
	r = e.stepTo(r, "identified", "store")
	e.claim(r, claimOf(claimed))
	e.commitValues(r, t1, 95, tenant.SeriesValuesOf("", "MR", "", ""), []tenant.ReceivedFile{held})

	got := allPages(e, 2, func(p master.Page) ([]tenant.SeriesInstance, string, error) {
		return e.p.ListHeldInstances(e.ctx, t1, p)
	})
	var uids []string
	for _, in := range got {
		uids = append(uids, in.SOPInstanceUID)
	}
	want := []string{instanceOf(1, 0, 0), instanceOf(1, 0, 1), instanceOf(1, 0, 2), held.SOPInstanceUID}
	slices.Sort(want)
	e.wantList("a series' held instances", uids, want)
	if len(got) == 4 {
		for _, in := range got {
			if in.SOPInstanceUID == held.SOPInstanceUID && (in.ReceptionID != r.ID || in.Size != held.Size || in.Storage != "store" ||
				in.ArchivedSHA256 != held.SHA256 || !in.Held.Equal(at(95))) {
				e.Errorf("the instance a later arrival confirmed: %+v", in)
			}
		}
	}
	in, err := e.p.HeldInstance(e.ctx, t1, held.SOPInstanceUID)
	e.ok("HeldInstance", err)
	if in.SOPInstanceUID != held.SOPInstanceUID || in.Length != held.Size || in.Key == "" {
		e.Errorf("HeldInstance = %+v", in)
	}
	for what, c := range map[string]struct {
		path label.Path
		uid  string
	}{
		"an instance only claimed":        {t1, claimed.SOPInstanceUID},
		"an instance of another series":   {t1, instanceOf(1, 1, 0)},
		"an instance not there":           {t1, uidOf(3, 99999)},
		"a series in another case":        {label.Path{Patient: "pat-a", Study: "stu-1", Series: "Ser-t1"}, instanceOf(1, 0, 0)},
		"the right UID in another series": {label.Path{Patient: "pat-a", Study: "stu-1", Series: "ser-loc"}, instanceOf(1, 0, 0)},
	} {
		_, err := e.p.HeldInstance(e.ctx, c.path, c.uid)
		e.wantKind("HeldInstance of "+what, err, fault.NotFound)
	}
	_, err = e.p.HeldInstance(e.ctx, t1, "not-a-uid")
	e.wantKind("HeldInstance of a UID that is not one", err, fault.Invalid)
	_, _, err = e.p.ListHeldInstances(e.ctx, label.Path{Patient: "pat-a", Study: "stu-1", Series: "ser-none"}, master.Page{Limit: 10})
	e.wantKind("ListHeldInstances of a series not there", err, fault.NotFound)
	_, next, err := e.p.ListHeldInstances(e.ctx, t1, master.Page{Limit: 1})
	e.ok("ListHeldInstances", err)
	_, _, err = e.p.ListHeldInstances(e.ctx, label.Path{Patient: "pat-a", Study: "stu-1", Series: "ser-loc"}, master.Page{Limit: 1, Cursor: next})
	e.wantKind("an instance cursor with another series", err, fault.Invalid)
}

// testCatalogValuesKept guards that a series and a study keep the first
// header values they were given: a later commit with other values changes
// none of them (a listing's order does not move under a reader), and fills
// each one still empty, which the lists then find it by.
func testCatalogValuesKept(e *penv) {
	e.catalogTenant()
	r, _, err := e.p.OpenReception(e.ctx, "recv-b", uidOf(1, 3), e.id("rc"), at(100))
	e.ok("OpenReception", err)
	f := func(i, k int) tenant.ReceivedFile {
		uid := instanceOf(3, i, k)
		return tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: uid, SeriesUID: seriesOf(3, i), StudyUID: r.StudyUID,
			SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 700, SHA256: sum(8000 + i*10 + k),
			Incoming: r.ID + "/" + uid + ".dcm", Association: "assoc3"}
	}
	sr, dwi := f(0, 50), f(1, 50)
	_, err = e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{sr, dwi}, at(101), nil)
	e.ok("AddReceivedFiles", err)
	r = e.stepTo(r, "identified", "store")
	e.commitValues(r, label.Path{Patient: "Pat-B", Study: "Stu-X", Series: "ser-sr"}, 110,
		tenant.SeriesValuesOf("20220202", "OT", "Report", "9"), []tenant.ReceivedFile{sr})
	e.commitValues(r, label.Path{Patient: "Pat-B", Study: "Stu-X", Series: "ser-dwi"}, 111,
		tenant.SeriesValuesOf("20230303", "CT", "other", "1"), []tenant.ReceivedFile{dwi})

	series, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "Pat-B", Study: "Stu-X", Series: "ser-sr"})
	e.ok("CatalogSeries", err)
	if series.Values != (tenant.SeriesValues{Modality: "SR", SeriesDescription: "Report", SeriesNumber: 9, HasSeriesNumber: true}) {
		e.Errorf("a series' empty values after a later commit: %+v, want the modality kept and the rest filled", series.Values)
	}
	series, err = e.p.CatalogSeries(e.ctx, label.Path{Patient: "Pat-B", Study: "Stu-X", Series: "ser-dwi"})
	e.ok("CatalogSeries", err)
	if series.Values != (tenant.SeriesValues{Modality: "MR", SeriesDescription: "dwi b1000", SeriesNumber: 7, HasSeriesNumber: true}) ||
		!series.Updated.Equal(at(111)) || series.Instances != 5 || series.Receiver != "recv-a" {
		e.Errorf("a series' held values after a later commit with others: %+v", series)
	}
	ses, err := e.p.CatalogStudy(e.ctx, "Pat-B", "Stu-X")
	e.ok("CatalogStudy", err)
	if ses.StudyDate != "20220202" || !slices.Equal(ses.Modalities, []string{"MR", "SR"}) || ses.Receiver != "recv-a" ||
		!ses.Updated.Equal(at(111)) || !ses.Created.Equal(at(30)) {
		e.Errorf("a study after a later arrival: %+v, want its empty study date filled and the rest kept", ses)
	}
	got, _ := catalogPages(e, 10, func(p master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
		return e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderSeriesDescription, DescriptionPrefix: "rep"}, p)
	})
	e.wantList("a description filled later", seriesPaths(got), []string{"Pat-B/Stu-X/ser-sr"})
	dated, _ := catalogPages(e, 10, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
		return e.p.ListStudies(e.ctx, tenant.StudyFilter{Order: tenant.OrderStudyDate, StudyDateStart: "20220101"}, p)
	})
	e.wantList("a study date filled later", studyPaths(dated), []string{"Pat-B/Stu-X"})
	_, err = e.p.CommitSeries(e.ctx, tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesOf(3, 0),
		PatientLabel: "Pat-B", StudyLabel: "Stu-X", SeriesLabel: "ser-sr", Storage: "store", At: at(120),
		Values: tenant.SeriesValues{Modality: "mr"}, Instances: []tenant.ConfirmedInstance{{SOPInstanceUID: sr.SOPInstanceUID,
			Key: "data/Pat-B/Stu-X/ser-sr/" + sr.SOPInstanceUID + ".dcm", Size: 1, ArchivedSHA256: sum(1)}}})
	e.wantKind("a commit with a value not of its kind", err, fault.Invalid)
}
