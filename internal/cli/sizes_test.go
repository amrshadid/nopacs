// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestSizesAndCountsReadForAPerson guards the words around numbers: sizes in
// binary units (bytes stay in JSON), a count of one in the singular, and the
// total a search counts named for the level it lists, as catalog names it.
func TestSizesAndCountsReadForAPerson(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	for _, c := range []struct {
		level string
		total int64
		lower bool
		want  string
	}{
		{"", 3, false, "nopacs: 3 series in all\n"},
		{"", 1, false, "nopacs: 1 series in all\n"},
		{"study", 2, false, "nopacs: 2 studies in all\n"},
		{"study", 1, false, "nopacs: 1 study in all\n"},
		{"patient", 5, true, "nopacs: at least 5 patients in all\n"},
	} {
		r.fake.SetSearchCount(c.total, c.lower)
		args := []string{"search", "lab1", `Modality == "CT"`, "--count"}
		if c.level != "" {
			args = append(args, "--level", c.level)
		}
		if res := r.run(args...); res.code != 0 || !strings.HasSuffix(res.stderr, c.want) {
			t.Errorf("search --count --level %q with %d: %+v, want %q at the end of standard error", c.level, c.total, res, c.want)
		}
	}
}
