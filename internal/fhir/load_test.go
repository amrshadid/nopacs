// SPDX-License-Identifier: Apache-2.0

package fhir

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// catalog is a study of three series, read a page of one row at a time,
// so every list is read past its first page.
type catalog struct {
	study      tenant.CatalogStudy
	seriesList []tenant.CatalogSeries
	instances  map[string][]string
}

// CatalogStudy implements Catalog.
func (c catalog) CatalogStudy(_ context.Context, patient, study string) (tenant.CatalogStudy, error) {
	if patient != c.study.PatientLabel || study != c.study.Label {
		return tenant.CatalogStudy{}, fault.New(fault.NotFound, "no such study")
	}
	return c.study, nil
}

// ListSeries implements Catalog.
func (c catalog) ListSeries(_ context.Context, _ tenant.SeriesFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	i := 0
	if page.Cursor != "" {
		i = int(page.Cursor[0] - '0')
	}
	out := tenant.CatalogPage[tenant.CatalogSeries]{Items: c.seriesList[i : i+1]}
	if i+1 < len(c.seriesList) {
		out.Next = string(rune('0' + i + 1))
	}
	return out, nil
}

// ListHeldInstances implements Catalog.
func (c catalog) ListHeldInstances(_ context.Context, path label.Path, page master.Page) ([]tenant.SeriesInstance, string, error) {
	uids := c.instances[path.Series]
	i := 0
	if page.Cursor != "" {
		i = int(page.Cursor[0] - '0')
	}
	if len(uids) == 0 {
		return nil, "", nil
	}
	next := ""
	if i+1 < len(uids) {
		next = string(rune('0' + i + 1))
	}
	return []tenant.SeriesInstance{{SOPInstanceUID: uids[i]}}, next, nil
}

// testCatalog returns a catalog of one study: series "a" without a series
// number, "b" number 2, "c" number 1 whose metadata file cannot be read.
func testCatalog() catalog {
	return catalog{
		study: tenant.CatalogStudy{PatientLabel: "s", Label: "e", StudyUID: "2.25.9", StudyDate: "20200101", Instances: 4},
		seriesList: []tenant.CatalogSeries{
			{PatientLabel: "s", StudyLabel: "e", Label: "a", SeriesUID: "2.25.9.3", Instances: 1, Values: tenant.SeriesValues{Modality: "SR"}},
			{PatientLabel: "s", StudyLabel: "e", Label: "b", SeriesUID: "2.25.9.2", Instances: 2,
				Values: tenant.SeriesValues{Modality: "CT", SeriesNumber: 2, HasSeriesNumber: true}},
			{PatientLabel: "s", StudyLabel: "e", Label: "c", SeriesUID: "2.25.9.1", Instances: 1,
				Values: tenant.SeriesValues{Modality: "CT", SeriesNumber: 1, HasSeriesNumber: true}},
		},
		instances: map[string][]string{"a": {"2.25.9.3.1"}, "b": {"2.25.9.2.1", "2.25.9.2.2"}, "c": {"2.25.9.1.1"}},
	}
}

// testFacts reads series "a" with a class, "b" with classes and numbers, and
// "c" as a metadata file that cannot be read.
func testFacts(_ context.Context, sc tenant.CatalogSeries) (map[string]InstanceFacts, error) {
	switch sc.Label {
	case "a":
		return map[string]InstanceFacts{"2.25.9.3.1": {SOPClass: "1.2.840.10008.5.1.4.1.1.88.11"}}, nil
	case "b":
		return map[string]InstanceFacts{"2.25.9.2.1": {SOPClass: "1.2.840.10008.5.1.4.1.1.2", Number: "7"},
			"2.25.9.2.2": {SOPClass: "1.2.840.10008.5.1.4.1.1.2", Number: "x"}}, nil
	}
	return nil, ErrNoFacts
}

