// SPDX-License-Identifier: Apache-2.0

package api

import (
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// etagTime returns the update time an Update's etag names (tenant.ParseETag),
// for the change to carry to its store, which compares it with the stored
// resource's in its transaction; the zero time for no etag. An etag this
// archive could not have given is Invalid, naming the field, so a caller
// learns its mistake rather than seeing every change refused as stale.
func etagTime(etag string) (time.Time, error) {
	t, err := tenant.ParseETag(etag)
	if err != nil {
		return time.Time{}, invalid("etag", "is the etag a read of the resource answered")
	}
	return t, nil
}
