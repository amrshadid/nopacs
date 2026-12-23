// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// markerMethod is the method of the audit entry a test writes into a
// tenant's own log, to find out later whose database a store holds.
const markerMethod = "nopacs.test/OldTenantMarker"

// writeMarker writes the marker entry into the tenant named name's log.
func (e *env) writeMarker(r *Registry, name string) {
	e.t.Helper()
	st, err := r.Store(name)
	if err != nil {
		e.t.Fatal(err)
	}
	a := e.audit(markerMethod)
	a.TenantName = name
	if err := st.AppendAudit(context.Background(), a); err != nil {
		e.t.Fatal(err)
	}
}

// hasMarker reports whether st's log holds the marker entry.
func (e *env) hasMarker(st tenant.Store) bool {
	e.t.Helper()
	entries, _, err := st.ListAudit(context.Background(), master.AuditFilter{}, master.Page{Limit: master.MaxPageLimit})
	if err != nil {
		e.t.Fatal(err)
	}
	for _, a := range entries {
		if a.Method == markerMethod {
			return true
		}
	}
	return false
}

// moveAside renames a SQLite database and its -wal and -shm files, as an
// operator moves a removed tenant's database out of the way.
func moveAside(t *testing.T, path string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		err := os.Rename(path+suffix, path+".kept"+suffix)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

// TestCreateRefusesRemovedTenantsDatabase guards that a tenant created under
// the name of a removed one is refused, as Precondition and before anything
// is written, while the removed tenant's SQLite file is still in place: the
// refusal names the file, the master and the registry hold no tenant of
// that name, and the file still holds the removed tenant's data. Once the
// file is moved aside, as the refusal says, the same creation succeeds with
// an empty database that shows none of the removed tenant's data.
func TestCreateRefusesRemovedTenantsDatabase(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := e.newRegistry(e.config())
	e.create(r, "id-old", "lab", driver.SQLiteDriver, "")
	e.writeMarker(r, "lab")
	removed, err := r.Remove(ctx, "lab", e.audit("DeleteTenant"), master.LocalOperator())
	if err != nil {
		t.Fatal(err)
	}
	path, err := driver.SQLiteTenants{DataDir: e.data}.Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	if removed.Location != path {
		t.Fatalf("the removal left the data at %q, want %q", removed.Location, path)
	}

	_, recorded, err := r.Create(ctx, NewTenant{ID: "id-new", Name: "lab", Driver: driver.SQLiteDriver}, e.audit("CreateTenant"), master.LocalOperator())
	if fault.KindOf(err) != fault.Precondition {
		t.Fatalf("Create over the removed tenant's file = %v (kind %v), want precondition", err, fault.KindOf(err))
	}
	msg := fault.Message(err)
	if !strings.HasPrefix(msg, fault.ReasonTenantDataLeft+": ") {
		t.Errorf("the refusal %q does not begin with its reason", msg)
	}
	for _, want := range []string{path, "moving it aside", "restoring the installation's backup"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the refusal %q does not say %q", msg, want)
		}
	}
	if recorded {
		t.Error("a creation refused before anything was written says it recorded its request")
	}
	if _, merr := e.master.TenantByName(ctx, "lab"); fault.KindOf(merr) != fault.NotFound {
		t.Errorf("the master has a tenant lab after the refusal (%v)", merr)
	}
	if st, known := r.State("lab"); known {
		t.Errorf("the registry knows lab after the refusal, %s", st.State)
	}
	if _, serr := r.Store("lab"); fault.KindOf(serr) != fault.NotFound {
		t.Errorf("Store(lab) after the refusal = %v, want NotFound", serr)
	}
	old, err := driver.SQLiteTenants{DataDir: e.data}.Open(ctx, "id-old", "lab", "")
	if err != nil {
		t.Fatal(err)
	}
	if !e.hasMarker(old) {
		t.Error("the removed tenant's file lost its data to the refused creation")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}

	moveAside(t, path)
	e.create(r, "id-new", "lab", driver.SQLiteDriver, "")
	st, err := r.Store("lab")
	if err != nil {
		t.Fatal(err)
	}
	if e.hasMarker(st) {
		t.Error("the new tenant lab shows the removed tenant's data")
	}
}

