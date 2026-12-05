// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A preview of a change of rules (tenant.Retention.PreviewRetentionChange)
// reads what a change would read (the rules, every study's row and what
// its series arrived through) and computes the times with the port's rules
// and clamp, as storeRetention would store them, in a read transaction that
// writes nothing. So what it answers is what the change, made next at the
// same time, stores.

// PreviewRetentionChange implements tenant.Retention.
func (k Sending) PreviewRetentionChange(ctx context.Context, c tenant.RetentionRuleChange, ch tenant.RetentionChange) (tenant.RetentionPreview,
	error) {
	if err := c.Validate(); err != nil {
		return tenant.RetentionPreview{}, err
	}
	if err := ch.Validate(); err != nil {
		return tenant.RetentionPreview{}, err
	}
	var out tenant.RetentionPreview
	err := k.Host.Read(ctx, "the change of retention rules cannot be previewed", func(tx SendingTx) error {
		var err error
		out, err = k.rulePreviewIn(ctx, tx, c, ch)
		return err
	})
	return out, err
}

// rulePreviewIn makes the preview of c at ch in tx.
func (k Sending) rulePreviewIn(ctx context.Context, tx SendingTx, c tenant.RetentionRuleChange, ch tenant.RetentionChange) (tenant.RetentionPreview,
	error) {
	var err error
	if ch.Now, err = storeTime(ctx, tx, ch.Now); err != nil {
		return tenant.RetentionPreview{}, err
	}
	rules, err := retentionRulesIn(ctx, tx)
	if err != nil {
		return tenant.RetentionPreview{}, err
	}
	changed, patient, err := k.changedRules(ctx, tx, rules, c, ch.Now)
	if err != nil {
		return tenant.RetentionPreview{}, err
	}
	rows, err := retentionRowsIn(ctx, tx, nil)
	if err != nil {
		return tenant.RetentionPreview{}, err
	}
	arrivals, err := arrivalsOf(ctx, tx, "")
	if err != nil {
		return tenant.RetentionPreview{}, err
	}
	facts, err := previewFacts(ctx, tx)
	if err != nil {
		return tenant.RetentionPreview{}, err
	}
	holds, err := activeHolds(ctx, tx)
	if err != nil {
		return tenant.RetentionPreview{}, err
	}
	eff, err := effectiveNow(ctx, tx, ch.Now)
	if err != nil {
		return tenant.RetentionPreview{}, err
	}
	studies := make([]tenant.PreviewStudy, 0, len(arrivals))
	clampedAny := false
	for studyUID, a := range arrivals {
		f, live := facts[studyUID]
		if !live {
			continue
		}
		row, had := rows[studyUID]
		if !had {
			// A study with no row yet gets one started at its earliest
			// held time, as storeRetention makes it; until then nothing is
			// stored, so it is due under no rule.
			var start DBTime
			if _, err := tx.QueryRow(ctx, `SELECT min(i.held_at) FROM instances AS i JOIN series AS sc ON sc.id = i.series_id
				JOIN studies AS s ON s.id = sc.study_id WHERE s.study_uid = ?`, []any{studyUID}, &start); err != nil {
				return tenant.RetentionPreview{}, err
			}
			if start.T.IsZero() {
				start.T = ch.Now
			}
			row = retentionRow{studyUID: studyUID, start: start.T, archived: start.T}
		}
		raw := tenant.RetentionTimesOf(changed, row.start, row.floor, a)
		after, clamped := tenant.ClampRetention(row.times(), raw, had, ch.Now, ch.Notice)
		clampedAny = clampedAny || clamped
		var before tenant.RetentionTimes
		if had {
			before = row.times()
		}
		studies = append(studies, tenant.PreviewStudy{PatientLabel: f.patient, StudyLabel: f.study, Before: before, After: after,
			HeldBack: !raw.Due.IsZero() && after.Due.After(raw.Due), Held: holds.covering(f.patientFolded, f.studyFolded) != "",
			Instances: f.instances, Bytes: f.bytes})
		if patient != nil && c.Op != tenant.RetentionRemoveRule && after.Rule == patient.Name && !after.Due.IsZero() && !after.Due.After(eff) {
			patient.StudiesDue++
		}
	}
	out := tenant.BuildRetentionPreview(studies, eff, ch.Now, ch.Notice)
	if patient != nil {
		if c.Op != tenant.RetentionRemoveRule && clampedAny {
			// The change would mark its rule with the notice's end, as
			// restoreAll does.
			patient.NoticeUntil = ch.Now.Add(ch.Notice)
		}
		out.Rule = *patient
	}
	return out, nil
}

