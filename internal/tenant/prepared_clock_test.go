// SPDX-License-Identifier: Apache-2.0

package tenant_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestPreparedNow guards the time a prepared record's expiry is compared
// with: the clock's while it is within the step allowed of the last time
// trusted, that last time while the clock is paused or past the step, and no
// record ends then, nor before the first check.
func TestPreparedNow(t *testing.T) {
	trusted := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		what  string
		clock tenant.RetentionClock
		now   time.Time
		at    time.Time
		ends  bool
	}{
		{"never checked", tenant.RetentionClock{}, trusted, trusted, false},
		{"a minute on", tenant.RetentionClock{Trusted: trusted}, trusted.Add(time.Minute), trusted.Add(time.Minute), true},
		{"the step allowed exactly", tenant.RetentionClock{Trusted: trusted, MaxStep: time.Hour}, trusted.Add(time.Hour), trusted.Add(time.Hour), true},
		{"past the step", tenant.RetentionClock{Trusted: trusted, MaxStep: time.Hour}, trusted.Add(time.Hour + time.Second), trusted, false},
		{"past the step of a clock that keeps none", tenant.RetentionClock{Trusted: trusted}, trusted.Add(tenant.DefaultMaxClockStep + time.Second), trusted, false},
		{"paused", tenant.RetentionClock{Trusted: trusted, Paused: true}, trusted.Add(time.Minute), trusted, false},
		{"set back", tenant.RetentionClock{Trusted: trusted}, trusted.Add(-time.Hour), trusted.Add(-time.Hour), true},
	} {
		if at, ends := c.clock.PreparedNow(c.now); !at.Equal(c.at) || ends != c.ends {
			t.Errorf("%s: %v, ends %v; want %v, %v", c.what, at, ends, c.at, c.ends)
		}
	}
}
