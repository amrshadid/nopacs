// SPDX-License-Identifier: Apache-2.0

package remote

import (
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestBuildMapsTheConditionOntoKeys guards the mapping of a condition onto
// an identifier's keys (PS3.4 C.2.2.2): single value, list of UIDs and
// codes, inclusive ranges of dates in each form, a pattern, presence as
// universal matching; the level's own keys and the fields asked added
// once, in tag order.
func TestBuildMapsTheConditionOntoKeys(t *testing.T) {
	r, err := Build(`PatientID == "P-1" and StudyDate between 2024-01-01 and 2024-03-31 and ModalitiesInStudy in ("CT", "MR") `+
		`and PatientName like "DOE*" and AccessionNumber present and StudyTime >= 08:00:00`, LevelStudy, []string{"InstitutionName", "PatientID"}, tenant.NodeStudyRoot)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint32]string{
		tagPatientID: "P-1", tagStudyDate: "20240101-20240331", tagModalitiesInStudy: `CT\MR`, tagPatientName: "DOE*",
		tagAccessionNumber: "", tagStudyTime: "080000-", tagStudyInstanceUID: "", tagStudyRelatedInstances: "", 0x00080080: "",
	}
	for tg, v := range want {
		got, ok := r.Value(tg)
		if !ok || got != v {
			t.Errorf("%s: %q (%v), want %q", tag.Tag(tg).GetKeyword(), got, ok, v)
		}
	}
	for i := 1; i < len(r.Keys); i++ {
		if r.Keys[i-1].Tag >= r.Keys[i].Tag {
			t.Fatalf("keys not in tag order, or one twice: %v", r.Tags())
		}
	}
	if r.Level != LevelStudy || !strings.Contains(strings.Join(r.Tags(), ","), "00100020") {
		t.Fatalf("the request: %+v", r)
	}
	ds := r.Dataset()
	if v, err := ds.GetTextValue(tag.Tag(tagQueryRetrieveLevel)); err != nil || strings.TrimSpace(v) != "STUDY" {
		t.Errorf("the identifier's level: %q %v", v, err)
	}
	if _, has := ds.Get(tag.Tag(tagSpecificCharacterSet)); has {
		t.Error("an ASCII identifier declares a character set")
	}
}

// TestBuildRefusesWhatAnIdentifierCannotSay guards the refusals, each
// naming the attribute and never the value: "or", "not", "has", a catalog
// field, a sequence path, a strict range, a pattern on a UID or a date, a
// list of a text attribute, an attribute named twice, a binary VR, a date
// counted back from today, and the hierarchy of PS3.4 C.4.1.2.2.
func TestBuildRefusesWhatAnIdentifierCannotSay(t *testing.T) {
	cases := map[string]struct {
		cond  string
		level Level
		model tenant.NodeModel
	}{
		"or":                 {`PatientID == "a" or PatientID == "b"`, LevelStudy, tenant.NodeStudyRoot},
		"not":                {`not PatientID == "SECRET"`, LevelStudy, tenant.NodeStudyRoot},
		"catalog field":      {`calling_ae == "SECRET"`, LevelStudy, tenant.NodeStudyRoot},
		"sequence":           {`ReferencedStudySequence.ReferencedSOPInstanceUID == "1.2"`, LevelStudy, tenant.NodeStudyRoot},
		"strict range":       {`StudyDate > 2024-01-01`, LevelStudy, tenant.NodeStudyRoot},
		"pattern on a UID":   {`StudyInstanceUID like "1.2*"`, LevelStudy, tenant.NodeStudyRoot},
		"list of names":      {`PatientName in ("SECRET^A", "SECRET^B")`, LevelStudy, tenant.NodeStudyRoot},
		"twice":              {`PatientID == "SECRET" and PatientID == "b"`, LevelStudy, tenant.NodeStudyRoot},
		"binary VR":          {`PixelData present`, LevelStudy, tenant.NodeStudyRoot},
		"relative date":      {`StudyDate >= 30d`, LevelStudy, tenant.NodeStudyRoot},
		"contains":           {`StudyDescription contains "SECRET"`, LevelStudy, tenant.NodeStudyRoot},
		"series w/o study":   {`Modality == "CT"`, LevelSeries, tenant.NodeStudyRoot},
		"image w/o series":   {`StudyInstanceUID == "1.2.3"`, LevelImage, tenant.NodeStudyRoot},
		"patient root":       {`StudyDate >= 2024-01-01`, LevelStudy, tenant.NodePatientRoot},
		"the level as a key": {`QueryRetrieveLevel == "PATIENT"`, LevelStudy, tenant.NodeStudyRoot},
	}
	for name, c := range cases {
		_, err := Build(c.cond, c.level, nil, c.model)
		if fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v, want invalid", name, err)
			continue
		}
		if strings.Contains(fault.Message(err), "SECRET") {
			t.Errorf("%s: the refusal quotes a value: %s", name, fault.Message(err))
		}
	}
	if _, err := Build("", LevelStudy, []string{"PixelData"}, tenant.NodeStudyRoot); fault.KindOf(err) != fault.Invalid {
		t.Errorf("a binary field: %v", err)
	}
	if _, err := Build("", "PATIENT", nil, tenant.NodeStudyRoot); fault.KindOf(err) != fault.Invalid {
		t.Errorf("the PATIENT level: %v", err)
	}
}

