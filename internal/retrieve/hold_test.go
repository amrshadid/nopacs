// SPDX-License-Identifier: Apache-2.0

package retrieve

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/walltime"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/remote"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// nightly is a window from 19:00 to 06:00 every day; the fake clock starts
// at 10:00.
var nightly = []tenant.PullWindow{{Days: []time.Weekday{0, 1, 2, 3, 4, 5, 6}, Start: walltime.Clock{Hour: 19}, End: walltime.Clock{Hour: 6}}}

// refusingNode returns the maker of a client whose node answers no
// connection, counting what is made of it: clients and connections. Before
// each connection it calls dialed, when not nil. A job asks for several
// studies at once, so what they share is counted one at a time.
func refusingNode(clients, dials *int, dialed func()) func(context.Context, tenant.Node) (*remote.Client, error) {
	var mu sync.Mutex
	return func(_ context.Context, n tenant.Node) (*remote.Client, error) {
		mu.Lock()
		*clients++
		mu.Unlock()
		return remote.New(remote.Config{Node: n, Dial: func(context.Context) (net.Conn, error) {
			mu.Lock()
			defer mu.Unlock()
			*dials++
			if dialed != nil {
				dialed()
			}
			return nil, errors.New("no route")
		}})
	}
}

// TestAStudyOutsideItsWindowWaits guards a job whose node's windows are all
// closed: the pass says the job waits and touches nothing, no client made,
// no study started, failed or put off, however often it looks and even
// while the receiver is gone; when the window opens the studies are asked;
// and a window changed or removed acts at the next pass.
func TestAStudyOutsideItsWindowWaits(t *testing.T) {
	for name, open := range map[string]func(*fakeStore, *time.Time){
		"the window opens": func(_ *fakeStore, now *time.Time) { *now = t0.Add(9 * time.Hour) },
		"the window changes": func(f *fakeStore, _ *time.Time) {
			f.node.PullWindows = []tenant.PullWindow{{Days: nightly[0].Days, Start: walltime.Clock{Hour: 9}, End: walltime.Clock{Hour: 12}}}
		},
		"the window is gone": func(f *fakeStore, _ *time.Time) { f.node.PullWindows = nil },
	} {
		t.Run(name, func(t *testing.T) {
			now := t0
			f := newFake(3, tenant.NodeMove)
			f.node.PullWindows, f.node.PullZone = nightly, "UTC"
			f.receiver.Enabled = false
			var clients, dials int
			r := runner(t, f, refusingNode(&clients, &dials, nil), &now)
			r.cfg.RetryWaits = []time.Duration{}
			for range 3 {
				res, err := r.Run(t.Context(), "j1")
				if err != nil || !res.Waiting || res.Ended {
					t.Fatalf("a pass outside the window: %+v, %v", res, err)
				}
			}
			for _, s := range f.studyUIDs {
				if s.State != tenant.RetrieveQueued || s.Attempts != 0 || !s.RetryAfter.IsZero() || !s.Started.IsZero() {
					t.Errorf("a study that waited: %+v", s)
				}
			}
			if clients != 0 || dials != 0 || len(f.answers) != 0 || f.held != 0 {
				t.Errorf("a wait made %d clients and %d connections, recorded %d answers and tried %d starts", clients, dials, len(f.answers), f.held)
			}
			f.receiver.Enabled = true
			open(f, &now)
			if res, err := r.Run(t.Context(), "j1"); err != nil || !res.Ended {
				t.Fatalf("the pass once open: %+v, %v", res, err)
			}
			if dials == 0 {
				t.Error("once open, the node was not asked")
			}
		})
	}
}