// TestLoadReadsTheStudy guards Load against the catalog: the study's
// UID, date and labels; its series in order of series number, one without
// a number last; every page of each list read; each instance with its
// class and a number only when it is one; and a series whose metadata cannot
// be read written with its count and no instance.
func TestLoadReadsTheStudy(t *testing.T) {
	s, err := Load(context.Background(), testCatalog(), testFacts, "lab", "s", "e", false)
	if err != nil {
		t.Fatal(err)
	}
	if s.UID != "2.25.9" || s.StudyDate != "20200101" || s.Tenant != "lab" || len(s.Series) != 3 {
		t.Fatalf("study %+v", s)
	}
	order := []string{s.Series[0].UID, s.Series[1].UID, s.Series[2].UID}
	if order[0] != "2.25.9.1" || order[1] != "2.25.9.2" || order[2] != "2.25.9.3" {
		t.Errorf("series in order %v", order)
	}
	if len(s.Series[0].Listed) != 0 || s.Series[0].Instances != 1 {
		t.Errorf("a series without facts: %+v", s.Series[0])
	}
	b := s.Series[1].Listed
	if len(b) != 2 || b[0].UID != "2.25.9.2.1" || !b[0].HasNumber || b[0].Number != 7 || b[1].HasNumber || b[1].SOPClass != "1.2.840.10008.5.1.4.1.1.2" {
		t.Errorf("series b's instances %+v", b)
	}
	if len(s.Series[2].Listed) != 1 || s.Series[2].Listed[0].SOPClass != "1.2.840.10008.5.1.4.1.1.88.11" {
		t.Errorf("series a's instances %+v", s.Series[2].Listed)
	}
}

// TestLoadBounds guards what Load leaves out or refuses: no instance listed
// in a study past MaxListedInstances or past MaxListedSeries series, none
// in a series with one instance of unknown class, ErrNoStudy for a study
// not held, and a storage that does not answer for a series' metadata file
// a series without its instances, never a failed read.
func TestLoadBounds(t *testing.T) {
	ctx := context.Background()
	noneListed := func(what string, s Study) {
		t.Helper()
		for _, se := range s.Series {
			if len(se.Listed) != 0 {
				t.Errorf("%s lists %s's instances", what, se.UID)
			}
		}
	}
	big := testCatalog()
	big.study.Instances = MaxListedInstances + 1
	s, err := Load(ctx, big, testFacts, "lab", "s", "e", false)
	if err != nil {
		t.Fatal(err)
	}
	noneListed("a study past the instances' bound", s)
	many := testCatalog()
	for i := len(many.seriesList); i <= MaxListedSeries; i++ {
		many.seriesList = append(many.seriesList, tenant.CatalogSeries{PatientLabel: "s", StudyLabel: "e", Label: "x", SeriesUID: "2.25.9.9", Values: tenant.SeriesValues{Modality: "CT"}})
	}
	pages := catalogPaged{catalog: many}
	if s, err = Load(ctx, pages, testFacts, "lab", "s", "e", false); err != nil || len(s.Series) != MaxListedSeries+1 {
		t.Fatalf("a study of many series: %d series, %v", len(s.Series), err)
	}
	noneListed("a study past the series' bound", s)
	partial := func(ctx context.Context, sc tenant.CatalogSeries) (map[string]InstanceFacts, error) {
		m, err := testFacts(ctx, sc)
		delete(m, "2.25.9.2.2")
		return m, err
	}
	if s, err = Load(ctx, testCatalog(), partial, "lab", "s", "e", false); err != nil || len(s.Series[1].Listed) != 0 {
		t.Errorf("a series with an instance of unknown class lists %d, %v", len(s.Series[1].Listed), err)
	}
	if _, err := Load(ctx, testCatalog(), testFacts, "lab", "s", "other", false); !errors.Is(err, ErrNoStudy) {
		t.Errorf("a study not held: %v", err)
	}
	failing := func(context.Context, tenant.CatalogSeries) (map[string]InstanceFacts, error) {
		return nil, errors.New("the storage is away")
	}
	s, err = Load(ctx, testCatalog(), failing, "lab", "s", "e", false)
	if err != nil || len(s.Series) != 3 {
		t.Fatalf("a storage away: %v", err)
	}
	noneListed("a series whose storage is away", s)
}

// catalogPaged is a catalog whose series come in one page, for a study
// longer than the one-row pages of catalog can list.
type catalogPaged struct{ catalog }

// ListSeries implements Catalog.
func (c catalogPaged) ListSeries(context.Context, tenant.SeriesFilter, master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
	return tenant.CatalogPage[tenant.CatalogSeries]{Items: c.seriesList}, nil
}

