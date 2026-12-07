// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// benchSearchPreload is how many series a tenant holds before the write cost
// of a search table is measured: the tables a commit writes into are loaded,
// as a tenant's are.
const benchSearchPreload = 5000

// BenchmarkCommitSeriesSearch measures the catalog commit of one series of one
// instance, one transaction each, into a tenant of 5,000 series: first with
// no search row (the bare catalog commit), then with the row of all 22
// attributes. The difference of the two is the write cost of keeping the
// search table; each reports commits a second as well.
func BenchmarkCommitSeriesSearch(b *testing.B) {
	benchCommitSearch(b, benchSearchPreload, false)
}

// BenchmarkCommitSeriesSearchExtras is BenchmarkCommitSeriesSearch's commit
// with the search row into a tenant of 5,000 series that holds two extra
// search attributes (testkit.SearchExtraAttributes), the row read from a
// header holding a value of each: what keeping them adds to a commit.
func BenchmarkCommitSeriesSearchExtras(b *testing.B) {
	benchCommitSearch(b, benchSearchPreload, true)
}

// BenchmarkScaleCommitSeriesSearch is BenchmarkCommitSeriesSearch into a tenant
// of NOPACS_SCALE_INSTANCES series, the size the search is measured at. It
// is skipped unless that variable is set.
func BenchmarkScaleCommitSeriesSearch(b *testing.B) {
	benchCommitSearch(b, int(testkit.ScaleInstances(b)), false)
}

// benchCommitSearch preloads a tenant with series and runs the commit
// benchmark without and with the search row; with extras, the tenant holds
// the extra search attributes first and only the commit with the row, read
// from a header, runs.
func benchCommitSearch(b *testing.B, preload int, extras bool) {
	b.Helper()
	ctx := context.Background()
	s, err := OpenTenant(ctx, filepath.Join(b.TempDir(), "tenant.db"), "bench")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		b.Fatal(err)
	}
	if extras {
		testkit.AddSearchExtras(b, s)
	}
	profile := testkit.FileProfile{SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 524288, Modality: "MR"}
	if preload > 0 {
		// The preload is written with commits not synced and a large page
		// cache: it only makes the tenant large. The measured commits are
		// synced, as a server's are.
		if err := s.setBulkWrites(ctx, true, 1024); err != nil {
			b.Fatal(err)
		}
		if _, err := testkit.GenerateTenant(ctx, s, testkit.TenantShape{Instances: int64(preload), SeriesInstances: 1, SearchRows: true, Seed: 1,
			Profiles: []testkit.FileProfile{profile}, Workers: 4}); err != nil {
			b.Fatal(err)
		}
		if err := s.setBulkWrites(ctx, false, 0); err != nil {
			b.Fatal(err)
		}
	}
	if extras {
		b.Run("with search row and extra attributes", func(b *testing.B) { testkit.BenchCommitSeriesHeader(b, s, testkit.SearchExtraHeader, 102) })
		return
	}
	for _, c := range []struct {
		name string
		with bool
		seed uint64
	}{{"bare", false, 100}, {"with search row", true, 101}} {
		b.Run(c.name, func(b *testing.B) { testkit.BenchCommitSeries(b, s, c.with, c.seed) })
	}
}

// BenchmarkSearchRead measures a page of 100 series after a cursor, of a
// search of a tenant of 5,000 series: in the order of ids, with no condition
// and with one on Modality; then sorted by SliceThickness descending, read
// from its index (no condition) and sorted by the database (the condition on
// Modality); then sorted by series.created descending, the catalog's index
// walked through the view's join. The pages by id are what a search without
// an order costs.
func BenchmarkSearchRead(b *testing.B) {
	ctx := context.Background()
	s, err := OpenTenant(ctx, filepath.Join(b.TempDir(), "tenant.db"), "bench")
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		b.Fatal(err)
	}
	if err := s.setBulkWrites(ctx, true, 1024); err != nil {
		b.Fatal(err)
	}
	profile := testkit.FileProfile{SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: 524288, Modality: "MR"}
	if _, err := testkit.GenerateTenant(ctx, s, testkit.TenantShape{Instances: benchSearchPreload, SeriesInstances: 1, SearchRows: true, Seed: 1,
		Profiles: []testkit.FileProfile{profile}, Workers: 4}); err != nil {
		b.Fatal(err)
	}
	if err := s.setBulkWrites(ctx, false, 0); err != nil {
		b.Fatal(err)
	}
	benchSearchRead(b, s)
}

// benchSearchRead runs BenchmarkSearchRead's cases on a loaded tenant.
func benchSearchRead(b *testing.B, s tenant.Searching) {
	b.Helper()
	ctx := context.Background()
	modality, err := query.Parse(`Modality == "MR"`)
	if err != nil {
		b.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		cond  query.Node
		order string
	}{
		{"by id", nil, ""},
		{"by id where Modality", modality, ""},
		{"index order", nil, "SliceThickness desc"},
		{"sorted by the database", modality, "SliceThickness desc"},
		{"index order by series.created", nil, "series.created desc"},
	} {
		b.Run(c.name, func(b *testing.B) {
			o, err := query.ParseOrder(c.order)
			if err != nil {
				b.Fatal(err)
			}
			q := tenant.SearchQuery{Level: query.LevelSeries, Condition: c.cond, Order: o, SortRows: 100000, Now: time.Now(), Page: master.Page{Limit: 100}}
			first, err := s.Search(ctx, q)
			if err != nil || first.Next == "" {
				b.Fatalf("the first page: %v, next %q", err, first.Next)
			}
			q.Page.Cursor = first.Next
			for b.Loop() {
				if _, err := s.Search(ctx, q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
