// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"net"
	"os"
	"syscall"
	"testing"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestNoConnectionTellsARefusalFromATimeout guards the two faults of a
// connection that was not made: a host that refused it (nothing accepts
// connections there) says so in its own fault and words, and a host that
// did not answer in time, or has no route, is unreachable; a person looks
// at the peer's service for the first and at the network for the second,
// so the answer must not be the same for both.
func TestNoConnectionTellsARefusalFromATimeout(t *testing.T) {
	refused := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	timedOut := &net.OpError{Op: "dial", Net: "tcp", Err: os.ErrDeadlineExceeded}
	noRoute := &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.EHOSTUNREACH)}
	for _, tc := range []struct {
		name   string
		cause  error
		fault  tenant.SenderFault
		detail string
	}{
		{"refused", refused, tenant.SenderFaultConnectionRefused, phraseRefused},
		{"timed out", timedOut, tenant.SenderFaultUnreachable, phraseUnreachable},
		{"context ended", context.DeadlineExceeded, tenant.SenderFaultUnreachable, phraseUnreachable},
		{"no route", noRoute, tenant.SenderFaultUnreachable, phraseUnreachable},
	} {
		ce := noConnection(tc.cause)
		if ce.fault != tc.fault || ce.detail != tc.detail || !ce.noConnection() {
			t.Errorf("%s: fault %q, detail %q, want %q, %q", tc.name, ce.fault, ce.detail, tc.fault, tc.detail)
		}
	}
	if phraseRefused == phraseUnreachable {
		t.Error("a refusal and a timeout share one phrase")
	}
}
