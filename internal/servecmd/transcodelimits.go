// SPDX-License-Identifier: Apache-2.0

package servecmd

import (
	"context"
	"runtime"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/settingvalue"
)

// transcodeLimits returns the bounds of a transcode
// (checkedread.Slots.Decodes) read from the installation's settings and
// kept for readLimitsEvery. When the settings cannot be read, the last
// bounds read stay in force, or the defaults before any was read: a failure
// of the master must neither lift the bound nor refuse every transcode.
func transcodeLimits(values settingvalue.Reader, now func() time.Time) func() (int64, int) {
	var (
		mu         sync.Mutex
		read       time.Time
		maxBytes   = int64(settings.DefaultTranscodeMaxBytes)
		concurrent = max(runtime.NumCPU(), 1)
	)
	return func() (int64, int) {
		mu.Lock()
		defer mu.Unlock()
		if !read.IsZero() && now().Sub(read) < readLimitsEvery {
			return maxBytes, concurrent
		}
		ctx, cancel := context.WithTimeout(context.Background(), readLimitsTimeout)
		defer cancel()
		if n, err := values.TranscodeMaxBytes(ctx); err == nil {
			maxBytes = n
		}
		if c, err := values.TranscodeMaxConcurrent(ctx); err == nil {
			concurrent = c
		}
		read = now()
		return maxBytes, concurrent
	}
}
