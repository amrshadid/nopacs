// SPDX-License-Identifier: Apache-2.0

package query

import (
	"encoding/binary"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/sequence"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/naming"
)

// Values returns the values of an attribute that a comparison sees in a
// data set, as routing reads them: each value that is not empty, in every
// item of the sequences on the field's path, a person's name once per
// component group. A search writer keeps these values, one row each in a
// multi-valued attribute's values table, so a search compares what routing
// compares. A catalog field has no values here; a value routing cannot
// read is a *ReadError.
func Values(ds *dataset.Dataset, f Field, bigEndian bool) ([]string, error) {
	if f.Catalog != "" || len(f.Path) == 0 || ds == nil {
		return nil, nil
	}
	r := reading{f: f, bigEndian: bigEndian}
	if err := r.collect(ds, f.Path, nil); err != nil {
		return nil, err
	}
	return r.values, nil
}

// Written returns the values of an attribute as the data set writes them, for
// a reader who shows them rather than compares them: every value in its
// order, an empty one kept as "" so each keeps its place (the order of a
// multi-valued attribute carries meaning: Image Type's first value says
// ORIGINAL or DERIVED, PS3.3 C.7.6.1.1.2), and a person's name whole, its
// component groups joined by "=" (PS3.5 6.2.1.2), each trimmed of padding and
// the empty groups at its end left out. Values gives the same values as a
// comparison sees them.
func Written(ds *dataset.Dataset, f Field, bigEndian bool) ([]string, error) {
	if f.Catalog != "" || len(f.Path) == 0 || ds == nil {
		return nil, nil
	}
	r := reading{f: f, bigEndian: bigEndian, whole: true}
	if err := r.collect(ds, f.Path, nil); err != nil {
		return nil, err
	}
	return r.values, nil
}

// reading gathers the values of one field over a data set.
type reading struct {
	f         Field
	bigEndian bool
	// whole keeps every value in place and a person's name whole (Written).
	whole bool
	// strict refuses what cannot be read for certain, where it is no value
	// otherwise (Input.Strict, strict.go).
	strict bool
	// file reads a field that says how the file was written as the file
	// declared it (asWritten), and asked says that only whether there is a
	// value is asked, not which: both for a condition.
	file, asked bool
	values      []string
	present     bool
	// guessed says a value was read as text though its element's VR is not
	// known (UN), and items that the field names a sequence with items: what
	// a strict comparison refuses (sureOf).
	guessed, items bool
}

// collect gathers the values at path in ds and, through a sequence, in each
// of its items. declared is the character set in force around ds, which a
// strict reading alone asks.
func (r *reading) collect(ds *dataset.Dataset, path []Step, declared []string) error {
	if len(path) == 1 {
		if vals, ok := r.asWritten(ds); ok {
			if r.strict && slices.ContainsFunc(vals, func(v string) bool { return !plain([]byte(v)) || strings.ContainsFunc(v, notText) }) {
				return r.unreadable("the value is not plain text")
			}
			r.keep(vals, "UI")
			return nil
		}
	}
	elem := find(ds, path[0])
	if r.strict {
		declared = declaredIn(ds, declared)
		var err error
		if elem, err = r.findSurely(ds, path[0]); err != nil {
			return err
		}
	}
	if elem == nil {
		return nil
	}
	seq, isSeq := elem.GetValue().(*sequence.Sequence)
	if len(path) > 1 {
		if !isSeq {
			return r.notItems(elem)
		}
		for _, it := range seq.Items() {
			item, ok := it.(*dataset.Dataset)
			if !ok || item == nil {
				if r.strict {
					return r.unreadable("an item of the sequence cannot be read")
				}
				continue
			}
			if err := r.collect(item, path[1:], declared); err != nil {
				return err
			}
		}
		return nil
	}
	if isSeq {
		r.present = r.present || seq.Length() > 0
		r.items = r.items || seq.Length() > 0
		return nil
	}
	if r.asked && !r.f.Indexed && holds(elem, path[0]) {
		r.present = true
		return nil
	}
	vals, vr, err := r.elementValues(elem, path[0])
	if err != nil {
		return err
	}
	if r.strict {
		if err := r.checkValues(elem, vr, vals, declared); err != nil {
			return err
		}
	}
	r.keep(vals, vr)
	return nil
}

