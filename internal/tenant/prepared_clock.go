// SPDX-License-Identifier: Apache-2.0

package tenant

import "time"

// PreparedNow returns the time the expiry of a prepared record is compared
// with for now, and whether a record may end by it. A clock that jumped
// forward would end every record at once and give its files the naming rule's
// labels, so while retention is paused for the clock, or the clock reads more
// than the step allowed past the last time it was trusted, whether or not
// retention has looked at it yet, no record ends, and one is matched to its
// files as it was at that last time. Before retention's first check there is
// nothing to compare the clock with: records are matched by it, and none ends.
func (c RetentionClock) PreparedNow(now time.Time) (at time.Time, ends bool) {
	step := c.MaxStep
	if step <= 0 {
		step = DefaultMaxClockStep
	}
	switch {
	case c.Trusted.IsZero():
		return now, false
	case c.Paused, now.Sub(c.Trusted) > step:
		return c.Trusted, false
	}
	return now, true
}
