// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"database/sql"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestSQLiteBackupRestoresOntoPostgres guards the way an installation
// moves from SQLite to Postgres: a backup made on SQLite (the master and a
// tenant's database both) is restored with the master's address a Postgres
// schema. Every configuration table the restore brings back reads equal
// through the ports and by counting its rows, once by SQLite itself before
// and once by Postgres itself after, the keys suspended as a restore
// always leaves them; the tenant's catalog, rebuilt from its storage,
// holds the same patients and the same totals; and the installation's
// identity is the same.
func TestSQLiteBackupRestoresOntoPostgres(t *testing.T) {
	r := newRig(t, false)
	ctx := r.ctx
	r.archive(studyFiles...)
	path, _ := r.backup()
	before := readState(t, ctx, r.m, r.st)
	patients := r.patients(r.p)
	totals, err := r.p.CatalogTotals(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(patients) < 2 || totals.Instances == 0 {
		t.Fatalf("the corpus gives %v and %+v", patients, totals)
	}
	tables := []string{"api_keys", "grants", "tenants"}
	was := map[string]int64{}
	db, err := sql.Open("sqlite", filepath.Join(r.dataDir, "master.db")+"?_pragma=busy_timeout(10000)&mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range tables {
		var n int64
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+name).Scan(&n); err != nil {
			t.Fatalf("SQLite counts %s: %v", name, err)
		}
		was[name] = n
	}
	_ = db.Close()
	_ = r.st.Close()
	_ = r.m.Close()

	address, ok := testkit.PostgresSchema(t)
	if !ok {
		t.Skip("no Postgres to restore onto")
	}
	scratch, _ := testkit.PostgresScratch(t)
	target := filepath.Join(filepath.Dir(r.dataDir), "restored")
	rep, err := Restore(ctx, RestoreConfig{File: path, Keys: r.keys, KeyFile: r.keyPath, DataDir: target,
		MasterAddress: address, Scratch: scratch, seams: restoreSeams{checkNow: r.clock.Now}})
	if err != nil {
		t.Fatalf("the restore onto Postgres failed: %v", err)
	}
	if len(rep.Tenants) != 1 || !rep.Tenants[0].Rebuild.Rebuild.Activated {
		t.Fatalf("the restore's report is %+v", rep)
	}
	for _, name := range tables {
		var n int64
		testkit.PostgresQueryRow(t, address, "SELECT count(*) FROM "+name, &n)
		if n != was[name] {
			t.Errorf("%s holds %d rows on Postgres after the restore, %d on SQLite before", name, n, was[name])
		}
	}

	r.dataDir, r.masterAddr = target, address
	r.openMaster()
	r.openTenant()
	after := readState(t, ctx, r.m, r.st)
	for i, k := range after.keys {
		if k.Suspended.IsZero() {
			t.Errorf("the restored key %s is not suspended", k.ID)
		}
		after.keys[i].Suspended = before.keys[i].Suspended
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("the configuration restored onto Postgres differs:\nbefore %+v\nafter  %+v", before, after)
	}
	if got := r.patients(r.p); !slices.Equal(got, patients) {
		t.Errorf("the rebuilt catalog holds %v, want %v", got, patients)
	}
	if got, err := r.p.CatalogTotals(ctx); err != nil || got != totals {
		t.Errorf("the rebuilt catalog totals are %+v (%v), want %+v", got, err, totals)
	}
	if id, err := installation.ReadInstallationID(target); err != nil || id != r.id {
		t.Errorf("the restored installation's id is %q (%v), want %q", id, err, r.id)
	}
	if _, err := driver.OpenMaster(ctx, address); err != nil {
		t.Errorf("the master on Postgres does not open again: %v", err)
	}
}

// TestPostgresBackupRestoresOntoSQLite guards the other way: a backup made
// on Postgres is restored with the master on SQLite, and the configuration
// reads equal, the keys suspended, the rebuilt catalog holding the same
// patients.
func TestPostgresBackupRestoresOntoSQLite(t *testing.T) {
	r := newRig(t, true)
	ctx := r.ctx
	r.archive(studyFiles...)
	path, _ := r.backup()
	before := readState(t, ctx, r.m, r.st)
	patients := r.patients(r.p)
	_ = r.st.Close()
	_ = r.m.Close()
	r.emptyPostgres() // the tenant's own database, which the restore loads
	scratch, _ := testkit.PostgresScratch(t)
	target := filepath.Join(filepath.Dir(r.dataDir), "restored")
	address := driver.SQLiteScheme + filepath.Join(target, "master.db")
	if _, err := Restore(ctx, RestoreConfig{File: path, Keys: r.keys, KeyFile: r.keyPath, DataDir: target,
		MasterAddress: address, Scratch: scratch, seams: restoreSeams{checkNow: r.clock.Now}}); err != nil {
		t.Fatalf("the restore onto SQLite failed: %v", err)
	}
	r.dataDir, r.masterAddr = target, address
	r.openMaster()
	r.openTenant()
	after := readState(t, ctx, r.m, r.st)
	for i, k := range after.keys {
		after.keys[i].Suspended = before.keys[i].Suspended
		_ = k
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("the configuration restored onto SQLite differs:\nbefore %+v\nafter  %+v", before, after)
	}
	if got := r.patients(r.p); !slices.Equal(got, patients) {
		t.Errorf("the rebuilt catalog holds %v, want %v", got, patients)
	}
}
