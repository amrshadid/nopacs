// SPDX-License-Identifier: Apache-2.0

package naming

import "testing"

// TestSpecReadsWhatTheRuleNames guards SpecReads: a placeholder's
// attribute, hashed or not, the identity's Patient ID and issuer, an
// extractor's attribute, and every attribute of a private extractor's
// group (its creator elements and block) are read; another attribute is
// not; a part a receiver's layout gives does not stop the rest being read;
// and a template that does not parse adds nothing.
func TestSpecReadsWhatTheRuleNames(t *testing.T) {
	reads := SpecReads(Spec{
		Patient: "sub-{#PatientIdentity}",
		Study:   "{project}_{StudyDate:yyyy}",
		Series:  "{#SeriesInstanceUID}_{subject}",
		Extractors: []Extractor{{Attribute: "PatientComments", Pattern: "(?P<subject>.+)"},
			{Attribute: `(0019,"SIEMENS MR HEADER",08)`, Pattern: "(?P<seq>.+)", Optional: true}},
	})
	for _, c := range []struct {
		tag  Tag
		want bool
	}{
		{TagPatientID, true},
		{TagIssuerOfPatientID, true},
		{NewTag(0x0008, 0x0020), true}, // Study Date
		{NewTag(0x0020, 0x000E), true}, // Series Instance UID
		{NewTag(0x0010, 0x4000), true}, // Patient Comments
		{NewTag(0x0019, 0x0010), true}, // a creator element of the private group
		{NewTag(0x0019, 0x1008), true}, // an element of its block
		{NewTag(0x0008, 0x103E), false},
		{NewTag(0x0021, 0x1008), false},
	} {
		if got := reads(c.tag); got != c.want {
			t.Errorf("reads %s = %v, want %v", c.tag, got, c.want)
		}
	}
	broken := SpecReads(Spec{Patient: "{PatientID", Study: "{StudyID}", Series: "s"})
	if broken(TagPatientID) || !broken(NewTag(0x0020, 0x0010)) {
		t.Error("a template that does not parse was read, or one that parses was not")
	}
}
