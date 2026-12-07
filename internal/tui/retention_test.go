// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// retentionSetup is a tenant with a storage, and two studies due, one held.
func retentionSetup(f *fakeserver.Server) {
	addTenants(f, 1)
	f.CreateStorage("t000", &v1.Storage{Name: "main"})
	f.AddDueStudy("t000", &v1.DueStudy{PatientLabel: "pat-1", StudyLabel: "stu-1", Rule: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_DELETE,
		DueTime: timestamppb.New(fixedNow.AddDate(0, -1, 0)), Instances: 120, Bytes: 50 << 20})
	f.AddDueStudy("t000", &v1.DueStudy{PatientLabel: "pat-2", StudyLabel: "stu-1", Rule: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_DELETE,
		DueTime: timestamppb.New(fixedNow.AddDate(0, -1, 0)), Held: true, Instances: 3, Bytes: 1024})
}

// ruleToPreview drives the add steps from the retention summary as far as the
// check: the name, every study, the periods and the action. It leaves the
// check on top, with nothing saved.
func ruleToPreview(r *rig, name, keep, due string, deletes bool) {
	r.t.Helper()
	r.key("a")
	r.typeText(name)
	r.key("tab", "enter")
	if keep != "" {
		r.typeText(keep)
	}
	r.key("tab")
	if due != "" {
		r.typeText(due)
	}
	r.key("tab")
	if deletes {
		r.key("right")
	}
	r.key("enter")
}

// addSevenYears adds the rule the retention tests work on, through the steps
// and the typed name its delete action asks for, and lands on its screen.
func addSevenYears(r *rig) {
	r.t.Helper()
	ruleToPreview(r, "seven-years", "7y", "10y", true)
	r.key("s")
	r.typeText("seven-years")
	r.key("enter")
	r.expect("Rule seven-years")
}

// storedRules asks the server for the tenant's rules, as curl would.
func storedRules(r *rig, tenant string) []*v1.RetentionRule {
	r.t.Helper()
	res, err := r.m.c.client.Retention.ListRetentionRules(context.Background(), &v1.ListRetentionRulesRequest{Tenant: tenant, PageSize: 100})
	if err != nil {
		r.t.Fatalf("listing the rules: %v", err)
	}
	return res.GetRules()
}

// TestRuleIsSavedOnlyAfterItsPreview guards the add steps: the check is the
// server's own answer to a validate-only create, whose numbers are shown as
// they came; nothing is stored while the check is on screen or when the steps
// are left; the save is its own step, a rule that deletes asks for its name
// first, and the create that stores it carries an idempotency key.
func TestRuleIsSavedOnlyAfterItsPreview(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, retentionSetup)
		r.key("enter", "enter", "i")
		r.expect("Retention of t000")
		ruleToPreview(r, "seven-years", "7y", "10y", true)
		r.expect("Create a retention rule", "what it would make due", "Due now after the change", "2 studies")
		r.expectWhole("seven-years", "7y", "10y", "delete", "save the rule", "cancel, saving nothing")
		req, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/CreateRetentionRule").(*v1.CreateRetentionRuleRequest)
		if !req.GetValidateOnly() || req.GetRule().GetName() != "seven-years" {
			t.Fatalf("the check was not a validate-only create of the rule: %v", req)
		}
		if n := len(storedRules(r, "t000")); n != 0 {
			t.Fatalf("%d rules stored while the check is on screen", n)
		}

		// Leaving the check saves nothing.
		r.key("x")
		r.expect("Retention of t000")
		if n := len(storedRules(r, "t000")); n != 0 {
			t.Fatalf("%d rules stored after the steps were left", n)
		}

		// The save: the name is typed first because the rule deletes.
		ruleToPreview(r, "seven-years", "7y", "10y", true)
		r.key("s")
		r.expect("Save rule seven-years that deletes", "What the check showed is not a delete")
		r.key("enter")
		r.expect("not done: type seven-years exactly")
		if n := len(storedRules(r, "t000")); n != 0 {
			t.Fatalf("%d rules stored with the name not typed", n)
		}
		r.typeText("seven-years")
		r.key("enter")
		r.expect("Rule seven-years", "7y", "10y")
		got := storedRules(r, "t000")
		if len(got) != 1 || got[0].GetName() != "seven-years" || got[0].GetAction() != v1.RetentionAction_RETENTION_ACTION_DELETE {
			t.Fatalf("the stored rules: %v", got)
		}
		saved, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/CreateRetentionRule").(*v1.CreateRetentionRuleRequest)
		if saved.GetValidateOnly() || saved.GetIdempotencyKey() == "" {
			t.Fatalf("the save was a validate-only create, or sent no idempotency key: %v", saved)
		}
	})
}

