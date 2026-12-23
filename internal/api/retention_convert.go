// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strconv"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// periodOf returns a period a request gives, zero for none, checked.
func periodOf(field string, p *v1.RetentionPeriod) (tenant.RetentionPeriod, error) {
	if p == nil {
		return tenant.RetentionPeriod{}, nil
	}
	out := tenant.RetentionPeriod{Years: int(p.GetYears()), Days: int(p.GetDays())}
	if err := out.Validate(); err != nil {
		return out, fieldOf(field, err)
	}
	return out, nil
}

// periodMessage returns a period as the contract writes it, nil for none.
func periodMessage(p tenant.RetentionPeriod) *v1.RetentionPeriod {
	if p.IsZero() {
		return nil
	}
	return &v1.RetentionPeriod{Years: int32(p.Years), Days: int32(p.Days)} //nolint:gosec // G115: checked at most 100 and 365.
}

// actionOf returns the action a request names: unspecified is review.
func actionOf(field string, a v1.RetentionAction) (tenant.RetentionAction, error) {
	switch a {
	case v1.RetentionAction_RETENTION_ACTION_UNSPECIFIED:
		return tenant.DefaultRetentionAction, nil
	case v1.RetentionAction_RETENTION_ACTION_REVIEW:
		return tenant.RetentionReview, nil
	case v1.RetentionAction_RETENTION_ACTION_DELETE:
		return tenant.RetentionDelete, nil
	}
	return "", invalid(field, "is review or delete")
}

// actionMessage returns an action as the contract writes it.
func actionMessage(a tenant.RetentionAction) v1.RetentionAction {
	if a == tenant.RetentionDelete {
		return v1.RetentionAction_RETENTION_ACTION_DELETE
	}
	return v1.RetentionAction_RETENTION_ACTION_REVIEW
}

// selectorOf returns the selector a request gives, checked by its form.
func selectorOf(field string, s *v1.RetentionSelector) (tenant.RetentionSelector, error) {
	out := tenant.RetentionSelector{Receiver: s.GetReceiver(), Route: s.GetRoute(), Storage: s.GetStorage()}
	for _, x := range []struct{ name, value string }{{"receiver", out.Receiver}, {"route", out.Route}, {"storage", out.Storage}} {
		if x.value != "" {
			if err := itemName(field+"."+x.name, x.value); err != nil {
				return out, err
			}
		}
	}
	if err := out.Validate(); err != nil {
		return out, fieldOf(field, err)
	}
	return out, nil
}

// ruleOf returns the rule a request gives, every field checked by its form.
func ruleOf(m *v1.RetentionRule) (tenant.RetentionRule, error) {
	if m == nil {
		return tenant.RetentionRule{}, invalid("rule", "is required")
	}
	if err := itemName("rule.name", m.GetName()); err != nil {
		return tenant.RetentionRule{}, err
	}
	r := tenant.RetentionRule{Name: m.GetName()}
	var err error
	if r.Selector, err = selectorOf("rule.selector", m.GetSelector()); err != nil {
		return r, err
	}
	if r.KeepAtLeast, err = periodOf("rule.keep_at_least", m.GetKeepAtLeast()); err != nil {
		return r, err
	}
	if r.DisposeAfter, err = periodOf("rule.dispose_after", m.GetDisposeAfter()); err != nil {
		return r, err
	}
	if r.Action, err = actionOf("rule.action", m.GetAction()); err != nil {
		return r, err
	}
	if err := r.Validate(); err != nil {
		return r, fieldOf("rule", err)
	}
	return r, nil
}

// ruleMessage returns a rule as the contract writes it.
func ruleMessage(r tenant.RetentionRule) *v1.RetentionRule {
	m := &v1.RetentionRule{Name: r.Name, KeepAtLeast: periodMessage(r.KeepAtLeast), DisposeAfter: periodMessage(r.DisposeAfter),
		Action: actionMessage(r.Action), CreateTime: timestamp(r.Created), UpdateTime: timestamp(r.Updated), Etag: tenant.ETag(r.Updated),
		NoticeUntil: timestamp(r.NoticeUntil), StudiesDue: r.StudiesDue}
	if !r.Selector.IsZero() {
		m.Selector = &v1.RetentionSelector{Receiver: r.Selector.Receiver, Route: r.Selector.Route, Storage: r.Selector.Storage}
	}
	return m
}

// ruleDetails returns a rule's selector, periods and action as an entry's
// details.
func ruleDetails(r tenant.RetentionRule) map[string]string {
	period := func(p tenant.RetentionPeriod) string {
		if p.IsZero() {
			return "none"
		}
		return strconv.Itoa(p.Years) + "y" + strconv.Itoa(p.Days) + "d"
	}
	sel := "tenant"
	switch {
	case r.Selector.Storage != "":
		sel = "storage/" + r.Selector.Storage
	case r.Selector.Route != "":
		sel = "receiver/" + r.Selector.Receiver + "/route/" + r.Selector.Route
	case r.Selector.Receiver != "":
		sel = "receiver/" + r.Selector.Receiver
	}
	return map[string]string{"selector": sel, "keep_at_least": period(r.KeepAtLeast), "dispose_after": period(r.DisposeAfter),
		"action": string(r.Action)}
}

// withholdRule clears a rule's studies due, which count studies archived
// as received too, marking it counts_withheld, for a masked key the
// tenant's totals are withheld from (maskedTotals).
func withholdRule(m *v1.RetentionRule) {
	m.StudiesDue, m.CountsWithheld = 0, true
}
