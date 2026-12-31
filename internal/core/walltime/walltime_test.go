// SPDX-License-Identifier: Apache-2.0

package walltime

import (
	"testing"
	"time"
)

// TestClockIsReadAsItIsWritten guards the text of a time of day: HH:MM with
// two digits each, written back the same, and nothing else read as one.
func TestClockIsReadAsItIsWritten(t *testing.T) {
	for _, v := range []string{"00:00", "02:05", "19:30", "23:59"} {
		c, ok := ParseClock(v)
		if !ok || c.String() != v {
			t.Errorf("%q is read as %v, %v", v, c, ok)
		}
	}
	for _, v := range []string{"", "2:30", "24:00", "12:60", "12.30", "12:3a", "012:30"} {
		if c, ok := ParseClock(v); ok {
			t.Errorf("%q is read as %v", v, c)
		}
	}
}

// TestOnTheEndOfADay guards 24:00, the midnight that begins the next day, on
// an ordinary day and on one the clocks shorten.
func TestOnTheEndOfADay(t *testing.T) {
	paris, err := ParseZone("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	for day, want := range map[string]string{"2026-01-15": "2026-01-15T23:00:00Z", "2026-03-29": "2026-03-29T22:00:00Z"} {
		d, err := time.Parse(time.DateOnly, day)
		if err != nil {
			t.Fatal(err)
		}
		if got := On(d, Clock{Hour: 24}, paris).UTC().Format(time.RFC3339); got != want {
			t.Errorf("the end of %s: %s, want %s", day, got, want)
		}
	}
}
