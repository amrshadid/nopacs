// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// writeBag makes a bag's manifest from lines of checksum and path, and returns
// the bag's folder.
func writeBag(t *testing.T, lines map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	var b strings.Builder
	for path, sum := range lines {
		b.WriteString(sum + "  " + path + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest-sha256.txt"), []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestBagCheckSaysWhatBecameOfEachFile guards the screen that verifies a
// downloaded bag: a file whose checksum the tenant still serves is present,
// one whose bytes differ is changed, one the tenant never held is missing;
// the result gives the counts and the verdict and lists only the files that
// differ, in columns that start at the left, with the command that does the
// same; a manifest that is not a bag's is refused before any request.
func TestBagCheckSaysWhatBecameOfEachFile(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		data := []byte("synthetic instance bytes")
		sum := sha256.Sum256(data)
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addTenants(f, 1)
			f.AddSeries("t000", &v1.Series{PatientLabel: "pat-a", StudyLabel: "stu-1", Label: "ser-1", InstanceCount: 2, SizeBytes: 100},
				&fakeserver.Instance{ID: "1.2.3.1.1", Data: data}, &fakeserver.Instance{ID: "1.2.3.1.2", Data: data})
		})
		p := mustPlace(t, "tenant/bag")
		r.exec(openPlace(r.m.c, p, placeArgs{tenant: "t000"}))
		r.expectJoined("Check a bag against t000", "nothing is changed anywhere, so there is nothing to undo", "$ nopacs dataset check t000 BAG")

		// A line that is not a bag's is refused before anything is sent.
		bad := writeBag(t, map[string]string{"other/pat-a/stu-1/ser-1/1.dcm": strings.Repeat("a", 64)})
		r.put(lblBag, bad)
		r.key("enter")
		r.expectJoined("manifest-sha256.txt line 1:")
		if n := r.calls("ResolveInstances"); n != 0 {
			t.Fatalf("%d ResolveInstances calls for a manifest that was refused", n)
		}

		bag := writeBag(t, map[string]string{
			"data/pat-a/stu-1/ser-1/1.2.3.1.1.dcm": hex.EncodeToString(sum[:]),
			"data/pat-a/stu-1/ser-1/1.2.3.1.2.dcm": strings.Repeat("0", 64),
			"data/pat-a/stu-1/ser-1/7.7.7.dcm":     strings.Repeat("1", 64),
		})
		r.replace(lblBag, bag)
		r.key("enter")
		r.expectJoined("Bag checked against t000", "Present 1", "Changed 1", "Missing 1", "2 of 3 files are not as the manifest has them",
			"STATE", "changed", "missing")
		if w >= 120 {
			r.expectJoined("data/pat-a/stu-1/ser-1/1.2.3.1.2.dcm", "7.7.7.dcm")
		}
		r.refuse("present  ")
		if n := r.calls("ResolveInstances"); n != 1 {
			t.Fatalf("%d ResolveInstances calls, want one for the whole bag", n)
		}
		if req, _ := r.fake.LastRequest("/nopacs.v1.CorrectionService/ResolveInstances").(*v1.ResolveInstancesRequest); req.GetTenant() != "t000" || len(req.GetMembers()) != 3 {
			t.Errorf("the request was %v", req)
		}

		// A whole bag says so, and lists no file.
		r.exec(openPlace(r.m.c, p, placeArgs{tenant: "t000"}))
		r.put(lblBag, writeBag(t, map[string]string{"data/pat-a/stu-1/ser-1/1.2.3.1.1.dcm": hex.EncodeToString(sum[:])}))
		r.key("enter")
		r.expectJoined("Present 1", "Changed 0", "Missing 0", "every file is served as the manifest has it")
		r.refuse("Files that differ or moved")
	})
}

// TestReclaimTakesBackAMovedTenantAfterItsNameIsTyped guards the screen that
// takes back a tenant whose export no import followed: it says what happens,
// what the server requires and how to undo, asks for the name, makes the
// tenant ready again, and is offered to the local operator alone (a key is
// never offered what the server refuses it).
func TestReclaimTakesBackAMovedTenantAfterItsNameIsTyped(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		f.AddTenant(&v1.Tenant{Name: "lab9", DatabaseType: v1.DatabaseType_DATABASE_TYPE_SQLITE, State: v1.TenantState_TENANT_STATE_MOVED})
	})
	r.exec(openPlace(r.m.c, mustPlace(t, "tenant/reclaim"), placeArgs{tenant: "lab9"}))
	r.expectJoined("Take back tenant lab9", "read-only here", "owner record on each of the tenant's storages", "Only the local operator", "To undo", "$ nopacs tenant reclaim lab9")
	r.put(lblTypeName, "lab8")
	r.key("enter")
	r.expectJoined("not done: type lab9 exactly")
	if n := r.calls("ReclaimTenant"); n != 0 {
		t.Fatalf("%d ReclaimTenant calls after a wrong name", n)
	}
	r.replace(lblTypeName, "lab9")
	r.key("enter")
	if n := r.calls("ReclaimTenant"); n != 1 {
		t.Fatalf("%d ReclaimTenant calls, want one", n)
	}
	req, _ := r.fake.LastRequest("/nopacs.v1.TenantService/ReclaimTenant").(*v1.ReclaimTenantRequest)
	if req.GetName() != "lab9" {
		t.Errorf("the request was %v", req)
	}
	got, err := r.m.c.client.Tenants.GetTenant(context.Background(), &v1.GetTenantRequest{Name: "lab9"})
	if err != nil || got.GetTenant().GetState() != v1.TenantState_TENANT_STATE_READY {
		t.Fatalf("the tenant is %v (%v), want ready", got.GetTenant().GetState(), err)
	}

	// A key is never offered it: only the local operator may take a tenant back.
	k := newKeyRig(t, 120, 40, []keyGrant{{role: v1.Role_ROLE_ADMIN}}, nil)
	if mustPlace(t, "tenant/reclaim").need.allows(k.m.c.acc, "lab9") {
		t.Error("a key is offered the screen that takes a tenant back")
	}
	if !mustPlace(t, "tenant/reclaim").need.allows(r.m.c.acc, "lab9") {
		t.Error("the local operator is not offered the screen that takes a tenant back")
	}
}

// TestExportPageExplainsAndRunsNothing guards the page for handing a tenant
// off: it says what the export does and why it is a command, shows the exact
// command and how to undo it, and calls the server for nothing.
func TestExportPageExplainsAndRunsNothing(t *testing.T) {
	r := newRig(t, 160, 40, func(f *fakeserver.Server) { addTenants(f, 1) })
	before := r.fake.Requests()
	r.exec(openPlace(r.m.c, mustPlace(t, "tenant/export"), placeArgs{tenant: "t000"}))
	r.expectJoined("Hand off tenant t000", "read-only", "Why a command", "transfer key", "nopacs tenant export t000 --out FILE --key-out FILE", "nopacs tenant reclaim t000")
	if r.fake.Requests() != before {
		t.Errorf("the page made %d requests", r.fake.Requests()-before)
	}
}
