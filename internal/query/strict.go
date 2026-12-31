// SPDX-License-Identifier: Apache-2.0

package query

import (
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/amrshadid/go-dicom/charset"
	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"
)

// A strict reading (Input.Strict) refuses, with a *ReadError, what cannot be
// read for certain and what the plain reading takes for no value, or for a
// value it may not be:
//
//   - an element with bytes that yields no value: a VR that holds no text or
//     number (OB, OW), a length that is no whole number of values, blanks;
//   - a value of an unknown VR (UN) that is not plain text, or that a
//     comparison takes for a number: two bytes of a private number may read
//     as two digits, and a backslash may part its values or belong to it;
//   - text that does not decode: bytes outside the character set declared
//     where they are, or outside the default repertoire where none is or the
//     one declared is not known (PS3.5 6.1.2.3), and control characters no
//     text holds;
//   - a step of the path, or a sequence compared as a value, that is not
//     what the condition takes it for;
//   - a private attribute whose block's creator is missing, or reserved
//     twice with the attribute in both (PS3.5 7.8.1);
//   - a number, a date or a time that is none.
//
// An element that is there with no bytes is absent, in both readings.

// unreadable returns the refusal of the field.
func (r *reading) unreadable(why string) error {
	return &ReadError{Field: FieldString(r.f), Why: why}
}

// notItems answers for an element on the path of a field that is not a
// sequence: nothing below it, and strictly so only when it is empty.
func (r *reading) notItems(elem *dataelem.DataElement) error {
	if !r.strict {
		return nil
	}
	if b, ok := elem.Bytes(); ok && len(b) == 0 {
		return nil
	}
	return r.unreadable("an attribute on its path is not a sequence that can be read")
}

// firstBlock and lastBlock are the blocks a private creator reserves (PS3.5
// 7.8.1).
const firstBlock, lastBlock = 0x10, 0xFF

// findSurely is find for a strict reading. A private attribute by its creator
// is looked for in every block the creator reserves, where find looks in the
// first, and one in a block nobody is said to reserve is refused: it may be
// the creator's.
func (r *reading) findSurely(ds *dataset.Dataset, s Step) (*dataelem.DataElement, error) {
	if FileMeta(r.f) {
		return nil, r.unreadable("it is in the file meta information, of which a condition reads the transfer syntax alone")
	}
	if s.Creator == "" {
		return find(ds, s), nil
	}
	group, want := uint16(s.Tag>>16), strings.TrimSpace(s.Creator) // #nosec G115 -- a group, shifted to its 16 bits.
	var found *dataelem.DataElement
	for block := uint32(firstBlock); block <= lastBlock; block++ {
		elem, ok := ds.Get(tag.New(group, uint16(block<<8|s.Tag&0xFF))) // #nosec G115 -- a block and a byte.
		if !ok {
			continue
		}
		creator := ""
		if c, ok := ds.Get(tag.New(group, uint16(block))); ok { // #nosec G115 -- a block.
			b, ok := c.Bytes()
			// The library puts a mark in the place of what does not
			// decode, so what the file wrote is asked.
			if raw, _, _, read := c.Original(); !ok || !plain(b) || read && !plain(raw) {
				return nil, r.unreadable("the creator of its private block cannot be read")
			}
			creator = strings.Trim(string(b), " \x00")
		}
		switch {
		case creator == "":
			return nil, r.unreadable("a private block with such an attribute names no creator")
		case creator != want:
		case found != nil:
			return nil, r.unreadable("its creator reserves two private blocks that hold it")
		default:
			found = elem
		}
	}
	return found, nil
}

// tagCharacterSet is Specific Character Set (0008,0005).
const tagCharacterSet = tag.Tag(0x00080005)

// declaredIn returns the Specific Character Set in force in ds: the one it
// declares, an empty one the default repertoire, else outer, the one of the
// data set it is an item of (PS3.3 C.12.1.1.2). The library replaces the
// attribute by the UTF-8 it decoded into, so the file's own is asked.
func declaredIn(ds *dataset.Dataset, outer []string) []string {
	if src, ok := ds.SourceEncoding(); ok && len(src.CharacterSet) > 0 {
		return src.CharacterSet
	}
	if e, ok := ds.Get(tagCharacterSet); ok {
		if _, _, _, read := e.Original(); read {
			return nil
		}
	}
	return outer
}

// characterSetVRs are the VRs Specific Character Set applies to (PS3.5
// 6.1.2.3); other text is in the default repertoire whatever it says.
var characterSetVRs = map[string]bool{"SH": true, "LO": true, "UC": true, "ST": true, "LT": true, "UT": true, "PN": true}

