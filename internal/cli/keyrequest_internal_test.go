// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestNextPoll guards the polling rule of a key request: never faster than the
// five seconds the contract allows, and five seconds slower each time the
// server says to slow down (RFC 8628 3.5).
func TestNextPoll(t *testing.T) {
	for _, c := range []struct {
		in   time.Duration
		slow bool
		want time.Duration
	}{
		{0, false, 5 * time.Second},
		{time.Second, false, 5 * time.Second},
		{5 * time.Second, false, 5 * time.Second},
		{5 * time.Second, true, 10 * time.Second},
		{10 * time.Second, true, 15 * time.Second},
		{0, true, 10 * time.Second},
	} {
		if got := nextPoll(c.in, c.slow); got != c.want {
			t.Errorf("nextPoll(%v, %v) = %v, want %v", c.in, c.slow, got, c.want)
		}
	}
}

// TestSlowedDown guards the reading of the server's "slow_down": only the
// resource-exhausted answer whose message begins with it, not any other bound.
func TestSlowedDown(t *testing.T) {
	if !slowedDown(fault.New(fault.Exhausted, "slow_down: ask again in 5 seconds")) {
		t.Errorf("slow_down is not recognized")
	}
	for _, err := range []error{
		fault.New(fault.Exhausted, "too many requests from this address"),
		fault.New(fault.Invalid, "slow_down"),
		fault.New(fault.Unavailable, "slow_down"),
	} {
		if slowedDown(err) {
			t.Errorf("%v taken for slow_down", err)
		}
	}
}

// TestClaimCleansAndClips guards what an approver reads of the asker's words:
// control characters are replaced, and a long text is cut with its end marked,
// by characters, so no letter is cut in half.
func TestClaimCleansAndClips(t *testing.T) {
	if got := claim("\x1b[31mred\nline", 40); strings.ContainsAny(got, "\x1b\n") {
		t.Errorf("claim left control characters: %q", got)
	}
	got := claim(strings.Repeat("é", 50), 10)
	if want := strings.Repeat("é", 9) + "..."; got != want {
		t.Errorf("claim clipped to %q, want %q", got, want)
	}
	if got := claim("short", 10); got != "short" {
		t.Errorf("claim changed a short text: %q", got)
	}
}

// TestRequestContextName guards the name a request's context gets from the
// server's host when --context is not given: a valid context name, or the
// plain default when the host cannot make one.
func TestRequestContextName(t *testing.T) {
	for server, want := range map[string]string{
		"https://nopacs.example.org:8443": "nopacs.example.org",
		"http://127.0.0.1:8080":           "127.0.0.1",
		"https://[::1]:8443":              "nopacs",
		"not a url":                       "nopacs",
	} {
		if got := requestContextName(server); got != want {
			t.Errorf("requestContextName(%q) = %q, want %q", server, got, want)
		}
	}
}