// keep adds the values of one element of the VR, those the field asks for.
func (r *reading) keep(vals []string, vr string) {
	if r.f.Indexed {
		if r.f.Index >= len(vals) {
			return
		}
		vals = vals[r.f.Index : r.f.Index+1]
	}
	for _, v := range vals {
		if r.whole {
			if vr == "PN" {
				v = WholeName(v)
			}
			r.values = append(r.values, v)
			r.present = r.present || v != ""
			continue
		}
		if vr == "PN" {
			r.addGroups(v)
			continue
		}
		if v != "" {
			r.values = append(r.values, v)
			r.present = true
		}
	}
}

// addGroups adds the component groups of a person's name that are not
// empty, each a value: a name is written once per group, alphabetic,
// ideographic and phonetic, separated by "=" (PS3.5 6.2.1.2), and a
// comparison matches a name by any of them, as PS3.4 C.2.2.2.1 lets a
// matching key be written in any group. A search keeps the same groups,
// one row each, so search and routing match a name alike.
func (r *reading) addGroups(name string) {
	for _, g := range NameGroups(name) {
		if g != "" {
			r.values = append(r.values, g)
			r.present = true
		}
	}
}

// WholeName returns one value of a person's name with each component group
// trimmed of padding and the empty groups at its end left out: "" for a name
// with no group that is not empty. A group in the middle stays, empty, so
// each group keeps its place (alphabetic, ideographic, phonetic, PS3.5
// 6.2.1.2): "=山田^太郎" is a name with only its ideographic group.
func WholeName(name string) string {
	groups := NameGroups(name)
	for len(groups) > 0 && groups[len(groups)-1] == "" {
		groups = groups[:len(groups)-1]
	}
	return strings.Join(groups, "=")
}

// NameGroups returns the component groups of a person's name, each trimmed
// of padding, in their places: alphabetic, ideographic, phonetic (PS3.5
// 6.2.1.2). A group may be empty.
func NameGroups(name string) []string {
	groups := strings.Split(name, "=")
	for i, g := range groups {
		groups[i] = naming.TrimValue("PN", g)
	}
	return groups
}

// find returns the element a step names in ds, nil when ds has none. A
// private tag by creator is found in the block the data set reserves for
// that creator in the step's group (PS3.5 7.8.1), as go-dicom finds it.
func find(ds *dataset.Dataset, s Step) *dataelem.DataElement {
	if s.Creator == "" {
		e, ok := ds.Get(tag.Tag(s.Tag))
		if !ok {
			return nil
		}
		return e
	}
	e, err := ds.GetPrivateItem(uint16(s.Tag>>16), uint8(s.Tag&0xFF), s.Creator) // #nosec G115 -- a group and a byte, masked.
	if err != nil {
		return nil
	}
	return e
}

// splitVRs are the text VRs whose value may hold several values separated
// by a backslash (PS3.5 6.2: LT, ST, UT and UR hold one value, in which a
// backslash is a character).
var splitVRs = map[string]bool{
	"AE": true, "AS": true, "CS": true, "DA": true, "DS": true, "DT": true, "IS": true,
	"LO": true, "PN": true, "SH": true, "TM": true, "UC": true, "UI": true,
}

// textVRs are the VRs whose value is text.
var textVRs = map[string]bool{"LT": true, "ST": true, "UT": true, "UR": true}

