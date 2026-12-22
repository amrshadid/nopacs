// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// headPaths writes the synthetic head series s lays out as Part 10 files in
// a folder of the test's and returns their paths, slice order.
func headPaths(t *testing.T, s testkit.HeadSpec) []string {
	t.Helper()
	series, err := testkit.HeadSeries(s)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := make([]string, len(series))
	for i, ds := range series {
		out[i] = filepath.Join(dir, fmt.Sprintf("slice-%03d.dcm", i))
		if err := testkit.WriteDataset(out[i], ds); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// TestRebuildReplaceKeepsTheSeriesDefacing guards what defacing did to a
// series across a catalog made again from the storage alone: a head series
// archived defaced, its catalog rows and its record of defacing removed
// from the tenant's database, reads back after a replace with the same
// record, defaced, its method and its measures, on both databases. Without
// the record in the series' metadata, or without the activation writing
// what the build read of it, the series reads as never defaced.
func TestRebuildReplaceKeepsTheSeriesDefacing(t *testing.T) {
	drivers(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres)
		r.deface = tenant.DefaceOn
		// A quiet period of two minutes of the fast clock (six seconds), so a
		// slow database between two slices does not end the reception with
		// part of the series, which would be archived as it came.
		if _, err := r.p.UpdateReceiver(r.ctx, tenant.Receiver{Name: "dimse", QuietPeriod: 2 * time.Minute, MaxOpenTime: 4 * time.Hour},
			[]tenant.ReceiverField{tenant.FieldQuietPeriod, tenant.FieldMaxOpenTime}, r.clock.Now(), r.audit(), nil); err != nil {
			t.Fatal(err)
		}
		spec := testkit.DefaultHead()
		spec.Slices = 100
		r.archive(headPaths(t, spec)...)
		before, err := r.p.SeriesDefacing(r.ctx, spec.SeriesUID)
		if err != nil || before == nil || !before.Defaced || before.VoxelsChanged == 0 {
			t.Fatalf("the series' defacing before the rebuild: %+v, %v", before, err)
		}
		r.forgetCatalog()
		if r.address != "" {
			testkit.PostgresExec(t, r.address, "DELETE FROM series_defacing")
		} else {
			sqliteExec(t, r.dbPath, "DELETE FROM series_defacing")
		}
		if got, err := r.p.SeriesDefacing(r.ctx, spec.SeriesUID); err != nil || got != nil {
			t.Fatalf("the series' defacing once removed: %+v, %v", got, err)
		}
		var writes atomic.Int64
		j, _ := r.run(r.config(&writes), tenant.RebuildReplace)
		if j.State != tenant.JobDone || j.Rebuild == nil || !j.Rebuild.Activated {
			t.Fatalf("the replace ended %+v", j)
		}
		after, err := r.p.SeriesDefacing(r.ctx, spec.SeriesUID)
		if err != nil || after == nil || *after != *before {
			t.Fatalf("the series' defacing after the rebuild is %+v (%v), want %+v", after, err, *before)
		}
	})
}
