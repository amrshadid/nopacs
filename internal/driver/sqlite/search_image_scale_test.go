// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/query"
	"github.com/amrshadid/nopacs/internal/search"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// imageSeriesSize is how many instances each series of the image-level
// measure holds: a CT or MR series of the size a research archive's median
// series has.
const imageSeriesSize = 100

// imagePage is the rows one search of the image level reads at a time, the
// page a C-FIND's search of a series' images uses.
const imagePage = 200

// TestScaleImageValues measures what an image-level C-FIND costs that names
// a key held by the instance search table: the finder reads each series'
// rows with one search of instances by Series Instance UID, a page of 200 at
// a time, and ends the query past ten times qr.max-matches rows read. On a
// synthetic tenant of NOPACS_SCALE_INSTANCES instances in series of 100, each
// with the row a search table holds, it times that one search for every
// series (median, 99th percentile, longest), the whole sweep of every series,
// and the rows read a second, so the cost of the read the bound allows is
// known at the default qr.max-matches. It is skipped unless
// NOPACS_SCALE_INSTANCES is set.
func TestScaleImageValues(t *testing.T) {
	n := testkit.ScaleInstances(t)
	skipScale(t)
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "tenant.db")
	s, err := OpenTenant(ctx, path, "scale")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	sum := testkit.NewSummary(t, fmt.Sprintf("Image-level values on SQLite, %d instances in series of %d", n, imageSeriesSize))
	if err := s.setBulkWrites(ctx, true, 1024); err != nil {
		t.Fatal(err)
	}
	began := time.Now()
	g, err := testkit.GenerateTenant(ctx, s, testkit.TenantShape{Instances: n, SeriesInstances: imageSeriesSize, SearchRows: true, Seed: 1,
		Profiles: scaleProfiles(t), Workers: 4})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setBulkWrites(ctx, false, 0); err != nil {
		t.Fatal(err)
	}
	sum.Add("build", fmt.Sprintf("%d instances in %d series in %v", g.Instances, g.Series, time.Since(began).Round(time.Second)))
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}
	rows, err := db.QueryContext(ctx, `SELECT series_uid FROM series ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var uids []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			t.Fatal(err)
		}
		uids = append(uids, u)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}

	// One series' images, as the finder reads them (readImageValues).
	const tagSeriesInstanceUID = 0x0020000E
	read := func(uid string) int {
		t.Helper()
		cond, _, ok := search.KeyCondition(query.LevelInstance, tagSeriesInstanceUID,
			&query.Leaf{Op: query.OpEqual, Values: []query.Value{{Kind: query.KindText, Text: uid}}})
		if !ok {
			t.Fatal("the series' key has no condition")
		}
		sq := tenant.SearchQuery{Level: query.LevelInstance, Condition: cond, Now: time.Now(), Fields: []string{"AcquisitionNumber", "ImageType"},
			Page: master.Page{Limit: imagePage}}
		got := 0
		for {
			res, err := s.Search(ctx, sq)
			if err != nil {
				t.Fatal(err)
			}
			got += len(res.Instances)
			if res.Next == "" {
				return got
			}
			sq.Page.Cursor = res.Next
		}
	}
	times := make([]time.Duration, 0, len(uids))
	total := 0
	sweep := time.Now()
	for _, u := range uids {
		began := time.Now()
		total += read(u)
		times = append(times, time.Since(began))
	}
	whole := time.Since(sweep)
	slices.Sort(times)
	at := func(q float64) time.Duration { return times[min(len(times)-1, int(q*float64(len(times))))] }
	sum.Add("one series' rows read", fmt.Sprintf("median %v, p99 %v, longest %v over %d series (%d rows)", at(0.5).Round(time.Microsecond),
		at(0.99).Round(time.Microsecond), times[len(times)-1].Round(time.Microsecond), len(uids), total))
	sum.Add("every series swept", fmt.Sprintf("%v for %d rows (%.0f rows/s)", whole.Round(time.Millisecond), total, float64(total)/whole.Seconds()))
	// The most one C-FIND may read at the default qr.max-matches of 10000.
	const bound = 10 * 10000
	sum.Add("the bound at the default qr.max-matches", fmt.Sprintf("%d rows, about %v at this rate", bound,
		(time.Duration(float64(bound)/float64(total)*float64(whole))).Round(time.Millisecond)))
	if total != int(g.Instances) {
		t.Errorf("the sweep read %d rows, want the %d instances built", total, g.Instances)
	}
}
