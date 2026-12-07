// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestSavedSearchRun guards a saved search's run: it answers what the same
// search asked whole answers, under the caller's own mask (a masked key
// running a reader's search finds only what its own search finds, fewer
// series than the reader); a page token of a run is refused once the saved
// search is replaced, and is not one a search asked whole takes; a run
// with a level, condition or order beside it is invalid; a key rotated
// from the owner keeps its private search; and no audit entry, read from
// the tenant's database itself, holds a literal of a saved condition or a
// description.
func TestSavedSearchRun(t *testing.T) {
	t.Parallel()
	d := newCatalogData(t)
	k := newSavedKeys(d)
	savedSetup(t, d, k)
	sharedQ := `Modality == "CT" or Modality == "` + sharedLiteral + `"`
	whole := func(as caller, q string) []string {
		t.Helper()
		r := mustCall[*v1.SearchResponse](t, "Search", call(d.f.as(as).search.Search, &v1.SearchRequest{Tenant: "lab1", Query: q, PageSize: 100,
			Order: []*v1.SearchOrder{{Field: "SeriesNumber", Descending: true}}}))
		return keys(r.GetSeries(), seriesKey)
	}
	ran := func(as caller, name string) []string {
		t.Helper()
		return keys(mustCall[*v1.SearchResponse](t, "run "+name, runReq(name)(d.f.as(as))).GetSeries(), seriesKey)
	}
	if got, want := ran(k.reader, "w-shared"), whole(k.reader, sharedQ); !slices.Equal(got, want) || len(want) == 0 {
		t.Errorf("the run of w-shared answers %v, want the search asked whole: %v", got, want)
	}
	all := ran(k.reader, "m-shared")
	masked := ran(k.masked, "w-shared")
	if want := whole(k.masked, sharedQ); !slices.Equal(masked, want) {
		t.Errorf("a masked key's run answers %v, want its own search's %v", masked, want)
	}
	if len(masked) >= len(all) {
		t.Errorf("a masked key's run answers %d series, the reader's %d: want fewer, as received series left out", len(masked), len(all))
	}

	// Pages of one: a token of the run, then the search replaced.
	first := mustCall[*v1.SearchResponse](t, "run", call(d.f.as(k.reader).search.Search, &v1.SearchRequest{Tenant: "lab1", SavedSearch: "m-shared", PageSize: 1}))
	token := first.GetNextPageToken()
	if token == "" {
		t.Fatal("a run of pages of one gave no token")
	}
	next := func(name, tok string) outcome {
		return call(d.f.as(k.reader).search.Search, &v1.SearchRequest{Tenant: "lab1", SavedSearch: name, PageSize: 1, PageToken: tok})
	}
	if o := next("m-shared", token); o.err != nil {
		t.Fatalf("the next page of the run: %v", o.err)
	}
	if o := call(d.f.as(k.reader).search.Search, &v1.SearchRequest{Tenant: "lab1", PageSize: 1, PageToken: token}); o.code() != connect.CodeInvalidArgument {
		t.Errorf("the run's token given to a search asked whole: %v, want invalid", o.err)
	}
	if o := next("w-shared", token); o.code() != connect.CodeInvalidArgument {
		t.Errorf("the run's token given to the run of another saved search: %v, want invalid", o.err)
	}
	mustCall[*v1.SaveSearchResponse](t, "replace", replaceReq("m-shared", `Modality == "CT" or Modality == "`+maskedLiteral+`"`, true)(d.f.as(k.writer)))
	if o := next("m-shared", token); o.code() != connect.CodeInvalidArgument || !strings.Contains(o.message(), refusedPage) {
		t.Errorf("a token of the run before the replace: %v, want %q", o.err, refusedPage)
	}

	refused := &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"saved": "w-shared"}}
	d.f.run(t, []tcase{
		{name: "a run with a condition beside it", as: k.reader, code: connect.CodeInvalidArgument, msg: "saved_search: takes the place of level, query and order",
			call: func(c clients) outcome {
				return call(c.search.Search, &v1.SearchRequest{Tenant: "lab1", SavedSearch: "w-shared", Query: `Modality == "MR"`})
			}, audit: refused},
		{name: "a run with an order beside it", as: k.reader, code: connect.CodeInvalidArgument, call: func(c clients) outcome {
			return call(c.search.Search, &v1.SearchRequest{Tenant: "lab1", SavedSearch: "w-shared", Order: []*v1.SearchOrder{{Field: "Modality"}}})
		}},
		{name: "a run audited by the saved search's fields", as: k.masked, call: runReq("w-shared"),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"saved": "w-shared", "level": "series",
				"fields": "Modality", "order": "SeriesNumber desc"}}},
		{name: "a run of no such search", as: k.reader, call: runReq("no-such"), code: connect.CodeNotFound},
		{name: "a run of a name that cannot be one", as: k.reader, call: runReq("Real^Name"), code: connect.CodeInvalidArgument,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"saved": "invalid"}}},
	})

	// A key rotated from the owner keeps its private search.
	rot := mustCall[*v1.RotateKeyResponse](t, "RotateKey", call(d.f.as(k.owner).access.RotateKey, &v1.RotateKeyRequest{Id: k.ownerID}))
	successor := caller{key: rot.GetSecret()}
	if s := mustCall[*v1.GetSavedSearchResponse](t, "GetSavedSearch by the successor", getReq("r-private")(d.f.as(successor))).GetSavedSearch(); s.GetOwnerKeyId() != k.ownerID ||
		!strings.Contains(s.GetQuery(), privateLiteral) {
		t.Errorf("the successor reads r-private as %v, want the owner's search", s)
	}
	if o := runReq("r-private")(d.f.as(successor)); o.err != nil {
		t.Errorf("the successor runs r-private: %v", o.err)
	}
	mustCall[*v1.SaveSearchResponse](t, "replace by the successor", replaceReq("r-private", `Modality == "MR"`, false)(d.f.as(successor)))
	// The successor does not start a fresh allowance: the owner's searches
	// count against the bound per key with its own.
	for i := range tenant.MaxSavedSearchesPerKey - 1 {
		mustCall[*v1.SaveSearchResponse](t, "save to the bound", saveReq(fmt.Sprintf("own-%03d", i), "", false)(d.f.as(k.owner)))
	}
	if o := saveReq("next-past", "", false)(d.f.as(successor)); o.code() != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "100 saved searches") {
		t.Errorf("the successor's save with the owner at the bound per key: %v, want it refused at the bound", o.err)
	}

	// No entry holds a literal of a condition, or a description, in any
	// column: read from the database's own table, not through the archive.
	db, err := sql.Open("sqlite", filepath.Join(d.f.data, "tenants", "lab1.db")+"?_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	d.f.flush()
	rows, err := db.Query(`SELECT * FROM audit`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	entries := 0
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		entries++
		line := fmt.Sprint(vals...)
		for _, lit := range []string{privateLiteral, sharedLiteral, maskedLiteral, "what w-shared is for", "Real^Name"} {
			if strings.Contains(line, lit) {
				t.Errorf("an audit entry holds %q: %s", lit, line)
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	var kept int
	if err := db.QueryRow(`SELECT count(*) FROM saved_searches WHERE query LIKE '%` + sharedLiteral + `%'`).Scan(&kept); err != nil || kept == 0 || entries < 10 {
		t.Errorf("the table keeps %d searches with the literal (%v) and the log %d entries: the check above read nothing", kept, err, entries)
	}
}

// testSaveSearch guards what SaveSearch refuses and records: the refusals
// of every tenant's method; a name that cannot be one; a condition and an
// order a search refuses, with the search's own message; an etag without
// replace, and replace without an etag; a description past its bound; a
// name another key's private search holds, answered as taken without
// whose; a stale etag; and that the entry names the search and holds its
// level, fields, order and sharing, never a literal.
func testSaveSearch(t *testing.T) {
	d := newCatalogData(t)
	k := newSavedKeys(d)
	d.refusals(t, "SaveSearch", func(c clients, tenant string) outcome {
		return call(c.search.SaveSearch, &v1.SaveSearchRequest{Tenant: tenant, Name: "x"})
	})
	failed := func(name string, as caller, do func(clients) outcome, code connect.Code, msg string) tcase {
		return tcase{name: name, as: as, call: do, code: code, msg: msg, audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}}
	}
	d.f.run(t, []tcase{
		{name: "saved", as: k.writer, call: saveReq("ct.shared", `Modality == "CT" or Modality == "`+sharedLiteral+`"`, true),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "ct.shared", details: map[string]string{"level": "series",
				"fields": "Modality", "order": "SeriesNumber desc", "shared": "true"}},
			check: func(t *testing.T, o outcome) {
				s := o.res.(*v1.SaveSearchResponse).GetSavedSearch()
				if s.GetQuery() != `Modality == "CT" or Modality == "`+sharedLiteral+`"` || s.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_SERIES || !s.GetShared() ||
					s.GetEtag() == "" || s.GetOwnerHolder() != "test" {
					t.Errorf("the save answers %v", s)
				}
			}},
		{name: "a private search", as: k.owner, call: saveReq("mine", `StudyInstanceUID == "1.2.3"`, false, func(r *v1.SaveSearchRequest) {
			r.Level = v1.SearchLevel_SEARCH_LEVEL_STUDY
			r.Order = nil
		}), check: func(t *testing.T, o outcome) {
			if q := o.res.(*v1.SaveSearchResponse).GetSavedSearch().GetQuery(); q != `study.study_uid == "1.2.3"` {
				t.Errorf("the alias is kept as %q, want the field it names", q)
			}
		}},
		failed("a name with a capital", k.owner, saveReq("Thin", "", false), connect.CodeInvalidArgument, "name: a saved search's name is 1 to 64"),
		failed("a name of 65 characters", k.owner, saveReq(strings.Repeat("a", 65), "", false), connect.CodeInvalidArgument, "name:"),
		failed("a condition that does not parse", k.owner, saveReq("bad", `Modality ==`, false), connect.CodeInvalidArgument, "query"),
		failed("a condition no index serves", k.owner, saveReq("bad", `not Modality == "CT"`, false), connect.CodeInvalidArgument, "index"),
		failed("an order of a multi-valued field", k.owner, saveReq("bad", "", false, func(r *v1.SaveSearchRequest) {
			r.Order = []*v1.SearchOrder{{Field: "ImageType"}}
		}), connect.CodeInvalidArgument, "order: ImageType: it is multi-valued"),
		failed("an etag without replace", k.owner, saveReq("bad", "", false, func(r *v1.SaveSearchRequest) { r.Etag = "t1" }),
			connect.CodeInvalidArgument, "etag: is given with replace"),
		failed("replace without an etag", k.owner, saveReq("mine", "", false, func(r *v1.SaveSearchRequest) { r.Replace = true }),
			connect.CodeInvalidArgument, "etag:"),
		failed("a description past its bound", k.owner, saveReq("bad", "", false, func(r *v1.SaveSearchRequest) { r.Description = strings.Repeat("d", 257) }),
			connect.CodeInvalidArgument, "description:"),
		failed("a name another key's private search holds", k.writer, saveReq("mine", "", false), connect.CodeAlreadyExists,
			"already has a saved search of that name"),
		failed("a stale etag", k.owner, saveReq("mine", "", false, func(r *v1.SaveSearchRequest) { r.Replace, r.Etag = true, "t1" }),
			connect.CodeAborted, "STALE_ETAG"),
	})
	// The refusal of a taken name says nothing of whose it is.
	o := saveReq("mine", "", false)(d.f.as(k.writer))
	if strings.Contains(o.message(), k.ownerID) || strings.Contains(o.message(), "test") {
		t.Errorf("the refusal of a taken name says whose: %q", o.message())
	}
}

// testGetSavedSearch guards GetSavedSearch's refusals and its entry: the
// name as object; a name that cannot be one is invalid, recorded as
// "invalid", never as typed.
func testGetSavedSearch(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "GetSavedSearch", func(c clients, tenant string) outcome {
		return call(c.search.GetSavedSearch, &v1.GetSavedSearchRequest{Tenant: tenant, Name: "x"})
	})
	mustCall[*v1.SaveSearchResponse](t, "SaveSearch", saveReq("mine", "", false)(d.f.as(d.f.lab1Reader)))
	d.f.run(t, []tcase{
		{name: "read", as: d.f.lab1Reader, call: getReq("mine"), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "mine"}},
		{name: "not found", as: d.f.lab1Operator, call: getReq("mine"), code: connect.CodeNotFound,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "mine"}},
		{name: "a name that cannot be one", as: d.f.lab1Reader, call: getReq("Real^Name"), code: connect.CodeInvalidArgument,
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "invalid"}},
	})
}

