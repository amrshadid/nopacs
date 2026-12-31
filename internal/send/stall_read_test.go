// SPDX-License-Identifier: Apache-2.0

package send

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestANodesAnswerThatStopsIsCut guards the read of a DICOMweb node's answer.
// One that stops in the middle of its body, its connection still open, fails
// the read a response timeout later, and not as the caller's own cancellation,
// so the retrieve asks again and does not wait for ever. One that comes slowly
// for longer than the timeout is read whole, and so is one whose reader itself
// pauses for longer.
func TestANodesAnswerThatStopsIsCut(t *testing.T) {
	const timeout, pieces = time.Second, 12
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := range pieces {
			_, _ = w.Write([]byte("piece"))
			_ = http.NewResponseController(w).Flush()
			if r.URL.Path == "/stops" && i == 1 {
				<-r.Context().Done()
				return
			}
			time.Sleep(timeout / 8)
		}
	}))
	t.Cleanup(srv.Close)
	f := newFixture(t)
	f.inst.plain = true
	s := f.start(f.config())
	hc, err := s.NodeHTTP(t.Context(), "lab", tenant.Node{Name: "peer", Type: tenant.NodeDICOMweb, Web: tenant.WebNode{URL: srv.URL},
		ConnectTimeout: 5 * time.Second, ResponseTimeout: timeout, MaxAssociations: 1})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, pause time.Duration) (int, error) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		first := make([]byte, 5)
		if _, err := io.ReadFull(resp.Body, first); err != nil {
			t.Fatal(err)
		}
		time.Sleep(pause)
		b, err := io.ReadAll(resp.Body)
		return len(first) + len(b), err
	}
	for name, pause := range map[string]time.Duration{"slow": 0, "a pause of the reader": timeout * 3 / 2} {
		if n, err := get("/slow", pause); err != nil || n != 5*pieces {
			t.Errorf("%s: read %d bytes (%v), want all %d", name, n, err, 5*pieces)
		}
	}
	ended := make(chan error, 1)
	go func() {
		n, err := get("/stops", 0)
		if n != 10 {
			t.Errorf("read %d bytes of the answer that stops, want the 10 that came", n)
		}
		ended <- err
	}()
	select {
	case err := <-ended:
		if !errors.Is(err, errAnswerStalled) || errors.Is(err, context.Canceled) {
			t.Errorf("the answer that stops ended with %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Error("the answer that stops is still read after 20 seconds")
	}
}
