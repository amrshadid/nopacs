// SPDX-License-Identifier: Apache-2.0

// Package retryafter reads the Retry-After header of an HTTP answer (RFC
// 9110 10.2.3), the one reading every client of NoPACs that waits on a busy
// peer uses: a webhook's delivery and an upload's STOW-RS requests.
package retryafter

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Read is how long a Retry-After value asks to wait, measured from now: a
// number of seconds, or an HTTP date (RFC 9110 5.6.7). A wait longer than
// most is most, so a peer that asks for days is waited the longest the
// caller allows rather than not at all; zero for no value, zero seconds,
// a past date, or a value that is neither (a sign, as in "+5" or "-5",
// is neither).
func Read(v string, now time.Time, most time.Duration) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" || most <= 0 {
		return 0
	}
	if digitsOnly(v) {
		// delay-seconds is 1*DIGIT (RFC 9110 10.2.3): no sign, and a
		// number past what int64 holds still asks for longer than most.
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n > int64(most/time.Second) {
			return most
		}
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return min(t.Sub(now), most)
	}
	return 0
}

// digitsOnly says whether v is one or more ASCII digits.
func digitsOnly(v string) bool {
	for i := range len(v) {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return v != ""
}
