package tenanttest

import (
	"errors"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tests of what a person sees before a change of retention: a preview
// of a change of rules, the sessions coming due by a date, and a disposal
// of sessions chosen.

// previewSetup archives six sessions of one scan each, thirty days apart
// from T0, and adds the review rule "old" that makes each due a year and
// 35 days after its start; it returns the time of the change the tests preview:
// a day after the last session's start.
func (e *tenv) previewSetup() time.Time {
	e.Helper()
	e.createReceiver("recv", "store", 11112)
	for i := 0; i < 6; i++ {
		e.archiveScans("recv", i+1, []int{(i + 1) * 100}, (i+1)*100, T0.Add(time.Duration(i)*30*day), "ses-"+string(rune('1'+i)), nil)
	}
	old := rule("old", 0, 0)
	// A year and 35 days: 400 days from each of the first three starts, as
	// no February 29 falls in the year after them (a period is at most 365
	// days past its years).
	old.DisposeAfter = tenant.RetentionPeriod{Years: 1, Days: 35}
	e.addRule(old, changeAt(T0.Add(151*day)))
	return T0.Add(151 * day)
}

// dueCountAt counts the sessions due at now under every rule, held ones
// included, and the bytes they hold.
func (e *tenv) dueCountAt(now time.Time) tenant.DueCount {
	e.Helper()
	var n tenant.DueCount
	for _, s := range e.due("", now, true) {
		n.Sessions++
		n.Bytes += s.Bytes
	}
	return n
}

// matchesLater checks that what pv says after the change is what a listing
// of the change made shows: due at now, and at the last instant of each
// month the due now plus every month up to it.
func (e *tenv) matchesLater(what string, pv tenant.RetentionPreview, now time.Time) {
	e.Helper()
	if got := e.dueCountAt(now); got != pv.DueNow {
		e.Fatalf("%s: due now is %+v once made, the preview said %+v", what, got, pv.DueNow)
	}
	sum := pv.DueNow
	for i, m := range pv.Months {
		sum.Sessions += m.After.Sessions
		sum.Bytes += m.After.Bytes
		if got := e.dueCountAt(m.End.Add(-time.Microsecond)); got != sum {
			e.Fatalf("%s: due by the end of month %d (%v) is %+v once made, the preview said %+v", what, i, m.End, got, sum)
		}
	}
}

// matchesBefore checks that what pv says as the rules stand is what a
// listing shows now, before the change is made.
func (e *tenv) matchesBefore(what string, pv tenant.RetentionPreview, now time.Time) {
	e.Helper()
	if got := e.dueCountAt(now); got != pv.DueNowBefore {
		e.Fatalf("%s: due now before the change is %+v, the preview said %+v", what, got, pv.DueNowBefore)
	}
	sum := pv.DueNowBefore
	for i, m := range pv.Months {
		sum.Sessions += m.Before.Sessions
		sum.Bytes += m.Before.Bytes
		if got := e.dueCountAt(m.End.Add(-time.Microsecond)); got != sum {
			e.Fatalf("%s: due by the end of month %d before the change is %+v, the preview said %+v", what, i, got, sum)
		}
	}
}

// testRetentionRulePreview guards the preview of a change of rules: it
// saves nothing (no rule added, changed or removed, no session's times
// moved), refuses what the change would refuse, and what it counts due now
// and by each month, before and after, is what listings show once the
// change is made at the same time; the notice's hold-back is counted, and
// the sessions it moves are listed first by due time.
func testRetentionRulePreview(e *tenv) {
	now := e.previewSetup()
	first := e.sessionTimes(1)
	r := rule("new", 0, 160)
	r.Action = tenant.RetentionDelete
	pv, err := e.p.PreviewRetentionChange(e.ctx, tenant.RetentionRuleChange{Op: tenant.RetentionAddRule, Rule: r}, changeAt(now))
	e.ok("PreviewRetentionChange of an add", err)
	if _, err := e.p.RetentionRule(e.ctx, "new", now); fault.KindOf(err) != fault.NotFound {
		e.Fatalf("after a preview the rule is there (%v): a preview saved it", err)
	}
	if got := e.sessionTimes(1); !got.Due.Equal(first.Due) || got.Rule != first.Rule {
		e.Fatalf("after a preview the first session is %+v, was %+v: a preview stored times", got, first)
	}
	if len(pv.Months) != tenant.RetentionPreviewMonths || pv.Rule.Name != "new" || pv.Rule.Action != tenant.RetentionDelete {
		e.Fatalf("the preview is %+v", pv)
	}
	// The first session (due at day 160, sooner than the notice's end at day
	// 181) is held back; the others fall due at their own times.
	if pv.HeldBack != 1 || !pv.NoticeUntil.Equal(now.Add(notice)) {
		e.Fatalf("the preview holds back %d until %v, want 1 until %v", pv.HeldBack, pv.NoticeUntil, now.Add(notice))
	}
	if pv.Changed != 6 || len(pv.Sessions) != 6 || pv.Sessions[0].SessionLabel != "ses-1" || !pv.Sessions[0].After.Equal(now.Add(notice)) ||
		pv.Sessions[0].Rule != "new" || pv.Sessions[5].SessionLabel != "ses-6" {
		e.Fatalf("the sessions moved are %d: %+v", pv.Changed, pv.Sessions)
	}
	e.matchesBefore("an add", pv, now)
	_, err = e.p.PreviewRetentionChange(e.ctx, tenant.RetentionRuleChange{Op: tenant.RetentionAddRule, Rule: rule("old", 0, 10)}, changeAt(now))
	e.wantKind("a preview of adding a rule the tenant has", err, fault.Conflict)
	bad := rule("elsewhere", 0, 10)
	bad.Selector = tenant.RetentionSelector{Receiver: "nope"}
	_, err = e.p.PreviewRetentionChange(e.ctx, tenant.RetentionRuleChange{Op: tenant.RetentionAddRule, Rule: bad}, changeAt(now))
	e.wantKind("a preview of a rule of a receiver the tenant does not have", err, fault.Precondition)
	_, err = e.p.PreviewRetentionChange(e.ctx, tenant.RetentionRuleChange{Op: tenant.RetentionRemoveRule, Name: "nope"}, changeAt(now))
	e.wantKind("a preview of removing a rule the tenant does not have", err, fault.NotFound)

	added := e.addRule(r, changeAt(now))
	if added.SessionsDue != pv.Rule.SessionsDue || !added.NoticeUntil.Equal(pv.Rule.NoticeUntil) {
		e.Fatalf("the rule added is %+v, the preview said %+v", added, pv.Rule)
	}
	e.matchesLater("an add", pv, now)

	// A change of the rule, previewed then made a day later.
	later := now.Add(day)
	r.DisposeAfter = tenant.RetentionPeriod{Days: 200}
	pv, err = e.p.PreviewRetentionChange(e.ctx, tenant.RetentionRuleChange{Op: tenant.RetentionSetRule, Rule: r}, changeAt(later))
	e.ok("PreviewRetentionChange of a set", err)
	if got, err := e.p.RetentionRule(e.ctx, "new", later); err != nil || got.DisposeAfter.Days != 160 {
		e.Fatalf("after a preview of a set the rule is %+v (%v): a preview changed it", got, err)
	}
	e.matchesBefore("a set", pv, later)
	if _, err := e.p.UpdateRetentionRule(e.ctx, r, changeAt(later), e.audit(), nil); err != nil {
		e.Fatalf("UpdateRetentionRule: %v", err)
	}
	e.matchesLater("a set", pv, later)

	// A removal: what stops being due under it.
	last := later.Add(day)
	pv, err = e.p.PreviewRetentionChange(e.ctx, tenant.RetentionRuleChange{Op: tenant.RetentionRemoveRule, Name: "new"}, changeAt(last))
	e.ok("PreviewRetentionChange of a removal", err)
	if _, err := e.p.RetentionRule(e.ctx, "new", last); err != nil {
		e.Fatalf("after a preview of a removal the rule is gone (%v)", err)
	}
	if pv.Rule.Name != "new" || pv.Changed == 0 {
		e.Fatalf("the preview of a removal is %+v", pv)
	}
	e.matchesBefore("a removal", pv, last)
	if _, err := e.p.DeleteRetentionRule(e.ctx, "new", changeAt(last), e.audit(), nil); err != nil {
		e.Fatalf("DeleteRetentionRule: %v", err)
	}
	e.matchesLater("a removal", pv, last)
}

// testDueBefore guards the forecast of what comes due by a date: the
// sessions whose due time is at or before it, those not yet due included,
// and none due after it.
func testDueBefore(e *tenv) {
	now := e.previewSetup()
	by := T0.Add(470 * day) // past the due times of the first three, at days 400, 430 and 460
	got := allPages(e.penv, 2, func(pg master.Page) ([]tenant.DueSession, string, error) {
		return e.p.DueSessions(e.ctx, tenant.DueFilter{Now: now, Before: by}, pg)
	})
	if len(got) != 3 || got[0].SessionLabel != "ses-1" || got[2].SessionLabel != "ses-3" {
		e.Fatalf("the sessions coming due by %v are %+v, want the first three", by, got)
	}
	if n := len(e.due("", now, true)); n != 0 {
		e.Fatalf("%d sessions are due now; the forecast is not of sessions due", n)
	}
	early := allPages(e.penv, 2, func(pg master.Page) ([]tenant.DueSession, string, error) {
		return e.p.DueSessions(e.ctx, tenant.DueFilter{Now: now, Before: T0.Add(399 * day)}, pg)
	})
	if len(early) != 0 {
		e.Fatalf("the sessions coming due before the first due time are %+v", early)
	}
}

// chosen names sessions of sub-01 by their labels.
func chosen(sessions ...string) []label.Path {
	out := make([]label.Path, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, label.Path{Subject: "sub-01", Session: s})
	}
	return out
}