// TestEnterAtTheEndOfTheStepsSavesNothing guards the cursor of the check: it
// starts on the key that changes the values, so an enter pressed again after
// the check goes back to the values and saves no rule.
func TestEnterAtTheEndOfTheStepsSavesNothing(t *testing.T) {
	r := newRig(t, 120, 40, retentionSetup)
	r.key("enter", "enter", "i")
	ruleToPreview(r, "review-all", "1y", "2y", false)
	r.expect("what it would make due", "› e change the values")
	r.key("enter")
	r.expect("periods and action")
	if n := len(storedRules(r, "t000")); n != 0 {
		t.Fatalf("%d rules stored by an enter", n)
	}
}

// TestRuleReviewSavesWithoutATypedName guards that a rule that only reviews
// is saved by the save key alone, and a period that is not one is refused on
// the form before anything is sent.
func TestRuleReviewSavesWithoutATypedName(t *testing.T) {
	r := newRig(t, 120, 40, retentionSetup)
	r.key("enter", "enter", "i", "a")
	r.typeText("review-all")
	r.key("tab", "enter")
	checks := r.calls("CreateRetentionRule")
	r.put(lblRuleKeep, "seven")
	r.submit()
	r.expect("Keep at least: ", "is not a period")
	if r.calls("CreateRetentionRule") != checks {
		t.Fatalf("a check was asked for with a period that is not one")
	}
	r.focus(lblRuleKeep)
	r.key("ctrl+u")
	r.typeText("1y")
	r.put(lblRuleDue, "2y")
	r.submit()
	r.expect("what it would make due")
	r.key("s")
	r.expect("Rule review-all")
	if got := storedRules(r, "t000"); len(got) != 1 || got[0].GetAction() != v1.RetentionAction_RETENTION_ACTION_REVIEW {
		t.Fatalf("the stored rules: %v", got)
	}
}

// TestRuleChangeSendsOnlyWhatChangedWithItsEtag guards a change: its steps
// start from the rule as stored, the check is a validate-only update, the
// save names only the field that changed and the etag the rule had when it was
// read, and a rule that changed meanwhile is refused with a line saying to open
// it again.
func TestRuleChangeSendsOnlyWhatChangedWithItsEtag(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		retentionSetup(f)
		f.AddRetentionRule("t000", &v1.RetentionRule{Name: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_REVIEW,
			KeepAtLeast: &v1.RetentionPeriod{Years: 7}, DisposeAfter: &v1.RetentionPeriod{Years: 10}})
	}
	r := newRig(t, 120, 40, setup)
	r.key("enter", "enter", "i", "r", "enter")
	r.expect("Rule seven-years")
	r.key("e")
	r.expect("Change rule seven-years: what it matches")
	r.key("enter")
	r.expect("Change rule seven-years: periods and action")
	r.key("tab", "ctrl+u")
	r.typeText("12y")
	r.key("tab", "enter")
	r.expect("Change rule seven-years", "what it would make due")
	check, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/UpdateRetentionRule").(*v1.UpdateRetentionRuleRequest)
	if !check.GetValidateOnly() {
		t.Fatalf("the check of a change was not validate-only: %v", check)
	}
	if got := storedRules(r, "t000")[0].GetDisposeAfter().GetYears(); got != 10 {
		t.Fatalf("the rule was changed to %d years by its check", got)
	}

	// Another admin changes the rule while the check is open: the save is refused.
	_, err := r.m.c.client.Retention.UpdateRetentionRule(context.Background(), &v1.UpdateRetentionRuleRequest{Tenant: "t000",
		Rule:       &v1.RetentionRule{Name: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_REVIEW},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"action"}}})
	if err != nil {
		t.Fatalf("the other change: %v", err)
	}
	r.key("s")
	r.expect("not saved: the rule changed since you opened it")
	if got := storedRules(r, "t000")[0].GetDisposeAfter().GetYears(); got != 10 {
		t.Fatalf("a stale save changed the rule to %d years", got)
	}
	r.key("x")

	// Opened again, the save goes through with only the changed field.
	r.expect("Rule seven-years")
	r.key("esc", "enter")
	r.expect("Rule seven-years")
	etag := storedRules(r, "t000")[0].GetEtag()
	r.key("e", "enter", "tab", "ctrl+u")
	r.typeText("12y")
	r.key("tab", "enter")
	r.key("s")
	r.expect("Rule seven-years", "12y")
	saved, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/UpdateRetentionRule").(*v1.UpdateRetentionRuleRequest)
	if saved.GetValidateOnly() || strings.Join(saved.GetUpdateMask().GetPaths(), ",") != "dispose_after" || saved.GetEtag() != etag {
		t.Fatalf("the saved change names %v with etag %q, want only dispose_after with %q", saved.GetUpdateMask().GetPaths(), saved.GetEtag(), etag)
	}
}

