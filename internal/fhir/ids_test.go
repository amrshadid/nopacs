package fhir

import (
	"strings"
	"testing"
)

// TestSessionIDIsAnIdentifier guards the session's stable id in a resource:
// an identifier of system urn:nopacs:<tenant>:session-id after the Study
// Instance UID's and before the label's, and the condition a conditional
// update names in place of the label, so a relabel or a move updates the
// resource it made; a study without an id is named by its label as before.
func TestSessionIDIsAnIdentifier(t *testing.T) {
	s := testStudy()
	s.SessionID = "ses_7k2qx4m9a3hd5w6e"
	b, err := ImagingStudy(s, false)
	if err != nil {
		t.Fatal(err)
	}
	want := `"identifier":[{"use":"official","system":"urn:dicom:uid","value":"urn:oid:2.25.1"},` +
		`{"use":"usual","system":"urn:nopacs:lab:session-id","value":"ses_7k2qx4m9a3hd5w6e"},` +
		`{"use":"secondary","system":"urn:nopacs:lab:session","value":"sub-01/ses-01"}]`
	if !strings.Contains(string(b), want) {
		t.Errorf("the resource's identifiers are not\n%s\nin\n%s", want, b)
	}
	if got := Conditions(s); len(got) != 2 || got[0] != StudyCondition("2.25.1") || got[1] != "urn:nopacs:lab:session-id|ses_7k2qx4m9a3hd5w6e" {
		t.Errorf("the conditions are %v", got)
	}
	s.SessionID = ""
	if got := Conditions(s); len(got) != 2 || got[1] != SessionCondition("lab", "sub-01", "ses-01") {
		t.Errorf("without an id the conditions are %v", got)
	}
}
