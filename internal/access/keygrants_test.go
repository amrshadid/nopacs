// SPDX-License-Identifier: Apache-2.0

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

// TestKeyGrantsOneRead guards the cost of a page of keys shown with their
// grants: one read of the master for every key on the page, never one per
// key, and each key answered its own grants, a key with none an empty list.
func TestKeyGrantsOneRead(t *testing.T) {
	e := newEnv(t)
	var keys []master.Key
	for i := range 20 {
		var held []master.Grant
		if i%2 == 0 {
			held = append(held, on(master.TenantScope(e.lab.ID), master.RoleReader))
		}
		keys = append(keys, master.Key{ID: e.key(t0.Add(72*time.Hour), held...).id})
	}
	e.reset()
	grants, cut, err := e.access.KeyGrants(e.ctx, keys)
	if err != nil {
		t.Fatal(err)
	}
	calls, _ := e.store.snapshot()
	if fmt.Sprint(calls) != "[GrantsByKeys]" {
		t.Errorf("reading 20 keys' grants made the calls %v, want one GrantsByKeys", calls)
	}
	for i, k := range keys {
		want := i%2 == 0
		if got := grants[k.ID]; (len(got) == 1) != want || (want && got[0].Scope.Tenant != "lab") || (!want && (got == nil || len(got) != 0)) {
			t.Errorf("key %d: grants %+v", i, got)
		}
	}
	if len(cut) != 0 {
		t.Errorf("cut %v, want none", cut)
	}
}
