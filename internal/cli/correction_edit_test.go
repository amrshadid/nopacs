// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
)

// TestCorrectionEditPreviewsThenEdits guards the edit's flow: a change that
// is not Tag=Value, no change at all, an instance without its series and a
// missing reason are refused before anything is sent; --preview shows every
// instance and attribute, its value now hidden unless --show-values, and
// edits nothing; without --preview the command shows the preview and edits
// with its token, the answer naming the correction and how to undo it.
func TestCorrectionEditPreviewsThenEdits(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	before := r.fake.Requests()
	for _, args := range [][]string{
		{"correction", "edit", "lab1", "pat-1", "--set", "SeriesDescription", "--reason", "x"},
		{"correction", "edit", "lab1", "pat-1", "--reason", "x"},
		{"correction", "edit", "lab1", "pat-1/stu-1", "--instance", "2.25.1", "--set", "SeriesDescription=x", "--reason", "x"},
		{"correction", "edit", "lab1", "pat-1", "--set", "SeriesDescription=x", "--reason", "  "},
	} {
		if res := r.run(args...); res.code != 2 {
			t.Errorf("nopacs %v: %+v, want exit 2", args, res)
		}
	}
	if got := r.fake.Requests(); got != before {
		t.Errorf("refused commands sent %d requests", got-before)
	}
	out := mustOut(r, "correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "SeriesDescription=T1 axial", "--remove", "StationName",
		"--reason", "series named wrongly", "--preview")
	if !strings.Contains(out, "SeriesDescription") || !strings.Contains(out, `present -> "T1 axial"`) || !strings.Contains(out, "present -> removed") ||
		strings.Contains(out, `"old"`) {
		t.Errorf("a preview said %q", out)
	}
	if !strings.Contains(out, "SeriesDescription (0008,103E):") || !strings.Contains(out, "StationName (0008,1010):") || !strings.HasPrefix(out, "Target:    pat-1") {
		t.Errorf("a preview must name each attribute with its tag and align its head by its own labels:\n%s", out)
	}
	if out := mustOut(r, "correction", "list", "lab1"); strings.Contains(out, "edit") {
		t.Errorf("a preview edited: %s", out)
	}
	if out := mustOut(r, "correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "SeriesDescription=T1 axial", "--reason", "r", "--preview",
		"--show-values"); !strings.Contains(out, `"old" -> "T1 axial"`) {
		t.Errorf("a preview with its values said %q", out)
	}
	out = mustOut(r, "correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "SeriesDescription=T1 axial", "--reason", "series named wrongly")
	id := fakeCorrection(1)
	if !strings.Contains(out, "edit "+id+" of pat-1/stu-1/ser-1 is committed") || !strings.Contains(out, "nopacs correction undo lab1 "+id) {
		t.Errorf("the edit said %q", out)
	}
	if out := mustOut(r, "correction", "list", "lab1", "--kind", "edit"); !strings.Contains(out, id) {
		t.Errorf("list said %q", out)
	}
}

// TestCorrectionEditSaysWhatTheCheckRefuses guards what a person is told
// when the tenant's profile would refuse an edit and when the server
// abandons one: the preview carries the server's Refused line, which names
// the attribute and the profile's rule, and the command then stops with exit
// 5 and no edit is made; an edit the server abandons anyway is printed with
// its reason and ends with exit 5, never 0; an attribute the profile keeps
// edits as before.
func TestCorrectionEditSaysWhatTheCheckRefuses(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	warn := "the tenant's profile basic@1 takes InstitutionName (0008,0080) out (remove): an edit does not put back what de-identification takes out"
	res := r.run("correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "InstitutionName=Somewhere", "--reason", "site renamed", "--preview")
	if res.code != 0 || !strings.Contains(res.stdout, "Refused: "+warn) {
		t.Errorf("a preview of an edit the profile refuses: %+v, want exit 0 with the Refused line", res)
	}
	if strings.Contains(res.stdout, "Confirm") {
		t.Errorf("the preview shows a token no flag takes: %q", res.stdout)
	}
	res = r.run("correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "InstitutionName=Somewhere", "--reason", "site renamed")
	if res.code != 5 || !strings.Contains(res.stderr, "the de-identification check would refuse this edit, so nothing was changed: "+warn) ||
		strings.Contains(res.stdout, "is committed") || strings.Contains(res.stderr, "check after") {
		t.Errorf("an edit the profile refuses: %+v, want exit 5 with the server's sentence", res)
	}
	if out := mustOut(r, "correction", "list", "lab1"); strings.Contains(out, "edit") {
		t.Errorf("a refused edit was made: %s", out)
	}
	res = r.run("correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "BodyPartExamined=HEAD", "--reason", "body part typed wrongly")
	if res.code != 0 || strings.Contains(res.stdout, "Refused") || !strings.Contains(res.stdout, "is committed") {
		t.Errorf("an edit of an attribute the profile keeps: %+v, want exit 0", res)
	}
	res = r.run("correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "SeriesDescription=target-changes", "--reason", "series named wrongly")
	if res.code != 5 || !strings.Contains(res.stdout, "is abandoned") || !strings.Contains(res.stdout, "Why:") ||
		!strings.Contains(res.stderr, "was abandoned and changed nothing: the target changed before the publish") {
		t.Errorf("an edit the server abandons: %+v, want exit 5 with its reason", res)
	}
	doc := r.run("correction", "edit", "lab1", "pat-1/stu-1/ser-1", "--set", "SeriesDescription=target-changes", "--reason", "series named wrongly", "--json")
	if doc.code != 5 || !strings.Contains(doc.stdout, `"stateReason"`) {
		t.Errorf("an abandoned edit with --json: %+v, want exit 5 and the correction with its stateReason", doc)
	}
}
