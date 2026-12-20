// SPDX-License-Identifier: Apache-2.0

package checkedread

import (
	"context"
	"runtime"
	"sync"

	"github.com/amrshadid/nopacs/internal/core/settings"
)

// The place of a decode among the reads. A transcode (an instance decoded or
// re-encoded for a peer or a DICOMweb reader) holds the instance whole in
// memory, which a streamed read never does, so it takes a place of its own
// besides the read it is made from; the server holds at most
// settings.TranscodeMaxConcurrent of them at once, each of at most
// settings.TranscodeMaxBytes, and a transcode waits for a place instead of
// taking memory past the bound.

// decodeState is what Slots keeps of its decodes; it shares Slots' lock.
type decodeState struct {
	// held counts the places taken now.
	held int
	// wake, when set, is closed at the next release, for the transcodes
	// that wait.
	wake chan struct{}
}

// DecodeBounds returns the bounds of a transcode: the most bytes one holds,
// decoded counted, and the most the server holds at once. Slots.Decodes
// answers them; without it they are the settings' defaults, the number of
// CPUs for the count.
func (o *Slots) DecodeBounds() (maxBytes int64, concurrent int) {
	if o.Decodes != nil {
		maxBytes, concurrent = o.Decodes()
	} else {
		maxBytes, concurrent = settings.DefaultTranscodeMaxBytes, max(runtime.NumCPU(), 1)
	}
	return maxBytes, max(concurrent, 1)
}

// TakeDecode waits for a place to hold one instance decoded and returns the
// function that gives it back, or ctx's error when it ended first. A bound
// lowered below what is held takes nothing back: the places held keep
// theirs and only the next wait is longer.
func (o *Slots) TakeDecode(ctx context.Context) (func(), error) {
	for {
		_, limit := o.DecodeBounds()
		o.mu.Lock()
		if o.decode.held < limit {
			o.decode.held++
			o.mu.Unlock()
			var once sync.Once
			return func() { once.Do(o.releaseDecode) }, nil
		}
		if o.decode.wake == nil {
			o.decode.wake = make(chan struct{})
		}
		wake := o.decode.wake
		o.mu.Unlock()
		select {
		case <-wake:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// releaseDecode gives one place back and wakes the transcodes that wait.
func (o *Slots) releaseDecode() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.decode.held--
	if o.decode.wake != nil {
		close(o.decode.wake)
		o.decode.wake = nil
	}
}

// DecodesHeld is how many places are taken now.
func (o *Slots) DecodesHeld() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.decode.held
}
