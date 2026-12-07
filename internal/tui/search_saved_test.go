// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// savedSetup is the search fixture with a saved search another key shared,
// whose condition the server withholds from this key.
func savedSetup(f *fakeserver.Server) {
	searchSetup(f)
	f.AddSavedSearch("t000", &v1.SavedSearch{Name: "theirs", Level: v1.SearchLevel_SEARCH_LEVEL_STUDY, QueryWithheld: true, DescriptionWithheld: true, Shared: true,
		OwnerKeyId: "k00000000009", OwnerHolder: "dr who"})
}

// TestSaveTheSearchBeingBuiltKeepsItByName guards the save key of the search
// screen: the form says what is kept and shows the command, a name outside the
// alphabet is refused before any call, and a good one keeps the condition,
// level, order and description the screen held, private unless shared, and
// the saved searches list then shows it with its owner and visibility.
func TestSaveTheSearchBeingBuiltKeepsItByName(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, savedSetup)
		r.key("enter", "enter", "m")
		r.key("s", "tab")
		r.typeText(`Modality == "MR"`)
		r.key("enter", "enter", "enter")
		r.expect("Search of t000: series")
		r.key("n")
		r.expect("Keep this search of t000", "Name", "Description", "Shared", "$ nopacs search save t000 NAME")

		r.typeText("Not A Name")
		r.key("enter", "enter", "enter", "enter")
		r.expect(`Name: is 1 to 64 of a-z, 0-9`)
		if n := len(r.fake.SavedSearches("t000")); n != 1 {
			t.Fatalf("a refused name reached the server: %d saved searches", n)
		}

		r.key("ctrl+u")
		r.typeText("thin-mr")
		r.key("enter")
		r.typeText("thin slices")
		r.key("enter", "enter", "enter")
		r.expect("saved search thin-mr kept")
		got := r.fake.SavedSearches("t000")
		if len(got) != 2 || got[1].GetName() != "thin-mr" || got[1].GetQuery() != `Modality == "MR"` || got[1].GetDescription() != "thin slices" || got[1].GetShared() {
			t.Fatalf("the server holds %v, want thin-mr with the condition and description, private", got)
		}

		r.key("esc", "o")
		r.expect("Saved searches of t000", "thin-mr", "the fake caller", `Modality == "MR"`, "theirs", "dr who", "withheld", "$ nopacs search saved t000")
	})
}

// TestSharingIsOfferedOnlyToAWriter guards the shared choice on the save
// form: a reader on the tenant is offered "no" alone, a writer "no" and "yes",
// and a shared search a writer keeps reaches the server shared.
func TestSharingIsOfferedOnlyToAWriter(t *testing.T) {
	reader := newKeyRig(t, 120, 40, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, searchSetup)
	reader.key("enter", "enter", "m", "n")
	reader.expect("Keep this search of t000", "[no]")
	if strings.Contains(reader.screen(), "yes") {
		t.Errorf("a reader is offered sharing:\n%s", reader.screen())
	}

	writer := newKeyRig(t, 120, 40, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_WRITER}}, searchSetup)
	writer.key("enter", "enter", "m", "n")
	writer.typeText("for-all")
	writer.key("enter", "enter", "right")
	writer.expect("[yes]", "every key with a grant")
	writer.key("enter", "enter")
	writer.expect("saved search for-all kept", "shared with every key")
	got := writer.fake.SavedSearches("t000")
	if len(got) != 1 || !got[0].GetShared() {
		t.Errorf("the server holds %v, want one shared search", got)
	}
}

// TestSavedSearchListRunsAndRemoves guards the saved searches screen: enter
// runs a search under the caller's own key (the request names the saved
// search and carries no level, condition or order) and opens its rows at the
// search's level, with the command that does the same; a condition the server
// withheld is shown as withheld, never as an empty one; and d asks for the
// name, then removes the search, which leaves the list.
func TestSavedSearchListRunsAndRemoves(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, savedSetup)
		r.key("enter", "enter", "m", "o")
		r.expect("Saved searches of t000", "theirs", "study", "dr who", "yes", "withheld")
		described := false
		for _, ln := range r.lines() {
			if strings.Contains(ln, "Description") && strings.Contains(ln, "withheld") {
				described = true
			}
		}
		if !described {
			t.Errorf("the pane shows no description as withheld:\n%s", r.screen())
		}

		r.key("enter")
		r.expect("Saved search theirs of t000: studies", "pat-a", "stu-1", "20260301", "$ nopacs search t000 --saved theirs --count")
		reqs := r.fake.SearchRequests()
		if req := reqs[len(reqs)-1]; req.GetSavedSearch() != "theirs" || req.GetQuery() != "" || req.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_UNSPECIFIED || len(req.GetOrder()) != 0 {
			t.Errorf("the run asked %v, want the saved name alone", req)
		}
		if strings.Contains(r.screen(), "Condition") {
			t.Errorf("a run's rows show a condition:\n%s", r.screen())
		}
		// A saved search is not rebuilt from its rows, and has no condition to export.
		r.key("f")
		r.expect("a saved search runs as it was saved")
		r.key("esc")

		r.key("d")
		r.expect("Remove saved search theirs", "$ nopacs search unsave t000 theirs")
		r.typeText("theirs")
		r.key("enter")
		r.expect("saved search theirs removed", "no saved search yet")
		if n := len(r.fake.SavedSearches("t000")); n != 0 {
			t.Errorf("%d saved searches held after the removal, want none", n)
		}
	})
}

// TestRemovingAStaleSavedSearchIsRefused guards the removal's etag: a saved
// search replaced after the list was read is not removed unseen; the form
// shows the server's refusal and the search stays.
func TestRemovingAStaleSavedSearchIsRefused(t *testing.T) {
	r := newRig(t, 120, 40, savedSetup)
	r.key("enter", "enter", "m", "o")
	r.expect("theirs")
	r.fake.AddSavedSearch("t000", &v1.SavedSearch{Name: "theirs", Level: v1.SearchLevel_SEARCH_LEVEL_STUDY, Etag: "replaced-meanwhile"})
	r.key("d")
	r.typeText("theirs")
	r.key("enter")
	r.expect("Remove saved search theirs", "STALE_ETAG")
	if n := len(r.fake.SavedSearches("t000")); n != 1 {
		t.Errorf("a stale removal left %d saved searches, want the one it refused to remove", n)
	}
}