// TestRemovingARuleShowsWhatBecomesDue guards a removal: it first shows the
// server's own preview of the removal (a validate-only delete), what
// stays kept until the notice ends, then asks for the rule's name; the rule
// stays until the name is typed.
func TestRemovingARuleShowsWhatBecomesDue(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		retentionSetup(f)
		f.AddRetentionRule("t000", &v1.RetentionRule{Name: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_REVIEW,
			KeepAtLeast: &v1.RetentionPeriod{Years: 7}, DisposeAfter: &v1.RetentionPeriod{Years: 10}})
	}
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, setup)
		r.key("enter", "enter", "i", "r", "enter", "d")
		r.expect("Remove rule seven-years", "What removing it changes", "Become due when the notice ends")
		req, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/DeleteRetentionRule").(*v1.DeleteRetentionRuleRequest)
		if !req.GetValidateOnly() {
			t.Fatalf("the removal preview was not validate-only: %v", req)
		}
		if len(storedRules(r, "t000")) != 1 {
			t.Fatalf("the rule was removed by its preview")
		}
		r.key("d")
		r.expect("Delete rule seven-years")
		r.key("enter")
		r.expect("not done: type seven-years exactly")
		r.typeText("seven-year")
		r.key("enter")
		if len(storedRules(r, "t000")) != 1 {
			t.Fatalf("a removal was sent with the name half typed")
		}
		r.typeText("s")
		r.key("enter")
		if len(storedRules(r, "t000")) != 0 {
			t.Fatalf("the removal was not sent")
		}
		r.expect("retention rule seven-years removed")
	})
}

// TestRetentionSummaryShowsTheForecastAndWhatComesDue guards the summary: the
// months come from the server's preview of the first rule (one request that
// changes nothing), drawn as bars with the zone named; the coming-due lists ask
// the server for the studies due within 30, 90 and 365 days, and offer no
// disposal, because what is not due yet is not disposed of.
func TestRetentionSummaryShowsTheForecastAndWhatComesDue(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		retentionSetup(f)
		f.AddRetentionRule("t000", &v1.RetentionRule{Name: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_REVIEW,
			DisposeAfter: &v1.RetentionPeriod{Years: 10}})
		f.AddDueStudy("t000", &v1.DueStudy{PatientLabel: "pat-3", StudyLabel: "stu-1", Rule: "seven-years", DueTime: timestamppb.New(fixedNow.AddDate(0, 0, 10)), Instances: 5, Bytes: 4096})
		f.AddDueStudy("t000", &v1.DueStudy{PatientLabel: "pat-4", StudyLabel: "stu-1", Rule: "seven-years", DueTime: timestamppb.New(fixedNow.AddDate(0, 0, 60)), Instances: 6, Bytes: 8192})
		f.AddDueStudy("t000", &v1.DueStudy{PatientLabel: "pat-5", StudyLabel: "stu-1", Rule: "seven-years", DueTime: timestamppb.New(fixedNow.AddDate(0, 0, 200)), Instances: 7, Bytes: 8192})
		f.SetRetentionStatus("t000", &v1.RetentionStatus{Rules: 1, LastPassTime: timestamppb.New(fixedNow.Add(-time.Hour)), NextPassTime: timestamppb.New(fixedNow.Add(23 * time.Hour)),
			StudiesDue: 2, StudiesDueHeld: 1, ClockStep: durationpb.New(0)})
	}
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, setup)
		r.key("enter", "enter", "i")
		r.expect("Retention of t000", "Coming due by month", "Next pass")
		r.expectWhole("UTC", "2026-11", "2026-12")
		check, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/UpdateRetentionRule").(*v1.UpdateRetentionRuleRequest)
		if !check.GetValidateOnly() {
			t.Fatalf("the forecast changed a rule: %v", check)
		}
		if got := storedRules(r, "t000")[0]; got.GetEtag() == "" || got.GetDisposeAfter().GetYears() != 10 {
			t.Fatalf("the forecast changed the rule: %v", got)
		}

		r.key("m")
		r.expect("Studies coming due in t000 within 30 days", "pat-3/stu-1")
		r.refuse("pat-4/stu-1", "pat-5/stu-1")
		due, _ := r.fake.LastRequest("/nopacs.v1.RetentionService/ListDueStudies").(*v1.ListDueStudiesRequest)
		if got := due.GetDueBefore().AsTime(); !got.Equal(fixedNow.AddDate(0, 0, 30)) {
			t.Fatalf("due_before is %v, want 30 days after now", got)
		}
		r.key("x")
		r.refuse("Dispose of")
		r.key("esc", "o")
		r.expect("within 90 days", "pat-3/stu-1", "pat-4/stu-1")
		r.refuse("pat-5/stu-1")
		r.key("esc", "y")
		r.expect("within 365 days", "pat-3/stu-1", "pat-4/stu-1", "pat-5/stu-1")
		r.expect("nopacs retention due t000 --before 365d")
	})
}

