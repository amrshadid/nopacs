// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// This file holds the calls of the retention and hold screens.

// disposePreviewMsg is the answer of a disposal's preview: what it would
// delete and the token the disposal must carry, with the rule and reason it
// was asked for, which the confirmation sends again.
type disposePreviewMsg struct {
	res          *v1.DisposalPreview
	rule, reason string
	// chosen are the studies a person chose to dispose of, sent again with
	// the confirmation, whose token binds them; empty for the rule's whole
	// due set.
	chosen []*v1.ChosenStudy
}

// ruleRow is a retention rule as the cells of a row.
func ruleRow(r *v1.RetentionRule) row {
	return row{cells: []string{r.GetName(), output.RetentionSelector(r.GetSelector()), output.RetentionPeriod(r.GetKeepAtLeast()),
		output.RetentionPeriod(r.GetDisposeAfter()), output.RetentionAction(r.GetAction()), output.Count(r.GetStudiesDue(), r.GetCountsWithheld())}, ref: r}
}

// rulesPage asks for one page of a tenant's retention rules.
func rulesPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention rule list", func(ctx context.Context) (*v1.ListRetentionRulesResponse, error) {
			return cl.Retention.ListRetentionRules(ctx, &v1.ListRetentionRulesRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListRetentionRulesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetRules()))
			for _, rule := range r.GetRules() {
				rows = append(rows, ruleRow(rule))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// ruleAsk is a rule as a flow holds it before it is saved: the rule as it
// should stand and, for a change, the etag it was read with and the fields
// the change names, so only those are sent. idemKey is made once for the
// flow, so a save sent again after a lost answer makes one rule.
type ruleAsk struct {
	tenant  string
	rule    *v1.RetentionRule
	change  bool
	etag    string
	paths   []string
	idemKey string
}

// rulePreviewMsg is the answer of a check of a rule: the rule as it would be
// stored and what it would make due.
type rulePreviewMsg struct {
	ask  ruleAsk
	rule *v1.RetentionRule
	prev *v1.RetentionRulePreview
}

// ruleSavedMsg is the answer of a save of a rule: the rule as stored.
type ruleSavedMsg struct {
	rule   *v1.RetentionRule
	change bool
}

// previewRule asks the server what a new rule, or a change of one, would make
// due, saving nothing (validate_only).
func previewRule(c *ctx, owner int, ask ruleAsk) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if ask.change {
			res, err := client.Call(ctx, cl, "retention rule update", func(ctx context.Context) (*v1.UpdateRetentionRuleResponse, error) {
				return cl.Retention.UpdateRetentionRule(ctx, &v1.UpdateRetentionRuleRequest{Tenant: ask.tenant, Rule: ask.rule,
					UpdateMask: &fieldmaskpb.FieldMask{Paths: ask.paths}, ValidateOnly: true})
			})
			return answer(res, err, func(r *v1.UpdateRetentionRuleResponse) tea.Msg {
				return rulePreviewMsg{ask: ask, rule: r.GetRule(), prev: r.GetPreview()}
			})
		}
		res, err := client.Call(ctx, cl, "retention rule create", func(ctx context.Context) (*v1.CreateRetentionRuleResponse, error) {
			return cl.Retention.CreateRetentionRule(ctx, &v1.CreateRetentionRuleRequest{Tenant: ask.tenant, Rule: ask.rule, ValidateOnly: true})
		})
		return answer(res, err, func(r *v1.CreateRetentionRuleResponse) tea.Msg {
			return rulePreviewMsg{ask: ask, rule: r.GetRule(), prev: r.GetPreview()}
		})
	})
}

// saveRule makes the rule, or the change of it, for real. A change carries
// the etag the rule was read with, and is refused if the rule changed since.
func saveRule(c *ctx, owner int, ask ruleAsk) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		if ask.change {
			res, err := client.Call(ctx, cl, "retention rule update", func(ctx context.Context) (*v1.UpdateRetentionRuleResponse, error) {
				return cl.Retention.UpdateRetentionRule(ctx, &v1.UpdateRetentionRuleRequest{Tenant: ask.tenant, Rule: ask.rule,
					UpdateMask: &fieldmaskpb.FieldMask{Paths: ask.paths}, Etag: ask.etag})
			})
			return answer(res, err, func(r *v1.UpdateRetentionRuleResponse) tea.Msg { return ruleSavedMsg{rule: r.GetRule(), change: true} })
		}
		res, err := client.Call(ctx, cl, "retention rule create", func(ctx context.Context) (*v1.CreateRetentionRuleResponse, error) {
			return cl.Retention.CreateRetentionRule(ctx, &v1.CreateRetentionRuleRequest{Tenant: ask.tenant, Rule: ask.rule, IdempotencyKey: ask.idemKey})
		})
		return answer(res, err, func(r *v1.CreateRetentionRuleResponse) tea.Msg { return ruleSavedMsg{rule: r.GetRule()} })
	})
}

