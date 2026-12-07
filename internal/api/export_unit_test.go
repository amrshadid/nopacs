// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bufio"
	"bytes"
	"encoding/csv"
	"encoding/json"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// writeExport writes pages of results as an export of req and returns the
// body.
func writeExport(t *testing.T, req exportRequest, pages ...tenant.SearchResult) string {
	t.Helper()
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	w := newExportWriter(bw, req)
	if err := w.begin(); err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, p := range pages {
		n, err := w.page(p, req.level, -1)
		if err != nil {
			t.Fatal(err)
		}
		rows += n
	}
	if err := w.end(rows, false); err != nil {
		t.Fatal(err)
	}
	if err := bw.Flush(); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// TestExportSpreadsheetSafePrefixesExactlyFormulaCells guards the CSV
// guard against formula injection: with it on, a cell that starts with =, +,
// - or @, or with a tab or a carriage return, is written with a leading
// apostrophe and no other cell is touched (not one that holds those
// characters later, nor an empty one); with it off every cell is written as
// it is.
func TestExportSpreadsheetSafePrefixesExactlyFormulaCells(t *testing.T) {
	t.Parallel()
	values := []string{"=1+1", "+1", "-1", "@SUM(A1)", "a=b", "x-", " =1", "", "0", "'=1", "\t=1", "\tx", "\r=1", "a\tb"}
	page := tenant.SearchResult{}
	for i := range values {
		page.Patients = append(page.Patients, tenant.CatalogPatient{Label: "s" + string(rune('a'+i))})
	}
	for _, safe := range []bool{false, true} {
		var pages []tenant.SearchResult
		page.Values = nil
		for _, v := range values {
			vals := tenant.SearchValues{"Manufacturer": nil}
			if v != "" {
				vals["Manufacturer"] = []string{v}
			}
			page.Values = append(page.Values, vals)
		}
		pages = append(pages, page)
		req := exportRequest{level: query.LevelPatient, csv: true, safe: safe, columns: []exportField{{name: "Manufacturer"}}}
		body := writeExport(t, req, pages...)
		recs, err := csv.NewReader(strings.NewReader(body)).ReadAll()
		if err != nil {
			t.Fatalf("the CSV does not read back: %v\n%s", err, body)
		}
		if len(recs) != len(values)+1 {
			t.Fatalf("%d records, want %d", len(recs), len(values)+1)
		}
		last := slices.Index(recs[0], "Manufacturer")
		for i, v := range values {
			want := v
			if safe && v != "" && strings.ContainsRune("=+-@\t\r", rune(v[0])) {
				want = "'" + v
			}
			if got := recs[i+1][last]; got != want {
				t.Errorf("safe=%v: cell %q is written %q, want %q", safe, v, got, want)
			}
		}
	}
}

// TestExportCSVIsRFC4180 guards the CSV's form: records end with CRLF, a
// value with a comma, a quote or a line break is quoted with the quote
// doubled, values of one cell are joined by a backslash (the row's topics
// too), and the header names the fixed columns (the labels, then the stable
// ids, the totals, the times and the topics) and then the fields.
func TestExportCSVIsRFC4180(t *testing.T) {
	t.Parallel()
	page := tenant.SearchResult{
		Series: []tenant.CatalogSeries{{PatientLabel: "sub", StudyLabel: "ses", Label: "s1", PatientID: "pat_aaaaaaaaaaaaaaaa",
			StudyID: "stu_bbbbbbbbbbbbbbbb", ID: "ser_cccccccccccccccc", SeriesUID: "1.2", Instances: 3, Bytes: 4096,
			Created: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}},
		Values: []tenant.SearchValues{{"SeriesDescription": {"a,b \"c\"\nd"}, "ImageType": {"ORIGINAL", "PRIMARY"}}},
		Topics: [][]string{{"needs-review", "trial-x"}},
	}
	req := exportRequest{level: query.LevelSeries, csv: true, columns: []exportField{{name: "SeriesDescription"}, {name: "ImageType", multi: true}, {name: "EchoTime", number: true}}}
	body := writeExport(t, req, page)
	want := "patient,study,series,patient_id,study_id,series_id,series_uid,instances,bytes,created,updated,topics,SeriesDescription,ImageType,EchoTime\r\n" +
		"sub,ses,s1,pat_aaaaaaaaaaaaaaaa,stu_bbbbbbbbbbbbbbbb,ser_cccccccccccccccc,1.2,3,4096,2026-01-02T03:04:05Z,,needs-review\\trial-x,\"a,b \"\"c\"\"\nd\",ORIGINAL\\PRIMARY,\r\n"
	if body != want {
		t.Errorf("the CSV is\n%q\nwant\n%q", body, want)
	}
}

// TestExportJSONLines guards JSON Lines: one object a line with a number as a
// number, a value that is missing as null, a field with several values as an
// array (the row's topics an array, empty for a row with none), and the last
// line {"_end": true, "rows": N} counting the rows.
func TestExportJSONLines(t *testing.T) {
	t.Parallel()
	page := tenant.SearchResult{
		Studies: []tenant.CatalogStudy{
			{PatientLabel: "sub", Label: "ses", StudyUID: "1.2.3", Modalities: []string{"CT", "MR"}, Series: 2, Instances: 5, Bytes: 10},
			{PatientLabel: "sub", Label: "two", StudyUID: "1.2.4"},
		},
		Values: []tenant.SearchValues{{"study.date": {"20240115"}}, {}},
		Topics: [][]string{{"trial-x"}, nil},
	}
	req := exportRequest{level: query.LevelStudy, columns: []exportField{{name: "study.date"}, {name: "ImageType", multi: true}}}
	lines := strings.Split(strings.TrimSuffix(writeExport(t, req, page), "\n"), "\n")
	if len(lines) != 3 || lines[2] != `{"_end": true, "rows": 2}` {
		t.Fatalf("the lines are %q, want two rows and the end line", lines)
	}
	var first, second map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatalf("line 1 is not JSON: %v", err)
	}
	if err := json.Unmarshal([]byte(lines[1]), &second); err != nil {
		t.Fatalf("line 2 is not JSON: %v", err)
	}
	if first["series"] != float64(2) || first["study.date"] != "20240115" || first["created"] != nil {
		t.Errorf("row one is %v", first)
	}
	if m, _ := first["modalities"].([]any); len(m) != 2 || m[0] != "CT" {
		t.Errorf("row one's modalities are %v", first["modalities"])
	}
	if m, _ := first["topics"].([]any); len(m) != 1 || m[0] != "trial-x" {
		t.Errorf("row one's topics are %v", first["topics"])
	}
	if m, ok := second["topics"].([]any); !ok || len(m) != 0 {
		t.Errorf("a row with no topic has topics %v, want an empty list", second["topics"])
	}
	if second["study.date"] != nil {
		t.Errorf("a missing value is %v, want null", second["study.date"])
	}
	if m, ok := second["ImageType"].([]any); !ok || len(m) != 0 {
		t.Errorf("a field with no value is %v, want an empty list", second["ImageType"])
	}
}