// checkValues refuses an element whose values, read as vr, are not for
// certain what it holds.
func (r *reading) checkValues(elem *dataelem.DataElement, vr string, vals []string, declared []string) error {
	b, _ := elem.Bytes()
	if len(b) == 0 {
		return nil
	}
	some := false
	for _, v := range vals {
		if vr == "PN" {
			v = strings.Trim(v, "= ")
		}
		some = some || v != ""
	}
	if !some {
		return r.unreadable("the value cannot be read")
	}
	unknown := vr == "UN" || vr == ""
	if !unknown && !splitVRs[vr] && !textVRs[vr] {
		return nil
	}
	if elem.GetVR() == "UN" || unknown {
		// Never decoded: neither its character set nor its values are known.
		r.guessed = r.guessed || unknown
		if !plain(b) || strings.ContainsAny(string(b), "\x00") || unknown && strings.Contains(string(b), `\`) {
			return r.unreadable("the value's representation is not known, and it is not plain text")
		}
		return nil
	}
	text := string(b)
	if !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError) ||
		strings.ContainsFunc(strings.TrimRight(text, " \x00"), notText) {
		return r.unreadable("the value is not text that can be decoded")
	}
	if raw, _, _, ok := elem.Original(); ok && !plain(raw) {
		// The library decodes what is outside the declared set all the
		// same, by a guess.
		if !characterSetVRs[vr] {
			declared = nil
		}
		if ok, _ := charset.CanEncode(text, declared); !ok {
			return r.unreadable("the value is not in the character set the file declares")
		}
	}
	return nil
}

// plain reports whether b holds bytes of the default repertoire alone, with
// no escape to another set (PS3.5 6.1.2.2, 6.1.2.5).
func plain(b []byte) bool {
	return !slices.ContainsFunc(b, func(c byte) bool { return c >= utf8.RuneSelf || c == 0x1B })
}

// notText reports whether c is a control character no text value holds: all
// but TAB, LF, FF and CR (PS3.5 6.1.3).
func notText(c rune) bool {
	return unicode.IsControl(c) && !strings.ContainsRune("\t\n\f\r", c)
}

// sureOf refuses a comparison whose field was read, but not as what the
// comparison takes it for: a sequence with items has no value to compare,
// and text of an unknown VR may be the bytes of a number.
func (r *reading) sureOf(l *Leaf) error {
	if len(l.Values) == 0 {
		return nil
	}
	if r.items {
		return r.unreadable("it is a sequence, which has no value to compare")
	}
	if r.guessed && slices.ContainsFunc(l.Values, func(v Value) bool {
		_, number := parseNumber(v.Text)
		return number || sortOf(v.Kind) == KindNumber
	}) {
		return r.unreadable("the value's representation is not known, so it cannot be compared with a number")
	}
	return nil
}

// readable reports whether v is of the kind a comparison with a value of
// kind k reads, whole: a number, a date, a time, or both; any text is, for
// text.
func readable(k Kind, v string) bool {
	switch sortOf(k) {
	case KindNumber:
		// Go reads more than PS3.5 6.2 writes (hexadecimal among it).
		_, ok := parseNumber(v)
		return ok && strings.Trim(v, "0123456789+-.eE ") == ""
	case KindDate:
		// A DT's date is read of it too.
		return isDate(v) || isDateTime(v)
	case KindTime:
		return isTime(v)
	case KindDateTime:
		return isDate(v) || isDateTime(v)
	}
	return true
}

// isDate reports whether v is a day of the calendar, as DA writes it or in
// the old form with dots.
func isDate(v string) bool {
	d, ok := normalDate(v)
	if !ok || len(v) != 8 && len(v) != 10 || len(v) == 10 && v[4] != '.' {
		return false
	}
	_, err := time.Parse("20060102", d)
	return err == nil
}

// isTime reports whether v is a time of day, its fraction whole.
func isTime(v string) bool {
	t, ok := normalTime(v)
	return ok && clock(t[:6]) && wholeFraction(v)
}

// isDateTime reports whether v is a DT of a day and a time that are one.
func isDateTime(v string) bool {
	if i := strings.IndexAny(v, "+-"); i >= 0 {
		if zone, ok := digitsOnly(v[i+1:], ""); !ok || len(zone) != 4 {
			return false
		}
		v = v[:i]
	}
	t, ok := normalDateTime(v)
	if !ok || !clock(t[8:14]) || !wholeFraction(v) {
		return false
	}
	_, err := time.Parse("20060102", t[:8])
	return err == nil
}

// clock reports whether HHMMSS is a time of day, a leap second among them
// (PS3.5 6.2, TM).
func clock(hms string) bool {
	return hms[:2] < "24" && hms[2:4] < "60" && hms[4:] <= "60"
}

// wholeFraction reports whether what follows a value's "." is a fraction the
// comparison keeps, which fraction drops otherwise.
func wholeFraction(v string) bool {
	i := strings.IndexByte(v, '.')
	if i < 0 || strings.Count(v, ".") == 2 && len(v) == 10 {
		return true
	}
	d, ok := digitsOnly(v[i+1:], "")
	whole := len(strings.ReplaceAll(v[:i], ":", ""))
	return ok && len(d) >= 1 && len(d) <= MaxFraction && (whole == 6 || whole == 14)
}
