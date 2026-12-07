// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// savedSearch returns a valid saved search of the name and owner, made at
// T0 plus seconds.
func savedSearch(name, owner string, shared bool, seconds int) tenant.SavedSearch {
	return tenant.SavedSearch{Name: name, Level: "series", Query: `Modality == "MR" and SliceThickness < 1.5`, Order: "SeriesNumber desc",
		Description: "thin MR, für alle", OwnerKey: owner, OwnerHolder: "holder of " + owner, Shared: shared,
		Created: at(seconds), Updated: at(seconds)}
}

// savedNames returns the names of the saved searches, in their order.
func savedNames(ss []tenant.SavedSearch) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.Name
	}
	return out
}

// testSavedSearches guards the table of saved searches: a saved search
// reads back as it was written, every field; a name is unique in the
// tenant whoever holds it (Conflict, nothing stored); the list answers in
// order of name every row for All and, otherwise, the shared rows and the
// owners' own, paging with a cursor bound to its filter; a replace keeps
// the owner and creation time, moves the update time forward, is refused
// as stale for an older update time and as the check says, with nothing
// changed; a delete is refused as stale or by the check and removes the row
// otherwise, a second one NotFound; a guard that refuses rolls a change and
// its entry back; and the bound per key is a Precondition failure.
func testSavedSearches(e *penv) {
	st, ok := e.p.(tenant.SavedSearches)
	if !ok {
		e.Fatal("the store keeps no saved searches")
	}
	const alice, bob, carol = "Alice1234567", "Bob123456789", "Carol1234567"
	first := savedSearch("thin-mr", alice, false, 1)
	first.QueryMasked = true
	e.ok("CreateSavedSearch", st.CreateSavedSearch(e.ctx, first, nil, e.audit(), nil))
	got, err := st.SavedSearch(e.ctx, "thin-mr")
	e.ok("SavedSearch", err)
	if got != first {
		e.Errorf("the saved search reads back as %+v, want %+v", got, first)
	}
	e.wantKind("a second search of the name, another owner's", st.CreateSavedSearch(e.ctx, savedSearch("thin-mr", bob, true, 2), nil, e.audit(), nil), fault.Conflict)
	if got, _ := st.SavedSearch(e.ctx, "thin-mr"); got.OwnerKey != alice {
		e.Errorf("a refused save changed the stored search: owner %q", got.OwnerKey)
	}
	e.wantKind("SavedSearch of no such name", func() error { _, err := st.SavedSearch(e.ctx, "no-such"); return err }(), fault.NotFound)
	e.wantKind("a name with a capital", st.CreateSavedSearch(e.ctx, savedSearch("Thin", alice, false, 1), nil, e.audit(), nil), fault.Invalid)

	// A search of instances is kept as the other levels are: the level's
	// check of the table allows it, whether the table was made whole or
	// widened by a migration.
	localizers := savedSearch("localizers", alice, false, 6)
	localizers.Level, localizers.Query = "instance", `ImageType == "LOCALIZER"`
	e.ok("CreateSavedSearch at the instance level", st.CreateSavedSearch(e.ctx, localizers, nil, e.audit(), nil))
	if got, err := st.SavedSearch(e.ctx, "localizers"); err != nil || got != localizers {
		e.Errorf("a saved search of instances reads back as %+v (%v), want %+v", got, err, localizers)
	}
	e.ok("DeleteSavedSearch at the instance level", st.DeleteSavedSearch(e.ctx, "localizers", localizers.Updated, nil, e.audit(), nil))

	e.ok("CreateSavedSearch b.shared", st.CreateSavedSearch(e.ctx, savedSearch("b.shared", bob, true, 3), nil, e.audit(), nil))
	e.ok("CreateSavedSearch c_private", st.CreateSavedSearch(e.ctx, savedSearch("c_private", carol, false, 4), nil, e.audit(), nil))
	e.ok("CreateSavedSearch a-bob", st.CreateSavedSearch(e.ctx, savedSearch("a-bob", bob, false, 5), nil, e.audit(), nil))
	list := func(f tenant.SavedSearchFilter, limit int) []string {
		e.Helper()
		var names []string
		page := master.Page{Limit: limit}
		for {
			got, next, err := st.ListSavedSearches(e.ctx, f, page)
			e.ok("ListSavedSearches", err)
			names = append(names, savedNames(got)...)
			if next == "" {
				return names
			}
			page.Cursor = next
		}
	}
	for _, c := range []struct {
		what string
		f    tenant.SavedSearchFilter
		want []string
	}{
		{"every search", tenant.SavedSearchFilter{All: true}, []string{"a-bob", "b.shared", "c_private", "thin-mr"}},
		{"alice's and the shared", tenant.SavedSearchFilter{Owners: []string{alice}}, []string{"b.shared", "thin-mr"}},
		{"a line of two keys", tenant.SavedSearchFilter{Owners: []string{carol, alice}}, []string{"b.shared", "c_private", "thin-mr"}},
		{"no owner: the shared", tenant.SavedSearchFilter{}, []string{"b.shared"}},
	} {
		if got := list(c.f, 1); !slices.Equal(got, c.want) {
			e.Errorf("%s by pages of one: %v, want %v", c.what, got, c.want)
		}
	}
	_, next, err := st.ListSavedSearches(e.ctx, tenant.SavedSearchFilter{All: true}, master.Page{Limit: 1})
	e.ok("ListSavedSearches", err)
	_, _, err = st.ListSavedSearches(e.ctx, tenant.SavedSearchFilter{Owners: []string{alice}}, master.Page{Limit: 1, Cursor: next})
	e.wantKind("a cursor of another filter", err, fault.Invalid)

	// A replace keeps the owner and creation time and moves the etag.
	refuse := func(tenant.SavedSearch) error { return fault.New(fault.Denied, "no") }
	change := tenant.SavedSearchChange{Name: "thin-mr", Level: "study", Query: `has series (Modality == "CT")`, Order: "study.date desc",
		Description: "", Shared: true, Want: first.Updated, Now: first.Updated}
	_, err = st.ReplaceSavedSearch(e.ctx, change, refuse, e.audit(), nil)
	e.wantKind("a replace the check refuses", err, fault.Denied)
	var seen tenant.SavedSearch
	replaced, err := st.ReplaceSavedSearch(e.ctx, change, func(s tenant.SavedSearch) error { seen = s; return nil }, e.audit(), nil)
	e.ok("ReplaceSavedSearch", err)
	if seen != first {
		e.Errorf("the check was given %+v, want the stored %+v", seen, first)
	}
	if replaced.OwnerKey != alice || replaced.OwnerHolder != first.OwnerHolder || !replaced.Created.Equal(first.Created) ||
		replaced.Level != "study" || replaced.Query != change.Query || replaced.Order != change.Order || !replaced.Shared || replaced.QueryMasked ||
		!replaced.Updated.After(first.Updated) || replaced.ETag() == first.ETag() {
		e.Errorf("the replaced search is %+v, want the change over the owner and creation of %+v, a later update", replaced, first)
	}
	if got, _ := st.SavedSearch(e.ctx, "thin-mr"); got != replaced {
		e.Errorf("the replaced search reads back as %+v, want %+v", got, replaced)
	}
	_, err = st.ReplaceSavedSearch(e.ctx, change, nil, e.audit(), nil)
	e.wantKind("a replace with the etag before the last", err, fault.Aborted)
	if err != nil && !strings.HasPrefix(fault.Message(err), fault.ReasonStaleETag) {
		e.Errorf("a stale replace says %q, want the reason %s first", fault.Message(err), fault.ReasonStaleETag)
	}
	change.Name = "no-such"
	_, err = st.ReplaceSavedSearch(e.ctx, change, nil, e.audit(), nil)
	e.wantKind("a replace of no such search", err, fault.NotFound)

	// A guard that refuses undoes the change and its entry.
	before := e.auditIDs()
	refused := e.audit()
	e.wantKind("a stale delete", st.DeleteSavedSearch(e.ctx, "b.shared", at(99), nil, refused, nil), fault.Aborted)
	g := e.audit()
	e.wantKind("a delete the guard refuses",
		st.DeleteSavedSearch(e.ctx, "b.shared", at(3), nil, g, func(context.Context) error { return fault.New(fault.Denied, "no") }), fault.Denied)
	if after := e.auditIDs(); after[g.ID] || after[refused.ID] || len(after) != len(before) {
		e.Errorf("a refused delete left its audit entry")
	}
	e.wantKind("a delete the check refuses", st.DeleteSavedSearch(e.ctx, "b.shared", at(3), refuse, e.audit(), nil), fault.Denied)
	e.ok("DeleteSavedSearch", st.DeleteSavedSearch(e.ctx, "b.shared", at(3), nil, e.audit(), nil))
	e.wantKind("a second delete", st.DeleteSavedSearch(e.ctx, "b.shared", at(3), nil, e.audit(), nil), fault.NotFound)
	if got := list(tenant.SavedSearchFilter{All: true}, 100); !slices.Equal(got, []string{"a-bob", "c_private", "thin-mr"}) {
		e.Errorf("after the delete the searches are %v", got)
	}

	// The bound per key.
	for i := range tenant.MaxSavedSearchesPerKey - 1 {
		e.ok("CreateSavedSearch to the bound", st.CreateSavedSearch(e.ctx, savedSearch(fmt.Sprintf("bob-%03d", i), bob, false, 6), nil, e.audit(), nil))
	}
	err = st.CreateSavedSearch(e.ctx, savedSearch("bob-past", bob, false, 7), nil, e.audit(), nil)
	e.wantKind("a save past the bound per key", err, fault.Precondition)
	if err != nil && !strings.Contains(fault.Message(err), "100 saved searches") {
		e.Errorf("the refusal past the bound says %q, want it to name the bound", fault.Message(err))
	}
	e.ok("another key's save at bob's bound", st.CreateSavedSearch(e.ctx, savedSearch("carol-2", carol, false, 7), nil, e.audit(), nil))
	// A key rotated from bob counts bob's searches: a rotation does not
	// start a fresh allowance. Without the line it is a key of its own.
	const bobNext = "BobNext12345"
	e.wantKind("a save by a key rotated from one at the bound", st.CreateSavedSearch(e.ctx, savedSearch("bob-next", bobNext, false, 7),
		[]string{bobNext, bob}, e.audit(), nil), fault.Precondition)
	if _, err := st.SavedSearch(e.ctx, "bob-next"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a save refused at the bound of its line stored the search (%v)", err)
	}
	e.ok("a key with no line at another's bound", st.CreateSavedSearch(e.ctx, savedSearch("bob-next", bobNext, false, 7),
		[]string{bobNext}, e.audit(), nil))
	long := make([]string, master.MaxRotations+2)
	for i := range long {
		long[i] = fmt.Sprintf("Key%09d", i)
	}
	e.wantKind("a line past the most rotations", st.CreateSavedSearch(e.ctx, savedSearch("too-long", long[0], false, 7), long,
		e.audit(), nil), fault.Invalid)
}

