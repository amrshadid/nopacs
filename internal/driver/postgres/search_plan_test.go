// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// searchSeqFault returns the first node of a plan that ran and read a
// table whole ("Seq Scan"), or "".
func searchSeqFault(plan string) string {
	for _, line := range strings.Split(plan, "\n") {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "->"))
		if strings.HasPrefix(l, "Seq Scan") && !strings.Contains(line, "(never executed)") {
			return l
		}
	}
	return ""
}

// asReceivedScanFault returns the first node of a plan that ran and read the
// series or studies table whole to find the rows archived as received (the
// masked key's restriction's probe, aliased xs and xe), or "": the index of
// those rows serves it, so the probe reads that index and no table.
func asReceivedScanFault(plan string) string {
	for _, line := range strings.Split(plan, "\n") {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "->"))
		if (strings.HasPrefix(l, "Seq Scan on series xs") || strings.HasPrefix(l, "Seq Scan on studies xe")) && !strings.Contains(line, "(never executed)") {
			return l
		}
	}
	return ""
}

// TestSearchHasPlans guards that a search whose "has" or "every" reaches a
// patient or a study above the rows listed reads no table whole: the
// statements of a first page, a later page and a count, as the search
// sends them, run (EXPLAIN ANALYZE) on an analyzed tenant of 30,000 series,
// hold no Seq Scan that ran (with a masked key's restriction, and for a
// search reaching the instances, the plans are logged only). Postgres reaches the parents through the series' view
// itself, whose outer joins it reorders. It also guards the answer: each
// search, paged, returns the rows the catalog's own join returns.
func TestSearchHasPlans(t *testing.T) {
	if testing.Short() {
		t.Skip("tens of thousands of rows: skipped under -short")
	}
	address := newSchema(t)
	p := openTenantAt(t, address, "hasplans")
	conn := admin(t, address)
	fillCatalog(t, conn, 1000)
	mustExec(t, conn,
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`)
	mustExec(t, conn, testkit.SearchInstanceFill...)
	mustExec(t, conn, `ANALYZE`)
	for _, c := range testkit.SearchMaskedPlans {
		checkSearchPlans(t, conn, c.Cond, c.Level, true, false)
	}
	cases := slices.Concat(testkit.SearchHasCases, testkit.SearchInstanceCases)
	for i, c := range cases {
		// A search reaching the instances may hash a read of a table
		// whole when its estimate says so (testkit.SearchInstanceCases).
		n := checkSearchPlans(t, conn, c.Cond, c.Level, false, i < len(testkit.SearchHasCases))
		checkSearchPlans(t, conn, c.Cond, c.Level, true, false)
		want := catalogRefs(t, conn, c.Want)
		if len(want) == 0 {
			t.Fatalf("%q: the catalog holds no row it keeps; it proves nothing", c.Cond)
		}
		// An instance is named by its SOP Instance UID, whose order as
		// text is not its row's.
		if got := searchRefs(t, p, n, c.Level, 7); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
			t.Errorf("%q at %s: the search answers %v, the catalog %v", c.Cond, c.Level, got, want)
		}
	}
}

// TestSearchTopicPlans guards that a search by topic reads each topic table
// through its index of (topic, id), never a table whole: on the analyzed
// tenant of TestSearchHasPlans with topics on some rows of each level
// (testkit.SearchTopicFill), the statements of each of
// testkit.SearchTopicCases hold no Seq Scan that ran (with a masked key's
// restriction the plans are logged only, as for TestSearchHasPlans) and
// name the index of the topics they read; and each search, paged, returns
// the rows the catalog's own tables return.
func TestSearchTopicPlans(t *testing.T) {
	if testing.Short() {
		t.Skip("tens of thousands of rows: skipped under -short")
	}
	address := newSchema(t)
	p := openTenantAt(t, address, "topicplans")
	conn := admin(t, address)
	fillCatalog(t, conn, 1000)
	mustExec(t, conn,
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`)
	mustExec(t, conn, testkit.SearchInstanceFill...)
	mustExec(t, conn, testkit.SearchTopicFill(`now()`)...)
	mustExec(t, conn, `ANALYZE`)
	for i, c := range testkit.SearchTopicCases {
		// The instance case may hash a read of a table whole when its
		// estimate says so, as testkit.SearchInstanceCases do, and so may a
		// case reaching the 1,000 patients, a table of a few pages Postgres
		// hashes whole whatever index serves the topics: those plans are
		// logged, and only a read of a topic table whole fails them.
		strict := c.Level != query.LevelInstance && c.Level != query.LevelPatient && !strings.Contains(c.Cond, "patient")
		n := checkSearchPlans(t, conn, c.Cond, c.Level, false, strict)
		checkSearchPlans(t, conn, c.Cond, c.Level, true, false)
		sq, err := (&query.Compiler{Registry: search.Registry(), Dialect: query.Postgres, Now: time.Now()}).Compile(n, c.Level)
		if err != nil {
			t.Fatal(err)
		}
		reg, _ := search.Registry().Table(c.Level)
		text := "SELECT " + sq.Alias + "." + reg.Key + " FROM " + sq.From + " WHERE " + sq.Where + " LIMIT 101"
		plan := planOf(t, connQuerier{conn}, false, text, sq.Args...)
		if l := searchSeqFault(plan); strings.Contains(l, "_topics") {
			t.Errorf("%s at %s reads a topic table whole: %s\n%s\n%s", c.Cond, c.Level, l, text, plan)
		}
		if !strings.Contains(plan, "_topics_by_topic") && !strings.Contains(plan, "_topics_pkey") {
			t.Errorf("%s at %s reads no index of topics:\n%s\n%s", c.Cond, c.Level, text, plan)
		} else if testing.Verbose() {
			t.Logf("case %d, %s at %s:\n%s", i, c.Cond, c.Level, plan)
		}
		want := catalogRefs(t, conn, c.Want)
		if len(want) == 0 {
			t.Fatalf("%q: the catalog holds no row it keeps; it proves nothing", c.Cond)
		}
		if got := searchRefs(t, p, n, c.Level, 7); !slices.Equal(slices.Sorted(slices.Values(got)), want) {
			t.Errorf("%q at %s: the search answers %v, the catalog %v", c.Cond, c.Level, got, want)
		}
	}
}

