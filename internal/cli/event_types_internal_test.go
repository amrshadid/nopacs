// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestEveryOfferedEventTypeIsSent guards the types "tenant watch" and "webhook"
// offer: each is one the server has, and each the server has is offered.
func TestEveryOfferedEventTypeIsSent(t *testing.T) {
	offered := map[tenant.EventType]bool{}
	for n, name := range output.EventTypes() {
		e := tenant.EventType(strings.ToLower(strings.TrimPrefix(name, eventTypePrefix)))
		if n != 0 && !e.Valid() {
			t.Errorf("%s is offered, and the server refuses it", name)
		}
		offered[e] = true
	}
	for _, e := range tenant.EventTypes() {
		if !offered[e] {
			t.Errorf("%s is sent, and not offered", e)
		}
	}
}
