// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// kind is what a list test knows of one kind of row: how to name it, how
// its order compares two rows, and every row of the catalog, to hold each
// row a list answers equal to the same row read another way.
type kind[T proto.Message] struct {
	key  func(T) string
	cmp  func(a, b T) int
	full []T
}

// check fails unless a list that was read to its end by pages of one row
// (paged) and by one page (whole) answered exactly the rows want names, in
// the order cmp gives, each equal to the catalog's row of that key.
func (k kind[T]) check(t *testing.T, name string, paged, whole, want []T) {
	t.Helper()
	if got, w := keys(paged, k.key), keys(want, k.key); !slices.Equal(got, w) {
		t.Errorf("%s: answered %v, want %v", name, got, w)
	}
	order := func(rows []T) []string {
		var out []string
		for _, r := range rows {
			out = append(out, k.key(r))
		}
		return out
	}
	if !slices.Equal(order(paged), order(whole)) {
		t.Errorf("%s: pages of one row answer %v, one page answers %v", name, order(paged), order(whole))
	}
	if !slices.IsSortedFunc(paged, k.cmp) {
		t.Errorf("%s: %v is not in the order asked for", name, order(paged))
	}
	byKey := map[string]T{}
	for _, r := range k.full {
		byKey[k.key(r)] = r
	}
	for _, r := range paged {
		if full, ok := byKey[k.key(r)]; !ok || !proto.Equal(full, r) {
			t.Errorf("%s: %s differs from the row of the whole catalog", name, k.key(r))
		}
	}
}

// at returns a time as a request's timestamp.
func at(ts *timestamppb.Timestamp) *timestamppb.Timestamp { return timestamppb.New(ts.AsTime()) }

// latest returns the latest of times.
func latest(times ...*timestamppb.Timestamp) *timestamppb.Timestamp {
	out := times[0]
	for _, t := range times {
		if t.AsTime().After(out.AsTime()) {
			out = t
		}
	}
	return out
}