// testDisposalChosen guards a disposal of sessions chosen: its preview
// lists exactly those and counts the rest of the rule's due sessions as not
// listed or held; a session chosen that is held, or not due under the rule,
// refuses it; its token binds the set (a token of the rule's oldest due, a
// chosen token sent without its sessions or with others, are refused) and
// queues a job of exactly the session chosen.
func testDisposalChosen(e *tenv) {
	now := e.disposalSetup()
	e.place(tenant.HoldTarget{Subject: "sub-01", Session: "ses-2"}, "audit", 10)
	p, err := e.p.PreviewChosenDisposal(e.ctx, "d", chosen("ses-3"), now)
	e.ok("PreviewChosenDisposal", err)
	if len(p.Sessions) != 1 || p.Sessions[0].StudyUID != uidOf(1, 3) || p.NotListed != 1 || p.Held != 1 || !p.Chosen || p.Counts.Sessions != 1 {
		e.Fatalf("a preview of ses-3 is %+v", p)
	}
	_, err = e.p.PreviewChosenDisposal(e.ctx, "d", chosen("ses-2"), now)
	if !errors.Is(err, tenant.ErrHeld) || fault.KindOf(err) != fault.Precondition {
		e.Fatalf("a preview of a held session answers %v, want the hold's refusal", err)
	}
	_, err = e.p.PreviewChosenDisposal(e.ctx, "d", chosen("ses-1", "ses-9"), now)
	if !errors.Is(err, tenant.ErrNotDue) {
		e.Fatalf("a preview of a session not due answers %v, want not due", err)
	}
	_, err = e.p.PreviewChosenDisposal(e.ctx, "d", chosen("ses-3"), e.sessionTimes(3).Due.Add(-time.Minute))
	if !errors.Is(err, tenant.ErrNotDue) {
		e.Fatalf("a preview of a session before its due time answers %v, want not due", err)
	}
	_, err = e.p.PreviewChosenDisposal(e.ctx, "d", chosen("ses-3", "SES-3"), now)
	e.wantKind("a preview naming one session twice", err, fault.Invalid)

	whole, err := e.p.PreviewDisposal(e.ctx, "d", 1, now)
	e.ok("PreviewDisposal", err)
	queue := func(confirm string, sessions []label.Path) (tenant.Job, tenant.DisposalPreview, bool, error) {
		return e.p.QueueDispose(e.ctx, tenant.DisposeQueue{ID: e.id("j"), Rule: "d", Reason: "withdrawn", Confirm: confirm, KeyID: "k-admin",
			Sessions: sessions, Now: now.Add(time.Minute)}, e.audit(), nil)
	}
	_, _, _, err = queue(whole.Confirm, chosen("ses-1"))
	e.wantKind("the token of the rule's oldest due sent with a session chosen", err, fault.Precondition)
	_, _, _, err = queue(p.Confirm, nil)
	e.wantKind("a chosen token sent without its sessions", err, fault.Precondition)
	_, _, _, err = queue(p.Confirm, chosen("ses-1"))
	e.wantKind("a chosen token sent with another session", err, fault.Precondition)
	j, listed, made, err := queue(p.Confirm, chosen("ses-3"))
	e.ok("QueueDispose of the session chosen", err)
	if !made || len(listed.Sessions) != 1 || listed.Sessions[0].StudyUID != uidOf(1, 3) {
		e.Fatalf("the disposal queued (made %v) lists %+v, want ses-3 alone", made, listed.Sessions)
	}
	dj, err := e.p.DisposeJob(e.ctx, j.ID)
	e.ok("DisposeJob", err)
	if len(dj.Sessions) != 1 || dj.Sessions[0].StudyUID != uidOf(1, 3) {
		e.Fatalf("the dispose job lists %+v, want ses-3 alone", dj.Sessions)
	}
}
