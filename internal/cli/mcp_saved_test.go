// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestMCPSavedSearches guards the saved_searches tool and the search tool's
// saved_search argument, for a masked key: the list runs at once and answers a
// condition another key wrote as withheld, never as an empty one; keeping a
// search and removing one each answer a preview first and change nothing
// until the token comes back; a saved search is run by name, with no
// condition, level or order beside it; and the tool's description points an
// assistant to the search tool for the run.
func TestMCPSavedSearches(t *testing.T) {
	r := maskedRig(t)
	r.fake.AddSavedSearch("lab1", &v1.SavedSearch{Name: "theirs", Level: v1.SearchLevel_SEARCH_LEVEL_STUDY, QueryWithheld: true, DescriptionWithheld: true, Shared: true,
		OwnerKeyId: "k00000000009", OwnerHolder: "a person"})
	m := startMCP(t, r.env)

	var desc string
	for _, tool := range m.request("tools/list", "")["tools"].([]any) {
		if tl := tool.(map[string]any); tl["name"] == "saved_searches" {
			desc, _ = tl["description"].(string)
		}
	}
	for _, want := range []string{"search save", "search saved", "search unsave", "saved_search", "withheld", "descriptionWithheld"} {
		if !strings.Contains(desc, want) {
			t.Errorf("the tool's description lacks %q: %s", want, desc)
		}
	}

	got := m.toolDoc("saved_searches", `{"action":"search saved","args":["lab1"]}`)
	rows, _ := got["answer"].(map[string]any)["savedSearches"].([]any)
	if got["preview"] != nil || len(rows) != 1 || rows[0].(map[string]any)["queryWithheld"] != true || rows[0].(map[string]any)["descriptionWithheld"] != true || rows[0].(map[string]any)["description"] != "" || rows[0].(map[string]any)["query"] != "" {
		t.Errorf("the list is %v, want it at once with the condition withheld and no text", got)
	}

	save := `{"action":"search save","args":["lab1","mine","Modality == \"MR\""],"flags":{"level":"study","description":"my MR"}}`
	p := m.toolDoc("saved_searches", save)
	token, _ := p["confirmToken"].(string)
	if p["preview"] != true || token == "" || !strings.Contains(fmt.Sprint(p["commandLine"]), "nopacs search save") {
		t.Fatalf("the save's preview is %v, want a token and the command line", p)
	}
	if n := len(r.fake.SavedSearches("lab1")); n != 1 {
		t.Fatalf("the preview kept a search: %d held, want only the one seeded", n)
	}
	done := m.toolDoc("saved_searches", withToken(save, token))
	if done["done"] != true {
		t.Fatalf("the confirmed save is %v", done)
	}
	mine := r.fake.SavedSearches("lab1")
	if len(mine) != 2 || mine[0].GetName() != "mine" || mine[0].GetQuery() != `Modality == "MR"` || mine[0].GetLevel() != v1.SearchLevel_SEARCH_LEVEL_STUDY {
		t.Fatalf("the server holds %v, want mine kept at the study level", mine)
	}

	// A run is by name, through the search tool.
	text, isErr := m.tool("search", `{"tenant":"lab1","saved_search":"mine"}`)
	if isErr {
		t.Fatalf("running a saved search: %s", text)
	}
	reqs := r.fake.SearchRequests()
	if req := reqs[len(reqs)-1]; req.GetSavedSearch() != "mine" || req.GetQuery() != "" || req.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED {
		t.Errorf("the run's request is %v, want the saved name alone", req)
	}
	before := len(r.fake.SearchRequests())
	for _, beside := range []string{`"condition":"Modality == \"CT\""`, `"level":"study"`, `"order":"study.date"`} {
		text, isErr := m.tool("search", `{"tenant":"lab1","saved_search":"mine",`+beside+`}`)
		if !isErr || !strings.HasPrefix(text, "INVALID_ARGUMENT: ") || !strings.Contains(text, "saved_search") {
			t.Errorf("saved_search beside %s: error %v, %q; want INVALID_ARGUMENT naming it", beside, isErr, text)
		}
	}
	if len(r.fake.SearchRequests()) != before {
		t.Error("a refused run reached the server")
	}

	// A removal is previewed with what is held now, then confirmed.
	remove := `{"action":"search unsave","args":["lab1","mine"]}`
	p = m.toolDoc("saved_searches", remove)
	token, _ = p["confirmToken"].(string)
	if p["preview"] != true || token == "" || p["current"] == nil || len(r.fake.SavedSearches("lab1")) != 2 {
		t.Fatalf("the removal's preview is %v with %d held, want the current search, a token and nothing removed", p, len(r.fake.SavedSearches("lab1")))
	}
	if done := m.toolDoc("saved_searches", withToken(remove, token)); done["done"] != true || len(r.fake.SavedSearches("lab1")) != 1 {
		t.Errorf("the confirmed removal is %v with %d held, want one left", done, len(r.fake.SavedSearches("lab1")))
	}
}
