// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.ArchivedUIDs = (*Tenant)(nil)

// ArchivedUIDs implements tenant.ArchivedUIDs.
func (t *Tenant) ArchivedUIDs(ctx context.Context, uids []string) ([]tenant.ArchivedUID, error) {
	return t.sending().ArchivedUIDs(ctx, uids)
}
