// SPDX-License-Identifier: Apache-2.0

package postgres

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

var _ tenant.InstanceCRCs = (*Tenant)(nil)

// InstanceChecksums implements tenant.InstanceCRCs.
func (t *Tenant) InstanceChecksums(ctx context.Context, uids []string) (map[string]tenant.InstanceChecksums, error) {
	return t.sending().InstanceChecksums(ctx, uids)
}

// FillInstanceCRC32 implements tenant.InstanceCRCs.
func (t *Tenant) FillInstanceCRC32(ctx context.Context, sopInstanceUID string, archived tenant.SHA256, sum uint32) (bool, error) {
	return t.sending().FillInstanceCRC32(ctx, sopInstanceUID, archived, sum)
}
