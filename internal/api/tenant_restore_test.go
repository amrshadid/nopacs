// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// restoreTenant is a RestoreTenant call.
func restoreTenant(r *v1.RestoreTenantRequest) func(clients) outcome {
	return func(c clients) outcome { return call(c.tenants.RestoreTenant, r) }
}

// moveTenantFile moves a removed SQLite tenant's file, with its -wal and
// -shm files, from one path to another.
func moveTenantFile(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Rename(from+suffix, to+suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// testRestoreTenant guards RestoreTenant: admin on the installation; a
// removed tenant registered again under the id it had, from the database
// its removal left, its settings back whole; the preview that writes
// nothing; the idempotency key; and each refusal: a name taken, a name
// never removed, an address for a SQLite tenant, no database at the
// location, and a database that is another tenant's.
func testRestoreTenant(t *testing.T) {
	f := newFixture(t)
	f.tenant("lab2")
	f.tenant("lab3")
	row, err := f.master.TenantByName(ctx, "lab2")
	if err != nil {
		t.Fatal(err)
	}
	if o := call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testRetention, Scope: tenantScope("lab2"), Value: "40d"}}); o.err != nil {
		t.Fatal(o.err)
	}
	remove := func(name string) {
		t.Helper()
		if o := call(f.as(local).tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: name, ConfirmName: name}); o.err != nil {
			t.Fatalf("removing %s: %v", name, o.err)
		}
	}
	file := filepath.Join(f.data, "tenants", "lab2.db")
	lab2 := &v1.RestoreTenantRequest{Name: "lab2"}
	f.run(t, []tcase{
		{name: "a name taken", as: f.instAdmin, call: restoreTenant(lab2), code: connect.CodeAlreadyExists, msg: "exists", audit: failed("exists")},
	})
	remove("lab2")
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: restoreTenant(lab2), code: connect.CodeUnauthenticated},
		{name: "just below the role", as: f.instOperator, call: restoreTenant(lab2), code: connect.CodePermissionDenied},
		{name: "a tenant's admin", as: f.lab1Admin, call: restoreTenant(lab2), code: connect.CodePermissionDenied},
		{name: "no name", as: f.instAdmin, call: restoreTenant(&v1.RestoreTenantRequest{}), code: connect.CodeInvalidArgument, msg: "name"},
		{name: "never removed", as: f.instAdmin, call: restoreTenant(&v1.RestoreTenantRequest{Name: "nolab"}), code: connect.CodeNotFound, msg: "no removal"},
		{name: "an address for a SQLite tenant", as: f.instAdmin, call: restoreTenant(&v1.RestoreTenantRequest{Name: "lab2", DatabaseAddress: "postgres://x"}),
			code: connect.CodeInvalidArgument, msg: "database_address"},
		{name: "the preview", as: f.instAdmin, call: restoreTenant(&v1.RestoreTenantRequest{Name: "lab2", ValidateOnly: true}),
			audit: &wantAudit{outcome: master.OutcomeDone, object: "tenant/lab2", tenant: "lab2",
				details: map[string]string{"validate_only": "true", "tenant_id": row.ID, "schema_version": "*", "remove_time": "*"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.RestoreTenantResponse)
				found := r.GetFound()
				if r.GetTenant() != nil || found.GetTenantId() != row.ID || found.GetDataLocation() != file || found.GetDatabaseType() != sqliteType ||
					found.GetSchemaVersion() < 1 || found.GetKnownSchemaVersion() < found.GetSchemaVersion() || found.GetRemoveTime() == nil {
					t.Errorf("the preview answered %v", r)
				}
			}},
	})
	if _, err := f.master.TenantByName(ctx, "lab2"); err == nil {
		t.Fatal("the preview registered the tenant")
	}
	f.run(t, []tcase{
		{name: "at the role", as: f.instAdmin, call: restoreTenant(&v1.RestoreTenantRequest{Name: "lab2", IdempotencyKey: "restore-1"}),
			audit: &wantAudit{outcome: master.OutcomeDone, object: "tenant/lab2", tenant: "lab2",
				details: map[string]string{"validate_only": "false", "tenant_id": row.ID, "database_type": "sqlite"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.RestoreTenantResponse)
				if r.GetTenant().GetName() != "lab2" || r.GetTenant().GetState() != v1.TenantState_TENANT_STATE_READY || r.GetFound().GetTenantId() != row.ID {
					t.Errorf("the restore answered %v", r)
				}
			}},
		{name: "sent again with its key", as: f.instAdmin, call: restoreTenant(&v1.RestoreTenantRequest{Name: "lab2", IdempotencyKey: "restore-1"}),
			check: func(t *testing.T, o outcome) {
				if got := o.res.(*v1.RestoreTenantResponse).GetTenant().GetName(); got != "lab2" {
					t.Errorf("the repeat answered %v", o.res)
				}
			}},
		{name: "restored already", as: f.instAdmin, call: restoreTenant(lab2), code: connect.CodeAlreadyExists},
	})
	again, err := f.master.TenantByName(ctx, "lab2")
	if err != nil || again.ID != row.ID {
		t.Fatalf("the restored tenant is %+v (%v), want the id %s", again, err, row.ID)
	}
	got := call(f.as(local).settings.GetSetting, &v1.GetSettingRequest{Name: testRetention, Scope: tenantScope("lab2")})
	if got.err != nil || got.res.(*v1.GetSettingResponse).GetSetting().GetValue() != "40d" {
		t.Errorf("the restored tenant's setting: %v %v", got.res, got.err)
	}

	// Another tenant's database where lab2's was: its keys do not open as
	// lab2's id, so it is refused and nothing is registered.
	remove("lab2")
	remove("lab3")
	moveTenantFile(t, file, file+".kept")
	moveTenantFile(t, filepath.Join(f.data, "tenants", "lab3.db"), file)
	f.run(t, []tcase{
		{name: "another tenant's database", as: f.instAdmin, call: restoreTenant(lab2), code: connect.CodeFailedPrecondition,
			msg: "another tenant", audit: failed("another tenant")},
	})
	moveTenantFile(t, file, filepath.Join(f.data, "tenants", "lab3.db"))
	f.run(t, []tcase{
		{name: "no database at the location", as: f.instAdmin, call: restoreTenant(lab2), code: connect.CodeNotFound, msg: "holds no tenant database"},
	})
	if _, err := f.master.TenantByName(ctx, "lab2"); err == nil {
		t.Error("a refused restore registered the tenant")
	}
	moveTenantFile(t, file+".kept", file)
	if o := restoreTenant(lab2)(f.as(f.instAdmin)); o.err != nil || !strings.Contains(o.res.(*v1.RestoreTenantResponse).GetFound().GetDataLocation(), "lab2.db") {
		t.Errorf("the restore once the file is back: %v", o.err)
	}
}
