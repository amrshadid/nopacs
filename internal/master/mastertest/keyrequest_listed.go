// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// testApproveUnlisted guards that an approval reads key.request.tenants
// inside its own transaction: a tenant taken off the list, or a list that
// was never set, refuses the approval at once as Precondition with
// master.ReasonTenantNotListed, before the code is compared, so no key is
// made, no wrong code is counted, no entry is written and the request stays
// pending; listed again, the same request is approved.
func testApproveUnlisted(e *env) {
	lab := e.mustTenant("lab")
	e.mustTenant("clinic")
	_, by := e.adminKey()
	r := e.mustRequest(lab.ID)
	refused := func(what string, a master.KeyApproval) {
		e.Helper()
		audit := e.audit()
		_, err := e.s.ApproveKeyRequest(e.ctx, a, audit, by)
		e.wantKind(what, err, fault.Precondition)
		if fault.Message(err) != master.ReasonTenantNotListed {
			e.Errorf("%s: %q, want %q", what, fault.Message(err), master.ReasonTenantNotListed)
		}
		e.noKey(what, r.ID)
		if e.auditIDs()[audit.ID] {
			e.Errorf("%s: the refused approval wrote its entry", what)
		}
		if got := e.request(r.ID); got.State != master.RequestPending || got.WrongCodes != 0 {
			e.Errorf("%s: the request reads %s with %d wrong codes, want pending with none", what, got.State, got.WrongCodes)
		}
	}
	refused("an approval while key.request.tenants was never set", approval(r))
	e.listRequestTenants("lab", "clinic")
	e.listRequestTenants("clinic")
	refused("an approval at once after the tenant was taken off the list", approval(r))
	wrong := approval(r)
	wrong.CodeHash = digest("not the code")
	refused("a wrong code on a tenant off the list", wrong)
	e.listRequestTenants("lab")
	_, err := e.s.ApproveKeyRequest(e.ctx, approval(r), e.audit(), by)
	e.ok("an approval once the tenant is listed again", err)
	e.wantState("an approval once the tenant is listed again", r.ID, master.RequestApproved)
}