// TestParseExportChecksTheRequest guards the parameters of an export: the
// defaults (series, CSV, every indexed attribute of the level and above), the
// refusal of a parameter that is not one or is given twice, of a level or
// format that is not one, of a field the search tables do not hold, and of
// the spreadsheet guard asked of JSON Lines; and a tag written with a comma
// is one field.
func TestParseExportChecksTheRequest(t *testing.T) {
	t.Parallel()
	get := func(q string) (exportRequest, error) {
		return parseExport(httptest.NewRequest("GET", "/tenants/lab1/export?"+q, nil))
	}
	x, err := get("")
	if err != nil || x.level != query.LevelSeries || !x.csv || x.safe {
		t.Fatalf("the defaults are %+v, %v", x, err)
	}
	want := len(studyExportFields) + len(search.Attributes())
	if len(x.columns) != want {
		t.Errorf("a series export writes %d fields by default, want the %d indexed attributes of the series and above", len(x.columns), want)
	}
	if s, _ := get("level=study"); len(s.columns) != len(studyExportFields) {
		t.Errorf("a study export writes %d fields by default, want %d", len(s.columns), len(studyExportFields))
	}
	// An instance's export adds its own attributes, but those it writes as
	// columns of its level and those its series' row holds too, once each.
	s, err := get("level=instance")
	if err != nil || s.level != query.LevelInstance {
		t.Fatalf("an instance export is %+v, %v", s, err)
	}
	names := map[string]int{}
	for _, c := range s.columns {
		names[c.name]++
	}
	for _, a := range search.InstanceAttributes() {
		own := a.Keyword == "SOPClassUID" || a.Keyword == "InstanceNumber"
		if (own && names[a.Keyword] != 0) || (!own && names[a.Keyword] != 1) {
			t.Errorf("an instance export writes %s %d times by default", a.Keyword, names[a.Keyword])
		}
	}
	if s, _ := get("level=patient"); len(s.columns) != 0 {
		t.Errorf("a patient export writes %d fields by default, want none", len(s.columns))
	}
	for _, f := range studyExportFields {
		if _, err := query.ParseField(f); err != nil {
			t.Errorf("the default field %s does not parse: %v", f, err)
		}
		if _, ok := search.Registry().Column(mustField(t, f)); !ok {
			t.Errorf("the default field %s is not in the search registry", f)
		}
	}
	x, err = get("fields=Modality,(0018,0050),EchoTime&format=jsonl")
	if err != nil || len(x.columns) != 3 || x.csv || x.columns[1].name != "SliceThickness" || !x.columns[2].number {
		t.Errorf("fields with a tag in parentheses are %+v, %v", x.columns, err)
	}
	for _, q := range []string{"level=frame", "format=xml", "fields=PatientBirthDate", "fields=Modality%20%3D%3D", "nope=1", "q=a&q=b",
		"format=jsonl&spreadsheet_safe=true", "spreadsheet_safe=maybe", "q=Modality%20%3D%3D"} {
		if _, err := get(q); err == nil {
			t.Errorf("the query %q is accepted", q)
		}
	}
	if _, err := parseExport(httptest.NewRequest("HEAD", "/tenants/lab1/export", nil)); err == nil {
		t.Error("a HEAD is accepted")
	}
}

// mustField parses a field.
func mustField(t *testing.T, text string) query.Field {
	t.Helper()
	f, err := query.ParseField(text)
	if err != nil {
		t.Fatal(err)
	}
	return f
}
