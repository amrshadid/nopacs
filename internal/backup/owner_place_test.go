// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// namedPlaces is a rig whose tenant has a second storage, empty, named
// "second", moved between directories of a root of its own.
type namedPlaces struct {
	*rig
	root string
}

// newNamedPlaces returns the rig with the second storage at the path "a".
func newNamedPlaces(t *testing.T, pg bool) *namedPlaces {
	t.Helper()
	n := &namedPlaces{rig: newRig(t, pg), root: t.TempDir()}
	if err := n.m.SetSetting(n.ctx, settings.StorageDirectoryRoots, "archive="+n.rig.root+"\nside="+n.root, n.masterAudit(), master.Server()); err != nil {
		t.Fatal(err)
	}
	if err := n.add("a"); err != nil {
		t.Fatal(err)
	}
	return n
}

// at returns the second storage at the path, its directory made.
func (n *namedPlaces) at(path string) tenant.Storage {
	n.t.Helper()
	if err := os.MkdirAll(filepath.Join(n.root, "lab", path), 0o700); err != nil {
		n.t.Fatal(err)
	}
	return tenant.Storage{Name: "second", Type: tenant.StorageDirectory, Directory: tenant.DirectoryStorage{Root: "side", Path: path}}
}

// settled returns the second storage at the path with its place judged.
func (n *namedPlaces) settled(path string) tenant.Storage {
	n.t.Helper()
	s := n.at(path)
	var err error
	if s.Settle, err = n.ownerCheck().SettleOwner(n.ctx, place.TenantOf(tenantID, "lab", n.st), n.st, s); err != nil {
		n.t.Fatal(err)
	}
	return s
}

// add adds the second storage at the path.
func (n *namedPlaces) add(path string) error {
	_, err := n.p.CreateStorage(n.ctx, n.settled(path), time.Now(), n.audit(), nil)
	return err
}

// point points the second storage at the path.
func (n *namedPlaces) point(path string) error {
	_, err := n.p.UpdateStorage(n.ctx, n.settled(path), []tenant.StorageField{tenant.FieldDirectoryPath}, time.Now(), n.audit(), nil)
	return err
}

// remove removes the second storage.
func (n *namedPlaces) remove() {
	n.t.Helper()
	if _, err := n.p.DeleteStorage(n.ctx, "second", n.audit(), nil); err != nil {
		n.t.Fatal(err)
	}
}

// fence returns why the tenant is fenced, or "".
func (n *namedPlaces) fence() string {
	n.t.Helper()
	why, err := n.ownerCheck().Fence(n.ctx, tenantID, "lab", n.st)
	if err != nil {
		n.t.Fatal(err)
	}
	return why
}

// serves fails the test unless err is nil and the tenant is not fenced.
func (n *namedPlaces) serves(what string, err error) {
	n.t.Helper()
	if err != nil {
		n.t.Fatalf("%s: %v", what, err)
	}
	if why := n.fence(); why != "" {
		n.t.Errorf("%s: the tenant is fenced: %s", what, why)
	}
}

// advance takes the owner records further, as an export does.
func (n *namedPlaces) advance() {
	n.t.Helper()
	if _, err := n.ownerCheck().Advance(n.ctx, tenantID, "lab", n.st); err != nil {
		n.t.Fatal(err)
	}
}

// row returns the owner row of the second storage.
func (n *namedPlaces) row() tenant.StorageOwner {
	n.t.Helper()
	rows, err := heldOwners(n.ctx, n.st.(tenant.Restoring))
	if err != nil {
		n.t.Fatal(err)
	}
	return rows["second"]
}

// put writes b as the file of key at the path.
func (n *namedPlaces) put(path, key string, b []byte) {
	n.t.Helper()
	file := filepath.Join(n.root, "lab", path, filepath.FromSlash(key))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		n.t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o600); err != nil {
		n.t.Fatal(err)
	}
}

// drop removes the file of key at the path.
func (n *namedPlaces) drop(path, key string) {
	n.t.Helper()
	if err := os.Remove(filepath.Join(n.root, "lab", path, filepath.FromSlash(key))); err != nil {
		n.t.Fatal(err)
	}
}

