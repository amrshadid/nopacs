// SPDX-License-Identifier: Apache-2.0

package check

import (
	"encoding/binary"
	"slices"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// implicitElement is an element in Implicit VR Little Endian, its value the
// parts joined: what a sequence written with VR UN holds (PS3.5 6.2.2).
func implicitElement(group, elem uint16, parts ...[]byte) []byte {
	value := slices.Concat(parts...)
	if len(value)%2 == 1 {
		value = append(value, ' ')
	}
	b := binary.LittleEndian.AppendUint16(nil, group)
	b = binary.LittleEndian.AppendUint16(b, elem)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(value))) //nolint:gosec // a few bytes of a test
	return append(b, value...)
}

// unknownSubjectID is the sequence of content items tag written with VR UN, of
// one Subject ID (121030) of the text.
func unknownSubjectID(tag uint32, text string) el {
	concept := implicitElement(0xFFFE, 0xE000, implicitElement(0x0008, 0x0100, []byte("121030")),
		implicitElement(0x0008, 0x0102, []byte("DCM")), implicitElement(0x0008, 0x0104, []byte("Subject ID")))
	return el{tag, "UN", implicitElement(0xFFFE, 0xE000, implicitElement(0x0040, 0xA040, []byte("TEXT")),
		implicitElement(0x0040, 0xA043, concept), implicitElement(0x0040, 0xA160, []byte(text)))}
}

// TestAnIdentifierOfTheSameTextStopsTheExcuse guards a report whose patient's
// Subject ID (121030) is the text of an organization's name the table keeps
// too. The table replaces a Subject ID without its value being searched for, so
// only the report as received says that the name may be the patient's: the file
// is held wherever in the report the Subject ID is and however it is written.
func TestAnIdentifierOfTheSameTextStopsTheExcuse(t *testing.T) {
	subject := func(text string) *dataset.Dataset { return textItem(t, "121030", text) }
	typed := func(valueType ...el) *dataset.Dataset {
		concept := build(t, el{0x00080100, "SH", "121030"}, el{0x00080102, "SH", "DCM"}, el{0x00080104, "LO", "Subject ID"})
		return build(t, append(valueType, el{0x0040A043, "SQ", []*dataset.Dataset{concept}}, el{0x0040A160, "UT", keptOrganization})...)
	}
	for name, els := range map[string]func() []el{
		"as it is": func() []el { return []el{repeatedOrganization(t, subject(keptOrganization))} },
		"in a content sequence of VR UN under a kept item": func() []el {
			return []el{repeatedOrganization(t, reportItem(t, "LOC1", "99LOCAL", "CONTAINER", unknownSubjectID(0x0040A730, keptOrganization)))}
		},
		"in a content sequence of VR UN under a comment": func() []el {
			return []el{repeatedOrganization(t, textItem(t, "121106", "typed", unknownSubjectID(0x0040A730, keptOrganization)))}
		},
		"in the acquisition context": func() []el {
			return []el{{0x00400555, "SQ", []*dataset.Dataset{subject(keptOrganization)}}, repeatedOrganization(t)}
		},
		"in an acquisition context of VR UN": func() []el {
			return []el{unknownSubjectID(0x00400555, keptOrganization), repeatedOrganization(t)}
		},
		"in a specimen's preparation": func() []el {
			step := build(t, el{0x00400612, "SQ", []*dataset.Dataset{subject(keptOrganization)}})
			return []el{{0x00400560, "SQ", []*dataset.Dataset{build(t, el{0x00400610, "SQ", []*dataset.Dataset{step}})}}, repeatedOrganization(t)}
		},
		"with two spaces": func() []el { return []el{repeatedOrganization(t, subject("Orgqx  Trust"))} },
		"with a tab":      func() []el { return []el{repeatedOrganization(t, subject("Orgqx\tTrust"))} },
		"with a full-width letter": func() []el {
			return []el{{0x00080005, "CS", "ISO_IR 192"}, repeatedOrganization(t, subject("\uff2frgqx Trust"))}
		},
		"as one value of two":     func() []el { return []el{repeatedOrganization(t, subject(`Orgqx Trust\B`))} },
		"in a longer text":        func() []el { return []el{repeatedOrganization(t, subject("ID Orgqx Trust"))} },
		"with no value type":      func() []el { return []el{repeatedOrganization(t, typed())} },
		"with a wrong value type": func() []el { return []el{repeatedOrganization(t, typed(el{0x0040A040, "CS", "NUM"}))} },
		"in the meaning of a code": func() []el {
			return []el{repeatedOrganization(t, reportItem(t, "121030", "DCM", "CODE", el{0x0040A168, "SQ", []*dataset.Dataset{
				build(t, el{0x00080100, "SH", "X1"}, el{0x00080102, "SH", "99LOCAL"}, el{0x00080104, "LO", keptOrganization})}}))}
		},
	} {
		for how, e := range aloneAndStacked(t, doc(institution(), nil, nil), smallReceiver()) {
			t.Run(name+" "+how, func(t *testing.T) {
				_, rec, held := checkedFile(t, e, els()...)
				if held == nil {
					t.Error("the file passes")
				}
				if len(rec.Written.Kept) != 0 {
					t.Errorf("the kept places are %v, want none", rec.Written.Kept)
				}
			})
		}
	}
}

