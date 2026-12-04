// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"slices"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// orderTenant archives the two series the tests of values in their order
// read: pat-q/stu-q/s1 with values whose order carries meaning, a person's
// name with three component groups, an empty value between two operators'
// names and a study time with a fraction of a second; pat-q/stu-q/s2 with a
// name of only its ideographic group, a whole second and no Image Type,
// model name or operator.
func (e *penv) orderTenant() {
	e.createReceiver("recv-a", "store", 11112)
	s1 := search.Extract(dataSetOf(e, map[string]string{"Modality": "MR", "ImageType": `ORIGINAL\PRIMARY\M\ND`, "ScanningSequence": `SE\IR`,
		"OperatorsName": `Roe^Ann\\Doe^Jo`, "PatientName": "Yamada^Tarou=山田^太郎=やまだ^たろう", "StudyTime": "101500.250",
		"StationName": "MRC01", "ManufacturerModelName": "Prisma"}), instanceOf(1, 0, 0))
	s2 := search.Extract(dataSetOf(e, map[string]string{"Modality": "MR", "ScanningSequence": "GR", "PatientName": "=山田^花子",
		"StudyTime": "101500", "StationName": "MRC10"}), instanceOf(1, 1, 0))
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-q", study: "stu-q", studyUID: 1, at: 10, date: "20240115",
		seriesList: []seriesSpec{{label: "s1", instances: 1, row: s1}, {label: "s2", instances: 1, row: s2}}})
}

// testSearchValuesInOrder guards the values a search gives back beside its
// rows (the values an export writes): a multi-valued attribute's values in
// the order the file wrote them, not sorted, an empty value between two kept
// in its place, and a person's name whole, its component groups joined by
// "=" in their places, while a comparison still matches a name by each
// group, as routing does.
func testSearchValuesInOrder(e *penv) {
	e.orderTenant()
	r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Now: T0, Page: master.Page{Limit: 10},
		Fields: []string{"ImageType", "ScanningSequence", "OperatorsName", "PatientName", "StudyTime"}})
	e.ok("Search with fields", err)
	want := map[string]tenant.SearchValues{
		"s1": {"ImageType": {"ORIGINAL", "PRIMARY", "M", "ND"}, "ScanningSequence": {"SE", "IR"}, "OperatorsName": {"Roe^Ann", "", "Doe^Jo"},
			"PatientName": {"Yamada^Tarou=山田^太郎=やまだ^たろう"}, "StudyTime": {"101500.25"}},
		"s2": {"ScanningSequence": {"GR"}, "PatientName": {"=山田^花子"}, "StudyTime": {"101500"}},
	}
	if len(r.Series) != 2 || len(r.Values) != 2 {
		e.Fatalf("the search answers %d series with %d value sets, want 2", len(r.Series), len(r.Values))
	}
	for i, s := range r.Series {
		for field, w := range want[s.Label] {
			if got := r.Values[i][field]; !slices.Equal(got, w) {
				e.Errorf("%s of %s is %q, want %q, in the order the file wrote them", field, s.Label, got, w)
			}
		}
		if _, ok := r.Values[i]["ImageType"]; s.Label == "s2" && ok {
			e.Errorf("ImageType of s2 is %q, want none: its file holds none", r.Values[i]["ImageType"])
		}
	}
	for cond, w := range map[string][]string{
		`PatientName == "山田^太郎"`:                     {"pat-q/stu-q/s1"},
		`PatientName = "yamada^tarou"`:               {"pat-q/stu-q/s1"},
		`PatientName == "やまだ^たろう"`:                   {"pat-q/stu-q/s1"},
		`PatientName == "山田^花子"`:                     {"pat-q/stu-q/s2"},
		`ImageType == "M"`:                           {"pat-q/stu-q/s1"},
		`OperatorsName == "Doe^Jo"`:                  {"pat-q/stu-q/s1"},
		`ScanningSequence in ("IR", "GR")`:           {"pat-q/stu-q/s1", "pat-q/stu-q/s2"},
		`OperatorsName present and Modality == "MR"`: {"pat-q/stu-q/s1"},
	} {
		_, got := e.searchAll(tenant.SearchQuery{Level: query.LevelSeries, Condition: e.searchCondition(cond), Now: T0}, 10)
		if !slices.Equal(got, w) {
			e.Errorf("%s finds %v, want %v", cond, got, w)
		}
	}
}