// TestLoadLeavesOutWhatWasArchivedAsReceived guards the values a sender
// gave: in a study one series of which was archived as received, a webhook
// not marked gets no Study Instance UID or date, and that series only as a
// count (its series UID, description and instances never); a study all
// of whose series were archived as received is ErrAsReceived; and a webhook
// marked allow_identified gets every value.
func TestLoadLeavesOutWhatWasArchivedAsReceived(t *testing.T) {
	ctx := context.Background()
	mixed := testCatalog()
	mixed.study.AsReceived = true
	mixed.seriesList[1].AsReceived = true
	s, err := Load(ctx, mixed, testFacts, "lab", "s", "e", false)
	if err != nil {
		t.Fatal(err)
	}
	if s.UID != "" || s.StudyDate != "" || len(s.Series) != 2 || s.SeriesLeftOut != 1 || s.InstancesLeftOut != 2 {
		t.Fatalf("a mixed study: %+v", s)
	}
	b, err := ImagingStudy(s, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"2.25.9\"", "2.25.9.2", "20200101", "2020-01-01"} {
		if strings.Contains(string(b), v) {
			t.Errorf("the resource holds %s, a value archived as received: %s", v, b)
		}
	}
	if !strings.Contains(string(b), `"numberOfSeries":3,"numberOfInstances":4`) {
		t.Errorf("the totals do not count the series left out: %s", b)
	}
	all := testCatalog()
	all.study.AsReceived = true
	for i := range all.seriesList {
		all.seriesList[i].AsReceived = true
	}
	if _, err := Load(ctx, all, testFacts, "lab", "s", "e", false); !errors.Is(err, ErrAsReceived) {
		t.Errorf("a study archived as received, unmarked: %v", err)
	}
	s, err = Load(ctx, all, testFacts, "lab", "s", "e", true)
	if err != nil || s.UID != "2.25.9" || s.StudyDate != "20200101" || len(s.Series) != 3 || s.SeriesLeftOut != 0 || len(s.Series[1].Listed) != 2 {
		t.Errorf("a study archived as received, marked: %+v, %v", s, err)
	}
}

// patientCatalog is a tenant's reads of a patient's studies, live and
// hidden, a page of one row at a time.
type patientCatalog struct {
	live   []tenant.CatalogStudy
	hidden []tenant.CatalogStudy
	series map[string][]tenant.CatalogSeries
}

// ListStudies implements StudyReads.
func (c patientCatalog) ListStudies(_ context.Context, f tenant.StudyFilter, page master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
	if f.PatientLabel != "p" {
		return tenant.CatalogPage[tenant.CatalogStudy]{}, fault.New(fault.NotFound, "no such patient")
	}
	i := 0
	if page.Cursor != "" {
		i = int(page.Cursor[0] - '0')
	}
	out := tenant.CatalogPage[tenant.CatalogStudy]{Items: c.live[i : i+1]}
	if i+1 < len(c.live) {
		out.Next = string(rune('0' + i + 1))
	}
	return out, nil
}

// ListHiddenStudies implements HiddenCatalog.
func (c patientCatalog) ListHiddenStudies(context.Context, string) ([]tenant.CatalogStudy, error) {
	return c.hidden, nil
}

// ListHiddenSeries implements HiddenCatalog.
func (c patientCatalog) ListHiddenSeries(_ context.Context, patient, study string) ([]tenant.CatalogSeries, error) {
	return c.series[patient+"/"+study], nil
}

// TestPatientStudiesAndHidden guards the studies a whole-patient event
// sends: every live study across pages, none for a patient the catalog
// does not hold, the hidden ones of a delete, the bound that cuts a longer
// list, and the removal of a hidden study judged by its hidden series: all
// as received is never sent, one de-identified series is, and a study that
// hid nothing is not taken for one never sent.
func TestPatientStudiesAndHidden(t *testing.T) {
	c := patientCatalog{
		live:   []tenant.CatalogStudy{{ID: "std_1", PatientLabel: "p", Label: "a"}, {ID: "std_2", PatientLabel: "p", Label: "b"}, {ID: "std_3", PatientLabel: "p", Label: "c"}},
		hidden: []tenant.CatalogStudy{{ID: "std_h", PatientLabel: "p", Label: "h"}},
		series: map[string][]tenant.CatalogSeries{
			"p/allraw": {{AsReceived: true}, {AsReceived: true}},
			"p/mixed":  {{AsReceived: true}, {AsReceived: false}},
		},
	}
	names, more, err := PatientStudies(context.Background(), c, "p")
	if err != nil || more || len(names) != 3 || names[2] != (StudyName{PatientLabel: "p", StudyLabel: "c", StudyID: "std_3"}) {
		t.Errorf("live studies %v more %v: %v", names, more, err)
	}
	if names, _, err := PatientStudies(context.Background(), c, "nobody"); err != nil || len(names) != 0 {
		t.Errorf("an absent patient: %v %v", names, err)
	}
	hidden, _, err := HiddenStudies(context.Background(), c, "p")
	if err != nil || len(hidden) != 1 || hidden[0].StudyID != "std_h" || hidden[0].StudyLabel != "h" {
		t.Errorf("hidden studies %v: %v", hidden, err)
	}
	for study, want := range map[string]bool{"allraw": true, "mixed": false, "none": false} {
		if got, err := HiddenAsReceived(context.Background(), c, "p", study); err != nil || got != want {
			t.Errorf("HiddenAsReceived(%s) = %v, %v; want %v", study, got, err, want)
		}
	}
}