// elementValues returns an element's values as text: text split into its
// values and trimmed of padding (naming.TrimValue), a binary number written
// in decimal, an attribute tag as GGGGEEEE; a value of VR UN, which a
// private element of an implicit-VR file is, read as text when it is
// UTF-8 with no NUL; nothing for other bytes. It returns the VR the values
// were read by.
func (r *reading) elementValues(elem *dataelem.DataElement, s Step) ([]string, string, error) {
	b, ok := elem.Bytes()
	if !ok {
		return nil, "", &ReadError{Field: FieldString(r.f), Why: "the value is not held in memory"}
	}
	if len(b) > MaxReadLength {
		return nil, "", &ReadError{Field: FieldString(r.f), Why: "the value is longer than " + strconv.Itoa(MaxReadLength) + " bytes"}
	}
	vr := vrOf(elem, s)
	switch {
	case splitVRs[vr]:
		parts := strings.Split(string(b), `\`)
		for i, p := range parts {
			parts[i] = naming.TrimValue(vr, p)
		}
		return parts, vr, nil
	case textVRs[vr]:
		return []string{naming.TrimValue(vr, string(b))}, vr, nil
	case vr == "UN" || vr == "":
		t := strings.TrimRight(string(b), " \x00")
		if !utf8.ValidString(t) || strings.ContainsRune(t, 0) {
			return nil, vr, nil
		}
		return []string{strings.TrimLeft(t, " ")}, vr, nil
	}
	return r.binary(vr, b), vr, nil
}

// vrOf returns the VR an element's value is read by.
func vrOf(elem *dataelem.DataElement, s Step) string {
	vr := string(elem.GetVR())
	if (vr == "UN" || vr == "") && s.Creator == "" && (s.Tag>>16)%2 == 0 {
		// PS3.5 6.2.2: UN is a VR the writer did not know, not the
		// attribute's; the dictionary knows it.
		if d := tag.Tag(s.Tag).GetVR(); d != "" && !strings.Contains(d, " or ") {
			vr = d
		}
	}
	return vr
}

// binary returns the values of a binary VR in decimal (US, SS, UL, SL, UV,
// SV, FL, FD) or as GGGGEEEE (AT); nothing for the others.
func (r *reading) binary(vr string, b []byte) []string {
	var order binary.ByteOrder = binary.LittleEndian
	if r.bigEndian {
		order = binary.BigEndian
	}
	width := map[string]int{"US": 2, "SS": 2, "UL": 4, "SL": 4, "FL": 4, "AT": 4, "UV": 8, "SV": 8, "FD": 8}[vr]
	if width == 0 || len(b)%width != 0 {
		return nil
	}
	out := make([]string, 0, len(b)/width)
	for i := 0; i+width <= len(b); i += width {
		w := b[i : i+width]
		var s string
		switch vr {
		case "US":
			s = strconv.FormatUint(uint64(order.Uint16(w)), 10)
		case "SS":
			s = strconv.FormatInt(int64(int16(order.Uint16(w))), 10) // #nosec G115 -- reinterpreting the 16 bits as signed is what SS means.
		case "UL":
			s = strconv.FormatUint(uint64(order.Uint32(w)), 10)
		case "SL":
			s = strconv.FormatInt(int64(int32(order.Uint32(w))), 10) // #nosec G115 -- reinterpreting the 32 bits as signed is what SL means.
		case "UV":
			s = strconv.FormatUint(order.Uint64(w), 10)
		case "SV":
			s = strconv.FormatInt(int64(order.Uint64(w)), 10) // #nosec G115 -- reinterpreting the 64 bits as signed is what SV means.
		case "FL":
			s = strconv.FormatFloat(float64(math.Float32frombits(order.Uint32(w))), 'g', -1, 32)
		case "FD":
			s = strconv.FormatFloat(math.Float64frombits(order.Uint64(w)), 'g', -1, 64)
		case "AT":
			s = hex4(uint32(order.Uint16(w[:2]))) + hex4(uint32(order.Uint16(w[2:])))
		}
		out = append(out, s)
	}
	return out
}

// parseNumber reads a value as a number: an IS or DS value, or a binary
// number written in decimal. A value that is not one (a malformed DS)
// matches no number.
func parseNumber(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, false
	}
	return f, true
}

// digitsOnly returns s without the separators an old form of a date or
// time holds (ACR-NEMA's 2004.01.19 and 10:12:00, which PS3.5 6.2 notes
// some writers still use), or false when it holds anything else.
func digitsOnly(s string, seps string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case isDigit(c):
			b.WriteByte(c)
		case strings.IndexByte(seps, c) >= 0:
		default:
			return "", false
		}
	}
	return b.String(), true
}

// normalDate reads a DA value, or the date of a DT value, as YYYYMMDD: the
// first eight characters when they are digits, or the old form 2004.01.19.
func normalDate(s string) (string, bool) {
	if len(s) >= 8 {
		if d, ok := digitsOnly(s[:8], ""); ok {
			return d, true
		}
	}
	if len(s) == 10 && s[4] == '.' && s[7] == '.' {
		if d, ok := digitsOnly(s, "."); ok && len(d) == 8 {
			return d, true
		}
	}
	return "", false
}

// MaxFraction is the most digits of a fraction of a second a TM or DT value
// holds (PS3.5 6.2: "FFFFFF", a millionth of a second).
const MaxFraction = 6

// fraction returns the fraction of a second written after a value's ".", as
// a column keeps it: "." and its digits without the zeros at their end, ""
// for none (".000" is the whole second, so 10:15:00.000 and 10:15:00 are one
// time). A fraction that is not one to MaxFraction digits is dropped, as
// readers of a malformed value do, rather than making the time unreadable.
func fraction(f string) string {
	if f == "" || len(f) > MaxFraction {
		return ""
	}
	for i := 0; i < len(f); i++ {
		if !isDigit(f[i]) {
			return ""
		}
	}
	if f = strings.TrimRight(f, "0"); f == "" {
		return ""
	}
	return "." + f
}

// splitFraction returns s before its first "." and the fraction after it.
func splitFraction(s string) (whole, frac string) {
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return s[:i], s[i+1:]
	}
	return s, ""
}

// normalTime reads a TM value as HHMMSS, with its fraction of a second when
// it has one (HHMMSS.FFFFFF, the zeros at its end left out): the parts it
// leaves out are zero (PS3.5 6.2, TM: "HH", "HHMM" and "HHMMSS" are each a
// time), and a fraction is kept only after the seconds, the one place TM
// allows it. A time with a fraction sorts after the whole second and before
// the next one as text too ("101500" < "101500.25" < "101501"), so a range
// of the column is a range in time.
func normalTime(s string) (string, bool) {
	s, f := splitFraction(s)
	d, ok := digitsOnly(s, ":")
	if !ok || len(d) == 0 || len(d) > 6 || len(d)%2 != 0 {
		return "", false
	}
	if len(d) < 6 {
		return d + "000000"[len(d):], true
	}
	return d + fraction(f), true
}

// normalDateTime reads a DT value, or a DA value, as YYYYMMDDHHMMSS, with its
// fraction of a second when it has one, as normalTime keeps it: the parts it
// leaves out are zero (a year alone is its first day), its offset from UTC
// dropped (PS3.5 6.2, DT).
func normalDateTime(s string) (string, bool) {
	if len(s) == 10 && s[4] == '.' && s[7] == '.' {
		d, ok := normalDate(s)
		return d + "000000", ok
	}
	if i := strings.IndexAny(s, "+-"); i >= 0 {
		s = s[:i]
	}
	s, f := splitFraction(s)
	d, ok := digitsOnly(s, "")
	if !ok || len(d) < 4 || len(d) > 14 || len(d)%2 != 0 {
		return "", false
	}
	if len(d) < 8 {
		return (d + "0101")[:8] + "000000", true
	}
	if len(d) < 14 {
		return d + "00000000000000"[len(d):], true
	}
	return d + fraction(f), true
}
