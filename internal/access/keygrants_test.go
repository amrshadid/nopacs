package access_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestKeyGrantsSaysWhichListsWereCut guards the grants listed with each key: a
// key holding more than MaxKeyGrants is answered its first MaxKeyGrants and
// named as cut, so a list can say "and more"; a key holding exactly that many,
// or fewer, is not.
func TestKeyGrantsSaysWhichListsWereCut(t *testing.T) {
	e := newEnv(t)
	var many, exact []master.Grant
	for i := range access.MaxKeyGrants + 1 {
		tn := e.tenant(fmt.Sprintf("tid%03d", i), fmt.Sprintf("t%03d", i))
		many = append(many, on(master.TenantScope(tn.ID), master.RoleReader))
		if i < access.MaxKeyGrants {
			exact = append(exact, on(master.TenantScope(tn.ID), master.RoleReader))
		}
	}
	over := e.key(t0.Add(72*time.Hour), many...)
	full := e.key(t0.Add(72*time.Hour), exact...)
	grants, cut, err := e.access.KeyGrants(e.ctx, []master.Key{{ID: over.id}, {ID: full.id}})
	if err != nil {
		t.Fatal(err)
	}
	if len(grants[over.id]) != access.MaxKeyGrants || !cut[over.id] {
		t.Errorf("the key with %d grants: %d answered, cut %v; want %d and cut", len(many), len(grants[over.id]), cut[over.id], access.MaxKeyGrants)
	}
	if len(grants[full.id]) != access.MaxKeyGrants || cut[full.id] {
		t.Errorf("the key with %d grants: %d answered, cut %v; want all and not cut", len(exact), len(grants[full.id]), cut[full.id])
	}
}
