// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"slices"

	"github.com/amrshadid/go-dicom/anonymize"
	"github.com/amrshadid/go-dicom/tag"
)

// The mask is what a key held by a service outside the site is shown of a
// series archived as received: such a series was never de-identified, so
// its values are the sender's originals, and the mask decides on each read
// which of them the service may see. It keeps no table of its own: each
// attribute is shown or hidden as PS3.15 Table E.1-1 says the Basic
// Application Level Confidentiality Profile treats it, modified by the
// options a tenant ticked, each read from the DICOM library's copy of the
// table (anonymize.LookupProfileEntry) through the same columns the Annex E
// bases are made of (annexE). The mask never writes a value: it answers
// what is shown, and the reader leaves the rest out.

// MaskBox is one option a tenant may tick to show more of a series archived
// as received: each is an option of PS3.15 E.3 whose column of Table E.1-1
// keeps or cleans what the Basic Profile removes.
type MaskBox string

// The boxes, in the order of their sections of PS3.15 E.3.
const (
	// MaskDescriptors is the Clean Descriptors Option (PS3.15 E.3.5): the
	// free-text descriptions are shown cleaned of the identifying values
	// the archive holds of the series, rather than hidden.
	MaskDescriptors MaskBox = "descriptors"
	// MaskFullDates is the Retain Longitudinal Temporal Information with
	// Full Dates Option (PS3.15 E.3.6): dates and times are shown as
	// received.
	MaskFullDates MaskBox = "full-dates"
	// MaskModifiedDates is the Retain Longitudinal Temporal Information
	// with Modified Dates Option (PS3.15 E.3.6): dates are shown moved by a
	// shift of whole days per patient, times as received. It excludes
	// MaskFullDates.
	MaskModifiedDates MaskBox = "modified-dates"
	// MaskPatientCharacteristics is the Retain Patient Characteristics
	// Option (PS3.15 E.3.7): sex, age, size, weight and the like.
	MaskPatientCharacteristics MaskBox = "patient-characteristics"
	// MaskDeviceIdentity is the Retain Device Identity Option (PS3.15
	// E.3.8): the station's name, the device's serial number and the like.
	MaskDeviceIdentity MaskBox = "device-identity"
)

// maskBoxOptions names the Annex E base of each box (annexE), whose column
// of Table E.1-1 the box reads.
var maskBoxOptions = map[MaskBox]string{
	MaskDescriptors:            "clean-descriptors",
	MaskFullDates:              "retain-longitudinal-full-dates",
	MaskModifiedDates:          "retain-longitudinal-modified-dates",
	MaskPatientCharacteristics: "retain-patient-characteristics",
	MaskDeviceIdentity:         "retain-device-identity",
}

// MaskBoxes returns every box, in the order of the Annex E bases (annexE):
// the order an option of a later section overrides an earlier one in.
func MaskBoxes() []MaskBox {
	var out []MaskBox
	for _, b := range annexE {
		for box, option := range maskBoxOptions {
			if option == b.name {
				out = append(out, box)
			}
		}
	}
	return out
}

// Option returns the name of the Annex E base whose column the box reads,
// such as "retain-patient-characteristics", "" for a box that is not one.
func (b MaskBox) Option() string { return maskBoxOptions[b] }

// Column returns the column of Table E.1-1 the box reads, by the standard's
// own name of it ("Retain Patient Characteristics Option").
func (b MaskBox) Column() string {
	c, ok := maskColumn(b)
	if !ok {
		return ""
	}
	return c.String()
}

// maskColumn returns the column of Table E.1-1 of a box, from the list of
// Annex E bases.
func maskColumn(b MaskBox) (anonymize.ProfileColumn, bool) {
	option, ok := maskBoxOptions[b]
	if !ok {
		return 0, false
	}
	for _, e := range annexE {
		if e.name == option && e.kind == annexEColumn {
			return e.column, true
		}
	}
	return 0, false
}

// MaskShow is what the mask shows of one attribute of a series archived as
// received.
type MaskShow int

// The answers.
const (
	// MaskHidden is an attribute left out of every answer, and that no
	// condition, order or facet may name.
	MaskHidden MaskShow = iota
	// MaskKept is an attribute shown as received.
	MaskKept
	// MaskCleaned is free text shown with every identifying value the
	// archive holds of the series removed from it (Clean Descriptors).
	MaskCleaned
	// MaskShifted is a date shown moved back by the patient's shift
	// (Retain Longitudinal Temporal Information with Modified Dates).
	MaskShifted
)

