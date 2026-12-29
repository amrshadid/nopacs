// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestUploaderStandsOutsideTheLadder guards the uploader role on the real
// SQLite master: it meets no requirement of the ladder on its tenant or on
// the installation, not even reader, and not the tenant's registration; it
// meets only a requirement made with OrUploader, on its own tenant, and
// the decision says so; OrUploader gives a reader nothing more than reader
// (a writer's request stays refused to it), and says Uploader of no one
// but the uploader.
func TestUploaderStandsOutsideTheLadder(t *testing.T) {
	e := newEnv(t)
	up := access.APIKey(e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleUploader)).full)
	reader := access.APIKey(e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleReader)).full)
	ladder := []master.Role{master.RoleReader, master.RoleWriter, master.RoleOperator, master.RoleAdmin}
	for _, need := range ladder {
		for _, req := range []access.Requirement{access.OnTenant("lab", need), access.OnInstallation(need), access.OnTenant("clinic", need).OrUploader()} {
			if _, err := e.access.Check(e.ctx, up, req, facts("m")); fault.KindOf(err) != fault.Denied {
				t.Errorf("uploader, need %+v: %v, want Denied", req, err)
			}
		}
	}
	if _, err := e.access.Check(e.ctx, up, access.TenantRegistration("lab"), facts("m")); fault.KindOf(err) != fault.Denied {
		t.Errorf("uploader, the tenant's registration: %v, want Denied", err)
	}
	for _, need := range []master.Role{master.RoleReader, master.RoleWriter} {
		d, err := e.access.Check(e.ctx, up, access.OnTenant("lab", need).OrUploader(), facts("m"))
		if err != nil || !d.Uploader() {
			t.Errorf("uploader, %s or uploader on its tenant: %v (uploader %v)", need, err, d.Uploader())
		}
	}
	d, err := e.access.Check(e.ctx, reader, access.OnTenant("lab", master.RoleReader).OrUploader(), facts("m"))
	if err != nil || d.Uploader() {
		t.Errorf("reader, reader or uploader: %v (uploader %v)", err, d.Uploader())
	}
	if _, err := e.access.Check(e.ctx, reader, access.OnTenant("lab", master.RoleWriter).OrUploader(), facts("m")); fault.KindOf(err) != fault.Denied {
		t.Errorf("reader, writer or uploader: %v, want Denied", err)
	}
	// OrUploader means nothing off a tenant: a requirement on the
	// installation stays the same requirement.
	if r := access.OnInstallation(master.RoleReader).OrUploader(); r != access.OnInstallation(master.RoleReader) || r.AdmitsUploader() {
		t.Errorf("OrUploader on the installation: %+v", r)
	}
}

// TestUploaderKeyGoesOnOnlyWhileAnUploader guards the second look a long
// request takes (Confirm): a decision an uploader was let through by
// OrUploader holds while the key is still an uploader, and is refused once
// its grant becomes reader, a role that does not include the uploader's,
// so the handler's narrowed answer never meets a key it was not made for.
func TestUploaderKeyGoesOnOnlyWhileAnUploader(t *testing.T) {
	e := newEnv(t)
	k := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleUploader))
	d := e.decide(access.APIKey(k.full), access.OnTenant("lab", master.RoleWriter).OrUploader(), "m")
	if _, err := e.access.Confirm(e.ctx, d); err != nil {
		t.Fatalf("confirm while an uploader: %v", err)
	}
	if _, err := e.master.SetGrant(e.ctx, master.Grant{KeyID: k.id, Scope: master.TenantScope(e.lab.ID), Role: master.RoleReader}, e.setupEntry(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if _, err := e.access.Confirm(e.ctx, d); fault.KindOf(err) != fault.Denied {
		t.Errorf("confirm after the grant became reader: %v, want Denied", err)
	}
}

// TestUploaderIsNoInstallationRole guards the rule that the uploader role
// is held on a tenant only, as writer is: SetGrant refuses it on the
// installation with the message that says so, and gives it on a tenant.
func TestUploaderIsNoInstallationRole(t *testing.T) {
	e := newEnv(t)
	k := e.key(time.Time{})
	_, _, err := e.access.SetGrant(e.ctx, e.admin("SetGrant"), k.id, access.InstallationScope, master.RoleUploader)
	if fault.KindOf(err) != fault.Invalid || fault.Message(err) != "uploader is not a role on the installation" {
		t.Errorf("uploader on the installation: %v, want Invalid", err)
	}
	if _, _, err := e.access.SetGrant(e.ctx, e.admin("SetGrant"), k.id, access.TenantNamed("lab"), master.RoleUploader); err != nil {
		t.Errorf("uploader on a tenant: %v", err)
	}
}
