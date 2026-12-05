// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"database/sql"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedKeyReadsCatalogWithoutFileValues guards the catalog's answers
// for a study and a series a receiver that keeps files as received
// archived: to a masked key, GetSeries, ListSeries, GetStudy and
// ListStudies answer the labels, counts, sizes and times but none of the
// values read from the files (the Study and Series Instance UIDs, the
// study date, the modality, the description and number of the series), and
// say so with values_withheld; a plain reader is answered every value and
// no flag.
func TestMaskedKeyReadsCatalogWithoutFileValues(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "ct5n-2062.dcm")})
	path := a.seriesList(t)[0]
	if !a.held(t, path)[0].Profile.IsZero() {
		t.Fatal("the instance was de-identified; the test needs one archived as received")
	}
	sess, err := a.p.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	sc, err := a.p.CatalogSeries(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if sess.StudyUID == "" || sc.SeriesUID == "" || sess.StudyDate == "" || sc.Values.Modality == "" {
		t.Fatalf("the file holds no values to withhold: %+v %+v", sess, sc)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	seriesReq := &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series}
	sessReq := &v1.GetStudyRequest{Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study}
	seriesList := func(c clients) []*v1.Series {
		return append(
			[]*v1.Series{mustCall[*v1.GetSeriesResponse](t, "GetSeries", call(c.catalog.GetSeries, seriesReq)).GetSeries()},
			mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(c.catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"})).GetSeries()...)
	}
	studies := func(c clients) []*v1.Study {
		return append(
			[]*v1.Study{mustCall[*v1.GetStudyResponse](t, "GetStudy", call(c.catalog.GetStudy, sessReq)).GetStudy()},
			mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(c.catalog.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"})).GetStudies()...)
	}

	for _, m := range seriesList(f.as(masked)) {
		if m.GetSeriesInstanceUid() != "" || m.GetModality() != "" || m.GetSeriesDescription() != "" || m.SeriesNumber != nil || !m.GetValuesWithheld() {
			t.Errorf("a masked key's series holds a file value or lacks the flag: %v", m)
		}
		if m.GetLabel() != path.Series || m.GetInstanceCount() != 1 || m.GetSizeBytes() == 0 || m.GetArchiveTime() == nil {
			t.Errorf("a masked key's series lost what is not a file value: %v", m)
		}
	}
	for _, m := range studies(f.as(masked)) {
		if m.GetStudyInstanceUid() != "" || m.GetStudyDate() != "" || len(m.GetModalities()) != 0 || !m.GetValuesWithheld() {
			t.Errorf("a masked key's study holds a file value or lacks the flag: %v", m)
		}
		if m.GetLabel() != path.Study || m.GetSeriesCount() != 1 || m.GetInstanceCount() != 1 || m.GetArchiveTime() == nil {
			t.Errorf("a masked key's study lost what is not a file value: %v", m)
		}
	}
	for _, m := range seriesList(f.as(f.lab1Reader)) {
		if m.GetSeriesInstanceUid() != sc.SeriesUID || m.GetModality() != sc.Values.Modality || m.GetValuesWithheld() {
			t.Errorf("a plain reader's series: %v", m)
		}
	}
	for _, m := range studies(f.as(f.lab1Reader)) {
		if m.GetStudyInstanceUid() != sess.StudyUID || m.GetStudyDate() != sess.StudyDate || m.GetValuesWithheld() {
			t.Errorf("a plain reader's study: %v", m)
		}
	}
}

// TestMaskedKeyFiltersMatchNoAsReceivedRow guards the catalog's filters
// and orders by a value read from the files, which would tell a masked key
// the withheld value by which rows they keep: for a series and a study
// archived as received, a masked key's ListSeries by modality and by series
// description prefix, and ListStudies by modality and by a range of study
// dates, keep no row, while a plain reader's keep it; an order by study
// date, or by series description, still lists the row (last, in label
// order), and a plain reader's is unchanged. That the rows archived
// de-identified are kept is guarded by the tenant contract suite.
func TestMaskedKeyFiltersMatchNoAsReceivedRow(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "ct5n-2062.dcm")})
	path := a.seriesList(t)[0]
	sc, err := a.p.CatalogSeries(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := a.p.CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	seriesOf := func(as caller, req *v1.ListSeriesRequest) int {
		req.Tenant = "lab1"
		return len(mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(f.as(as).catalog.ListSeries, req)).GetSeries())
	}
	studiesOf := func(as caller, req *v1.ListStudiesRequest) int {
		req.Tenant = "lab1"
		return len(mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(f.as(as).catalog.ListStudies, req)).GetStudies())
	}
	prefix := strings.ToLower(sc.Values.SeriesDescription[:3])
	for name, c := range map[string]struct {
		masked, plain int
		count         func(caller) int
	}{
		"series by modality": {0, 1, func(as caller) int {
			return seriesOf(as, &v1.ListSeriesRequest{Modality: sc.Values.Modality})
		}},
		"series by description prefix": {0, 1, func(as caller) int {
			return seriesOf(as, &v1.ListSeriesRequest{SeriesDescriptionPrefix: prefix, Order: v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION})
		}},
		"series in order of description": {1, 1, func(as caller) int {
			return seriesOf(as, &v1.ListSeriesRequest{Order: v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION})
		}},
		"studies by modality": {0, 1, func(as caller) int {
			return studiesOf(as, &v1.ListStudiesRequest{Modality: sc.Values.Modality})
		}},
		"studies by a range of study dates": {0, 1, func(as caller) int {
			return studiesOf(as, &v1.ListStudiesRequest{StudyDateStart: sess.StudyDate, StudyDateEnd: sess.StudyDate, Order: v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE})
		}},
		"studies in order of study date": {1, 1, func(as caller) int {
			return studiesOf(as, &v1.ListStudiesRequest{Order: v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE})
		}},
	} {
		if got := c.count(masked); got != c.masked {
			t.Errorf("%s, masked: %d rows, want %d", name, got, c.masked)
		}
		if got := c.count(f.lab1Reader); got != c.plain {
			t.Errorf("%s, plain reader: %d rows, want %d", name, got, c.plain)
		}
	}
}

