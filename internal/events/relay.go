// SPDX-License-Identifier: Apache-2.0

package events

import (
	"context"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// relayTypes is what a copy reads of a tenant's feed.
var relayTypes = []tenant.EventType{tenant.EventConfigChanged}

// CopyConfigChanges copies into the installation's feed every
// config_changed event of the tenant named name that its copy has not
// taken yet, read with r from where the copy stands, a page at a time, each
// page's copies written with the place after it (tenant.InstallationFeed.
// RelayEvents), and returns how many were new. A tenant about to be removed
// is copied so before it goes, so its last changes are not lost with its
// feed; a copy made again is kept once.
func CopyConfigChanges(ctx context.Context, inst tenant.InstallationFeed, name string, r Reader) (int, error) {
	places, err := inst.RelayCursors(ctx)
	if err != nil {
		return 0, err
	}
	cursor, total := places[name], 0
	for {
		page, err := r.ReadEvents(ctx, cursor, relayTypes, tenant.MaxEventPage)
		if err != nil {
			return total, err
		}
		copies := make([]tenant.EventAppend, 0, len(page.Events))
		for _, ev := range page.Events {
			// A row this version cannot read carries no payload: passed, as
			// every reader of a feed passes it.
			if c, err := tenant.RelayCopy(name, ev); err == nil {
				copies = append(copies, c)
			}
		}
		n, err := inst.RelayEvents(ctx, name, page.Cursor, copies)
		total += n
		if err != nil || len(page.Events) < tenant.MaxEventPage {
			return total, err
		}
		cursor = page.Cursor
	}
}
