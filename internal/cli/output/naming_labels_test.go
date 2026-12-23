// SPDX-License-Identifier: Apache-2.0

package output

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestIdentifyingPlaceholdersReadsARuleAsTheServerDoes guards the one
// conversion of a naming rule that the command line and the program share:
// an import receiver's rule is read with the parts its path pattern gives, so
// a part of the path is not an identifying attribute; a rule using a part the
// import does not give, or an unknown preset, is unreadable here and says why;
// and a receiver that de-identifies, or has no rule, has nothing to warn of.
func TestIdentifyingPlaceholdersReadsARuleAsTheServerDoes(t *testing.T) {
	im := &v1.ImportReceiver{PathPattern: `^(?P<project>[^/]+)/(?P<patient>[^/]+)/.+$`}
	rule := &v1.NamingRule{Patient: "{patient}", Study: "{PatientName}", Series: "{#SeriesInstanceUID}"}
	names, err := IdentifyingPlaceholders(rule, im)
	if err != nil || !slices.Equal(names, []string{"PatientName"}) {
		t.Fatalf("names %v, err %v", names, err)
	}
	if _, err := IdentifyingPlaceholders(&v1.NamingRule{Patient: "{batch}", Study: "s", Series: "x"}, im); err == nil || !strings.Contains(err.Error(), "batch") {
		t.Errorf("a part the import does not give: %v", err)
	}
	if _, err := IdentifyingPlaceholders(&v1.NamingRule{Preset: "no-such-preset"}, nil); err == nil {
		t.Errorf("an unknown preset was read")
	}
	asReceived := &v1.Receiver{Naming: rule, Type: &v1.Receiver_Importer{Importer: im}}
	if w := IdentifyingWords(asReceived); !strings.HasPrefix(w, "labels hold PatientName as received") {
		t.Errorf("words %q", w)
	}
	asReceived.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "p", Version: 1}}
	if w := IdentifyingWords(asReceived); w != "" {
		t.Errorf("a receiver that de-identifies was warned of: %q", w)
	}
	if w := IdentifyingWords(&v1.Receiver{}); w != "" {
		t.Errorf("a receiver with no rule was warned of: %q", w)
	}
}
