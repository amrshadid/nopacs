// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
)

// TestSearchOrderMigrationIsGenerated guards the order migration against a
// drift from the list it is written from: the file is the text
// search.OrderDDL writes for SQLite.
func TestSearchOrderMigrationIsGenerated(t *testing.T) {
	if tenantMigrationsErr != nil {
		t.Fatal(tenantMigrationsErr)
	}
	if len(tenantMigrations) < 2 || tenantMigrations[1].Name != "0002_search_order.sql" {
		t.Fatal("the tenant migrations hold no 0002_search_order.sql")
	}
	if got, want := tenantMigrations[1].SQL, search.OrderDDL(search.SQLite); got != want {
		t.Errorf("0002_search_order.sql differs from search.OrderDDL(search.SQLite); write the file from it (go run ./internal/testkit/cmd/searchddl sqlite order)")
	}
}

// sqliteOrderIndexes are the names SQLite gives the unique constraints an
// order walks: the automatic index of each.
var sqliteOrderIndexes = map[string]string{
	"patients_folded_key":   "sqlite_autoindex_patients_1",
	"studies_study_uid_key": "sqlite_autoindex_studies_1",
}

// TestSearchOrderPlans guards that a search sorted by one field, with no
// condition or one on that field, is a walk of the field's index in either
// direction on SQLite, whose index ends with the rowid: each statement a
// page reads, on its first page, after a row with a value and after one
// without, is planned (EXPLAIN QUERY PLAN) on a tenant of 30,000 series and
// 5,000 studies, analyzed, and its plan reads no table whole and sorts
// nothing (no temporary B-tree); the stretch of the order's values reads
// the index search.OrderIndexes names. SQLite keeps NULL first in an index,
// which the parts' split into the rows with a value and those without
// walks without a sort. Skipped under the race detector: a plan does not
// change with it.
func TestSearchOrderPlans(t *testing.T) {
	if raceDetector {
		t.Skip("plans do not change under the race detector; run without it")
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tenant.db")
	s, err := OpenTenant(ctx, path, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	fillCatalog(t, db, 1000)
	for _, stmt := range []string{
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded, slice_thickness, series_description,
		   series_description_folded, acquisition_date_time)
		 SELECT id, '1.2.' || id, modality, lower(modality), CASE WHEN id % 7 = 0 THEN NULL ELSE (id % 9) * 0.5 END,
		   NULLIF(series_description, ''), NULLIF(description_folded, ''),
		   CASE WHEN id % 5 = 0 THEN NULL ELSE '2024' || printf('%02d', id % 12 + 1) || '01120000' END FROM series`,
		`UPDATE series_search SET modality = NULL, modality_folded = NULL WHERE series_id % 11 = 0`,
		`ANALYZE`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	for _, c := range []struct {
		level       query.Level
		order, cond string
		hide        bool
		value       any
	}{
		{query.LevelSeries, "Modality", "", false, "mr"},
		{query.LevelSeries, "Modality desc", "", false, "mr"},
		{query.LevelSeries, "Modality", `Modality = "ct"`, false, "ct"},
		{query.LevelSeries, "SliceThickness desc", "SliceThickness >= 1", false, 2.5},
		{query.LevelSeries, "SeriesDescription", `SeriesDescription nocase prefix "t1"`, false, "t1 mprage 15"},
		{query.LevelSeries, "AcquisitionDateTime desc", "", true, "20240601120000"},
		{query.LevelStudy, "study.date desc", "", false, "20180305"},
		{query.LevelStudy, "study.date", "study.date >= 2015-01-01", true, "20180305"},
		{query.LevelStudy, "study.label", "", false, "stu-2"},
		{query.LevelStudy, "study.study_uid desc", "", false, "2.25.1.2500"},
		{query.LevelPatient, "patient.label desc", "", false, "pat-000500"},
		// The moment each row was first archived, the catalog's own column
		// and its (created, id) index at each level; the series' through the
		// view's join, which the walk of series_by_created drives. SQLite
		// holds a time as microseconds since 1970.
		{query.LevelSeries, "series.created desc", "", false, int64(417002500)},
		{query.LevelSeries, "series.created", "", true, int64(417002500)},
		{query.LevelStudy, "study.created desc", "", false, int64(2500000000)},
		{query.LevelPatient, "patient.created", "", false, int64(2500000000)},
	} {
		comp := query.Compiler{Registry: search.Registry(), Dialect: query.SQLite, Now: time.Now()}
		if c.hide {
			comp.Restrict = sqlkit.Hidden
		}
		var cond query.Node
		if c.cond != "" {
			if cond, err = query.Parse(c.cond); err != nil {
				t.Fatal(err)
			}
		}
		sq, err := comp.Compile(cond, c.level)
		if err != nil {
			t.Fatal(err)
		}
		o, err := query.ParseOrder(c.order)
		if err != nil {
			t.Fatal(err)
		}
		srt, err := search.Registry().Sort(o, c.level, sq.Alias)
		if err != nil {
			t.Fatal(err)
		}
		ix, ok := search.IndexOrder(srt.Keys[0].Field, c.level)
		if !ok {
			t.Fatalf("%s has no index order", c.order)
		}
		index := ix.Name
		if n, ok := sqliteOrderIndexes[index]; ok {
			index = n
		}
		for _, after := range []*sqlkit.SortPosition{nil, {Values: []any{c.value}, ID: 2500}, {Values: []any{nil}, ID: 2500}} {
			parts, err := sqlkit.IndexOrderParts(sq, srt, ix, query.SQLite, after)
			if err != nil {
				t.Fatal(err)
			}
			for i, p := range parts {
				read := p.Read(sq, srt, 101)
				plan := explainSQLite(t, db, read.SQL, read.Args...)
				if testing.Verbose() {
					t.Logf("%s where %q after %v, part %d:\n%s\n%s", c.order, c.cond, after, i+1, read.SQL, plan)
				}
				if why := sqliteOrderFault(strings.Split(plan, "\n"), index, p.ByID); why != "" {
					t.Errorf("%s where %q after %v, part %d: %s\n%s\n%s", c.order, c.cond, after, i+1, why, read.SQL, plan)
				}
			}
		}
	}
}

// sqliteOrderFault returns why SQLite's plan of one part of a sorted page is
// not a walk of an index in its order, or "": a line that reads a table
// whole, a temporary B-tree that sorts, or for the stretch of the order's
// values (not byID) no read of index.
func sqliteOrderFault(plan []string, index string, byID bool) string {
	for _, line := range plan {
		line = strings.TrimLeft(line, "|`- ")
		switch {
		case strings.HasPrefix(line, "SCAN ") && !strings.Contains(line, "USING "):
			return "it reads a table whole: " + line
		case strings.Contains(line, "TEMP B-TREE"):
			return "it sorts rows: " + line
		}
	}
	if !byID && !strings.Contains(strings.Join(plan, "\n"), " "+index) {
		return "it does not read " + index
	}
	return ""
}
