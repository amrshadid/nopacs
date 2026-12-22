// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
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
// DeleteRetentionRule) and the studies a disposal is asked to take.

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

// dueCount returns a count of studies as the contract's two fields.
func dueCount(n tenant.DueCount) (int64, int64) { return n.Studies, n.Bytes }

// rulePreviewMessage returns a preview of a change of rules as the
// contract writes it.
func rulePreviewMessage(p tenant.RetentionPreview) *v1.RetentionRulePreview {
	m := &v1.RetentionRulePreview{StudiesChanged: p.Changed, StudiesHeldBack: p.HeldBack, NoticeUntil: timestamp(p.NoticeUntil),
		Months: make([]*v1.RetentionDueMonth, 0, len(p.Months)), Studies: make([]*v1.RetentionStudyChange, 0, len(p.Studies))}
	m.StudiesDueNow, m.BytesDueNow = dueCount(p.DueNow)
	m.StudiesDueNowBefore, m.BytesDueNowBefore = dueCount(p.DueNowBefore)
	for _, mo := range p.Months {
		dm := &v1.RetentionDueMonth{StartTime: timestamp(mo.Start), EndTime: timestamp(mo.End)}
		dm.Studies, dm.Bytes = dueCount(mo.After)
		dm.StudiesBefore, dm.BytesBefore = dueCount(mo.Before)
		m.Months = append(m.Months, dm)
	}
	for _, s := range p.Studies {
		sc := &v1.RetentionStudyChange{PatientLabel: s.PatientLabel, StudyLabel: s.StudyLabel, DueTimeBefore: timestamp(s.Before),
			DueTime: timestamp(s.After), Rule: s.Rule, Held: s.Held, Instances: s.Instances, Bytes: s.Bytes}
		if s.Rule != "" {
			sc.Action = actionMessage(s.Action)
		}
		m.Studies = append(m.Studies, sc)
	}
	return m
}

// rulePreviewFor returns the preview p as the caller of d is answered it.
// While the tenant's totals are withheld from a masked key
// (maskedTotals), its counts of studies and bytes, now and by month, are
// 0 and marked, since they count studies archived as received too, and
// the studies it lists are those the catalog answers that key (withholds),
// so no label of another is named; a store that cannot vouch for them
// lists none.
func (c *core) rulePreviewFor(ctx context.Context, d access.Decision, st tenant.Store, p tenant.RetentionPreview) *v1.RetentionRulePreview {
	m := rulePreviewMessage(p)
	if !c.maskedTotals(ctx, d, st) {
		return m
	}
	m.StudiesDueNow, m.BytesDueNow, m.StudiesDueNowBefore, m.BytesDueNowBefore = 0, 0, 0, 0
	m.StudiesChanged, m.StudiesHeldBack, m.CountsWithheld = 0, 0, true
	for _, mo := range m.Months {
		mo.Studies, mo.Bytes, mo.StudiesBefore, mo.BytesBefore = 0, 0, 0, 0
	}
	places, ok := st.(catalogPlaces)
	if !ok {
		m.Studies = nil
		return m
	}
	w := withholderFor(ctx, d, places)
	m.Studies = slices.DeleteFunc(m.Studies, func(s *v1.RetentionStudyChange) bool {
		return w.withholds(label.Path{Patient: s.GetPatientLabel(), Study: s.GetStudyLabel()})
	})
	return m
}

// chosenReads is what naming a chosen study reads of the catalog: an id's
// labels, and whether labels name a study.
type chosenReads interface {
	tenant.CatalogIDReads
	tenant.StudyReads
}

// chosenStudies returns the studies a disposal names, by their labels
// now: an id is turned into the labels the catalog gives its study, and,
// with mustExist, labels must name a study the catalog holds, so a
// study that does not exist is answered not found rather than "not due".
// A disposal's confirmation passes mustExist false: sent again after its
// job deleted the studies, it must still reach the job its token made.
// None for a disposal of the rule's oldest due.
func chosenStudies(ctx context.Context, r chosenReads, in []*v1.ChosenStudy, mustExist bool) ([]label.Path, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > tenant.MaxDisposeStudies {
		return nil, invalid("studies", "names at most "+strconv.Itoa(tenant.MaxDisposeStudies)+" studies")
	}
	out := make([]label.Path, 0, len(in))
	for i, s := range in {
		field := "studies[" + strconv.Itoa(i) + "]"
		path, err := byID(ctx, r, field+".id", s.GetId(), labelsOf(s.GetPatientLabel(), s.GetStudyLabel(), ""), studyLevel...)
		if err != nil {
			return nil, err
		}
		if err := label.Check(path.Patient); err != nil {
			return nil, invalid(field+".patient_label", "is a patient's label: "+err.Error())
		}
		if err := label.Check(path.Study); err != nil {
			return nil, invalid(field+".study_label", "is a study's label: "+err.Error())
		}
		if s.GetId() == "" && mustExist {
			if _, err := r.CatalogStudy(ctx, path.Patient, path.Study); err != nil {
				if fault.KindOf(err) == fault.NotFound {
					return nil, fault.Wrap(fault.NotFound, err, "the tenant holds no study "+path.Patient+"/"+path.Study+" ("+field+")")
				}
				return nil, err
			}
		}
		out = append(out, path)
	}
	if err := tenant.ValidateChosenStudies(out); err != nil {
		return nil, fieldOf("studies", err)
	}
	return out, nil
}
