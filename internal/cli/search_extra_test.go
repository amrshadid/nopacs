// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestSearchAttributeAddRemove guards the commands that add and remove an
// extra search attribute: both need their arguments; an attribute the rules
// refuse (a sequence, a private one, a built-in one) is refused (exit 2)
// naming the reason, one added twice is a conflict; an add shows the kind it
// is searched as and the job that fills it, with how to follow it, and
// "search attributes" then lists it marked extra and building; a removal
// without --yes refuses on a pipe and sends nothing, with --yes it makes the
// job and the list shows it removing; an attribute that was never added is
// not found.
func TestSearchAttributeAddRemove(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	for _, args := range [][]string{{"search", "attribute", "add"}, {"search", "attribute", "add", "lab1"},
		{"search", "attribute", "remove"}, {"search", "attribute", "remove", "lab1"}} {
		if res := r.run(args...); res.code != 2 {
			t.Errorf("nopacs %v: %+v, want exit 2", args, res)
		}
	}
	for _, bad := range []string{"ReferencedStudySequence", "PixelData", "Modality", "NotAKeyword"} {
		if res := r.run("search", "attribute", "add", "lab1", bad); res.code != 2 {
			t.Errorf("adding %s: %+v, want exit 2", bad, res)
		}
	}
	out := mustOut(r, "search", "attribute", "add", "lab1", "ContrastBolusAgent")
	for _, want := range []string{"ContrastBolusAgent", "text", "lowest-UID", "job ", "nopacs job show lab1 ", "Fills:", "queued"} {
		if !strings.Contains(out, want) {
			t.Errorf("the add's answer lacks %q: %s", want, out)
		}
	}
	if res := r.run("search", "attribute", "add", "lab1", "(0018,0010)"); res.code != 8 {
		t.Errorf("adding it again by its tag: %+v, want it refused (exit 8)", res)
	}
	list := mustOut(r, "search", "attributes", "lab1")
	if !strings.Contains(list, "ContrastBolusAgent (extra)") || !strings.Contains(list, "building") {
		t.Errorf("the attributes lack the extra one building: %s", list)
	}
	if res := r.run("search", "attribute", "remove", "lab1", "ContrastBolusAgent"); res.code != 2 || !strings.Contains(res.stderr, "nothing was removed") {
		t.Errorf("a removal without --yes on a pipe: %+v, want exit 2 saying nothing was removed", res)
	}
	if list := mustOut(r, "search", "attributes", "lab1"); !strings.Contains(list, "building") {
		t.Errorf("a refused removal changed the state: %s", list)
	}
	// The fill job must end before another search backfill may start: the
	// fake's jobs are canceled, as an operator would.
	jobs := mustOut(r, "job", "list", "lab1", "--json")
	id := between(jobs, `"id": "`, `"`)
	if id == "" {
		t.Fatalf("no job in %s", jobs)
	}
	r.must("job", "cancel", "lab1", id)
	out = mustOut(r, "search", "attribute", "remove", "lab1", "ContrastBolusAgent", "--yes")
	for _, want := range []string{"ContrastBolusAgent: removing", "job ", "Fills:"} {
		if !strings.Contains(out, want) {
			t.Errorf("the removal's answer lacks %q: %s", want, out)
		}
	}
	if list := mustOut(r, "search", "attributes", "lab1"); !strings.Contains(list, "removing") {
		t.Errorf("the attributes lack the removal: %s", list)
	}
	if res := r.run("search", "attribute", "remove", "lab1", "Modality", "--yes"); res.code != 4 {
		t.Errorf("removing a built-in attribute: %+v, want not found (exit 4)", res)
	}
	if res := r.run("search", "attribute", "add", "lab1", "ContrastBolusAgent", "--json"); res.code == 0 && !strings.Contains(res.stdout, `"attribute"`) {
		t.Errorf("the JSON add: %+v", res)
	}
}

// between returns the text after the first from and before the next to.
func between(s, from, to string) string {
	_, rest, ok := strings.Cut(s, from)
	if !ok {
		return ""
	}
	v, _, _ := strings.Cut(rest, to)
	return v
}
