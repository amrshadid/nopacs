// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// handClock puts the rig's clock in the test's hand.
func handClock(r *rig) *time.Time {
	clock := fixedNow
	r.m.c.now = func() time.Time { return clock }
	r.m.c.lastInput = clock
	return &clock
}

// firstLine is the header of the current frame.
func firstLine(r *rig) string { return strings.TrimRight(strings.Split(r.screen(), "\n")[0], " ") }

// TestALiveScreenLeftAloneSlowsDown guards what a window nobody touches asks
// of the server, on every kind of screen with a timer: its reads come every
// five seconds for five minutes, then once a minute, and stop at fifteen; the
// header says it is slow; and the first key brings a read at once and the
// five seconds back.
func TestALiveScreenLeftAloneSlowsDown(t *testing.T) {
	for _, tc := range []struct {
		name, call string
		setup      func(*fakeserver.Server)
		keys       []string
	}{
		{"home", "GetStatus", addLab, nil},
		{"tenants", "ListTenants", addLab, []string{"1"}},
		{"one tenant", "GetStatus", addLab, []string{"1", "enter"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, 100, 30, tc.setup)
			armTimers(r)
			r.key(tc.keys...)
			if h, ok := r.m.top().(menuScreen); ok {
				h.ticking = true
				r.m.stack[0] = h
			}
			clock := handClock(r)
			id := r.m.top().sid()
			// run lets the timer fire every five seconds for d, and returns
			// how many reads it made.
			run := func(d time.Duration) int {
				before := r.calls(tc.call)
				for end := clock.Add(d); clock.Before(end); {
					*clock = clock.Add(5 * time.Second)
					r.send(tickMsg{to: id})
				}
				return r.calls(tc.call) - before
			}
			if got := run(5*time.Minute - 5*time.Second); got != 59 {
				t.Errorf("%d reads in the first five minutes, want 59", got)
			}
			if got := firstLine(r); !strings.Contains(got, "● live") || strings.Contains(got, "slow") {
				t.Errorf("the header of a screen in use: %q", got)
			}
			if got := run(10 * time.Minute); got != 10 {
				t.Errorf("%d reads in the next ten minutes, want one a minute", got)
			}
			if got := firstLine(r); !strings.Contains(got, "● live (slow)") {
				t.Errorf("the header of a slow screen: %q", got)
			}
			before := r.calls(tc.call)
			r.send(keyMsg("down"))
			if got := r.calls(tc.call) - before; got != 1 {
				t.Errorf("the first key made %d reads, want one at once", got)
			}
			if got := firstLine(r); strings.Contains(got, "slow") {
				t.Errorf("the header after a key: %q", got)
			}
			if got := run(time.Minute); got != 12 {
				t.Errorf("%d reads in the minute after a key, want one every five seconds", got)
			}
			if got := run(time.Hour); got != 47+10 {
				t.Errorf("%d reads in the hour the window is left alone, want 47 in four minutes, then 10, then none", got)
			}
			if !r.m.c.idlePaused {
				t.Error("a window left alone for an hour is not paused")
			}
		})
	}
}

// TestEventsOfASlowScreenWait guards the screens that read after each event of
// the tenant, left alone for five minutes in a busy tenant: one event a
// minute is followed up, and for the rest no read is made and no stream
// opened, until the screen's own timer brings its turn; one timer is armed for
// it however many events came; and a key brings a read at once.
func TestEventsOfASlowScreenWait(t *testing.T) {
	for _, tc := range []struct {
		name, call, title string
		keys              []string
		event             tea.Msg
		timer             func(id int) tea.Msg
	}{
		{"quarantine", "ListQuarantinedFiles", "Quarantine of lab1", []string{"1", "enter", "h"}, eventSeenMsg{cursor: "c1"},
			func(id int) tea.Msg { return tickMsg{to: id} }},
		{"status", "GetStatus", "Status of lab1", []string{"1", "enter", "S"}, eventSeenMsg{cursor: "c1"},
			func(id int) tea.Msg { return tickMsg{to: id} }},
		{"jobs", "ListJobs", "Jobs of lab1", []string{"1", "enter", "w"}, jobEventMsg{cursor: "c1"},
			func(id int) tea.Msg { return tickMsg{to: id} }},
		{"one job", "GetJob", "job_one", []string{"1", "enter", "w", "enter"}, jobEventMsg{cursor: "c1", id: "job_one"},
			func(id int) tea.Msg { return followMsg{to: id} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, 100, 30, func(f *fakeserver.Server) {
				addLab(f)
				f.AddJob("lab1", &v1.Job{Id: "job_one", State: v1.JobState_JOB_STATE_RUNNING, Counts: &v1.JobCounts{}})
			})
			armed := armTimers(r)
			r.key(tc.keys...)
			r.expect(tc.title)
			clock := handClock(r)
			id := r.m.top().sid()
			*clock = clock.Add(6 * time.Minute)
			// The turn of the minute goes to this read.
			if r.m.c.holds(id) {
				t.Fatal("a slow screen had no turn")
			}
			reads, streams := r.calls(tc.call), r.calls("Watch")
			*armed = 0
			for range 20 {
				*clock = clock.Add(2 * time.Second)
				r.send(deliverMsg{to: id, msg: tc.event})
			}
			if got, gotW := r.calls(tc.call)-reads, r.calls("Watch")-streams; got != 0 || gotW != 0 {
				t.Errorf("20 events within a minute made %d reads and %d streams, want none", got, gotW)
			}
			if *armed > 1 {
				t.Errorf("20 events armed %d timers, want one at most", *armed)
			}
			*clock = clock.Add(5 * time.Second)
			r.send(deliverMsg{to: id, msg: tc.timer(id)})
			if got := r.calls(tc.call) - reads; got != 0 {
				t.Errorf("the timer read %d times before the screen's turn", got)
			}
			*clock = clock.Add(20 * time.Second)
			r.send(deliverMsg{to: id, msg: tc.timer(id)})
			if got := r.calls(tc.call) - reads; got != 1 {
				t.Errorf("the screen's turn made %d reads, want 1", got)
			}
			r.send(keyMsg("down"))
			if got := r.calls(tc.call) - reads; got != 2 {
				t.Errorf("a key made %d reads, want 1", got-1)
			}
		})
	}
}

