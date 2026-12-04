// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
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
	if extra := runWith(nil, "licenses", "now"); extra.code == 0 {
		t.Errorf("licenses took an argument: %+v", extra)
	}
}
