// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestJobCreateBatch guards "job create --file": every reference of the
// file (blank lines and comments skipped) is sent as one batch send, the
// answer lists one job per target; a reference with --file, both --file and
// --from-search, --level without --from-search and --wait with a batch are
// refused as wrong usage before anything is sent.
func TestJobCreateBatch(t *testing.T) {
	r := jobRig(t)
	list := filepath.Join(t.TempDir(), "cohort.txt")
	if err := os.WriteFile(list, []byte("# the cohort\npat-0017\n\npat-0018/stu-1\npat-0019/stu-1/ser-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res := r.run("job", "create", "lab1", "--sender", "pacs", "--file", list)
	if res.code != 0 || !strings.Contains(res.stdout, "3 send jobs to pacs") || !strings.Contains(res.stdout, "pat-0018/stu-1") ||
		!strings.Contains(res.stdout, "pat-0019/stu-1/ser-2") || !strings.Contains(res.stdout, "-3") {
		t.Fatalf("job create --file: %+v", res)
	}
	js := r.run("job", "create", "lab1", "--sender", "pacs", "--file", list, "--json")
	if js.code != 0 || strings.Count(js.stdout, `"patientLabel"`) < 3 {
		t.Errorf("job create --file --json: %+v", js)
	}
	for _, args := range [][]string{
		{"pat-0017", "--file", list},
		{"--file", list, "--from-search", `Modality == "MR"`},
		{"--file", list, "--level", "study"},
		{"--file", list, "--wait"},
	} {
		got := r.run(append([]string{"job", "create", "lab1", "--sender", "pacs"}, args...)...)
		if got.code != 2 || got.stderr == "" {
			t.Errorf("job create %v = %+v, want wrong usage", args, got)
		}
	}
}
