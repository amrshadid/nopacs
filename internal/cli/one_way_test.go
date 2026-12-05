// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestOneWayForEachThing guards the single spelling of what several commands
// ask alike: a study is the path <patient>/<study> in a catalog list as
// everywhere; a key is an argument of grant list; the installation is
// --installation beside --tenant, and an empty --tenant is refused naming
// it; a date is 2026-12-01, with DICOM's 20261201 also read by a DICOM date
// filter; the time bounds of a download are --since and --until; a profile
// is shown with show; and the agent guide says what the four flags that show
// first each ask.
func TestOneWayForEachThing(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)

	byPath := r.run("catalog", "series", "lab1", "pat-a/stu-1", "--json")
	byArgs := r.run("catalog", "series", "lab1", "pat-a", "stu-1", "--json")
	if byPath.code != 0 || byPath.stdout != byArgs.stdout || !strings.Contains(byPath.stdout, `"ser-2"`) || strings.Contains(byPath.stdout, `"stu-2"`) {
		t.Errorf("a study by path must list its series only:\n%s\nargs:\n%s", byPath.stdout, byArgs.stdout)
	}
	if got := r.run("catalog", "series", "lab1", "pat-a/"); got.code != 2 || !strings.Contains(got.stderr, "is not <patient> or <patient>/<study>") {
		t.Errorf("a path with no study: %+v", got)
	}

	if got := r.run("grant", "list", "k1", "--installation"); got.code != 2 || !strings.Contains(got.stderr, "give one of a key's id, --tenant and --installation") {
		t.Errorf("a key and a scope: %+v", got)
	}

	for _, args := range [][]string{{"setting", "list"}, {"audit", "list"}, {"audit", "verify"}} {
		got := r.run(append(args, "--tenant", "")...)
		if got.code != 2 || !strings.Contains(got.stderr, "--tenant needs a tenant's name; for the installation itself give --installation") {
			t.Errorf("%v --tenant \"\": %+v", args, got)
		}
		if got := r.run(append(args, "--installation")...); got.code != 0 {
			t.Errorf("%v --installation: %+v", args, got)
		}
		if got := r.run(append(args, "--installation", "--tenant", "lab1")...); got.code != 2 {
			t.Errorf("%v with both scopes: %+v", args, got)
		}
	}

	iso := r.run("catalog", "studies", "lab1", "--study-date-from", "2024-01-10", "--study-date-to", "2024-02-15", "--json")
	dicom := r.run("catalog", "studies", "lab1", "--study-date-from", "20240110", "--study-date-to", "20240215", "--json")
	if iso.code != 0 || iso.stdout != dicom.stdout || !strings.Contains(iso.stdout, `"stu-1"`) {
		t.Errorf("ISO and DICOM dates must mean the same:\n%s\n%s", iso.stdout, dicom.stdout)
	}
	if got := r.run("catalog", "studies", "lab1", "--study-date-from", "01/10/2024"); got.code != 2 || !strings.Contains(got.stderr, "is not a date; use 2026-12-01 or DICOM's 20261201") {
		t.Errorf("another date grammar: %+v", got)
	}

	out := t.TempDir()
	if got := r.run("dataset", "download", "lab1", "--modality", "MR", "--since", "30d", "--until", "1h", "--out", out, "--plan"); got.code != 0 {
		t.Errorf("download --since --until: %+v", got)
	}
	if help := r.run("dataset", "download", "--help"); strings.Contains(help.stdout, "archived-since") || !strings.Contains(help.stdout, "--since") {
		t.Errorf("the help must show --since only:\n%s", help.stdout)
	}
	if got := r.run("dataset", "download", "lab1", "--modality", "MR", "--archived-since", "30d", "--out", out, "--plan"); got.code != 0 {
		t.Errorf("the earlier --archived-since still works: %+v", got)
	}

	if got := typed(r.env, basicJSON, "profile", "create", "lab1", "research", "--document", "-"); got.code != 0 {
		t.Fatalf("profile create: %+v", got)
	}
	if got := r.run("profile", "show", "lab1", "research@1"); got.code != 0 || !strings.Contains(got.stdout, "research") {
		t.Errorf("profile show: %+v", got)
	}
	if got := r.run("profile", "get", "lab1", "research@1"); got.code != 0 {
		t.Errorf("profile get must still work: %+v", got)
	}
	if help := r.run("profile", "--help"); strings.Contains(help.stdout, "  get ") {
		t.Errorf("get must be hidden:\n%s", help.stdout)
	}

	guide := r.run("agent-guide")
	for _, w := range []string{"--plan (dataset download)", "--preview shows the server's preview", "--test-only has the server check", "--dry-run (a delete)"} {
		if !strings.Contains(guide.stdout, w) {
			t.Errorf("the agent guide must say %q", w)
		}
	}
}
