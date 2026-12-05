// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestAdmissionRulesAreSeparate guards the wording of a receiver's callers:
// --allow-aet and --allow-from are two rules joined by "or", so show prints
// each alone, and a command that gives both warns that a title is then
// admitted from any address. The combined form --allow-aet-from warns of
// nothing and reads as one rule.
func TestAdmissionRulesAreSeparate(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "add", "lab1", "main", "--type", "dir", "--root", "fast")

	both := r.run("receiver", "create", "lab1", "a", "--storage", "main", "--port", "11112", "--aet", "A",
		"--allow-aet", "SCANNER", "--allow-from", "127.0.0.1/32")
	if both.code != 0 || !strings.Contains(both.stderr, "separate rules") || !strings.Contains(both.stderr, "--allow-aet-from TITLE@CIDR") {
		t.Errorf("both flags given: no warning naming the combined form: %+v", both)
	}
	if !strings.Contains(both.stdout, "Admits:            SCANNER (any address); any caller from 127.0.0.1/32\n") {
		t.Errorf("show must print each rule alone:\n%s", both.stdout)
	}

	one := r.run("receiver", "create", "lab1", "b", "--storage", "main", "--port", "11113", "--aet", "B",
		"--allow-aet-from", "SCANNER@127.0.0.1/32")
	if one.code != 0 || one.stderr != "" || !strings.Contains(one.stdout, "Admits:            SCANNER from 127.0.0.1/32\n") {
		t.Errorf("the combined form is one rule and warns of nothing: %+v", one)
	}

	set := r.run("receiver", "set", "lab1", "b", "--allow-aet", "SKYRA", "--allow-from", "10.0.0.0/8")
	if set.code != 0 || !strings.Contains(set.stderr, "separate rules") {
		t.Errorf("set with both flags must warn too: %+v", set)
	}

	help := r.run("receiver", "create", "--help")
	if strings.Contains(help.stdout, "--allow-aet PRISMA1 --allow-from 10.20.0.0/24 --enabled") || !strings.Contains(help.stdout, "--allow-aet-from PRISMA1@10.20.0.0/24") {
		t.Errorf("the help example must use the combined form:\n%s", help.stdout)
	}
}