// testListSavedSearches guards ListSavedSearches' refusals, its entry and
// a page token of another key's list refused.
func testListSavedSearches(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "ListSavedSearches", func(c clients, tenant string) outcome {
		return call(c.search.ListSavedSearches, &v1.ListSavedSearchesRequest{Tenant: tenant})
	})
	for _, n := range []string{"a", "b"} {
		mustCall[*v1.SaveSearchResponse](t, "SaveSearch", saveReq(n, "", false)(d.f.as(d.f.lab1Reader)))
	}
	r := mustCall[*v1.ListSavedSearchesResponse](t, "ListSavedSearches", call(d.f.as(d.f.lab1Reader).search.ListSavedSearches,
		&v1.ListSavedSearchesRequest{Tenant: "lab1", PageSize: 1}))
	d.f.run(t, []tcase{
		{name: "listed", as: d.f.lab1Reader, audit: inTenant("lab1", master.OutcomeDone), call: func(c clients) outcome {
			return call(c.search.ListSavedSearches, &v1.ListSavedSearchesRequest{Tenant: "lab1"})
		}},
		{name: "another key's token", as: d.f.lab1Admin, code: connect.CodeInvalidArgument, msg: refusedPage, call: func(c clients) outcome {
			return call(c.search.ListSavedSearches, &v1.ListSavedSearchesRequest{Tenant: "lab1", PageSize: 1, PageToken: r.GetNextPageToken()})
		}},
	})
}

// testDeleteSavedSearch guards DeleteSavedSearch's refusals and its entry:
// a stale etag is refused and leaves the search, the right one removes it.
func testDeleteSavedSearch(t *testing.T) {
	d := newCatalogData(t)
	d.refusals(t, "DeleteSavedSearch", func(c clients, tenant string) outcome {
		return call(c.search.DeleteSavedSearch, &v1.DeleteSavedSearchRequest{Tenant: tenant, Name: "x"})
	})
	s := mustCall[*v1.SaveSearchResponse](t, "SaveSearch", saveReq("mine", "", false)(d.f.as(d.f.lab1Reader))).GetSavedSearch()
	del := func(etag string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.search.DeleteSavedSearch, &v1.DeleteSavedSearchRequest{Tenant: "lab1", Name: "mine", Etag: etag})
		}
	}
	d.f.run(t, []tcase{
		{name: "a stale etag", as: d.f.lab1Reader, call: del("t1"), code: connect.CodeAborted, msg: "STALE_ETAG",
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, object: "mine"}},
		{name: "removed", as: d.f.lab1Reader, call: del(s.GetEtag()), audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "mine"}},
		{name: "gone", as: d.f.lab1Reader, call: getReq("mine"), code: connect.CodeNotFound},
	})
}
