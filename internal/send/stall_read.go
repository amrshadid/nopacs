// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"errors"
	"io"
	"net/http"
	"sync/atomic"
	"time"
)

// errAnswerStalled is an answer whose bytes stopped coming before its end. It
// is no context error, which a caller takes for its own cancellation.
var errAnswerStalled = errors.New("send: the answer stopped before its end")

// stallTransport cuts an answer whose body stops: a read of it that brings
// nothing for the timeout ends its request with errAnswerStalled. The
// transport itself bounds the wait for the headers alone, so a node that hung
// in the middle of a study held the retrieve for ever. As for a write
// (stallConn), an answer is never cut for being slow, and the time its reader
// takes between two reads, one held to a rate among them, is not counted.
type stallTransport struct {
	next    http.RoundTripper
	timeout time.Duration
}

// RoundTrip implements http.RoundTripper.
func (t stallTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(r.Context())
	resp, err := t.next.RoundTrip(r.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = &stallBody{ReadCloser: resp.Body, timeout: t.timeout, cancel: cancel}
	return resp, nil
}

// CloseIdleConnections lets the transport's idle connections go.
func (t stallTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// stallBody is an answer's body of a stallTransport. A read that waits is
// ended through its request: closing a body waits for a read of it.
type stallBody struct {
	io.ReadCloser
	timeout time.Duration
	cancel  context.CancelFunc
	stalled atomic.Bool
}

// Read reads what has come within the timeout.
func (b *stallBody) Read(p []byte) (int, error) {
	t := time.AfterFunc(b.timeout, func() {
		b.stalled.Store(true)
		b.cancel()
	})
	n, err := b.ReadCloser.Read(p)
	t.Stop()
	if err != nil && err != io.EOF && b.stalled.Load() {
		err = errAnswerStalled
	}
	return n, err
}

// Close closes the body and ends its request.
func (b *stallBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}