// TestTheFirstKeyAfterAnIdleTimeDoesItsWork guards that a key pressed at a
// window left alone, slow or paused, does what it always does, and the live
// screen it ends on is read once, after it: esc goes back at the first press
// instead of stopping the read its own press began, and a key that reads does
// so once.
func TestTheFirstKeyAfterAnIdleTimeDoesItsWork(t *testing.T) {
	for _, left := range []time.Duration{6 * time.Minute, 16 * time.Minute} {
		t.Run(left.String(), func(t *testing.T) {
			r := newRig(t, 100, 30, addLab)
			armTimers(r)
			if h, ok := r.m.top().(menuScreen); ok {
				h.ticking = true
				r.m.stack[0] = h
			}
			r.key("1")
			list := r.m.top().sid()
			r.key("enter")
			tenant := r.m.top().sid()
			if list == tenant {
				t.Fatal("the tenant was not opened")
			}
			clock := handClock(r)
			idle := func() {
				*clock = clock.Add(left)
				r.send(tickMsg{to: r.m.top().sid()})
			}
			idle()
			lists := r.calls("ListTenants")
			r.send(keyMsg("esc"))
			if got := r.m.top().sid(); got != list {
				t.Fatalf("the first esc did not go back: screen %d on top, want %d, note %q", got, list, r.m.note)
			}
			if got := r.calls("ListTenants") - lists; got != 1 {
				t.Errorf("the list under the screen left was read %d times, want once", got)
			}
			idle()
			lists = r.calls("ListTenants")
			r.send(keyMsg("ctrl+r"))
			if got := r.calls("ListTenants") - lists; got != 1 {
				t.Errorf("ctrl+r after an idle time read %d times, want once", got)
			}
			idle()
			home := r.calls("GetStatus")
			r.send(keyMsg("esc"))
			if len(r.m.stack) != 1 {
				t.Fatalf("the first esc did not go back to the home screen: %d screens, note %q", len(r.m.stack), r.m.note)
			}
			if got := r.calls("GetStatus") - home; got != 1 {
				t.Errorf("the home screen was read %d times, want once", got)
			}
		})
	}
}

// TestASlowFeedFallsBehindByAMinuteAtMost guards the installation's events on
// a screen left alone: what comes in a burst at its turn is shown, what comes
// later is held with no stream opened, and the next turn shows all of it.
func TestASlowFeedFallsBehindByAMinuteAtMost(t *testing.T) {
	r := newRig(t, 100, 30, instSetup)
	r.key("7")
	r.expect("Installation events")
	armTimers(r)
	clock := handClock(r)
	id := r.m.top().sid()
	params := func() instParams { return instParamsOf(r.m.top().(listScreen)) }
	event := func() {
		r.send(deliverMsg{to: id, msg: instEventMsg{cursor: "c1", ev: &v1.Event{Type: v1.EventType_EVENT_TYPE_KEY_CHANGED}}})
	}
	shown := len(params().events)
	*clock = clock.Add(6 * time.Minute)
	for range 3 {
		event()
		*clock = clock.Add(time.Second)
	}
	if got := len(params().events) - shown; got != 3 {
		t.Errorf("%d of 3 events of a burst shown", got)
	}
	*clock = clock.Add(10 * time.Second)
	event()
	if p := params(); len(p.events)-shown != 3 || len(p.held) != 1 || p.following {
		t.Errorf("an event after the burst: %d shown, %d held, following %v; want it held and no stream", len(p.events)-shown, len(p.held), p.following)
	}
	*clock = clock.Add(time.Minute)
	r.send(deliverMsg{to: id, msg: tickMsg{to: id}})
	if p := params(); len(p.events)-shown != 4 || len(p.held) != 0 {
		t.Errorf("at the next turn: %d shown, %d held; want all 4 shown", len(p.events)-shown, len(p.held))
	}
}
