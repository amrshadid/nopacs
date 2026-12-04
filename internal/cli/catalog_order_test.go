// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestCatalogOrderFollowsTheFilters guards the order a catalog list asks for:
// it is set from the filter given, so a label prefix or a study date range
// needs no --order; each noun's --order lists only the orders it serves; and
// a filter with an order of its own that clashes with --order or with another
// filter is refused naming the flag to give.
func TestCatalogOrderFollowsTheFilters(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)

	if got := r.run("catalog", "patients", "lab1", "--label-prefix", "pat-a", "--json"); got.code != 0 || !strings.Contains(got.stdout, `"pat-a"`) {
		t.Errorf("a label prefix alone must choose the label order: %+v", got)
	}
	if got := r.run("catalog", "studies", "lab1", "--study-date-from", "20240110", "--study-date-to", "20240215", "--json"); got.code != 0 || !strings.Contains(got.stdout, `"stu-1"`) {
		t.Errorf("a study date range alone must choose the study-date order: %+v", got)
	}
	if got := r.run("catalog", "series", "lab1", "--description-prefix", "t", "--json"); got.code != 0 || !strings.Contains(got.stdout, `"ser-1"`) {
		t.Errorf("a description prefix alone must choose the series-description order: %+v", got)
	}

	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"catalog", "patients", "lab1", "--order", "study-date"}, "--order \"study-date\" is not one of: newest, label"},
		{[]string{"catalog", "studies", "lab1", "--order", "series-description"}, "is not one of: newest, label, study-date"},
		{[]string{"catalog", "series", "lab1", "--order", "study-date"}, "is not one of: newest, label, series-description"},
		{[]string{"catalog", "studies", "lab1", "--order", "newest", "--study-date-from", "20240110"}, "--study-date-from is served in the study-date order only: give --order study-date, not --order newest"},
		{[]string{"catalog", "patients", "lab1", "--order", "newest", "--label-prefix", "pat"}, "--label-prefix is served in the label order only: give --order label"},
		{[]string{"catalog", "studies", "lab1", "--label-prefix", "pat", "--modality", "MR"}, "--modality (the newest order) and --label-prefix (the label order) cannot be given together"},
	} {
		if got := r.run(c.args...); got.code != 2 || !strings.Contains(got.stderr, c.want) {
			t.Errorf("%v: exit %d, standard error %q, want %q", c.args, got.code, got.stderr, c.want)
		}
	}
}
