// SPDX-License-Identifier: Apache-2.0

package sqlkit

import "context"

// storageSeriesCountSQL counts the series on a storage that hold an instance:
// the series whose files a removal of the storage would strand.
const storageSeriesCountSQL = `SELECT count(*) FROM series WHERE instances > 0 AND storage = `

// StorageSeriesCount implements tenant.StorageSeriesReads.
func (c CatalogReader[T]) StorageSeriesCount(ctx context.Context, storage string) (int64, error) {
	var n int64
	q := CatalogRead{SQL: storageSeriesCountSQL + c.SQL.Param(1), Args: []any{storage}}
	err := c.Run.One(ctx, "the catalog's series cannot be read", "the series on a storage cannot be counted", q,
		func(row Row) error { return row.Scan(&n) })
	return n, err
}