// getRule reads one rule whole, with the etag a change is made against.
func getRule(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention rule show", func(ctx context.Context) (*v1.GetRetentionRuleResponse, error) {
			return cl.Retention.GetRetentionRule(ctx, &v1.GetRetentionRuleRequest{Tenant: tenant, Name: name})
		})
		return answer(res, err, func(r *v1.GetRetentionRuleResponse) tea.Msg { return detailMsg{ref: r.GetRule()} })
	})
}

// removePreviewMsg is the answer of a check of a removal: the rule and what
// the removal would change.
type removePreviewMsg struct {
	rule *v1.RetentionRule
	prev *v1.RetentionRulePreview
}

// previewRemoveRule asks what removing a rule would change, removing nothing:
// the studies that stop being due under it and those that become due once the
// tenant's notice ends.
func previewRemoveRule(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention rule delete", func(ctx context.Context) (*v1.DeleteRetentionRuleResponse, error) {
			return cl.Retention.DeleteRetentionRule(ctx, &v1.DeleteRetentionRuleRequest{Tenant: tenant, Name: name, ValidateOnly: true})
		})
		return answer(res, err, func(r *v1.DeleteRetentionRuleResponse) tea.Msg {
			return detailMsg{ref: removePreviewMsg{rule: r.GetRule(), prev: r.GetPreview()}}
		})
	})
}

// removeRule removes a retention rule.
func removeRule(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention rule delete", func(ctx context.Context) (*v1.DeleteRetentionRuleResponse, error) {
			return cl.Retention.DeleteRetentionRule(ctx, &v1.DeleteRetentionRuleRequest{Tenant: tenant, Name: name})
		})
		return answer(res, err, func(r *v1.DeleteRetentionRuleResponse) tea.Msg {
			return actionDoneMsg{note: "retention rule " + r.GetRule().GetName() + " removed; undo: nopacs retention rule create " + clean(tenant) + " " + clean(r.GetRule().GetName()) + " with the values it had"}
		})
	})
}

// dueRow is a due study as the cells of a row.
func dueRow(s *v1.DueStudy, loc *time.Location) row {
	note := "-"
	switch {
	case s.GetHeld():
		note = "held"
	case s.GetUndone():
		note = "undone by a person"
	}
	return row{cells: []string{s.GetPatientLabel() + "/" + s.GetStudyLabel(), s.GetRule(), output.RetentionAction(s.GetAction()),
		listDate(s.GetDueTime(), loc, "-"), itoa(s.GetInstances()), output.Human(s.GetBytes()), note}, ref: s}
}

// duePage asks for one page of a tenant's due studies, oldest due first; with
// days above zero, of those due within that many days of now, those due
// already among them.
func duePage(c *ctx, owner, gen int, token, tenant, rule string, days int) tea.Cmd {
	cl, loc := c.client, c.loc
	req := &v1.ListDueStudiesRequest{Tenant: tenant, Rule: rule, IncludeHeld: true, PageSize: pageSize, PageToken: token}
	if days > 0 {
		req.DueBefore = dueBefore(c.now(), days)
	}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention due", func(ctx context.Context) (*v1.ListDueStudiesResponse, error) {
			return cl.Retention.ListDueStudies(ctx, req)
		})
		return answer(res, err, func(r *v1.ListDueStudiesResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetStudies()))
			for _, s := range r.GetStudies() {
				rows = append(rows, dueRow(s, loc))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// previewDispose asks what a disposal would delete and for the token it must
// carry; nothing is deleted. With chosen, of exactly those studies.
func previewDispose(c *ctx, owner int, tenant, rule, reason string, chosen []*v1.ChosenStudy) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention dispose", func(ctx context.Context) (*v1.DisposeResponse, error) {
			return cl.Retention.Dispose(ctx, &v1.DisposeRequest{Tenant: tenant, Rule: rule, Reason: reason, ValidateOnly: true, Studies: chosen})
		})
		return answer(res, err, func(r *v1.DisposeResponse) tea.Msg {
			return disposePreviewMsg{res: r.GetPreview(), rule: rule, reason: reason, chosen: chosen}
		})
	})
}

// dispose queues the job that deletes exactly the studies a preview listed;
// chosen are the studies the preview was asked for, if any.
func dispose(c *ctx, owner int, tenant, rule, reason, token string, chosen []*v1.ChosenStudy) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention dispose", func(ctx context.Context) (*v1.DisposeResponse, error) {
			return cl.Retention.Dispose(ctx, &v1.DisposeRequest{Tenant: tenant, Rule: rule, Reason: reason, Confirm: token, Studies: chosen})
		})
		return answer(res, err, func(r *v1.DisposeResponse) tea.Msg {
			return jobQueuedMsg{job: r.GetJob().GetId(), note: "disposal queued as job " + r.GetJob().GetId() + ": each study is deleted as a correction you can undo during its grace period"}
		})
	})
}

