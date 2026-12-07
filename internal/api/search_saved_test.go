// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// The literals of the saved conditions of these tests: values no fixture
// file holds, so a log that holds one holds a condition's literal.
const (
	privateLiteral = "LITERALPRIV"
	sharedLiteral  = "LITERALSHARED"
	maskedLiteral  = "LITERALMASKED"
)

// savedKeys are the keys of the visibility tests: the reader that makes a
// private search, another reader, a writer, an operator, an admin, a masked
// reader that makes its own private search, a masked writer that shares
// one, another masked reader, and an admin of another tenant.
type savedKeys struct {
	owner, reader, writer, operator, admin, maskedOwner, maskedWriter, masked, otherTenant caller
	ownerID                                                                                string
}

// newSavedKeys makes the keys on d's installation.
func newSavedKeys(d *catalogData) savedKeys {
	f := d.f
	k := savedKeys{owner: f.lab1Reader, ownerID: f.lab1ReaderID, operator: f.lab1Operator, admin: f.lab1Admin, otherTenant: f.lab2Admin}
	k.reader, _ = f.key(f.onTenant("lab1", master.RoleReader))
	k.writer, _ = f.key(f.onTenant("lab1", master.RoleWriter))
	k.maskedOwner, _ = f.maskedKey(f.onTenant("lab1", master.RoleReader))
	k.maskedWriter, _ = f.maskedKey(f.onTenant("lab1", master.RoleWriter))
	k.masked, _ = f.maskedKey(f.onTenant("lab1", master.RoleReader))
	return k
}

// saveReq returns a call that saves a search of the name.
func saveReq(name, q string, shared bool, mod ...func(*v1.SaveSearchRequest)) func(clients) outcome {
	return func(c clients) outcome {
		r := &v1.SaveSearchRequest{Tenant: "lab1", Name: name, Query: q, Shared: shared, Description: "what " + name + " is for",
			Order: []*v1.SearchOrder{{Field: "SeriesNumber", Descending: true}}}
		for _, m := range mod {
			m(r)
		}
		return call(c.search.SaveSearch, r)
	}
}

// getReq returns a call that reads the saved search of the name.
func getReq(name string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.search.GetSavedSearch, &v1.GetSavedSearchRequest{Tenant: "lab1", Name: name})
	}
}

// runReq returns a call that runs the saved search of the name.
func runReq(name string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.search.Search, &v1.SearchRequest{Tenant: "lab1", SavedSearch: name, PageSize: 100})
	}
}

// deleteReq returns a call that removes the saved search of the name.
func deleteReq(name string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.search.DeleteSavedSearch, &v1.DeleteSavedSearchRequest{Tenant: "lab1", Name: name})
	}
}

// replaceReq returns a call that replaces the saved search of the name with
// the condition, reading its etag first as the same key.
func replaceReq(name, q string, shared bool) func(clients) outcome {
	return func(c clients) outcome {
		etag := "t1"
		if o := getReq(name)(c); o.err == nil {
			etag = o.res.(*v1.GetSavedSearchResponse).GetSavedSearch().GetEtag()
		}
		return saveReq(name, q, shared, func(r *v1.SaveSearchRequest) { r.Replace, r.Etag = true, etag })(c)
	}
}

// savedSetup saves the searches of the visibility tests: "r-private", a
// reader's private search; "w-shared", a writer's shared one; "m-private",
// a masked reader's private one; "m-shared", a masked writer's shared one.
func savedSetup(t *testing.T, d *catalogData, k savedKeys) {
	t.Helper()
	for _, s := range []struct {
		as     caller
		name   string
		q      string
		shared bool
	}{
		{k.owner, "r-private", `Modality == "MR" or Modality == "` + privateLiteral + `"`, false},
		{k.writer, "w-shared", `Modality == "CT" or Modality == "` + sharedLiteral + `"`, true},
		{k.maskedOwner, "m-private", `Modality == "MR"`, false},
		{k.maskedWriter, "m-shared", `Modality == "CT" or Modality == "` + maskedLiteral + `"`, true},
	} {
		mustCall[*v1.SaveSearchResponse](t, "SaveSearch "+s.name, saveReq(s.name, s.q, s.shared)(d.f.as(s.as)))
	}
}