// TestMaskedCatalogListsReadNoInstances guards that a masked key's pages of
// the catalog say which series and studies were archived as received from
// the rows themselves and read no instance: with the instances table set
// aside in the tenant's database, so that any statement reading it fails,
// ListSeries (unfiltered, by modality, by description), GetSeries, ListStudies
// and GetStudy still answer, withholding the values of every series, and a
// plain reader's lists answer with them.
func TestMaskedCatalogListsReadNoInstances(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	a := receiveArchive(t, f, [][]byte{corpusFile(t, "ct5n-2062.dcm"), corpusFile(t, "MR_small.dcm"), corpusFile(t, "ct2n-6293.dcm")})
	paths := a.seriesList(t)
	if len(paths) < 2 {
		t.Fatalf("the archive holds %d series, want several", len(paths))
	}
	file, err := driver.SQLiteTenants{DataDir: f.data}.Path("lab1")
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	for _, stmt := range []string{`PRAGMA busy_timeout = 10000`, `PRAGMA legacy_alter_table = ON`, `ALTER TABLE instances RENAME TO instances_set_aside`} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		if _, err := db.Exec(`ALTER TABLE instances_set_aside RENAME TO instances`); err != nil {
			t.Error(err)
		}
	}()

	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	mc := f.as(masked)
	seriesList := mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(mc.catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"})).GetSeries()
	if len(seriesList) != len(paths) {
		t.Fatalf("a masked key's ListSeries answers %d series, want %d", len(seriesList), len(paths))
	}
	for _, m := range seriesList {
		if !m.GetValuesWithheld() || m.GetModality() != "" {
			t.Errorf("a masked key's series is not withheld: %v", m)
		}
	}
	for name, req := range map[string]*v1.ListSeriesRequest{
		"by modality":    {Tenant: "lab1", Modality: "CT"},
		"by description": {Tenant: "lab1", Order: v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION},
	} {
		mustCall[*v1.ListSeriesResponse](t, "ListSeries "+name, call(mc.catalog.ListSeries, req))
	}
	studies := mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(mc.catalog.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"})).GetStudies()
	if len(studies) == 0 {
		t.Fatal("a masked key's ListStudies answers none")
	}
	for _, m := range studies {
		if !m.GetValuesWithheld() || m.GetStudyInstanceUid() != "" {
			t.Errorf("a masked key's study is not withheld: %v", m)
		}
	}
	p := paths[0]
	if m := mustCall[*v1.GetSeriesResponse](t, "GetSeries", call(mc.catalog.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: p.Patient,
		StudyLabel: p.Study, SeriesLabel: p.Series})).GetSeries(); !m.GetValuesWithheld() {
		t.Errorf("a masked key's GetSeries is not withheld: %v", m)
	}
	if m := mustCall[*v1.GetStudyResponse](t, "GetStudy", call(mc.catalog.GetStudy, &v1.GetStudyRequest{Tenant: "lab1", PatientLabel: p.Patient,
		StudyLabel: p.Study})).GetStudy(); !m.GetValuesWithheld() {
		t.Errorf("a masked key's GetStudy is not withheld: %v", m)
	}
	for _, m := range mustCall[*v1.ListSeriesResponse](t, "ListSeries", call(f.as(f.lab1Reader).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1"})).GetSeries() {
		if m.GetValuesWithheld() || m.GetSeriesInstanceUid() == "" {
			t.Errorf("a plain reader's series: %v", m)
		}
	}
}
