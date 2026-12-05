// SPDX-License-Identifier: Apache-2.0

//go:build unix

package main

import (
	"syscall"
	"testing"
	"time"
)

// TestTerminationCancelsTheCommandLikeAnInterrupt guards the signals the
// program turns into a canceled context: SIGTERM, as a supervisor sends it,
// cancels the call in flight as SIGINT does, so a command that keeps a partial
// result (an export written beside its name) cleans it up instead of being
// killed with it on disk.
func TestTerminationCancelsTheCommandLikeAnInterrupt(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM} {
		ctx, stop := interruptContext(t.Context())
		if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
			stop()
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			stop()
			t.Fatalf("%v did not cancel the context", sig)
		}
		stop()
	}
}
