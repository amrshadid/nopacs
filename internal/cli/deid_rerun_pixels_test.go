// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestDeidRerunPixels guards "deid rerun --pixels": it makes a pixel re-run
// of the target with its reason and no version, which the job's Mode and
// Version say; with --profile or --preview, or without --reason, it is
// refused before anything is sent.
func TestDeidRerunPixels(t *testing.T) {
	r := jobRig(t)
	res := r.run("deid", "rerun", "lab1", "pat-0017", "--pixels", "--reason", "the template now covers the date line")
	for label, want := range map[string]string{"Mode": "pixel rerun", "Version": "each instance's own", "Judges": "pat-0017"} {
		if got := field(res.stdout, label); res.code != 0 || got != want {
			t.Errorf("deid rerun --pixels: %s is %q, want %q:\n%s%s", label, got, want, res.stdout, res.stderr)
		}
	}
	doc := document(t, r.run("deid", "rerun", "lab1", "--pixels", "--reason", "x", "--json"))
	dj := doc["job"].(map[string]any)["deid"].(map[string]any)
	if dj["mode"] != "DEID_JOB_MODE_RERUN_PIXELS" || dj["profile"] != "" || dj["reason"] != "x" {
		t.Errorf("deid rerun --pixels --json: %v", dj)
	}
	for _, args := range [][]string{
		{"deid", "rerun", "lab1", "--pixels", "--profile", "research", "--reason", "x"},
		{"deid", "rerun", "lab1", "--pixels", "--preview", "--reason", "x"},
		{"deid", "rerun", "lab1", "--pixels"},
	} {
		if res := r.run(args...); res.code == 0 || !strings.Contains(res.stderr, "--") {
			t.Errorf("%v: %+v", args, res)
		}
	}
}
