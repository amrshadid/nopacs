// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestNotFoundNamesTheValueAndItsKind guards the line of a missing thing: the
// server's sentence says only the kind, so the command line quotes the value
// that was typed and says which kind it was (a tenant or a key, a storage or
// a receiver), for a person who typed several names and for a script that ran
// a loop.
func TestNotFoundNamesTheValueAndItsKind(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"tenant", "show", "nolab"}, `tenant show: no tenant named "nolab"`},
		{[]string{"catalog", "studies", "nolab"}, `catalog studies: no tenant named "nolab"`},
		{[]string{"storage", "show", "lab1", "nostor"}, `storage show: no storage named "nostor" in tenant "lab1"`},
		{[]string{"receiver", "show", "lab1", "norec"}, `receiver show: no receiver named "norec" in tenant "lab1"`},
		{[]string{"job", "show", "lab1", "job_x"}, `job show: no job with id "job_x" in tenant "lab1"`},
		{[]string{"key", "show", "nokey"}, `key show: no key with id "nokey"`},
		{[]string{"series", "show", "lab1", "pat-z/stu-1/ser-1"}, `series show: no series "pat-z/stu-1/ser-1" in tenant "lab1"`},
	} {
		got := r.run(c.args...)
		if got.code != 4 || !strings.Contains(got.stderr, c.want) {
			t.Errorf("%v: exit %d, standard error %q, want %q", c.args, got.code, got.stderr, c.want)
		}
	}
	doc := r.run("tenant", "show", "nolab", "--json")
	if !strings.Contains(doc.stderr, `no tenant named \"nolab\"`) {
		t.Errorf("the JSON error must carry the same message: %q", doc.stderr)
	}
}
