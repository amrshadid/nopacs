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
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestSearchExtraPlans guards that a search of a tenant's extra attributes
// is served by the index of the values table its comparison needs, led by
// the attribute's number, and reads no table or index whole on SQLite: the
// statements of a first page, a later page and a count, planned (EXPLAIN
// QUERY PLAN) on an analyzed tenant of 30,000 series whose values table
// holds 240,000 rows of eight numbers, with and without a masked key's
// restriction, name the index and hold no SCAN. It also guards the answer:
// each search, paged, returns the rows the catalog's own statement returns.
// Skipped under the race detector: a plan does not change with it.
func TestSearchExtraPlans(t *testing.T) {
	if raceDetector {
		t.Skip("plans do not change under the race detector; run without it")
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tenant.db")
	s, err := OpenTenant(ctx, path, "t1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	extras := testkit.AddSearchExtras(t, s)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	fillCatalog(t, db, 1000)
	stmts := append([]string{
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`,
	}, testkit.SearchExtraFill...)
	for _, stmt := range append(stmts, `ANALYZE`) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	reg, err := search.RegistryWith(extras)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range testkit.SearchExtraPlans {
		n, err := query.Parse(c.Cond)
		if err != nil {
			t.Fatal(err)
		}
		for _, hide := range []bool{false, true} {
			comp := query.Compiler{Registry: reg, Dialect: query.SQLite, Now: time.Now()}
			if hide {
				comp.Restrict, comp.Concealed = sqlkit.Hidden, sqlkit.Concealed
			}
			sq, err := comp.Compile(n, c.Level)
			if err != nil {
				t.Fatalf("%s: %v", c.Cond, err)
			}
			table, _ := reg.Table(c.Level)
			key := sq.Alias + "." + table.Key
			for _, text := range []string{
				"SELECT " + key + " FROM " + sq.From + " WHERE " + sq.Where + " ORDER BY " + key + " LIMIT 101",
				"SELECT " + key + " FROM " + sq.From + " WHERE (" + sq.Where + ") AND " + key + " > 2500 ORDER BY " + key + " LIMIT 101",
				"SELECT count(*) FROM (SELECT 1 FROM " + sq.From + " WHERE " + sq.Where + " LIMIT 1001) AS counted",
			} {
				plan := explainSQLite(t, db, text, sq.Args...)
				if testing.Verbose() {
					t.Logf("%s at %s (masked %v):\n%s\n%s", c.Cond, c.Level, hide, text, plan)
				}
				if line := searchScanFault(plan); line != "" {
					t.Errorf("%s at %s (masked %v) reads a table whole: %s\n%s\n%s", c.Cond, c.Level, hide, line, text, plan)
				}
				if !strings.Contains(plan, c.Index) {
					t.Errorf("%s at %s (masked %v) is not served by %s:\n%s", c.Cond, c.Level, hide, c.Index, plan)
				}
			}
		}
		want := catalogRefs(t, db, c.Want)
		if len(want) == 0 {
			t.Fatalf("%q: the catalog holds no row it keeps; it proves nothing", c.Cond)
		}
		if got := searchRefs(t, s, n, c.Level, 500); !slices.Equal(got, want) {
			t.Errorf("%q at %s: the search answers %d rows, the catalog %d", c.Cond, c.Level, len(got), len(want))
		}
	}
}
