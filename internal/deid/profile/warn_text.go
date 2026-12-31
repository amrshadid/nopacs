// SPDX-License-Identifier: Apache-2.0

package profile

import (
	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// CodeKeepsReportText is the warning on a version that takes the Clean
// Structured Content Option without the basic profile, and keeps the text
// typed into a structured report.
const CodeKeepsReportText Code = "keeps_report_text"

// reportTextMessage is what such a version's author is told. Only over the
// basic profile are content items treated by their concept or value type
// (PS3.15 E.3.4); without it the Text Value of an item is an element like
// any other, so even the basic profile's cleaning of a text does not
// happen. The search of the file after de-identification still knows the
// names and identifiers removed elsewhere in it.
const reportTextMessage = "the text typed into a structured report stays: this version takes the Clean Structured Content " +
	"Option without the basic profile, so no content item is treated by its concept or value type. A telephone number, " +
	"an address, or a name the file holds nowhere else stays as typed; a name or identifier the de-identification removes " +
	"elsewhere in the file is searched for afterwards, and a file that still holds one is held. To cure it, add the base " +
	"annex-e/basic:2026d (in the text of a concept PS3.15 Table E.3.4-1 does not list, a telephone number or an address " +
	"stays even then), or empty the text with a rule of your own on TextValue"

// noFacts is a file of which nothing is known, so a rule that holds only
// under a condition does not count on holding.
type noFacts struct{}

// Value reports every subject absent.
func (noFacts) Value(v1.ConditionSubject) (string, bool) { return "", false }

// keepsReportText reports whether e takes the Clean Structured Content
// Option without the basic profile and leaves some typed text of a report
// in place: neither the report nor its items' Text Value (0040,A160) is
// removed, emptied or replaced by every file's rules. A clean or a redact
// counts as kept, since what it does not recognize stays.
func keepsReportText(e *v1.ExpandedProfile, p *Program) bool {
	option := false
	for _, b := range e.GetBases() {
		name, _, ok := AnnexEName(b)
		switch {
		case ok && name == "basic":
			return false
		case ok && name == "clean-structured-content":
			option = true
		}
	}
	if !option {
		return false
	}
	const contentSequence, textValue = 0x0040A730, 0x0040A160
	stays := func(loc Location) bool {
		switch actionKind(p.Decide(loc, noFacts{}).Action) {
		case "keep", "clean", "redact":
			return true
		}
		return false
	}
	if !stays(Location{Tag: contentSequence, VR: "SQ"}) {
		return false
	}
	// An item of the report, and an item of a container in it: a rule may
	// name a place at one depth and leave the other.
	for _, in := range [][]uint32{{contentSequence}, {contentSequence, contentSequence}} {
		if stays(Location{Sequences: in, Tag: textValue, VR: "UT", ValueType: "TEXT"}) {
			return true
		}
	}
	return false
}
