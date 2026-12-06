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

// TestSearchHasPlans guards that a search whose "has" or "every" reaches a
// patient or a study above the rows listed reads no table whole: the
// statements of a first page, a later page and a count, as the search
// sends them, run (EXPLAIN ANALYZE) on an analyzed tenant of 30,000 series,
// hold no Seq Scan that ran (with a masked key's restriction the plans are
// logged only). Postgres reaches the parents through the series' view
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
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded) SELECT id, '1.2.' || id, modality, lower(modality) FROM series`,
		`ANALYZE`)
	for _, c := range testkit.SearchHasCases {
		n, err := query.Parse(c.Cond)
		if err != nil {
			t.Fatal(err)
		}
		for _, hide := range []bool{false, true} {
			comp := query.Compiler{Registry: search.Registry(), Dialect: query.Postgres, Now: time.Now()}
			if hide {
				comp.Restrict = sqlkit.Hidden
			}
			sq, err := comp.Compile(n, c.Level)
			if err != nil {
				t.Fatal(err)
			}
			reg, _ := search.Registry().Table(c.Level)
			key := sq.Alias + "." + reg.Key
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
				if hide {
					// The restriction's anti-join on the catalog's
					// as_received is hashed from a read of the table
					// whole at this size, whatever the condition: logged,
					// not failed.
					fail = t.Logf
				}
				if l := searchSeqFault(plan); l != "" {
					fail("%s at %s (masked %v) reads a table whole: %s\n%s\n%s", c.Cond, c.Level, hide, l, text, plan)
				}
			}
		}
		want := catalogRefs(t, conn, c.Want)
		if len(want) == 0 {
			t.Fatalf("%q: the catalog holds no row it keeps; it proves nothing", c.Cond)
		}
		if got := searchRefs(t, p, n, c.Level, 7); !slices.Equal(got, want) {
			t.Errorf("%q at %s: the search answers %v, the catalog %v", c.Cond, c.Level, got, want)
		}
	}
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
		if r.Next == "" {
			return out
		}
		q.Page.Cursor = r.Next
	}
	tb.Fatal("the search pages on without an end")
	return nil
}
