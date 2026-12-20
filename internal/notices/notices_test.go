// SPDX-License-Identifier: Apache-2.0

package notices_test

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/deface"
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

// TestTextCarriesTheTemplateNotice guards the notice of the head template
// the server's defacing compiles in: its permission holds only while the
// notice travels with every copy, so the licenses the binaries print carry
// it word for word, as the template ships it. Without it the template
// would be distributed against its terms.
func TestTextCarriesTheTemplateNotice(t *testing.T) {
	// Trailing spaces of a line are not words of the notice (the template
	// ships one after its last word), nor is a carriage return a Windows
	// checkout adds to the line ends of an embedded text file.
	trim := func(s string) string {
		lines := strings.Split(s, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimRight(l, " \r")
		}
		return strings.Join(lines, "\n")
	}
	if !strings.Contains(trim(notices.Text()), trim(deface.TemplateNotice)) {
		t.Fatal("the notices do not carry the head template's notice as it ships")
	}
	if !strings.Contains(notices.Text(), "Module: github.com/amrshadid/go-dicom") {
		t.Fatal("the generated notices are no longer in the text")
	}
}
