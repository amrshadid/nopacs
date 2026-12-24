// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestDefaceResentHeadIsADuplicate guards a head series archived defaced
// and sent again whole in another transfer syntax (Implicit VR Little
// Endian, so no checksum matches): each file is compared with its archived
// copy after its images are defaced as the archive step defaced them, and
// is a duplicate, nothing held and nothing archived twice. Without it the
// re-sent images keep their face, differ from the defaced copies, and are
// held as different files.
func TestDefaceResentHeadIsADuplicate(t *testing.T) {
	e := newEnv(t, envOptions{deface: tenant.DefaceOn})
	spec := testkit.DefaultHead()
	e.sendAll(headFiles(t, spec))
	e.settle(1)
	if got, err := e.store.SeriesDefacing(e.ctx, spec.SeriesUID); err != nil || got == nil || !got.Defaced {
		t.Fatalf("the series' defacing: %+v, %v", got, err)
	}
	e.clock.Advance(time.Hour)
	e.sendAll(headFilesIn(t, spec, implicitLittle))
	rs := e.settle(2)
	if held := e.heldNow(); len(held) != 0 {
		t.Fatalf("%d re-sent files held, the first %s %v; want them duplicates", len(held), held[0].Reason, held[0].Details)
	}
	var second tenant.Reception
	for _, r := range rs {
		if r.Arrival == 2 {
			second = r
		}
	}
	if second.Counts.FilesDuplicate != int64(spec.Slices) || second.Counts.FilesArchived != 0 {
		t.Fatalf("the re-sent reception counts %+v, want %d duplicates and none archived", second.Counts, spec.Slices)
	}
	if n := len(e.archivedFiles()); n != spec.Slices {
		t.Fatalf("%d files archived, want %d", n, spec.Slices)
	}
}
