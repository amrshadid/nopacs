// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"strings"
	"testing"
)

// TestARefusalOfTheServerNamesTheCommandsFlag guards the words a person
// reads when the server refuses a field of a create: the command line names
// the flag that sets it, as the person typed it, never the field's path in
// the request, which no command takes.
func TestARefusalOfTheServerNamesTheCommandsFlag(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process")
	}
	s := newSTOWSite(t, 1<<20)
	code, out, errOut := nopacs(t.Context(), s.dataDir, "storage", "create", s.tenant, "second", "--type", "dir", "--root", "no-such-root", "--path", "second")
	text := out + errOut
	if code == 0 || !strings.Contains(text, "--root") || strings.Contains(text, "directory.root") {
		t.Errorf("a storage create on a root the server does not know: exit %d, said %q; want a refusal naming --root and no field path", code, text)
	}
}
