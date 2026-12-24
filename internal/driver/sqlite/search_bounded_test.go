// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestSearchBoundedPagesSortOnlyWhatRemains guards the walk of a search the
// database sorts (an order of two fields) over a tenant of about 5,000
// series: every series is read once across pages of 500, and the statement
// of each later page holds the keyset condition of the rows after the last
// one served, so the rows that enter its sort are only those not served yet:
// the count of rows its condition keeps falls by a page at each page.
func TestSearchBoundedPagesSortOnlyWhatRemains(t *testing.T) {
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
	fillCatalog(t, db, 167)
	for _, stmt := range []string{
		`INSERT INTO series_search (series_id, source_uid, modality, modality_folded, slice_thickness, series_description,
		   series_description_folded)
		 SELECT id, '1.2.' || id, modality, lower(modality), CASE WHEN id % 7 = 0 THEN NULL ELSE (id % 9) * 0.5 END,
		   NULLIF(series_description, ''), NULLIF(description_folded, '') FROM series`,
		`ANALYZE`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	var total int
	if err := db.QueryRow(`SELECT count(*) FROM series_search`).Scan(&total); err != nil || total < 5000 {
		t.Fatalf("the tenant holds %d series (%v), want at least 5,000", total, err)
	}

	// The tenant's own search walks the order page by page.
	o, err := query.ParseOrder("SliceThickness, SeriesDescription desc")
	if err != nil {
		t.Fatal(err)
	}
	q := tenant.SearchQuery{Level: query.LevelSeries, Order: o, SortRows: 100000, Now: time.Now(), Page: master.Page{Limit: 500}}
	seen := map[string]bool{}
	pages := 0
	for {
		r, err := s.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range r.Series {
			if seen[c.ID] {
				t.Fatalf("series %s is read twice", c.ID)
			}
			seen[c.ID] = true
		}
		pages++
		if r.Next == "" {
			break
		}
		q.Page.Cursor = r.Next
	}
	if len(seen) != total || pages != (total+499)/500 {
		t.Errorf("the walk read %d series in %d pages, want %d in %d", len(seen), pages, total, (total+499)/500)
	}

	// The statement of each later page, planned and counted: the rows its
	// condition keeps are the rows not served yet.
	comp := query.Compiler{Registry: search.Registry(), Dialect: query.SQLite, Now: time.Now()}
	sq, err := comp.Compile(nil, query.LevelSeries)
	if err != nil {
		t.Fatal(err)
	}
	srt, err := search.Registry().Sort(o, query.LevelSeries, sq.Alias)
	if err != nil {
		t.Fatal(err)
	}
	first, err := sqlkit.BoundedPart(sq, srt, query.SQLite, nil)
	if err != nil {
		t.Fatal(err)
	}
	read := first.Read(sq, srt, total+1)
	rows, err := db.QueryContext(ctx, read.SQL, read.Args...)
	if err != nil {
		t.Fatal(err)
	}
	var order []sqlkit.SortPosition
	for rows.Next() {
		var id int64
		var thickness sql.NullFloat64
		var description sql.NullString
		if err := rows.Scan(&id, &thickness, &description); err != nil {
			t.Fatal(err)
		}
		p := sqlkit.SortPosition{ID: id, Values: []any{nil, nil}}
		if thickness.Valid {
			p.Values[0] = thickness.Float64
		}
		if description.Valid {
			p.Values[1] = description.String
		}
		order = append(order, p)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	_ = rows.Close()
	if len(order) != total {
		t.Fatalf("the order holds %d rows, want %d", len(order), total)
	}
	for _, served := range []int{500, 2500, 4500} {
		after := order[served-1]
		part, err := sqlkit.BoundedPart(sq, srt, query.SQLite, &after)
		if err != nil {
			t.Fatal(err)
		}
		var kept int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+sq.From+" WHERE "+part.Where, part.Args...).Scan(&kept); err != nil {
			t.Fatal(err)
		}
		if kept != total-served {
			t.Errorf("after %d rows the page's condition keeps %d rows for its sort, want the %d not served yet", served, kept, total-served)
		}
	}
}
