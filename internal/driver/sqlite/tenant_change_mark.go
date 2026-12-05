// SPDX-License-Identifier: Apache-2.0

package sqlite

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.ChangeMarks = (*Tenant)(nil)

// changesSoFar reads how many rows the write connection has changed since
// it opened (sqlite.org/lang_corefunc.html#total_changes), as a write
// transaction begins (base.commitBatch).
const changesSoFar = `SELECT total_changes()`

// markChange raises the tenant database's change mark in the write
// transaction about to commit (base.commitBatch) when it changed a row:
// its argument is changesSoFar as the transaction began. Once a
// transaction, since SQLite runs one writer at a time.
const markChange = `UPDATE change_mark SET n = n + 1 WHERE total_changes() > ?`

// ChangeMark implements tenant.ChangeMarks.
func (t *Tenant) ChangeMark(ctx context.Context) (int64, error) {
	if err := t.open(); err != nil {
		return 0, err
	}
	var n int64
	err := t.p.read.QueryRowContext(ctx, `SELECT n FROM change_mark`).Scan(&n)
	return n, t.fail(ctx, err, "the tenant's change mark cannot be read")
}
