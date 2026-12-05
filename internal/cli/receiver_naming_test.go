// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
)

// TestNamingSampleSendsTheRulesAttributesFirst guards the sample "receiver
// naming test FILE" sends: under a bound that cuts the file's text
// attributes, the attribute the rule names is sent though it is the last
// by tag (a private or high-group one behind hundreds of others in a real
// file), so the preview never reports missing what the pipeline finds; a
// preset's rule and the default rule are read the same way.
func TestNamingSampleSendsTheRulesAttributesFirst(t *testing.T) {
	path := filepath.Join("..", "receive", "testdata", "MR_small.dcm")
	all, err := fileSample(path, maxNamingSampleValues, nil)
	if err != nil {
		t.Fatal(err)
	}
	var last naming.Tag
	for k := range all.GetValues() {
		tg, err := naming.ParseAttribute(k)
		if err != nil {
			t.Fatalf("the sample's key %q is no attribute: %v", k, err)
		}
		last = max(last, tg)
	}
	rule := &v1.NamingRule{Patient: "p", Study: "s", Series: "{" + last.String() + ":clean}"}
	few, err := fileSample(path, 3, namingReads(rule))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := few.GetValues()[last.String()], all.GetValues()[last.String()]; len(few.GetValues()) != 3 || got != want {
		t.Errorf("under a bound of 3 the rule's attribute %s was sent as %q among %d, want %q", last, got, len(few.GetValues()), want)
	}
	plain, err := fileSample(path, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, has := plain.GetValues()[last.String()]; has {
		t.Errorf("with no rule %s, the highest tag, was among the first 3", last)
	}
	for name, n := range map[string]*v1.NamingRule{"the default rule": nil, "a preset": {Preset: naming.PresetBIDS}} {
		if reads := namingReads(n); reads == nil || !reads(naming.TagPatientID) {
			t.Errorf("%s: the Patient ID its identity hash reads is not read", name)
		}
	}
}
