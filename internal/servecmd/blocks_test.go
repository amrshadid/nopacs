// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/servecmd"
)

// TestBlocksAreTheFrontStepsOwn guards the wiring serve builds between the
// front step and the API: an address the front step blocks for bad keys is
// the block ListBlocks answers, and LiftBlock lifts it from the tables the
// front step counts in, so a lift is not one of tables nothing reads. The
// installation is opened as serve opens it and its handler is called
// directly, with no listener.
func TestBlocksAreTheFrontStepsOwn(t *testing.T) {
	dir := shortDir(t)
	if _, err := run(t, nil, "init", "--data-dir", dir); err != nil {
		t.Fatal(err)
	}
	// Opened with a context the stop ends, as serve's: t.Context is
	// canceled before the cleanups run, so what open started on it would
	// begin to end before the stop it is the stop's to order.
	h, admin, stop, err := servecmd.OpenedHandler(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stop(); err != nil {
			// A part that does not close in time is abandoned and still
			// running here: every goroutine's stack says where it waits,
			// a statement still in use or the database file's own close.
			buf := make([]byte, 4<<20)
			t.Errorf("%v\nthe goroutines as the stop ends:\n%s", err, buf[:runtime.Stack(buf, true)])
		}
	})
	send := func(path, from, key, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		r.RemoteAddr = from + ":40000"
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	const bad, other = "203.0.113.7", "198.51.100.2"
	// Twice access.failure-limit (10 by default) at once: the refusals past
	// the limit are each held a second, together.
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if w := send(nopacsv1connect.AccessServiceWhoAmIProcedure, bad, "nopacs_nope_nope", "{}"); w.Code != http.StatusUnauthorized {
				t.Errorf("a bad key: %d %s", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	list := func() []map[string]any {
		t.Helper()
		w := send(nopacsv1connect.AccessServiceListBlocksProcedure, other, admin, "{}")
		if w.Code != http.StatusOK {
			t.Fatalf("ListBlocks: %d %s", w.Code, w.Body)
		}
		var res struct {
			Blocks []map[string]any `json:"blocks"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res.Blocks
	}
	if got := list(); len(got) != 1 || got[0]["address"] != bad || got[0]["kind"] != "BLOCK_KIND_ADDRESS" {
		t.Fatalf("ListBlocks answered %v; want the address the front step blocked", got)
	}
	if w := send(nopacsv1connect.AccessServiceLiftBlockProcedure, other, admin, `{"address":"`+bad+`"}`); w.Code != http.StatusOK {
		t.Fatalf("LiftBlock: %d %s", w.Code, w.Body)
	}
	// The front step's own table no longer holds it: one more bad key from
	// the address is refused for itself, and starts no block.
	if w := send(nopacsv1connect.AccessServiceWhoAmIProcedure, bad, "nopacs_nope_nope", "{}"); w.Code != http.StatusUnauthorized {
		t.Errorf("a bad key after the lift: %d", w.Code)
	}
	if got := list(); len(got) != 0 {
		t.Errorf("blocks after the lift: %v; want none", got)
	}
}
