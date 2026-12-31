// SPDX-License-Identifier: Apache-2.0

package transcode

import (
	"bytes"
	"context"
	"io"
	"math"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/compress"

	"github.com/amrshadid/nopacs/internal/checkedread"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestParallelTranscodesHoldNoMoreThanTheBound guards the memory bound of
// transcoding (checkedread.Slots.TakeDecode with Whole and ConvertFile):
// sixteen goroutines each read a 12 MiB instance whole and re-encode it into
// RLE, with places for two; at no moment are more than two held, and the
// live heap, sampled every few milliseconds with a collection beforehand, never
// grows past twenty-four times an instance for each place. A conversion to
// RLE holds the stored file, the decoded samples, the coder's rows and its
// output, about nine times the instance measured, twelve under the race
// detector. The rest is room for what the collector counts too much: memory
// allocated while it marks counts as live though its transcode has ended,
// which on a slow machine once made 32 instances' worth of two places. The
// same sixteen with a place each reach 60 and more, well past the bound.
// The measured peak is logged.
func TestParallelTranscodesHoldNoMoreThanTheBound(t *testing.T) {
	const (
		size     = 12 << 20
		places   = 2
		parallel = 16
	)
	gen := testkit.NewGenerator(t, corpus(t, "MR_small.dcm"))
	r, _ := gen.File(0, size)
	file, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	slots := &checkedread.Slots{Decodes: func() (int64, int) { return 4 * size, places }}

	var held, most atomic.Int64
	var peak atomic.Uint64
	runtime.GC()
	debug.FreeOSMemory()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	stop := make(chan struct{})
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			// HeapAlloc counts the garbage of finished transcodes not yet
			// collected, which on a loaded machine (the collector slower than
			// the allocations) is several times what the transcodes hold. A
			// collection first leaves only what is held live at that moment.
			runtime.GC()
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
		}
	}()
	var wg sync.WaitGroup
	for range parallel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			give, err := slots.TakeDecode(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			n := held.Add(1)
			for {
				m := most.Load()
				if n <= m || most.CompareAndSwap(m, n) {
					break
				}
			}
			whole, err := Whole(nil, bytes.NewReader(file), int64(len(file)), 4*size)
			if err == nil {
				_, _, err = ConvertFile(whole, compress.RLELossless)
			}
			if err != nil {
				t.Error(err)
			}
			held.Add(-1)
			give()
		}()
	}
	wg.Wait()
	close(stop)
	<-sampled
	if most.Load() > places {
		t.Errorf("%d transcodes ran at once, with places for %d", most.Load(), places)
	}
	grown := int64(min(peak.Load(), math.MaxInt64)) - int64(min(base.HeapAlloc, math.MaxInt64))
	t.Logf("peak heap growth %d MiB for %d parallel transcodes of %d MiB with %d places (%.1f instances' worth)",
		grown>>20, parallel, size>>20, places, float64(grown)/float64(size))
	if limit := int64(places) * 24 * size; grown > limit {
		t.Errorf("the heap grew by %d MiB, past %d MiB, the bound for %d places", grown>>20, limit>>20, places)
	}
}
