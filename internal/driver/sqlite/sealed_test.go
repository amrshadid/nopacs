// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/tenant/tenanttest"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// TestEverySealedColumnIsListed guards the list of the columns a rotation of
// the installation key seals again against the schema itself: every column
// of bytes of the master and of a tenant is in it, or is said to hold
// something else.
func TestEverySealedColumnIsListed(t *testing.T) {
	names := func(list []sqlkit.SealedColumn) []string {
		out := make([]string, len(list))
		for i, c := range list {
			out[i] = c.Table + "." + c.Column
		}
		return out
	}
	t.Run("master", func(t *testing.T) {
		testkit.CheckSealedColumns(t, byteColumns(t, &openTest(t).(*Master).base), names(sqlkit.MasterSealed))
	})
	t.Run("tenant", func(t *testing.T) {
		testkit.CheckSealedColumns(t, byteColumns(t, &openTenantTest(t, "T0000000000001").(*Tenant).base), names(sqlkit.TenantSealed))
	})
}

// byteColumns returns every column of the database that may hold bytes, as
// "table.column". The full-text search's own tables, which declare no types,
// are left out: they hold words of descriptions.
func byteColumns(t *testing.T, b *base) []string {
	t.Helper()
	rows, err := b.p.read.QueryContext(context.Background(), `SELECT m.name || '.' || c.name FROM sqlite_schema m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND m.name NOT GLOB '*_fts*'
		AND upper(c.type) NOT IN ('TEXT', 'INTEGER', 'REAL') ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		out = append(out, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestResealReadsBackWhatItWrote guards a value against a database that does
// not keep what it was given: a trigger that changes the new bytes makes the
// whole change fail and leaves the old ones, rather than lose the value.
func TestResealReadsBackWhatItWrote(t *testing.T) {
	ctx := context.Background()
	st := openTenantTest(t, "T0000000000001").(*Tenant)
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if _, err := st.KeepTenantSecret(ctx, tenant.SecretUID, []byte("the old bytes"), at); err != nil {
		t.Fatal(err)
	}
	if _, err := st.p.write.ExecContext(ctx, `CREATE TRIGGER lose AFTER UPDATE OF sealed ON tenant_secrets WHEN NEW.sealed != x'00'
		BEGIN UPDATE tenant_secrets SET sealed = x'00' WHERE name = NEW.name; END`); err != nil {
		t.Fatal(err)
	}
	n, err := st.ResealValues(ctx, func(master.SealedValue) ([]byte, error) { return []byte("the new bytes"), nil },
		master.AuditEntry{ID: "a0000001", Time: at, LocalUser: "tester", Method: "Test", Outcome: master.OutcomeDone})
	if err == nil || n != 0 {
		t.Errorf("a value that did not read back as it was written was taken as sealed again (%d, %v)", n, err)
	}
	if got, err := st.TenantSecret(ctx, tenant.SecretUID); err != nil || string(got) != "the old bytes" {
		t.Errorf("the value is %q after the change failed, want the old bytes (%v)", got, err)
	}
}

// TestSealedValuesPastAPage guards the paged read of the sealed values: with
// more of one kind than two pages hold, each is read once and sealed again
// once.
func TestSealedValuesPastAPage(t *testing.T) {
	st := openTenantTest(t, "T0000000000001").(*Tenant)
	sealed := st.sealed()
	sealed.Page = 2
	tenanttest.CheckSealedPages(t, st, sealed)
}