// TestNoStudyJudgesTheHiddenRows guards the error for a study the catalog
// does not hold: ErrAsReceived only for a reader that may not carry the
// sender's values and a study whose hidden series were all archived as
// received, ErrNoStudy for a marked reader, a study with a de-identified
// series, one with no hidden rows, and a catalog that reads none.
func TestNoStudyJudgesTheHiddenRows(t *testing.T) {
	c := patientCatalog{series: map[string][]tenant.CatalogSeries{
		"p/allraw": {{AsReceived: true}, {AsReceived: true}},
		"p/mixed":  {{AsReceived: true}, {AsReceived: false}},
	}}
	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		cat        any
		study      string
		identified bool
		want       error
	}{
		{"all as received", c, "allraw", false, ErrAsReceived},
		{"all as received, marked reader", c, "allraw", true, ErrNoStudy},
		{"one de-identified series", c, "mixed", false, ErrNoStudy},
		{"nothing hidden", c, "none", false, ErrNoStudy},
		{"a catalog without hidden reads", catalog{}, "allraw", false, ErrNoStudy},
	} {
		if got := NoStudy(ctx, tc.cat, "p", tc.study, tc.identified); !errors.Is(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// The tenant's whole pipeline is what the server hands the readers here: if it
// stopped carrying the reads of the rows a delete hides, or the list of a
// patient's studies, a patient's delete would be silently passed, so the
// build fails instead.
var (
	_ HiddenCatalog = tenant.Pipeline(nil)
	_ StudyReads    = tenant.Pipeline(nil)
)

// rowCatalog is a catalog that also keeps the SOP Classes of its instance
// search rows (tenant.SeriesClasses).
type rowCatalog struct {
	catalog
	classes map[string]string
}

// SeriesSOPClasses implements tenant.SeriesClasses.
func (c rowCatalog) SeriesSOPClasses(context.Context, label.Path) (map[string]string, error) {
	return c.classes, nil
}

// TestLoadReadsAnOmittedLinesClassFromItsRow guards the SOP class of an
// instance whose line of the series' metadata file left its data set out
// for its length and so has none: the class its instance search row holds
// is written in the payload (FHIR ImagingStudy series.instance.sopClass),
// where it used to leave the whole series without its instances.
func TestLoadReadsAnOmittedLinesClassFromItsRow(t *testing.T) {
	omitted := func(_ context.Context, sc tenant.CatalogSeries) (map[string]InstanceFacts, error) {
		if sc.Label == "a" {
			return map[string]InstanceFacts{"2.25.9.3.1": {}}, nil
		}
		return testFacts(context.Background(), sc)
	}
	const class = "1.2.840.10008.5.1.4.1.1.88.22"
	cat := rowCatalog{catalog: testCatalog(), classes: map[string]string{"2.25.9.3.1": class}}
	s, err := Load(context.Background(), cat, omitted, "lab", "s", "e", false)
	if err != nil {
		t.Fatal(err)
	}
	got := s.Series[2].Listed
	if len(got) != 1 || got[0].SOPClass != class {
		t.Fatalf("series a's instances %+v, want one of the class its row holds", got)
	}
	js, err := ImagingStudy(s, true)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(js), `"urn:oid:`+class+`"`) {
		t.Errorf("the payload does not carry the class of the omitted line: %s", js)
	}
}
