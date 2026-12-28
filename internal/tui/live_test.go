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

// armTimers makes the rig's screens live: the refresh interval is set and the
// timers it would arm are counted, never waited for.
func armTimers(r *rig) *int {
	armed := 0
	r.m.c.refresh = time.Second
	r.m.c.after = func(int) tea.Cmd { armed++; return nil }
	return &armed
}

// selectedLine is the line of the current frame the cursor is on, the one that
// starts with the cursor mark.
func selectedLine(r *rig) string {
	for _, l := range r.lines() {
		if strings.HasPrefix(l, "> ") {
			return l
		}
	}
	return ""
}

// TestLiveRefreshKeepsTheSelectionOnTheSameRow guards the refresh a live list
// makes by itself: a row that appears above the selected one moves the rows down
// and the cursor goes with its row, so the person is never moved to another
// tenant by the screen changing under them.
func TestLiveRefreshKeepsTheSelectionOnTheSameRow(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 6) })
		r.key("1", "down", "down")
		if got := selectedLine(r); !strings.Contains(got, "t002") {
			t.Fatalf("the cursor is not on t002: %q", got)
		}
		id := r.m.top().sid()
		armTimers(r)
		r.fake.AddTenant(&v1.Tenant{Name: "a000", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE,
			State: v1.TenantState_TENANT_STATE_READY, CreateTime: timestamp(0)})
		r.send(tickMsg{to: id})
		r.expect("a000", "Tenants  [7 rows]")
		if got := selectedLine(r); !strings.Contains(got, "t002") {
			t.Errorf("a row came in above and the cursor moved to another row: %q\n%s", got, r.screen())
		}
		// The row's place on the screen is kept as well as the row.
		if !strings.Contains(r.screen(), "row 4 of 7") {
			t.Errorf("the position does not follow the row:\n%s", r.screen())
		}
	})
}

// TestLiveHeaderAndPause guards what the top line says of a screen that refreshes
// itself: live with the time of the last answer, paused after ctrl+p with the
// word beside the hollow dot, nothing fetched while it is paused, and one fetch
// as it is resumed; a screen that does not change on its own says nothing.
func TestLiveHeaderAndPause(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) { addTenants(f, 3) })
		r.key("1")
		first := func() string { return strings.TrimRight(strings.Split(r.screen(), "\n")[0], " ") }
		if got := first(); strings.Contains(got, "live") {
			t.Errorf("a screen with no timer says it is live: %q", got)
		}
		id := r.m.top().sid()
		armTimers(r)
		if got := first(); !strings.HasSuffix(got, "● live  updated 15:00:00") {
			t.Errorf("a live list: %q", got)
		}
		before := r.calls("ListTenants")
		r.key("ctrl+p")
		if got := first(); !strings.HasSuffix(got, "○ paused  updated 15:00:00") {
			t.Errorf("a paused list: %q", got)
		}
		r.send(tickMsg{to: id})
		if r.calls("ListTenants") != before {
			t.Errorf("a paused list fetched on its timer")
		}
		r.expect("live refresh paused")
		r.key("ctrl+p")
		if r.calls("ListTenants") != before+1 {
			t.Errorf("resuming fetched %d times, want once", r.calls("ListTenants")-before)
		}
		if got := first(); !strings.Contains(got, "● live") {
			t.Errorf("a resumed list: %q", got)
		}
		// The home screen is live too, and a settings screen is not.
		r.key("esc", "ctrl+r")
		if got := first(); !strings.Contains(got, "● live") || !strings.Contains(got, "server unknown") {
			t.Errorf("the home screen: %q", got)
		}
	})
}

// TestLiveListFollowsTheTenantsEvents guards the receptions and quarantine lists:
// an event of the tenant makes them fetch again at once and follow on from the
// event, and none is fetched under another screen or while paused.
func TestLiveListFollowsTheTenantsEvents(t *testing.T) {
	r := newRig(t, 100, 30, addLab)
	r.key("1", "enter", "h")
	r.expect("Quarantine of lab1")
	l := r.m.top().(listScreen)
	if l.watch != "lab1" || !l.isLive() {
		t.Fatalf("the quarantine list does not follow its tenant: watch %q", l.watch)
	}
	id := l.id
	armTimers(r)
	r.fake.AddQuarantined("lab1", &v1.QuarantinedFile{Id: "q-0002", Reason: v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, Receiver: "scanner1", SizeBytes: 10, QuarantineTime: timestamp(0)}, "")
	before := r.calls("ListQuarantinedFiles")
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c1"}})
	if r.calls("ListQuarantinedFiles") != before+1 {
		t.Errorf("an event made %d fetches, want 1", r.calls("ListQuarantinedFiles")-before)
	}
	r.expect("q-0002", "Quarantine of lab1  [2 rows]")
	if got := r.m.top().(listScreen).evCursor; got != "c1" {
		t.Errorf("the stream does not follow on from the event: %q", got)
	}
	r.key("ctrl+p")
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c2"}})
	if r.calls("ListQuarantinedFiles") != before+1 {
		t.Errorf("an event fetched while paused")
	}
}

