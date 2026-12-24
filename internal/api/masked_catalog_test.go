// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestMaskedKeyReadsCatalogWithoutFileValues guards the catalog's answers
// for a study and a series a receiver that keeps files as received
// archived: to a masked key, GetSeries, ListSeries, GetStudy and
// ListStudies answer the labels and times but none of the values read from
// the files (the Study and Series Instance UIDs, the study date, the
// modality, the description and number of the series), and say so with
// values_withheld, nor, while the tenant's mask is off, the counts and
// sizes, and say so with counts_withheld; a plain reader is answered every
// value and count and no flag.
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
		if m.GetInstanceCount() != 0 || m.GetSizeBytes() != 0 || !m.GetCountsWithheld() {
			t.Errorf("a masked key's series holds its counts or lacks their flag: %v", m)
		}
		if m.GetLabel() != path.Series || m.GetArchiveTime() == nil {
			t.Errorf("a masked key's series lost its label or times: %v", m)
		}
	}
	for _, m := range studies(f.as(masked)) {
		if m.GetStudyInstanceUid() != "" || m.GetStudyDate() != "" || len(m.GetModalities()) != 0 || !m.GetValuesWithheld() {
			t.Errorf("a masked key's study holds a file value or lacks the flag: %v", m)
		}
		if m.GetSeriesCount() != 0 || m.GetInstanceCount() != 0 || m.GetSizeBytes() != 0 || !m.GetCountsWithheld() {
			t.Errorf("a masked key's study holds its counts or lacks their flag: %v", m)
		}
		if m.GetLabel() != path.Study || m.GetArchiveTime() == nil {
			t.Errorf("a masked key's study lost its label or times: %v", m)
		}
	}
	for _, m := range seriesList(f.as(f.lab1Reader)) {
		if m.GetSeriesInstanceUid() != sc.SeriesUID || m.GetModality() != sc.Values.Modality || m.GetValuesWithheld() ||
			m.GetInstanceCount() != 1 || m.GetCountsWithheld() {
			t.Errorf("a plain reader's series: %v", m)
		}
	}
	for _, m := range studies(f.as(f.lab1Reader)) {
		if m.GetStudyInstanceUid() != sess.StudyUID || m.GetStudyDate() != sess.StudyDate || m.GetValuesWithheld() ||
			m.GetSeriesCount() != 1 || m.GetInstanceCount() != 1 || m.GetCountsWithheld() {
			t.Errorf("a plain reader's study: %v", m)
		}
	}
}

// TestMaskedKeyReadsNoCountOfAStudyArchivedAsReceived guards the counts the
// catalog answers a masked key while the tenant's mask is off: a study
// holding a series archived as received, and its patient, are answered with
// series, instance and study counts and sizes of 0 and counts_withheld, by
// GetPatient, ListPatients, GetStudy and ListStudies, since the key's
// searches leave that study out and its counts would tell of it; a patient
// and a study archived de-identified keep every count, as a plain reader is
// answered them, and a plain reader is answered every count of both.
func TestMaskedKeyReadsNoCountOfAStudyArchivedAsReceived(t *testing.T) {
	t.Parallel()
	f, a, raw, clean := mixedSeries(t)
	if raw.Patient == clean.Patient {
		t.Fatalf("the fixture's two series are of one patient %s; the test needs two", raw.Patient)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	patients := func(as caller) map[string]*v1.Patient {
		out := map[string]*v1.Patient{}
		for _, p := range []label.Path{raw, clean} {
			out["get "+p.Patient] = mustCall[*v1.GetPatientResponse](t, "GetPatient", call(f.as(as).catalog.GetPatient,
				&v1.GetPatientRequest{Tenant: "lab1", PatientLabel: p.Patient})).GetPatient()
		}
		for _, p := range mustCall[*v1.ListPatientsResponse](t, "ListPatients", call(f.as(as).catalog.ListPatients, &v1.ListPatientsRequest{Tenant: "lab1"})).GetPatients() {
			out["list "+p.GetLabel()] = p
		}
		return out
	}
	studies := func(as caller) map[string]*v1.Study {
		out := map[string]*v1.Study{}
		for _, p := range []label.Path{raw, clean} {
			out["get "+p.Patient] = mustCall[*v1.GetStudyResponse](t, "GetStudy", call(f.as(as).catalog.GetStudy,
				&v1.GetStudyRequest{Tenant: "lab1", PatientLabel: p.Patient, StudyLabel: p.Study})).GetStudy()
		}
		for _, s := range mustCall[*v1.ListStudiesResponse](t, "ListStudies", call(f.as(as).catalog.ListStudies, &v1.ListStudiesRequest{Tenant: "lab1"})).GetStudies() {
			out["list "+s.GetPatientLabel()] = s
		}
		return out
	}
	rawStudy, err := a.p.CatalogStudy(ctx, raw.Patient, raw.Study)
	if err != nil {
		t.Fatal(err)
	}
	if !rawStudy.AsReceived || rawStudy.Instances != 2 {
		t.Fatalf("the mixed study is %+v, want one archived as received holding two instances", rawStudy)
	}
	plainPatients, plainStudies := patients(f.lab1Reader), studies(f.lab1Reader)
	for name, p := range patients(masked) {
		plain := plainPatients[name]
		switch {
		case plain == nil:
			t.Errorf("%s: a masked key is answered a patient a plain reader is not: %v", name, p)
		case p.GetLabel() == raw.Patient && (p.GetStudyCount() != 0 || p.GetInstanceCount() != 0 || p.GetSizeBytes() != 0 || !p.GetCountsWithheld()):
			t.Errorf("%s: a masked key's patient of the study archived as received holds counts or lacks the flag: %v", name, p)
		case p.GetLabel() == clean.Patient && (p.GetStudyCount() != plain.GetStudyCount() || p.GetInstanceCount() != plain.GetInstanceCount() ||
			p.GetSizeBytes() != plain.GetSizeBytes() || p.GetCountsWithheld() || p.GetInstanceCount() == 0):
			t.Errorf("%s: a masked key's de-identified patient is %v, a plain reader's %v", name, p, plain)
		}
		if plain.GetCountsWithheld() || plain.GetInstanceCount() == 0 {
			t.Errorf("%s: a plain reader's patient is %v", name, plain)
		}
	}
	if got := plainPatients["get "+raw.Patient].GetInstanceCount(); got != rawStudy.Instances {
		t.Errorf("a plain reader's patient of the mixed study counts %d instances, want %d", got, rawStudy.Instances)
	}
	for name, s := range studies(masked) {
		plain := plainStudies[name]
		switch {
		case plain == nil:
			t.Errorf("%s: a masked key is answered a study a plain reader is not: %v", name, s)
		case s.GetPatientLabel() == raw.Patient && (s.GetSeriesCount() != 0 || s.GetInstanceCount() != 0 || s.GetSizeBytes() != 0 || !s.GetCountsWithheld()):
			t.Errorf("%s: a masked key's study archived as received holds counts or lacks the flag: %v", name, s)
		case s.GetPatientLabel() == clean.Patient && (s.GetSeriesCount() != plain.GetSeriesCount() || s.GetInstanceCount() != plain.GetInstanceCount() ||
			s.GetCountsWithheld() || s.GetInstanceCount() == 0):
			t.Errorf("%s: a masked key's de-identified study is %v, a plain reader's %v", name, s, plain)
		}
		if plain.GetCountsWithheld() || plain.GetInstanceCount() == 0 {
			t.Errorf("%s: a plain reader's study is %v", name, plain)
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
	db := openSQLite(t, tenantSQLiteFile(t, f.data, "lab1"))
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
