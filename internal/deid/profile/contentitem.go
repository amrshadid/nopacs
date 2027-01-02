// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"slices"
)

// contentValue is a value element of a content item and its VR.
type contentValue struct {
	tag uint32
	vr  string
}

// contentValues are the value elements of a structured report content item
// for each value type that has a value (PS3.3 C.17.3.3, Table C.17-5, and
// the macros of C.18 it includes): the element a content item rule
// selects. A CONTAINER has none: its children are content items of their
// own. The VRs are written here rather than read from the data dictionary,
// since they are part of what a content item rule means and a stored
// version must not change with the dictionary.
var contentValues = map[string][]contentValue{
	"TEXT":      {{0x0040A160, "UT"}},                                         // Text Value
	"NUM":       {{0x0040A300, "SQ"}, {0x0040A301, "SQ"}},                     // Measured Value Sequence, Numeric Value Qualifier Code Sequence (C.18.1)
	"CODE":      {{0x0040A168, "SQ"}},                                         // Concept Code Sequence (C.18.2)
	"DATE":      {{0x0040A121, "DA"}},                                         // Date
	"TIME":      {{0x0040A122, "TM"}},                                         // Time
	"DATETIME":  {{0x0040A120, "DT"}},                                         // DateTime
	"PNAME":     {{0x0040A123, "PN"}},                                         // Person Name
	"UIDREF":    {{0x0040A124, "UI"}},                                         // UID
	"COMPOSITE": {{0x00081199, "SQ"}},                                         // Referenced SOP Sequence (C.18.3)
	"IMAGE":     {{0x00081199, "SQ"}},                                         // Referenced SOP Sequence (C.18.4)
	"WAVEFORM":  {{0x00081199, "SQ"}},                                         // Referenced SOP Sequence (C.18.5)
	"SCOORD":    {{0x00700022, "FL"}},                                         // Graphic Data (C.18.6)
	"SCOORD3D":  {{0x00700022, "FL"}},                                         // Graphic Data (C.18.9)
	"TCOORD":    {{0x0040A132, "UL"}, {0x0040A138, "DS"}, {0x0040A13A, "DT"}}, // Referenced Sample Positions, Time Offsets, DateTime (C.18.7)
	"TABLE":     {{0x0040A801, "SQ"}},                                         // Tabulated Values Sequence (C.18.10)
}

// ValueTypes returns the value types of content items that have a value
// element, in byte order: the value types a content item selector may
// name.
func ValueTypes() []string {
	out := make([]string, 0, len(contentValues))
	for vt := range contentValues {
		out = append(out, vt)
	}
	slices.Sort(out)
	return out
}

// IsContentValue reports whether tag is a value element of a content item
// of valueType (PS3.3 C.17.3.3): the element a content item rule selects
// in such an item. The engine gives a content item's elements their
// item's concept and value type in Location; only the value element is
// selected by a content item rule.
func IsContentValue(valueType string, tag uint32) bool {
	for _, v := range contentValues[valueType] {
		if v.tag == tag {
			return true
		}
	}
	return false
}

// contentValueTypes are the value types the value elements of contentValues
// belong to. Of several types of one element (a reference to an instance,
// coordinates) any says the same of it here: what it holds is no text.
var contentValueTypes = func() map[uint32]contentValueType {
	out := map[uint32]contentValueType{}
	for _, vt := range ValueTypes() {
		for _, v := range contentValues[vt] {
			if _, ok := out[v.tag]; !ok {
				out[v.tag] = contentValueType{vt, v.vr}
			}
		}
	}
	return out
}()

// contentValueType is a value type a value element belongs to, and the
// element's VR.
type contentValueType struct{ valueType, vr string }

// ContentValueType returns the value type the element t is a value element of
// (PS3.3 C.17.3.3), whatever item it stands in; empty for any other element.
func ContentValueType(t uint32) string { return contentValueTypes[t].valueType }

// selectorBytes are the Selector Attribute values of bytes, and their VRs: a
// cell may hold none of them (PS3.3 C.18.10). Selector OB Value has a row of
// PS3.15 Table E.1-1, which gives it a dummy, and the others none.
var selectorBytes = map[uint32]string{
	0x00720067: "OF",
	0x00720069: "OW",
	0x00720073: "OD",
	0x00720075: "OL",
	0x00720081: "OV",
}

// IsSelectorBytes reports whether t is a Selector Attribute value of bytes
// that PS3.15 Table E.1-1 has no row for.
func IsSelectorBytes(t uint32) bool { return selectorBytes[t] != "" }

// TagTextValue is Text Value (0040,A160). TagTabulatedValues is Tabulated Values Sequence (0040,A801), the value of a
// TABLE content item, whose cells hold theirs in the Selector Attribute
// elements (PS3.3 C.18.10). SelectorUCValue and SelectorUIValue are the two of
// them that can hold a text or a UID and that PS3.15 Table E.1-1 has no row
// for.
const (
	TagTextValue       = 0x0040A160
	TagTabulatedValues = 0x0040A801
	SelectorUCValue    = 0x0072006F
	SelectorUIValue    = 0x0072007F
)

// ContentElementVR returns the VR PS3.6 gives an element of a structured
// report's content that the content table may decide: a content item's value, a
// cell's text or UID, the Code Meaning of a concept; empty for any other.
func ContentElementVR(t uint32) string {
	switch t {
	case SelectorUCValue:
		return "UC"
	case SelectorUIValue:
		return "UI"
	case tagCodeMeaning:
		return "LO"
	}
	if vr := selectorBytes[t]; vr != "" {
		return vr
	}
	return contentValueTypes[t].vr
}

// contentValueVRs returns the VRs of a value type's value elements, each
// once, in byte order; nil for no value type, which says nothing of the
// VR.
func contentValueVRs(valueType string) []string {
	var out []string
	for _, v := range contentValues[valueType] {
		if !slices.Contains(out, v.vr) {
			out = append(out, v.vr)
		}
	}
	slices.Sort(out)
	return out
}
