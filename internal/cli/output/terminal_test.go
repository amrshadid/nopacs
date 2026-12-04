// SPDX-License-Identifier: Apache-2.0

package output

import (
	"os"
	"testing"
)

// TestDevNullIsNotATerminal guards the choice of who is reading: /dev/null is
// a character device and nobody reads it, so a line written for a person (the
// line after a create) must not go there.
func TestDevNullIsNotATerminal(t *testing.T) {
	f, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Skip("no null device: " + err.Error())
	}
	defer f.Close()
	if IsTerminal(f) {
		t.Errorf("%s is taken for a terminal", os.DevNull)
	}
}