// testSearchFractionsAndPatterns guards a time with a fraction of a second,
// matched as the time it is (10:15:00.25 is not 10:15:00, and a range holds
// it), a like that starts with a literal and holds a "?" served by the
// prefix of that literal, and the labels of every level compared exactly,
// folded, by a prefix and by a pattern, from their own level and through
// "has".
func testSearchFractionsAndPatterns(e *penv) {
	e.orderTenant()
	for cond, w := range map[string][]string{
		`StudyTime == 10:15:00.25`:                                  {"pat-q/stu-q/s1"},
		`StudyTime == 10:15:00.250`:                                 {"pat-q/stu-q/s1"},
		`StudyTime == 10:15:00`:                                     {"pat-q/stu-q/s2"},
		`StudyTime between 10:15:00 and 10:15:00.5`:                 {"pat-q/stu-q/s1", "pat-q/stu-q/s2"},
		`StudyTime > 10:15:00`:                                      {"pat-q/stu-q/s1"},
		`StationName like "MRC0?"`:                                  {"pat-q/stu-q/s1"},
		`StationName like "MRC?0"`:                                  {"pat-q/stu-q/s2"},
		`StationName nocase like "mrc?0"`:                           {"pat-q/stu-q/s2"},
		`ImageType like "OR?GINAL"`:                                 {"pat-q/stu-q/s1"},
		`series.label == "s2"`:                                      {"pat-q/stu-q/s2"},
		`series.label = "S2"`:                                       {"pat-q/stu-q/s2"},
		`series.label like "s?"`:                                    {"pat-q/stu-q/s1", "pat-q/stu-q/s2"},
		`has patient (patient.label == "pat-q")`:                    {"pat-q/stu-q/s1", "pat-q/stu-q/s2"},
		`has study (study.label prefix "stu-")`:                     {"pat-q/stu-q/s1", "pat-q/stu-q/s2"},
		`has patient (patient.label == "PAT-Q")`:                    nil,
		`has patient (patient.label nocase == "PAT-Q")`:             {"pat-q/stu-q/s1", "pat-q/stu-q/s2"},
		`has study (study.label like "stu-?") and Modality == "MR"`: {"pat-q/stu-q/s1", "pat-q/stu-q/s2"},
	} {
		n, err := query.Parse(cond)
		e.ok("Parse "+cond, err)
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelSeries, Condition: n, Now: T0, Page: master.Page{Limit: 10}})
		if err != nil {
			e.Errorf("%s is refused: %v; want it served", cond, err)
			continue
		}
		if got := seriesPaths(r.Series); !slices.Equal(got, w) {
			e.Errorf("%s finds %v, want %v", cond, got, w)
		}
	}
	for cond, w := range map[string][]string{
		`patient.label == "pat-q"`:   {"pat-q"},
		`patient.label prefix "pat"`: {"pat-q"},
		`patient.label like "pat-?"`: {"pat-q"},
		`patient.label like "pat*"`:  {"pat-q"},
	} {
		n, err := query.Parse(cond)
		e.ok("Parse "+cond, err)
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelPatient, Condition: n, Now: T0, Page: master.Page{Limit: 10}})
		if err != nil {
			e.Errorf("%s is refused: %v; want it served", cond, err)
			continue
		}
		if got := patientLabels(r.Patients); !slices.Equal(got, w) {
			e.Errorf("%s finds %v, want %v", cond, got, w)
		}
	}
	n, err := query.Parse(`study.label == "stu-q"`)
	e.ok("Parse", err)
	r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: query.LevelStudy, Condition: n, Now: T0, Page: master.Page{Limit: 10}})
	if e.ok("study.label at the study level", err); len(r.Studies) != 1 {
		e.Errorf("study.label == \"stu-q\" finds %d studies, want 1", len(r.Studies))
	}
}

// testSearchFacetNoValue guards the rows a facet counts under no value: every
// facet, of a single-valued, a multi-valued or a catalog field, lists the rows
// without a value as one value, tenant.NoValue, so its counts add up to the
// rows that match (each value of a multi-valued field once per row).
func testSearchFacetNoValue(e *penv) {
	e.orderTenant()
	facet := func(field string, level query.Level) []tenant.FacetCount {
		f, err := query.ParseField(field)
		e.ok("ParseField", err)
		r, err := e.p.Search(e.ctx, tenant.SearchQuery{Level: level, Facet: &f, CountRows: 100, Page: master.Page{Limit: 1}, Now: T0})
		e.ok("facet of "+field, err)
		return r.Facet
	}
	for field, w := range map[string][]tenant.FacetCount{
		"ManufacturerModelName": {fc(tenant.NoValue, 1), fc("Prisma", 1)},
		"ImageType":             {fc(tenant.NoValue, 1), fc("M", 1), fc("ND", 1), fc("ORIGINAL", 1), fc("PRIMARY", 1)},
		"OperatorsName":         {fc(tenant.NoValue, 1), fc("Doe^Jo", 1), fc("Roe^Ann", 1)},
		"Modality":              {fc("MR", 2)},
	} {
		if got := facet(field, query.LevelSeries); !slices.Equal(got, w) {
			e.Errorf("the facet of %s is %v, want %v", field, got, w)
		}
	}
	if got, w := facet("calling_ae", query.LevelStudy), []tenant.FacetCount{fc(tenant.NoValue, 1)}; !slices.Equal(got, w) {
		e.Errorf("the facet of calling_ae, which no study holds, is %v, want %v", got, w)
	}
}
