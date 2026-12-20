// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestTyposGetDidYouMean guards the answer to a misspelled command, verb or
// flag: the usage error names the nearest word (within two edits), and says
// nothing of the kind when nothing is near.
func TestTyposGetDidYouMean(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"tenat", "list"}, `unknown command "tenat" for "nopacs"; did you mean tenant?`},
		{[]string{"tenant", "lst"}, `unknown command "lst" for "nopacs tenant"; did you mean list?`},
		{[]string{"storage", "shw", "lab1", "main"}, `did you mean show or`},
		{[]string{"completion", "zhs"}, `unknown command "zhs" for "nopacs completion"; did you mean zsh?`},
		{[]string{"tenant", "list", "--josn"}, `unknown flag: --josn; did you mean --json?`},
	} {
		res := r.run(c.args...)
		if res.code != 2 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: exit %d, standard error %q, want %q", c.args, res.code, res.stderr, c.want)
		}
	}
	res := r.run("zzzzzz")
	if res.code != 2 || strings.Contains(res.stderr, "did you mean") {
		t.Errorf("a word near nothing: %+v", res)
	}
}
