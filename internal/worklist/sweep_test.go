// SPDX-License-Identifier: Apache-2.0

package worklist_test

import (
	"context"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// sweepStore is the part of a tenant's database Sweep reaches; any other
// method is the embedded nil interface's and panics.
type sweepStore struct {
	tenant.Pipeline
	steps    map[string][]tenant.WorklistStep
	pages    [][]string
	asked    []tenant.SettledCursor
	arrivals []tenant.WorklistArrival
	removed  time.Time
	mpps     time.Time
}

// SettledReceptionsSince records the cursor asked from and answers the
// next page, its cursor numbered by the page.
func (s *sweepStore) SettledReceptionsSince(_ context.Context, after tenant.SettledCursor, _ int) ([]string, tenant.SettledCursor, error) {
	s.asked = append(s.asked, after)
	if len(s.pages) == 0 {
		return nil, after, nil
	}
	page := s.pages[0]
	s.pages = s.pages[1:]
	return page, tenant.SettledCursor{ID: "page" + strconv.Itoa(len(s.asked))}, nil
}

// WorklistStepsByJoin answers the steps of a join key.
func (s *sweepStore) WorklistStepsByJoin(_ context.Context, key string) ([]tenant.WorklistStep, error) {
	return s.steps[key], nil
}

// MarkWorklistArrived records the arrivals.
func (s *sweepStore) MarkWorklistArrived(_ context.Context, a []tenant.WorklistArrival, _ time.Time) error {
	s.arrivals = append(s.arrivals, a...)
	return nil
}

// RemoveWorklistSteps records when steps were removed.
func (s *sweepStore) RemoveWorklistSteps(_ context.Context, now time.Time, _ int) (int, error) {
	s.removed = now
	return 0, nil
}

// RemoveMPPS records when MPPS were removed.
func (s *sweepStore) RemoveMPPS(_ context.Context, now time.Time, _ int) (int, error) {
	s.mpps = now
	return 0, nil
}

// TestSweepJoinsArrivals guards the worklist's retention pass on a fake
// clock: it reads the receptions settled from the cursor it is given, page
// after page, and answers the cursor of the last one read; a step whose
// study a settled reception archived, under the UID a receiver that
// de-identifies archives it as or under the UID as received, is found by
// its join key and marked arrived with worklist.keep from now, one already
// arrived left alone; no other step is read, so a step scheduled far ahead
// holds nothing back; then steps and MPPS due at now are removed.
func TestSweepJoinsArrivals(t *testing.T) {
	key := []byte("tenant uid key of thirty-two b..")
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	remapped1, _ := worklist.JoinKeys(key, "2.25.1")
	_, plain2 := worklist.JoinKeys(key, "2.25.2")
	_, plain3 := worklist.JoinKeys(key, "2.25.3")
	st := &sweepStore{
		steps: map[string][]tenant.WorklistStep{
			remapped1: {{ID: "s1"}},
			plain2:    {{ID: "s2"}},
			plain3:    {{ID: "s3", Arrived: now.Add(-time.Hour)}},
		},
		pages: [][]string{{engine.RemapUID(key, "2.25.1"), "2.25.99"}, {"2.25.2", "2.25.3"}},
	}
	start := tenant.SettledCursor{At: now.Add(-time.Minute), ID: "r0"}
	next, err := worklist.Sweep(context.Background(), st, key, 72*time.Hour, now, start)
	if err != nil {
		t.Fatal(err)
	}
	want := []tenant.WorklistArrival{{ID: "s1", RemoveAt: now.Add(72 * time.Hour)}, {ID: "s2", RemoveAt: now.Add(72 * time.Hour)}}
	if !reflect.DeepEqual(st.arrivals, want) {
		t.Errorf("arrivals %+v, want %+v", st.arrivals, want)
	}
	if len(st.asked) < 2 || st.asked[0] != start || st.asked[1].ID != "page1" || next.ID != "page2" {
		t.Errorf("read from %+v, answered %+v; want from the cursor given, then each page's, and the last page's", st.asked, next)
	}
	if !st.removed.Equal(now) || !st.mpps.Equal(now) {
		t.Errorf("steps removed at %v, MPPS at %v", st.removed, st.mpps)
	}
}
