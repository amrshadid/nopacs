// SPDX-License-Identifier: Apache-2.0

package driver

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
)

// TestSQLiteTenantPath guards the file a tenant on SQLite gets: exactly
// <data-dir>/tenants/<name>.db, absolute, for a valid name, and nothing at
// all for a name that would put a file anywhere else. The master validates
// names before they get here; this is the second wall, so it is tested with
// names the master would refuse.
func TestSQLiteTenantPath(t *testing.T) {
	data := t.TempDir()
	d := SQLiteTenants{DataDir: data}
	got, err := d.Path("lab-2")
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.Abs(filepath.Join(data, "tenants", "lab-2.db"))
	if got != want {
		t.Errorf("Path(lab-2) = %s, want %s", got, want)
	}
	hostile := []string{
		"", ".", "..", "../escape", "a/../../escape", "/etc/passwd", `..\escape`, `a\b`,
		"tenants/../../x", "lab\x00", "c:x", "Lab", "-lab", strings.Repeat("a", 64),
	}
	for _, name := range hostile {
		p, err := d.Path(name)
		if err == nil {
			t.Errorf("Path(%q) = %s, want an error", name, p)
			continue
		}
		if fault.KindOf(err) != fault.Invalid {
			t.Errorf("Path(%q): %v, want Invalid", name, err)
		}
	}
	// Windows reserves device names: a file named con.db is the console,
	// not a file, before Windows 11. The tenant name rule refuses them on
	// every system, so a data directory moved to Windows keeps working.
	for _, device := range []string{"con", "nul", "com1", "lpt9"} {
		if _, err := d.Path(device); fault.KindOf(err) != fault.Invalid {
			t.Errorf("Path(%s) = %v, want Invalid on %s too", device, err, runtime.GOOS)
		}
	}
	if _, err := (SQLiteTenants{}).Path("lab"); fault.KindOf(err) != fault.Internal {
		t.Errorf("no data directory: %v, want Internal", err)
	}
}

