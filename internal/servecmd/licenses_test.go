// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"bytes"
	"testing"

	"github.com/amrshadid/nopacs/internal/notices"
	"github.com/amrshadid/nopacs/internal/servecmd"
)

// TestLicenses guards that the server's licenses command prints the
// compiled-in notices exactly and needs no data directory.
func TestLicenses(t *testing.T) {
	var out, errOut bytes.Buffer
	code := servecmd.Run(t.Context(), []string{"licenses"}, servecmd.Env{Stdout: &out, Stderr: &errOut})
	if code != 0 || errOut.Len() != 0 || out.String() != notices.Text() {
		t.Errorf("licenses: code %d, stderr %q, %d bytes printed, %d embedded", code, errOut.String(), out.Len(), len(notices.Text()))
	}
}