// testSavedSearchTenantBound guards the bound per tenant: a tenant one
// short of MaxSavedSearchesPerTenant saved searches, of keys each under the
// bound per key, takes one more, and then refuses the next as a
// Precondition failure naming the bound, storing nothing. seed writes n
// rows straight into the table (Driver.SeedSavedSearches).
func testSavedSearchTenantBound(e *penv, seed func(n int)) {
	st, ok := e.p.(tenant.SavedSearches)
	if !ok {
		e.Fatal("the store keeps no saved searches")
	}
	seed(tenant.MaxSavedSearchesPerTenant - 1)
	if got := allPages(e, 500, func(p master.Page) ([]tenant.SavedSearch, string, error) {
		return st.ListSavedSearches(e.ctx, tenant.SavedSearchFilter{All: true}, p)
	}); len(got) != tenant.MaxSavedSearchesPerTenant-1 {
		e.Fatalf("the seed left %d saved searches, want %d", len(got), tenant.MaxSavedSearchesPerTenant-1)
	}
	e.ok("the last save under the bound", st.CreateSavedSearch(e.ctx, savedSearch("last", "Fresh1234567", false, 2), nil, e.audit(), nil))
	err := st.CreateSavedSearch(e.ctx, savedSearch("past", "Fresh1234567", false, 2), nil, e.audit(), nil)
	e.wantKind("a save past the bound per tenant", err, fault.Precondition)
	if err != nil && !strings.Contains(fault.Message(err), "1000 saved searches") {
		e.Errorf("the refusal past the bound says %q, want it to name the bound", fault.Message(err))
	}
	if _, err := st.SavedSearch(e.ctx, "past"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a save refused at the tenant's bound stored the search (%v)", err)
	}
}