// TestSQLiteTenantOpen guards that opening a tenant on SQLite makes the
// tenants directory private and the file where Path says, that an address
// is refused as the API contract says, and that the store works.
func TestSQLiteTenantOpen(t *testing.T) {
	ctx := context.Background()
	data := t.TempDir()
	d := SQLiteTenants{DataDir: data}
	if _, err := d.Open(ctx, "id-lab", "lab", "sqlite:/elsewhere.db"); fault.KindOf(err) != fault.Invalid {
		t.Errorf("an address for a tenant on SQLite: %v, want Invalid", err)
	}
	if _, err := d.Location("lab", "x"); fault.KindOf(err) != fault.Invalid {
		t.Errorf("Location with an address: %v, want Invalid", err)
	}
	s, err := d.Open(ctx, "id-lab", "lab", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	path, _ := d.Path("lab")
	if _, err := os.Stat(path); err != nil {
		t.Errorf("the tenant's file is not at %s: %v", path, err)
	}
	if loc, err := d.Location("lab", ""); err != nil || loc != path {
		t.Errorf("Location = %q, %v; want %s", loc, err, path)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(filepath.Join(data, "tenants"))
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode&0o077 != 0 {
			t.Errorf("the tenants directory has mode %v, want no access for group or others", mode)
		}
	}
}

// TestSQLiteTenantsDirectoryCannotBeMade guards the failure to make the
// tenants directory, here because the data directory is a file: the open is
// Unavailable (the registry retries it), says which directory, and names no
// path.
func TestSQLiteTenantsDirectoryCannotBeMade(t *testing.T) {
	data := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(data, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := SQLiteTenants{DataDir: data}.Open(context.Background(), "id-lab", "lab", "")
	if fault.KindOf(err) != fault.Unavailable || !strings.HasPrefix(fault.Message(err), "the tenants directory cannot be made") {
		t.Errorf("Open under a file = %v, want Unavailable saying the tenants directory cannot be made", err)
	}
	if err != nil && strings.Contains(err.Error(), data) {
		t.Errorf("the error names the path: %v", err)
	}
}

// TestSQLiteTenantOccupied guards what counts as a database already at a
// SQLite tenant's file, which a new tenant of that name is refused over:
// nothing there, or an empty file, is free; a file with bytes, a -wal file
// beside it, or a database a tenant used is occupied. A link is left to
// Open, which refuses it. Discard removes the file with its -wal and -shm
// files, and finds nothing to do when they are gone.
func TestSQLiteTenantOccupied(t *testing.T) {
	ctx := context.Background()
	d := SQLiteTenants{DataDir: t.TempDir()}
	path, err := d.Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	want := func(what string, occupied bool) {
		t.Helper()
		got, _, _, err := d.Occupied(ctx, "lab", "")
		if err != nil || got != occupied {
			t.Errorf("Occupied with %s = %v, %v; want %v", what, got, err, occupied)
		}
	}
	reset := func() {
		for _, s := range []string{"", "-wal", "-shm"} {
			if err := os.Remove(path + s); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	want("nothing at the path", false)
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want("an empty file", false)
	if err := os.WriteFile(path+"-wal", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	want("an empty file and a -wal file", true)
	reset()
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	want("a file with bytes", true)
	reset()
	st, err := d.Open(ctx, "id-lab", "lab", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	want("a tenant's database", true)
	if err := d.Discard(ctx, "id-lab", "lab", "", nil); err != nil {
		t.Fatal(err)
	}
	want("the database discarded", false)
	for _, s := range []string{"", "-wal", "-shm"} {
		if _, err := os.Lstat(path + s); !os.IsNotExist(err) {
			t.Errorf("Discard left %s%s (%v)", path, s, err)
		}
	}
	if err := d.Discard(ctx, "id-lab", "lab", "", nil); err != nil {
		t.Errorf("Discard with nothing there: %v", err)
	}
	if runtime.GOOS != "windows" {
		target := filepath.Join(filepath.Dir(path), "elsewhere.db")
		if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		want("a link", false)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSQLiteDiscardKeepsWhatWasThere guards that Discard removes only a file
// the failed creation made: an operator's link at the tenant's path (which
// Occupied counts as free and Open refuses) and an empty file that was
// there before the creation are left in place, as Precondition, with the
// link's target untouched, and a link put at the path after a check that
// found nothing is not removed either.
func TestSQLiteDiscardKeepsWhatWasThere(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need privileges on Windows")
	}
	ctx := context.Background()
	d := SQLiteTenants{DataDir: t.TempDir()}
	path, err := d.Path("lab")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(filepath.Dir(path), "elsewhere.db")
	if err := os.WriteFile(target, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	occupied, _, before, err := d.Occupied(ctx, "lab", "")
	if err != nil || occupied {
		t.Fatalf("Occupied with a link = %v, %v; want free", occupied, err)
	}
	if err := d.Discard(ctx, "id-lab", "lab", "", before); fault.KindOf(err) != fault.Precondition {
		t.Errorf("Discard over a link that was there = %v, want precondition", err)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the operator's link is gone or changed after Discard (%v)", err)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != "x" {
		t.Errorf("the link's target reads %q, %v after Discard", b, err)
	}

	// Free when checked, a link when discarded: not the creation's file.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_, _, before, err = d.Occupied(ctx, "lab", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := d.Discard(ctx, "id-lab", "lab", "", before); fault.KindOf(err) != fault.Precondition {
		t.Errorf("Discard over a link put there later = %v, want precondition", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("the link put there later is gone after Discard (%v)", err)
	}

	// An empty file that was there before the creation.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	occupied, _, before, err = d.Occupied(ctx, "lab", "")
	if err != nil || occupied {
		t.Fatalf("Occupied with an empty file = %v, %v; want free", occupied, err)
	}
	if err := os.WriteFile(path, []byte("written by the creation"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := d.Discard(ctx, "id-lab", "lab", "", before); fault.KindOf(err) != fault.Precondition {
		t.Errorf("Discard over a file that was there before = %v, want precondition", err)
	}
	if _, err := os.Lstat(path); err != nil {
		t.Errorf("the file that was there before is gone after Discard (%v)", err)
	}
}

// TestSQLiteOccupiedAnAddress guards that Occupied refuses an address, as a
// SQLite tenant takes none.
func TestSQLiteOccupiedAnAddress(t *testing.T) {
	ctx := context.Background()
	d := SQLiteTenants{DataDir: t.TempDir()}
	if _, _, _, err := d.Occupied(ctx, "lab", "postgres://x/y"); fault.KindOf(err) != fault.Invalid {
		t.Errorf("Occupied with an address = %v, want Invalid", err)
	}
}

// TestPostgresTenantsLocation guards what the registry records of a Postgres
// tenant: host, port and database without the user or the password, and a
// fixed Invalid message that repeats nothing of an address that cannot be
// used. It needs no Postgres.
func TestPostgresTenantsLocation(t *testing.T) {
	t.Setenv("PGSSLMODE", "")
	d := PostgresTenants{}
	got, err := d.Location("lab", "postgres://admin:hunter2@db.example:6543/labdb?sslmode=verify-full") //nolint:gosec // G101: a made-up password whose absence from the error is the point.
	if err != nil || got != "db.example:6543/labdb" {
		t.Errorf("Location = %q, %v; want db.example:6543/labdb", got, err)
	}
	for _, address := range []string{
		"", "sqlite:/tmp/x.db",
		"postgres://admin:hunter2@db.example/labdb", // another machine, no sslmode
		"postgres://admin:hunter2@127.0.0.1:notaport/labdb",
	} {
		got, err := d.Location("lab", address)
		if fault.KindOf(err) != fault.Invalid || got != "" {
			t.Errorf("Location(%q) = %q, %v; want Invalid", address, got, err)
		}
		tenanttest.CheckErrorHidesSecrets(t, err, "hunter2", "db.example", "admin", "127.0.0.1")
	}
	_, err = d.Open(context.Background(), "t1", "lab", "postgres://admin:hunter2@127.0.0.1:1/labdb?sslmode=disable&connect_timeout=2") //nolint:gosec // G101: made up.
	if fault.KindOf(err) != fault.Unavailable {
		t.Errorf("Open of a database that does not answer = %v, want Unavailable", err)
	}
	tenanttest.CheckErrorHidesSecrets(t, err, "hunter2", "admin", "127.0.0.1")
}

// TestDriversSayHowManyFilesATenantHolds guards the optional method the
// registry reads for its warning about open files: eleven for a SQLite tenant
// (its files), the default pool's size for a Postgres tenant (its sockets).
func TestDriversSayHowManyFilesATenantHolds(t *testing.T) {
	var sqliteCounter interface{ FilesPerTenant() int } = SQLiteTenants{}
	var postgresCounter interface{ FilesPerTenant() int } = PostgresTenants{}
	if got := sqliteCounter.FilesPerTenant(); got != 11 {
		t.Errorf("a SQLite tenant holds %d files, want 11", got)
	}
	if got := postgresCounter.FilesPerTenant(); got != 4 {
		t.Errorf("a Postgres tenant holds %d sockets, want 4", got)
	}
}

// secretDir is a recognizable string put in a data directory's path, so the
// tests can show that no error the driver returns repeats the path.
const secretDir = "SECRET-PATH-q7Zr" //nolint:gosec // G101: a marker searched for, not a credential.

// sqliteFailures makes, under a data directory whose path holds secretDir,
// every failure the SQLite tenant driver can produce for the tenant "lab",
// one data directory each, and returns them by name with each directory.
// On Windows the cases that need Unix modes or links are left out.
func sqliteFailures(t *testing.T) map[string]string {
	t.Helper()
	cases := map[string]func(data, tenants, path string){
		"a data directory that is a file": func(data, _, _ string) {
			if err := os.RemoveAll(data); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(data, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a file that is not a database": func(_, _, path string) {
			if err := os.WriteFile(path, []byte(strings.Repeat("not a database\n", 400)), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"a directory at the path": func(_, _, path string) {
			if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
		},
	}
	if runtime.GOOS != "windows" {
		cases["a file others can read"] = func(_, _, path string) {
			if err := os.WriteFile(path, nil, 0o644); err != nil { //nolint:gosec // G306: the loose mode is what is tested.
				t.Fatal(err)
			}
		}
		cases["a tenants directory others can write"] = func(_, tenants, _ string) {
			if err := os.Chmod(tenants, 0o777); err != nil { //nolint:gosec // G302: the loose mode is what is tested.
				t.Fatal(err)
			}
		}
		cases["a symbolic link at the path"] = func(data, _, path string) {
			target := filepath.Join(data, "elsewhere.db")
			if err := os.WriteFile(target, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, path); err != nil {
				t.Fatal(err)
			}
		}
	}
	out := map[string]string{}
	for name, make := range cases {
		data := filepath.Join(t.TempDir(), secretDir, "data")
		tenants := filepath.Join(data, TenantsDir)
		if err := os.MkdirAll(tenants, 0o700); err != nil {
			t.Fatal(err)
		}
		make(data, tenants, filepath.Join(tenants, "lab.db"))
		out[name] = data
	}
	return out
}

// TestSQLiteFailuresHideThePath guards the rule the registry relies on: no
// failure the SQLite tenant driver can produce carries the database's path
// in its message or its text, so no state reason, error or log line built
// from it does (tenanttest.CheckErrorHidesSecrets, the same check the other
// drivers run).
func TestSQLiteFailuresHideThePath(t *testing.T) {
	for name, data := range sqliteFailures(t) {
		t.Run(name, func(t *testing.T) {
			_, err := SQLiteTenants{DataDir: data}.Open(context.Background(), "id-lab", "lab", "")
			if err == nil {
				t.Fatal("the failure was not produced")
			}
			tenanttest.CheckErrorHidesSecrets(t, err, secretDir, data, filepath.Join(data, TenantsDir, "lab.db"))
			t.Logf("%v: %s", fault.KindOf(err), fault.Message(err))
		})
	}
}
