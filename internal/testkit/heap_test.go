// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"runtime"
	"testing"
)

// TestHeapPeakCountsWhatIsHeldNotGarbage guards the measure every memory
// test of the archive compares with: 64 MiB held while it samples raise the
// peak by at least that, and 512 MiB allocated and let go 1 MiB at a time,
// none of it held, raise it by far less, though the allocated heap passes
// many MiB of garbage between cycles.
func TestHeapPeakCountsWhatIsHeldNotGarbage(t *testing.T) {
	runtime.GC()
	stop := HeapPeak()
	base := stop()

	stop = HeapPeak()
	held := make([][]byte, 64)
	for i := range held {
		held[i] = make([]byte, 1<<20)
		held[i][0] = 1
	}
	peak := stop()
	runtime.KeepAlive(held)
	if peak < base+60<<20 {
		t.Errorf("64 MiB held raised the peak from %d to %d bytes; want at least 60 MiB more", base, peak)
	}
	runtime.GC()

	stop = HeapPeak()
	base = stop()
	stop = HeapPeak()
	var sink byte
	for range 512 {
		b := make([]byte, 1<<20)
		b[len(b)-1] = 1
		sink += b[len(b)-1]
	}
	peak = stop()
	if sink != 0 && peak > base+32<<20 {
		t.Errorf("512 MiB of garbage, none held, raised the peak from %d to %d bytes; want under 32 MiB more", base, peak)
	}
}
