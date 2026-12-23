// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"path/filepath"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/api"
)

// TestSaveSearchChecksItsOrderButNotTheBound guards a save that checks the
// order as a run does without applying the bound of a run: an order the
// tenant cannot sort by now (its column is still being filled) is refused at
// save with the message a search gives, and a search that matches more rows
// than search.sort-rows still saves, since that bound applies when it runs.
func TestSaveSearchChecksItsOrderButNotTheBound(t *testing.T) {
	d := newCatalogData(t)
	k := newSavedKeys(d)
	by := func(order string) func(*v1.SaveSearchRequest) {
		return func(r *v1.SaveSearchRequest) { r.Order = []*v1.SearchOrder{{Field: order}} }
	}
	// More matches than the bound allows a sort of: the save is accepted, the
	// run is refused.
	api.SetSortRows(d.f.handlers, 2)
	t.Cleanup(func() { api.SetSortRows(d.f.handlers, 0) })
	three := threeSeries(d)
	if o := saveReq("wide", three, false, by("Modality"))(d.f.as(k.owner)); o.err != nil {
		t.Errorf("a save whose matches pass search.sort-rows: %v, want it saved", o.err)
	}
	if o := runReq("wide")(d.f.as(k.owner)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "search.sort-rows") {
		t.Errorf("a run past search.sort-rows: %v, want FAILED_PRECONDITION naming the setting", o.err)
	}
	// An order whose column is still being filled is refused at save.
	db := openSQLite(t, tenantSQLiteFile(t, d.f.data, "lab1"))
	if _, err := db.Exec(`UPDATE search_attributes SET state = 'building' WHERE field = 'Modality'`); err != nil {
		t.Fatal(err)
	}
	o := saveReq("filling", "", false, by("Modality"))(d.f.as(k.owner))
	if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "Modality is still being filled") {
		t.Errorf("a save ordered by a field being filled: %v, want FAILED_PRECONDITION naming it", o.err)
	}
	if o := getReq("filling")(d.f.as(k.owner)); connect.CodeOf(o.err) != connect.CodeNotFound {
		t.Errorf("the search refused at save was kept: %v", o.err)
	}
}

// TestSavedSearchShowsTheKeysCurrentHolder guards the holder shown with a
// saved search: the holder the installation keeps of the owner's key now, so
// a holder changed since the save is the one an answer names, in a save, a
// read and a list.
func TestSavedSearchShowsTheKeysCurrentHolder(t *testing.T) {
	d := newCatalogData(t)
	k := newSavedKeys(d)
	saved := mustCall[*v1.SaveSearchResponse](t, "save", saveReq("mine", "", false)(d.f.as(k.owner))).GetSavedSearch()
	if saved.GetOwnerHolder() != "test" {
		t.Fatalf("the save names the holder %q, want test", saved.GetOwnerHolder())
	}
	db := openSQLite(t, filepath.Join(d.f.data, "master.db"))
	if _, err := db.Exec(`UPDATE api_keys SET holder = ? WHERE id = ?`, "the new holder", saved.GetOwnerKeyId()); err != nil {
		t.Fatal(err)
	}
	got := mustCall[*v1.GetSavedSearchResponse](t, "get", getReq("mine")(d.f.as(k.owner))).GetSavedSearch()
	if got.GetOwnerHolder() != "the new holder" {
		t.Errorf("a read names the holder %q after the key's holder changed, want the new one", got.GetOwnerHolder())
	}
	list := mustCall[*v1.ListSavedSearchesResponse](t, "list", call(d.f.as(k.owner).search.ListSavedSearches, &v1.ListSavedSearchesRequest{Tenant: "lab1"}))
	if len(list.GetSavedSearches()) != 1 || list.GetSavedSearches()[0].GetOwnerHolder() != "the new holder" {
		t.Errorf("a list names %v after the key's holder changed, want the new holder", list.GetSavedSearches())
	}
}
