// SPDX-License-Identifier: Apache-2.0

package version

import (
	"math/big"
	"strings"
	"testing"
)

// TestImplementationVersionName guards the name a DICOM peer is told
// (PS3.7 D.3.3.2): "NOPACS-" and the release, a pseudo-version reduced to
// its release part, a build with no release named DEV, never past 16
// characters, and only characters of the default repertoire.
func TestImplementationVersionName(t *testing.T) {
	cases := map[string]string{
		"v1.2.3": "NOPACS-1.2.3",
		"v0.0.0-20261117120000-0123456789ab+dirty": "NOPACS-0.0.0",
		"v1.0.0-rc.1":     "NOPACS-1.0.0",
		"unknown":         "NOPACS-DEV",
		"":                "NOPACS-DEV",
		"(devel)":         "NOPACS-DEV",
		"v123.456.789012": "NOPACS-123.456.7",
	}
	for in, want := range cases {
		got := implementationVersionName(in)
		if got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
		if len(got) > 16 || strings.ContainsFunc(got, func(r rune) bool { return r < 0x20 || r > 0x7e || r == '\\' }) {
			t.Errorf("%q: %q is not a valid implementation version name", in, got)
		}
	}
	if got := ImplementationVersionName(); !strings.HasPrefix(got, "NOPACS-") || len(got) > 16 {
		t.Errorf("this build's name %q", got)
	}
}

// TestImplementationClassUID guards the class UID's form: under 2.25 (PS3.5
// B.2), a 128-bit value in decimal without a leading zero, and at most 64
// characters (PS3.5 9.1).
func TestImplementationClassUID(t *testing.T) {
	rest, ok := strings.CutPrefix(ImplementationClassUID, "2.25.")
	if !ok || len(ImplementationClassUID) > 64 || rest == "" || rest[0] == '0' {
		t.Fatalf("%q is not a UID under 2.25", ImplementationClassUID)
	}
	n, ok := new(big.Int).SetString(rest, 10)
	if !ok || n.BitLen() > 128 {
		t.Errorf("%q does not end in a 128-bit value", ImplementationClassUID)
	}
}
