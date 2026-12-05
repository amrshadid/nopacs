// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestEmptyListsSayNone guards the answer of a list that holds nothing: a
// sentence that says so, never a bare header a person must read as "none".
func TestEmptyListsSayNone(t *testing.T) {
	r := newArchiveRig(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"catalog", "series", "lab1"}, "no series match\n"},
		{[]string{"catalog", "studies", "lab1"}, "no studies match\n"},
		{[]string{"catalog", "patients", "lab1"}, "no patients match\n"},
		{[]string{"search", "lab1", `Modality == "MR"`}, "no series match\n"},
		{[]string{"retention", "due", "lab1"}, "no studies are due\n"},
		{[]string{"quarantine", "list", "lab1"}, "no files are quarantined\n"},
		{[]string{"sender", "list", "lab1"}, "no senders found\n"},
	} {
		got := r.run(c.args...)
		if got.code != 0 || !strings.HasPrefix(got.stdout, c.want) || strings.Contains(got.stdout, "NAME") && !strings.Contains(c.want, "NAME") {
			t.Errorf("%v: exit %d, standard output %q, want %q", c.args, got.code, got.stdout, c.want)
		}
	}
	if got := r.run("sender", "list", "lab1", "--json"); !strings.Contains(got.stdout, `"senders": []`) && !strings.Contains(got.stdout, `"senders":[]`) {
		t.Errorf("JSON stays the document: %q", got.stdout)
	}
}
