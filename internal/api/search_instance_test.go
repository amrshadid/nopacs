// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/search"
)

// instanceLevel is the level of a search of instances.
const instanceLevel = v1.SearchLevel_SEARCH_LEVEL_INSTANCE

// searchInstances walks a search of instances as c by pages of size, with a
// count and a facet, and returns the SOP Instance UIDs found, sorted, the
// rows, and the first page's count and facet.
func searchInstances(t *testing.T, c clients, q, facet string, size int32) ([]string, []*v1.SearchInstance, *v1.SearchResponse) {
	t.Helper()
	var uids []string
	var rows []*v1.SearchInstance
	var first *v1.SearchResponse
	for token := ""; ; {
		r := mustCall[*v1.SearchResponse](t, "Search instances", call(c.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: instanceLevel,
			Query: q, Count: true, Facet: facet, PageSize: size, PageToken: token}))
		if first == nil {
			first = r
		}
		for _, i := range r.GetInstances() {
			uids = append(uids, i.GetSopInstanceUid())
			rows = append(rows, i)
		}
		if token = r.GetNextPageToken(); token == "" {
			break
		}
	}
	slices.Sort(uids)
	return uids, rows, first
}

// modalitiesOf returns the modalities of series, each once.
func modalitiesOf(series []*v1.Series) map[string]bool {
	out := map[string]bool{}
	for _, s := range series {
		out[s.GetModality()] = true
	}
	return out
}

// facetCounts returns a search's facet as value to count, and their sum.
func facetCounts(r *v1.SearchResponse) (map[string]int64, int64) {
	out := map[string]int64{}
	var sum int64
	for _, f := range r.GetFacet() {
		out[f.GetValue()] += f.GetCount()
		sum += f.GetCount()
	}
	return out, sum
}