// TestCreateRefusesFilesInArea guards that a new tenant is refused, as
// Precondition with the reason TENANT_DATA_LEFT naming the directory and
// what it holds, while one of its areas (an incoming area, a TLS directory)
// holds a file a removed tenant of that name left, and is created when the
// areas hold only empty directories.
func TestCreateRefusesFilesInArea(t *testing.T) {
	cases := []struct {
		name, area, file, says string
	}{
		{"incoming", "incoming", filepath.Join("dicom", "ab", "abcdef.new"), "received or quarantined"},
		{"tls", "tls", "client-key.pem", "TLS credentials"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			e := newEnv(t)
			cfg := e.config()
			cfg.Areas = func(name string) []Area {
				return []Area{
					{Dir: filepath.Join(e.data, "incoming", name), Holds: "files a removed tenant received or quarantined"},
					{Dir: filepath.Join(e.data, "tls", name), Holds: "a removed tenant's TLS credentials", Note: "move them back once it is made"},
				}
			}
			r := e.newRegistry(cfg)
			dir := filepath.Join(e.data, c.area, "lab")
			file := filepath.Join(dir, c.file)
			if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte("left"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, recorded, err := r.Create(ctx, NewTenant{ID: "id-lab", Name: "lab", Driver: driver.SQLiteDriver}, e.audit("CreateTenant"), master.LocalOperator())
			msg := fault.Message(err)
			if fault.KindOf(err) != fault.Precondition || !strings.HasPrefix(msg, fault.ReasonTenantDataLeft+": ") ||
				!strings.Contains(msg, dir) || !strings.Contains(msg, c.says) {
				t.Fatalf("Create with a file in %s = %v (kind %v), want precondition naming %s and %q", c.area, err, fault.KindOf(err), dir, c.says)
			}
			if recorded {
				t.Error("a creation refused before anything was written says it recorded its request")
			}
			if _, merr := e.master.TenantByName(ctx, "lab"); fault.KindOf(merr) != fault.NotFound {
				t.Errorf("the master has a tenant lab after the refusal (%v)", merr)
			}
			if path, _ := (driver.SQLiteTenants{DataDir: e.data}).Path("lab"); fileExists(path) {
				t.Error("the refused creation made the tenant's database file")
			}
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			e.create(r, "id-lab", "lab", driver.SQLiteDriver, "")
		})
	}
}