// TestSavedSearchVisibility guards who sees, runs, replaces and removes a
// saved search, for each kind of key: a private search is read, listed and
// run by its owner and by an admin of the tenant only, and is not found by
// any other key, a writer and an operator included; a shared one by every
// key with a grant on the tenant; a key of another tenant is refused every
// one; a masked key is answered a condition no masked key wrote with its
// text withheld, while it reads a masked key's condition, its own or
// shared; a replace of a shared search needs writer, of one's own private
// search reader, and another key's private search is refused even to an
// admin; a removal of another key's private search needs admin.
func TestSavedSearchVisibility(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	k := newSavedKeys(d)
	savedSetup(t, d, k)
	kinds := []struct {
		name string
		as   caller
	}{
		{"owner reader", k.owner}, {"other reader", k.reader}, {"writer", k.writer}, {"operator", k.operator}, {"admin", k.admin},
		{"masked owner", k.maskedOwner}, {"masked writer", k.maskedWriter}, {"masked reader", k.masked}, {"other tenant", k.otherTenant},
	}
	// For each search, what each kind gets: "text", "withheld", "not found"
	// or "denied", in the order of kinds.
	want := map[string][]string{
		"r-private": {"text", "not found", "not found", "not found", "text", "not found", "not found", "not found", "denied"},
		"w-shared":  {"text", "text", "text", "text", "text", "withheld", "withheld", "withheld", "denied"},
		"m-private": {"not found", "not found", "not found", "not found", "text", "text", "not found", "not found", "denied"},
		"m-shared":  {"text", "text", "text", "text", "text", "text", "text", "text", "denied"},
	}
	codeOf := map[string]connect.Code{"not found": connect.CodeNotFound, "denied": connect.CodePermissionDenied}
	for _, name := range []string{"r-private", "w-shared", "m-private", "m-shared"} {
		for i, kind := range kinds {
			w := want[name][i]
			c := d.f.as(kind.as)
			got := getReq(name)(c)
			run := runReq(name)(c)
			if code, refused := codeOf[w]; refused {
				if got.code() != code || run.code() != code {
					t.Errorf("%s by the %s: get %v, run %v, want %v", name, kind.name, got.err, run.err, code)
				}
				continue
			}
			if got.err != nil || run.err != nil {
				t.Errorf("%s by the %s: get %v, run %v, want both answered", name, kind.name, got.err, run.err)
				continue
			}
			s := got.res.(*v1.GetSavedSearchResponse).GetSavedSearch()
			if withheld := w == "withheld"; s.GetQueryWithheld() != withheld || (s.GetQuery() == "") != withheld {
				t.Errorf("%s by the %s: query %q, withheld %v, want %s", name, kind.name, s.GetQuery(), s.GetQueryWithheld(), w)
			}
			if withheld := w == "withheld"; s.GetDescriptionWithheld() != withheld || (s.GetDescription() == "") != withheld {
				t.Errorf("%s by the %s: description %q, withheld %v, want %s", name, kind.name, s.GetDescription(), s.GetDescriptionWithheld(), w)
			}
			if s.GetName() != name || len(s.GetOrder()) != 1 || s.GetOrder()[0].GetField() != "SeriesNumber" || !s.GetOrder()[0].GetDescending() ||
				s.GetEtag() == "" || s.GetOwnerKeyId() == "" {
				t.Errorf("%s by the %s: %v, want its name, order, owner and etag", name, kind.name, s)
			}
		}
	}

	// The list answers each kind what it sees, as a read answers it.
	listWant := map[string][]string{
		"owner reader": {"m-shared", "r-private", "w-shared"}, "other reader": {"m-shared", "w-shared"}, "writer": {"m-shared", "w-shared"},
		"operator": {"m-shared", "w-shared"}, "admin": {"m-private", "m-shared", "r-private", "w-shared"},
		"masked owner": {"m-private", "m-shared", "w-shared"}, "masked writer": {"m-shared", "w-shared"}, "masked reader": {"m-shared", "w-shared"},
	}
	for _, kind := range kinds {
		o := call(d.f.as(kind.as).search.ListSavedSearches, &v1.ListSavedSearchesRequest{Tenant: "lab1", PageSize: 1})
		if kind.name == "other tenant" {
			if o.code() != connect.CodePermissionDenied {
				t.Errorf("the list by a key of another tenant: %v, want permission denied", o.err)
			}
			continue
		}
		var names []string
		for token := ""; ; {
			r := mustCall[*v1.ListSavedSearchesResponse](t, "ListSavedSearches "+kind.name,
				call(d.f.as(kind.as).search.ListSavedSearches, &v1.ListSavedSearchesRequest{Tenant: "lab1", PageSize: 1, PageToken: token}))
			for _, s := range r.GetSavedSearches() {
				names = append(names, s.GetName())
				if masked := strings.HasPrefix(kind.name, "masked"); s.GetName() == "w-shared" &&
					(s.GetQueryWithheld() != masked || s.GetDescriptionWithheld() != masked || (s.GetDescription() == "") != masked) {
					t.Errorf("the list by the %s answers w-shared %v, want withheld=%v", kind.name, s, masked)
				}
			}
			if token = r.GetNextPageToken(); token == "" {
				break
			}
		}
		if !slices.Equal(names, listWant[kind.name]) {
			t.Errorf("the list by the %s: %v, want %v", kind.name, names, listWant[kind.name])
		}
	}

	// Replace and delete, for each kind, on searches each case leaves as
	// they were (a refusal) or that the case after it does not need.
	inLab1 := func(o master.Outcome) *wantAudit { return &wantAudit{log: "lab1", outcome: o} }
	privQ, sharedQ := `Modality == "MR" or Modality == "`+privateLiteral+`"`, `Modality == "CT" or Modality == "`+sharedLiteral+`"`
	d.f.run(t, []tcase{
		{name: "another reader replaces a private search", as: k.reader, call: replaceReq("r-private", privQ, false), code: connect.CodeNotFound},
		{name: "a writer replaces a private search", as: k.writer, call: replaceReq("r-private", privQ, false), code: connect.CodeNotFound},
		{name: "an admin replaces a private search", as: k.admin, call: replaceReq("r-private", privQ, false), code: connect.CodePermissionDenied,
			msg: "only its owner replaces it", audit: inLab1(master.OutcomeRefused)},
		{name: "a key of another tenant replaces", as: k.otherTenant, call: replaceReq("r-private", privQ, false), code: connect.CodePermissionDenied},
		{name: "the owner replaces its private search", as: k.owner, call: replaceReq("r-private", privQ, false), audit: inLab1(master.OutcomeDone)},
		{name: "the owner, a reader, shares its search", as: k.owner, call: replaceReq("r-private", privQ, true), code: connect.CodePermissionDenied,
			msg: "needs writer"},
		{name: "a reader replaces a shared search", as: k.reader, call: replaceReq("w-shared", sharedQ, true), code: connect.CodePermissionDenied,
			msg: "needs writer"},
		{name: "a masked reader replaces a shared search", as: k.masked, call: replaceReq("w-shared", sharedQ, true), code: connect.CodePermissionDenied},
		{name: "an operator replaces a shared search", as: k.operator, call: replaceReq("w-shared", sharedQ, true)},
		{name: "a reader saves a shared search", as: k.reader, call: saveReq("r-shared", `Modality == "CT"`, true), code: connect.CodePermissionDenied,
			msg: "needs writer"},
		{name: "another reader removes a private search", as: k.reader, call: deleteReq("r-private"), code: connect.CodeNotFound},
		{name: "an operator removes a private search", as: k.operator, call: deleteReq("m-private"), code: connect.CodeNotFound},
		{name: "a reader removes a shared search", as: k.reader, call: deleteReq("w-shared"), code: connect.CodePermissionDenied, msg: "needs writer"},
		{name: "a key of another tenant removes", as: k.otherTenant, call: deleteReq("w-shared"), code: connect.CodePermissionDenied},
		{name: "a writer removes another's shared search", as: k.writer, call: deleteReq("m-shared"), audit: inLab1(master.OutcomeDone)},
		{name: "an admin removes another's private search", as: k.admin, call: deleteReq("m-private"), audit: inLab1(master.OutcomeDone)},
		{name: "the owner removes its private search", as: k.owner, call: deleteReq("r-private"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "r-private"}},
		{name: "a second removal", as: k.owner, call: deleteReq("r-private"), code: connect.CodeNotFound},
	})
}