// TestSearchStudyScopePlans guards that a search of series kept to one
// study (the DICOMweb series of a study) reads no table whole, with no other
// condition, with one an index serves and with a masked key's restriction:
// the statements of a first page, a later page and a count, run (EXPLAIN
// ANALYZE) on an analyzed tenant of 30,000 series, hold no Seq Scan that
// ran, and the series found are the study's own.
func TestSearchStudyScopePlans(t *testing.T) {
	if testing.Short() {
		t.Skip("tens of thousands of rows: skipped under -short")
	}
	address := newSchema(t)
	p := openTenantAt(t, address, "scopeplans")
	conn := admin(t, address)
	fillCatalog(t, conn, 1000)
	mustExec(t, conn,
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`)
	mustExec(t, conn, `ANALYZE`)
	const study = "2.25.1.2500"
	for _, c := range []struct {
		cond string
		hide bool
	}{{"", false}, {"", true}, {`Modality == "PT"`, false}, {`Modality == "PT"`, true}} {
		var n query.Node
		if c.cond != "" {
			var err error
			if n, err = query.Parse(c.cond); err != nil {
				t.Fatal(err)
			}
		}
		comp := query.Compiler{Registry: search.Registry(), Dialect: query.Postgres, Now: time.Now()}
		if c.hide {
			comp.Restrict, comp.Concealed = sqlkit.Hidden, sqlkit.Concealed
		}
		sq, err := comp.Compile(n, query.LevelSeries)
		if err != nil {
			t.Fatal(err)
		}
		sq = sqlkit.StudyScoped(sq, query.Postgres, study)
		key := sq.Alias + ".series_id"
		for _, text := range []string{
			"SELECT " + key + " FROM " + sq.From + " WHERE " + sq.Where + " ORDER BY " + key + " LIMIT 101",
			"SELECT " + key + " FROM " + sq.From + " WHERE (" + sq.Where + ") AND " + key + " > 2500 ORDER BY " + key + " LIMIT 101",
			"SELECT count(*) FROM (SELECT 1 FROM " + sq.From + " WHERE " + sq.Where + " LIMIT 1001) AS counted",
		} {
			plan := planOf(t, connQuerier{conn}, false, text, sq.Args...)
			if testing.Verbose() {
				t.Logf("%q (masked %v):\n%s\n%s", c.cond, c.hide, text, plan)
			}
			if l := searchSeqFault(plan); l != "" {
				t.Errorf("%q kept to a study (masked %v) reads a table whole: %s\n%s\n%s", c.cond, c.hide, l, text, plan)
			}
		}
	}
	want := catalogRefs(t, conn, `SELECT c.ref FROM series AS c JOIN studies AS s ON s.id = c.study_id WHERE s.study_uid = '`+study+`'`)
	q := tenant.SearchQuery{Level: query.LevelSeries, StudyUID: study, Page: master.Page{Limit: 4}, Now: time.Now()}
	var got []string
	for range 10 {
		r, err := p.Search(context.Background(), q)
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

// checkSearchPlans runs (EXPLAIN ANALYZE) the statements a search of cond
// at level sends (a first page, a later page and a count), with a masked
// key's restriction when hide, fails t on one that reads a table whole
// when strict (logs it otherwise), and returns the parsed condition.
func checkSearchPlans(t *testing.T, conn *pgx.Conn, cond string, level query.Level, hide, strict bool) query.Node {
	t.Helper()
	n, err := query.Parse(cond)
	if err != nil {
		t.Fatal(err)
	}
	comp := query.Compiler{Registry: search.Registry(), Dialect: query.Postgres, Now: time.Now()}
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
		plan := planOf(t, connQuerier{conn}, false, text, sq.Args...)
		if testing.Verbose() {
			t.Logf("%s at %s (masked %v):\n%s\n%s", cond, level, hide, text, plan)
		}
		// With a masked key's restriction, its anti-join on the catalog's
		// as_received is hashed from a read of the table whole at this
		// size, whatever the condition, and so may a negation's probe of
		// the rows that belong with each row found: callers pass strict
		// false, and the plan is logged, not failed.
		fail := t.Logf
		if strict {
			fail = t.Errorf
		}
		if l := asReceivedScanFault(plan); hide && l != "" {
			t.Errorf("%s at %s (masked %v) reads a catalog table whole to find the rows archived as received: %s\n%s\n%s", cond, level, hide, l, text, plan)
		}
		if l := searchSeqFault(plan); l != "" {
			fail("%s at %s (masked %v) reads a table whole: %s\n%s\n%s", cond, level, hide, l, text, plan)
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
	address := newSchema(t)
	p := openTenantAt(t, address, "maskedsearch")
	conn := admin(t, address)
	fillCatalog(t, conn, testkit.SearchMaskedPatients)
	mustExec(t, conn,
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`)
	mustExec(t, conn, testkit.SearchInstanceFill...)
	mustExec(t, conn, `ANALYZE`)
	testkit.CheckSearchMasked(t, testkit.SearchMasked{
		Search: p.Search,
		Refs:   func(tb testing.TB, statement string) []string { return catalogRefs(tb, conn, statement) },
		Exec:   func(tb testing.TB, statements ...string) { mustExec(tb, conn, statements...) },
		Added:  `now()`,
	})
}

// catalogRefs returns the references a statement reads, in order (a
// reference holds the row's id in fixed width, so its order is the ids').
func catalogRefs(tb testing.TB, conn *pgx.Conn, statement string) []string {
	tb.Helper()
	rows, err := conn.Query(context.Background(), statement+" ORDER BY 1")
	if err != nil {
		tb.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		tb.Fatal(err)
	}
	return out
}

// searchRefs returns the references of every row a search keeps, read in
// pages of limit, in order.
func searchRefs(tb testing.TB, p *Tenant, n query.Node, level query.Level, limit int) []string {
	tb.Helper()
	q := tenant.SearchQuery{Level: level, Condition: n, Page: master.Page{Limit: limit}, Now: time.Now()}
	var out []string
	for range 10000 {
		r, err := p.Search(context.Background(), q)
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