// TestCatalogListsPatients guards every list of patients the contract
// serves, in each order with each filter: read by pages of one row to the
// end it answers exactly the rows the filter keeps, in the order asked for,
// with the total only where a running total gives it.
func TestCatalogListsPatients(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	k := kind[*v1.Patient]{key: patientKey, full: d.patients, cmp: func(a, b *v1.Patient) int { return 0 }}
	newest := func(a, b *v1.Patient) int { return b.GetArchiveTime().AsTime().Compare(a.GetArchiveTime().AsTime()) }
	byLabel := func(a, b *v1.Patient) int {
		return strings.Compare(strings.ToLower(a.GetLabel()), strings.ToLower(b.GetLabel()))
	}
	created := func(s *v1.Patient) *timestamppb.Timestamp { return s.GetArchiveTime() }
	last := latest(created(d.patients[0]), created(d.patients[1]), created(d.patients[2]))
	first := d.patients[0].GetLabel()
	for _, c := range []struct {
		name  string
		mod   func(*v1.ListPatientsRequest)
		cmp   func(a, b *v1.Patient) int
		want  []*v1.Patient
		total int64
	}{
		{"unspecified order is newest", func(*v1.ListPatientsRequest) {}, newest, d.patients, 3},
		{"newest", func(r *v1.ListPatientsRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_NEWEST }, newest, d.patients, 3},
		{"label", func(r *v1.ListPatientsRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_LABEL }, byLabel, d.patients, 3},
		{"newest from the latest time", func(r *v1.ListPatientsRequest) { r.StartTime = at(last) }, newest,
			filtered(d.patients, func(s *v1.Patient) bool { return !created(s).AsTime().Before(last.AsTime()) }), -1},
		{"newest before the latest time", func(r *v1.ListPatientsRequest) { r.EndTime = at(last) }, newest,
			filtered(d.patients, func(s *v1.Patient) bool { return created(s).AsTime().Before(last.AsTime()) }), -1},
		{"newest in a range", func(r *v1.ListPatientsRequest) {
			r.StartTime = timestamppb.New(slices.MinFunc(d.patients, func(a, b *v1.Patient) int { return created(a).AsTime().Compare(created(b).AsTime()) }).GetArchiveTime().AsTime())
			r.EndTime = timestamppb.New(last.AsTime().Add(time.Millisecond))
		}, newest, d.patients, -1},
		{"label prefix", func(r *v1.ListPatientsRequest) {
			r.Order = v1.CatalogOrder_CATALOG_ORDER_LABEL
			r.LabelPrefix = "pat-6"
		}, byLabel,
			filtered(d.patients, func(s *v1.Patient) bool { return lowerPrefix(s.GetLabel(), "pat-6") }), -1},
		{"label prefix in capitals", func(r *v1.ListPatientsRequest) {
			r.Order = v1.CatalogOrder_CATALOG_ORDER_LABEL
			r.LabelPrefix = "PAT-6X"
		}, byLabel,
			filtered(d.patients, func(s *v1.Patient) bool { return lowerPrefix(s.GetLabel(), "pat-6x") }), -1},
		{"label prefix of a whole label", func(r *v1.ListPatientsRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_LABEL; r.LabelPrefix = first }, byLabel,
			filtered(d.patients, func(s *v1.Patient) bool { return s.GetLabel() == first }), -1},
		{"label prefix nobody has", func(r *v1.ListPatientsRequest) { r.Order = v1.CatalogOrder_CATALOG_ORDER_LABEL; r.LabelPrefix = "zzz" }, byLabel, nil, -1},
	} {
		base := &v1.ListPatientsRequest{Tenant: "lab1"}
		c.mod(base)
		rpc, set := d.cat.ListPatients, func(r *v1.ListPatientsRequest, n int32, tok string) { r.PageSize, r.PageToken = n, tok }
		read := func(s *v1.ListPatientsResponse) ([]*v1.Patient, string, *int64) {
			return s.GetPatients(), s.GetNextPageToken(), s.TotalCount
		}
		paged, total := pageAll(t, c.name, base, rpc, set, read)
		wholeReq := proto.Clone(base).(*v1.ListPatientsRequest)
		wholeReq.PageSize = 1000
		whole := mustCall[*v1.ListPatientsResponse](t, c.name, call(rpc, wholeReq))
		if whole.GetNextPageToken() != "" {
			t.Errorf("%s: a page of 1000 has a next page", c.name)
		}
		kk := k
		kk.cmp = c.cmp
		kk.check(t, c.name, paged, whole.GetPatients(), c.want)
		checkTotal(t, c.name+" paged", total, c.total)
		checkTotal(t, c.name+" whole", whole.TotalCount, c.total)
	}
	// The counts of a patient equal those of what it holds.
	for _, s := range d.patients {
		var studies, instances, size int64
		for _, se := range d.studies {
			if se.GetPatientLabel() == s.GetLabel() {
				studies++
				instances += se.GetInstanceCount()
				size += se.GetSizeBytes()
			}
		}
		if s.GetStudyCount() != studies || s.GetInstanceCount() != instances || s.GetSizeBytes() != size {
			t.Errorf("%s: counts %d, %d, %d; its studies hold %d, %d, %d", s.GetLabel(), s.GetStudyCount(), s.GetInstanceCount(), s.GetSizeBytes(), studies, instances, size)
		}
	}
}

