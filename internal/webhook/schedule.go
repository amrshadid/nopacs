// SPDX-License-Identifier: Apache-2.0

package webhook

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Schedule is when each attempt at one event is made, measured from the
// failure of the attempt before it: the Standard Webhooks schedule
// (standardwebhooks.com, "Retry schedule", the same in its specification):
// at once, then 5 seconds, 5 minutes, 30
// minutes, 2, 5, 10, 14, 20 and 24 hours, about 75 hours in all. An attempt
// that fails with every entry spent pauses the webhook; nothing is dropped.
var Schedule = []time.Duration{
	0,
	5 * time.Second,
	5 * time.Minute,
	30 * time.Minute,
	2 * time.Hour,
	5 * time.Hour,
	10 * time.Hour,
	14 * time.Hour,
	20 * time.Hour,
	24 * time.Hour,
}

// The bounds of a wait between attempts.
const (
	// Jitter is the share by which each wait is moved either way at
	// random, so many webhooks that failed together do not all try again
	// at one moment.
	Jitter = 0.2
	// MaxRetryAfter is the longest Retry-After an endpoint is taken at its
	// word for (RFC 9110 10.2.3); a longer one waits this long.
	MaxRetryAfter = 24 * time.Hour
)

// counted reports whether an answer of status code counts toward the
// schedule: 429 Too Many Requests, 502 Bad Gateway and 504 Gateway Timeout
// say the endpoint, or what stands before it, is busy or restarting, not
// that it refuses, so the Standard Webhooks retries them without
// pausing ("Throttling").
func counted(code int) bool {
	return code != http.StatusTooManyRequests && code != http.StatusBadGateway && code != http.StatusGatewayTimeout
}

// wait returns how long to wait after a failed attempt: after attempts
// counted failures, the schedule's entry for the next attempt; for a
// failure that does not count, the entry after failures in a row, so a busy
// endpoint is tried less and less often and never more than once in
// MaxRetryAfter's span, as the schedule's last entry. jitter is a number in
// [0, 1), drawn at random, which moves the entry by up to Jitter either
// way. retryAfter, when positive and bounded by MaxRetryAfter, replaces the
// entry for a failure that does not count (the endpoint says when it is
// ready again), and only lengthens it for a counted one: the schedule
// bounds how fast ten attempts are spent, so an endpoint answering 503 with
// a short Retry-After cannot pause its webhook within seconds.
func wait(attempts int, failures int64, isCounted bool, retryAfter time.Duration, jitter float64) time.Duration {
	i := attempts
	if !isCounted {
		i = int(min(failures, int64(len(Schedule)-1)))
	}
	i = max(1, min(i, len(Schedule)-1))
	d := time.Duration(float64(Schedule[i]) * (1 - Jitter + 2*Jitter*jitter))
	if retryAfter <= 0 {
		return d
	}
	retryAfter = min(retryAfter, MaxRetryAfter)
	if !isCounted {
		return retryAfter
	}
	return max(d, retryAfter)
}

// spent reports whether attempts counted failures have spent the schedule.
func spent(attempts int) bool { return attempts >= len(Schedule) }

// retryAfter reads a Retry-After header (RFC 9110 10.2.3): a number of
// seconds, or an HTTP date, measured from now; 0 for none, one in the past,
// or one that is neither.
func retryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil {
		if n <= 0 {
			return 0
		}
		return time.Duration(min(n, int64(MaxRetryAfter/time.Second))) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}