// TestRequestAsQIDO guards the QIDO-RS parameters of a request (PS3.18
// 8.3.4): matching keys by keyword, a list of UIDs separated by commas,
// codes by a backslash, and every key asked for as an includefield.
func TestRequestAsQIDO(t *testing.T) {
	r, err := Build(`StudyInstanceUID in ("1.2.3", "1.2.4") and ModalitiesInStudy in ("CT", "MR")`, LevelStudy, nil, tenant.NodeStudyRoot)
	if err != nil {
		t.Fatal(err)
	}
	match, include := r.QIDO()
	if match["StudyInstanceUID"] != "1.2.3,1.2.4" || match["ModalitiesInStudy"] != `CT\MR` || len(match) != 2 {
		t.Errorf("match: %v", match)
	}
	if len(include) != len(r.Keys) {
		t.Errorf("include: %v", include)
	}
}

// TestADatasetDeclaresUTF8 guards an identifier with a value that is not
// ASCII: it declares ISO_IR 192 (PS3.5 6.1.2.3), so the node reads UTF-8.
func TestADatasetDeclaresUTF8(t *testing.T) {
	r, err := Build(`PatientName == "Müller^Hans"`, LevelStudy, nil, tenant.NodeStudyRoot)
	if err != nil {
		t.Fatal(err)
	}
	v, err := r.Dataset().GetTextValue(tag.Tag(tagSpecificCharacterSet))
	if err != nil || strings.TrimSpace(v) != "ISO_IR 192" {
		t.Fatalf("Specific Character Set: %q %v", v, err)
	}
}

// TestUnpad guards that an answered value loses its VR's padding, a UID's
// NUL and text's spaces, so it is the UID a lookup and a retrieve compare.
func TestUnpad(t *testing.T) {
	if unpad("1.2.3\x00") != "1.2.3" || unpad(" DOE^JOHN ") != "DOE^JOHN" {
		t.Fatal("padding kept")
	}
}

// TestBuildRefusesWhatTheServerSets guards the keys the server writes
// itself: Query/Retrieve Level and Specific Character Set are refused as a
// field as they are as a condition's attribute, so a field cannot ask the
// node at another level or in another character set.
func TestBuildRefusesWhatTheServerSets(t *testing.T) {
	for _, f := range []string{"QueryRetrieveLevel", "SpecificCharacterSet"} {
		if _, err := Build("", LevelStudy, []string{f}, tenant.NodeStudyRoot); fault.KindOf(err) != fault.Invalid {
			t.Errorf("the field %s: %v", f, err)
		}
	}
}

// TestBuildChecksUIDs guards a UID's value in "==" and "in": one that is
// not a UID (PS3.5 9.1) is refused, never sent to the node as text.
func TestBuildChecksUIDs(t *testing.T) {
	for name, cond := range map[string]string{
		"==":            `StudyInstanceUID == "1.2.abc"`,
		"in":            `StudyInstanceUID in ("1.2.3", "01.2")`,
		"a long UID":    `StudyInstanceUID == "` + strings.Repeat("1.", 40) + `1"`,
		"a space in it": `SeriesInstanceUID == "1.2 3"`,
	} {
		if _, err := Build(cond, LevelStudy, nil, tenant.NodeStudyRoot); fault.KindOf(err) != fault.Invalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Build(`StudyInstanceUID in ("1.2.3", "1.2.4")`, LevelStudy, nil, tenant.NodeStudyRoot); err != nil {
		t.Errorf("a list of UIDs: %v", err)
	}
}
