// SPDX-License-Identifier: Apache-2.0

package check

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/dataset"

	"github.com/amrshadid/nopacs/internal/deid/engine"
)

// valueOf is a value of VR vr a needle can be made of, "" for a VR whose
// values make none.
func valueOf(vr string) string {
	switch vr {
	case "AE", "LO", "LT", "PN", "SH", "ST", "UC", "UN", "UR", "UT":
		return keptOrganization
	case "UI":
		return keptUID
	case "DS":
		return "47.123456"
	case "DA", "DT":
		return "19610203"
	}
	return ""
}

// keptCopies are a content item the table keeps, holding v, as a device's UID
// or an organization's name; with excused, more one that goes with an item of v
// whose value may stand in the kept one.
func keptCopies(t *testing.T, v string, excused bool) []*dataset.Dataset {
	t.Helper()
	kept, goes := textItem(t, "121009", v), textItem(t, "113872", v)
	if v == keptUID {
		kept, goes = uidItem(t, "121012", v), uidItem(t, "121012", v)
	}
	out := []*dataset.Dataset{kept}
	if excused {
		out = append(out, textItem(t, "121106", "typed", contentOf(goes)))
	}
	return out
}

// needleAtPath reports whether rec searches for v as the value taken out under
// one of the paths that begin with prefix.
func needleAtPath(rec *engine.Record, prefix, v string) bool {
	return slices.ContainsFunc(rec.Needles, func(n engine.Needle) bool { return strings.HasPrefix(n.Path, prefix) && n.Value == v })
}

// TestOnlyAListedAttributeMayStandWhereAnItemIsKept guards each attribute of
// PS3.15 Table E.1-1 whose value is searched for: its value in a content item
// the table keeps holds the file, whether or not an organization's or a
// device's of the same value went too, so a row the standard adds opens no way
// past the check. The one attribute that may stand there is the Verifying
// Organization (0040,A027) of a Verifying Observer Sequence.
func TestOnlyAListedAttributeMayStandWhereAnItemIsKept(t *testing.T) {
	const verifyingObserver = 0x0040A073
	en := reportEngine(t, stacked(t, doc(institution("retain-device-identity"), nil, nil)))
	searched := 0
	for _, row := range anonymize.ProfileTable() {
		if row.Pattern != "" || row.Tag.Group() == 0x0002 || uint32(row.Tag) == 0x0040A730 {
			continue
		}
		vr, _, _ := strings.Cut(row.Tag.GetVR(), " ")
		v := valueOf(vr)
		e := el{uint32(row.Tag), vr, v}
		if vr == "SQ" {
			v = keptOrganization
			e.value = []*dataset.Dataset{build(t, el{0x00080080, "LO", v}, el{0x00080100, "SH", v}, el{0x0040A027, "LO", v})}
		}
		if v == "" {
			continue
		}
		for _, excused := range []bool{false, true} {
			_, rec, held := checkedBy(t, en, e, contentOf(keptCopies(t, v, excused)...))
			if !needleAtPath(rec, fmt.Sprintf("%08X", uint32(row.Tag)), v) {
				continue
			}
			searched++
			if want := uint32(row.Tag) != verifyingObserver; (held != nil) != want {
				t.Errorf("%s %s, VR %s, beside an item that goes %v: held is %v, want %v", row.Tag, row.Name, vr, excused, held, want)
			}
		}
	}
	if searched < 250 {
		t.Errorf("%d attributes were searched for, want the table's, so little is proven", searched)
	}
}

// TestOnlyAListedItemMayStandWhereAnotherIsKept guards each row of PS3.15 Table
// E.3.4-1 whose value is searched for, in an item that goes with another and in
// one of its own: the value in an item the table keeps holds the file, but a
// Device Observer UID's in an item kept for the device and a Person ID Issuer's
// in one kept for the institution.
func TestOnlyAListedItemMayStandWhereAnotherIsKept(t *testing.T) {
	en := reportEngine(t, stacked(t, doc(institution("retain-device-identity"), nil, nil)))
	searched, uids, passed := 0, 0, map[string]bool{}
	for row := range anonymize.ContentItemEntries() {
		v, value := keptOrganization, el{0x0040A160, "UT", keptOrganization}
		switch row.ValueType {
		case "TEXT":
		case "PNAME":
			value = el{0x0040A123, "PN", v}
		case "UIDREF":
			v, value = keptUID, el{0x0040A124, "UI", keptUID}
		default:
			continue
		}
		own := func() *dataset.Dataset { return reportItem(t, row.CodeValue, row.CodingScheme, row.ValueType, value) }
		for _, where := range []string{"alone", "nested"} {
			for place, kept := range map[string]*dataset.Dataset{"device": textItem(t, "121013", v), "device UID": uidItem(t, "121012", v), "institution": textItem(t, "121009", v)} {
				if place == "device UID" && row.ValueType != "UIDREF" {
					continue
				}
				item := own()
				if where == "nested" {
					item = textItem(t, "121106", "typed", contentOf(item))
				}
				_, rec, held := checkedBy(t, en, contentOf(item, kept))
				if !needleAtPath(rec, "0040A730[0]", v) {
					continue
				}
				searched++
				if row.ValueType == "UIDREF" {
					uids++
				}
				listed := row.CodeValue == "121012" && place != "institution" || row.CodeValue == "113872" && place == "institution"
				if (held != nil) == listed {
					t.Errorf("%s %s, %s, in a place kept for the %s: held is %v, want %v", row.CodeValue, row.Meaning, where, place, held, !listed)
				}
				if held == nil {
					passed[row.CodeValue] = true
				}
			}
		}
	}
	if searched < 150 || uids < 60 || len(passed) != 2 {
		t.Errorf("%d values were searched for, %d of them UIDs, and those of %v passed, so little is proven", searched, uids, passed)
	}
}
