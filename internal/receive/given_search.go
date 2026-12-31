// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"slices"
	"strings"
	"time"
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
// whose number alone a person may write it (Patient ID in the Other Patient
// IDs Sequence (0010,1002) too, and nothing else there: an issuer names who
// gave an identifier, and no patient), and patientNumberTags the numbers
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
		"00402017": true, // Filler Order Number / Imaging Service Request
	}
	// orderNumberTags are those of patientNumberTags that number an order.
	orderNumberTags = map[string]bool{"00080050": true, "00402017": true}
)

// patientBirthDate is the date people write shortest, "1-2-1970".
const patientBirthDate = "00100030"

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
	// nameComponents are the components of a name that name a person: family,
	// given and middle. The prefix and suffix after them (PS3.5 6.2.1.1) are
	// titles, and MR is a scanner too.
	nameComponents = 3
	// maxSiteDigits is the most digits of the number of a site ("SITE01").
	maxSiteDigits = 3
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
		return len(tag) >= 4 && slices.Contains(patientDateGroups, tag[:4]) && t.holdsDate(n.Value, tag == patientBirthDate)
	}
	switch {
	case patientNameTags[tag]:
		return t.holdsName(n.Value)
	case patientIDTags[tag]:
		return t.holdsPatientID(n.Value)
	}
	if !patientNumberTags[tag] || len(bareOf(n.Value)) < minInside {
		return false
	}
	if orderNumberTags[tag] {
		return t.holdsOrderNumber(n.Value)
	}
	return t.holdsNumber(n.Value)
}

// holdsName reports whether a person's name is in the label: a word of it, in
// any component group, or words of it joined in any order. A word of two or
// three letters is found only as letters that stand by themselves, since it is
// in ordinary words, or with the initial of the other name; and a single
// letter not at all: "S-001" names nobody whose name has an S. A letter with
// an accent is taken without it and as it is spelled out.
func (t typedLabel) holdsName(name string) bool {
	name = personOf(name)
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
			if t.holdsWordsInAnyOrder(words) || t.holdsWithInitial(words) {
				return true
			}
		}
	}
	return false
}

// personOf returns the components of a name that name the person, of every
// component group.
func personOf(name string) string {
	groups := strings.Split(name, "=")
	for i, g := range groups {
		if parts := strings.Split(g, "^"); len(parts) > nameComponents {
			groups[i] = strings.Join(parts[:nameComponents], "^")
		}
	}
	return strings.Join(groups, "=")
}

// holdsWord reports whether one word of a name is in the label.
func (t typedLabel) holdsWord(w string) bool {
	switch {
	case len(w) < 2 || !strings.ContainsFunc(w, unicode.IsLetter):
		return false
	case len(w) >= minInside:
		// A name stored with its umlaut spelled out is written with none too.
		plain := plainUmlauts.Replace(w)
		return strings.Contains(t.bare, w) || len(plain) >= minInside && strings.Contains(t.bare, plain)
	}
	// "li" is in "li-1", "s1li" and "ptli", and in neither "validation" nor
	// "ali-1".
	return slices.Contains(t.words, w) || slices.ContainsFunc(t.atoms, func(a string) bool { return a == w || a == patientPrefix+w })
}

// patientPrefix is what people write before a patient's name or number, run
// together with it.
const patientPrefix = "pt"

// holdsWithInitial reports whether a short surname, the first of a name's
// words, stands in the label with the initial of another of them beside it
// ("jlee", "leej"). A longer one is found wherever it is.
func (t typedLabel) holdsWithInitial(words []string) bool {
	if len(words) < 2 || len(words[0]) < 2 || len(words[0]) >= minInside {
		return false
	}
	return slices.ContainsFunc(words[1:min(len(words), maxNameWords)], func(w string) bool {
		if w == "" {
			return false
		}
		initial := string([]rune(w)[:1])
		return slices.Contains(t.atoms, initial+words[0]) || slices.Contains(t.atoms, words[0]+initial)
	})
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
	return t.holdsWhole(id) || slices.ContainsFunc(wordsOf(foldLetters(id)), t.holdsNumberedWord)
}

// holdsWhole is holdsNumber of the identifier whole.
func (t typedLabel) holdsWhole(id string) bool {
	words := wordsOf(foldLetters(id))
	bare := strings.Join(words, "")
	return bare != "" && (t.bare == bare || len(bare) >= minInside && strings.Contains(t.bare, bare) || standInARow(t.words, words))
}