// TestSavedSearchWithheldFromMaskedKey guards the condition and description
// a masked key is answered: a shared search a key that is not masked wrote
// is answered to it with both withheld, and they stay withheld once a masked
// writer's search of its own name is replaced by a key that is not masked,
// though the masked key made it: who wrote them as kept decides. The
// description is free text and may name a patient as a condition may.
func TestSavedSearchWithheldFromMaskedKey(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	k := newSavedKeys(d)
	savedSetup(t, d, k)
	read := func(as caller, name string) *v1.SavedSearch {
		t.Helper()
		return mustCall[*v1.GetSavedSearchResponse](t, "GetSavedSearch", getReq(name)(d.f.as(as))).GetSavedSearch()
	}
	if s := read(k.maskedWriter, "m-shared"); s.GetQueryWithheld() || !strings.Contains(s.GetQuery(), maskedLiteral) ||
		s.GetDescriptionWithheld() || s.GetDescription() != "what m-shared is for" {
		t.Fatalf("the masked writer reads its own search as %v, want its condition and description", s)
	}
	if s := read(k.masked, "w-shared"); !s.GetDescriptionWithheld() || s.GetDescription() != "" {
		t.Errorf("a masked key reads a writer's shared search as %v, want its description withheld", s)
	}
	etag := read(k.writer, "m-shared").GetEtag()
	mustCall[*v1.SaveSearchResponse](t, "replace by a writer", saveReq("m-shared", `Modality == "CT" or Modality == "`+sharedLiteral+`"`, true,
		func(r *v1.SaveSearchRequest) { r.Replace, r.Etag, r.Description = true, etag, "for "+sharedLiteral })(d.f.as(k.writer)))
	for _, as := range []caller{k.maskedWriter, k.masked} {
		s := read(as, "m-shared")
		if !s.GetQueryWithheld() || s.GetQuery() != "" || !s.GetDescriptionWithheld() || s.GetDescription() != "" {
			t.Errorf("after a key that is not masked replaced the search, a masked key reads %v, want its condition and description withheld", s)
		}
	}
	if s := read(k.reader, "m-shared"); s.GetQueryWithheld() || !strings.Contains(s.GetQuery(), sharedLiteral) ||
		s.GetDescriptionWithheld() || s.GetDescription() != "for "+sharedLiteral {
		t.Errorf("a reader that is not masked reads %v, want the condition and description", s)
	}
}
