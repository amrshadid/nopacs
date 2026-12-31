// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/pace"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestWADOIsReadAtTheNodesRate guards the byte rate of a DICOMweb node: a
// WADO-RS retrieve (PS3.18 10.4) of 256 KiB at 64 KiB a second takes four
// seconds, whatever the answer's size of read; two retrieves share the
// rate; a rate of 0 waits for nothing; and an echo and a query, which are not
// retrieves, are never paced.
func TestWADOIsReadAtTheNodesRate(t *testing.T) {
	const part, rate = 256 << 10, 64 << 10
	srv := qidoServer(t, 3, 100, part)
	now := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC)
	start, longest := now, time.Duration(0)
	p := pace.New(func() time.Time { return now }, func(ctx context.Context, d time.Duration) error {
		if d > 0 {
			now, longest = now.Add(d), max(longest, d)
		}
		return ctx.Err()
	})
	asked, bytesPerSecond := 0, int64(rate)
	c, err := New(Config{Node: tenant.Node{Name: "web", Type: tenant.NodeDICOMweb, Receiver: "scanner", Web: tenant.WebNode{URL: srv.URL}}.Normalize(),
		HTTP: http.DefaultClient, Pace: func(context.Context) (*pace.Pacer, int64) { asked++; return p, bytesPerSecond }})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Echo(t.Context()); err != nil {
		t.Fatal(err)
	}
	r, err := Build("", LevelStudy, nil, tenant.NodeStudyRoot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Find(t.Context(), r, 10, func(Match) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if asked != 0 || !now.Equal(start) {
		t.Errorf("an echo and a query asked for the rate %d times and waited %s", asked, now.Sub(start))
	}
	wado := func() {
		t.Helper()
		// The part is no DICOM file, so it is not landed; its bytes are read.
		if _, err := c.WADO(t.Context(), "1.2.3", 1<<20, 0, func(context.Context, Arrival) bool { return true }); err != nil {
			t.Fatal(err)
		}
	}
	wado()
	least := 4*time.Second - pace.MaxBurst
	if took := now.Sub(start); took < least || took > least+time.Second {
		t.Errorf("256 KiB at 64 KiB a second took %s, want about %s", took, least)
	}
	if longest > 1100*time.Millisecond {
		t.Errorf("one read waited %s; a retrieve sharing the rate would wait behind it", longest)
	}
	wado()
	if took := now.Sub(start); took < 2*least {
		t.Errorf("two retrieves took %s, want at least %s: they share the rate", took, 2*least)
	}
	at := now
	bytesPerSecond = 0
	if wado(); !now.Equal(at) {
		t.Errorf("with no rate a retrieve waited %s", now.Sub(at))
	}
}
