// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestAnAnswerCutByItsClientIsANormalEnd guards the cause an answer cut
// after it began carries to the server's log: a write that failed because
// the client left (the request's context ended, as on an HTTP/2 stream
// reset) is a normal end, logged as no error, since a viewer cancels reads
// whenever its user moves on; the same write failing with the client still
// there, a write to a client that stopped reading, and a storage's fault
// whether or not the client left, stay failures of the server. A write that
// fails a moment before its context ends, as when a whole HTTP/2
// connection closes, is a normal end too.
func TestAnAnswerCutByItsClientIsANormalEnd(t *testing.T) {
	cut := func(ctx context.Context, err error) (cause error) {
		t.Helper()
		r := httptest.NewRequestWithContext(ctx, http.MethodGet, "/", nil)
		defer func() {
			p := recover()
			e, ok := p.(error)
			if !ok || !errors.Is(e, http.ErrAbortHandler) {
				t.Fatalf("abortAnswer panicked with %v, want an abort", p)
			}
			cause = e
		}()
		abortAnswer(r, err, "the answer ended before its last byte")
		return nil
	}
	left, leave := context.WithCancel(context.Background())
	leave()
	write := errors.New("http2: stream closed")
	stalled := fmt.Errorf("write tcp: %w", os.ErrDeadlineExceeded)
	late, leaveLate := context.WithCancel(context.Background())
	time.AfterFunc(10*time.Millisecond, leaveLate)
	storage := fault.New(fault.Unavailable, "the storage does not answer")
	for _, c := range []struct {
		what   string
		ctx    context.Context
		err    error
		normal bool
	}{
		{"a write to a client that left", left, write, true},
		{"a write that failed with the client there", context.Background(), write, false},
		{"a write that failed a moment before its connection's streams ended", late, write, true},
		{"a write to a client that stopped reading, after it left", left, stalled, false},
		{"a storage's fault after the client left", left, storage, false},
		{"a storage's fault", context.Background(), storage, false},
	} {
		got := cut(c.ctx, c.err)
		if errors.Is(got, fault.ErrStreamEnd) != c.normal {
			t.Errorf("%s: %v, a normal end %v, want %v", c.what, got, !c.normal, c.normal)
		}
		if fault.KindOf(got) != fault.Unavailable {
			t.Errorf("%s: kind %v, want unavailable", c.what, fault.KindOf(got))
		}
	}
}
