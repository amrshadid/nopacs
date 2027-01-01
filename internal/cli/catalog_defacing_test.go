// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestListsSeriesWithoutDefacingRecord guards how a person and an assistant
// find the series nothing says were judged for removing the face: "catalog
// series --no-defacing-record" and list_series' without_defacing_record ask
// the server for them, so a series left alone with its reason recorded is
// not among them, though the plain list shows it.
func TestListsSeriesWithoutDefacingRecord(t *testing.T) {
	r := maskedRig(t)
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "judged", Modality: "CT",
		Defacing: &v1.Defacing{Reason: "not_a_head", Method: "test"}})
	r.fake.AddSeries("lab1", &v1.Series{PatientLabel: "pat-01", StudyLabel: "stu-01", Label: "never", Modality: "CT"})

	all := r.must("catalog", "series", "lab1", "--modality", "CT").stdout
	if !strings.Contains(all, "judged") || !strings.Contains(all, "never") || !strings.Contains(all, "no (not_a_head)") {
		t.Fatalf("the plain list:\n%s", all)
	}
	got := r.must("catalog", "series", "lab1", "--no-defacing-record").stdout
	if strings.Contains(got, "judged") || !strings.Contains(got, "never") {
		t.Errorf("--no-defacing-record lists:\n%s", got)
	}
	if bad := r.run("catalog", "series", "lab1", "--no-defacing-record", "--order", "label"); bad.code == 0 {
		t.Errorf("--no-defacing-record was taken in the label order:\n%s", bad.stdout)
	}

	m := startMCP(t, r.env)
	text, isErr := m.tool("list_series", `{"tenant":"lab1","without_defacing_record":true}`)
	if isErr || strings.Contains(text, "judged") || !strings.Contains(text, `"label":"never"`) {
		t.Errorf("list_series without_defacing_record: error %v, %s", isErr, text)
	}
}