// TestAWindowThatClosesDuringAPassHoldsTheRest guards a pass that outlasts
// its window: the study in progress is finished and gets its answer, and
// those not yet begun wait, none failed or put off with the node that did not
// answer.
func TestAWindowThatClosesDuringAPassHoldsTheRest(t *testing.T) {
	now := t0.Add(19*time.Hour + 59*time.Minute) // 05:59, a minute before the end
	f := newFake(3, tenant.NodeMove)
	f.node.PullWindows, f.node.PullZone, f.node.MaxAssociations = nightly, "UTC", 1
	var clients, dials int
	r := runner(t, f, refusingNode(&clients, &dials, func() { now = t0.Add(21 * time.Hour) }), &now)
	r.cfg.RetryWaits = []time.Duration{}
	res, err := r.Run(t.Context(), "j1")
	if err != nil || !res.Waiting {
		t.Fatalf("the pass: %+v, %v", res, err)
	}
	if dials != 1 || f.studyUIDs[0].State != tenant.RetrieveFailed {
		t.Errorf("the study in progress: %d connections, %+v", dials, f.studyUIDs[0])
	}
	for _, s := range f.studyUIDs[1:] {
		if s.State != tenant.RetrieveQueued || s.Attempts != 0 || !s.RetryAfter.IsZero() {
			t.Errorf("a study not yet begun: %+v", s)
		}
	}
}

// TestAStudyInProgressIsFinishedOutsideTheWindow guards a study a restart
// cut short while retrieving: it is asked again though the window closed,
// and the queued one beside it waits, a node that cannot be reached for good
// failing the first alone.
func TestAStudyInProgressIsFinishedOutsideTheWindow(t *testing.T) {
	now := t0
	f := newFake(2, tenant.NodeMove)
	f.node.PullWindows, f.node.PullZone = nightly, "UTC"
	f.studyUIDs[0].State, f.studyUIDs[0].Started = tenant.RetrieveRetrieving, t0.Add(-time.Hour)
	var clients, dials int
	r := runner(t, f, refusingNode(&clients, &dials, nil), &now)
	r.cfg.RetryWaits, r.cfg.PassWaits = []time.Duration{}, DefaultPassWaits
	if res, err := r.Run(t.Context(), "j1"); err != nil || !res.Waiting || dials != 1 {
		t.Fatalf("the pass: %+v, %v, %d connections", res, err, dials)
	}
	if s := f.studyUIDs[1]; s.State != tenant.RetrieveQueued || s.Attempts != 0 {
		t.Errorf("the queued study: %+v", s)
	}
	f.studyUIDs[0].State = tenant.RetrieveRetrieving
	gone := runner(t, f, func(context.Context, tenant.Node) (*remote.Client, error) {
		return nil, fault.New(fault.Precondition, "the host resolves to no address sender.destinations allows")
	}, &now)
	if _, err := gone.Run(t.Context(), "j1"); err != nil {
		t.Fatal(err)
	}
	if f.studyUIDs[0].State != tenant.RetrieveFailed || f.studyUIDs[1].State != tenant.RetrieveQueued {
		t.Errorf("a node gone for good outside the window: %s and %s, want the first failed and the second waiting",
			f.studyUIDs[0].State, f.studyUIDs[1].State)
	}
}

// TestStudiesAnHourHoldTheRestOfAPass guards a node's rate in one pass: as
// many studies are begun as it still allows, one here, and the others wait
// untouched, neither failed with the node that did not answer nor asked by
// a look within the hour; an hour after the earliest, the next is begun.
func TestStudiesAnHourHoldTheRestOfAPass(t *testing.T) {
	now := t0
	f := newFake(4, tenant.NodeMove)
	f.node.MaxStudiesPerHour, f.node.MaxAssociations = 2, 1
	f.begun = []time.Time{t0.Add(-30 * time.Minute)}
	var clients, dials int
	r := runner(t, f, refusingNode(&clients, &dials, nil), &now)
	r.cfg.RetryWaits = []time.Duration{}
	pass := func(at time.Time, asked int) {
		t.Helper()
		now = at
		if res, err := r.Run(t.Context(), "j1"); err != nil || !res.Waiting {
			t.Fatalf("a pass at %s: %+v, %v", at, res, err)
		}
		if dials != asked {
			t.Fatalf("by %s %d studies were asked, want %d", at, dials, asked)
		}
		for _, s := range f.studyUIDs[asked:] {
			if s.State != tenant.RetrieveQueued || s.Attempts != 0 {
				t.Errorf("a study over the rate at %s: %+v", at, s)
			}
		}
	}
	pass(t0, 1)
	pass(t0.Add(20*time.Minute), 1)
	pass(t0.Add(31*time.Minute), 2)
	pass(t0.Add(40*time.Minute), 2)
}
