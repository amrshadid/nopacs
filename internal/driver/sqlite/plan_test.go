// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/master"
)

// TestRolesForPlan guards that RolesFor's one statement, which runs on every
// request with a key, is point lookups of indexes: the tenants' unique index
// on name and the grants' primary key, never a scan of either table. It
// fills both tables, runs ANALYZE, and logs SQLite's plan of the very
// statement the driver prepares.
func TestRolesForPlan(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "master.db")
	m, err := OpenMaster(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, stmt := range []string{
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
		 INSERT INTO api_keys (id, hash, holder, created) SELECT printf('Key%06d', i), zeroblob(32), 'plan', 0 FROM n`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 2000)
		 INSERT INTO tenants (id, name, driver, address, state, state_reason, created) SELECT 't' || i, 'tenant' || i, 'sqlite', x'01', 'ready', '', 0 FROM n`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
		 INSERT INTO grants (key_id, scope, tenant_id, role) SELECT printf('Key%06d', i), 't' || (i % 2000 + 1), 't' || (i % 2000 + 1), 'reader' FROM n`,
		`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
		 INSERT INTO grants (key_id, scope, tenant_id, role) SELECT printf('Key%06d', i), '', NULL, 'admin' FROM n`,
		`ANALYZE`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	rows, err := db.QueryContext(ctx, `EXPLAIN QUERY PLAN `+rolesForSQL, "Key010000", "tenant1000")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(plan, "\n")
	t.Logf("RolesFor plan:\n%s", text)
	for _, line := range plan {
		if strings.HasPrefix(line, "SCAN ") && !strings.HasPrefix(line, "SCAN one") && !strings.Contains(line, "CONSTANT ROW") {
			t.Errorf("RolesFor scans a table: %q", line)
		}
	}
	for _, want := range []string{"SEARCH t USING INDEX", "SEARCH grants USING INDEX"} {
		if !strings.Contains(text, want) {
			t.Errorf("RolesFor's plan has no %q", want)
		}
	}
}

// TestHiddenSeriesByIDUsesAnIndex guards the read of a series a delete hid
// whole by its id alone (a job's unit started after the delete): the table's
// key leads with the correction, so without an index of its own on id the
// read scans every hidden series. The statement is the one the shared SQL
// runs.
func TestHiddenSeriesByIDUsesAnIndex(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "tenant.db")
	s, err := OpenTenant(ctx, path, "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(ctx, `EXPLAIN QUERY PLAN SELECT patient_label, study_label, label, storage, series_uid FROM hidden_series WHERE id = ?
		ORDER BY correction_id DESC LIMIT 1`, 7)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(detail, "SCAN hidden_series") {
			t.Errorf("the read of a hidden series by id scans the table: %q", detail)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// TestAuditObjectPlans guards that a listing of the audit log by object
// prefix (who read or changed one patient, study or series), alone or with
// a method or a next page, reads audit_by_object in the master's log and in
// a tenant's, never the whole log by time testing each entry's object: such
// a listing usually matches a few entries among millions. It fills each log,
// runs ANALYZE, and logs SQLite's plan of the very statement the driver runs.
func TestAuditObjectPlans(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	m, err := OpenMaster(ctx, filepath.Join(dir, "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tn, err := OpenTenant(ctx, filepath.Join(dir, "t1.db"), "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tn.Close() }()
	if err := tn.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	filters := []struct {
		name   string
		filter master.AuditFilter
		after  []any
	}{
		{"a patient", master.AuditFilter{ObjectPrefix: "pat-17"}, nil},
		{"a series", master.AuditFilter{ObjectPrefix: "pat-17/st-2/se-3"}, nil},
		{"a study and a method", master.AuditFilter{ObjectPrefix: "pat-17/st-2", Method: "M17"}, nil},
		{"a patient, next page", master.AuditFilter{ObjectPrefix: "pat-17"}, []any{int64(1) << 50, "a0050000"}},
	}
	for _, path := range []string{"master.db", "t1.db"} {
		db, err := sql.Open("sqlite", filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		for _, stmt := range []string{
			`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 100000)
			 INSERT INTO audit (id, at, key_id, local_user, remote_addr, method, tenant_name, object, outcome, reason, details, request_id)
			 SELECT printf('a%07d', i), i * 8000000, printf('Key%06d', i % 1000), '', '', 'M' || (i % 40), 'tenant' || (i % 50),
			        'pat-' || (i % 5000) || '/st-' || (i % 3) || '/se-' || (i % 7), 'done', '', '{}', 'r' FROM n`,
			`ANALYZE`,
		} {
			if _, err := db.ExecContext(ctx, stmt); err != nil {
				t.Fatalf("%s: %s: %v", path, stmt, err)
			}
		}
		for _, f := range filters {
			query, args := auditQuery(f.filter, f.after, 101)
			text := explainSQLite(t, db, query, args...)
			t.Logf("%s, %s:\n%s", path, f.name, text)
			if !strings.Contains(text, "USING INDEX audit_by_object") {
				t.Errorf("%s, %s: the listing does not read audit_by_object:\n%s", path, f.name, text)
			}
		}
		_ = db.Close()
	}
}

// TestOnlyTheInstallationsAuditHasAnIndexByTenant guards the index a tenant's
// audit log paid for with every entry and no listing needed: a listing by the
// tenant's own name reads a tenant's log by time, with no sort, and the
// installation's log, which holds every tenant's name, by its index.
func TestOnlyTheInstallationsAuditHasAnIndexByTenant(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	m, err := OpenMaster(ctx, filepath.Join(dir, "master.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Close() }()
	if err := m.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	tn, err := OpenTenant(ctx, filepath.Join(dir, "t1.db"), "t1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tn.Close() }()
	if err := tn.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{"master.db": "audit_by_tenant", "t1.db": "audit_by_time"} {
		db, err := sql.Open("sqlite", filepath.Join(dir, path))
		if err != nil {
			t.Fatal(err)
		}
		query, args := auditQuery(master.AuditFilter{TenantName: "t1"}, nil, 101)
		plan := explainSQLite(t, db, query, args...)
		if !strings.Contains(plan, "USING INDEX "+want) || strings.Contains(plan, "TEMP B-TREE") {
			t.Errorf("%s: a listing by the tenant's name does not read %s, or sorts:\n%s", path, want, plan)
		}
		_ = db.Close()
	}
}

// explainSQLite returns SQLite's plan of query with args, one step a line.
func explainSQLite(t *testing.T, db *sql.DB, query string, args ...any) string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), `EXPLAIN QUERY PLAN `+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		plan = append(plan, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return strings.Join(plan, "\n")
}
