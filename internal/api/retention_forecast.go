package api

import (
	"context"
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// What RetentionService answers before a change: the preview of a change of
// rules (validate_only on CreateRetentionRule, UpdateRetentionRule and
// DeleteRetentionRule) and the sessions a disposal is asked to take.

// previewRules answers what the change of rules rc would make due at ch,
// saving nothing, and records the request done with validate_only in its
// details; a refusal is recorded as the change's own would be.
func (c *core) previewRules(ctx context.Context, d access.Decision, st tenant.Store, rs tenant.Retention, facts access.Facts,
	rc tenant.RetentionRuleChange, ch tenant.RetentionChange) (tenant.RetentionPreview, error) {
	if facts.Details == nil {
		facts.Details = map[string]string{}
	}
	facts.Details[detailValidateOnly] = "true"
	pv, err := rs.PreviewRetentionChange(ctx, rc, ch)
	if err != nil {
		return pv, c.failWith(d, st, facts, ruleError(err))
	}
	c.record(d, st, master.OutcomeDone, "", facts)
	return pv, nil
}

// dueCount returns a count of sessions as the contract's two fields.
func dueCount(n tenant.DueCount) (int64, int64) { return n.Sessions, n.Bytes }

// rulePreviewMessage returns a preview of a change of rules as the
// contract writes it.
func rulePreviewMessage(p tenant.RetentionPreview) *v1.RetentionRulePreview {
	m := &v1.RetentionRulePreview{SessionsChanged: p.Changed, SessionsHeldBack: p.HeldBack, NoticeUntil: timestamp(p.NoticeUntil),
		Months: make([]*v1.RetentionDueMonth, 0, len(p.Months)), Sessions: make([]*v1.RetentionSessionChange, 0, len(p.Sessions))}
	m.SessionsDueNow, m.BytesDueNow = dueCount(p.DueNow)
	m.SessionsDueNowBefore, m.BytesDueNowBefore = dueCount(p.DueNowBefore)
	for _, mo := range p.Months {
		dm := &v1.RetentionDueMonth{StartTime: timestamp(mo.Start), EndTime: timestamp(mo.End)}
		dm.Sessions, dm.Bytes = dueCount(mo.After)
		dm.SessionsBefore, dm.BytesBefore = dueCount(mo.Before)
		m.Months = append(m.Months, dm)
	}
	for _, s := range p.Sessions {
		sc := &v1.RetentionSessionChange{SubjectLabel: s.SubjectLabel, SessionLabel: s.SessionLabel, DueTimeBefore: timestamp(s.Before),
			DueTime: timestamp(s.After), Rule: s.Rule, Held: s.Held, Instances: s.Instances, Bytes: s.Bytes}
		if s.Rule != "" {
			sc.Action = actionMessage(s.Action)
		}
		m.Sessions = append(m.Sessions, sc)
	}
	return m
}

// chosenReads is what naming a chosen session reads of the catalog: an id's
// labels, and whether labels name a session.
type chosenReads interface {
	tenant.CatalogIDReads
	tenant.SessionReads
}

// chosenSessions returns the sessions a disposal names, by their labels
// now: an id is turned into the labels the catalog gives its session, and,
// with mustExist, labels must name a session the catalog holds, so a
// session that does not exist is answered not found rather than "not due".
// A disposal's confirmation passes mustExist false: sent again after its
// job deleted the sessions, it must still reach the job its token made.
// None for a disposal of the rule's oldest due.
func chosenSessions(ctx context.Context, r chosenReads, in []*v1.ChosenSession, mustExist bool) ([]label.Path, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > tenant.MaxDisposeSessions {
		return nil, invalid("sessions", "names at most "+strconv.Itoa(tenant.MaxDisposeSessions)+" sessions")
	}
	out := make([]label.Path, 0, len(in))
	for i, s := range in {
		field := "sessions[" + strconv.Itoa(i) + "]"
		path, err := byID(ctx, r, field+".id", s.GetId(), labelsOf(s.GetSubjectLabel(), s.GetSessionLabel(), ""), sessionLevel...)
		if err != nil {
			return nil, err
		}
		if err := label.Check(path.Subject); err != nil {
			return nil, invalid(field+".subject_label", "is a subject's label: "+err.Error())
		}
		if err := label.Check(path.Session); err != nil {
			return nil, invalid(field+".session_label", "is a session's label: "+err.Error())
		}
		if s.GetId() == "" && mustExist {
			if _, err := r.CatalogSession(ctx, path.Subject, path.Session); err != nil {
				if fault.KindOf(err) == fault.NotFound {
					return nil, fault.Wrap(fault.NotFound, err, "the tenant holds no session "+path.Subject+"/"+path.Session+" ("+field+")")
				}
				return nil, err
			}
		}
		out = append(out, path)
	}
	if err := tenant.ValidateChosenSessions(out); err != nil {
		return nil, fieldOf("sessions", err)
	}
	return out, nil
}
