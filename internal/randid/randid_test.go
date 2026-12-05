// SPDX-License-Identifier: Apache-2.0

package randid

import (
	"strings"
	"testing"
)

// TestIDForms guards the length and alphabet of each form, which the stores,
// the paths of the receiving area and the contract's id fields check, and
// that two ids made one after the other differ.
func TestIDForms(t *testing.T) {
	for _, c := range []struct {
		name     string
		make     func() string
		length   int
		alphabet string
	}{
		{"ID", ID, 26, Alphabet},
		{"Base32(10)", func() string { return Base32(10) }, 16, Alphabet},
		{"Base32(16)", func() string { return Base32(16) }, 26, Alphabet},
		{"Hex(4)", func() string { return Hex(4) }, 8, "0123456789abcdef"},
		{"Hex(16)", func() string { return Hex(16) }, 32, "0123456789abcdef"},
	} {
		a, b := c.make(), c.make()
		if len(a) != c.length || strings.Trim(a, c.alphabet) != "" {
			t.Errorf("%s = %q, want %d characters of %q", c.name, a, c.length, c.alphabet)
		}
		if a == b {
			t.Errorf("%s made %q twice", c.name, a)
		}
	}
}
