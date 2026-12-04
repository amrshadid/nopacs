// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/rebuild"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestRebuildCountsOnlyDeletesNoRowConfirms guards that a rebuild reading
// each record as its row says counts a delete unresolved only when the
// database holds no row for it: two committed deletes the engine made are
// confirmed by their rows, and a third record that no row answers is the one
// unresolved delete, all three hiding their series.
func TestRebuildCountsOnlyDeletesNoRowConfirms(t *testing.T) {
	onBoth(t, testRebuildCountsOnlyDeletesNoRowConfirms)
}

func testRebuildCountsOnlyDeletesNoRowConfirms(t *testing.T, pg bool) {
	countUnresolvedDeletes(t, pg, false)
}

// TestRebuildCountsAnAdoptedDeleteUnresolved guards a restore's rebuild: a
// restore adopts every record from a storage before the rebuild reads them,
// and the row it makes (unresolved, the record's own word) confirms no
// delete, so the record no database row of its own answers stays counted
// unresolved.
func TestRebuildCountsAnAdoptedDeleteUnresolved(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) { countUnresolvedDeletes(t, pg, true) })
}

// countUnresolvedDeletes makes two deletes the engine confirms by their rows
// and a third record no row answers, adopts that one into a row of its own
// when adopt is set, runs a compare rebuild, and checks that exactly the
// third is counted unresolved.
func countUnresolvedDeletes(t *testing.T, pg, adopt bool) {
	r := newRig(t, pg)
	r.archive(crashFiles...)
	e := r.engine()
	seriesList := r.seriesList()
	if len(seriesList) < 3 {
		t.Fatalf("the corpus gives %d series, want three", len(seriesList))
	}
	var made []record.Correction
	for _, s := range seriesList[:2] {
		c, err := r.deleteNow(e, tenant.CorrectionTarget{Patient: s.PatientLabel, Study: s.StudyLabel, Series: s.Label})
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, r.correctionRecord(c.ID))
	}
	// A record no row answers: the first delete's, under another id, as one
	// whose row was lost with its database.
	orphan := made[0]
	orphan.ID = "01j00000000000000000000fff"
	b, err := record.EncodeCorrection(orphan, rigTenantID, r.keys)
	if err != nil {
		t.Fatal(err)
	}
	key, err := orphan.Key()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.storage.Put(r.ctx, key, bytes.NewReader(b)); err != nil {
		t.Fatal(err)
	}
	if adopt {
		rs, ok := r.p.(tenant.Restoring)
		if !ok {
			t.Fatal("the tenant's database cannot adopt a record")
		}
		if _, err := rs.AdoptCorrection(r.ctx, orphan, "main", time.Now()); err != nil {
			t.Fatal(err)
		}
		if row, err := r.p.Correction(r.ctx, orphan.ID); err != nil || !row.Unresolved {
			t.Fatalf("the adopted row: %+v, %v; want unresolved", row, err)
		}
	}
	j, err := r.p.CreateJob(r.ctx, tenant.NewJob{ID: fmt.Sprintf("job%08d", r.seq.Add(1)), Kind: tenant.JobRebuild,
		Rebuild: &tenant.RebuildJob{Mode: tenant.RebuildCompare, Scratch: r.scratch()}, Created: time.Now()}, r.audit(), nil)
	if err != nil {
		t.Fatal(err)
	}
	r.runRebuildWith(t, j, r.storage, nil, rebuild.ByRow)
	tallies, err := r.p.JobTallies(r.ctx, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]int64{}
	for _, x := range tallies {
		by[x.Key] = x.Count
	}
	if by[tenant.TallyUnresolvedCorrection] != 1 || by[tenant.TallyLeftOutDeleted] != 2 {
		t.Fatalf("the tallies are %v, want one delete unresolved (the one no row confirms) and two series left out", by)
	}
}
