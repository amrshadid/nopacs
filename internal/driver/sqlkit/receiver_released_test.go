// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"fmt"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReleasedRouteBoundsTheFilesReleasedUndefaced guards the store's bound
// on the files one reception keeps released undefaced: a file added to a
// route below tenant.MaxReleasedUndefaced is kept and changes the route; a
// key the route holds already changes nothing; a new one past the bound is
// a precondition failure that leaves the route as it was. Without the
// bound a reception's route would grow with every release into it.
func TestReleasedRouteBoundsTheFilesReleasedUndefaced(t *testing.T) {
	keys := make([]string, tenant.MaxReleasedUndefaced-1)
	for i := range keys {
		keys[i] = tenant.UndefacedKey(fmt.Sprintf("2.25.%d", i), tenant.SHA256{1})
	}
	r := tenant.ReceptionRoute{ReleasedUndefaced: keys}
	last := tenant.UndefacedKey("2.25.99999", tenant.SHA256{2})
	full, changed, err := ReleasedRoute(r, "", tenant.ProfileRef{}, last)
	if err != nil || !changed || len(full.ReleasedUndefaced) != tenant.MaxReleasedUndefaced {
		t.Fatalf("the last file within the bound: %d kept, changed %v, %v", len(full.ReleasedUndefaced), changed, err)
	}
	if len(r.ReleasedUndefaced) != tenant.MaxReleasedUndefaced-1 {
		t.Fatal("the route given was changed in place")
	}
	if _, changed, err := ReleasedRoute(full, "", tenant.ProfileRef{}, last); err != nil || changed {
		t.Fatalf("a file kept already: changed %v, %v", changed, err)
	}
	past := tenant.UndefacedKey("2.25.100000", tenant.SHA256{3})
	got, changed, err := ReleasedRoute(full, "", tenant.ProfileRef{}, past)
	if fault.KindOf(err) != fault.Precondition || changed || len(got.ReleasedUndefaced) != tenant.MaxReleasedUndefaced {
		t.Fatalf("a file past the bound: %d kept, changed %v, %v; want a precondition failure", len(got.ReleasedUndefaced), changed, err)
	}
}