// TestRetentionRulesFollowTheRole guards what a caller is offered: a reader
// sees the summary and the rules, a forecast it may not ask for says why,
// and the keys that add, change, remove or dispose are not on its screens.
func TestRetentionRulesFollowTheRole(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		retentionSetup(f)
		f.AddRetentionRule("t000", &v1.RetentionRule{Name: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_REVIEW, DisposeAfter: &v1.RetentionPeriod{Years: 10}})
		f.SetRetentionStatus("t000", &v1.RetentionStatus{Rules: 1})
	}
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, setup)
	r.key("i")
	r.expect("Retention of t000", "forecast")
	r.refuse("a add a rule", "c confirm clock")
	if n := r.calls("UpdateRetentionRule"); n != 0 {
		t.Fatalf("a reader's forecast asked to update a rule %d times", n)
	}
	r.key("r")
	r.expect("Retention rules of t000", "seven-years")
	r.refuse("a add a rule", "d remove")
	r.key("enter")
	r.expect("Rule seven-years")
	r.refuse("e change", "d remove", "dispose")

	// A masked key is a reader here too: nothing changes under it.
	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, maskedKeySetup(setup))
	r.key("i")
	r.expect("Retention of t000")
	r.key("r", "enter")
	r.expect("Rule seven-years")
}

// TestDisposeShowsItsPreviewAndNeedsTheRuleNameTyped guards a disposal: the
// reason comes first, then the preview lists what would be deleted with the
// token, then the rule's name must be typed, and only then is the job queued;
// data that fell due after the preview makes the server refuse the token.
func TestDisposeShowsItsPreviewAndNeedsTheRuleNameTyped(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, retentionSetup)
		r.key("enter", "enter", "i")
		addSevenYears(r)
		r.key("x")
		r.expect("Dispose of what is due under seven-years", "Nothing is deleted until you confirm it there")
		r.key("enter")
		r.expect("say why the studies are disposed of")
		if r.calls("Dispose") != 0 {
			t.Fatalf("a preview was asked for with no reason")
		}
		r.typeText("retention period over")
		r.key("enter")
		r.expect("Dispose under seven-years", "─ Disposal ")
		r.expectWhole("1 listed", "1 held and", "dp.seven-years.1", "pat-1/stu-1")
		r.expectRow("Studies", "1 listed")
		r.expectRow("Confirm token", "dp.seven-years.1")
		r.refuse("pat-2")
		if got := r.calls("Dispose"); got != 1 {
			t.Fatalf("Dispose was called %d times for the preview, want 1", got)
		}

		// A study falls due after the preview: the server refuses its token.
		r.key("c")
		r.expect("Delete 1 studies under seven-years", "exactly the studies the preview listed")
		r.fake.AddDueStudy("t000", &v1.DueStudy{PatientLabel: "pat-3", StudyLabel: "stu-1", Rule: "seven-years", DueTime: timestamp(-1)})
		r.key("enter")
		r.expect("not done: type seven-years exactly")
		r.typeText("seven-years")
		r.key("enter")
		r.expect("retention dispose: the confirm token does not match")
		if got := r.calls("Dispose"); got != 2 {
			t.Fatalf("Dispose was called %d times, want 2 (the preview and the refused token)", got)
		}
		r.key("esc", "esc")
		r.key("x")
		r.typeText("retention period over")
		r.key("enter")
		r.expect("dp.seven-years.2", "2 listed")
		r.key("c")
		r.typeText("seven-years")
		r.key("enter")
		r.expect("Job job_1", "disposal queued as job job_1")
		if dj := r.fake.Job("t000", "job_1").GetDispose(); dj.GetRule() != "seven-years" || dj.GetReason() != "retention period over" || dj.GetStudies() != 2 {
			t.Errorf("the dispose job: %v", dj)
		}
	})
}

