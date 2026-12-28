// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
)

// TestUploaderRoleMigrationKeepsEveryGrant guards the master's migration
// that adds the uploader role, on a database at schema 2 that holds a grant
// of each role on a tenant and of each installation role: SQLite cannot
// change a CHECK in place, so the grants table is made again, and after it
// every grant reads back as it was, its two indexes are there and used,
// the foreign keys to api_keys and tenants still refuse a row that names
// neither, the CHECK takes uploader and still refuses a role that is none,
// and the scope rule still holds.
func TestUploaderRoleMigrationKeepsEveryGrant(t *testing.T) {
	ctx := context.Background()
	if masterMigrationsErr != nil {
		t.Fatal(masterMigrationsErr)
	}
	if len(masterMigrations) < 3 {
		t.Fatalf("%d master migrations", len(masterMigrations))
	}
	path := filepath.Join(t.TempDir(), "master.db")
	p, err := openPools(ctx, path, masterDB, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.close() }()
	if v, err := sqlkit.Migrate(ctx, p.write, dialect, masterMigrations[:2]); err != nil || v != 2 {
		t.Fatalf("Migrate to 2 = %d, %v", v, err)
	}
	exec := func(q string, args ...any) error {
		_, err := p.write.ExecContext(ctx, q, args...)
		return err
	}
	hash := strings.Repeat("h", 32)
	for _, k := range []string{"k1", "k2", "k3", "k4", "k5"} {
		if err := exec(`INSERT INTO api_keys (id, hash, holder, created) VALUES (?, ?, 'test', 1)`, k, []byte(hash)); err != nil {
			t.Fatal(err)
		}
	}
	for _, tn := range []string{"t1", "t2"} {
		if err := exec(`INSERT INTO tenants (id, name, driver, address, state, state_reason, created) VALUES (?, ?, 'sqlite', x'01', 'ready', '', 1)`, tn, "n"+tn); err != nil {
			t.Fatal(err)
		}
	}
	before := []string{
		"k1||reader", "k1|t1|reader", "k2|t1|writer", "k3|t1|operator", "k4|t1|admin",
		"k2||operator", "k3||admin", "k4|t2|reader", "k5|t2|writer",
	}
	for _, g := range before {
		f := strings.Split(g, "|")
		var tenant any
		if f[1] != "" {
			tenant = f[1]
		}
		if err := exec(`INSERT INTO grants (key_id, scope, tenant_id, role) VALUES (?, ?, ?, ?)`, f[0], f[1], tenant, f[2]); err != nil {
			t.Fatalf("grant %s at schema 2: %v", g, err)
		}
	}
	if err := exec(`INSERT INTO grants (key_id, scope, tenant_id, role) VALUES ('k5', 't1', 't1', 'uploader')`); err == nil {
		t.Fatal("schema 2 took an uploader grant: the test does not start from the old CHECK")
	}

	if v, err := sqlkit.Migrate(ctx, p.write, dialect, masterMigrations); err != nil || v != len(masterMigrations) {
		t.Fatalf("Migrate = %d, %v", v, err)
	}
	rows, err := p.read.QueryContext(ctx, `SELECT key_id, scope, coalesce(tenant_id, ''), role FROM grants`)
	if err != nil {
		t.Fatal(err)
	}
	var after []string
	for rows.Next() {
		var k, s, tn, r string
		if err := rows.Scan(&k, &s, &tn, &r); err != nil {
			t.Fatal(err)
		}
		if s != tn {
			t.Errorf("grant %s %s: tenant %q", k, s, tn)
		}
		after = append(after, k+"|"+s+"|"+r)
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	slices.Sort(before)
	slices.Sort(after)
	if !slices.Equal(before, after) {
		t.Errorf("grants after the migration:\n%v\nwant\n%v", after, before)
	}

	var indexes []string
	ix, err := p.read.QueryContext(ctx, `SELECT name FROM sqlite_schema WHERE type = 'index' AND tbl_name = 'grants' AND sql IS NOT NULL ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	for ix.Next() {
		var n string
		if err := ix.Scan(&n); err != nil {
			t.Fatal(err)
		}
		indexes = append(indexes, n)
	}
	_ = ix.Close()
	if !slices.Equal(indexes, []string{"grants_by_scope", "grants_by_tenant"}) {
		t.Errorf("indexes of grants = %v", indexes)
	}
	for q, want := range map[string]string{
		`SELECT key_id FROM grants WHERE scope = 't1' ORDER BY key_id`: "grants_by_scope",
		`SELECT key_id FROM grants WHERE tenant_id = 't2'`:             "grants_by_tenant",
	} {
		var plan strings.Builder
		pr, err := p.read.QueryContext(ctx, "EXPLAIN QUERY PLAN "+q)
		if err != nil {
			t.Fatal(err)
		}
		for pr.Next() {
			var id, parent, unused int
			var detail string
			if err := pr.Scan(&id, &parent, &unused, &detail); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(detail + "; ")
		}
		_ = pr.Close()
		if !strings.Contains(plan.String(), want) {
			t.Errorf("%s: plan %q does not use %s", q, plan.String(), want)
		}
	}

	if err := exec(`INSERT INTO grants (key_id, scope, tenant_id, role) VALUES ('k5', 't1', 't1', 'uploader')`); err != nil {
		t.Errorf("an uploader grant after the migration: %v", err)
	}
	for what, q := range map[string]string{
		"a role that is none":    `INSERT INTO grants (key_id, scope, tenant_id, role) VALUES ('k1', 't2', 't2', 'owner')`,
		"a key not there":        `INSERT INTO grants (key_id, scope, tenant_id, role) VALUES ('nokey', 't1', 't1', 'reader')`,
		"a tenant not there":     `INSERT INTO grants (key_id, scope, tenant_id, role) VALUES ('k1', 't9', 't9', 'reader')`,
		"a scope not its tenant": `INSERT INTO grants (key_id, scope, tenant_id, role) VALUES ('k5', 't2', 't1', 'reader')`,
		"a second grant":         `INSERT INTO grants (key_id, scope, tenant_id, role) VALUES ('k1', 't1', 't1', 'admin')`,
	} {
		if err := exec(q); err == nil {
			t.Errorf("%s: taken after the migration", what)
		}
	}
	var fk int
	if err := p.read.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check('grants')`).Scan(&fk); err != nil || fk != 0 {
		t.Errorf("foreign key check of grants = %d, %v", fk, err)
	}
}
