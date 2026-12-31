// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/core/walltime"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tests of when and how fast studies are pulled in from a node.

// everyDay is each day of the week, from Monday on, as a node stores them.
var everyDay = []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday, time.Saturday, time.Sunday}

// setPulling changes the fields named of the node "pacs" to their values in
// n, at second s.
func (e *tenv) setPulling(n tenant.Node, s int, fields ...tenant.NodeField) tenant.Node {
	e.Helper()
	n.Name = "pacs"
	out, err := e.p.SetNode(e.ctx, n, fields, at(s), e.audit(), nil)
	e.ok("SetNode", err)
	return out
}

// wantHold fails the test unless the job's hold at now is reason until until.
func (e *tenv) wantHold(what, id string, now time.Time, reason string, until time.Time) {
	e.Helper()
	h, err := e.p.RetrieveHold(e.ctx, id, now)
	e.ok("RetrieveHold", err)
	if h.Reason != reason || !h.Until.Equal(until) {
		e.Fatalf("%s: held %q until %v, want %q until %v", what, h.Reason, h.Until, reason, until)
	}
}

// wantHeldStart fails the test unless a start of the job's study is refused
// as held for reason, leaving the study queued with no attempt.
func (e *tenv) wantHeldStart(what, id string, unit int, now time.Time, reason string) {
	e.Helper()
	err := e.p.StartRetrieveStudy(e.ctx, id, unit, "", now)
	var held *tenant.RetrieveHeldError
	if !errors.As(err, &held) || held.Hold.Reason != reason || fault.KindOf(err) != fault.Precondition {
		e.Fatalf("%s: %v, want it held: %s", what, err, reason)
	}
	st, err := e.p.RetrieveStudies(e.ctx, id, unit-1, 1)
	e.ok("RetrieveStudies", err)
	if st[0].State != tenant.RetrieveQueued || st[0].Attempts != 0 || !st[0].Started.IsZero() || !st[0].RetryAfter.IsZero() {
		e.Fatalf("%s: the study held is %+v", what, st[0])
	}
}

// testNodePullSettings guards the storing of a node's windows, their zone
// and its rates: answered as added and as listed, kept by a change that does
// not name them, as an older client's, and removed by one that names them
// with none; a rate the node's method does not take is refused and nothing
// changed.
func testNodePullSettings(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	n := dimseNode("pacs", "scanner")
	n.PullWindows = []tenant.PullWindow{
		{Days: everyDay[:5], Start: walltime.Clock{Hour: 19}, End: walltime.Clock{Hour: 6, Minute: 30}},
		{Days: everyDay[5:], Start: walltime.Clock{}, End: walltime.Clock{Hour: 24}},
	}
	n.PullZone, n.MaxStudiesPerHour = "Europe/Paris", 12
	added, err := e.p.AddNode(e.ctx, n, at(1), e.audit(), nil)
	e.ok("AddNode", err)
	same := func(what string, got tenant.Node) {
		e.Helper()
		if !reflect.DeepEqual(got.PullWindows, n.PullWindows) || got.PullZone != n.PullZone || got.MaxStudiesPerHour != 12 {
			e.Fatalf("%s: %+v", what, got)
		}
	}
	same("as added", added)
	same("after another change", e.setPulling(tenant.Node{MaxAssociations: 4}, 2, tenant.FieldNodeAssociations))
	_, err = e.p.SetNode(e.ctx, tenant.Node{Name: "pacs", MaxBytesPerSecond: 1 << 20}, []tenant.NodeField{tenant.FieldNodeByteRate}, at(3), e.audit(), nil)
	e.wantKind("a byte rate for a node pulled by C-MOVE", err, fault.Invalid)
	got, err := e.p.Node(e.ctx, "pacs")
	e.ok("Node", err)
	same("after a refused change", got)
	got = e.setPulling(tenant.Node{}, 4, tenant.FieldNodePullWindows, tenant.FieldNodePullZone, tenant.FieldNodeStudyRate)
	if got.PullWindows != nil || got.PullZone != "" || got.MaxStudiesPerHour != 0 {
		e.Fatalf("after each was removed: %+v", got)
	}
}

// testRetrieveWindow guards a study outside its node's windows: it is
// refused as held, its state and attempts as they were, the job's hold says
// until when, and the waiting job is counted; one retrieving as the window
// closed is started again, as after a restart; a window changed or removed
// acts at the next look; and a job ended is held no more.
func testRetrieveWindow(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	n := dimseNode("pacs", "scanner")
	// The suite's time is 09:30 UTC.
	n.PullZone = "UTC"
	n.PullWindows = []tenant.PullWindow{{Days: everyDay, Start: walltime.Clock{Hour: 19}, End: walltime.Clock{Hour: 6}}}
	_, err := e.p.AddNode(e.ctx, n, at(1), e.audit(), nil)
	e.ok("AddNode", err)
	id, _ := e.queueRetrieve(3, 3)
	opens := time.Date(2026, 11, 18, 19, 0, 0, 0, time.UTC)
	e.wantHold("before the window", id, at(4), tenant.RetrieveWaitWindow, opens)
	e.wantHeldStart("before the window", id, 0, at(4), tenant.RetrieveWaitWindow)
	if j, _ := e.p.Job(e.ctx, id); j.State != tenant.JobQueued || j.Reason != "" {
		e.Fatalf("the waiting job is %+v", j)
	}
	held := func(want int64, now time.Time) {
		e.Helper()
		if got, err := e.p.RetrieveJobsHeld(e.ctx, now); err != nil || got != want {
			e.Fatalf("RetrieveJobsHeld = %d, %v, want %d", got, err, want)
		}
	}
	held(1, at(4))
	held(0, opens)
	e.wantHold("in the window", id, opens, "", time.Time{})
	e.ok("StartRetrieveStudy in the window", e.p.StartRetrieveStudy(e.ctx, id, 0, "", opens))
	closed := opens.Add(12 * time.Hour)
	e.ok("StartRetrieveStudy of one retrieving, the window closed", e.p.StartRetrieveStudy(e.ctx, id, 0, "", closed))
	e.wantHeldStart("after the window", id, 1, closed, tenant.RetrieveWaitWindow)

	n.PullWindows[0].Start, n.PullWindows[0].End = walltime.Clock{Hour: 10}, walltime.Clock{Hour: 11}
	e.setPulling(n, 5, tenant.FieldNodePullWindows)
	e.wantHold("the window changed", id, at(6), tenant.RetrieveWaitWindow, time.Date(2026, 11, 18, 10, 0, 0, 0, time.UTC))
	e.setPulling(tenant.Node{}, 7, tenant.FieldNodePullWindows)
	e.wantHold("the window removed", id, at(8), "", time.Time{})
	e.ok("StartRetrieveStudy with no window", e.p.StartRetrieveStudy(e.ctx, id, 1, "", at(8)))

	e.setPulling(n, 9, tenant.FieldNodePullWindows)
	_, err = e.p.EndRetrieve(e.ctx, id, tenant.JobFailed, "no study could be retrieved", at(10))
	e.ok("EndRetrieve", err)
	e.wantHold("a job ended", id, at(11), "", time.Time{})
}