// holdsNumberedWord reports whether a word of an identifier that has a digit,
// and is no short one or a year, is a word of the label.
func (t typedLabel) holdsNumberedWord(w string) bool {
	return len(w) >= minInside && !isYear(w) && strings.ContainsFunc(w, unicode.IsDigit) && slices.Contains(t.words, w)
}

// holdsPatientID is holdsNumber of an identifier of the patient, whose number
// alone people write, with the zeros it starts with or without them: "0042" of
// "HOSP-0042", "123" of "A123". Zeros dropped, one digit is left of
// "PID-0001", which every count of visits has: that is found only with its
// letters ("pid-1") or as it is written. The number of a site or of a year
// before the patient's own ("SITE01-0007", "2025-00123") is on the labels of
// everyone there or of that year, and does not count alone.
//
// An identifier is as long as its file made it: what is asked of the whole of
// it is asked once, never for each of its words.
func (t typedLabel) holdsPatientID(id string) bool {
	if t.holdsWhole(id) || t.holdsRun(id) {
		return true
	}
	words := wordsOf(foldLetters(id))
	all := atomsOf(strings.Join(words, "-"))
	if t.holdsJoinedDigits(all) {
		return true
	}
	numbered := hasOwnNumber(all)
	for i, w := range words {
		if i == 0 && isSite(w, words[1:]) {
			continue
		}
		numbers := slices.DeleteFunc(atomsOf(w), func(a string) bool { return !isNumber(a) || isYear(a) && numbered })
		if len(numbers) > 0 && t.holdsNumberedWord(w) || slices.ContainsFunc(numbers, t.holdsDigits) {
			return true
		}
	}
	return false
}

// holdsOrderNumber is holdsNumber of the number of an order, whose digits
// people write without the letters before them: each run of them, or all
// joined, once no short one is left without the zeros it starts with. A year
// is no order's.
func (t typedLabel) holdsOrderNumber(id string) bool {
	if t.holdsNumber(id) {
		return true
	}
	all := atomsOf(foldLetters(id))
	return t.holdsJoinedDigits(all) || slices.ContainsFunc(all, func(a string) bool {
		return isNumber(a) && !isYear(a) && len(noZeros(a)) >= minInside && t.holdsDigits(a)
	})
}

// holdsJoinedDigits reports whether the digits of an identifier's atoms, run
// together, are in the label as numbers beside each other, run together too:
// "123456" of "MRN 123-456". Without the zeros they start with, fewer than
// four are found in ordinary labels ("S-1-01"), and so is a year.
func (t typedLabel) holdsJoinedDigits(atoms []string) bool {
	var b strings.Builder
	for _, a := range atoms {
		if isNumber(a) {
			b.WriteString(a)
		}
	}
	want := noZeros(b.String())
	if len(want) < minInside || isYear(want) {
		return false
	}
	for i := range t.atoms {
		joined := ""
		for _, a := range t.atoms[i:] {
			if !isNumber(a) {
				break
			}
			if joined += a; noZeros(joined) == want {
				return true
			}
		}
	}
	return false
}

// holdsDigits reports whether a run of digits of an identifier is one of the
// label's: the same but for the zeros before it, with two digits or more left,
// or as it is written once it is no short one.
func (t typedLabel) holdsDigits(d string) bool {
	short := noZeros(d)
	return slices.ContainsFunc(t.atoms, func(a string) bool {
		return a == d && len(d) >= minInside || len(short) >= 2 && isNumber(a) && noZeros(a) == short
	})
}

// holdsRun reports whether an identifier whole, letters and number, is some
// atoms of the label beside each other, the zeros its numbers start with
// counting for nothing: "pid1" of "PID-0001". One of digits alone is taken
// apart only when it is no short one: "12-345" is 0012345, and "S-1-01" is not
// 101.
func (t typedLabel) holdsRun(id string) bool {
	want := plainNumbers(bareOf(foldLetters(id)))
	if len(want) < 2 || isNumber(want) && len(want) < minInside {
		return false
	}
	for i := range t.atoms {
		joined := ""
		for _, a := range t.atoms[i:] {
			if joined += a; plainNumbers(joined) == want {
				return true
			}
		}
	}
	return false
}