// TestSearchInstances guards a search of instances on the API: walked by
// pages of one row it answers each instance the archive holds once, the
// same SOP Instance UIDs a QIDO-RS search of instances answers (PS3.18
// 10.6.1), with a count and a facet of the SOP Class UID that agree with
// QIDO-RS's own values, and each row names its series, study and patient
// as the catalog does; "has" reaches instances up from series, studies
// and patients and series down from instances, each answering what the
// instances' own rows say; an order by Instance Number walks every row
// once; and a facet of a field of no instance is refused.
func TestSearchInstances(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	reader := d.f.as(d.f.lab1Reader)
	web := serveWeb(t, d.f.env)
	qido := results(t, web.get(t, http.MethodGet, webPath("instances?limit=1000"), d.f.lab1Reader))
	var want []string
	classes := map[string]int64{}
	for _, r := range qido {
		want = append(want, value(r, "00080018"))
		classes[value(r, "00080016")]++
	}
	slices.Sort(want)
	var held int64
	for _, s := range d.seriesList {
		held += s.GetInstanceCount()
	}
	if len(want) == 0 || int64(len(want)) != held {
		t.Fatalf("QIDO-RS answers %d instances, the catalog holds %d", len(want), held)
	}

	got, rows, first := searchInstances(t, reader, "", "SOPClassUID", 1)
	if !slices.Equal(got, want) || first.GetTotalCount() != held || first.GetTotalIsLowerBound() {
		t.Errorf("a search of every instance answers %v counting %d, QIDO-RS %v", got, first.GetTotalCount(), want)
	}
	if facet, sum := facetCounts(first); !maps.Equal(facet, classes) || sum != held {
		t.Errorf("the facet of SOPClassUID is %v, QIDO-RS's values count %v", facet, classes)
	}
	bySeries := map[string]*v1.Series{}
	for _, s := range d.seriesList {
		bySeries[s.GetSeriesInstanceUid()] = s
	}
	ofSeries := map[string][]string{}
	for _, i := range rows {
		s := bySeries[i.GetSeriesInstanceUid()]
		if s == nil || i.GetSeriesId() != s.GetId() || i.GetStudyId() != s.GetStudyId() || i.GetPatientId() != s.GetPatientId() ||
			i.GetPatientLabel()+"/"+i.GetStudyLabel()+"/"+i.GetSeriesLabel() != seriesKey(s) || i.GetSopClassUid() == "" ||
			i.GetSizeBytes() <= 0 || i.GetArchiveTime() == nil {
			t.Errorf("the row of %s is %v; its series is %v", i.GetSopInstanceUid(), i, s)
		}
		ofSeries[i.GetSopClassUid()] = append(ofSeries[i.GetSopClassUid()], i.GetSeriesInstanceUid())
	}

	// Up: the series holding an instance of each class are those whose
	// instances' rows name it.
	for class, uids := range ofSeries {
		r := mustCall[*v1.SearchResponse](t, "Search series", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1",
			Query: `has instance (SOPClassUID == "` + class + `")`, PageSize: 100}))
		var found []string
		for _, s := range r.GetSeries() {
			found = append(found, s.GetSeriesInstanceUid())
		}
		slices.Sort(found)
		w := slices.Compact(slices.Sorted(slices.Values(uids)))
		if !slices.Equal(found, w) {
			t.Errorf("the series with an instance of %s are %v, want %v", class, found, w)
		}
		pr := mustCall[*v1.SearchResponse](t, "Search patients", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1",
			Level: v1.SearchLevel_SEARCH_LEVEL_PATIENT, Query: `has instance (SOPClassUID == "` + class + `")`, PageSize: 100}))
		labels := map[string]bool{}
		for _, u := range w {
			labels[strings.Split(seriesKey(bySeries[u]), "/")[0]] = true
		}
		if got := keys(pr.GetPatients(), patientKey); !slices.Equal(got, slices.Sorted(maps.Keys(labels))) {
			t.Errorf("the patients with an instance of %s are %v, want %v", class, got, slices.Sorted(maps.Keys(labels)))
		}
	}
	// Down: the instances of the series of each modality.
	for m := range modalitiesOf(d.seriesList) {
		var wantOf []string
		for _, i := range rows {
			if bySeries[i.GetSeriesInstanceUid()].GetModality() == m {
				wantOf = append(wantOf, i.GetSopInstanceUid())
			}
		}
		slices.Sort(wantOf)
		if got, _, _ := searchInstances(t, reader, `has series (Modality == "`+m+`")`, "", 100); !slices.Equal(got, wantOf) {
			t.Errorf("the instances of the %s series are %v, want %v", m, got, wantOf)
		}
	}

	// An order by Instance Number, an absent number last, walks every row once.
	var walked []string
	last, absent := int64(-1<<62), false
	for token := ""; ; {
		r := mustCall[*v1.SearchResponse](t, "Search ordered", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: instanceLevel,
			Order: []*v1.SearchOrder{{Field: "InstanceNumber"}}, PageSize: 1, PageToken: token}))
		for _, i := range r.GetInstances() {
			walked = append(walked, i.GetSopInstanceUid())
			switch {
			case i.InstanceNumber == nil:
				absent = true
			case absent || i.GetInstanceNumber() < last:
				t.Errorf("the walk by InstanceNumber answers %d after %d (an absent number seen: %v)", i.GetInstanceNumber(), last, absent)
			default:
				last = i.GetInstanceNumber()
			}
		}
		if token = r.GetNextPageToken(); token == "" {
			break
		}
	}
	if slices.Sort(walked); !slices.Equal(walked, want) {
		t.Errorf("the walk by InstanceNumber answers %v, want every instance once", walked)
	}
	o := call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: instanceLevel, Facet: "Modality"})
	if o.code() != connect.CodeInvalidArgument {
		t.Errorf("a facet of a series' field in a search of instances: %v, want invalid", o.err)
	}
}

