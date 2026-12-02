package api_test

import (
	"context"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sessionOf returns the labels of the first session of subject in the
// archive.
func (c *correctionArchive) sessionOf(t *testing.T, subject string) label.Path {
	t.Helper()
	for _, p := range c.a.scans(t) {
		if p.Subject == subject {
			return label.Path{Subject: p.Subject, Session: p.Session}
		}
	}
	t.Fatalf("the archive holds no session of %s", subject)
	return label.Path{}
}

// chosenDispose is a call of Dispose on lab1 of the sessions chosen.
func chosenDispose(rule, confirm string, validate bool, sessions ...*v1.ChosenSession) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.retention.Dispose, &v1.DisposeRequest{Tenant: "lab1", Rule: rule, Reason: "consent withdrawn", Confirm: confirm,
			ValidateOnly: validate, Sessions: sessions})
	}
}

// TestDisposeChosenSessions guards a disposal of sessions chosen: its
// preview lists exactly the session named, by labels or by its stable id,
// and counts the other due session as not listed; the disposal with its
// token queues a job of that session alone, and the same token and session
// sent again answer that job; a session that does not exist
// is not found, one held is refused with HELD, one named by both id and
// labels is invalid, and the token of a preview of the whole rule is
// refused for a disposal of a session chosen.
func TestDisposeChosenSessions(t *testing.T) {
	c := newCorrectionArchive(t)
	mustAddRule(t, c.env, &v1.RetentionRule{Name: "trial7", DisposeAfter: days(1)})
	c.advance(31 * 24 * time.Hour)
	mr, ct := c.sessionOf(t, c.subject), c.sessionOf(t, c.other)
	sess := mustCall[*v1.GetSessionResponse](t, "session", call(c.as(local).catalog.GetSession,
		&v1.GetSessionRequest{Tenant: "lab1", SubjectLabel: mr.Subject, SessionLabel: mr.Session})).GetSession()
	if sess.GetId() == "" {
		t.Fatalf("the session has no stable id: %v", sess)
	}
	byLabels := &v1.ChosenSession{SubjectLabel: mr.Subject, SessionLabel: mr.Session}
	var token, whole, job string
	c.run(t, []tcase{
		{name: "a preview of the rule", as: c.lab1Admin, call: disposeCall("trial7", "consent withdrawn", "", true, 0),
			check: func(t *testing.T, o outcome) { whole = o.res.(*v1.DisposeResponse).GetPreview().GetConfirm() }},
		{name: "a preview of one session", as: c.lab1Admin, call: chosenDispose("trial7", "", true, byLabels),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "trial7", details: map[string]string{"validate_only": "true",
				"sessions_chosen": "1", "sessions": "1"}},
			check: func(t *testing.T, o outcome) {
				p := o.res.(*v1.DisposeResponse).GetPreview()
				token = p.GetConfirm()
				if len(p.GetSessions()) != 1 || p.GetSessions()[0].GetSessionLabel() != mr.Session || p.GetSessionsNotListed() != 1 || token == "" {
					t.Errorf("the preview of one session is %v", p)
				}
			}},
		{name: "the rule's token for the session", as: c.lab1Admin, call: func(cl clients) outcome {
			return chosenDispose("trial7", whole, false, byLabels)(cl)
		}, code: connect.CodeFailedPrecondition},
		{name: "a session the tenant does not hold", as: c.lab1Admin,
			call: chosenDispose("trial7", "", true, &v1.ChosenSession{SubjectLabel: mr.Subject, SessionLabel: "nope"}), code: connect.CodeNotFound},
		{name: "a session by its id and labels", as: c.lab1Admin,
			call: chosenDispose("trial7", "", true, &v1.ChosenSession{SubjectLabel: mr.Subject, SessionLabel: mr.Session, Id: sess.GetId()}),
			code: connect.CodeInvalidArgument, msg: "sessions[0].id"},
		{name: "a session named twice", as: c.lab1Admin, call: chosenDispose("trial7", "", true, byLabels, byLabels),
			code: connect.CodeInvalidArgument, msg: "sessions"},
		{name: "the session disposed of, by its id", as: c.lab1Admin, call: func(cl clients) outcome {
			return chosenDispose("trial7", token, false, &v1.ChosenSession{Id: sess.GetId()})(cl)
		}, check: func(t *testing.T, o outcome) {
			job = o.res.(*v1.DisposeResponse).GetJob().GetId()
			if d := o.res.(*v1.DisposeResponse).GetJob().GetDispose(); d.GetSessions() != 1 {
				t.Errorf("the job disposes of %d sessions, want the one chosen", d.GetSessions())
			}
		}},
		{name: "the token and session again: the same job", as: c.lab1Admin, call: func(cl clients) outcome {
			return chosenDispose("trial7", token, false, byLabels)(cl)
		}, check: func(t *testing.T, o outcome) {
			if got := o.res.(*v1.DisposeResponse).GetJob().GetId(); got != job {
				t.Errorf("a repeat answered job %s, the first %s", got, job)
			}
		}},
		{name: "a hold on the other session", as: c.lab1Admin, call: func(cl clients) outcome {
			return call(cl.retention.PlaceHold, &v1.PlaceHoldRequest{Tenant: "lab1", Target: &v1.HoldTarget{SubjectLabel: ct.Subject,
				SessionLabel: ct.Session}, Reason: "audit"})
		}},
		{name: "a held session chosen", as: c.lab1Admin,
			call: chosenDispose("trial7", "", true, &v1.ChosenSession{SubjectLabel: ct.Subject, SessionLabel: ct.Session}),
			code: connect.CodeFailedPrecondition, msg: "HELD"},
	})
}

