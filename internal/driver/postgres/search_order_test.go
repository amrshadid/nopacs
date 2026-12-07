// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// TestSearchOrderMigrationIsGenerated guards the order migration against a
// drift from the list it is written from: the file is the text
// search.OrderDDL writes, so an attribute added to the search table gets
// its (column, id) index in the same change.
func TestSearchOrderMigrationIsGenerated(t *testing.T) {
	if tenantMigrationsErr != nil {
		t.Fatal(tenantMigrationsErr)
	}
	if len(tenantMigrations) < 2 || tenantMigrations[1].Name != "0002_search_order.sql" {
		t.Fatal("the tenant migrations hold no 0002_search_order.sql")
	}
	if got, want := tenantMigrations[1].SQL, search.OrderDDL(search.Postgres); got != want {
		t.Errorf("0002_search_order.sql differs from search.OrderDDL(search.Postgres); write the file from it (go run ./internal/testkit/cmd/searchddl postgres order)")
	}
}

// TestSearchOrderPlans guards that a search sorted by one field, with no
// condition or one on that field, is a walk of the field's (column, id)
// index in either direction, with no sort and no read of its table whole:
// each statement a page reads, on its first page and after a row with a
// value and after a row without one, is planned (EXPLAIN ANALYZE, with the
// values) on a tenant of 30,000 series and 5,000 studies, analyzed, and
// its plan must read the index search.OrderIndexes names and hold no Sort
// or Incremental Sort node. A masked key's restriction is checked too: it
// filters the walk and changes nothing of it.
func TestSearchOrderPlans(t *testing.T) {
	if testing.Short() {
		t.Skip("tens of thousands of rows: skipped under -short")
	}
	address := newSchema(t)
	openTenantAt(t, address, "orderplans")
	conn := admin(t, address)
	fillCatalog(t, conn, 1000)
	mustExec(t, conn,
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded, slice_thickness, series_description,
		   series_description_folded, acquisition_date_time)
		 SELECT id, '1.2.' || id, modality, lower(modality), CASE WHEN id % 7 = 0 THEN NULL ELSE (id % 9) * 0.5 END,
		   NULLIF(series_description, ''), NULLIF(description_folded, ''),
		   CASE WHEN id % 5 = 0 THEN NULL ELSE '2024' || lpad((id % 12 + 1)::text, 2, '0') || '01120000' END FROM series`,
		`UPDATE series_search SET modality = NULL, modality_folded = NULL WHERE series_id % 11 = 0`,
		`ANALYZE`)
	for _, c := range []struct {
		level       query.Level
		order, cond string
		hide        bool
		value       any
		table       string
	}{
		{query.LevelSeries, "Modality", "", false, "mr", "series_search"},
		{query.LevelSeries, "Modality desc", "", false, "mr", "series_search"},
		{query.LevelSeries, "Modality", `Modality = "ct"`, false, "ct", "series_search"},
		{query.LevelSeries, "SliceThickness desc", "SliceThickness >= 1", false, 2.5, "series_search"},
		{query.LevelSeries, "SeriesDescription", `SeriesDescription nocase prefix "t1"`, false, "t1 mprage 15", "series_search"},
		{query.LevelSeries, "AcquisitionDateTime desc", "", true, "20240601120000", "series_search"},
		{query.LevelStudy, "study.date desc", "", false, "20180305", "studies"},
		{query.LevelStudy, "study.date", "study.date >= 2015-01-01", true, "20180305", "studies"},
		{query.LevelStudy, "study.label", "", false, "stu-2", "studies"},
		{query.LevelStudy, "study.study_uid desc", "", false, "2.25.1.2500", "studies"},
		{query.LevelPatient, "patient.label desc", "", false, "pat-000500", "patients"},
		// The moment each row was first archived, the catalog's own column
		// and its (created, id) index at each level; the series' through the
		// view's join, which the walk of series_by_created drives (the
		// search row is then read by its key, never whole).
		{query.LevelSeries, "series.created desc", "", false, time.UnixMicro(500003000).UTC(), "series_search"},
		{query.LevelSeries, "series.created", "", true, time.UnixMicro(500003000).UTC(), "series_search"},
		{query.LevelStudy, "study.created desc", "", false, time.UnixMicro(500000000).UTC(), "studies"},
		{query.LevelPatient, "patient.created", "", false, time.UnixMicro(500000000).UTC(), "patients"},
	} {
		comp := query.Compiler{Registry: search.Registry(), Dialect: query.Postgres, Now: time.Now()}
		if c.hide {
			comp.Restrict = sqlkit.Hidden
		}
		var cond query.Node
		if c.cond != "" {
			n, err := query.Parse(c.cond)
			if err != nil {
				t.Fatal(err)
			}
			cond = n
		}
		sq, err := comp.Compile(cond, c.level)
		if err != nil {
			t.Fatal(err)
		}
		o, err := query.ParseOrder(c.order)
		if err != nil {
			t.Fatal(err)
		}
		s, err := search.Registry().Sort(o, c.level, sq.Alias)
		if err != nil {
			t.Fatal(err)
		}
		ix, ok := search.IndexOrder(s.Keys[0].Field, c.level)
		if !ok {
			t.Fatalf("%s has no index order", c.order)
		}
		// The row a page resumes after sits a tenth of the way along the
		// walk, so the stretch after it holds most of the rows.
		rows := map[query.Level]int64{query.LevelSeries: 30000, query.LevelStudy: 5000, query.LevelPatient: 1000}[c.level]
		id := rows / 10
		if s.Keys[0].Descending {
			id = rows - id
		}
		for _, after := range []*sqlkit.SortPosition{nil, {Values: []any{c.value}, ID: id}, {Values: []any{nil}, ID: id}} {
			parts, err := sqlkit.IndexOrderParts(sq, s, ix, query.Postgres, after)
			if err != nil {
				t.Fatal(err)
			}
			what := c.order + " where " + c.cond
			switch {
			case after == nil:
			case after.Values[0] == nil:
				what += " after a row without a value"
			default:
				what += " after a row with a value"
			}
			for i, p := range parts {
				read := p.Read(sq, s, orderPageRows)
				plan := planOf(t, connQuerier{conn}, false, read.SQL, read.Args...)
				if testing.Verbose() {
					t.Logf("%s, part %d:\n%s\n%s", what, i+1, read.SQL, plan)
				}
				if why := orderPlanFault(plan, ix.Name, c.table, p.ByID); why != "" {
					t.Errorf("%s, part %d: %s\n%s\n%s", what, i+1, why, read.SQL, plan)
				}
			}
		}
	}
}

// orderPageRows is the rows a page of the plan checks reads.
const orderPageRows = 101

// orderPlanFault returns why a plan of one part of a sorted page is not a
// walk of index, or "": it reads its table (under the alias the search or
// the view gives it) whole, or for the stretch of the order's values it
// does not read index or sorts rows (a Sort or Incremental Sort node). A
// stretch of one value read by id (byID) may read the table's primary key
// in id order instead, the planner's choice when the value is held by
// many rows, and may sort its rows when they are fewer than a page, the
// planner's choice when they are few (the allowance the catalog's plan
// checks make for a list of one value). A node the plan never ran is not
// read.
func orderPlanFault(plan, index, table string, byID bool) string {
	if !byID && !usesIndex(plan, index) {
		return "it does not read " + index
	}
	var ran []string
	for _, line := range strings.Split(plan, "\n") {
		if !strings.Contains(line, "(never executed)") {
			ran = append(ran, line)
		}
	}
	small := byID && smallSort(strings.Join(ran, "\n"), orderPageRows)
	for _, line := range ran {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "->"))
		switch {
		case strings.HasPrefix(l, "Seq Scan on "+table+" t0") || strings.HasPrefix(l, "Seq Scan on "+table+" ss"):
			return "it reads " + table + " whole: " + l
		case small:
		case strings.HasPrefix(l, "Sort") || strings.HasPrefix(l, "Incremental Sort"):
			return "it sorts rows instead of reading them in order: " + l
		}
	}
	return ""
}
