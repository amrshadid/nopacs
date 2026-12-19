// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testStorageOwnerSettled guards what adding a storage, and moving an empty
// one's files elsewhere, makes of the owner row its name left: nothing
// without a judgment of the new place; the row judged for, in the change's own
// transaction, a lower generation included; a refusal, and a row that is no
// longer the one judged, leave the storage and the row as they were; a change
// that moves no files applies none; and a name with no row is given none.
func testStorageOwnerSettled(e *cenv) {
	rs := e.p.(tenant.Restoring)
	dirAt := func(name, path string, settle *tenant.OwnerSettle) tenant.Storage {
		return tenant.Storage{Name: name, Type: tenant.StorageDirectory, Directory: tenant.DirectoryStorage{Root: "owned", Path: path}, Settle: settle}
	}
	row := func() tenant.StorageOwner {
		e.Helper()
		rows, err := rs.StorageOwners(e.ctx)
		e.ok("StorageOwners", err)
		var out tenant.StorageOwner
		for _, o := range rows {
			if o.Storage == "named" {
				out = o
			}
			if o.Storage == "fresh" {
				e.Errorf("a name that had no row holds %+v", o)
			}
		}
		return out
	}
	is := func(when string, want tenant.StorageOwner) {
		e.Helper()
		if got := row(); got.Generation != want.Generation || got.Pending != want.Pending || !got.Written.Equal(want.Written) || !got.Previous.Equal(want.Previous) {
			e.Errorf("%s the row is %+v, want %+v", when, got, want)
		}
	}
	add := func(s tenant.Storage) error {
		_, err := e.p.CreateStorage(e.ctx, s, at(50), e.audit(), nil)
		return err
	}
	point := func(s tenant.Storage, fields ...tenant.StorageField) error {
		_, err := e.p.UpdateStorage(e.ctx, s, fields, at(60), e.audit(), nil)
		return err
	}
	if err := add(dirAt("fresh", "fresh", &tenant.OwnerSettle{Refused: "not this place"})); fault.KindOf(err) != fault.Precondition {
		e.Errorf("a name with no row at a place refused: %v, want a precondition", err)
	}
	if _, err := e.p.Storage(e.ctx, "fresh"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("the storage refused reads %v, want none", err)
	}
	e.ok("a name with no row", add(dirAt("fresh", "fresh", &tenant.OwnerSettle{})))
	e.ok("add", add(dirAt("named", "a", nil)))
	e.ok("SetStorageOwner", rs.SetStorageOwner(e.ctx, "named", 4, at(5)))
	first := tenant.StorageOwner{Storage: "named", Generation: 4, Written: at(5)}
	fresh := tenant.StorageOwner{Storage: "named", Generation: 5, Written: at(5), Pending: true}
	_, err := e.p.DeleteStorage(e.ctx, "named", e.audit(), nil)
	e.ok("DeleteStorage", err)
	is("once its storage is removed", first)

	for what, s := range map[string]*tenant.OwnerSettle{
		"not this place": {Held: first, Next: fresh, Refused: "not this place"},
		"ask again":      {Held: fresh, Next: first},
	} {
		if err := add(dirAt("named", "b", s)); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), what) {
			e.Errorf("a storage added: %v, want a precondition saying %q", err, what)
		}
		if _, err := e.p.Storage(e.ctx, "named"); fault.KindOf(err) != fault.NotFound {
			e.Errorf("the storage refused reads %v, want none", err)
		}
		is("after a refusal", first)
	}
	e.ok("add judged", add(dirAt("named", "b", &tenant.OwnerSettle{Held: first, Next: fresh})))
	is("added at its new place", fresh)

	back := &tenant.OwnerSettle{Held: fresh, Next: first}
	refused := *back
	refused.Refused = "not this place"
	if err := point(dirAt("named", "a", &refused), tenant.FieldDirectoryPath); fault.KindOf(err) != fault.Precondition {
		e.Errorf("a storage pointed at a place refused: %v, want a precondition", err)
	}
	if s, err := e.p.Storage(e.ctx, "named"); err != nil || s.Directory.Path != "b" || s.Settle != nil {
		e.Errorf("the storage refused a place reads %+v (%v), want it at b", s, err)
	}
	e.ok("point at the same place", point(dirAt("named", "b", back), tenant.FieldDirectoryPath))
	is("with its files not moved", fresh)
	e.ok("point unjudged", point(dirAt("named", "c", nil), tenant.FieldDirectoryPath))
	is("with no judgment", fresh)
	e.ok("point judged", point(dirAt("named", "a", back), tenant.FieldDirectoryPath))
	is("pointed back", first)
	e.ok("SetStorageOwnerPending", rs.SetStorageOwnerPending(e.ctx, "named", 5, at(70), time.Time{}))
}
