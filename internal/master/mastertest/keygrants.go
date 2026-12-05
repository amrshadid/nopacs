// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// testKeyGrants guards CreateKeyWithGrants: a key is made whole with every
// grant it is made with, read back on each scope, with its one audit entry;
// and when any grant is refused (a tenant that does not exist, an admin
// grant a tenant's admin may not give) nothing is written, neither the key
// nor the grants before the refused one, nor the entry.
func testKeyGrants(e *env) {
	lab := e.mustTenant("lab")
	k := e.key()
	audit := e.audit()
	grants := []master.Grant{
		{KeyID: k.ID, Scope: master.Installation, Role: master.RoleOperator},
		{KeyID: k.ID, Scope: master.TenantScope(lab.ID), Role: master.RoleReader, TenantName: "lab"},
	}
	e.ok("CreateKeyWithGrants", e.s.CreateKeyWithGrants(e.ctx, k, grants, audit, master.LocalOperator()))
	if _, err := e.s.Key(e.ctx, k.ID); err != nil {
		e.Errorf("the key made with grants: %v", err)
	}
	got, _, err := e.s.GrantsByKey(e.ctx, k.ID, master.Page{Limit: 10})
	e.ok("GrantsByKey", err)
	if len(got) != 2 || got[0].Role != master.RoleOperator || !got[0].Scope.IsInstallation() ||
		got[1].Role != master.RoleReader || got[1].Scope.TenantID != lab.ID {
		e.Errorf("grants = %+v, want operator on the installation and reader on lab", got)
	}
	if !e.auditIDs()[audit.ID] {
		e.Error("the key made with grants wrote no audit entry")
	}

	refused := func(what string, k master.Key, grants []master.Grant, by master.Actor, kind fault.Kind) {
		e.Helper()
		a := e.audit()
		e.wantKind(what, e.s.CreateKeyWithGrants(e.ctx, k, grants, a, by), kind)
		if _, err := e.s.Key(e.ctx, k.ID); fault.KindOf(err) != fault.NotFound {
			e.Errorf("%s: the key exists after the refusal (%v)", what, err)
		}
		if held, _, _ := e.s.GrantsByKey(e.ctx, k.ID, master.Page{Limit: 10}); len(held) != 0 {
			e.Errorf("%s: grants %+v were written", what, held)
		}
		if e.auditIDs()[a.ID] {
			e.Errorf("%s: the refused change's entry was written", what)
		}
	}
	gone := e.key()
	refused("a tenant that does not exist", gone, []master.Grant{
		{KeyID: gone.ID, Scope: master.Installation, Role: master.RoleReader},
		{KeyID: gone.ID, Scope: master.TenantScope("nope"), Role: master.RoleReader},
	}, master.LocalOperator(), fault.NotFound)

	labAdmin := e.mustKey()
	e.mustGrant(labAdmin.ID, master.TenantScope(lab.ID), master.RoleAdmin)
	byLabAdmin := master.ActingKey(labAdmin.ID, master.TenantScope(lab.ID), master.RoleAdmin, at(T0))
	bounded := e.key()
	refused("an admin grant from a tenant's admin", bounded, []master.Grant{
		{KeyID: bounded.ID, Scope: master.TenantScope(lab.ID), Role: master.RoleAdmin, TenantName: "lab"},
	}, byLabAdmin, fault.Denied)

	twice := e.key()
	refused("two grants on one scope", twice, []master.Grant{
		{KeyID: twice.ID, Scope: master.Installation, Role: master.RoleReader},
		{KeyID: twice.ID, Scope: master.Installation, Role: master.RoleAdmin},
	}, master.LocalOperator(), fault.Invalid)
	taken := e.key()
	taken.ID = k.ID
	e.wantKind("an id taken", e.s.CreateKeyWithGrants(e.ctx, taken, []master.Grant{{KeyID: k.ID, Scope: master.Installation, Role: master.RoleReader}},
		e.audit(), master.LocalOperator()), fault.Conflict)
}
