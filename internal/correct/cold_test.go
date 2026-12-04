// SPDX-License-Identifier: Apache-2.0

package correct

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// recallingStore records the purge notes and the recalls asked of it; the
// rest of tenant.Corrections is never reached.
type recallingStore struct {
	tenant.Corrections
	notes []string
	asks  []tenant.RecallAsk
}

// NotePurge records the note.
func (s *recallingStore) NotePurge(_ context.Context, _, why string) error {
	s.notes = append(s.notes, why)
	return nil
}

// RequestRecalls records the ask.
func (s *recallingStore) RequestRecalls(_ context.Context, a tenant.RecallAsk) (tenant.RecallAsked, error) {
	s.asks = append(s.asks, a)
	return tenant.RecallAsked{Requested: len(a.Keys)}, nil
}

// TestAColdReadAsksForItsRecall guards a purge that meets an object held
// cold: it asks for that object's recall, the server's own (no audit entry),
// for the default days, notes why it waits, and answers the read's error so
// it is run again; any other error asks for nothing.
func TestAColdReadAsksForItsRecall(t *testing.T) {
	st := &recallingStore{}
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	e := &Engine{cfg: Config{Store: st, Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return now }}}
	c := tenant.Correction{ID: "01jd5x7k2m3n4p5q6r7s8t9v0a"}
	cold := fault.Wrap(fault.Unavailable, blob.ErrNotOnline, "held cold")
	if err := e.recallCold(context.Background(), c, "glacier", "meta/p/s/r/manifest.json", cold); !errors.Is(err, blob.ErrNotOnline) {
		t.Fatalf("recallCold answered %v, want the read's error", err)
	}
	if len(st.asks) != 1 || st.asks[0].Storage != "glacier" || len(st.asks[0].Keys) != 1 || st.asks[0].Keys[0] != "meta/p/s/r/manifest.json" ||
		st.asks[0].Days != tenant.DefaultRecallDays || st.asks[0].Audit != nil || !st.asks[0].Now.Equal(now) {
		t.Fatalf("the recalls asked are %+v, want the manifest's on glacier, the server's own", st.asks)
	}
	if len(st.notes) != 1 || st.notes[0] != reasonCold {
		t.Fatalf("the purge noted %q, want %q", st.notes, reasonCold)
	}
	other := fault.New(fault.Unavailable, "the storage does not answer")
	if err := e.recallCold(context.Background(), c, "glacier", "meta/p/s/r/metadata.json", other); !errors.Is(err, other) || len(st.asks) != 1 {
		t.Fatalf("a storage that does not answer asked a recall (%d asks, %v)", len(st.asks), err)
	}
}