// TestDueRowDisposesOnlyItsStudy guards the due list's two disposals: x
// on a row disposes of that study alone (its preview lists it and no
// other, and the confirmation sends the session with the token), while X
// still offers the rule's whole due set.
func TestDueRowDisposesOnlyItsStudy(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		retentionSetup(f)
		f.AddDueStudy("t000", &v1.DueStudy{PatientLabel: "pat-3", StudyLabel: "stu-1", Rule: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_DELETE,
			DueTime: timestamppb.New(fixedNow.AddDate(0, -1, 0)), Instances: 7, Bytes: 2048})
	})
	r.key("enter", "enter", "i")
	addSevenYears(r)
	r.key("n")
	r.expect("Studies due in t000 under seven-years", "pat-3/stu-1")
	r.key("down", "down", "X")
	r.expect("Dispose of what is due under seven-years")
	r.key("esc")
	r.key("x")
	r.expect("Dispose of study pat-3/stu-1 under seven-years", "Only this study is disposed of")
	r.typeText("consent withdrawn")
	r.key("enter")
	r.expectRow("Studies", "1 listed")
	r.expectWhole("pat-3/stu-1", "dp.seven-years.1.chosen")
	r.refuse("pat-1/stu-1")
	r.key("c")
	r.typeText("seven-years")
	r.key("enter")
	r.expect("Job job_1", "disposal queued as job job_1")
	if dj := r.fake.Job("t000", "job_1").GetDispose(); dj.GetStudies() != 1 || dj.GetReason() != "consent withdrawn" {
		t.Errorf("the dispose job of one study: %v", dj)
	}
}

// TestDueListAndRetentionClock guards the due studies, held ones marked, and
// the clock: the retention summary says it is paused, and the confirmation
// takes the time the person typed with its offset, refusing one that is not a
// time.
func TestDueListAndRetentionClock(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		retentionSetup(f)
		f.SetRetentionStatus("t000", &v1.RetentionStatus{Rules: 1, StudiesDue: 2, StudiesDueHeld: 1, Paused: true, PauseReason: "clock jumped",
			ClockStep: durationpb.New(72 * time.Hour), ActiveHolds: 1})
	})
	r.key("enter", "enter", "i")
	r.expect("Retention of t000", "─ Clock ", "─ Due ", "2 studies due", "to dispose ██████████ 1", "held       ██████████ 1")
	r.expectRow("State", "○ paused: clock jumped")
	r.expectRow("Clock step", "3 days")
	r.expectRow("Active", "1")
	r.key("n")
	r.expect("Studies due in t000", "pat-1/stu-1", "pat-2/stu-1", "held", "50.0 MiB")
	r.key("esc", "c")
	r.expect("Confirm the time for t000", "type it with its offset")
	clocks := r.calls("ConfirmClock")
	r.typeText("noon")
	r.key("tab", "enter")
	r.expect("type a time with its offset")
	r.key("up", "ctrl+u")
	r.typeText("2026-11-17T12:01:00Z")
	r.key("enter", "enter")
	r.expect("say why the time is right")
	r.typeText("read from the site clock")
	r.key("enter")
	if r.calls("ConfirmClock") != clocks+1 {
		t.Fatalf("the confirmation was not sent")
	}
	r.expect("Retention of t000", "time confirmed; retention resumes")
	r.expectRow("State", "● running")
}

