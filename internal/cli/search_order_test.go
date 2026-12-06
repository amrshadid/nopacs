// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"net/http"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSearchOrderFlag guards --order on search: each comma-separated entry
// reaches the server as a field and a direction, a tag's comma kept inside
// its parentheses and asc or desc read in either case; an entry with no
// field, or with more than a field and a direction, is refused before any
// request; and "search attributes" marks each field SORTABLE with its level.
func TestSearchOrderFlag(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.SetSearchRows(nil, nil, []*v1.Series{{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "ser-01", Modality: "MR"}})
	mustOut(r, "search", "lab1", "--order", "SeriesDescription DESC, (0020,0011), Modality asc")
	reqs := r.fake.SearchRequests()
	if len(reqs) == 0 {
		t.Fatal("no search reached the server")
	}
	var got []string
	for _, o := range reqs[len(reqs)-1].GetOrder() {
		got = append(got, o.GetField()+map[bool]string{true: " desc", false: ""}[o.GetDescending()])
	}
	if strings.Join(got, "|") != "SeriesDescription desc|(0020,0011)|Modality" {
		t.Errorf("the order sent is %q, want SeriesDescription desc, (0020,0011), Modality", got)
	}
	for _, bad := range []string{"study.date,", "study.date sideways up", ", Modality"} {
		before := len(r.fake.SearchRequests())
		if res := r.run("search", "lab1", "--order", bad); res.code == 0 || !strings.Contains(res.stderr, "--order") {
			t.Errorf("--order %q: exit %d, stderr %q; want a refusal naming --order", bad, res.code, res.stderr)
		}
		if len(r.fake.SearchRequests()) != before {
			t.Errorf("--order %q reached the server", bad)
		}
	}
	r.fake.SetSearchAttributes(
		&v1.SearchAttribute{Field: "ImageType", Ready: true, Kind: "code", Multi: true},
		&v1.SearchAttribute{Field: "SeriesNumber", Ready: true, Kind: "number", Sortable: true})
	out := mustOut(r, "search", "attributes", "lab1")
	for _, want := range []string{"SORTABLE", "yes (series)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the table lacks %q: %s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "ImageType") && !strings.Contains(line, " no ") {
			t.Errorf("the multi-valued ImageType is not marked unsortable: %q", line)
		}
	}
}

// TestExportOrderFlag guards --order on search export: it reaches the route
// as the order parameter, written as the server reads it.
func TestExportOrderFlag(t *testing.T) {
	var got string
	h := wholeExport("patient\r\npat-1\r\n", "1")
	r := exportRig(t, func(w http.ResponseWriter, req *http.Request) {
		got = req.URL.Query().Get("order")
		h(w, req)
	})
	if res := r.run("search", "export", "lab1", "--level", "study", "--order", "study.date DESC,calling_ae"); res.code != 0 {
		t.Fatalf("exit %d: %s", res.code, res.stderr)
	}
	if got != "study.date desc, calling_ae" {
		t.Errorf("the order parameter is %q, want %q", got, "study.date desc, calling_ae")
	}
}
