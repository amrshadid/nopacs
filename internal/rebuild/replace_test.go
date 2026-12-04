// SPDX-License-Identifier: Apache-2.0

package rebuild

import (
	"database/sql"
	"sync/atomic"
	"testing"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// sqliteSeriesIDs answers each series' integer id in the SQLite file at path,
// by Series Instance UID.
func sqliteSeriesIDs(t *testing.T, path string) map[string]int64 {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT series_uid, id FROM series`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]int64{}
	for rows.Next() {
		var s string
		var id int64
		if err := rows.Scan(&s, &id); err != nil {
			t.Fatal(err)
		}
		out[s] = id
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestRebuildReplaceNeverReusesAnID guards the ids of a replace on SQLite:
// with the series of the largest id hidden by a committed delete and another
// series missing from the catalog in use, the replace removes the first and
// adds the second, and the series added takes an id no series ever had, never
// the removed one's, which a send job's or a retry's rows may still name.
func TestRebuildReplaceNeverReusesAnID(t *testing.T) {
	r := newRig(t, false)
	r.archive(studyFiles...)
	ids := sqliteSeriesIDs(t, r.dbPath)
	var highest, lowest string
	var top int64
	for s, id := range ids {
		if highest == "" || id > ids[highest] {
			highest = s
		}
		if lowest == "" || id < ids[lowest] {
			lowest = s
		}
		top = max(top, id)
	}
	for _, p := range r.seriesPaths() {
		sc, err := r.p.CatalogSeries(r.ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if sc.SeriesUID == highest {
			r.putRecord(r.recordOf("01j00000000000000000000001", p, record.LevelSeries, record.StateCommitted, nil))
		}
	}
	gone := itoa(ids[lowest])
	sqliteExec(t, r.dbPath, "DELETE FROM instances WHERE series_id = "+gone, "DELETE FROM reception_series WHERE series_id = "+gone,
		"DELETE FROM series WHERE id = "+gone)
	var writes atomic.Int64
	j, tallies := r.run(r.config(&writes), tenant.RebuildReplace)
	if j.State != tenant.JobPartial || tallies[tenant.TallyActivated] != 1 {
		t.Fatalf("the replace ended %+v with %v", j, tallies)
	}
	after := sqliteSeriesIDs(t, r.dbPath)
	if _, there := after[highest]; there {
		t.Errorf("the series the delete hides is still in the catalog")
	}
	if got := after[lowest]; got <= top {
		t.Errorf("the series added took the id %d; ids up to %d were given before (the removed series' was %d)", got, top, ids[highest])
	}
}

// itoa writes n in decimal.
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

// catalogExec runs statements on the rig's tenant database.
func (r *rig) catalogExec(stmts ...string) {
	r.t.Helper()
	if r.address != "" {
		testkit.PostgresExec(r.t, r.address, stmts...)
		return
	}
	sqliteExec(r.t, r.dbPath, stmts...)
}

// TestRebuildReplaceTradesLabels guards a replace over a catalog in use
// whose two series of one study hold each other's labels, as the storage
// does not: the activation, which keeps each row's id and changes its
// label in place, meets no unique index of labels between its writes, so
// it activates on its first attempt and the catalog is the storage's
// again.
func TestRebuildReplaceTradesLabels(t *testing.T) {
	drivers(t, func(t *testing.T, postgres bool) {
		r := newRig(t, postgres)
		r.archive(studyFiles...)
		want := r.catalogText()
		var a, b tenant.CatalogSeries
		paths := r.seriesPaths()
		for i, p := range paths {
			for _, q := range paths[i+1:] {
				if p.Patient == q.Patient && p.Study == q.Study && a.SeriesUID == "" {
					var err error
					if a, err = r.p.CatalogSeries(r.ctx, p); err != nil {
						t.Fatal(err)
					}
					if b, err = r.p.CatalogSeries(r.ctx, q); err != nil {
						t.Fatal(err)
					}
				}
			}
		}
		if a.SeriesUID == "" {
			t.Fatal("the corpus has no study of two series")
		}
		set := func(seriesUID, to string) string {
			return "UPDATE series SET label = '" + to + "', folded = lower('" + to + "') WHERE series_uid = '" + seriesUID + "'"
		}
		r.catalogExec(set(a.SeriesUID, "swapping"), set(b.SeriesUID, a.Label), set(a.SeriesUID, b.Label))
		var writes atomic.Int64
		j, tallies := r.run(r.config(&writes), tenant.RebuildReplace)
		if j.State != tenant.JobDone || tallies[tenant.TallyActivated] != 1 {
			t.Fatalf("the replace over labels traded ended %+v with %v", j, tallies)
		}
		if w, err := r.p.Work(r.ctx, tenantUnit(j.ID)); err != nil || w.Attempt != 1 {
			t.Errorf("the replace took %d attempts (%v), want 1", w.Attempt, err)
		}
		if got := r.catalogText(); got != want {
			t.Errorf("the catalog after the replace is not the storage's:\n%s\nwant\n%s", got, want)
		}
	})
}