// TestRetentionClocksShowEveryTenantAndConfirmForAllPaused guards the
// installation's view of retention: the tenant's own summary shows one
// tenant, so the installation's list shows which of all of them are paused and
// why; enter opens one tenant's state, and the confirmation of the time resumes
// every paused tenant in one request, naming how many, with the same checks of
// the time and the reason. A tenant's admin is not offered it.
func TestRetentionClocksShowEveryTenantAndConfirmForAllPaused(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		addTenants(f, 3)
		f.SetRetentionStatus("t000", &v1.RetentionStatus{Rules: 1, StudiesDue: 2, Paused: true, PauseReason: "clock jumped"})
		f.SetRetentionStatus("t001", &v1.RetentionStatus{Rules: 2, StudiesDue: 5, LastPassTime: timestamp(-3)})
		f.SetRetentionStatus("t002", &v1.RetentionStatus{Rules: 1, Paused: true, PauseReason: "clock jumped"})
	}
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, setup)
		r.key("5")
		r.expect("Retention clocks  [3 rows]", "t000", "PAUSED: clock jumped", "t001", "running", "t002")

		r.key("enter")
		r.expect("Retention of t000", "paused: clock jumped")
		r.key("esc")

		r.key("c")
		r.expect("Confirm the time for every paused tenant", "Every tenant paused resumes",
			"Paused on the screen you came from (2): t000, t002", "The server resumes every tenant paused when it handles the request")
		clocks := r.calls("ConfirmClock")
		r.typeText("noon")
		r.key("tab", "enter")
		r.expect("type a time with its offset")
		r.key("up", "ctrl+u")
		r.typeText("2026-11-17T12:01:00Z")
		r.key("enter", "enter")
		r.expect("say why the time is right")
		if r.calls("ConfirmClock") != clocks {
			t.Fatalf("a confirmation was sent without a reason")
		}
		r.typeText("read from the site clock")
		r.key("enter")
		if r.calls("ConfirmClock") != clocks+1 {
			t.Fatalf("one confirmation for every paused tenant was not sent once")
		}
		r.expect("Retention clocks", "time confirmed for 2 tenant(s); retention resumes")
		r.refuse("PAUSED")

		// A time more than five minutes off is refused by the server, on the form.
		r.key("c")
		r.typeText("2026-11-17T18:00:00Z")
		r.key("tab")
		r.typeText("misread")
		r.key("enter")
		r.expect("Confirm the time for every paused tenant")
	})
	r := newKeyRig(t, 120, 30, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_ADMIN}}, setup)
	r.expect("Tenants")
	r.refuse("Retention")
}

// TestRetentionSummaryIsTheTenantsOwn guards the one-tenant summary: its state
// is searched for in the answer by the tenant's name, and an answer that holds
// none is said so and not shown as a retention with no rules.
func TestRetentionSummaryIsTheTenantsOwn(t *testing.T) {
	r := newRig(t, 120, 30, func(f *fakeserver.Server) {
		retentionSetup(f)
		f.SetRetentionStatus("t000", &v1.RetentionStatus{Rules: 3})
	})
	r.key("enter", "enter", "i")
	r.expect("Retention of t000")
	r.expectRow("Rules", "3")
	r = newRig(t, 120, 30, retentionSetup)
	r.key("enter", "enter", "i")
	r.expect("the server answered no retention state for tenant t000")
}

// TestRetentionScreensDrawWithoutColor guards that the retention screens draw
// whole with color off, as NO_COLOR asks: no escape sequence reaches a frame
// of the summary, a rule's check or a hold's summary.
func TestRetentionScreensDrawWithoutColor(t *testing.T) {
	setup := func(f *fakeserver.Server) {
		retentionSetup(f)
		catalogSetup(f)
		f.AddRetentionRule("t000", &v1.RetentionRule{Name: "seven-years", Action: v1.RetentionAction_RETENTION_ACTION_REVIEW, DisposeAfter: &v1.RetentionPeriod{Years: 10}})
	}
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, setup)
		r.key("enter", "enter", "i")
		for _, frame := range r.frames {
			if strings.Contains(frame, "\x1b") {
				t.Fatalf("a frame holds an escape sequence:\n%q", frame)
			}
		}
		r.key("r", "enter")
		for _, frame := range r.frames {
			if strings.Contains(frame, "\x1b") {
				t.Fatalf("a frame holds an escape sequence:\n%q", frame)
			}
		}
	})
}
