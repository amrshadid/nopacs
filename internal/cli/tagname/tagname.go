// SPDX-License-Identifier: Apache-2.0

// Package tagname names the elements of a DICOM header for a person to read:
// the name and keyword PS3.6 gives a standard element, and for a private
// element the ones its creator's dictionary gives, so the command line and
// the program label a header the same way.
package tagname

import (
	"fmt"
	"strings"

	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/cli/output"
)

// None is the name and keyword of an element no dictionary names.
const None = "-"

// Of returns the name ("Patient ID") and keyword ("PatientID") of a header
// element, None for either the dictionaries do not hold.
//
// A private element (odd group, PS3.5 7.8) is not in PS3.6: its meaning is
// set by the private creator that reserved its block, the value of
// (gggg,00xx) where xx is the element's high byte (PS3.5 7.8.1). So a creator
// element is named Private Creator, and a private data element takes its
// names from the private dictionary under that creator; one the dictionary
// does not know is named "private (CREATOR)", so a reader still sees whose it
// is, or "private" when the header holds no creator for it.
//
// creator returns the first value of a header element by its key in the
// DICOM JSON model (PS3.18 F.2, eight hexadecimal digits), or "" when the
// header lacks it.
func Of(t tag.Tag, creator func(key string) string) (name, keyword string) {
	el := t.Element()
	switch {
	case !t.IsPrivate() || el < 0x0010:
		// A standard element, or (gggg,0000) to (gggg,000F) of a private
		// group: a group length or reserved, owned by no creator.
		return standard(t)
	case t.IsPrivateCreator():
		return "Private Creator", "PrivateCreator"
	}
	owner := strings.TrimSpace(creator(fmt.Sprintf("%04X00%02X", t.Group(), el>>8)))
	if owner == "" {
		return "private", None
	}
	// The private dictionary keys each element as if its creator had
	// reserved block 0x10, so the block a file used is folded to it.
	if info := tag.New(t.Group(), 0x1000|el&0x00FF).GetPrivateTagInfo(owner); info != nil &&
		info.Name != "" && info.Name != "Unknown" {
		kw := info.Keyword
		if kw == "" || kw == "Unknown" {
			kw = None
		}
		return output.Clean(info.Name), output.Clean(kw)
	}
	return "private (" + output.Clean(owner) + ")", None
}

// standard returns the PS3.6 name and keyword of t, None for either it lacks.
func standard(t tag.Tag) (name, keyword string) {
	name, keyword = tag.GlobalDictionary().GetName(t), tag.GlobalDictionary().GetKeyword(t)
	if name == "" {
		name = None
	}
	if keyword == "" {
		keyword = None
	}
	return name, keyword
}
