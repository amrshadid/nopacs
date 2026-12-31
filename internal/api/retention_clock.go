// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"slices"
	"strconv"
	"time"

	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// retentionStatusMessage returns where a tenant's retention stands, as the
// contract writes it, from its clock and, when given, its rules' and
// holds' counts.
func retentionStatusMessage(clock tenant.RetentionClock) *v1.RetentionStatus {
	m := &v1.RetentionStatus{LastPassTime: timestamp(clock.LastPass), Paused: clock.Paused, NextPassTime: timestamp(clock.NextPass())}
	if clock.Paused {
		m.PauseReason = clock.Reason
		m.ClockStep = durationpb.New(clock.Step)
	}
	return m
}

// ConfirmClock ends a pause of retention for a clock jump, on one tenant
// or on every tenant paused.
func (s retentionService) ConfirmClock(ctx context.Context, req *v1.ConfirmClockRequest) (*v1.ConfirmClockResponse, error) {
	c := s.c
	d, err := c.changing(ctx, nopacsv1connect.RetentionServiceConfirmClockProcedure)
	if err != nil {
		return nil, err
	}
	scope, err := scopeOf("scope", req.GetScope())
	if err != nil {
		return nil, c.fail(d, err)
	}
	now := c.now()
	facts := access.Facts{Details: map[string]string{detailScope: scope.String(), detailServerTime: now.UTC().Format(time.RFC3339)}}
	if req.GetObservedTime() != nil {
		facts.Details[detailObserved] = req.GetObservedTime().AsTime().UTC().Format(time.RFC3339)
	}
	st, err := c.sinkFor(ctx, d, scope, facts.Details)
	if err != nil {
		return nil, err
	}
	if req.GetObservedTime() == nil || req.GetObservedTime().CheckValid() != nil {
		return nil, c.failWith(d, st, facts, invalid("observed_time", "is required: the time read from a clock the admin trusts"))
	}
	if err := tenant.ValidateUndoReason(req.GetReason()); err != nil {
		return nil, c.failWith(d, st, facts, fieldOf("reason", err))
	}
	facts.Details[detailReason] = req.GetReason()
	confirm := tenant.ClockConfirm{Observed: req.GetObservedTime().AsTime(), Now: now, Reason: req.GetReason()}
	if err := tenant.CheckClockAgreement(confirm.Observed, now); err != nil {
		return nil, c.failWith(d, st, facts, err)
	}
	if !scope.IsInstallation() {
		rs, err := retention(st)
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		clock, paused, err := rs.ConfirmClock(ctx, confirm, changeEntry(d, facts), c.roleGuard(d, master.RoleAdmin))
		if err != nil {
			return nil, c.failWith(d, st, facts, err)
		}
		out := &v1.ConfirmClockResponse{Tenants: []string{}, Status: retentionStatusMessage(clock)}
		if paused {
			out.Tenants = []string{scope.Tenant}
		}
		return out, nil
	}
	all, err := c.confirmEveryClock(ctx, d, confirm, facts)
	if err != nil {
		return nil, c.failWith(d, nil, facts, err)
	}
	facts.Details[detailTenants] = clip(joinDetail(all.resumed), master.MaxAuditFieldLength-8)
	outcome, reason := master.OutcomeDone, ""
	if len(all.refused) > 0 {
		// A tenant left paused is never recorded as a plain success: the
		// entry says which were not confirmed, and refused when the key's
		// own role was the cause (it lost its grant after the request was
		// let in), as the check's refusals are.
		facts.Details[detailTenantsRefused] = clip(joinDetail(all.refused), master.MaxAuditFieldLength-8)
		outcome, reason = master.OutcomeFailed, "the confirmation of "+strconv.Itoa(len(all.refused))+" paused tenants was refused or failed"
		if all.denied {
			outcome = master.OutcomeRefused
		}
	}
	c.record(d, nil, outcome, reason, facts)
	return &v1.ConfirmClockResponse{Tenants: all.resumed, TenantsRefused: all.refused}, nil
}

// detailTenants is the names of the tenants a confirmation on every tenant
// resumed.
const detailTenants = "tenants"

// detailTenantsRefused is the names of the paused tenants a confirmation on
// the installation left paused, joined by commas.
const detailTenantsRefused = "tenants_refused"

// everyClock is what a confirmation on the installation did: the tenants
// resumed and those left paused, each ordered by name, and whether the
// key's role refused any.
type everyClock struct {
	resumed, refused []string
	denied           bool
}

// confirmEveryClock confirms the clock of every tenant whose retention is
// paused, as the installation's admin. Each tenant's confirmation is
// written in its own log; a tenant whose confirmation is refused (the key
// no longer admin on the installation, the tenant moved or fenced since)
// or fails is answered left paused. A tenant whose database does not
// answer when its clock is read, or that is moved or fenced before, is
// passed over: it is not known to be paused.
func (c *core) confirmEveryClock(ctx context.Context, d access.Decision, confirm tenant.ClockConfirm, facts access.Facts) (everyClock, error) {
	out := everyClock{resumed: []string{}, refused: []string{}}
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		rows, next, err := c.master.ListTenants(ctx, page)
		if err != nil {
			return everyClock{}, err
		}
		for _, t := range rows {
			st, err := c.reg.Store(t.Name)
			if err != nil {
				continue
			}
			rs, ok := st.(tenant.Retention)
			if !ok {
				continue
			}
			clock, err := rs.RetentionClock(ctx)
			if err != nil || !clock.Paused {
				continue
			}
			entry := changeEntry(d, access.Facts{TenantName: t.Name, Details: facts.Details})
			_, paused, err := rs.ConfirmClock(ctx, confirm, entry, c.installationGuard(d, t.Name))
			switch {
			case err != nil:
				out.refused = append(out.refused, t.Name)
				if _, refusal := access.RefusedAtChange(err); refusal != nil {
					out.denied = true
				}
			case paused:
				out.resumed = append(out.resumed, t.Name)
			}
		}
		if next == "" {
			slices.Sort(out.resumed)
			slices.Sort(out.refused)
			return out, nil
		}
		page.Cursor = next
	}
}

// installationGuard returns the check a change the installation's admin
// makes in the tenant named name makes of its caller: the master's check
// that d's key still holds admin on the installation, and the tenant
// writable.
func (c *core) installationGuard(d access.Decision, name string) tenant.Guard {
	by := d.Actor(master.Installation, master.RoleAdmin)
	return func(ctx context.Context) error {
		if c.seams.guarding != nil {
			c.seams.guarding()
		}
		if err := c.master.CheckActor(ctx, by); err != nil {
			return err
		}
		return c.writable(name)
	}
}
