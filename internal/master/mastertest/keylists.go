// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"fmt"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// namedKey creates a key with the id id, made at T0 plus offset, so a test
// controls both the prefix it begins with and its place in the order of
// creation.
func (e *env) namedKey(id string, offset time.Duration) master.Key {
	e.Helper()
	k := e.key()
	k.ID = id
	k.Holder = "holder of " + id
	k.Created = T0.Add(offset)
	k.Hash = make([]byte, master.KeyHashLength)
	copy(k.Hash, id)
	e.ok("CreateKey "+id, e.s.CreateKey(e.ctx, k, e.audit(), master.LocalOperator()))
	return k
}

// testGrantsByKeys guards the batched read of keys' grants: each key's
// first perKey grants in GrantsByKey's order (the installation first, then
// by tenant id) with their tenants' names, the keys holding more marked
// cut and no other, a key with no grant or unknown absent from both maps,
// an id named twice read once, no ids answered with nothing, and the
// bounds refused as Invalid: more than MaxPageLimit ids, perKey outside 1
// to MaxPageLimit, an id that is not valid.
func testGrantsByKeys(e *env) {
	lab, zoo := e.mustTenant("lab"), e.mustTenant("zoo")
	a, b, c := e.mustKey(), e.mustKey(), e.mustKey()
	e.mustGrant(a.ID, master.TenantScope(zoo.ID), master.RoleReader)
	e.mustGrant(a.ID, master.Installation, master.RoleOperator)
	e.mustGrant(a.ID, master.TenantScope(lab.ID), master.RoleWriter)
	e.mustGrant(b.ID, master.TenantScope(lab.ID), master.RoleReader)

	describe := func(gs []master.Grant) string {
		var parts []string
		for _, g := range gs {
			parts = append(parts, g.KeyID+"/"+g.Scope.TenantID+"/"+g.TenantName+"/"+string(g.Role))
		}
		return strings.Join(parts, " ")
	}
	want := func(id string, gs []master.Grant) string {
		e.Helper()
		page, _, err := e.s.GrantsByKey(e.ctx, id, master.Page{Limit: 10})
		e.ok("GrantsByKey", err)
		if gs == nil {
			return describe(page)
		}
		return describe(gs)
	}

	grants, cut, err := e.s.GrantsByKeys(e.ctx, []string{c.ID, b.ID, a.ID, b.ID, "unknown"}, 10)
	e.ok("GrantsByKeys", err)
	if got, w := describe(grants[a.ID]), want(a.ID, nil); got != w || len(grants[a.ID]) != 3 {
		e.Errorf("a's grants %q, want %q, as GrantsByKey reads them", got, w)
	}
	if got, w := describe(grants[b.ID]), want(b.ID, nil); got != w || len(grants[b.ID]) != 1 {
		e.Errorf("b's grants %q, want %q", got, w)
	}
	if _, ok := grants[c.ID]; ok || len(grants) != 2 || len(cut) != 0 {
		e.Errorf("GrantsByKeys answered %d keys %v, cut %v; want a's and b's only, none cut", len(grants), grants, cut)
	}
	if first := grants[a.ID]; len(first) == 3 && (!first[0].Scope.IsInstallation() || first[1].TenantName == "" || first[2].TenantName == "") {
		e.Errorf("a's grants %q: want the installation first and the tenants' names", describe(first))
	}

	grants, cut, err = e.s.GrantsByKeys(e.ctx, []string{a.ID, b.ID}, 2)
	e.ok("GrantsByKeys, two each", err)
	all, _, _ := e.s.GrantsByKey(e.ctx, a.ID, master.Page{Limit: 10})
	if got := describe(grants[a.ID]); got != describe(all[:2]) || !cut[a.ID] || cut[b.ID] || len(cut) != 1 {
		e.Errorf("two each: a's %q cut %v; want %q, a cut and b not", got, cut, describe(all[:2]))
	}

	grants, cut, err = e.s.GrantsByKeys(e.ctx, nil, 10)
	e.ok("GrantsByKeys, no ids", err)
	if len(grants) != 0 || len(cut) != 0 {
		e.Errorf("no ids answered %v, %v", grants, cut)
	}

	many := make([]string, master.MaxPageLimit+1)
	for i := range many {
		many[i] = fmt.Sprintf("k%06d", i)
	}
	_, _, err = e.s.GrantsByKeys(e.ctx, many[:master.MaxPageLimit], 1)
	e.ok("GrantsByKeys, MaxPageLimit ids", err)
	for _, bad := range []struct {
		what   string
		ids    []string
		perKey int
	}{
		{"more than MaxPageLimit ids", many, 1},
		{"perKey 0", []string{a.ID}, 0},
		{"perKey past MaxPageLimit", []string{a.ID}, master.MaxPageLimit + 1},
		{"an id not valid", []string{a.ID, "not valid"}, 1},
	} {
		_, _, err := e.s.GrantsByKeys(e.ctx, bad.ids, bad.perKey)
		e.wantKind("GrantsByKeys, "+bad.what, err, fault.Invalid)
	}
}

