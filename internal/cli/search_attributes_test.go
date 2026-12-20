// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestSearchAttributes guards "search attributes": the tenant is required;
// the table lists the catalog fields and each attribute with its kind, an
// example, its state (one being filled, and how many series a backfill could
// not read) and what it holds; and the JSON keeps the description, the kind
// and the example the server gave. Each field shows the other names a
// condition may give it (a catalog field's DICOM keyword and tag; an
// attribute's alias with the one level it is named at), in the table and the
// JSON alike.
func TestSearchAttributes(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.fake.SetSearchAttributes(
		&v1.SearchAttribute{Field: "PatientName", Ready: true, Kind: "person name", Example: "Doe^Jane", Multi: true, Description: "The patient's name as archived."},
		&v1.SearchAttribute{Field: "EchoTime", Ready: false, SeriesSkipped: 2, Kind: "number", Example: "2.98", Description: "The time to the echo."},
		&v1.SearchAttribute{Field: "Modality", Ready: true, Kind: "code", Example: "MR", Description: "The modality.",
			Aliases: []string{"ModalitiesInStudy", "(0008,0061)"}, AliasLevel: "study"})
	if res := r.run("search", "attributes"); res.code != 2 {
		t.Errorf("nopacs search attributes without a tenant: %+v, want exit 2", res)
	}
	out := mustOut(r, "search", "attributes", "lab1")
	for _, want := range []string{"FIELD", "ALSO NAMED", "study.date", "patient.label", "PatientName", "person name, several", "Doe^Jane", "The patient's name as archived.",
		"EchoTime", "filling, 2 series skipped", "The time to the echo.", "study.study_uid", "StudyInstanceUID, (0020,000D)", "UID",
		"SeriesInstanceUID, (0020,000E)", "StudyDate, (0008,0020)", "ModalitiesInStudy, (0008,0061) (at level study)"} {
		if !strings.Contains(out, want) {
			t.Errorf("the table lacks %q: %s", want, out)
		}
	}
	res := r.run("search", "attributes", "lab1", "--json")
	if res.code != 0 || !strings.Contains(res.stdout, `"description": "The time to the echo."`) || !strings.Contains(res.stdout, `"example": "Doe^Jane"`) ||
		!strings.Contains(res.stdout, `"catalogFields"`) || !strings.Contains(res.stdout, `"StudyInstanceUID"`) || !strings.Contains(res.stdout, `"aliasLevel": "study"`) {
		t.Errorf("the JSON is %+v", res)
	}
}
