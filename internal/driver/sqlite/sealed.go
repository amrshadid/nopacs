// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"

	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/master"
)

// The values sealed with the installation key, of the master and of a
// tenant: package sqlkit's one implementation, run in SQLite's
// transactions. The bytes replaced leave the write-ahead log with the
// change (forgetLog), as any other secret let go does.

var (
	_ master.SealedStore = (*Master)(nil)
	_ master.SealedStore = (*Tenant)(nil)
)

// sealed returns the master's sealed values.
func (m *Master) sealed() sqlkit.Sealed {
	return sqlkit.Sealed{Host: masterHost{m: m}, Columns: sqlkit.MasterSealed, Page: sqlkit.SealedPage}
}

// SealedValues implements master.SealedStore.
func (m *Master) SealedValues(ctx context.Context, fn func(master.SealedValue) error) error {
	return m.sealed().SealedValues(ctx, fn)
}

// ResealValues implements master.SealedStore.
func (m *Master) ResealValues(ctx context.Context, reseal func(master.SealedValue) ([]byte, error), audit master.AuditEntry) (int64, error) {
	n, err := m.sealed().ResealValues(ctx, reseal, audit)
	if n > 0 {
		m.forgetLog(ctx)
	}
	return n, err
}

// sealed returns the tenant's sealed values.
func (t *Tenant) sealed() sqlkit.Sealed {
	return sqlkit.Sealed{Host: sendingHost{t}, Columns: sqlkit.TenantSealed, Page: sqlkit.SealedPage}
}

// SealedValues implements master.SealedStore.
func (t *Tenant) SealedValues(ctx context.Context, fn func(master.SealedValue) error) error {
	return t.sealed().SealedValues(ctx, fn)
}

// ResealValues implements master.SealedStore.
func (t *Tenant) ResealValues(ctx context.Context, reseal func(master.SealedValue) ([]byte, error), audit master.AuditEntry) (int64, error) {
	n, err := t.sealed().ResealValues(ctx, reseal, audit)
	if n > 0 {
		t.forgetLog(ctx)
	}
	return n, err
}
