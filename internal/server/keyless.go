// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"net/http"
	"slices"
	"sync"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// keylessReadBound returns, for a keyless procedure, the option that has
// the RPC library read no message past KeylessBodyBytes. The library holds
// its bound to a message as decoded, so this bound holds whatever form the
// message comes in, even one the front step's checks did not foresee.
func keylessReadBound(spec connect.Spec) []connecthttp.Option {
	if !slices.Contains(keylessProcedures, spec.Procedure) {
		return nil
	}
	return []connecthttp.Option{connecthttp.WithReadMaxBytes(KeylessBodyBytes)}
}

// keylessFront is what the front step gives a keyless call it let through
// (serveKeyless), under keylessFrontKey: the writer the RPC library answers
// through, and what the uniform refusal needs to be written in its place.
type keylessFront struct {
	w *keylessWriter
	// wire is the protocol the request was sent in, read before the body.
	wire wire
	// http1 is whether the request came over HTTP/1, whose connection is
	// closed after a refusal.
	http1 bool
}

// keylessWriter is the response writer of a keyless call. A call its
// handler refuses as a caller without a key is answered the bytes the front
// step answers any request without a key (writeWireError), never the RPC
// library's own form of the same error, which differs from it: Connect's
// JSON adds a "debug" copy of each detail and an Accept-Encoding header,
// and lacks X-Content-Type-Options and the Content-Length of the front
// step's answer. The server keeps one answer to a caller without a key, so
// a refusal tells nothing beyond it: not which method refused, nor why.
//
// It passes every write through until takeOver writes the refusal itself;
// from then on the RPC library's header block, body and trailers go
// nowhere.
type keylessWriter struct {
	w http.ResponseWriter
	// before is the header block as it stood when the call was let
	// through, which a refusal starts from.
	before http.Header

	mu        sync.Mutex
	committed bool
	taken     bool
	// discard is the header map the RPC library writes into once the
	// refusal is written.
	discard http.Header
}

// newKeylessWriter returns the writer of a keyless call answered through w.
func newKeylessWriter(w http.ResponseWriter) *keylessWriter {
	return &keylessWriter{w: w, before: w.Header().Clone()}
}

// Header returns the header map of the answer, or one that goes nowhere
// once the refusal is written.
func (k *keylessWriter) Header() http.Header {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.taken {
		if k.discard == nil {
			k.discard = http.Header{}
		}
		return k.discard
	}
	return k.w.Header()
}

// WriteHeader writes the header block, unless the refusal was written.
func (k *keylessWriter) WriteHeader(code int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.taken {
		return
	}
	k.committed = true
	k.w.WriteHeader(code)
}

// Write writes p, or drops it once the refusal was written.
func (k *keylessWriter) Write(p []byte) (int, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.taken {
		return len(p), nil
	}
	k.committed = true
	return k.w.Write(p)
}

// FlushError flushes what was written, unless the refusal was.
func (k *keylessWriter) FlushError() error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.taken {
		return nil
	}
	k.committed = true
	return http.NewResponseController(k.w).Flush()
}

// Flush flushes what was written, unless the refusal was.
func (k *keylessWriter) Flush() { _ = k.FlushError() }

// Unwrap returns the writer underneath, for http.ResponseController.
func (k *keylessWriter) Unwrap() http.ResponseWriter { return k.w }

// takeOver writes the uniform refusal with msg in the call's protocol, as
// the front step writes it, and reports whether it did: not when anything
// of the answer was already written. The header block is the one the call
// had when it was let through, so nothing the RPC library set reaches the
// caller.
func (f *keylessFront) takeOver(ctx context.Context, msg string) bool {
	k := f.w
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.committed || k.taken {
		return false
	}
	k.taken = true
	h := k.w.Header()
	for name := range h {
		if _, ok := k.before[name]; !ok {
			delete(h, name)
		}
	}
	for name, v := range k.before {
		h[name] = v
	}
	writeWireError(k.w, f.wire, connect.CodeUnauthenticated, msg)
	if f.http1 {
		// As the front step's refusal: what is left of the body is read
		// only briefly, so the connection closes soon after the refusal
		// is written but not before the client has read it.
		lingerAfterRefusal(ctx, k.w)
	}
	return true
}