// TestCatalogListsStudies guards every list of studies the contract
// serves: newest first with a patient, a modality, a receiver or a time
// range; by label with a patient and a prefix; by study date with a patient
// and a range of dates (both bounds inclusive).
func TestCatalogListsStudies(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	k := kind[*v1.Study]{key: studyKey, full: d.studies}
	newest := func(a, b *v1.Study) int { return b.GetArchiveTime().AsTime().Compare(a.GetArchiveTime().AsTime()) }
	byLabel := func(a, b *v1.Study) int {
		return strings.Compare(strings.ToLower(studyKey(a)), strings.ToLower(studyKey(b)))
	}
	byDate := func(a, b *v1.Study) int { return strings.Compare(b.GetStudyDate(), a.GetStudyDate()) }
	byChange := func(a, b *v1.Study) int { return b.GetUpdateTime().AsTime().Compare(a.GetUpdateTime().AsTime()) }
	lastChange := latest(d.studies[0].GetUpdateTime(), d.studies[1].GetUpdateTime(), d.studies[2].GetUpdateTime())
	mr, ct, seg := d.studyWith(t, "MR"), d.studyWith(t, "CT"), d.studyWith(t, "SEG")
	last := latest(mr.GetArchiveTime(), ct.GetArchiveTime(), seg.GetArchiveTime())
	order := func(o v1.CatalogOrder, mod func(*v1.ListStudiesRequest)) func(*v1.ListStudiesRequest) {
		return func(r *v1.ListStudiesRequest) { r.Order = o; mod(r) }
	}
	const label, date = v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_STUDY_DATE
	is := func(rows ...*v1.Study) []*v1.Study { return rows }
	for _, c := range []struct {
		name  string
		mod   func(*v1.ListStudiesRequest)
		cmp   func(a, b *v1.Study) int
		want  []*v1.Study
		total int64
	}{
		{"newest", func(*v1.ListStudiesRequest) {}, newest, d.studies, 3},
		{"newest of a patient", func(r *v1.ListStudiesRequest) { r.PatientLabel = ct.GetPatientLabel() }, newest, is(ct), 1},
		{"newest with a modality", func(r *v1.ListStudiesRequest) { r.Modality = "MR" }, newest, is(mr), -1},
		{"newest with another modality", func(r *v1.ListStudiesRequest) { r.Modality = "SEG" }, newest, is(seg), -1},
		{"newest with a modality none has", func(r *v1.ListStudiesRequest) { r.Modality = "XA" }, newest, nil, -1},
		{"newest with a receiver", func(r *v1.ListStudiesRequest) { r.Receiver = "scanner1" }, newest, d.studies, -1},
		{"newest with a receiver that holds none", func(r *v1.ListStudiesRequest) { r.Receiver = "removed-one" }, newest, nil, -1},
		{"newest from the latest time", func(r *v1.ListStudiesRequest) { r.StartTime = at(last) }, newest,
			filtered(d.studies, func(s *v1.Study) bool { return !s.GetArchiveTime().AsTime().Before(last.AsTime()) }), -1},
		{"newest before the latest time", func(r *v1.ListStudiesRequest) { r.EndTime = at(last) }, newest,
			filtered(d.studies, func(s *v1.Study) bool { return s.GetArchiveTime().AsTime().Before(last.AsTime()) }), -1},
		{"newest of a modality in a range", func(r *v1.ListStudiesRequest) { r.Modality = "CT"; r.StartTime = at(ct.GetArchiveTime()) }, newest, is(ct), -1},
		{"changed since the latest update", func(r *v1.ListStudiesRequest) { r.ChangedSince = at(lastChange) }, byChange,
			filtered(d.studies, func(s *v1.Study) bool { return !s.GetUpdateTime().AsTime().Before(lastChange.AsTime()) }), -1},
		{"changed since before every update", func(r *v1.ListStudiesRequest) { r.ChangedSince = timestamppb.New(time.Unix(1, 0)) }, byChange,
			slices.SortedStableFunc(slices.Values(d.studies), byChange), -1},
		{"label", order(label, func(*v1.ListStudiesRequest) {}), byLabel, d.studies, 3},
		{"label of a patient", order(label, func(r *v1.ListStudiesRequest) { r.PatientLabel = mr.GetPatientLabel() }), byLabel, is(mr), 1},
		{"label of a patient with a prefix", order(label, func(r *v1.ListStudiesRequest) {
			r.PatientLabel = mr.GetPatientLabel()
			r.LabelPrefix = strings.ToUpper(mr.GetLabel()[:5])
		}), byLabel, is(mr), -1},
		{"label of a patient with a prefix none has", order(label, func(r *v1.ListStudiesRequest) { r.PatientLabel = mr.GetPatientLabel(); r.LabelPrefix = "zz" }), byLabel, nil, -1},
		{"study date", order(date, func(*v1.ListStudiesRequest) {}), byDate, d.studies, -1},
		{"study date of a patient", order(date, func(r *v1.ListStudiesRequest) { r.PatientLabel = seg.GetPatientLabel() }), byDate, is(seg), -1},
		{"study date from a date", order(date, func(r *v1.ListStudiesRequest) { r.StudyDateStart = "20030417" }), byDate,
			filtered(d.studies, func(s *v1.Study) bool { return s.GetStudyDate() >= "20030417" }), -1},
		{"study date up to a date, inclusive", order(date, func(r *v1.ListStudiesRequest) { r.StudyDateEnd = "20030417" }), byDate,
			filtered(d.studies, func(s *v1.Study) bool { return s.GetStudyDate() <= "20030417" }), -1},
		{"study date on one day", order(date, func(r *v1.ListStudiesRequest) { r.StudyDateStart, r.StudyDateEnd = "20030417", "20030417" }), byDate, is(seg), -1},
		{"study date in a range of a patient", order(date, func(r *v1.ListStudiesRequest) {
			r.PatientLabel = mr.GetPatientLabel()
			r.StudyDateStart, r.StudyDateEnd = "20040101", "20041231"
		}), byDate, is(mr), -1},
		{"study date in a range nobody has", order(date, func(r *v1.ListStudiesRequest) { r.StudyDateStart, r.StudyDateEnd = "19000101", "19001231" }), byDate, nil, -1},
	} {
		base := &v1.ListStudiesRequest{Tenant: "lab1"}
		c.mod(base)
		rpc, set := d.cat.ListStudies, func(r *v1.ListStudiesRequest, n int32, tok string) { r.PageSize, r.PageToken = n, tok }
		read := func(s *v1.ListStudiesResponse) ([]*v1.Study, string, *int64) {
			return s.GetStudies(), s.GetNextPageToken(), s.TotalCount
		}
		paged, total := pageAll(t, c.name, base, rpc, set, read)
		wholeReq := proto.Clone(base).(*v1.ListStudiesRequest)
		wholeReq.PageSize = 1000
		whole := mustCall[*v1.ListStudiesResponse](t, c.name, call(rpc, wholeReq))
		kk := k
		kk.cmp = c.cmp
		kk.check(t, c.name, paged, whole.GetStudies(), c.want)
		checkTotal(t, c.name+" paged", total, c.total)
		checkTotal(t, c.name+" whole", whole.TotalCount, c.total)
	}
	// The counts of a study equal those of its series.
	for _, s := range d.studies {
		var seriesList, instances, size int64
		for _, sc := range d.seriesList {
			if sc.GetPatientLabel() == s.GetPatientLabel() && sc.GetStudyLabel() == s.GetLabel() {
				seriesList++
				instances += sc.GetInstanceCount()
				size += sc.GetSizeBytes()
			}
		}
		if s.GetSeriesCount() != seriesList || s.GetInstanceCount() != instances || s.GetSizeBytes() != size {
			t.Errorf("%s: counts %d, %d, %d; its series hold %d, %d, %d", studyKey(s), s.GetSeriesCount(), s.GetInstanceCount(), s.GetSizeBytes(), seriesList, instances, size)
		}
	}
}

