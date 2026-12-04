// SPDX-License-Identifier: Apache-2.0

package tenant

import "context"

// StorageSeriesReads counts what a storage holds, so a person who is about
// to remove or move one sees how much it carries.
type StorageSeriesReads interface {
	// StorageSeriesCount returns how many series with at least one
	// instance archived have their files on the storage named: 0 for a
	// storage that holds none, or that the tenant does not have.
	StorageSeriesCount(ctx context.Context, storage string) (int64, error)
}