// TestDisposeChosenNotDue guards the reason of a disposal that chooses a
// session not yet due under its rule: a failed precondition carrying
// NOT_DUE, in the message and as the error's reason, so a client tells it
// from the disposal's other preconditions without reading the message.
func TestDisposeChosenNotDue(t *testing.T) {
	c := newCorrectionArchive(t)
	mustAddRule(t, c.env, &v1.RetentionRule{Name: "trial7", DisposeAfter: days(365)})
	c.advance(31 * 24 * time.Hour)
	mr := c.sessionOf(t, c.subject)
	c.run(t, []tcase{
		{name: "a session not due chosen", as: c.lab1Admin,
			call: chosenDispose("trial7", "", true, &v1.ChosenSession{SubjectLabel: mr.Subject, SessionLabel: mr.Session}),
			code: connect.CodeFailedPrecondition, msg: "NOT_DUE", check: func(t *testing.T, o outcome) {
				if r := reasonOf(t, o); r.Reason != "NOT_DUE" || r.Domain != codes.Domain {
					t.Errorf("error info %+v", r)
				}
			}},
	})
}

// TestRetentionRulePreviewSavesNothing guards validate_only on the changes
// of rules: an add, a set and a removal asked with it answer the rule as
// it would stand and a preview of 12 months, save nothing, and are each
// audited with validate_only; the same changes made after store what the
// preview said is due now.
func TestRetentionRulePreviewSavesNothing(t *testing.T) {
	c := newCorrectionArchive(t)
	mustAddRule(t, c.env, &v1.RetentionRule{Name: "keep", KeepAtLeast: days(1)})
	c.advance(31 * 24 * time.Hour)
	rule := &v1.RetentionRule{Name: "trial7", DisposeAfter: days(1), Action: v1.RetentionAction_RETENTION_ACTION_DELETE}
	get := func(name string) func(clients) outcome {
		return func(cl clients) outcome {
			return call(cl.retention.GetRetentionRule, &v1.GetRetentionRuleRequest{Tenant: "lab1", Name: name})
		}
	}
	var due int64
	c.run(t, []tcase{
		{name: "an add, previewed", as: c.lab1Admin, call: func(cl clients) outcome {
			return call(cl.retention.CreateRetentionRule, &v1.CreateRetentionRuleRequest{Tenant: "lab1", Rule: rule, ValidateOnly: true})
		}, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "trial7", details: map[string]string{"validate_only": "true"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateRetentionRuleResponse)
				p := res.GetPreview()
				due = p.GetSessionsDueNow()
				if res.GetRule().GetName() != "trial7" || len(p.GetMonths()) != 12 || p.GetSessionsDueNowBefore() != 0 || p.GetSessionsChanged() != 2 {
					t.Errorf("the preview of an add is rule %v, preview %v", res.GetRule(), p)
				}
			}},
		{name: "the rule not added", as: c.lab1Reader, call: get("trial7"), code: connect.CodeNotFound},
		{name: "the operator may not preview", as: c.lab1Operator, call: func(cl clients) outcome {
			return call(cl.retention.CreateRetentionRule, &v1.CreateRetentionRuleRequest{Tenant: "lab1", Rule: rule, ValidateOnly: true})
		}, code: connect.CodePermissionDenied},
		{name: "added", as: c.lab1Admin, call: addRule(rule), check: func(t *testing.T, o outcome) {
			if got := o.res.(*v1.CreateRetentionRuleResponse).GetRule().GetSessionsDue(); got != due {
				t.Errorf("the rule added makes %d due now, the preview said %d", got, due)
			}
		}},
		{name: "a set, previewed", as: c.lab1Admin, call: func(cl clients) outcome {
			return call(cl.retention.UpdateRetentionRule, &v1.UpdateRetentionRuleRequest{Tenant: "lab1", ValidateOnly: true,
				Rule: &v1.RetentionRule{Name: "trial7", DisposeAfter: years(5)}, UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"dispose_after"}}})
		}, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "trial7", details: map[string]string{"validate_only": "true"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.UpdateRetentionRuleResponse)
				if res.GetRule().GetDisposeAfter().GetYears() != 5 || res.GetPreview().GetSessionsDueNow() != 0 {
					t.Errorf("the preview of a set is rule %v, preview %v", res.GetRule(), res.GetPreview())
				}
			}},
		{name: "the rule unchanged", as: c.lab1Reader, call: get("trial7"), check: func(t *testing.T, o outcome) {
			if r := o.res.(*v1.GetRetentionRuleResponse).GetRule(); r.GetDisposeAfter().GetDays() != 1 {
				t.Errorf("after a preview of a set the rule is %v", r)
			}
		}},
		{name: "a removal, previewed", as: c.lab1Admin, call: func(cl clients) outcome {
			return call(cl.retention.DeleteRetentionRule, &v1.DeleteRetentionRuleRequest{Tenant: "lab1", Name: "trial7", ValidateOnly: true})
		}, audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "trial7", details: map[string]string{"validate_only": "true"}},
			check: func(t *testing.T, o outcome) {
				p := o.res.(*v1.DeleteRetentionRuleResponse).GetPreview()
				if p.GetSessionsDueNowBefore() != due || p.GetSessionsDueNow() != 0 {
					t.Errorf("the preview of a removal is %v", p)
				}
			}},
		{name: "the rule not removed", as: c.lab1Reader, call: get("trial7")},
		{name: "a removal of a rule not there, previewed", as: c.lab1Admin, call: func(cl clients) outcome {
			return call(cl.retention.DeleteRetentionRule, &v1.DeleteRetentionRuleRequest{Tenant: "lab1", Name: "none", ValidateOnly: true})
		}, code: connect.CodeNotFound},
	})
}