// TestCatalogListsSeries guards every list of series the contract serves:
// newest first with a study, a modality, a receiver or a time range; by
// label with a patient, a study and a prefix; by series description with
// a prefix, series with no description left out.
func TestCatalogListsSeries(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	k := kind[*v1.Series]{key: seriesKey, full: d.seriesList}
	newest := func(a, b *v1.Series) int { return b.GetArchiveTime().AsTime().Compare(a.GetArchiveTime().AsTime()) }
	byLabel := func(a, b *v1.Series) int {
		return strings.Compare(strings.ToLower(seriesKey(a)), strings.ToLower(seriesKey(b)))
	}
	byDescription := func(a, b *v1.Series) int {
		return strings.Compare(strings.ToLower(a.GetSeriesDescription()), strings.ToLower(b.GetSeriesDescription()))
	}
	ct := d.studyWith(t, "CT")
	inCT := func(s *v1.Series) bool {
		return s.GetPatientLabel() == ct.GetPatientLabel() && s.GetStudyLabel() == ct.GetLabel()
	}
	ctSeries := filtered(d.seriesList, inCT)
	if len(ctSeries) != 2 {
		t.Fatalf("the CT study has %d series, want 2", len(ctSeries))
	}
	last := d.seriesList[0].GetArchiveTime()
	for _, s := range d.seriesList {
		last = latest(last, s.GetArchiveTime())
	}
	described := filtered(d.seriesList, func(s *v1.Series) bool { return s.GetSeriesDescription() != "" })
	if len(described) != 3 {
		t.Fatalf("%d series have a series description, want 3", len(described))
	}
	byModality := func(m string) []*v1.Series {
		return filtered(d.seriesList, func(s *v1.Series) bool { return s.GetModality() == m })
	}
	described2 := func(p string) []*v1.Series {
		return filtered(described, func(s *v1.Series) bool { return lowerPrefix(s.GetSeriesDescription(), p) })
	}
	const label, seriesUID = v1.CatalogOrder_CATALOG_ORDER_LABEL, v1.CatalogOrder_CATALOG_ORDER_SERIES_DESCRIPTION
	order := func(o v1.CatalogOrder, mod func(*v1.ListSeriesRequest)) func(*v1.ListSeriesRequest) {
		return func(r *v1.ListSeriesRequest) { r.Order = o; mod(r) }
	}
	study := func(r *v1.ListSeriesRequest) { r.PatientLabel, r.StudyLabel = ct.GetPatientLabel(), ct.GetLabel() }
	for _, c := range []struct {
		name  string
		mod   func(*v1.ListSeriesRequest)
		cmp   func(a, b *v1.Series) int
		want  []*v1.Series
		total int64
	}{
		{"newest", func(*v1.ListSeriesRequest) {}, newest, d.seriesList, 4},
		{"newest of a study", study, newest, ctSeries, 2},
		{"newest with a modality", func(r *v1.ListSeriesRequest) { r.Modality = "CT" }, newest, byModality("CT"), -1},
		{"newest with another modality", func(r *v1.ListSeriesRequest) { r.Modality = "MR" }, newest, byModality("MR"), -1},
		{"newest with a modality none has", func(r *v1.ListSeriesRequest) { r.Modality = "XA" }, newest, nil, -1},
		{"newest with a receiver", func(r *v1.ListSeriesRequest) { r.Receiver = "scanner1" }, newest, d.seriesList, -1},
		{"newest with a receiver that holds none", func(r *v1.ListSeriesRequest) { r.Receiver = "removed-one" }, newest, nil, -1},
		{"newest from the latest time", func(r *v1.ListSeriesRequest) { r.StartTime = at(last) }, newest,
			filtered(d.seriesList, func(s *v1.Series) bool { return !s.GetArchiveTime().AsTime().Before(last.AsTime()) }), -1},
		{"newest before the latest time", func(r *v1.ListSeriesRequest) { r.EndTime = at(last) }, newest,
			filtered(d.seriesList, func(s *v1.Series) bool { return s.GetArchiveTime().AsTime().Before(last.AsTime()) }), -1},
		{"newest of a study in a range", func(r *v1.ListSeriesRequest) { study(r); r.StartTime = at(last) }, newest,
			filtered(ctSeries, func(s *v1.Series) bool { return !s.GetArchiveTime().AsTime().Before(last.AsTime()) }), -1},
		{"label", order(label, func(*v1.ListSeriesRequest) {}), byLabel, d.seriesList, 4},
		{"label of a study", order(label, study), byLabel, ctSeries, 2},
		{"label of a patient", order(label, func(r *v1.ListSeriesRequest) { r.PatientLabel = ct.GetPatientLabel() }), byLabel, ctSeries, -1},
		{"label of a study with a prefix", order(label, func(r *v1.ListSeriesRequest) {
			study(r)
			r.LabelPrefix = "SER-" + strings.ToUpper(ctSeries[0].GetLabel()[4:5])
		}), byLabel,
			filtered(ctSeries, func(s *v1.Series) bool { return lowerPrefix(s.GetLabel(), "ser-"+ctSeries[0].GetLabel()[4:5]) }), -1},
		{"label of a study with a prefix none has", order(label, func(r *v1.ListSeriesRequest) { study(r); r.LabelPrefix = "zz" }), byLabel, nil, -1},
		{"series description", order(seriesUID, func(*v1.ListSeriesRequest) {}), byDescription, described, -1},
		{"series description prefix", order(seriesUID, func(r *v1.ListSeriesRequest) { r.SeriesDescriptionPrefix = "S" }), byDescription, described2("s"), -1},
		{"series description prefix with a space", order(seriesUID, func(r *v1.ListSeriesRequest) { r.SeriesDescriptionPrefix = "SmartScore - G" }), byDescription, described2("smartscore - g"), -1},
		{"series description prefix of one", order(seriesUID, func(r *v1.ListSeriesRequest) { r.SeriesDescriptionPrefix = "liver" }), byDescription, described2("liver"), -1},
		{"series description prefix nobody has", order(seriesUID, func(r *v1.ListSeriesRequest) { r.SeriesDescriptionPrefix = "zzz" }), byDescription, nil, -1},
	} {
		base := &v1.ListSeriesRequest{Tenant: "lab1"}
		c.mod(base)
		rpc, set := d.cat.ListSeries, func(r *v1.ListSeriesRequest, n int32, tok string) { r.PageSize, r.PageToken = n, tok }
		read := func(s *v1.ListSeriesResponse) ([]*v1.Series, string, *int64) {
			return s.GetSeries(), s.GetNextPageToken(), s.TotalCount
		}
		paged, total := pageAll(t, c.name, base, rpc, set, read)
		wholeReq := proto.Clone(base).(*v1.ListSeriesRequest)
		wholeReq.PageSize = 1000
		whole := mustCall[*v1.ListSeriesResponse](t, c.name, call(rpc, wholeReq))
		kk := k
		kk.cmp = c.cmp
		kk.check(t, c.name, paged, whole.GetSeries(), c.want)
		checkTotal(t, c.name+" paged", total, c.total)
		checkTotal(t, c.name+" whole", whole.TotalCount, c.total)
	}
}

