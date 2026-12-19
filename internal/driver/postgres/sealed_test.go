// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"
	"testing"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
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

// byteColumns returns every column of the schema that holds bytes, as
// "table.column".
func byteColumns(t *testing.T, b *base) []string {
	t.Helper()
	rows, err := b.pool.Query(context.Background(), `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = current_schema() AND data_type = 'bytea' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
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

// TestSealedValuesPastAPage guards the paged read of the sealed values: with
// more of one kind than two pages hold, each is read once and sealed again
// once.
func TestSealedValuesPastAPage(t *testing.T) {
	st := openTenantTest(t, "T0000000000001").(*Tenant)
	sealed := st.sealed()
	sealed.Page = 2
	tenanttest.CheckSealedPages(t, st, sealed)
}