// TestSearchInstancesWhileTheirRowsAreBuilt guards the instance rows'
// readiness: ListSearchAttributes lists the attributes of an instance,
// ready, and, while the rows are being built for instances archived before
// they were kept, not ready; a search of instances, or one whose "has"
// reaches them, is then refused as a precondition failure that says so,
// while a search of series that does not reach them is answered.
func TestSearchInstancesWhileTheirRowsAreBuilt(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	reader := d.f.as(d.f.lab1Reader)
	listed := func() map[string]bool {
		r := mustCall[*v1.ListSearchAttributesResponse](t, "ListSearchAttributes", call(reader.search.ListSearchAttributes,
			&v1.ListSearchAttributesRequest{Tenant: "lab1"}))
		out := map[string]bool{}
		for _, a := range r.GetInstanceAttributes() {
			if a.GetDescription() == "" || a.GetKind() == "" || a.GetExample() == "" {
				t.Errorf("the instance attribute %s is listed incompletely: %v", a.GetField(), a)
			}
			out[a.GetField()] = a.GetReady()
		}
		var sop bool
		for _, f := range r.GetCatalogFields() {
			sop = sop || (f.GetField() == "instance.sop_uid" && f.GetLevel() == "instance")
		}
		if !sop {
			t.Error("the catalog fields do not list the SOP Instance UID of an instance")
		}
		return out
	}
	ready := listed()
	for _, a := range search.InstanceAttributes() {
		if r, ok := ready[a.Keyword]; !ok || !r {
			t.Errorf("the instance attribute %s is listed %v ready %v, want listed and ready", a.Keyword, ok, r)
		}
	}

	db, err := sql.Open("sqlite", filepath.Join(d.f.data, "tenants", "lab1.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, `UPDATE search_attributes SET state = 'building' WHERE field = ?`, search.InstanceRows); err != nil {
		t.Fatal(err)
	}
	for k, r := range listed() {
		if r {
			t.Errorf("the instance attribute %s is listed ready while the rows are being built", k)
		}
	}
	for _, c := range []struct {
		level v1.SearchLevel
		q     string
	}{
		{instanceLevel, ""},
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, `has instance (InstanceNumber == 1)`},
		{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `has study (has instance (ImageType == "ORIGINAL"))`},
	} {
		o := call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1", Level: c.level, Query: c.q})
		if o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.err.Error(), "instance rows are still being built") {
			t.Errorf("a search %q at %s while the rows are built: %v, want a precondition failure naming them", c.q, c.level, o.err)
		}
	}
	if r := mustCall[*v1.SearchResponse](t, "Search series", call(reader.search.Search, &v1.SearchRequest{Tenant: "lab1",
		Query: `Modality present`, PageSize: 100})); len(r.GetSeries()) != len(d.seriesList) {
		t.Errorf("a search of series that reaches no instance answers %d series, want %d", len(r.GetSeries()), len(d.seriesList))
	}
}

// TestSearchInstancesMasked guards a masked key's search of instances over
// a series holding one instance archived de-identified and one archived
// as received: it answers none of that series' instances, counting 0 with
// an empty facet, whichever way it asks (the series named, a value of its
// instances, "has instance" from its series, study or patient), the same as
// its QIDO-RS search of instances, which a plain reader's answers hold.
func TestSearchInstancesMasked(t *testing.T) {
	t.Parallel()
	f, _, path, clean := mixedSeries(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	web := serveWeb(t, f.env)
	uids := func(c caller) []string {
		var out []string
		for _, r := range results(t, web.get(t, http.MethodGet, webPath("instances?limit=1000"), c)) {
			out = append(out, value(r, "00080018"))
		}
		slices.Sort(out)
		return out
	}
	all, rows, _ := searchInstances(t, f.as(f.lab1Reader), "", "", 100)
	if len(all) != 3 || !slices.Equal(all, uids(f.lab1Reader)) {
		t.Fatalf("a plain reader's search answers %v, QIDO-RS %v, want the 3 instances", all, uids(f.lab1Reader))
	}
	var mixedUID, cleanUID string
	var cleanSOP []string
	for _, i := range rows {
		switch i.GetPatientLabel() + "/" + i.GetStudyLabel() + "/" + i.GetSeriesLabel() {
		case path.Patient + "/" + path.Study + "/" + path.Series:
			mixedUID = i.GetSeriesInstanceUid()
		case clean.Patient + "/" + clean.Study + "/" + clean.Series:
			cleanUID = i.GetSeriesInstanceUid()
			cleanSOP = append(cleanSOP, i.GetSopInstanceUid())
		}
	}
	if mixedUID == "" || cleanUID == "" {
		t.Fatalf("the rows name no instance of the series %v or %v", path, clean)
	}
	got, _, first := searchInstances(t, f.as(masked), "", "SOPClassUID", 1)
	if !slices.Equal(got, cleanSOP) || !slices.Equal(got, uids(masked)) || first.GetTotalCount() != int64(len(cleanSOP)) {
		t.Errorf("a masked key's search of instances answers %v counting %d, QIDO-RS %v; want %v", got, first.GetTotalCount(), uids(masked), cleanSOP)
	}
	for _, q := range []string{
		`has series (series.series_uid == "` + mixedUID + `")`,
		`has series (series.series_uid == "` + mixedUID + `") and SOPClassUID present`,
		`has patient (patient.label == "` + path.Patient + `") and not has series (series.series_uid == "` + cleanUID + `")`,
	} {
		got, _, r := searchInstances(t, f.as(masked), q, "SOPClassUID", 10)
		if _, sum := facetCounts(r); len(got) != 0 || r.TotalCount == nil || r.GetTotalCount() != 0 || sum != 0 || len(r.GetFacet()) != 0 {
			t.Errorf("a masked key's %q answers %v counting %v with the facet %v, want none, 0 and empty", q, got, r.TotalCount, r.GetFacet())
		}
		if plain, _, _ := searchInstances(t, f.as(f.lab1Reader), q, "", 10); len(plain) == 0 && !strings.Contains(q, "not has") {
			t.Errorf("a plain reader's %q answers nothing; the masked case proves nothing", q)
		}
	}
	// From above: no series, study or patient is found by the hidden
	// instance alone, and "every instance" never holds by its absence.
	for _, c := range []struct {
		level v1.SearchLevel
		q     string
	}{
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, `series.series_uid == "` + mixedUID + `" and has instance (SOPClassUID present)`},
		{v1.SearchLevel_SEARCH_LEVEL_SERIES, `series.series_uid == "` + mixedUID + `" and every instance (SOPClassUID present)`},
		{v1.SearchLevel_SEARCH_LEVEL_PATIENT, `patient.label == "` + path.Patient + `" and every instance (SOPClassUID present)`},
	} {
		r := mustCall[*v1.SearchResponse](t, "Search masked", call(f.as(masked).search.Search, &v1.SearchRequest{Tenant: "lab1", Level: c.level, Query: c.q, Count: true}))
		if n := len(r.GetSeries()) + len(r.GetPatients()); n != 0 || r.GetTotalCount() != 0 {
			t.Errorf("a masked key's %q at %s answers %d rows counting %d, want none", c.q, c.level, n, r.GetTotalCount())
		}
	}
}