// TestDueBeforeAndNextPass guards the forecast and the schedule a person
// reads: ListDueSessions with due_before answers the sessions coming due by
// then, though none is due now, and the retention status answers the next
// daily pass a day after the last, absent before the first.
func TestDueBeforeAndNextPass(t *testing.T) {
	c := newCorrectionArchive(t)
	mustAddRule(t, c.env, &v1.RetentionRule{Name: "trial7", DisposeAfter: days(60)})
	list := func(before *timestamppb.Timestamp) []*v1.DueSession {
		return mustCall[*v1.ListDueSessionsResponse](t, "due", call(c.as(c.lab1Reader).retention.ListDueSessions,
			&v1.ListDueSessionsRequest{Tenant: "lab1", DueBefore: before})).GetSessions()
	}
	if got := list(nil); len(got) != 0 {
		t.Fatalf("sessions due now: %v", got)
	}
	// The fixture archives a few days into the test clock, so both sessions
	// come due within 70 days.
	if got := list(timestamppb.New(c.now().Add(70 * 24 * time.Hour))); len(got) != 2 {
		t.Errorf("the sessions coming due in 70 days are %v, want both", got)
	}
	if got := list(timestamppb.New(c.now().Add(24 * time.Hour))); len(got) != 0 {
		t.Errorf("the sessions coming due tomorrow are %v, want none", got)
	}
	o := call(c.as(c.lab1Reader).retention.ListDueSessions, &v1.ListDueSessionsRequest{Tenant: "lab1",
		DueBefore: &timestamppb.Timestamp{Seconds: 1, Nanos: -1}})
	if connect.CodeOf(o.err) != connect.CodeInvalidArgument {
		t.Errorf("a due_before that is not a time answers %v", o.err)
	}

	status := func() *v1.RetentionStatus {
		res, err := c.as(c.lab1Reader).monitor.GetStatus(context.Background(), &v1.GetStatusRequest{Scope: tenantScope("lab1")})
		if err != nil || len(res.GetTenants()) != 1 {
			t.Fatalf("GetStatus: %v %v", res, err)
		}
		return res.GetTenants()[0].GetRetention()
	}
	if rs := status(); rs.GetNextPassTime() != nil {
		t.Errorf("before the first pass the next is %v, want none", rs.GetNextPassTime())
	}
	st, err := c.registry.Store("lab1")
	if err != nil {
		t.Fatal(err)
	}
	pass := c.now()
	if _, err := st.(tenant.Retention).CheckRetentionClock(context.Background(), tenant.RetentionClockCheck{Now: pass, MaxStep: tenant.DefaultMaxClockStep,
		Notice: tenant.DefaultShortenNotice, Pass: true}); err != nil {
		t.Fatal(err)
	}
	if got := status().GetNextPassTime(); got == nil || !got.AsTime().Equal(pass.Add(24*time.Hour).UTC().Truncate(time.Microsecond)) {
		t.Errorf("after a pass at %v the next is %v, want a day later", pass, got)
	}
}
