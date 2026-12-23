// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"strconv"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestJoinSeenBoundsWhatItKeeps guards the memory the frames of reference
// of joined studies take: one reception keeps at most joinSeenSeriesMax
// series, a series already kept is still replaced when its manifest
// changes, and at most joinSeenReceptions receptions are kept, the oldest
// dropped first.
func TestJoinSeenBoundsWhatItKeeps(t *testing.T) {
	var j joinSeen
	series := func(i int, manifest byte) tenant.CatalogSeries {
		return tenant.CatalogSeries{ID: "s" + strconv.Itoa(i), ManifestSHA256: tenant.SHA256{manifest}}
	}
	for i := range joinSeenSeriesMax + 10 {
		j.keep("r", series(i, 1), "1.2."+strconv.Itoa(i))
	}
	if n := len(j.by["r"]); n != joinSeenSeriesMax {
		t.Errorf("one reception keeps %d series, want %d", n, joinSeenSeriesMax)
	}
	if _, ok := j.frame("r", series(joinSeenSeriesMax, 1)); ok {
		t.Error("a series past the bound is kept")
	}
	j.keep("r", series(0, 2), "1.9")
	if f, ok := j.frame("r", series(0, 2)); !ok || f != "1.9" {
		t.Errorf("a kept series whose manifest changed reads %q %v, want the new frame", f, ok)
	}
	if _, ok := j.frame("r", series(0, 1)); ok {
		t.Error("a series' frame under its older manifest is still kept")
	}
	for i := range joinSeenReceptions {
		j.keep("other"+strconv.Itoa(i), series(0, 1), "")
	}
	if len(j.by) != joinSeenReceptions {
		t.Errorf("%d receptions kept, want %d", len(j.by), joinSeenReceptions)
	}
	if _, ok := j.by["r"]; ok {
		t.Error("the oldest reception was not dropped past the bound")
	}
}
