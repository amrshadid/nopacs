// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestProfileTryKeepsTheLengthsTheServerGave guards the LENGTH column of a
// trial: the server answers each element's lengths and, without --show-values,
// no value, and the command line once measured the lengths again from the
// values it had just been given none of, so every element read "0 -> 0" and
// "0 -> (absent)", as if each value were empty.
func TestProfileTryKeepsTheLengthsTheServerGave(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	ct, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "ct5n-2062.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	one := writeFile(t, t.TempDir(), "one.dcm", string(ct))
	r.fake.SetTrialAnswer(&v1.TryProfileResponse{
		Version: &v1.ProfileVersion{Name: "research", Version: 1}, Checksum: strings.Repeat("a", 64),
		Results: []*v1.TrialResult{{Name: one, Verdict: v1.TrialVerdict_TRIAL_VERDICT_PASSED, Elements: []*v1.TrialElement{
			{Path: "00100010", Keyword: "PatientName", Vr: "PN", Action: "remove", Changed: true, BeforeLength: 21},
			{Path: "00080020", Keyword: "StudyDate", Vr: "DA", Action: "keep", BeforeLength: 8, AfterLength: 8, PresentAfter: true},
		}}},
		Summary: &v1.TrialSummary{Files: 1, Passed: 1},
	})
	res := r.run("profile", "try", "lab1", "--profile", "research", one)
	if res.code != 0 {
		t.Fatalf("try: %+v", res)
	}
	for _, want := range []string{"21 -> (absent)", "8 -> 8"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("try lacks %q:\n%s", want, res.stdout)
		}
	}
	doc := document(t, r.run("profile", "try", "lab1", "--profile", "research", one, "--json"))
	el := doc["results"].([]any)[0].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if el["beforeLength"] != float64(21) {
		t.Errorf("--json beforeLength: %v", el)
	}
}
