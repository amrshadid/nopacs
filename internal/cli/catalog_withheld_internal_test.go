// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"io"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// TestCatalogCountsWithheldAreSaidSo guards the catalog's rows whose counts
// the server withheld from a key that reads only de-identified data
// (counts_withheld, cleared to 0): "series show"'s instances and size, and
// the series and studies tables under a study and a patient, say withheld,
// never 0 instances, 0 series or "0 B", which would tell the key the row is
// empty; a row with its counts shows them.
func TestCatalogCountsWithheldAreSaidSo(t *testing.T) {
	a := &app{env: Env{Stdout: io.Discard, Getenv: func(string) string { return "" }}}
	lines := map[string]string{}
	for _, p := range a.seriesDetails(&v1.Series{Label: "ser-1", ValuesWithheld: true, CountsWithheld: true}) {
		lines[p.Label] = p.Value
	}
	if lines["Instances"] != output.Withheld || lines["Size"] != output.Withheld {
		t.Errorf("series show of a withheld series: Instances %q, Size %q, want withheld", lines["Instances"], lines["Size"])
	}
	for _, p := range a.seriesDetails(&v1.Series{Label: "ser-2", InstanceCount: 3, SizeBytes: 2048}) {
		lines[p.Label] = p.Value
	}
	if lines["Instances"] != "3" || lines["Size"] != "2.0 KiB" {
		t.Errorf("series show of a counted series: Instances %q, Size %q", lines["Instances"], lines["Size"])
	}

	var w bytes.Buffer
	if err := a.seriesTable(&w, "lab1", "pat-1", "stu-1", []*v1.Series{{Label: "ser-1", ValuesWithheld: true, CountsWithheld: true}}, false); err != nil {
		t.Fatal(err)
	}
	if err := a.studiesTable(&w, "lab1", "pat-1", []*v1.Study{{Label: "stu-1", ValuesWithheld: true, CountsWithheld: true}}, false); err != nil {
		t.Fatal(err)
	}
	out := w.String()
	if strings.Contains(out, " 0 ") || strings.Contains(out, "0 B") || strings.Count(out, output.Withheld) < 8 {
		t.Errorf("the tables of withheld rows show a count:\n%s", out)
	}
}
