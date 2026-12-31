// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"slices"
	"strings"
	"unicode"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/query"
)

// The search of a label a person gave for the patient of the file under it.
// The profile removed the patient's values from the file; a person types them
// into a label their own way: without the accents and separators a label
// cannot hold, the names in another order, a date day first, an identifier by
// its number alone. So the label and the value are both taken to letters and
// digits, and compared as whole words where a value is short enough to be in
// an ordinary word.
//
// Only what names the patient is searched for: the names, the identifiers and
// the dates below, and the text lists the tenant wrote itself. A station's
// name, a study's number or a physician's name identifies no patient, and
// studies are labeled by just such values ("S-001-MR1").

// patientNameTags are the attributes whose value is a name of the patient or
// one of the family (PS3.3 C.7.1.1, C.2.2; Table E.1-1 of PS3.15).
var patientNameTags = map[string]bool{
	"00100010": true, // Patient's Name
	"00100012": true, // Name to Use
	"00101001": true, // Other Patient Names
	"00101005": true, // Patient's Birth Name
	"00101060": true, // Patient's Mother's Birth Name
	"00102297": true, // Responsible Person
}

// patientIDTags are the attributes that hold an identifier of the patient, by
// whose number alone a person may write it, and patientNumberTags the numbers
// given to the patient's requests, stays and telephones, which are searched for
// only when they are no short ones: an accession number of 2 names nobody in
// "visit-2".
var (
	patientIDTags = map[string]bool{
		"00100020": true, // Patient ID
		"00101000": true, // Other Patient IDs
		"00101090": true, // Medical Record Locator
	}
	patientNumberTags = map[string]bool{
		"00080050": true, // Accession Number
		"00102154": true, // Patient's Telephone Numbers
		"00102155": true, // Patient's Telecom Information
		"00380010": true, // Admission ID
		"00380060": true, // Service Episode ID
	}
)

// otherPatientIDs is the sequence each of whose identifiers is the patient's
// (0010,1002), at any depth of a needle's path.
const otherPatientIDs = "00101002["

// issuerOfPatientID names who gave an identifier, and no patient.
const issuerOfPatientID = "00100021"

// patientDateGroups are the groups whose dates are the patient's or of the
// patient's studies and visits: those of a device (group 0018) are not.
var patientDateGroups = []string{"0008", "0010", "0032", "0038", "0040"}

const (
	// minInside is the shortest name or identifier looked for inside a word of
	// a label: "ali" is in "validation", "101" in "s-1-01".
	minInside = 4
	// minJoined is that of names joined, whose parts may be of two letters.
	minJoined = 6
	// maxNameWords bounds the orders tried of a name's words.
	maxNameWords = 8
)

// givenResidual returns the level of the first label a person gave (g) that
// names the file's patient, and the kind of the value found, or "" when none
// does. The labels the naming rule made are not looked at here.
func givenResidual(g givenLabels, path label.Path, needles engine.Needles) (level, kind string) {
	for _, l := range []struct {
		level, label string
		given        bool
	}{{"patient", path.Patient, g.patient}, {"study", path.Study, g.study}} {
		if !l.given || l.label == "" {
			continue
		}
		t := typedLabelOf(l.label)
		for _, n := range needles {
			if t.names(n) {
				return l.level, residualKindOf(n.Kind)
			}
		}
	}
	return "", ""
}

// typedLabel is a label as it is searched.
type typedLabel struct {
	// text is the label and bare its letters and digits, in lower case.
	text, bare string
	// words are what its separators part ("s", "001a"), and atoms the runs of
	// letters and of digits in them ("s", "001", "a").
	words, atoms []string
}

func typedLabelOf(l string) typedLabel {
	text := strings.ToLower(l)
	return typedLabel{text: l, bare: bareOf(text), words: wordsOf(text), atoms: atomsOf(text)}
}

// names reports whether the label holds the needle n as a person writes it,
// and n is the patient's.
func (t typedLabel) names(n engine.Needle) bool {
	tag := n.Path[strings.LastIndexByte(n.Path, '/')+1:]
	switch n.Kind {
	case engine.NeedleList:
		return listInLabel(n, t.text)
	case engine.NeedleUID:
		return n.Value != "" && standsAmongDigits(strings.ToLower(t.text), strings.ToLower(n.Value))
	case engine.NeedleDate:
		return len(tag) >= 4 && slices.Contains(patientDateGroups, tag[:4]) && t.holdsDate(n.Value)
	}
	switch {
	case patientNameTags[tag]:
		return t.holdsName(n.Value)
	case patientIDTags[tag] || strings.Contains(n.Path, otherPatientIDs) && tag != issuerOfPatientID:
		return t.holdsNumber(n.Value) || t.holdsDigitsOf(n.Value)
	}
	return patientNumberTags[tag] && len(bareOf(n.Value)) >= minInside && t.holdsNumber(n.Value)
}

