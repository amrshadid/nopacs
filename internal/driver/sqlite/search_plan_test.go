// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// searchTenant opens a migrated tenant of the catalog fillCatalog writes
// for patients patients, each series and each instance with a row in the
// search tables (testkit.SearchInstanceFill), and analyzed; it returns the
// store and a second connection to its file.
func searchTenant(tb testing.TB, patients int) (*Tenant, *sql.DB) {
	tb.Helper()
	ctx := context.Background()
	path := filepath.Join(tb.TempDir(), "tenant.db")
	s, err := OpenTenant(ctx, path, "t1")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		tb.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { _ = db.Close() })
	fillCatalog(tb, db, patients)
	stmts := []string{
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`,
	}
	for _, stmt := range append(append(stmts, testkit.SearchInstanceFill...), `ANALYZE`) {
		if _, err := db.Exec(stmt); err != nil {
			tb.Fatalf("%s: %v", stmt, err)
		}
	}
	return s, db
}

// searchScanFault returns the first line of a plan that reads a table, or
// an index, from one end to the other ("SCAN"), or "": the counting
// statement's own walk of the rows it counted is not one.
func searchScanFault(plan string) string {
	for _, line := range strings.Split(plan, "\n") {
		if strings.HasPrefix(line, "SCAN ") && line != "SCAN counted" {
			return line
		}
	}
	return ""
}

// TestSearchHasPlans guards that a search whose "has" or "every" reaches a
// patient or a study above the rows listed reads no table or index whole on
// SQLite: the statements of a first page, a later page and a count, as the
// search sends them, planned (EXPLAIN QUERY PLAN) on an analyzed tenant of
// 30,000 series, with and without a masked key's restriction, hold no
// SCAN; so do the negations a masked key's search writes as a probe of the
// rows that belong with each row found (testkit.SearchMaskedPlans). The
// series' search rows are read through a view whose catalog joins
// are outer joins, which SQLite does not reorder, so a condition on the
// view's parent columns would read every series; so are the instances'
// (60,000 here), whose "has" of a study or a patient goes through the
// series the catalog's index finds. It also guards the answer: each search,
// paged, returns the rows the catalog's own join returns.
// Skipped under the race detector: a plan does not change with it.
func TestSearchHasPlans(t *testing.T) {
	if raceDetector {
		t.Skip("plans do not change under the race detector; run without it")
	}
	s, db := searchTenant(t, 1000)
	for _, c := range testkit.SearchMaskedPlans {
		checkSearchPlans(t, db, c.Cond, c.Level, true)
	}
	for _, c := range slices.Concat(testkit.SearchHasCases, testkit.SearchInstanceCases) {
		n := checkSearchPlans(t, db, c.Cond, c.Level, false)
		checkSearchPlans(t, db, c.Cond, c.Level, true)
		want := catalogRefs(t, db, c.Want)
		if len(want) == 0 {
			t.Fatalf("%q: the catalog holds no row it keeps; it proves nothing", c.Cond)
		}
		// An instance is named by its SOP Instance UID, whose order as
		// text is not its row's.
		if got := searchRefs(t, s, n, c.Level, 7); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
			t.Errorf("%q at %s: the search answers %v, the catalog %v", c.Cond, c.Level, got, want)
		}
	}
}

// TestSearchTopicPlans guards that a search by topic reads each topic table
// through its index of (topic, id) on SQLite, never a table or an index
// whole: on the analyzed tenant of TestSearchHasPlans with topics on some
// rows of each level (testkit.SearchTopicFill), the statements of each of
// testkit.SearchTopicCases, with and without a masked key's restriction,
// hold no SCAN, and each names the index of the topics it reads; and each
// search, paged, returns the rows the catalog's own tables return.
// Skipped under the race detector: a plan does not change with it.
func TestSearchTopicPlans(t *testing.T) {
	if raceDetector {
		t.Skip("plans do not change under the race detector; run without it")
	}
	s, db := searchTenant(t, 1000)
	for _, stmt := range append(testkit.SearchTopicFill(`0`), `ANALYZE`) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, c := range testkit.SearchTopicCases {
		n := checkSearchPlans(t, db, c.Cond, c.Level, false)
		checkSearchPlans(t, db, c.Cond, c.Level, true)
		sq, err := (&query.Compiler{Registry: search.Registry(), Dialect: query.SQLite, Now: time.Now()}).Compile(n, c.Level)
		if err != nil {
			t.Fatal(err)
		}
		reg, _ := search.Registry().Table(c.Level)
		text := "SELECT " + sq.Alias + "." + reg.Key + " FROM " + sq.From + " WHERE " + sq.Where + " LIMIT 101"
		if plan := explainSQLite(t, db, text, sq.Args...); !strings.Contains(plan, "_topics_by_topic") {
			t.Errorf("%s at %s reads no index of topics:\n%s\n%s", c.Cond, c.Level, text, plan)
		} else if testing.Verbose() {
			t.Logf("%s at %s:\n%s", c.Cond, c.Level, plan)
		}
		want := catalogRefs(t, db, c.Want)
		if len(want) == 0 {
			t.Fatalf("%q: the catalog holds no row it keeps; it proves nothing", c.Cond)
		}
		if got := searchRefs(t, s, n, c.Level, 7); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
			t.Errorf("%q at %s: the search answers %v, the catalog %v", c.Cond, c.Level, got, want)
		}
	}
}

// TestSearchStudyScopePlans guards that a search of series kept to one
// study (the DICOMweb series of a study) reads no table or index whole on
// SQLite, with no other condition, with one an index serves and with a masked
// key's restriction: the statements of a first page, a later page and a
// count, planned on an analyzed tenant of 30,000 series, hold no SCAN, and
// the series found are the study's own.
// Skipped under the race detector: a plan does not change with it.
func TestSearchStudyScopePlans(t *testing.T) {
	if raceDetector {
		t.Skip("plans do not change under the race detector; run without it")
	}
	s, db := searchTenant(t, 1000)
	const study = "2.25.1.2500"
	for _, c := range []struct {
		cond string
		hide bool
	}{{"", false}, {"", true}, {`Modality == "PT"`, false}, {`Modality == "PT"`, true}, {`SeriesDescription nocase prefix "t1"`, false}} {
		var n query.Node
		if c.cond != "" {
			var err error
			if n, err = query.Parse(c.cond); err != nil {
				t.Fatal(err)
			}
		}
		comp := query.Compiler{Registry: search.Registry(), Dialect: query.SQLite, Now: time.Now()}
		if c.hide {
			comp.Restrict, comp.Concealed = sqlkit.Hidden, sqlkit.Concealed
		}
		sq, err := comp.Compile(n, query.LevelSeries)
		if err != nil {
			t.Fatal(err)
		}
		sq = sqlkit.StudyScoped(sq, query.SQLite, study)
		key := sq.Alias + ".series_id"
		for _, text := range []string{
			"SELECT " + key + " FROM " + sq.From + " WHERE " + sq.Where + " ORDER BY " + key + " LIMIT 101",
			"SELECT " + key + " FROM " + sq.From + " WHERE (" + sq.Where + ") AND " + key + " > 2500 ORDER BY " + key + " LIMIT 101",
			"SELECT count(*) FROM (SELECT 1 FROM " + sq.From + " WHERE " + sq.Where + " LIMIT 1001) AS counted",
		} {
			plan := explainSQLite(t, db, text, sq.Args...)
			if testing.Verbose() {
				t.Logf("%q (masked %v):\n%s\n%s", c.cond, c.hide, text, plan)
			}
			if line := searchScanFault(plan); line != "" {
				t.Errorf("%q kept to a study (masked %v) reads a table whole: %s\n%s\n%s", c.cond, c.hide, line, text, plan)
			}
		}
	}
	// The answer: the series of the study, the six the catalog gives it.
	var want []string
	rows, err := db.Query(`SELECT c.ref FROM series AS c JOIN studies AS s ON s.id = c.study_id WHERE s.study_uid = ? ORDER BY c.ref`, study)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			t.Fatal(err)
		}
		want = append(want, ref)
	}
	_ = rows.Close()
	q := tenant.SearchQuery{Level: query.LevelSeries, StudyUID: study, Page: master.Page{Limit: 4}, Now: time.Now()}
	var got []string
	for range 10 {
		r, err := s.Search(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range r.Series {
			got = append(got, c.ID)
		}
		if r.Next == "" {
			break
		}
		q.Page.Cursor = r.Next
	}
	if len(want) != 6 || !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("the search kept to study %s answers %v, the catalog %v", study, got, want)
	}
}

// checkSearchPlans plans the statements a search of cond at level sends (a
// first page, a later page and a count), with a masked key's restriction
// when hide, fails t on one that reads a table whole, and returns the
// parsed condition.
func checkSearchPlans(t *testing.T, db *sql.DB, cond string, level query.Level, hide bool) query.Node {
	t.Helper()
	n, err := query.Parse(cond)
	if err != nil {
		t.Fatal(err)
	}
	comp := query.Compiler{Registry: search.Registry(), Dialect: query.SQLite, Now: time.Now()}
	if hide {
		comp.Restrict, comp.Concealed = sqlkit.Hidden, sqlkit.Concealed
	}
	sq, err := comp.Compile(n, level)
	if err != nil {
		t.Fatal(err)
	}
	reg, _ := search.Registry().Table(level)
	key := sq.Alias + "." + reg.Key
	for _, text := range []string{
		"SELECT " + key + " FROM " + sq.From + " WHERE " + sq.Where + " ORDER BY " + key + " LIMIT 101",
		"SELECT " + key + " FROM " + sq.From + " WHERE (" + sq.Where + ") AND " + key + " > 2500 ORDER BY " + key + " LIMIT 101",
		"SELECT count(*) FROM (SELECT 1 FROM " + sq.From + " WHERE " + sq.Where + " LIMIT 1001) AS counted",
	} {
		plan := explainSQLite(t, db, text, sq.Args...)
		if testing.Verbose() {
			t.Logf("%s at %s (masked %v):\n%s\n%s", cond, level, hide, text, plan)
		}
		if line := searchScanFault(plan); line != "" {
			t.Errorf("%s at %s (masked %v) reads a table whole: %s\n%s\n%s", cond, level, hide, line, text, plan)
		}
	}
	return n
}

// TestSearchMaskedAnswers guards that a masked key's search over a tenant
// mixing series and studies archived as received with others, in one
// patient and one study, answers no hidden row, no row the unrestricted
// search does not answer, and the same rows whatever the hidden rows'
// values, for "has", "every" and their negations up and down the levels
// (testkit.CheckSearchMasked): a hidden row a "has" reaches makes its
// condition unknown, never false.
func TestSearchMaskedAnswers(t *testing.T) {
	s, db := searchTenant(t, testkit.SearchMaskedPatients)
	testkit.CheckSearchMasked(t, testkit.SearchMasked{
		Search: s.Search,
		Refs:   func(tb testing.TB, statement string) []string { return catalogRefs(tb, db, statement) },
		Exec: func(tb testing.TB, statements ...string) {
			tb.Helper()
			for _, stmt := range statements {
				if _, err := db.Exec(stmt); err != nil {
					tb.Fatalf("%s: %v", stmt, err)
				}
			}
		},
		// A time is kept as microseconds since the Unix epoch.
		Added: `0`,
	})
}

// catalogRefs returns the references a statement reads, in order (a
// reference holds the row's id in fixed width, so its order is the ids').
func catalogRefs(tb testing.TB, db *sql.DB, statement string) []string {
	tb.Helper()
	rows, err := db.Query(statement + " ORDER BY 1")
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			tb.Fatal(err)
		}
		out = append(out, ref)
	}
	if err := rows.Err(); err != nil {
		tb.Fatal(err)
	}
	return out
}

// searchRefs returns the references of every row a search keeps, read in
// pages of limit, in order.
func searchRefs(tb testing.TB, s *Tenant, n query.Node, level query.Level, limit int) []string {
	tb.Helper()
	q := tenant.SearchQuery{Level: level, Condition: n, Page: master.Page{Limit: limit}, Now: time.Now()}
	var out []string
	for range 10000 {
		r, err := s.Search(context.Background(), q)
		if err != nil {
			tb.Fatal(err)
		}
		for _, c := range r.Series {
			out = append(out, c.ID)
		}
		for _, c := range r.Studies {
			out = append(out, c.ID)
		}
		for _, c := range r.Patients {
			out = append(out, c.ID)
		}
		for _, c := range r.Instances {
			out = append(out, c.SOPInstanceUID)
		}
		if r.Next == "" {
			return out
		}
		q.Page.Cursor = r.Next
	}
	tb.Fatal("the search pages on without an end")
	return nil
}

// BenchmarkSearchHasPatientSeries measures one page of a search of series by
// a condition on their patient, counted to 1,000, on a tenant of 100
// patients, 500 studies and 3,000 series.
func BenchmarkSearchHasPatientSeries(b *testing.B) {
	s, _ := searchTenant(b, 100)
	n, err := query.Parse(`has patient (patient.label == "pat-000050")`)
	if err != nil {
		b.Fatal(err)
	}
	q := tenant.SearchQuery{Level: query.LevelSeries, Condition: n, Page: master.Page{Limit: 100}, Count: true, CountRows: 1000, Now: time.Now()}
	for b.Loop() {
		r, err := s.Search(context.Background(), q)
		if err != nil {
			b.Fatal(err)
		}
		if len(r.Series) != 30 || r.Total != 30 {
			b.Fatalf("the search answers %d series of %d, want 30", len(r.Series), r.Total)
		}
	}
}
