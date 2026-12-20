// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/notices"
)

// TestLicenses guards that the licenses command prints the compiled-in
// notices exactly, with no server and no environment, and takes no argument.
func TestLicenses(t *testing.T) {
	res := runWith(nil, "licenses")
	if res.code != 0 || res.stderr != "" || res.stdout != notices.Text() {
		t.Errorf("licenses: code %d, stderr %q, %d bytes printed, %d embedded", res.code, res.stderr, len(res.stdout), len(notices.Text()))
	}
	if !strings.Contains(res.stdout, "Module: github.com/amrshadid/go-dicom") {
		t.Errorf("licenses does not name go-dicom")
	}
	var doc struct {
		SchemaVersion int    `json:"schemaVersion"`
		Text          string `json:"text"`
	}
	js := runWith(nil, "licenses", "--json")
	if err := json.Unmarshal([]byte(js.stdout), &doc); err != nil || doc.SchemaVersion == 0 || doc.Text != notices.Text() {
		t.Errorf("licenses --json: code %d, %v, version %d, %d bytes of text", js.code, err, doc.SchemaVersion, len(doc.Text))
	}
	if extra := runWith(nil, "licenses", "now"); extra.code == 0 {
		t.Errorf("licenses took an argument: %+v", extra)
	}
}