// changedRules returns rules as c would leave them, and the rule c
// concerns as the change would leave it (as it stands, for a removal),
// with StudiesDue left for the caller to count, or the refusal the change
// itself would answer.
func (k Sending) changedRules(ctx context.Context, tx SendingTx, rules []tenant.RetentionRule, c tenant.RetentionRuleChange,
	now time.Time) ([]tenant.RetentionRule, *tenant.RetentionRule, error) {
	name := c.Rule.Name
	if c.Op == tenant.RetentionRemoveRule {
		name = c.Name
	}
	at := -1
	for i, r := range rules {
		if r.Name == name {
			at = i
		}
	}
	out := make([]tenant.RetentionRule, 0, len(rules)+1)
	switch c.Op {
	case tenant.RetentionAddRule:
		if at >= 0 {
			return nil, nil, fault.New(fault.Conflict, "the tenant has a retention rule named "+name)
		}
		if err := checkRuleWith(ctx, tx, c.Rule, ""); err != nil {
			return nil, nil, err
		}
		r := c.Rule
		r.Created, r.Updated, r.NoticeUntil, r.StudiesDue = now, now, time.Time{}, 0
		out = append(append(out, rules...), r)
		return out, &r, nil
	case tenant.RetentionSetRule:
		if at < 0 {
			return nil, nil, notFound("the tenant has no retention rule named " + name)
		}
		r := rules[at]
		// The etag the change named (its rule's IfUpdated) is held to the
		// rule as this transaction read it.
		if err := tenant.CheckUpdated("retention rule", c.Rule.IfUpdated, r.Updated); err != nil {
			return nil, nil, err
		}
		if !r.SameAs(c.Rule) {
			if err := checkRuleWith(ctx, tx, c.Rule, ""); err != nil {
				return nil, nil, err
			}
			r.Selector, r.KeepAtLeast, r.DisposeAfter, r.Action, r.Updated = c.Rule.Selector, c.Rule.KeepAtLeast, c.Rule.DisposeAfter,
				c.Rule.Action, tenant.NextUpdated(r.Updated, now)
		}
		r.StudiesDue = 0
		out = append(out, rules...)
		out[at] = r
		return out, &r, nil
	}
	if at < 0 {
		return nil, nil, notFound("the tenant has no retention rule named " + name)
	}
	r := rules[at]
	out = append(append(out, rules[:at]...), rules[at+1:]...)
	n, err := k.dueUnder(ctx, tx, name, now)
	r.StudiesDue = n
	return out, &r, err
}

// dueUnder counts the studies due under the rule named at now, as
// ruleWithDue does.
func (k Sending) dueUnder(ctx context.Context, tx SendingTx, name string, now time.Time) (int64, error) {
	eff, err := effectiveNow(ctx, tx, now)
	if err != nil {
		return 0, err
	}
	var n int64
	_, err = tx.QueryRow(ctx, `SELECT count(*) FROM retention_studies AS r WHERE r.due_at IS NOT NULL AND r.rule = ? AND r.due_at <= ?
		AND EXISTS (SELECT 1 FROM studies AS s WHERE s.study_uid = r.study_uid)`, []any{name, k.D.Time(eff)}, &n)
	return n, err
}

// previewFact is what a preview shows of one study the catalog holds.
type previewFact struct {
	patient, study             string
	patientFolded, studyFolded string
	instances, bytes           int64
}

// previewFacts reads every study the catalog holds, by Study Instance
// UID: its labels and what it holds.
func previewFacts(ctx context.Context, tx SendingTx) (map[string]previewFact, error) {
	out := map[string]previewFact{}
	err := tx.Query(ctx, `SELECT study_uid, patient_label, patient_folded, label, folded, instance_count, bytes FROM studies`, nil,
		func(r Row) error {
			var uid string
			var f previewFact
			if err := r.Scan(&uid, &f.patient, &f.patientFolded, &f.study, &f.studyFolded, &f.instances, &f.bytes); err != nil {
				return err
			}
			out[uid] = f
			return nil
		})
	return out, err
}
