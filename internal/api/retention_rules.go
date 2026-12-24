// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// CreateRetentionRule adds a rule to a tenant.
func (s retentionService) CreateRetentionRule(ctx context.Context, req *v1.CreateRetentionRuleRequest) (*v1.CreateRetentionRuleResponse, error) {
	return racing(ctx, req.GetIdempotencyKey(), req, s.serveCreateRetentionRule)
}

// serveCreateRetentionRule serves CreateRetentionRule once; racing serves it again after a
// race lost to another request with its idempotency key.
func (s retentionService) serveCreateRetentionRule(ctx context.Context, req *v1.CreateRetentionRuleRequest) (*v1.CreateRetentionRuleResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RetentionServiceCreateRetentionRuleProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	r, err := ruleOf(req.GetRule())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	facts := access.Facts{Object: r.Name, Details: ruleDetails(r)}
	notice, err := c.retentionNotice(ctx, st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	rs, err := retention(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	// A request sent again with its idempotency key is answered the rule
	// the first made, with what is due under it now.
	var first string
	if d, first, err = c.keyedCreate(ctx, d, st, req, req.GetIdempotencyKey(), req.GetValidateOnly()); err != nil {
		return nil, c.failWith(d, st, facts, err)
	} else if first != "" {
		out, err := rs.RetentionRule(ctx, first, c.now())
		if err != nil {
			return nil, c.failWith(d, st, facts, ruleError(err))
		}
		c.record(d, st, master.OutcomeDone, "", repeatFacts(first))
		return &v1.CreateRetentionRuleResponse{Rule: ruleMessage(out)}, nil
	}
	ch := tenant.RetentionChange{Now: c.now(), Notice: notice}
	if req.GetValidateOnly() {
		pv, err := c.previewRules(ctx, d, st, rs, facts, tenant.RetentionRuleChange{Op: tenant.RetentionAddRule, Rule: r}, ch)
		if err != nil {
			return nil, err
		}
		return &v1.CreateRetentionRuleResponse{Rule: ruleMessage(pv.Rule), Preview: c.rulePreviewFor(ctx, d, st, pv)}, nil
	}
	out, err := rs.CreateRetentionRule(ctx, r, ch, changeEntry(d, facts), c.roleGuard(d, master.RoleAdmin))
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	return &v1.CreateRetentionRuleResponse{Rule: ruleMessage(out)}, nil
}

// GetRetentionRule answers one rule of a tenant, with its studies due now.
func (s retentionService) GetRetentionRule(ctx context.Context, req *v1.GetRetentionRuleRequest) (*v1.GetRetentionRuleResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RetentionServiceGetRetentionRuleProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	rs, err := retention(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	out, err := rs.RetentionRule(ctx, req.GetName(), c.now())
	if err != nil {
		return nil, c.failIn(d, st, ruleError(err))
	}
	c.done(d, st)
	m := ruleMessage(out)
	if c.maskedTotals(ctx, d, st) {
		withholdRule(m)
	}
	return &v1.GetRetentionRuleResponse{Rule: m}, nil
}

// ListRetentionRules answers a page of a tenant's rules, by name.
func (s retentionService) ListRetentionRules(ctx context.Context, req *v1.ListRetentionRulesRequest) (*v1.ListRetentionRulesResponse, error) {
	c := s.c
	d, err := c.decision(ctx, nopacsv1connect.RetentionServiceListRetentionRulesProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	page, err := pageOf(req.GetPageSize(), req.GetPageToken())
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	rs, err := retention(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	items, next, err := rs.ListRetentionRules(ctx, c.now(), page)
	if err != nil {
		return nil, c.failIn(d, st, listError(err, page.Cursor))
	}
	c.done(d, st)
	withheld := c.maskedTotals(ctx, d, st)
	out := &v1.ListRetentionRulesResponse{Rules: make([]*v1.RetentionRule, 0, len(items)), NextPageToken: next}
	for _, it := range items {
		m := ruleMessage(it)
		if withheld {
			withholdRule(m)
		}
		out.Rules = append(out.Rules, m)
	}
	return out, nil
}

// ruleMask is what UpdateRetentionRule's update_mask may name.
var ruleMask = maskRules{
	fields: []string{"selector", "keep_at_least", "dispose_after", "action"},
	refused: map[string]string{
		"name":              "is the rule's name, which does not change",
		"selector.receiver": "names a field of the selector: name the whole selector",
		"selector.route":    "names a field of the selector: name the whole selector",
		"selector.storage":  "names a field of the selector: name the whole selector",
		"create_time":       "is answered by the server and cannot be set",
		"update_time":       "is answered by the server and cannot be set",
		"notice_until":      "is answered by the server and cannot be set",
		"studies_due":       "is answered by the server and cannot be set",
	},
}

// UpdateRetentionRule changes the fields of a rule its update_mask names.
func (s retentionService) UpdateRetentionRule(ctx context.Context, req *v1.UpdateRetentionRuleRequest) (*v1.UpdateRetentionRuleResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RetentionServiceUpdateRetentionRuleProcedure)
	if err != nil {
		return nil, err
	}
	facts := access.Facts{Details: maskDetails(req.GetUpdateMask().GetPaths())}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), facts.Details)
	if err != nil {
		return nil, err
	}
	in := req.GetRule()
	if in == nil {
		return nil, c.failWith(d, st, facts, invalid("rule", "is required: its name names the rule to change"))
	}
	if err := itemName("rule.name", in.GetName()); err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	paths, err := ruleMask.paths(req.GetUpdateMask())
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	rs, err := retention(st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	now := c.now()
	r, err := rs.RetentionRule(ctx, in.GetName(), now)
	if err != nil {
		return nil, c.failWith(d, st, facts, ruleError(err))
	}
	// The rule carries the time its etag names, the zero time for none, so
	// the store holds the change to it in its transaction; a rule read
	// above that has another already is answered now, as a preview is.
	expect, err := etagTime(req.GetEtag())
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	if err := tenant.CheckUpdated("retention rule", expect, r.Updated); err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	r.IfUpdated = expect
	for _, p := range paths {
		switch p {
		case "selector":
			r.Selector, err = selectorOf("rule.selector", in.GetSelector())
		case "keep_at_least":
			r.KeepAtLeast, err = periodOf("rule.keep_at_least", in.GetKeepAtLeast())
		case "dispose_after":
			r.DisposeAfter, err = periodOf("rule.dispose_after", in.GetDisposeAfter())
		case "action":
			r.Action, err = actionOf("rule.action", in.GetAction())
		}
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
	}
	if err := r.Validate(); err != nil {
		return nil, c.failWith(d, st, facts, fieldOf("rule", err))
	}
	for k, v := range ruleDetails(r) {
		facts.Details[k] = v
	}
	notice, err := c.retentionNotice(ctx, st)
	if err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	if req.GetValidateOnly() {
		pv, err := c.previewRules(ctx, d, st, rs, facts, tenant.RetentionRuleChange{Op: tenant.RetentionSetRule, Rule: r},
			tenant.RetentionChange{Now: now, Notice: notice})
		if err != nil {
			return nil, err
		}
		return &v1.UpdateRetentionRuleResponse{Rule: ruleMessage(pv.Rule), Preview: c.rulePreviewFor(ctx, d, st, pv)}, nil
	}
	out, err := rs.UpdateRetentionRule(ctx, r, tenant.RetentionChange{Now: now, Notice: notice}, changeEntry(d, facts), c.roleGuard(d, master.RoleAdmin))
	if err != nil {
		return nil, c.failWith(d, st, facts, ruleError(err))
	}
	return &v1.UpdateRetentionRuleResponse{Rule: ruleMessage(out)}, nil
}

// DeleteRetentionRule removes a rule at once; what it kept is kept until
// the notice ends.
func (s retentionService) DeleteRetentionRule(ctx context.Context, req *v1.DeleteRetentionRuleRequest) (*v1.DeleteRetentionRuleResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RetentionServiceDeleteRetentionRuleProcedure)
	if err != nil {
		return nil, err
	}
	_, st, err := c.inTenant(ctx, d, req.GetTenant(), nil)
	if err != nil {
		return nil, err
	}
	if err := itemName("name", req.GetName()); err != nil {
		return nil, c.failIn(d, st, err)
	}
	notice, err := c.retentionNotice(ctx, st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	rs, err := retention(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	if req.GetValidateOnly() {
		pv, err := c.previewRules(ctx, d, st, rs, access.Facts{Object: req.GetName()},
			tenant.RetentionRuleChange{Op: tenant.RetentionRemoveRule, Name: req.GetName()}, tenant.RetentionChange{Now: c.now(), Notice: notice})
		if err != nil {
			return nil, err
		}
		return &v1.DeleteRetentionRuleResponse{Rule: ruleMessage(pv.Rule), Preview: c.rulePreviewFor(ctx, d, st, pv)}, nil
	}
	out, err := rs.DeleteRetentionRule(ctx, req.GetName(), tenant.RetentionChange{Now: c.now(), Notice: notice}, changeEntry(d, access.Facts{}),
		c.roleGuard(d, master.RoleAdmin))
	if err != nil {
		return nil, c.failIn(d, st, ruleError(err))
	}
	return &v1.DeleteRetentionRuleResponse{Rule: ruleMessage(out)}, nil
}
