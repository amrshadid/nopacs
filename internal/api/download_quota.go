// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"strconv"

	"github.com/amrshadid/go-dicom/compress"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// refuseOverQuota refuses a package in another transfer syntax whose
// converted copies, taken to be at least as large as the instances they are
// made from when the target does not compress, would take the tenant past quota.bytes: the copies are written to
// the tenant's storage and count against the quota while the package lives,
// as every file there does. The size the copies really have is known only as
// they are made, and the preparation ends the package, with its reason, when
// they pass the quota then; this refuses what is plainly too much at once. A
// tenant whose database keeps no counts, or whose quota has no bytes bound, is
// not refused.
//
// A target that compresses (an encapsulated syntax) can make copies smaller
// than their sources, so for it only a tenant already at or past its quota is
// refused here and the preparation judges the rest.
func (c *core) refuseOverQuota(ctx context.Context, st tenant.Store, bytes int64, syntax string) error {
	q, ok := st.(tenant.Quotas)
	if !ok {
		return nil
	}
	bounds, err := c.values().OnTenant(st).QuotaBounds(ctx)
	if err != nil {
		return err
	}
	if bounds.Bytes == 0 {
		return nil
	}
	use, err := q.QuotaUse(ctx)
	if err != nil {
		return err
	}
	if compress.IsEncapsulated(syntax) {
		if use.Bytes() < bounds.Bytes {
			return nil
		}
		return tenant.Precondition("the tenant is at its quota.bytes of " + strconv.FormatInt(bounds.Bytes, 10) + " bytes (" +
			strconv.FormatInt(use.Bytes(), 10) + " are used): the converted copies have no room; ask for the instances as stored")
	}
	if use.Bytes()+bytes > bounds.Bytes {
		return tenant.Precondition("the converted copies of this package, at least " + strconv.FormatInt(bytes, 10) +
			" bytes, would take the tenant past its quota.bytes of " + strconv.FormatInt(bounds.Bytes, 10) + " bytes (" +
			strconv.FormatInt(use.Bytes(), 10) + " are used): ask for the instances as stored, or for a smaller set")
	}
	return nil
}
