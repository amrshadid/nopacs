// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"sync/atomic"
	"testing"
	"time"
)

// TestAStartReadsFilesWithNoRowAFewAtATime guards the cost of a start that
// finds many landed files with no row: each must be read whole through
// SHA-256 before it is checked, and those reads run a few at once, never
// more than recoverSums, instead of one after another; every file is still
// recorded and archived, once.
func TestAStartReadsFilesWithNoRowAFewAtATime(t *testing.T) {
	onEachDatabase(t, startReadsAFewAtATime)
}

// startReadsAFewAtATime is TestAStartReadsFilesWithNoRowAFewAtATime on one
// database.
func startReadsAFewAtATime(t *testing.T, address string) {
	const files = 200
	var inFlight, most atomic.Int64
	e := newEnv(t, envOptions{postgres: address, manual: true, hook: func(point string) {
		switch point {
		case "recover.sum":
			n := inFlight.Add(1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			// Long enough for the reads to overlap when they may.
			time.Sleep(2 * time.Millisecond)
		case "recover.summed":
			inFlight.Add(-1)
		}
	}})
	g := newGenerator(t)
	for i := range files {
		r, _ := g.File(i, 1024)
		if _, err := e.p.area.Land(e.ctx, "dimse", r, 1<<30); err != nil {
			t.Fatal(err)
		}
	}
	e.restart()
	if n := most.Load(); n < 2 || n > recoverSums {
		t.Errorf("at most %d files were read at once, want between 2 and %d", n, recoverSums)
	}
	rs := e.settle(1)
	if !done(rs[0]) || rs[0].Counts.FilesReceived != files || rs[0].Counts.FilesArchived != files {
		t.Fatalf("reception %+v, want the %d files recorded and archived", rs[0].Counts, files)
	}
}
