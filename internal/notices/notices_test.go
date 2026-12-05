// SPDX-License-Identifier: Apache-2.0

package notices_test

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/notices"
)

// TestTextNamesWhatIsLinked guards that the embedded text carries Go's own
// license and go-dicom with the notices it ships (GDCM and pydicom), the
// parts a binary cannot be distributed without.
func TestTextNamesWhatIsLinked(t *testing.T) {
	text := notices.Text()
	for _, want := range []string{
		"Module: Go standard library and runtime",
		"The Go Authors",
		"Module: github.com/amrshadid/go-dicom",
		"GDCM (Grassroots DICOM)",
		"pydicom",
		"Module: modernc.org/sqlite",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("notices do not contain %q", want)
		}
	}
}
