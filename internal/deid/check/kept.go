// SPDX-License-Identifier: Apache-2.0

package check

import (
	"bytes"
	"sort"

	"github.com/amrshadid/go-dicom/filereader/attributes"

	"github.com/amrshadid/nopacs/internal/deid/engine"
)

// The values the profile keeps whole.
//
// A report can repeat a value: the UID of the device that made it at its top,
// and again in an item that goes. Where PS3.15 Table E.3.4-1 keeps the one
// (Retain Device Identity), or Table E.1-1 the Device UID (0018,1002) beside
// the report, and the first takes out the other, the value taken out is
// searched for and is in the file by the profile's own decision. The engine
// names the places of such values (engine.Written.Kept) and the needles that
// may stand there (engine.Needle.Identity), each with whose identity it is, a
// device's or an institution's; a match is passed over only when the two are
// the same and it is the whole value at such a place, the padding of a value
// (PS3.5 6.2) aside. The needle stays searched for, so a copy in any other
// element, or in a longer value of a kept item, is a finding. A form another
// needle also has (the patient's identifier typed as a serial number) is
// passed over only when that needle may stand there too.

// padding are the bytes that pad a value to an even length.
const padding = " \x00"

// keptBytes are the bytes [from, to) of the file of a value kept whole,
// without its padding, and whose identity it is.
type keptBytes struct {
	from, to int64
	identity engine.RetainedIdentity
}

// keepPlaces sets the places of the values kept whole.
func (s *searcher) keepPlaces(places []engine.KeptPlace) {
	if len(places) == 0 {
		return
	}
	s.keptAt = make(map[string]engine.RetainedIdentity, len(places))
	for _, p := range places {
		s.keptAt[p.Path] = p.Identity
	}
}

// keepValue returns whose identity the value of e, at path, is kept for, 0
// when it is at no kept place or not held whole, and notes where its bytes
// are, for the raw search. The elements are read in the order of the file, so
// the ranges are too.
func (s *searcher) keepValue(path string, e *attributes.DataElementValue) engine.RetainedIdentity {
	identity := s.keptAt[path]
	pos := e.Position
	if identity == 0 || e.ValueSkipped || pos.End-pos.ValueOffset != int64(len(e.Value)) {
		return 0
	}
	from := pos.ValueOffset + int64(len(e.Value)-len(bytes.TrimLeft(e.Value, padding)))
	to := pos.ValueOffset + int64(len(bytes.TrimRight(e.Value, padding)))
	if from >= to {
		return 0
	}
	s.keptValues = append(s.keptValues, keptBytes{from, to, identity})
	return identity
}

// keptText reports whether the match text[start:end] of the form at index i
// is the whole of a value kept where it stands, for the identity the form
// names.
func (s *searcher) keptText(i int, text []byte, start, end int) bool {
	return s.keptHere != 0 && s.set.forms[i].identity == s.keptHere &&
		len(bytes.Trim(text[:start], padding)) == 0 && len(bytes.Trim(text[end:], padding)) == 0
}

// keptRaw is keptText for the bytes [off, end) of the file.
func (s *searcher) keptRaw(i int, off, end int64) bool {
	identity := s.set.forms[i].identity
	if identity == 0 {
		return false
	}
	at := sort.Search(len(s.keptValues), func(k int) bool { return s.keptValues[k].from >= off })
	return at < len(s.keptValues) && s.keptValues[at] == keptBytes{off, end, identity}
}
