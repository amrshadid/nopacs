// SPDX-License-Identifier: Apache-2.0

package postgres

import (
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
// the attribute's number: the statements of a first page, a later page and
// a count, run (EXPLAIN ANALYZE) on an analyzed tenant of 30,000 series
// whose values table holds 240,000 rows of eight numbers, name the index
// and hold no Seq Scan that ran (with a masked key's restriction, and for a
// prefix, a read of a catalog table whole is logged only, a read of the
// values table whole still failing). It also guards the answer: each
// search, paged, returns the rows the catalog's own statement returns.
func TestSearchExtraPlans(t *testing.T) {
	if testing.Short() {
		t.Skip("tens of thousands of rows: skipped under -short")
	}
	address := newSchema(t)
	p := openTenantAt(t, address, "extraplans")
	extras := testkit.AddSearchExtras(t, p)
	conn := admin(t, address)
	fillCatalog(t, conn, 1000)
	mustExec(t, conn,
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`)
	mustExec(t, conn, testkit.SearchExtraFill...)
	mustExec(t, conn, `ANALYZE`)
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
			comp := query.Compiler{Registry: reg, Dialect: query.Postgres, Now: time.Now()}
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
				plan := planOf(t, connQuerier{conn}, false, text, sq.Args...)
				if testing.Verbose() {
					t.Logf("%s at %s (masked %v):\n%s\n%s", c.Cond, c.Level, hide, text, plan)
				}
				fail := t.Errorf
				if hide || strings.Contains(c.Cond, "prefix") {
					// For a prefix, read through the index as a range, Postgres
					// hashes the series' search table (two hundred pages at
					// 30,000 series) against the values found rather than
					// probe it once a value: logged, while a read of the
					// values table whole still fails.
					fail = t.Logf
				}
				if l := searchSeqFault(plan); strings.Contains(l, search.ExtraTable+" ") {
					t.Errorf("%s at %s (masked %v) reads the values table whole: %s\n%s\n%s", c.Cond, c.Level, hide, l, text, plan)
				} else if l != "" {
					fail("%s at %s (masked %v) reads a table whole: %s\n%s\n%s", c.Cond, c.Level, hide, l, text, plan)
				}
				if !strings.Contains(plan, c.Index) {
					t.Errorf("%s at %s (masked %v) is not served by %s:\n%s", c.Cond, c.Level, hide, c.Index, plan)
				}
			}
		}
		want := catalogRefs(t, conn, c.Want)
		if len(want) == 0 {
			t.Fatalf("%q: the catalog holds no row it keeps; it proves nothing", c.Cond)
		}
		if got := searchRefs(t, p, n, c.Level, 500); !slices.Equal(got, want) {
			t.Errorf("%q at %s: the search answers %d rows, the catalog %d", c.Cond, c.Level, len(got), len(want))
		}
	}
}