// TestAStorageNameMadeAgain guards the name of an empty storage whose owner
// record was written, on each database type: removed and added at another
// place, at the place it was with its record still there, and at the first
// place after another; and pointed elsewhere and back. The tenant is never
// fenced; its next record is written where the storage is; and a record then
// lost from a place that held it fences the tenant as before, at a place made
// again and at one pointed back to.
func TestAStorageNameMadeAgain(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		n := newNamedPlaces(t, pg)
		n.advance()
		first := n.row()
		n.serves("with its first record", nil)

		n.remove()
		n.serves("added again where it was", n.add("a"))
		if got := n.row(); got != first {
			t.Errorf("made again where it was, the row is %+v, want it as it was, %+v", got, first)
		}
		n.remove()
		n.serves("added elsewhere", n.add("b"))
		n.remove()
		n.serves("added at a third place", n.add("c"))
		n.serves("pointed at the first place again", n.point("a"))
		if got := n.row(); got != first {
			t.Errorf("back at the first place, the row is %+v, want it as it was, %+v", got, first)
		}
		n.drop("a", layout.OwnerKey)
		if why := n.fence(); !strings.Contains(why, "holds no owner record") {
			t.Errorf("with the record lost at the place pointed back to, the fence is %q, want it for no record", why)
		}
		n.put("a", layout.OwnerKey, n.ownRecord(first.Generation, first.Written))
		n.serves("with its record put back", nil)

		n.serves("pointed elsewhere", n.point("b"))
		n.advance()
		n.serves("with its record at its new place", nil)
		if got := n.row(); got.Generation != first.Generation+1 || got.Pending {
			t.Errorf("the next record's row is %+v, want generation %d, written", got, first.Generation+1)
		}
		n.drop("b", layout.OwnerKey)
		if why := n.fence(); !strings.Contains(why, "holds no owner record") {
			t.Errorf("with the record lost at the new place, the fence is %q, want it for no record", why)
		}
	})
}

// TestAStorageNameTakesNobodysPlace guards what the name of an empty storage
// whose owner record was written may not be given, on each database type: a
// place whose record names another installation, another tenant, or this one
// at another time, before or past the record the tenant wrote, one that was
// not made by this installation's keys, and one holding files without a
// record, as the original a restored installation reaches. Each is refused,
// added or pointed at, with the storage and its row as they were, so the
// tenant serves; as is a place judged against a row changed since, and one
// that cannot be read. The same place given without a judgment fences the
// tenant, as it did.
func TestAStorageNameTakesNobodysPlace(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		n := newNamedPlaces(t, pg)
		n.advance()
		n.advance() // generation 2, so a record may be behind it
		held := n.row()
		forged := bytes.Replace(n.ownRecord(held.Generation, held.Written), []byte(`"generation":2`), []byte(`"generation":1`), 1)
		refused := map[string][]byte{
			"another installation": n.encoded(record.Owner{Installation: "other", Tenant: tenantID, Generation: held.Generation, Written: held.Written}),
			"another tenant":       n.encoded(record.Owner{Installation: n.id, Tenant: "other", Generation: held.Generation, Written: held.Written}),
			"behind":               n.ownRecord(held.Generation-1, held.Written.Add(-time.Hour)),
			"behind, at its time":  n.ownRecord(held.Generation-1, held.Written),
			"another time":         n.ownRecord(held.Generation, held.Written.Add(time.Hour)),
			"past":                 n.ownRecord(held.Generation+1, held.Written.Add(time.Hour)),
			"not its keys":         forged,
			"no record":            []byte("{}"),
		}
		i := 0
		for name, b := range refused {
			i++
			path, key := "r"+string(rune('a'+i)), layout.OwnerKey
			if name == "no record" {
				key = "data/pat/stu/ser/file"
			}
			n.put(path, key, b)
			if err := n.point(path); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "held an owner record before") {
				t.Errorf("%s: pointed at it: %v, want it refused", name, err)
			}
			n.remove()
			if err := n.add(path); fault.KindOf(err) != fault.Precondition {
				t.Errorf("%s: added at it: %v, want it refused", name, err)
			}
			n.serves(name+": back where it was", n.add("a"))
			if got := n.row(); got != held {
				t.Errorf("%s: the row is %+v, want it as it was, %+v", name, got, held)
			}
			// Without a judgment the row stays, and the place is fenced.
			s := n.at(path)
			if _, err := n.p.UpdateStorage(n.ctx, s, []tenant.StorageField{tenant.FieldDirectoryPath}, time.Now(), n.audit(), nil); err != nil {
				t.Fatal(err)
			}
			if n.fence() == "" {
				t.Errorf("%s: the place is served", name)
			}
			n.serves(name+": pointed back", n.point("a"))
		}

		stale := n.settled("empty")
		n.advance()
		if _, err := n.p.UpdateStorage(n.ctx, stale, []tenant.StorageField{tenant.FieldDirectoryPath}, time.Now(), n.audit(), nil); fault.KindOf(err) != fault.Precondition ||
			!strings.Contains(fault.Message(err), "ask again") {
			t.Errorf("a place judged before an export: %v, want it refused", err)
		}
		gone := n.at("gone")
		if err := os.Remove(filepath.Join(n.root, "lab", "gone")); err != nil {
			t.Fatal(err)
		}
		if got, err := n.ownerCheck().SettleOwner(n.ctx, place.TenantOf(tenantID, "lab", n.st), n.st, gone); err != nil || got.Refused == "" {
			t.Errorf("a place that is not there is judged %+v (%v), want it refused", got, err)
		}
		n.serves("after every refusal", nil)
	})
}