// TestAUIDMadeFromTheDevicesStopsNothing guards a dose report whose irradiation
// event's UID (113769) is the device's with more components, as scanners make
// them: it is another UID, and the file passes with the device's kept.
func TestAUIDMadeFromTheDevicesStopsNothing(t *testing.T) {
	for how, e := range aloneAndStacked(t, doc([]string{"nopacs/longitudinal:1"}, nil, nil), smallReceiver()) {
		t.Run(how, func(t *testing.T) {
			_, rec, held := checkedFile(t, e, repeatedUID(t, uidItem(t, "113769", keptUID+".20250417.3")))
			if held != nil || len(rec.Written.Kept) != 1 {
				t.Errorf("held is %v with the kept places %v, want a file that passes and one place", held, rec.Written.Kept)
			}
		})
	}
}

// TestAUIDOneLayerKeepsForNoIdentityIsNotExcused guards a stack whose tenant
// keeps the device's UID (121012) as the device's and whose receiver keeps it
// only with every other UID (Retain UIDs), whoever's they are: no place is named
// for it, and its copy in an item that goes holds the file. It guards too what
// lets one identity stand for every layer: that no row of PS3.15 Table E.3.4-1
// is kept both for the device and for the institution.
func TestAUIDOneLayerKeepsForNoIdentityIsNotExcused(t *testing.T) {
	device := doc([]string{annexEB, profile.AnnexE("retain-device-identity")}, nil, nil)
	uids := doc([]string{annexEB, profile.AnnexE("retain-uids")}, nil, nil)
	both := doc([]string{annexEB, profile.AnnexE("retain-uids"), profile.AnnexE("retain-device-identity")}, nil, nil)
	for name, c := range map[string]struct {
		docs []*v1.ProfileDocument
		held bool
	}{
		"the device's over it":  {[]*v1.ProfileDocument{both, device}, false},
		"every UID over it":     {[]*v1.ProfileDocument{both, uids}, true},
		"every UID, without it": {[]*v1.ProfileDocument{uids}, true},
	} {
		t.Run(name, func(t *testing.T) {
			_, rec, held := checkedFile(t, stacked(t, c.docs...), repeatedUID(t))
			if (held != nil) != c.held || (len(rec.Written.Kept) == 0) != c.held {
				t.Errorf("held is %v with the kept places %v, want held %v", held, rec.Written.Kept, c.held)
			}
		})
	}
	rows := 0
	for row := range anonymize.ContentItemEntries() {
		d, i := row.Code(anonymize.ColumnRetainDeviceIdentity) == "K", row.Code(anonymize.ColumnRetainInstitutionIdentity) == "K"
		if d || i {
			rows++
		}
		if d && i {
			t.Errorf("%s %s is kept for the device and for the institution", row.CodeValue, row.Meaning)
		}
	}
	if rows == 0 {
		t.Error("the table keeps no row for an identity, so nothing is proven")
	}
}

// TestAWholeValueAPatternTakesOutIsNeverPassedOver guards an organization's
// name that a pattern of a person's own rule cuts out of its item, all of it:
// that person wants it gone, and the kept copy holds the file.
func TestAWholeValueAPatternTakesOutIsNeverPassedOver(t *testing.T) {
	redact := &v1.ProfileAction{Kind: &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: "Orgqx Trust"}}}
	item := &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: &v1.ContentItemSelector{Scheme: "DCM", Value: "113872", ValueType: "TEXT"}}}
	for how, e := range aloneAndStacked(t, doc(institution(), item, redact), smallReceiver()) {
		t.Run(how, func(t *testing.T) {
			_, rec, held := checkedFile(t, e, contentOf(textItem(t, "113872", keptOrganization), textItem(t, "121009", keptOrganization)))
			if !slices.ContainsFunc(rec.Needles, func(n engine.Needle) bool { return n.Whole && n.Value == keptOrganization }) {
				t.Error("the value is not searched for as a pattern's, so nothing is proven")
			}
			if held == nil || len(rec.Written.Kept) != 0 {
				t.Errorf("held is %v with the kept places %v, want a held file and none", held, rec.Written.Kept)
			}
		})
	}
}
