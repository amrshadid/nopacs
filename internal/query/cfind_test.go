// SPDX-License-Identifier: Apache-2.0

package query

import (
	"errors"
	"strings"
	"testing"
)

// TestFromCFindReadsValuesAsQIDODoes guards the one reading of PS3.4
// C.2.2.2 the two services share: each C-FIND key maps onto the leaf the
// same QIDO-RS parameter maps onto, a universal key onto none, the value
// `""` onto "absent" (C.2.2.2.7), and several values onto a match of any
// (C.2.2.2.8), so a value matches alike over DIMSE and DICOMweb.
func TestFromCFindReadsValuesAsQIDODoes(t *testing.T) {
	cases := []struct {
		key  CFindKey
		qido []QIDOParam
		want string
	}{
		{CFindKey{Tag: 0x00100020, Value: "SUBJ-01"}, q("PatientID", "SUBJ-01"), `PatientID == "SUBJ-01"`},
		{CFindKey{Tag: 0x00100010, Value: "DOE*"}, q("PatientName", "DOE*"), `PatientName nocase like "DOE*"`},
		{CFindKey{Tag: 0x0020000D, Value: `1.2.3\1.2.4`}, q("StudyInstanceUID", `1.2.3\1.2.4`), `StudyInstanceUID in ("1.2.3", "1.2.4")`},
		{CFindKey{Tag: 0x00080020, Value: "20060705-20060707"}, q("StudyDate", "20060705-20060707"), `StudyDate between 2006-07-05 and 2006-07-07`},
		{CFindKey{Tag: 0x00080030, Value: "1030-"}, q("StudyTime", "1030-"), `StudyTime >= 10:30:00`},
		{CFindKey{Tag: 0x00200011, Value: "4"}, q("SeriesNumber", "4"), `SeriesNumber = 4`},
		{CFindKey{Tag: 0x00080061, Value: `CT\MR`}, q("multiplevaluematching", "true", "ModalitiesInStudy", `CT\MR`), `ModalitiesInStudy == "CT" or ModalitiesInStudy == "MR"`},
		{CFindKey{Tag: 0x00080050, Empty: true}, q("emptyvaluematching", "true", "AccessionNumber", `""`), `AccessionNumber absent`},
	}
	for _, c := range cases {
		nodes, err := FromCFind([]CFindKey{c.key})
		if err != nil {
			t.Errorf("%08X: %v", c.key.Tag, err)
			continue
		}
		if got := Print(nodes[0]); got != c.want {
			t.Errorf("%08X: got %s, want %s", c.key.Tag, got, c.want)
		}
		viaQIDO, _, err := FromQIDO(c.qido)
		if err != nil {
			t.Errorf("%08X over QIDO-RS: %v", c.key.Tag, err)
			continue
		}
		if Print(viaQIDO) != Print(nodes[0]) {
			t.Errorf("%08X: C-FIND reads %s, QIDO-RS %s", c.key.Tag, Print(nodes[0]), Print(viaQIDO))
		}
	}
	for _, universal := range []CFindKey{{Tag: 0x00100010}, {Tag: 0x00080060, Value: "*"}, {Tag: 0x00080020, Value: " "}} {
		nodes, err := FromCFind([]CFindKey{universal})
		if err != nil || nodes[0] != nil {
			t.Errorf("%08X %q: got %v %v, want no condition", universal.Tag, universal.Value, nodes, err)
		}
	}
}

// TestFromCFindRefusesNamingTheKey guards that a value its attribute's VR
// cannot take is refused with the key's keyword and never its value, which
// may be a patient's identifier.
func TestFromCFindRefusesNamingTheKey(t *testing.T) {
	_, err := FromCFind([]CFindKey{{Tag: 0x00080020, Value: "SECRET-1"}})
	var qe *QIDOError
	if !errors.As(err, &qe) || qe.Key != "StudyDate" {
		t.Fatalf("got %v, want a refusal naming StudyDate", err)
	}
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("got %v, want it to wrap ErrInvalid", err)
	}
	for _, s := range []string{err.Error(), qe.Why} {
		if strings.Contains(s, "SECRET") {
			t.Errorf("the refusal %q repeats the value", s)
		}
	}
}