// clockRow is a tenant's retention state as the cells of a row, for the list of
// every tenant's clock. A tenant whose retention is paused says why.
func clockRow(t *v1.TenantStatus, loc *time.Location) row {
	rs := t.GetRetention()
	state := "running"
	if rs.GetPaused() {
		state = "PAUSED: " + rs.GetPauseReason()
	}
	due := itoa(rs.GetStudiesDue())
	if rs.GetCountsWithheld() {
		due = output.Withheld
	}
	return row{cells: []string{t.GetTenant(), state, itoa(rs.GetRules()), due, listTime(rs.GetLastPassTime(), loc)}, ref: t}
}

// clocksPage asks for one page of every tenant's retention state, from the
// status of the installation.
func clocksPage(c *ctx, owner, gen int, token string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention clock", func(ctx context.Context) (*v1.GetStatusResponse, error) {
			return cl.Monitor.GetStatus(ctx, &v1.GetStatusRequest{Scope: installationScope(), PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.GetStatusResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetTenants()))
			for _, t := range r.GetTenants() {
				rows = append(rows, clockRow(t, loc))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// confirmClock ends a pause for a clock jump with the time the person read. On a
// tenant it resumes that tenant; on the installation, every tenant paused, and
// the note names those the server refused, which stay paused.
func confirmClock(c *ctx, owner int, scope *v1.Scope, t time.Time, reason string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "retention clock", func(ctx context.Context) (*v1.ConfirmClockResponse, error) {
			return cl.Retention.ConfirmClock(ctx, &v1.ConfirmClockRequest{Scope: scope, ObservedTime: timestamppb.New(t), Reason: reason})
		})
		return answer(res, err, func(r *v1.ConfirmClockResponse) tea.Msg {
			if scope.GetTenant() != "" {
				return actionDoneMsg{note: "time confirmed; retention resumes"}
			}
			note := "time confirmed for " + itoa(int64(len(r.GetTenants()))) + " tenant(s); retention resumes"
			if n := len(r.GetTenantsRefused()); n > 0 {
				note += "; " + itoa(int64(n)) + " refused and still paused: " + strings.Join(r.GetTenantsRefused(), ", ")
			}
			return actionDoneMsg{note: note}
		})
	})
}

// holdRow is a hold as the cells of a row.
func holdRow(h *v1.Hold, loc *time.Location) row {
	return row{cells: []string{h.GetId(), output.HoldTarget(h.GetTarget()), output.HoldState(h.GetState()), listDate(h.GetPlaceTime(), loc, "-"), h.GetReason()}, ref: h}
}

// holdsPage asks for one page of a tenant's holds, newest first.
func holdsPage(c *ctx, owner, gen int, token, tenant string) tea.Cmd {
	cl, loc := c.client, c.loc
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "hold list", func(ctx context.Context) (*v1.ListHoldsResponse, error) {
			return cl.Retention.ListHolds(ctx, &v1.ListHoldsRequest{Tenant: tenant, PageSize: pageSize, PageToken: token})
		})
		return answer(res, err, func(r *v1.ListHoldsResponse) tea.Msg {
			rows := make([]row, 0, len(r.GetHolds()))
			for _, h := range r.GetHolds() {
				rows = append(rows, holdRow(h, loc))
			}
			return pageMsg{gen: gen, rows: rows, next: r.GetNextPageToken()}
		})
	})
}

// placeHolds places one hold for each target, in order, with one reason, and
// stops at the first refusal: the holds placed before it stay, and the answer
// lists them, the target refused and the ones not tried (partialMsg).
func placeHolds(c *ctx, owner int, tenant string, refs []string, targets []*v1.HoldTarget, reason string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		var ids []string
		for i, t := range targets {
			res, err := client.Call(ctx, cl, "hold place", func(ctx context.Context) (*v1.PlaceHoldResponse, error) {
				return cl.Retention.PlaceHold(ctx, &v1.PlaceHoldRequest{Tenant: tenant, Target: t, Reason: reason})
			})
			if err != nil {
				err = client.OrNotServed("hold place", err)
				if len(ids) > 0 {
					return partialOf(tenant, "holds on "+clean(tenant), refs, ids, i, refusalLine(err))
				}
				return failMsg{err}
			}
			ids = append(ids, res.GetHold().GetId())
		}
		if len(ids) == 1 {
			return actionDoneMsg{note: "hold " + ids[0] + " placed on " + clean(refs[0])}
		}
		return actionDoneMsg{note: plural(len(ids), "hold") + " placed (" + strings.Join(ids, ", ") + ")"}
	})
}

// releaseHold releases a hold.
func releaseHold(c *ctx, owner int, tenant, id, reason string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "hold release", func(ctx context.Context) (*v1.ReleaseHoldResponse, error) {
			return cl.Retention.ReleaseHold(ctx, &v1.ReleaseHoldRequest{Tenant: tenant, Id: id, Reason: reason})
		})
		if err != nil {
			return failMsg{client.OrNotServed("hold release", err)}
		}
		return actionDoneMsg{note: "hold " + res.GetHold().GetId() + " released"}
	})
}
