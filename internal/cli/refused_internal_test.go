// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestRefusedCauseWinsOverUnreachable guards the exit code of a test that
// was not made because the installation's rules refuse the destination: a
// refusal is a precondition (exit 5) whatever else the answer says, an
// unreachable peer is unavailable (exit 9), and anything else is a plain
// failure.
func TestRefusedCauseWinsOverUnreachable(t *testing.T) {
	for _, c := range []struct {
		name                 string
		refused, unreachable bool
		want                 fault.Kind
	}{
		{"refused", true, false, fault.Precondition},
		{"refused and unreachable", true, true, fault.Precondition},
		{"unreachable", false, true, fault.Unavailable},
		{"neither", false, false, fault.Invalid},
	} {
		err := testOnlyFailed(false, refusedCause(c.refused, c.unreachable), "node pacs")
		if c.name == "neither" {
			if err == nil || fault.KindOf(err) == fault.Precondition || fault.KindOf(err) == fault.Unavailable {
				t.Errorf("%s: %v", c.name, err)
			}
			continue
		}
		if err == nil || fault.KindOf(err) != c.want {
			t.Errorf("%s: kind %v, want %v", c.name, fault.KindOf(err), c.want)
		}
	}
}