// holdsName reports whether a person's name is in the label: a word of it, in
// any component group, or words of it joined in any order. A word of two or
// three letters is found only as a word of the label, since it is in ordinary
// ones, and a single letter not at all: "S-001" names nobody whose name has
// an S. A letter with an accent is taken without it and as it is spelled out.
func (t typedLabel) holdsName(name string) bool {
	for _, v := range []string{spelledOut(name), name} {
		for _, f := range engine.NameForms(v) {
			if words := wordsOf(foldLetters(f.Text)); len(words) > 1 && t.holdsJoined(strings.Join(words, "")) {
				return true
			}
		}
		for _, group := range strings.Split(v, "=") {
			// A word is what spaces part ("o'brien"), and each piece of it.
			var words []string
			for _, w := range strings.FieldsFunc(foldLetters(group), func(r rune) bool { return r == '^' || r == ',' || unicode.IsSpace(r) }) {
				words = append(words, bareOf(w))
				if t.holdsWord(bareOf(w)) || slices.ContainsFunc(wordsOf(w), t.holdsWord) {
					return true
				}
			}
			if t.holdsWordsInAnyOrder(words) {
				return true
			}
		}
	}
	return false
}

// holdsWord reports whether one word of a name is in the label.
func (t typedLabel) holdsWord(w string) bool {
	switch {
	case len(w) < 2 || !strings.ContainsFunc(w, unicode.IsLetter):
		return false
	case len(w) >= minInside:
		return strings.Contains(t.bare, w)
	}
	// "li" is in "li-1" and "li01", and in neither "validation" nor "ali-1".
	return slices.ContainsFunc(t.words, func(l string) bool { return l == w || strings.Trim(l, "0123456789") == w })
}

// holdsWordsInAnyOrder reports whether two or three of a name's words stand
// beside each other in the label, in any order.
func (t typedLabel) holdsWordsInAnyOrder(words []string) bool {
	words = words[:min(len(words), maxNameWords)]
	for i, a := range words {
		for j, b := range words {
			if i == j || a == "" || b == "" {
				continue
			}
			if t.holdsJoined(a + b) {
				return true
			}
			for k, c := range words {
				if k != i && k != j && c != "" && t.holdsJoined(a+b+c) {
					return true
				}
			}
		}
	}
	return false
}

// holdsJoined reports whether the words of a name joined are in the label:
// whole words of it beside each other, or anywhere once long enough. Two
// letters are initials, which name nobody.
func (t typedLabel) holdsJoined(joined string) bool {
	return len(joined) >= minInside-1 && inARow(t.atoms, joined) || len(joined) >= minJoined && strings.Contains(t.bare, joined)
}

// holdsNumber reports whether an identifier is in the label: as the label, as
// whole words of it at any length, or anywhere once it is no short one.
func (t typedLabel) holdsNumber(id string) bool {
	words := wordsOf(foldLetters(id))
	bare := strings.Join(words, "")
	if bare == "" {
		return false
	}
	if t.bare == bare || len(bare) >= minInside && strings.Contains(t.bare, bare) || standInARow(t.words, words) {
		return true
	}
	return slices.ContainsFunc(words, func(w string) bool {
		return len(w) >= minInside && strings.ContainsFunc(w, unicode.IsDigit) && slices.Contains(t.words, w)
	})
}

// holdsDigitsOf reports whether a number of four digits or more in a Patient
// ID is one of the label's, the zeros it starts with counting for nothing:
// "0042" of "HOSP-0042", "123456" of "MRN123456". Zeros dropped, one digit is
// left of "0001", which every count of visits has: that is found only as it is
// written.
func (t typedLabel) holdsDigitsOf(id string) bool {
	for _, d := range atomsOf(foldLetters(id)) {
		if len(d) < minInside || !unicode.IsDigit(rune(d[0])) {
			continue
		}
		short := strings.TrimLeft(d, "0")
		if slices.ContainsFunc(t.atoms, func(a string) bool {
			return a == d || len(short) >= 2 && strings.TrimLeft(a, "0") == short
		}) {
			return true
		}
	}
	return false
}