// plainNumbers returns v, letters and digits, with no zeros before a number.
func plainNumbers(v string) string {
	atoms := atomsOf(v)
	for i, a := range atoms {
		if isNumber(a) {
			atoms[i] = noZeros(a)
		}
	}
	return strings.Join(atoms, "")
}

// noZeros returns a number without the zeros before it; "0" for none left.
func noZeros(d string) string {
	if short := strings.TrimLeft(d, "0"); short != "" {
		return short
	}
	return "0"
}

// isNumber reports whether an atom is a run of digits.
func isNumber(atom string) bool {
	return atom != "" && !strings.ContainsFunc(atom, func(r rune) bool { return !unicode.IsDigit(r) })
}

// isYear reports whether a run of digits is plausibly a year.
func isYear(d string) bool { return len(d) == 4 && (d[:2] == "19" || d[:2] == "20") }

// hasOwnNumber reports whether an identifier's atoms have a number that is no
// year.
func hasOwnNumber(atoms []string) bool {
	return slices.ContainsFunc(atoms, func(a string) bool { return isNumber(a) && !isYear(a) })
}

// isSite reports whether w, the word an identifier starts with, is a site's:
// letters and a short number, with a longer number in what comes after it.
func isSite(w string, after []string) bool {
	atoms := atomsOf(w)
	if len(atoms) != 2 || isNumber(atoms[0]) || len(atoms[1]) > maxSiteDigits {
		return false
	}
	return slices.ContainsFunc(atomsOf(strings.Join(after, "-")), func(a string) bool { return isNumber(a) && len(a) > len(atoms[1]) })
}

// holdsDate reports whether a date (DA, or a DT by its day) is in the label in
// a form a person writes it (engine.DateForms), or as its two-digit year,
// month and day, or with the year first and the day before the month or the
// month by its name. Eight digits are a date wherever they stand; a shorter
// form is one only by itself, since its digits are found in ordinary numbers.
// In numbers alone, a day or a month of one digit counts only for the birth
// date, and beside a year of four: "S-1-1-25" is a count, and studies of
// everyone fall on one day. A year, or a year and month, is no date.
func (t typedLabel) holdsDate(v string, birth bool) bool {
	forms, _ := engine.DateForms(v)
	if len(v) >= 8 && len(forms) > 0 {
		forms = append(forms, engine.WrittenForm{Text: v[2:8]}, engine.WrittenForm{Text: v[2:4] + "-" + v[4:6] + "-" + v[6:8]})
		if day, err := time.Parse("20060102", v[:8]); err == nil {
			for _, f := range []string{"2006-Jan-02", "2006-Jan-2", "2006-January-02", "2006-January-2", "2006-02-01", "2006-2-1"} {
				forms = append(forms, engine.WrittenForm{Text: day.Format(f)})
			}
		}
	}
	for _, f := range forms {
		text := strings.ToLower(f.Text)
		if strings.ContainsFunc(text, func(r rune) bool { return r > unicode.MaxASCII }) {
			continue
		}
		bare, digits := bareOf(text), !strings.ContainsFunc(text, unicode.IsLetter)
		short := digits && len(bare) != len(digitsPadded(text))
		switch {
		case short && !(birth && slices.ContainsFunc(atomsOf(text), func(a string) bool { return len(a) == 4 })):
		case digits && len(bare) == 8 && (f.Edge == engine.EdgeAny || f.Edge == engine.EdgeDigits):
			if strings.Contains(t.bare, bare) {
				return true
			}
		case digits:
			// The parts of the date as they are written, or in one number.
			if standInARow(t.atoms, atomsOf(text)) || len(bare) >= 4 && slices.Contains(t.atoms, bare) && !short {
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
	plainUmlauts   = strings.NewReplacer("ae", "a", "oe", "o", "ue", "u")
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
	from, last := 0, 0 // 1 a letter, 2 a digit
	for i, r := range v {
		kind := 0
		switch {
		case unicode.IsLetter(r):
			kind = 1
		case unicode.IsDigit(r):
			kind = 2
		}
		if kind == last {
			continue
		}
		if last != 0 {
			out = append(out, v[from:i])
		}
		from, last = i, kind
	}
	if last != 0 {
		out = append(out, v[from:])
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