// testRetrieveRate guards a node's studies an hour, kept in the database:
// they are counted over every job of the node, whether the rate was set
// before they began or after; a study started again after a stop is not
// counted twice; the next waits until the first is an hour old; one recorded
// by a clock since set back does not hold the node; and a node removed and
// added again starts from none.
func testRetrieveRate(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	_, err := e.p.AddNode(e.ctx, dimseNode("pacs", "scanner"), at(1), e.audit(), nil)
	e.ok("AddNode", err)
	first, _ := e.queueRetrieve(3, 2)
	second, _ := e.queueRetrieve(3, 3)
	e.ok("StartRetrieveStudy before the rate", e.p.StartRetrieveStudy(e.ctx, first, 0, "", at(10)))
	e.setPulling(tenant.Node{MaxStudiesPerHour: 2}, 11, tenant.FieldNodeStudyRate)
	e.ok("StartRetrieveStudy again after a stop", e.p.StartRetrieveStudy(e.ctx, first, 0, "", at(20)))
	e.ok("StartRetrieveStudy of another job", e.p.StartRetrieveStudy(e.ctx, second, 0, "", at(30)))
	e.wantHeldStart("a third in the hour", first, 1, at(40), tenant.RetrieveWaitRate)
	e.wantHold("a third in the hour", second, at(40), tenant.RetrieveWaitRate, at(10+3600))
	e.wantHeldStart("a second before the hour is over", second, 1, at(9+3600), tenant.RetrieveWaitRate)
	e.ok("StartRetrieveStudy an hour later", e.p.StartRetrieveStudy(e.ctx, second, 1, "", at(10+3600)))
	e.wantHold("two again", first, at(11+3600), tenant.RetrieveWaitRate, at(30+3600))

	// The clock was hours ahead and is set back: what it recorded ahead of
	// now does not count, and is cleared by the next study begun.
	e.ok("StartRetrieveStudy by a clock ahead", e.p.StartRetrieveStudy(e.ctx, first, 1, "", at(9*3600)))
	e.wantHold("the clock set back", first, at(3*3600), "", time.Time{})

	for _, id := range []string{first, second} {
		_, err := e.p.EndRetrieve(e.ctx, id, tenant.JobFailed, "no study could be retrieved", at(9*3600+1))
		e.ok("EndRetrieve", err)
	}
	_, err = e.p.RemoveNode(e.ctx, "pacs", e.audit(), nil)
	e.ok("RemoveNode", err)
	again := dimseNode("pacs", "scanner")
	again.MaxStudiesPerHour = 1
	_, err = e.p.AddNode(e.ctx, again, at(9*3600+2), e.audit(), nil)
	e.ok("AddNode again", err)
	third, _ := e.queueRetrieve(1, 9*3600+3)
	e.wantHold("a node added again", third, at(9*3600+4), "", time.Time{})
}

// testRetrieveRateAtOnce guards the count of a node's studies an hour when
// two jobs begin studies at the same moment: exactly as many begin as the
// node allows, the others held, none counted from a state another start was
// changing.
func testRetrieveRateAtOnce(e *tenv) {
	e.createReceiver("scanner", "store", 11112)
	n := dimseNode("pacs", "scanner")
	n.MaxStudiesPerHour = 3
	_, err := e.p.AddNode(e.ctx, n, at(1), e.audit(), nil)
	e.ok("AddNode", err)
	first, _ := e.queueRetrieve(4, 2)
	second, _ := e.queueRetrieve(4, 3)
	var began, held atomic.Int64
	var wg sync.WaitGroup
	for unit := range 4 {
		for _, id := range []string{first, second} {
			wg.Go(func() {
				err := e.p.StartRetrieveStudy(e.ctx, id, unit, "", at(10))
				var h *tenant.RetrieveHeldError
				switch {
				case err == nil:
					began.Add(1)
				case errors.As(err, &h):
					held.Add(1)
				default:
					e.Errorf("a study begun at the same moment as others: %v", err)
				}
			})
		}
	}
	wg.Wait()
	if began.Load() != 3 || held.Load() != 5 {
		e.Fatalf("%d studies began and %d were held, want 3 and 5", began.Load(), held.Load())
	}
}
