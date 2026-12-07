// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// addCondition walks the steps of one condition on the attribute under the
// cursor: choose how to match with the right key presses, type the value, and
// confirm on the last field.
func addCondition(r *rig, rights int, value string) {
	r.t.Helper()
	r.key("enter")
	for range rights {
		r.key("right")
	}
	r.key("tab")
	r.typeText(value)
	if strings.Contains(r.screen(), "Pick a value for value") {
		// The value is picked from the archive's own: enter takes the one
		// the typed text narrowed the list to, and the next enter sends.
		r.key("enter", "enter")
		return
	}
	r.key("enter", "enter")
}

// TestSearchIsBuiltInSteps guards the guided search: each attribute says what it
// means and gives an example; a condition is built from the attribute, how to
// match and a value, and is shown in words and as the command that runs it
// before anything is sent; the run counts the rows and the screen keeps the
// count; a level change and a condition that reaches across levels are written
// the way the condition language takes them.
func TestSearchIsBuiltInSteps(t *testing.T) {
	r := newRig(t, 100, 30, searchSetup)
	r.key("enter", "enter", "m")
	r.expect("Search attributes of t000", "MEANING", "EXAMPLE", "kind of series, such as MR, CT or PT", "study.date",
		"Looking for series: every one, no condition yet", "Matches: not counted yet", "$ nopacs search t000 --count")
	// Step 1: the attribute under the cursor; step 2 and 3: how, and the value.
	r.key("enter")
	r.expect("Add a condition on Modality", "kind of series", "Example: Modality is MR", "Match", "is exactly", "starts with", "Value", "ignores case and accents")
	// The values the archive holds are read first and offered for the value;
	// nothing but that read, with no condition, was asked of the server.
	if reqs := r.fake.SearchRequests(); len(reqs) != 1 || reqs[0].GetFacet() != "Modality" || reqs[0].GetQuery() != "" {
		t.Fatalf("the form read the values with %v", reqs)
	}
	r.key("tab")
	r.expect("enter picks one of the values the archive holds")
	r.key("enter")
	r.expect("Pick a value", "MR", "CT")
	r.key("esc", "esc")
	addCondition(r, 0, "MR")
	r.expect(`Looking for series where Modality is "MR"`, `$ nopacs search t000 'Modality = "MR"' --count`, "condition added")
	r.refuse("Search of t000")
	if len(r.fake.SearchRequests()) != 2 {
		t.Fatalf("a search was sent before the person ran it: %v", r.fake.SearchRequests())
	}
	// A refused value is said on the form and nothing is added.
	r.key("enter", "right", "right", "right", "right")
	r.key("tab")
	r.typeText("ab")
	r.key("enter", "enter")
	r.expect(`"contains" needs at least 3 characters`)
	r.key("esc")
	// The level and a condition of another level.
	r.key("l")
	r.expect(`Looking for studies where Modality is "MR" (in one of its series)`, `'has series (Modality = "MR")' --level study --count`)
	r.key("l")
	r.expect("patients where", `has study (has series (Modality = "MR"))`)
	r.key("l")
	// An instance's series condition is reached up from the instance.
	r.expect(`instances where Modality is "MR" (of its series)`, `'has series (Modality = "MR")' --level instance --count`)
	r.key("l")
	// Run: the request is the one the command sends, and the count is kept.
	r.key("r")
	reqs := r.fake.SearchRequests()
	if q := reqs[len(reqs)-1]; q.GetQuery() != `Modality = "MR"` || !q.GetCount() || q.GetLevel() != v1.SearchLevel_SEARCH_LEVEL_SERIES {
		t.Fatalf("the search asked: %v", q)
	}
	r.expect("Search of t000: series", "105 rows match")
	r.key("esc")
	r.expect("Matches: 105 series")
	// Remove the last condition, then take a ready example.
	r.key("x")
	r.expect("no condition yet")
	r.key("w")
	r.expect("Search examples", "MR series", "Studies that hold a CT series", "Patients that have a PET series")
	r.key("down", "down", "down", "enter")
	r.expect(`studies where Modality is "CT" (in one of its series)`, "example taken")
}

// TestSearchConditionValuesAreChecked guards the value of a condition: a number,
// a date and a list are written the way the condition language reads them, and a
// value that is not of the attribute's kind is refused on the form with the form
// to write instead.
func TestSearchConditionValuesAreChecked(t *testing.T) {
	cases := []struct {
		kind, in, want, bad string
	}{
		{"text", "MR", `"MR"`, ""},
		{"text", `a"b`, "", "double quote"},
		{"number", "1.5", "1.5", ""},
		{"number", "thin", "", "is not a number"},
		{"date", "20240131", "2024-01-31", ""},
		{"date", "2024-02-30", "", "is not a date"},
		{"text", "  ", "", "type a value"},
	}
	for _, tc := range cases {
		got, err := valueFor(tc.kind, tc.in)
		if tc.bad == "" && (err != nil || got != tc.want) {
			t.Errorf("valueFor(%q, %q) = %q, %v; want %q", tc.kind, tc.in, got, err, tc.want)
		}
		if tc.bad != "" && (err == nil || !strings.Contains(err.Error(), tc.bad)) {
			t.Errorf("valueFor(%q, %q) = %q, %v; want an error holding %q", tc.kind, tc.in, got, err, tc.bad)
		}
	}
	b := searchBuild{level: v1.SearchLevel_SEARCH_LEVEL_STUDY, conds: []searchCond{
		{"study.date", opsFor("date")[3], []string{"2024-01-01", "2024-12-31"}, 0},
		{"Modality", opsFor("text")[5], []string{`"MR"`, `"CT"`}, 0},
		{"SliceThickness", opsFor("number")[4], []string{"1.5"}, 0},
	}}
	want := `study.date between 2024-01-01 and 2024-12-31 and has series (Modality in ("MR", "CT") and SliceThickness < 1.5)`
	if got := b.queryText(); got != want {
		t.Errorf("queryText = %q, want %q", got, want)
	}
}
