// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"cmp"
	"slices"
	"time"
)

// A preview of a change of rules (Retention.PreviewRetentionChange) answers,
// before anything is saved, what the change would make due: the studies
// due now and over the next months, beside the same as the rules stand,
// and the first studies whose due time it moves. A rule's mistake is then
// seen while it costs nothing; the notice (ClampRetention) still holds back
// whatever slips past the preview.

// The bounds of a preview of a change of rules.
const (
	// RetentionPreviewMonths is how many calendar months a preview counts
	// ahead.
	RetentionPreviewMonths = 12
	// MaxPreviewStudies is how many studies whose due time moves a
	// preview lists.
	MaxPreviewStudies = 20
)

// RetentionRuleOp is what a change of rules does.
type RetentionRuleOp string

// The changes of rules.
const (
	RetentionAddRule    RetentionRuleOp = "add"
	RetentionSetRule    RetentionRuleOp = "set"
	RetentionRemoveRule RetentionRuleOp = "remove"
)

// RetentionRuleChange is one change of rules to preview.
type RetentionRuleChange struct {
	// Op is what it does.
	Op RetentionRuleOp
	// Rule is the rule to add, or the rule as a set would leave it, its
	// name naming the rule; unused for a removal.
	Rule RetentionRule
	// Name names the rule to remove.
	Name string
}

// Validate returns an Invalid error unless c is well formed.
func (c RetentionRuleChange) Validate() error {
	switch c.Op {
	case RetentionAddRule, RetentionSetRule:
		return c.Rule.Validate()
	case RetentionRemoveRule:
		return ValidateName("rule", c.Name)
	}
	return invalid("a change of rules adds, sets or removes one")
}

// DueCount is a number of studies and the bytes they hold.
type DueCount struct {
	Studies, Bytes int64
}

// add counts one study of bytes.
func (d *DueCount) add(bytes int64) {
	d.Studies++
	d.Bytes += bytes
}

// DueMonth is what becomes due in one month of a preview.
type DueMonth struct {
	// Start and End bound it: Start excluded for the first month (a
	// study due then is due now), included for the rest; End excluded.
	Start, End time.Time
	// After is what becomes due in it after the change; Before as the
	// rules stand.
	After, Before DueCount
}

// PreviewStudy is one study as a preview reads it: its labels, the
// times stored now and the times the change would store.
type PreviewStudy struct {
	// PatientLabel and StudyLabel are its labels now.
	PatientLabel, StudyLabel string
	// Before are the times stored now; After those the change would store,
	// clamped.
	Before, After RetentionTimes
	// HeldBack says the notice would hold it back: the rules alone would
	// make it due sooner than After.Due.
	HeldBack bool
	// Held says an active hold covers it now.
	Held bool
	// Instances and Bytes are what it holds.
	Instances, Bytes int64
}

// StudyDueChange is one study whose due time a change moves.
type StudyDueChange struct {
	// PatientLabel and StudyLabel are its labels now.
	PatientLabel, StudyLabel string
	// Before and After are its due times now and after the change, zero
	// for never.
	Before, After time.Time
	// Rule and Action are those it would be due under after the change.
	Rule   string
	Action RetentionAction
	// Held says an active hold covers it now.
	Held bool
	// Instances and Bytes are what it holds.
	Instances, Bytes int64
}

// RetentionPreview is what a change of rules would make due.
type RetentionPreview struct {
	// Rule is the rule as the change would leave it, with the studies it
	// would make due now (an add or a set), or as it stands (a removal).
	Rule RetentionRule
	// DueNow is what would be due now, held studies included; DueNowBefore
	// what is due now as the rules stand.
	DueNow, DueNowBefore DueCount
	// Months are the next RetentionPreviewMonths calendar months in UTC.
	Months []DueMonth
	// Changed counts the studies whose due time moves, of those due by
	// the end of the months before or after; Studies lists the first
	// MaxPreviewStudies of them by the earlier due time.
	Changed int64
	Studies []StudyDueChange
	// HeldBack counts the studies the notice would hold back; NoticeUntil
	// is until when, zero when none is.
	HeldBack    int64
	NoticeUntil time.Time
}