// String names the answer, as a notice and a refusal write it.
func (s MaskShow) String() string {
	switch s {
	case MaskKept:
		return "kept"
	case MaskCleaned:
		return "cleaned"
	case MaskShifted:
		return "shifted"
	}
	return "hidden"
}

// maskTextVRs are the VRs of free text the mask can clean on read: a value
// of text alone. Clean is defined for sequences and binary values too
// (cleanVRs), whose cleaning walks items or removes the bytes, which a read
// does not do: such an attribute is hidden.
var maskTextVRs = []string{"LO", "LT", "SH", "ST", "UC", "UT"}

// maskCodedVRs are the VRs of a value the mask keeps when Table E.1-1 does
// not name its attribute: a code, a number or a tag, which hold no name,
// identifier, date or free text. Every other VR (a person's name, a UID, a
// date or time, text, a URL, a sequence, bytes) of an attribute the table
// does not name is hidden: the table lists the attributes a profile must
// change, and a standard attribute added after it, or one it leaves out
// (an evaluator's name, a source frame's UID, a date of an update), can
// hold what the Basic Profile would have removed.
var maskCodedVRs = []string{"CS", "IS", "DS", "US", "SS", "UL", "SL", "FL", "FD", "UV", "SV", "AT", "AS"}

// MaskAttribute returns what the mask with boxes ticked shows of the
// attribute with tag t. A private attribute (an odd group) is hidden, as
// the Basic Profile removes it (PS3.15 E.3.10 keeps some, an option the
// mask does not offer). An attribute Table E.1-1 does not name is kept
// only when its VR is a code, a number or a tag (maskCodedVRs) and hidden
// otherwise, as is one the dictionary does not know. One it names takes the code of the last
// column that gives one, the Basic Profile first and then each box in the
// order of MaskBoxes, as a later option overrides an earlier (PS3.15 E.3):
// K keeps it; C cleans free text, shifts a date (DA, DT) under modified
// dates and keeps a time (TM) there (the engine's annexEAction does the
// same), and hides any other; every other code (X, Z, D, U and their
// combinations) hides it. An unknown box is ignored.
func MaskAttribute(t uint32, boxes []MaskBox) MaskShow {
	tg := tag.Tag(t)
	if tg.Group()%2 == 1 {
		return MaskHidden
	}
	entry, ok := anonymize.LookupProfileEntry(tg)
	if !ok {
		vrs := dictVRs(t)
		for _, v := range vrs {
			if !slices.Contains(maskCodedVRs, v) {
				return MaskHidden
			}
		}
		if len(vrs) == 0 {
			return MaskHidden
		}
		return MaskKept
	}
	code := entry.Basic()
	modified := false
	for _, b := range MaskBoxes() {
		if !slices.Contains(boxes, b) {
			continue
		}
		col, _ := maskColumn(b)
		if c := entry.Code(col); c != "" {
			code = c
			modified = b == MaskModifiedDates
		}
	}
	vrs := dictVRs(t)
	all := func(set []string) bool {
		for _, v := range vrs {
			if !slices.Contains(set, v) {
				return false
			}
		}
		return len(vrs) > 0
	}
	switch code {
	case "K":
		return MaskKept
	case "C":
		switch {
		case modified && all([]string{"DA", "DT"}):
			return MaskShifted
		case modified && all([]string{"TM"}):
			return MaskKept
		case all(maskTextVRs):
			return MaskCleaned
		}
	}
	return MaskHidden
}

// MaskBoxesExclude reports whether two boxes may not be ticked together:
// full and modified dates, which PS3.15 E.3.6 offers as one or the other.
func MaskBoxesExclude(a, b MaskBox) bool {
	return a != b && (a == MaskFullDates && b == MaskModifiedDates || a == MaskModifiedDates && b == MaskFullDates)
}

// Identifies reports whether the Basic Application Level Confidentiality
// Profile removes, empties or replaces the attribute of tag t, read from the
// DICOM library's copy of PS3.15 Table E.1-1: one the table names with any
// code but K, or a private attribute (an odd group), which the profile
// removes. An attribute the table does not name, such as Modality or Series
// Number, is not one; what the mask shows of it is MaskAttribute's to say.
func Identifies(t uint32) bool {
	tg := tag.Tag(t)
	if tg.Group()%2 == 1 {
		return true
	}
	e, ok := anonymize.LookupProfileEntry(tg)
	return ok && e.Basic() != "" && e.Basic() != "K"
}
