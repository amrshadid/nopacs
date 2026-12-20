// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestReceiverDefaceFlag guards --deface on receiver update: each word sets
// the receiver's mode and receiver show says it, follow returns to the
// tenant's setting, and a word that is no mode is refused. Without the flag
// no command sets a receiver's defacing.
func TestReceiverDefaceFlag(t *testing.T) {
	r := newArchiveRig(t)
	if show := r.run("receiver", "show", "lab1", "scanner1"); strings.Contains(show.stdout, "Defacing") {
		t.Errorf("receiver show of a receiver that follows its tenant names defacing:\n%s", show.stdout)
	}
	for _, c := range []struct{ word, want string }{
		{"required", "required"}, {"on", "on"}, {"off", "off"}, {"follow", ""},
	} {
		r.must("receiver", "update", "lab1", "scanner1", "--deface", c.word)
		if show := r.run("receiver", "show", "lab1", "scanner1"); field(show.stdout, "Defacing") != c.want {
			t.Errorf("after --deface %s, receiver show:\n%s", c.word, show.stdout)
		}
	}
	bad := r.run("receiver", "update", "lab1", "scanner1", "--deface", "always")
	if bad.code == 0 || !strings.Contains(bad.stderr, "not follow, off, on or required") {
		t.Errorf("--deface always: exit %d\n%s", bad.code, bad.stderr)
	}
}
