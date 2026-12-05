// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// noteDue notes the studies due at now, at most limit, failing the test
// on an error.
func (e *tenv) noteDue(now time.Time, limit int) int {
	e.Helper()
	n, err := e.p.NoteRetentionDue(e.ctx, now, limit)
	e.ok("NoteRetentionDue", err)
	return n
}

// dueEvents reads the retention_due events after the cursor.
func (e *tenv) dueEvents(after string) []*tenant.RetentionDue {
	e.Helper()
	events, _ := e.readAll(after, 100, tenant.EventRetentionDue)
	out := make([]*tenant.RetentionDue, 0, len(events))
	for _, ev := range events {
		p, ok := ev.Payload.(*tenant.RetentionDue)
		if !ok {
			e.Fatalf("a retention_due event carries %T", ev.Payload)
		}
		out = append(out, p)
	}
	return out
}

// testRetentionDueNote guards the retention_due events: none before a
// study's due time; none while retention is paused, even past it; once
// the clock is confirmed, one for each study due, with its labels and
// its rule, at most the limit a call, oldest due first; never a second for
// a study under the same rule; a study a delete hides is passed with
// no event and never noted later; a limit out of its bounds is Invalid.
func testRetentionDueNote(e *tenv) {
	e.createReceiver("recv", "store", 11112)
	t0 := at(0)
	e.checkClock(t0, time.Hour, 0)
	e.addRule(rule("daily", 0, 1), change(0))
	e.archiveSeries("recv", 1, []int{100}, 0, t0, "stu-1", nil)
	e.archiveSeries("recv", 2, []int{200}, 100, t0, "stu-2", nil)
	e.archiveSeries("recv", 3, []int{300}, 200, t0, "stu-3", nil)
	due := e.studyTimes(1).Due
	if due.IsZero() || !e.studyTimes(2).Due.Equal(due) {
		e.Fatalf("the studies are due %v and %v, want one time", due, e.studyTimes(2).Due)
	}
	// A delete hides study 3: it is not in the catalog when it becomes due.
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-3"}, 10)
	e.commit(c.ID, 12, nil)
	start := e.now()
	if n := e.noteDue(due.Add(-time.Second), tenant.MaxRetentionDueNotes); n != 0 {
		e.Fatalf("a second before the due time %d studies were noted, want none", n)
	}

	late := due.Add(40 * time.Hour)
	if c := e.checkClock(late, time.Hour, 0); !c.Paused {
		e.Fatalf("a jump of %v past a step of an hour did not pause retention: %+v", late.Sub(t0), c)
	}
	if n := e.noteDue(late, tenant.MaxRetentionDueNotes); n != 0 {
		e.Fatalf("while retention is paused %d studies were noted, want none", n)
	}
	_, _, err := e.p.ConfirmClock(e.ctx, tenant.ClockConfirm{Observed: late, Now: late, Reason: "the clock is right"}, e.audit(), nil)
	e.ok("ConfirmClock", err)

	if n := e.noteDue(late, 1); n != 1 {
		e.Fatalf("a note of at most one wrote %d events", n)
	}
	if n := e.noteDue(late, tenant.MaxRetentionDueNotes); n != 1 {
		e.Fatalf("the next note wrote %d events, want the one left (the hidden study passed)", n)
	}
	if n := e.noteDue(late.Add(day), tenant.MaxRetentionDueNotes); n != 0 {
		e.Fatalf("a note after every study was noted wrote %d events, want none", n)
	}
	got := e.dueEvents(start)
	if len(got) != 2 {
		e.Fatalf("%d retention_due events, want 2: %+v", len(got), got)
	}
	for i, want := range []string{"stu-1", "stu-2"} {
		if got[i].PatientLabel != "pat-01" || got[i].StudyLabel != want || got[i].Rule != "daily" {
			e.Errorf("event %d = %+v, want pat-01/%s under daily", i, got[i], want)
		}
	}

	_, err = e.p.NoteRetentionDue(e.ctx, late, 0)
	e.wantKind("a limit of 0", err, fault.Invalid)
	_, err = e.p.NoteRetentionDue(e.ctx, late, tenant.MaxRetentionDueNotes+1)
	e.wantKind("a limit past the bound", err, fault.Invalid)
}