// testSavedSearchesAtOnce guards two saves of one name at the same time, by
// two keys: one is stored, the other is a Conflict, and the name holds the
// winner's search; never both stored, never a failure of another kind.
func testSavedSearchesAtOnce(e *penv) {
	st, ok := e.p.(tenant.SavedSearches)
	if !ok {
		e.Fatal("the store keeps no saved searches")
	}
	owners := [2]string{"Alice1234567", "Bob123456789"}
	for round := range 5 {
		name := fmt.Sprintf("race-%d", round)
		var errs [2]error
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range owners {
			wg.Go(func() {
				<-start
				errs[i] = st.CreateSavedSearch(e.ctx, savedSearch(name, owners[i], true, 1), nil, e.audit(), nil)
			})
		}
		close(start)
		wg.Wait()
		winner := ""
		for i, err := range errs {
			switch {
			case err == nil && winner == "":
				winner = owners[i]
			case err == nil:
				e.Errorf("round %d: both saves of %s were stored", round, name)
			case fault.KindOf(err) != fault.Conflict:
				e.Errorf("round %d: a save of %s at once failed with %v, want a Conflict", round, name, err)
			}
		}
		if winner == "" {
			e.Errorf("round %d: neither save of %s was stored (%v)", round, name, errs)
			continue
		}
		got, err := st.SavedSearch(e.ctx, name)
		if err != nil || got.OwnerKey != winner {
			e.Errorf("round %d: %s holds %v (%v), want the winner %s's search", round, name, got, err, winner)
		}
	}
}
