// SPDX-License-Identifier: Apache-2.0

package postgres

import "context"

// SeenByMasked implements tenant.MaskedSeen: package sqlkit's one
// implementation.
func (t *Tenant) SeenByMasked(ctx context.Context, ids []string) (map[string]bool, error) {
	return t.sending().SeenByMasked(ctx, ids)
}
