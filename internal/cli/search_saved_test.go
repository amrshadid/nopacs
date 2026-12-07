// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// savedRig is a tenant whose search answers one study and one series, for the
// saved-search commands.
func savedRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.SetSearchRows(nil, []*v1.Study{{PatientLabel: "pat-01", Label: "stu-01", StudyDate: "20240131", SeriesCount: 1}},
		[]*v1.Series{{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-01", Modality: "MR"}})
	r.fake.SetSearchCount(1, false)
	return r
}

// TestSearchSaveKeepsAndListsASearch guards "search save", "search saved" and
// "search unsave": the level, condition, order, description and sharing reach
// the server; the list and the one shown say who owns it, who sees it and its
// condition; a name kept twice is refused unless --replace, which changes the
// version read; and --yes removes it, after which it is not found.
func TestSearchSaveKeepsAndListsASearch(t *testing.T) {
	r := savedRig(t)
	out := mustOut(r, "search", "save", "lab1", "thin-mr", `Modality == "MR" and SliceThickness < 1.5`,
		"--level", "study", "--order", "study.date desc, SeriesNumber", "--description", "thin MR slices", "--shared")
	for _, want := range []string{"saved search thin-mr of tenant lab1 kept", "shared: every key with a grant", "nopacs search lab1 --saved thin-mr"} {
		if !strings.Contains(out, want) {
			t.Errorf("save printed %q, want it to say %q", out, want)
		}
	}
	got := r.fake.SavedSearches("lab1")
	if len(got) != 1 || got[0].GetLevel() != v1.SearchLevel_SEARCH_LEVEL_STUDY || got[0].GetQuery() != `Modality == "MR" and SliceThickness < 1.5` ||
		!got[0].GetShared() || got[0].GetDescription() != "thin MR slices" || len(got[0].GetOrder()) != 2 || !got[0].GetOrder()[0].GetDescending() {
		t.Fatalf("the server holds %v, want the level, condition, order, description and sharing sent", got)
	}

	list := mustOut(r, "search", "saved", "lab1")
	for _, want := range []string{"NAME", "OWNER", "SHARED", "thin-mr", "study", "the fake caller", "yes", "thin MR slices"} {
		if !strings.Contains(list, want) {
			t.Errorf("the list is %q, want %q in it", list, want)
		}
	}
	one := mustOut(r, "search", "saved", "lab1", "thin-mr")
	for _, want := range []string{"Condition:", `Modality == "MR" and SliceThickness < 1.5`, "Order:", "study.date desc, SeriesNumber", "Visible to:  shared"} {
		if !strings.Contains(one, want) {
			t.Errorf("the saved search shown is %q, want %q in it", one, want)
		}
	}

	if res := r.run("search", "save", "lab1", "thin-mr", "Modality == \"CT\""); res.code == 0 || !strings.Contains(res.stderr, "saved search of that name") {
		t.Errorf("a name kept twice: exit %d, stderr %q; want the refusal", res.code, res.stderr)
	}
	out = mustOut(r, "search", "save", "lab1", "thin-mr", `Modality == "CT"`, "--replace")
	if !strings.Contains(out, "replaced") || !strings.Contains(out, "private to this key") {
		t.Errorf("replace printed %q, want it replaced and private again", out)
	}
	if got := r.fake.SavedSearches("lab1"); len(got) != 1 || got[0].GetQuery() != `Modality == "CT"` || got[0].GetShared() {
		t.Errorf("after the replace the server holds %v, want the new condition, no longer shared", got)
	}
	if res := r.run("search", "save", "lab1", "thin-mr", "--replace", "--if-match", "not-its-etag"); res.code != 5 {
		t.Errorf("a replace of another version: exit %d (%s), want 5, the changed-since code", res.code, res.stderr)
	}
	if res := r.run("search", "save", "lab1", "other", "--if-match", "x"); res.code == 0 || !strings.Contains(res.stderr, "--if-match goes with --replace") {
		t.Errorf("--if-match without --replace: exit %d, stderr %q; want the refusal naming both", res.code, res.stderr)
	}

	if res := r.run("search", "unsave", "lab1", "thin-mr"); res.code != 2 || len(r.fake.SavedSearches("lab1")) != 1 {
		t.Errorf("unsave without --yes or a terminal: exit %d, kept %d; want 2 and nothing sent", res.code, len(r.fake.SavedSearches("lab1")))
	}
	if dry := mustOut(r, "search", "unsave", "lab1", "thin-mr", "--dry-run"); !strings.Contains(dry, "dry run: this would remove the saved search") || len(r.fake.SavedSearches("lab1")) != 1 {
		t.Errorf("--dry-run printed %q and left %d saved searches; want the plan and nothing sent", dry, len(r.fake.SavedSearches("lab1")))
	}
	if gone := mustOut(r, "search", "unsave", "lab1", "thin-mr", "--yes"); !strings.Contains(gone, "saved search thin-mr of tenant lab1 removed") {
		t.Errorf("unsave printed %q", gone)
	}
	if res := r.run("search", "saved", "lab1", "thin-mr"); res.code != 4 {
		t.Errorf("a removed search shown: exit %d (%s), want 4, not found", res.code, res.stderr)
	}
	if empty := mustOut(r, "search", "saved", "lab1"); !strings.Contains(empty, "no saved search yet") {
		t.Errorf("an empty list printed %q, want the sentence that says how to keep one", empty)
	}
}

// TestSearchSaveRefusesBeforeAnyRequest guards what the command checks
// itself: an unknown level and a malformed order are refused naming the flag,
// and the server's refusal of a name or a description comes through as its
// reason.
func TestSearchSaveRefusesBeforeAnyRequest(t *testing.T) {
	r := savedRig(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--level", "slice"}, "--level is instance, series, study or patient"},
		{[]string{"--order", "study.date sideways up"}, "--order"},
	} {
		res := r.run(append([]string{"search", "save", "lab1", "n1"}, c.args...)...)
		if res.code != 2 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: exit %d, stderr %q; want 2 and %q", c.args, res.code, res.stderr, c.want)
		}
	}
	if len(r.fake.SavedSearches("lab1")) != 0 {
		t.Error("a refused save reached the server")
	}
	if res := r.run("search", "save", "lab1", "Not A Name"); res.code != 2 || !strings.Contains(res.stderr, "a-z, 0-9") {
		t.Errorf("a name outside the alphabet: exit %d, stderr %q; want the server's rule", res.code, res.stderr)
	}
}

// TestSearchSavedShowsWithheldConditionAsWithheld guards what a key that may
// not see original values reads: a condition the server left out is shown as
// "withheld" in the one shown and kept as queryWithheld in --json, never as
// an empty condition, which would read as "every row".
func TestSearchSavedShowsWithheldConditionAsWithheld(t *testing.T) {
	r := savedRig(t)
	r.fake.AddSavedSearch("lab1", &v1.SavedSearch{Name: "theirs", Level: v1.SearchLevel_SEARCH_LEVEL_SERIES, QueryWithheld: true, DescriptionWithheld: true,
		Shared: true, OwnerKeyId: "k00000000009", OwnerHolder: "dr who"})
	one := mustOut(r, "search", "saved", "lab1", "theirs")
	if !strings.Contains(one, "Description: withheld") {
		t.Errorf("the withheld search shown is %q, want the description as withheld", one)
	}
	if !strings.Contains(one, "Condition:   withheld") || !strings.Contains(one, "dr who") {
		t.Errorf("the withheld search shown is %q, want the condition as withheld and its owner", one)
	}
	var doc struct {
		SavedSearch struct {
			Query               string `json:"query"`
			QueryWithheld       bool   `json:"queryWithheld"`
			DescriptionWithheld bool   `json:"descriptionWithheld"`
		} `json:"savedSearch"`
	}
	if err := json.Unmarshal([]byte(mustOut(r, "search", "saved", "lab1", "theirs", "--json")), &doc); err != nil || !doc.SavedSearch.QueryWithheld || !doc.SavedSearch.DescriptionWithheld || doc.SavedSearch.Query != "" {
		t.Errorf("--json gave %+v (%v), want queryWithheld and no query", doc, err)
	}
	list := mustOut(r, "search", "saved", "lab1", "--json")
	if !strings.Contains(list, `"savedSearches": [`) || !strings.Contains(list, `"queryWithheld": true`) || !strings.Contains(list, `"descriptionWithheld": true`) {
		t.Errorf("the JSON list is %s, want savedSearches with queryWithheld", list)
	}
}

// TestSearchRunsASavedSearchByName guards "search --saved": the request names
// the saved search and carries no level, condition or order; the rows are
// printed at the saved search's own level, with --count; a condition, --level
// or --order beside it is refused with a clear message before any request;
// and a name that is not there is not found.
func TestSearchRunsASavedSearchByName(t *testing.T) {
	r := savedRig(t)
	r.must("search", "save", "lab1", "recent", "study.date last 30 days", "--level", "study", "--order", "study.date desc")
	before := len(r.fake.SearchRequests())
	res := r.must("search", "lab1", "--saved", "recent", "--count")
	reqs := r.fake.SearchRequests()
	if len(reqs) != before+1 {
		t.Fatalf("%d requests, want one more", len(reqs))
	}
	req := reqs[len(reqs)-1]
	if req.GetSavedSearch() != "recent" || req.GetQuery() != "" || req.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED || len(req.GetOrder()) != 0 || !req.GetCount() {
		t.Errorf("the request is %v, want the saved name and count alone", req)
	}
	if !strings.Contains(res.stdout, "STUDY") || !strings.Contains(res.stdout, "20240131") || strings.Contains(res.stdout, "MODALITY") {
		t.Errorf("the rows are %q, want the study level's table", res.stdout)
	}
	if !strings.Contains(res.stderr, "1 study in all") {
		t.Errorf("the count note is %q, want it at the saved search's level", res.stderr)
	}

	for _, beside := range [][]string{{`Modality == "MR"`}, {"--level", "study"}, {"--order", "study.date"}} {
		n := len(r.fake.SearchRequests())
		res := r.run(append([]string{"search", "lab1", "--saved", "recent"}, beside...)...)
		if res.code != 2 || !strings.Contains(res.stderr, "--saved runs the search as it was saved") {
			t.Errorf("--saved beside %v: exit %d, stderr %q; want 2 and the message", beside, res.code, res.stderr)
		}
		if len(r.fake.SearchRequests()) != n {
			t.Errorf("--saved beside %v reached the server", beside)
		}
	}
	if res := r.run("search", "lab1", "--saved", "nothing-by-that-name"); res.code != 4 {
		t.Errorf("an unknown saved search: exit %d (%s), want 4", res.code, res.stderr)
	}
}