// encoded returns the owner record o signed with the rig's keys.
func (n *namedPlaces) encoded(o record.Owner) []byte {
	n.t.Helper()
	o.Format = record.Format
	b, err := record.EncodeOwner(o, n.keys)
	if err != nil {
		n.t.Fatal(err)
	}
	return b
}

// TestAPlaceLeftBehindIsKnownByItsWholeRecord guards the way back to the
// place an empty storage left before any record was written where it went, on
// each database type. Only the very record left there is taken back: one at its
// generation and time of another installation, another tenant or other keys, or
// written at another time, is refused; and once a record was written, or its
// write was stopped, elsewhere, so is the one left there, since the database no
// longer holds its time.
func TestAPlaceLeftBehindIsKnownByItsWholeRecord(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		n := newNamedPlaces(t, pg)
		n.advance()
		left := n.row()
		n.serves("pointed elsewhere", n.point("b"))
		waiting := n.row()
		for what, b := range map[string][]byte{
			"another installation": n.encoded(record.Owner{Installation: "other", Tenant: tenantID, Generation: left.Generation, Written: left.Written}),
			"another tenant":       n.encoded(record.Owner{Installation: n.id, Tenant: "other", Generation: left.Generation, Written: left.Written}),
			"another time":         n.ownRecord(left.Generation, left.Written.Add(time.Second)),
			"other keys": bytes.Replace(n.ownRecord(left.Generation, left.Written.Add(time.Second)), []byte(left.Written.Add(time.Second).Format(time.RFC3339Nano)),
				[]byte(left.Written.Format(time.RFC3339Nano)), 1),
		} {
			n.put("c", layout.OwnerKey, b)
			if err := n.point("c"); fault.KindOf(err) != fault.Precondition {
				t.Errorf("%s: %v, want it refused", what, err)
			}
			if got := n.row(); got != waiting {
				t.Errorf("%s: the row is %+v, want it as it was, %+v", what, got, waiting)
			}
		}
		n.serves("pointed back", n.point("a"))
		if got := n.row(); got != left {
			t.Errorf("pointed back, the row is %+v, want %+v", got, left)
		}

		n.serves("pointed elsewhere again", n.point("b"))
		n.stopped()
		if err := n.point("a"); fault.KindOf(err) != fault.Precondition {
			t.Errorf("back once a record's write was stopped elsewhere: %v, want it refused", err)
		}
		n.advance()
		if err := n.point("a"); fault.KindOf(err) != fault.Precondition {
			t.Errorf("back once a record was written elsewhere: %v, want it refused", err)
		}
		n.serves("after every refusal", nil)
	})
}

// TestANameWithoutARecordTakesNobodysPlace guards a storage whose name never
// held an owner record, on each database type: a place that holds one, whosever
// it is, or one that does not read, is refused before anything is saved, added
// or pointed at, where it used to be saved and fence the tenant; a place that
// holds files and no record, and one that is not reachable, is taken as it was.
func TestANameWithoutARecordTakesNobodysPlace(t *testing.T) {
	onBoth(t, func(t *testing.T, pg bool) {
		n := newNamedPlaces(t, pg)
		now := time.Now().UTC().Truncate(time.Microsecond)
		for what, b := range map[string][]byte{
			"another installation": n.encoded(record.Owner{Installation: "other", Tenant: tenantID, Generation: 1, Written: now}),
			"this tenant":          n.ownRecord(1, now),
			"no record":            []byte("{}"),
		} {
			n.put("c", layout.OwnerKey, b)
			for how, change := range map[string]func(string) error{"pointed": n.point, "added": func(path string) error { n.remove(); return n.add(path) }} {
				if err := change("c"); fault.KindOf(err) != fault.Precondition || !strings.Contains(fault.Message(err), "holds an owner record") {
					t.Errorf("%s, %s: %v, want it refused", what, how, err)
				}
				if how == "added" {
					n.serves(what+": added where it was", n.add("a"))
				}
			}
			n.serves(what+": after the refusals", nil)
		}
		n.put("files", "data/pat/stu/ser/file", []byte("held"))
		n.serves("pointed at files", n.point("files"))

		gone := n.at("gone")
		if err := os.Remove(filepath.Join(n.root, "lab", "gone")); err != nil {
			t.Fatal(err)
		}
		if got, err := n.ownerCheck().SettleOwner(n.ctx, place.TenantOf(tenantID, "lab", n.st), n.st, gone); err != nil || got == nil || got.Refused != "" {
			t.Errorf("a place not reachable is judged %+v (%v), want it taken", got, err)
		}
	})
}