// TestFailedCreateLeavesTheNameFree guards that a creation that fails after
// its database was opened (here its migration fails) removes what it made
// there, so the name is not refused afterwards: the database file is gone,
// the request's entry says it was discarded, and a creation of the same
// name with a new id succeeds.
func TestFailedCreateLeavesTheNameFree(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := e.newRegistry(e.config())
	e.flaky.set("lab", broken)
	a := e.audit("CreateTenant")
	if _, _, err := r.Create(ctx, NewTenant{ID: "id-first", Name: "lab", Driver: flakyDriver, Address: flakyAddress("lab")}, a, master.LocalOperator()); err == nil {
		t.Fatal("the creation whose migration fails succeeded")
	}
	path, err := e.flaky.sqlite.Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"", "-wal", "-shm"} {
		if fileExists(path + s) {
			t.Errorf("the failed creation left %s%s", path, s)
		}
	}
	entries, _, err := e.master.ListAudit(ctx, master.AuditFilter{TenantName: "lab"}, master.Page{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	discarded := ""
	for _, en := range entries {
		if en.ID == a.ID {
			discarded = en.Details[DetailDiscarded]
		}
	}
	if discarded != "true" {
		t.Errorf("the failed request's entry says discarded %q, want true", discarded)
	}
	e.flaky.set("lab", up)
	e.create(r, "id-second", "lab", flakyDriver, flakyAddress("lab"))
}

// TestCreatePastItsDeadlineLeavesTheNameFree guards a creation whose open
// outlives its deadline and ends a moment later, as on a slow disk: the
// undoing waits for it and then removes what it made, so a retry of the name
// is not refused over the remains.
func TestCreatePastItsDeadlineLeavesTheNameFree(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	cfg := e.config()
	cfg.OpenTimeout = 100 * time.Millisecond
	r := e.newRegistry(cfg)
	e.flaky.set("lab", stuck)
	a := e.audit("CreateTenant")
	failed := make(chan error, 1)
	go func() {
		_, _, err := r.Create(ctx, NewTenant{ID: "id-first", Name: "lab", Driver: flakyDriver, Address: flakyAddress("lab")}, a, master.LocalOperator())
		failed <- err
	}()
	waitFor(t, "the open to outlive its deadline", func() bool {
		en := (*r.entries.Load())["lab"]
		return en != nil && en.opening.Load()
	})
	time.Sleep(100 * time.Millisecond) // the undoing has begun by now
	e.flaky.unstick()
	if err := <-failed; fault.KindOf(err) != fault.Unavailable {
		t.Fatalf("the creation past its deadline ended with %v, want unavailable", err)
	}
	entries, _, err := e.master.ListAudit(ctx, master.AuditFilter{TenantName: "lab"}, master.Page{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	discarded := ""
	for _, en := range entries {
		if en.ID == a.ID {
			discarded = en.Details[DetailDiscarded]
		}
	}
	if discarded != "true" {
		t.Errorf("the failed request's entry says discarded %q, want true", discarded)
	}
}

// TestCreateOpenFollowsTheRequestsDeadline guards that a creation's open of
// the file it has just made is bounded by the request's deadline, less what
// its answer needs, and not only by the open timeout sized for a server's
// start: an open slower than that timeout, within the time the person said
// they wait, makes the tenant ready instead of undoing it, as a new SQLite
// file on a loaded machine does.
func TestCreateOpenFollowsTheRequestsDeadline(t *testing.T) {
	e := newEnv(t)
	cfg := e.config()
	cfg.OpenTimeout = 100 * time.Millisecond
	cfg.MigrateTimeout = time.Minute // as the server's: a bound of its own
	r := e.newRegistry(cfg)
	r.lateWait = 200 * time.Millisecond
	e.flaky.set("lab", late)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	type created struct {
		row master.Tenant
		err error
	}
	done := make(chan created, 1)
	go func() {
		row, _, err := r.Create(ctx, NewTenant{ID: "id-lab", Name: "lab", Driver: flakyDriver, Address: flakyAddress("lab")}, e.audit("CreateTenant"), master.LocalOperator())
		done <- created{row, err}
	}()
	waitFor(t, "the open to begin", func() bool { return e.flaky.opensOf("lab") > 0 })
	// Several open timeouts pass with the open still running; the request
	// allows about 54 seconds more.
	time.Sleep(5 * cfg.OpenTimeout)
	e.flaky.unstick()
	got := <-done
	if got.err != nil || got.row.State != master.StateReady {
		t.Fatalf("a creation whose open took longer than the open timeout and less than its request allows = %s, %v; want ready", got.row.State, got.err)
	}
}

// fileExists reports whether path names anything.
func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// TestCreateRepeatKeepsItsDatabase guards that the refusal is for a new
// tenant only: a creation repeated with the same id, name and type, whose
// row and database are its own, still answers the tenant.
func TestCreateRepeatKeepsItsDatabase(t *testing.T) {
	e := newEnv(t)
	r := e.newRegistry(e.config())
	e.create(r, "id-lab", "lab", driver.SQLiteDriver, "")
	e.writeMarker(r, "lab")
	got := e.create(r, "id-lab", "lab", driver.SQLiteDriver, "")
	if got.ID != "id-lab" || got.State != master.StateReady {
		t.Fatalf("the repeat answered %s %s, want id-lab ready", got.ID, got.State)
	}
}

// TestRegisteredRowOpensExistingDatabase guards that the refusal belongs to
// Create alone: a tenant's row written by a restore or an import, beside a
// database that is already there, is opened at start and serves that
// database's data.
func TestRegisteredRowOpensExistingDatabase(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	r := e.newRegistry(e.config())
	e.create(r, "id-lab", "lab", driver.SQLiteDriver, "")
	e.writeMarker(r, "lab")
	if _, err := r.Remove(ctx, "lab", e.audit("DeleteTenant"), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(ctx); err != nil {
		t.Fatal(err)
	}

	sealed, err := e.keys.Seal(addressContext("id-lab"), nil)
	if err != nil {
		t.Fatal(err)
	}
	row := master.Tenant{ID: "id-lab", Name: "lab", Driver: driver.SQLiteDriver, SealedAddress: sealed, State: master.StateReady, Created: e.clock.Now()}
	a := e.audit("ImportTenant")
	a.TenantName, a.Object = "lab", "tenant/lab"
	if err := e.master.CreateTenant(ctx, row, a, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	r2 := e.newRegistry(e.config())
	if err := r2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := r2.Store("lab")
	if err != nil {
		t.Fatalf("the registered tenant is not served: %v", err)
	}
	if !e.hasMarker(st) {
		t.Error("the registered tenant does not serve the database that was there")
	}
}
