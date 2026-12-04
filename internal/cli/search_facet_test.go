// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSearchFacetNamesRowsWithoutValue guards the table of a facet: the rows
// the answer counts under the empty value, those without a value of the
// field, are named "(no value)", never shown as a blank cell, while the JSON
// keeps the empty value the server gave.
func TestSearchFacetNamesRowsWithoutValue(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.SetSearchRows(nil, nil, []*v1.Series{{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-01", Modality: "MR"}})
	r.fake.SetSearchCount(3, false, &v1.FacetValue{Value: "", Count: 2}, &v1.FacetValue{Value: "Prisma", Count: 1})
	out := mustOut(r, "search", "lab1", `Modality == "MR"`, "--facet", "ManufacturerModelName")
	if !strings.Contains(out, "(no value)  2") || !strings.Contains(out, "Prisma      1") {
		t.Errorf("the facet's table is %q, want the rows without a value named and counted", out)
	}
	res := r.run("search", "lab1", `Modality == "MR"`, "--facet", "ManufacturerModelName", "--json")
	if res.code != 0 || !strings.Contains(res.stdout, `{"value":"","count":2}`) {
		t.Errorf("the JSON is %+v, want the empty value the server gave", res)
	}
}
