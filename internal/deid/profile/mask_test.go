// SPDX-License-Identifier: Apache-2.0

package profile_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// TestMaskAttributeReadsTableE11 guards what the mask shows of each kind of
// attribute, read from PS3.15 Table E.1-1 and never from a list of its own:
// the identifiers the Basic Profile removes stay hidden whatever is ticked;
// an attribute the table does not name is kept when it is a code or a
// number (Modality, Series Number) and hidden when it is text (Manufacturer)
// or a date; each box shows
// what its option's column keeps or cleans and nothing more; dates are
// kept with full dates, shifted with modified dates (their times kept);
// free text is cleaned with descriptors; an AE title Retain Device Identity
// cleans is hidden, as a read cannot clean a value that is not text; a
// private attribute is hidden.
func TestMaskAttributeReadsTableE11(t *testing.T) {
	t.Parallel()
	const (
		patientName      = 0x00100010
		patientID        = 0x00100020
		birthDate        = 0x00100030
		address          = 0x00101040
		institution      = 0x00080080
		referring        = 0x00080090
		studyDate        = 0x00080020
		studyTime        = 0x00080030
		acquisitionDT    = 0x0008002A
		patientSex       = 0x00100040
		patientAge       = 0x00101010
		seriesDesc       = 0x0008103E
		protocolName     = 0x00181030
		stationName      = 0x00081010
		stationAETitle   = 0x00080055
		modality         = 0x00080060
		seriesNumber     = 0x00200011
		studyUID         = 0x0020000D
		privateAttribute = 0x00091010
		manufacturer     = 0x00080070
		bodyPart         = 0x00180015
	)
	all := profile.MaskBoxes()
	withFull := []profile.MaskBox{profile.MaskFullDates, profile.MaskPatientCharacteristics, profile.MaskDeviceIdentity, profile.MaskDescriptors}
	for _, c := range []struct {
		name  string
		tag   uint32
		boxes []profile.MaskBox
		want  profile.MaskShow
	}{
		{"a name, nothing ticked", patientName, nil, profile.MaskHidden},
		{"a name, every box", patientName, all, profile.MaskHidden},
		{"an id, every box", patientID, withFull, profile.MaskHidden},
		{"a birth date, full dates", birthDate, withFull, profile.MaskHidden},
		{"a birth date, modified dates", birthDate, all, profile.MaskHidden},
		{"an address", address, withFull, profile.MaskHidden},
		{"an institution", institution, withFull, profile.MaskHidden},
		{"a referring physician", referring, withFull, profile.MaskHidden},
		{"a study's UID", studyUID, withFull, profile.MaskHidden},
		{"a study date, nothing ticked", studyDate, nil, profile.MaskHidden},
		{"a study date, full dates", studyDate, []profile.MaskBox{profile.MaskFullDates}, profile.MaskKept},
		{"a study date, modified dates", studyDate, []profile.MaskBox{profile.MaskModifiedDates}, profile.MaskShifted},
		{"a study time, modified dates", studyTime, []profile.MaskBox{profile.MaskModifiedDates}, profile.MaskKept},
		{"an acquisition date and time, modified dates", acquisitionDT, []profile.MaskBox{profile.MaskModifiedDates}, profile.MaskShifted},
		{"a study date, patient characteristics", studyDate, []profile.MaskBox{profile.MaskPatientCharacteristics}, profile.MaskHidden},
		{"a sex, nothing ticked", patientSex, nil, profile.MaskHidden},
		{"a sex, patient characteristics", patientSex, []profile.MaskBox{profile.MaskPatientCharacteristics}, profile.MaskKept},
		{"an age, patient characteristics", patientAge, []profile.MaskBox{profile.MaskPatientCharacteristics}, profile.MaskKept},
		{"an age, full dates", patientAge, []profile.MaskBox{profile.MaskFullDates}, profile.MaskHidden},
		{"a series description, nothing ticked", seriesDesc, nil, profile.MaskHidden},
		{"a series description, descriptors", seriesDesc, []profile.MaskBox{profile.MaskDescriptors}, profile.MaskCleaned},
		{"a protocol name, descriptors", protocolName, []profile.MaskBox{profile.MaskDescriptors}, profile.MaskCleaned},
		{"a station name, nothing ticked", stationName, nil, profile.MaskHidden},
		{"a station name, device identity", stationName, []profile.MaskBox{profile.MaskDeviceIdentity}, profile.MaskKept},
		{"a station AE title, device identity", stationAETitle, []profile.MaskBox{profile.MaskDeviceIdentity}, profile.MaskHidden},
		{"a modality", modality, nil, profile.MaskKept},
		{"a series number", seriesNumber, nil, profile.MaskKept},
		{"a private attribute", privateAttribute, all, profile.MaskHidden},
		{"a maker, not named, text", manufacturer, all, profile.MaskHidden},
		{"a body part, not named, a code", bodyPart, nil, profile.MaskKept},
	} {
		if got := profile.MaskAttribute(c.tag, c.boxes); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// TestMaskHidesUnnamedNamesUIDsAndDates guards the attributes Table E.1-1
// does not name: none of the dictionary's standard attributes that holds a
// person's name, a UID, a date, a date and time or a time is shown, whatever
// is ticked, and every one the mask keeps holds a code, a number or a tag.
func TestMaskHidesUnnamedNamesUIDsAndDates(t *testing.T) {
	t.Parallel()
	coded := []string{"CS", "IS", "DS", "US", "SS", "UL", "SL", "FL", "FD", "UV", "SV", "AT", "AS"}
	checked := 0
	for tg, info := range tag.StandardDicomDictionary {
		if _, named := anonymize.LookupProfileEntry(tag.Tag(tg)); named || tg>>16 == 0x0002 || tg>>16 == 0 {
			continue
		}
		vrs := strings.Split(info.VR, " or ")
		got := profile.MaskAttribute(tg, profile.MaskBoxes())
		for _, v := range vrs {
			if slices.Contains([]string{"PN", "UI", "DA", "DT", "TM"}, v) {
				checked++
				if got != profile.MaskHidden {
					t.Errorf("%s (%08X, %s), not named by the table, is %v", info.Keyword, tg, info.VR, got)
				}
			}
			if got == profile.MaskKept && !slices.Contains(coded, v) {
				t.Errorf("%s (%08X, %s), not named by the table, is kept", info.Keyword, tg, info.VR)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no unnamed attribute of a name, a UID, a date or a time was checked")
	}
}

// TestMaskBoxesAreAnnexEOptions guards that each box names an Annex E base
// with a column of Table E.1-1, in the order of the bases, and that only
// full and modified dates exclude each other.
func TestMaskBoxesAreAnnexEOptions(t *testing.T) {
	t.Parallel()
	want := []profile.MaskBox{profile.MaskDescriptors, profile.MaskFullDates, profile.MaskModifiedDates, profile.MaskPatientCharacteristics, profile.MaskDeviceIdentity}
	if got := profile.MaskBoxes(); !slices.Equal(got, want) {
		t.Fatalf("the boxes are %v, want %v", got, want)
	}
	for _, b := range want {
		if b.Option() == "" || b.Column() == "" {
			t.Errorf("%s names no Annex E base or column: %q %q", b, b.Option(), b.Column())
		}
		for _, o := range want {
			exclude := b == profile.MaskFullDates && o == profile.MaskModifiedDates || b == profile.MaskModifiedDates && o == profile.MaskFullDates
			if profile.MaskBoxesExclude(b, o) != exclude {
				t.Errorf("%s and %s exclude each other: %v, want %v", b, o, !exclude, exclude)
			}
		}
	}
	if profile.MaskBox("retain-uids").Column() != "" {
		t.Error("a box that is not offered has a column")
	}
}
