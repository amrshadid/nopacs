// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ownedPlaces is a tenant whose storages' owner records the server's own
// check reads and writes, on directories of one root.
type ownedPlaces struct {
	*placeFixture
	t      *testing.T
	tenant string
	id     string
	st     tenant.Store
	check  *backup.OwnerCheck
}

// newOwnedPlaces returns the tenant lab2 so.
func newOwnedPlaces(t *testing.T) *ownedPlaces {
	t.Helper()
	f := newPlaceFixture(t)
	o := &ownedPlaces{placeFixture: f, t: t, tenant: "lab2"}
	row, err := f.master.TenantByName(ctx, o.tenant)
	if err != nil {
		t.Fatal(err)
	}
	o.id = row.ID
	if o.st, err = f.registry.Store(o.tenant); err != nil {
		t.Fatal(err)
	}
	o.check = &backup.OwnerCheck{Installation: testInstallation, Keys: f.keys,
		Opener: place.Opener{Values: settingvalue.Reader{Master: f.master}, Keys: f.keys, StaleUploadAge: -1}}
	f.handoffs.mu.Lock()
	f.handoffs.owners = o.check
	f.handoffs.mu.Unlock()
	return o
}

// add is a call that adds the storage of name at the path.
func (o *ownedPlaces) add(name, path string) outcome {
	return createStorage(o.tenant, dirStorage(name, "fast", path))(o.as(local))
}

// point is a call that points the storage of name at the path.
func (o *ownedPlaces) point(name, path string) outcome {
	return call(o.as(local).storages.UpdateStorage, &v1.UpdateStorageRequest{Tenant: o.tenant, Storage: dirStorage(name, "fast", path), UpdateMask: mask("directory.path")})
}

// remove removes the storage of name.
func (o *ownedPlaces) remove(name string) {
	o.t.Helper()
	mustCall[*v1.DeleteStorageResponse](o.t, "DeleteStorage", call(o.as(local).storages.DeleteStorage, &v1.DeleteStorageRequest{Tenant: o.tenant, Name: name}))
}

// advance takes the owner records further, as an export or a reclaim does.
func (o *ownedPlaces) advance() []backup.Owner {
	o.t.Helper()
	got, err := o.check.Advance(ctx, o.id, o.tenant, o.st)
	if err != nil {
		o.t.Fatalf("taking the owner records further: %v", err)
	}
	return got
}

// served fails the test unless the tenant's owner records let the server
// write it.
func (o *ownedPlaces) served(when string) {
	o.t.Helper()
	if why, err := o.check.Fence(ctx, o.id, o.tenant, o.st); err != nil || why != "" {
		o.t.Errorf("%s the tenant is fenced: %q (%v)", when, why, err)
	}
}

// file returns the path of a file at a storage's path.
func (o *ownedPlaces) file(path, name string) string {
	return filepath.Join(o.root, o.tenant, path, filepath.FromSlash(name))
}

// clear empties a storage's directory, as a person does who makes the storage
// again there: a directory storage is added only on an empty one.
func (o *ownedPlaces) clear(path string) {
	o.t.Helper()
	if err := os.RemoveAll(filepath.Join(o.root, o.tenant, path)); err != nil {
		o.t.Fatal(err)
	}
}

// TestAStorageNameMadeAgainServesTheTenant guards a storage's name made again
// through the API: an empty storage whose owner record an export or a reclaim
// wrote is removed and added again at another place, and at the place it was
// once its directory is cleared; and is pointed elsewhere. None fences the
// tenant, a check without saving answers the same, and the next export writes
// the record where the storage is. A record then removed from there fences
// the tenant, as it does for every storage.
func TestAStorageNameMadeAgainServesTheTenant(t *testing.T) {
	t.Parallel()
	o := newOwnedPlaces(t)
	mustCall[*v1.CreateStorageResponse](t, "add", o.add("main", "a"))
	o.advance()
	o.served("with its first record")

	o.remove("main")
	mustCall[*v1.CreateStorageResponse](t, "check elsewhere", call(o.as(local).storages.CreateStorage,
		&v1.CreateStorageRequest{Tenant: o.tenant, Storage: dirStorage("main", "fast", "b"), ValidateOnly: true}))
	mustCall[*v1.CreateStorageResponse](t, "add elsewhere", o.add("main", "b"))
	o.served("added again elsewhere")
	o.advance()
	o.remove("main")
	o.clear("b")
	mustCall[*v1.CreateStorageResponse](t, "add where it was", o.add("main", "b"))
	o.served("added again where it was")
	if got := o.advance(); len(got) != 1 || got[0].Generation != 3 {
		t.Errorf("the next record is %+v, want generation 3", got)
	}

	mustCall[*v1.UpdateStorageResponse](t, "point elsewhere", o.point("main", "c"))
	o.served("pointed elsewhere")
	if got := o.advance(); len(got) != 1 || got[0].Generation != 4 {
		t.Errorf("the next record is %+v, want generation 4", got)
	}
	o.served("with a record at its new place")
	if err := os.Remove(o.file("c", layout.OwnerKey)); err != nil {
		t.Fatal(err)
	}
	if why, err := o.check.Fence(ctx, o.id, o.tenant, o.st); err != nil || !strings.Contains(why, "holds no owner record") {
		t.Errorf("with its record removed the tenant's fence is %q (%v), want it fenced for no record", why, err)
	}
}
