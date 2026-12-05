// SPDX-License-Identifier: Apache-2.0

package testkit

import (
	"runtime"
	"runtime/metrics"
	"sync"
	"sync/atomic"
	"time"
)

// HeapPeak samples the live heap every 2 ms until stop is called, and stop
// returns the highest it saw: the bound a test of memory compares with.
//
// The live heap is what the collector's last cycle found still reachable
// (/gc/heap/live:bytes), not what is allocated (MemStats.HeapAlloc): the
// latter also counts garbage not collected yet, up to about twice the live
// heap under the default collector setting, so a guard read it as growth
// whenever a run happened to sample just before a cycle. Memory a test's
// subject holds is reachable, and a heap that grows past the collector's
// target starts a cycle that sees it. stop runs one last cycle, so what is
// still held at the end counts too.
func HeapPeak() (stop func() uint64) {
	var peak atomic.Uint64
	sample := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	read := func() {
		metrics.Read(sample)
		if v := sample[0].Value.Uint64(); v > peak.Load() {
			peak.Store(v)
		}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			read()
			select {
			case <-done:
				return
			case <-time.After(2 * time.Millisecond):
			}
		}
	})
	return func() uint64 {
		close(done)
		wg.Wait()
		runtime.GC()
		read()
		return peak.Load()
	}
}
