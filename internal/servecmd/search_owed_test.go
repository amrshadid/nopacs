// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"testing"
	"time"
)

// TestTheServerReadsAgainTheSearchValuesSeriesOwe guards the loop a server
// runs for each tenant: series whose search rows hold no value and that owe
// them, as a delete leaves them when a storage does not answer, are found
// again by every search that found them before, read from their files in the
// tenant's own storage, and owe nothing after.
func TestTheServerReadsAgainTheSearchValuesSeriesOwe(t *testing.T) {
	r := newWorkRig(t)
	r.accept(r.pipeline(), workStudy...)
	r.waitFor("the receptions", time.Minute, func() bool { return r.archived(1) })
	before := r.searchAnswers()
	db := r.raw()
	for _, stmt := range []string{
		`UPDATE series_search SET source_uid = '~', modality = NULL, modality_folded = NULL, manufacturer = NULL, manufacturer_folded = NULL, slice_thickness = NULL`,
		`INSERT INTO search_owed SELECT id, 0, 0, 0 FROM series`,
	} {
		if _, err := db.ExecContext(r.ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	emptied := r.searchAnswers()
	r.start()
	r.waitFor("the values owed", time.Minute, func() bool {
		n, err := r.db.SeriesOwingSearch(r.ctx)
		if err != nil {
			t.Fatal(err)
		}
		return n == 0
	})
	same := true
	for cond, want := range before {
		if got := r.searchAnswers()[cond]; got != want {
			t.Errorf("%s finds %s once the values were read again, want %s", cond, got, want)
		}
		same = same && emptied[cond] == want
	}
	if same {
		t.Error("the emptied rows answered as the full ones; the test proves nothing")
	}
}
