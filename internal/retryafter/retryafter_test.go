// SPDX-License-Identifier: Apache-2.0

package retryafter

import (
	"net/http"
	"testing"
	"time"
)

// TestReadTakesSecondsAndDatesUpToTheMost guards the reading of Retry-After
// (RFC 9110 10.2.3): seconds and a future HTTP date are waited, each at
// most the caller's longest wait, so two days asked waits the longest and
// is never read as no wait, nor is a number past what int64 holds; a
// signed or fractional number, and anything else, is no wait.
func TestReadTakesSecondsAndDatesUpToTheMost(t *testing.T) {
	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	most := 24 * time.Hour
	for v, want := range map[string]time.Duration{
		"120": 2 * time.Minute, " 7 ": 7 * time.Second, "0": 0, "-5": 0, "soon": 0, "": 0,
		"172800": most, "999999999999": most, "99999999999999999999999": most, "+5": 0, "1.5": 0,
		now.Add(time.Hour).Format(http.TimeFormat):      time.Hour,
		now.Add(72 * time.Hour).Format(http.TimeFormat): most,
		now.Add(-time.Hour).Format(http.TimeFormat):     0,
	} {
		if got := Read(v, now, most); got != want {
			t.Errorf("Retry-After %q is %v, want %v", v, got, want)
		}
	}
	if got := Read("30", now, 0); got != 0 {
		t.Errorf("with no wait allowed, Retry-After 30 is %v", got)
	}
}
