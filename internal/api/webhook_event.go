// SPDX-License-Identifier: Apache-2.0

package api

import (
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// EventJSON returns an event of the tenant named tenantName as the API's
// JSON answers it (the Event message of monitor.proto, in the JSON mapping
// of protobuf, the one a Connect client reads): what a webhook's body
// carries as data.event, so a platform reads one form whether it watches
// the feed or takes its webhooks. An empty tenantName is the
// installation's feed, whose copied changes name their tenant.
func EventJSON(tenantName string, e tenant.Event) ([]byte, error) {
	return protojson.Marshal(eventMessage(eventTenant(tenantName, e), e))
}