// holdsDate reports whether a date (DA, or a DT by its day) is in the label in
// a form a person writes it (engine.DateForms), or as its two-digit year,
// month and day. Eight digits are a date wherever they stand; a shorter form
// is one only by itself, since its digits are found in ordinary numbers.
func (t typedLabel) holdsDate(v string) bool {
	forms, _ := engine.DateForms(v)
	if len(v) >= 8 && len(forms) > 0 {
		forms = append(forms, engine.WrittenForm{Text: v[2:8]}, engine.WrittenForm{Text: v[2:4] + "-" + v[4:6] + "-" + v[6:8]})
	}
	for _, f := range forms {
		text := strings.ToLower(f.Text)
		if strings.ContainsFunc(text, func(r rune) bool { return r > unicode.MaxASCII }) {
			continue
		}
		bare, digits := bareOf(text), !strings.ContainsFunc(text, unicode.IsLetter)
		switch {
		case digits && len(bare) == 8 && (f.Edge == engine.EdgeAny || f.Edge == engine.EdgeDigits):
			if strings.Contains(t.bare, bare) {
				return true
			}
		case digits:
			// The parts of the date as they are written, or in one number.
			if standInARow(t.atoms, atomsOf(text)) || len(bare) >= 4 && slices.Contains(t.atoms, bare) && len(bare) == len(digitsPadded(text)) {
				return true
			}
		case inARow(t.atoms, bare):
			return true
		}
	}
	return false
}

// digitsPadded returns the digits of a numeric date with a zero before each
// part of one digit: run together, a date is told from another number only
// when each part has its two.
func digitsPadded(text string) string {
	var b strings.Builder
	for _, a := range atomsOf(text) {
		if len(a) == 1 {
			b.WriteByte('0')
		}
		b.WriteString(a)
	}
	return b.String()
}

// spelledLetters are the letters people spell with two, and stand-ins for
// those query.Fold leaves, which have no accent to take off.
var (
	spelledLetters = strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "Ä", "ae", "Ö", "oe", "Ü", "ue", "ø", "oe", "Ø", "oe", "å", "aa", "Å", "aa")
	plainLetters   = strings.NewReplacer("ø", "o", "æ", "ae", "œ", "oe", "ł", "l", "đ", "d", "ð", "d", "þ", "th", "ı", "i")
)

// spelledOut returns v with the letters people spell with two so spelled.
func spelledOut(v string) string { return spelledLetters.Replace(v) }

// foldLetters returns v in the letters a label can hold, as far as it has them.
func foldLetters(v string) string { return plainLetters.Replace(query.Fold(v)) }

func inWord(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// wordsOf returns the runs of letters and digits in v.
func wordsOf(v string) []string {
	return strings.FieldsFunc(v, func(r rune) bool { return !inWord(r) })
}

// bareOf returns the letters and digits of v, run together.
func bareOf(v string) string { return strings.Join(wordsOf(v), "") }

// atomsOf returns the runs of letters and the runs of digits in v.
func atomsOf(v string) []string {
	var out []string
	last := 0 // 1 a letter, 2 a digit
	for _, r := range v {
		kind := 0
		switch {
		case unicode.IsLetter(r):
			kind = 1
		case unicode.IsDigit(r):
			kind = 2
		}
		if kind != 0 && kind == last {
			out[len(out)-1] += string(r)
		} else if kind != 0 {
			out = append(out, string(r))
		}
		last = kind
	}
	return out
}

// inARow reports whether parts beside each other, joined, are text.
func inARow(parts []string, text string) bool {
	for i := range parts {
		joined := ""
		for _, p := range parts[i:] {
			if joined += p; len(joined) >= len(text) {
				break
			}
		}
		if joined == text && text != "" {
			return true
		}
	}
	return false
}

// standInARow reports whether want is some of parts, beside each other.
func standInARow(parts, want []string) bool {
	for i := 0; len(want) > 0 && i+len(want) <= len(parts); i++ {
		if slices.Equal(parts[i:i+len(want)], want) {
			return true
		}
	}
	return false
}

// standsAmongDigits reports whether v is in text with no digit beside it.
func standsAmongDigits(text, v string) bool {
	digit := func(b byte) bool { return b >= '0' && b <= '9' }
	for from := 0; ; {
		i := strings.Index(text[from:], v)
		if i < 0 {
			return false
		}
		at, end := from+i, from+i+len(v)
		if (at == 0 || !digit(text[at-1])) && (end == len(text) || !digit(text[end])) {
			return true
		}
		from = at + 1
	}
}