// TestCatalogPagesOfTwo guards the cursor with a page size that leaves a
// short last page: two pages of two hold every series once, in label order,
// and the last carries no token.
func TestCatalogPagesOfTwo(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	first := mustCall[*v1.ListSeriesResponse](t, "first", call(d.cat.ListSeries,
		&v1.ListSeriesRequest{Tenant: "lab1", Order: v1.CatalogOrder_CATALOG_ORDER_LABEL, PageSize: 2}))
	if len(first.GetSeries()) != 2 || first.GetNextPageToken() == "" {
		t.Fatalf("the first page holds %d series and token %q", len(first.GetSeries()), first.GetNextPageToken())
	}
	rest := mustCall[*v1.ListSeriesResponse](t, "rest", call(d.cat.ListSeries,
		&v1.ListSeriesRequest{Tenant: "lab1", Order: v1.CatalogOrder_CATALOG_ORDER_LABEL, PageSize: 2, PageToken: first.GetNextPageToken()}))
	got := append(slices.Clone(first.GetSeries()), rest.GetSeries()...)
	if !slices.Equal(keys(got, seriesKey), keys(d.seriesList, seriesKey)) || rest.GetNextPageToken() != "" {
		t.Errorf("two pages of two answer %v and token %q, want every series once", keys(got, seriesKey), rest.GetNextPageToken())
	}
	for i := range got {
		if seriesKey(got[i]) != seriesKey(d.seriesList[i]) {
			t.Errorf("row %d is %s, the label order has %s", i, seriesKey(got[i]), seriesKey(d.seriesList[i]))
		}
	}
}