// TestALiveScreenLeftAlonePausesItself guards a screen forgotten open: with
// no key for fifteen minutes the program pauses its live screens as ctrl+p
// does, says so in the header and the status line, and reads nothing on
// its timer; the next key resumes it, reads once at once, and does what it
// does.
func TestALiveScreenLeftAlonePausesItself(t *testing.T) {
	r := newRig(t, 100, 30, func(f *fakeserver.Server) { addTenants(f, 3) })
	clock := fixedNow
	r.m.c.now = func() time.Time { return clock }
	r.key("1")
	id := r.m.top().sid()
	armTimers(r)
	first := func() string { return strings.TrimRight(strings.Split(r.screen(), "\n")[0], " ") }
	before := r.calls("ListTenants")
	clock = clock.Add(14 * time.Minute)
	r.send(tickMsg{to: id})
	if r.calls("ListTenants") != before+1 {
		t.Fatalf("a list used 14 minutes ago did not read on its timer")
	}
	clock = clock.Add(2 * time.Minute)
	before = r.calls("ListTenants")
	r.send(tickMsg{to: id})
	r.send(tickMsg{to: id})
	if r.calls("ListTenants") != before {
		t.Errorf("a list left alone for 16 minutes read %d times on its timer", r.calls("ListTenants")-before)
	}
	if got := first(); !strings.Contains(got, "○ paused (idle)") {
		t.Errorf("the header of a list paused for being idle: %q", got)
	}
	r.expect("no key for 15 minutes")
	r.key("down")
	if r.calls("ListTenants") != before+1 {
		t.Errorf("a key after the idle pause read %d times, want once", r.calls("ListTenants")-before)
	}
	if got := first(); !strings.Contains(got, "● live") {
		t.Errorf("the header after a key: %q", got)
	}
	before = r.calls("ListTenants")
	r.send(tickMsg{to: id})
	if r.calls("ListTenants") != before+1 {
		t.Errorf("a list in use again did not read on its timer")
	}
}

// TestAnIdlePauseEndsWithAnyKeyAndCoversEventLists guards the edges of the
// pause a program makes when nobody is there: ctrl+p, the key that resumes
// a pause, resumes it and does not pause it again, and says so; a list that
// reads after each event of the tenant, and so has no timer, pauses too when
// an event comes past the idle time, and then reads nothing and opens no
// stream until a key.
func TestAnIdlePauseEndsWithAnyKeyAndCoversEventLists(t *testing.T) {
	r, id, _, clock := eventRig(t)
	*clock = clock.Add(16 * time.Minute)
	reads, watches := r.calls("ListQuarantinedFiles"), r.calls("Watch")
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c1"}})
	if !r.m.c.idlePaused {
		t.Fatal("a list that follows events, left alone 16 minutes, did not pause when an event came")
	}
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c2"}})
	if got, gotW := r.calls("ListQuarantinedFiles")-reads, r.calls("Watch")-watches; got != 0 || gotW != 0 {
		t.Errorf("a list paused for being idle made %d reads and %d streams on events", got, gotW)
	}
	r.key("ctrl+p")
	if r.m.c.paused || r.m.c.idlePaused {
		t.Errorf("ctrl+p on a list paused for being idle left it paused (%v, idle %v)", r.m.c.paused, r.m.c.idlePaused)
	}
	r.expect("live refresh resumed")
	if got := r.calls("ListQuarantinedFiles") - reads; got != 1 {
		t.Errorf("resuming read %d times, want once", got)
	}
}

// TestAnIdlePauseCoversAListUnderAHelpPage guards a list that follows its
// tenant's events left under a screen that does not refresh by itself, the
// help page: left alone, the program pauses on the next event and opens no
// stream for the ones after it.
func TestAnIdlePauseCoversAListUnderAHelpPage(t *testing.T) {
	r, id, _, clock := eventRig(t)
	r.key("?")
	*clock = clock.Add(16 * time.Minute)
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c1"}})
	if !r.m.c.idlePaused {
		t.Fatal("a list under the help page, left alone 16 minutes, did not pause when an event came")
	}
	watches := r.calls("Watch")
	r.send(deliverMsg{to: id, msg: eventSeenMsg{cursor: "c2"}})
	if got := r.calls("Watch") - watches; got != 0 {
		t.Errorf("a paused list under the help page opened %d streams", got)
	}
}

// TestPausedScreensOpenNoStream guards the screens that follow events with
// a stream of their own, a tenant's status, its jobs and the installation's
// events: while paused, an event that ends a stream opens no new one, and
// a timer that fires reads nothing. A screen that opens one anyway waits on
// the fake server's stream, so the test then fails by its timeout.
func TestPausedScreensOpenNoStream(t *testing.T) {
	cases := []struct {
		name  string
		setup func(*fakeserver.Server)
		keys  []string
		title string
		event tea.Msg
	}{
		{"status", addLab, []string{"1", "enter", "S"}, "Status of lab1", eventSeenMsg{cursor: "c1"}},
		{"jobs", addLab, []string{"1", "enter", "w"}, "Jobs of lab1", jobEventMsg{cursor: "c1"}},
		{"installation events", instSetup, []string{"7"}, "Installation events", instEventMsg{cursor: "c1", ev: &v1.Event{Type: v1.EventType_EVENT_TYPE_KEY_CHANGED}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t, 100, 30, tc.setup)
			r.key(tc.keys...)
			r.expect(tc.title)
			armed := armTimers(r)
			id := r.m.top().sid()
			r.m.c.paused = true
			watches := r.calls("Watch")
			r.send(deliverMsg{to: id, msg: tc.event})
			r.send(deliverMsg{to: id, msg: tickMsg{to: id}})
			r.send(deliverMsg{to: id, msg: followMsg{to: id}})
			if got := r.calls("Watch") - watches; got != 0 {
				t.Errorf("a paused %s screen opened %d streams", tc.name, got)
			}
			if tc.name != "jobs" && *armed == 0 {
				// The timer is what follows on once the pause ends.
				t.Errorf("a paused %s screen armed no timer to follow again", tc.name)
			}
		})
	}
}