// testListKeysByPrefix guards the keys listed by the start of their id:
// only the keys whose id begins with the prefix, oldest first, as
// ListKeys orders them, paged with a cursor bound to the prefix (another
// prefix's cursor, or ListKeys', is Invalid); an empty prefix is every
// key; a prefix no id begins with answers none; letters are told apart by
// case; and a prefix that cannot begin a key id (a whole key, characters
// outside an id's, more than a key id's length) is Invalid without being
// repeated.
func testListKeysByPrefix(e *env) {
	// Made out of id order, so the order of creation shows.
	e.namedKey("pfxB2", 4*time.Minute)
	e.namedKey("pfxA1", 3*time.Minute)
	e.namedKey("pfxa9", 2*time.Minute)
	e.namedKey("pfx", 1*time.Minute)
	e.namedKey("pfy00", 0)
	e.namedKey("pf", 5*time.Minute)

	ids := func(keys []master.Key) string {
		out := make([]string, len(keys))
		for i, k := range keys {
			out[i] = k.ID
		}
		return strings.Join(out, " ")
	}
	all := func(prefix string) string {
		e.Helper()
		var got []master.Key
		cursor := ""
		for range 20 {
			page, next, err := e.s.ListKeysByPrefix(e.ctx, prefix, master.Page{Cursor: cursor, Limit: 1})
			e.ok("ListKeysByPrefix "+prefix, err)
			got = append(got, page...)
			if next == "" {
				return ids(got)
			}
			cursor = next
		}
		e.Fatalf("ListKeysByPrefix %q did not end", prefix)
		return ""
	}
	for prefix, want := range map[string]string{
		"pfx":   "pfx pfxa9 pfxA1 pfxB2",
		"pfxA":  "pfxA1",
		"pfxa":  "pfxa9",
		"pf":    "pfy00 pfx pfxa9 pfxA1 pfxB2 pf",
		"pfz":   "",
		"pfxA1": "pfxA1",
	} {
		if got := all(prefix); got != want {
			e.Errorf("prefix %q, page by page: %q, want %q", prefix, got, want)
		}
	}
	every, _, err := e.s.ListKeys(e.ctx, master.Page{Limit: master.MaxPageLimit})
	e.ok("ListKeys", err)
	byPrefix, _, err := e.s.ListKeysByPrefix(e.ctx, "", master.Page{Limit: master.MaxPageLimit})
	e.ok("ListKeysByPrefix, empty", err)
	if ids(every) != ids(byPrefix) {
		e.Errorf("an empty prefix lists %q, ListKeys %q", ids(byPrefix), ids(every))
	}

	_, next, err := e.s.ListKeysByPrefix(e.ctx, "pfx", master.Page{Limit: 1})
	e.ok("ListKeysByPrefix", err)
	_, _, err = e.s.ListKeysByPrefix(e.ctx, "pf", master.Page{Cursor: next, Limit: 1})
	e.wantKind("another prefix's cursor", err, fault.Invalid)
	_, _, err = e.s.ListKeys(e.ctx, master.Page{Cursor: next, Limit: 1})
	e.wantKind("a prefix's cursor given to ListKeys", err, fault.Invalid)

	whole := "nopacs_" + strings.Repeat("A", 12) + "_" + strings.Repeat("s", 44)
	for _, bad := range []string{whole, "nopacs_", "pf x", "pf%", strings.Repeat("k", 13)} {
		_, _, err := e.s.ListKeysByPrefix(e.ctx, bad, master.Page{Limit: 10})
		e.wantKind(fmt.Sprintf("the prefix %.9q", bad), err, fault.Invalid)
		if err != nil && len(bad) > 8 && strings.Contains(err.Error()+fault.Message(err), bad) {
			e.Errorf("the refusal of a prefix repeats it: %q", fault.Message(err))
		}
	}
}