// PreviewMonthBounds returns the bounds of a preview's months read at now:
// now, then the first instant of each of the next RetentionPreviewMonths
// calendar months in UTC.
func PreviewMonthBounds(now time.Time) []time.Time {
	now = now.UTC()
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	out := make([]time.Time, 0, RetentionPreviewMonths+1)
	out = append(out, now)
	for i := 1; i <= RetentionPreviewMonths; i++ {
		out = append(out, first.AddDate(0, i, 0))
	}
	return out
}

// BuildRetentionPreview summarizes studies, read at now (the time due
// times are read at, RetentionClock.Effective), as a change made at
// changeTime with notice would leave them: what is due now and in each
// month before and after, the studies whose due time moves, and those the
// notice holds back. Rule, the rule the change concerns, is the caller's
// to fill. A study is due at now when its due time is at or before now,
// as a listing reads it.
func BuildRetentionPreview(studies []PreviewStudy, now, changeTime time.Time, notice time.Duration) RetentionPreview {
	bounds := PreviewMonthBounds(now)
	end := bounds[len(bounds)-1]
	out := RetentionPreview{Months: make([]DueMonth, RetentionPreviewMonths)}
	for i := range out.Months {
		out.Months[i].Start, out.Months[i].End = bounds[i], bounds[i+1]
	}
	// month returns the month t falls in, -1 for due now, and len(Months)
	// past the last or never.
	month := func(t time.Time) int {
		if t.IsZero() || !t.Before(end) {
			return len(out.Months)
		}
		if !t.After(now) {
			return -1
		}
		i, _ := slices.BinarySearchFunc(bounds[1:], t, func(b, t time.Time) int {
			if b.After(t) {
				return 1
			}
			return -1
		})
		return i
	}
	var changed []StudyDueChange
	for _, s := range studies {
		if s.HeldBack {
			out.HeldBack++
		}
		after, before := month(s.After.Due), month(s.Before.Due)
		switch {
		case after < 0:
			out.DueNow.add(s.Bytes)
		case after < len(out.Months):
			out.Months[after].After.add(s.Bytes)
		}
		switch {
		case before < 0:
			out.DueNowBefore.add(s.Bytes)
		case before < len(out.Months):
			out.Months[before].Before.add(s.Bytes)
		}
		if s.After.Due.Equal(s.Before.Due) || (after == len(out.Months) && before == len(out.Months)) {
			continue
		}
		c := StudyDueChange{PatientLabel: s.PatientLabel, StudyLabel: s.StudyLabel, Before: s.Before.Due, After: s.After.Due,
			Held: s.Held, Instances: s.Instances, Bytes: s.Bytes}
		if !s.After.Due.IsZero() {
			c.Rule, c.Action = s.After.Rule, s.After.Action
		}
		changed = append(changed, c)
	}
	out.Changed = int64(len(changed))
	sooner := func(c StudyDueChange) time.Time {
		switch {
		case c.Before.IsZero():
			return c.After
		case c.After.IsZero() || c.Before.Before(c.After):
			return c.Before
		}
		return c.After
	}
	slices.SortFunc(changed, func(a, b StudyDueChange) int {
		return cmp.Or(sooner(a).Compare(sooner(b)), cmp.Compare(a.PatientLabel, b.PatientLabel), cmp.Compare(a.StudyLabel, b.StudyLabel))
	})
	if len(changed) > MaxPreviewStudies {
		changed = changed[:MaxPreviewStudies]
	}
	out.Studies = changed
	if out.HeldBack > 0 {
		out.NoticeUntil = changeTime.Add(notice)
	}
	return out
}
