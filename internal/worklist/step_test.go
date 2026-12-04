// SPDX-License-Identifier: Apache-2.0

package worklist_test

import (
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/worklist"
)

// stepJSON is a synthetic step of Table K.6-1's keys, its patient invented;
// study is its Study Instance UID, empty for none.
func stepJSON(studyUID string) string {
	uid := ""
	if studyUID != "" {
		uid = `"0020000D":{"vr":"UI","Value":["` + studyUID + `"]},`
	}
	return `{"00080005":{"vr":"CS","Value":["ISO_IR 192"]},"00100010":{"vr":"PN","Value":[{"Alphabetic":"MÜLLER^JÖRG"}]},` +
		`"00100020":{"vr":"LO","Value":["P004"]},"00401001":{"vr":"SH","Value":["RP004"]},` + uid +
		`"00400100":{"vr":"SQ","Value":[{"00080060":{"vr":"CS","Value":["CT"]},"00400001":{"vr":"AE","Value":["CT1\\CT2"]},` +
		`"00400002":{"vr":"DA","Value":["20261202"]},"00400003":{"vr":"TM","Value":["140000"]},"00400009":{"vr":"SH","Value":["SPS003"]}}]}}`
}

// TestParseStep guards the reading of a step a platform gives: its clear
// columns read from its SPS item, several stations among them; a Study
// Instance UID kept when given, filled under 2.25 when not, with a
// Referenced Study Sequence naming it; a step missing a type 1 key, or not
// DICOM JSON, refused as invalid naming the attribute and never a value.
func TestParseStep(t *testing.T) {
	s, err := worklist.ParseStep(stepJSON("2.25.1110000000000000000000000004"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Modality != "CT" || strings.Join(s.Stations, ",") != "CT1,CT2" || s.StartDate != "20261202" || s.StartTime != "140000" ||
		s.StudyUID != "2.25.1110000000000000000000000004" {
		t.Errorf("read as %+v", s)
	}
	if !strings.Contains(s.JSON, "00081110") || !strings.Contains(s.JSON, "MÜLLER^JÖRG") {
		t.Errorf("the step's JSON lacks its Referenced Study Sequence or its name: %s", s.JSON)
	}
	filled, err := worklist.ParseStep(stepJSON(""))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(filled.StudyUID, "2.25.") || !strings.Contains(filled.JSON, filled.StudyUID) {
		t.Errorf("a step without a Study Instance UID was given %q", filled.StudyUID)
	}
	for what, text := range map[string]string{
		"no Patient ID":    strings.Replace(stepJSON(""), `"00100020":{"vr":"LO","Value":["P004"]},`, "", 1),
		"no SPS ID":        strings.Replace(stepJSON(""), `,"00400009":{"vr":"SH","Value":["SPS003"]}`, "", 1),
		"not JSON":         "{",
		"two SPS items":    strings.Replace(stepJSON(""), `"Value":[{"00080060"`, `"Value":[{},{"00080060"`, 1),
		"a lower modality": strings.Replace(stepJSON(""), `["CT"]`, `["ct"]`, 1),
	} {
		_, err := worklist.ParseStep(text)
		if fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want invalid", what, err)
			continue
		}
		if strings.Contains(err.Error(), "P004") || strings.Contains(err.Error(), "MÜLLER") {
			t.Errorf("%s: the refusal carries a value: %v", what, err)
		}
	}
}

// TestJoinKeys guards the join keys of a step's study: the key of the
// archived UID at a receiver that de-identifies equals JoinKey of the
// remapped UID, the key as received JoinKey of the UID itself, and a key
// of another tenant's UID key differs.
func TestJoinKeys(t *testing.T) {
	key, other := []byte("tenant uid key of thirty-two b.."), []byte("another tenant's uid key, 32 b..")
	remapped, plain := worklist.JoinKeys(key, "2.25.1")
	if plain != worklist.JoinKey(key, "2.25.1") || remapped == plain || len(remapped) != 64 {
		t.Errorf("join keys %q and %q", remapped, plain)
	}
	if o, _ := worklist.JoinKeys(other, "2.25.1"); o == remapped {
		t.Error("two tenants' keys made one join key")
	}
}
