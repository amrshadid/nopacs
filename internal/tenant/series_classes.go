// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"

	"github.com/amrshadid/nopacs/internal/core/label"
)

// SeriesClasses is what a tenant's database keeps of each instance's SOP
// Class UID in its instance search rows, which hold it for an instance whose
// line of the series' metadata file left its data set out for its length
// (the row is read from the header the archive read, where the line holds
// nothing to read).
type SeriesClasses interface {
	// SeriesSOPClasses returns the SOP Class UID (0008,0016) of each
	// instance of the series, by SOP Instance UID. An instance whose row
	// holds none, or has no row yet (a search backfill has not reached it),
	// is not listed; a series not there lists nothing.
	SeriesSOPClasses(ctx context.Context, series label.Path) (map[string]string, error)
}