// TestExportInstances guards an export of instances: in CSV and in JSON
// Lines it holds the rows a search of instances finds for the same
// condition, each with the level's columns (its labels, ids, UIDs, number,
// size and archive time) equal to the search's row.
func TestExportInstances(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	s := serveExport(t, d.f.env)
	reader := d.f.lab1Reader
	for _, cond := range []string{"", `InstanceNumber present`} {
		want, rows, _ := searchInstances(t, d.f.as(reader), cond, "", 100)
		byUID := map[string]*v1.SearchInstance{}
		for _, i := range rows {
			byUID[i.GetSopInstanceUid()] = i
		}
		q := "level=instance&q=" + urlQuery(cond)
		header, recs := csvRows(t, s.export(t, reader, q))
		fixed := []string{"patient", "study", "series", "patient_id", "study_id", "series_id", "series_uid", "sop_instance_uid", "sop_class_uid", "instance_number", "bytes", "archived"}
		if len(header) < len(fixed) || !slices.Equal(header[:len(fixed)], fixed) || !slices.Contains(header, "ContentDate") {
			t.Fatalf("the instance export's header is %v, want %v then the attributes", header, fixed)
		}
		var got []string
		for _, r := range recs {
			i := byUID[r[7]]
			if i == nil || r[0]+"/"+r[1]+"/"+r[2] != i.GetPatientLabel()+"/"+i.GetStudyLabel()+"/"+i.GetSeriesLabel() ||
				r[5] != i.GetSeriesId() || r[6] != i.GetSeriesInstanceUid() || r[8] != i.GetSopClassUid() || r[11] == "" {
				t.Errorf("the export's row %v; the search's %v", r, i)
			}
			got = append(got, r[7])
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%q: the CSV holds %v, the search %v", cond, got, want)
		}
		a := s.export(t, reader, q+"&format=jsonl")
		lines := strings.Split(strings.TrimSuffix(string(a.body), "\n"), "\n")
		got = got[:0]
		for _, l := range lines[:len(lines)-1] {
			var row map[string]any
			if err := json.Unmarshal([]byte(l), &row); err != nil {
				t.Fatalf("a line is not JSON: %v: %s", err, l)
			}
			uid, _ := row["sop_instance_uid"].(string)
			got = append(got, uid)
		}
		slices.Sort(got)
		if a.status != http.StatusOK || !slices.Equal(got, want) {
			t.Errorf("%q: JSON Lines answered %d holding %v, the search %v", cond, a.status, got, want)
		}
	}
	// The spreadsheet guard reads the same rows.
	a := s.export(t, reader, "level=instance&spreadsheet_safe=true")
	if recs, err := csv.NewReader(bytes.NewReader(a.body)).ReadAll(); err != nil || a.status != http.StatusOK || len(recs) < 2 {
		t.Errorf("a guarded instance export answered %d with %d records: %v", a.status, len(recs), err)
	}
}
