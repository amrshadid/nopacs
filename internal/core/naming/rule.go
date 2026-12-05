// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"slices"
	"strconv"
)

// The bounds of a rule and of what it reads. A template longer than 256
// bytes cannot make a label of 128; a pattern of 1 KiB is ample for any
// convention typed into a scanner and keeps the compiled program small; 64
// KiB holds the longest Patient Comments or Image Comments (LT, 10240
// characters, PS3.5 6.2) in any character set, and a value past it is
// refused, not cut. Eight extractors read eight attributes, more than any
// convention seen spreads its words over; sixteen placeholders fill a
// template of 128 characters with words of eight.
const (
	MaxTemplateLength = 256
	MaxPatternLength  = 1024
	MaxValueLength    = 64 << 10
	MaxExtractors     = 8
	MaxPlaceholders   = 16
	MaxDefaultLength  = 64
)

// Attributes gives the rule the attributes of one data set. The caller
// implements it over the data set it decoded.
type Attributes interface {
	// Lookup returns the value of the attribute with tag t as text, with
	// the padding PS3.5 6.2 says is not part of the value removed, and
	// whether the data set holds the attribute at all. A data set that
	// holds it with no value returns "" and true.
	Lookup(t Tag) (value string, present bool)
}

// Spec is a rule in its written form, as a person sets it on a receiver and
// the server stores it.
type Spec struct {
	// Patient, Study and Series are the templates of the three labels.
	Patient, Study, Series string
	// Extractors take named parts out of attributes for the templates to
	// use, at most MaxExtractors; none when the rule reads attributes whole.
	Extractors []Extractor
}

// Extractor is a regular expression over one attribute whose named groups
// are parts a template may use.
type Extractor struct {
	// Attribute names the attribute read: a keyword, a tag (gggg,eeee), or
	// a private tag by its creator (gggg,"CREATOR",ee), as a routing
	// condition writes one.
	Attribute string
	// Pattern is a regular expression of RE2 with named groups
	// (?P<name>...), which must match the attribute's whole value.
	Pattern string
	// Optional makes an attribute that is missing, empty or not matched
	// give empty parts, which each template must give a default for,
	// rather than hold the file.
	Optional bool
}

// Equal reports whether s and o are the same written rule.
func (s Spec) Equal(o Spec) bool {
	return s.Patient == o.Patient && s.Study == o.Study && s.Series == o.Series && slices.Equal(s.Extractors, o.Extractors)
}

// Clone returns a copy of s that shares no slice with it.
func (s Spec) Clone() Spec {
	s.Extractors = slices.Clone(s.Extractors)
	return s
}

// DefaultSpec returns the rule a receiver has until one is set: patient
// pat-{#PatientIdentity}, study stu-{#StudyInstanceUID}, series
// ser-{#SeriesInstanceUID}.
//
// The patient is the keyed hash of the file's patient identity
// (PatientIdentity): its Patient ID with the issuer that gave it, or with
// the receiver's namespace when the file names none, since a Patient ID is
// unique only within its issuer (PS3.3 C.7.1.1), and two patients of two
// hospitals given one Patient ID must not become one patient. A file that
// names no issuer, through a receiver of the default namespace, has the
// label the keyed hash of its Patient ID alone gave before issuers were
// told apart (PatientIdentity.Key).
//
// Every label is a keyed hash, so by default no label, and so no storage
// key, list or event that carries one, holds an identifier the sender
// gave: a Patient ID is often a hospital's record number, and a UID can be
// traced back to the site and the scanner that made it. The same value
// under the same tenant's key always gives the same label, so a late file
// lands where the first did. A site that wants readable labels writes its
// own rule, and its labels are then exactly as identifying as that rule.
//
// A default may lean only on attributes every instance must carry with a
// value: Study Instance UID and Series Instance UID are Type 1 (PS3.3
// C.7.2.1 and C.7.3.1), so a well-formed file always gives a study and a
// series label. Study Date and Series Number are Type 2 and may be empty, and
// a default built on them would send whole studies to quarantine for no
// fault of the data. Patient ID is Type 2 as well (PS3.3 C.7.1.1), but a
// patient's label has to come from somewhere, and a file that names no
// patient is a real reason to hold it for a person.
func DefaultSpec() Spec {
	return Spec{
		Patient: "pat-{#" + IdentityPlaceholder + "}",
		Study:   "stu-{#StudyInstanceUID}",
		Series:  "ser-{#SeriesInstanceUID}",
	}
}

// Default returns the parsed DefaultSpec. It panics if DefaultSpec does not
// parse, which its test rules out.
func Default() *Rule {
	r, err := Parse(DefaultSpec())
	if err != nil {
		panic(err)
	}
	return r
}

// Rule is a parsed naming rule. It is not changed once made, so it is safe
// for concurrent use.
type Rule struct {
	spec       Spec
	templates  [3]template
	extractors []extractor
	// partOf gives the index in extractors of each part an extractor
	// takes.
	partOf    map[string]int
	namespace string
}

// Spec returns the written form the rule was parsed from.
func (r *Rule) Spec() Spec { return r.spec.Clone() }

// WithNamespace returns the rule under the receiver's namespace ns (empty
// for the tenant's default): the namespace of the patient identity of a
// file that names no issuer (PatientIdentity.Namespace). The rule itself is
// not changed.
func (r *Rule) WithNamespace(ns string) *Rule {
	out := *r
	out.namespace = ns
	return &out
}

// Namespace returns the namespace WithNamespace gave the rule.
func (r *Rule) Namespace() string { return r.namespace }

// SyntaxError is a rule refused as written. Its text may show the rule,
// which is configuration, never a value read from a file.
type SyntaxError struct {
	// Field is "patient", "study" or "series" for a template, "extractor
	// N" (from 1) for an extractor, or "parts" for the parts given from
	// outside the file.
	Field string
	// Offset is the byte offset in the field where the fault was found,
	// or -1 when the fault is not at one place.
	Offset int
	// Msg says what is wrong.
	Msg string
	// Fix says how to write it instead, empty when the message says it.
	Fix string
}

// Error returns the field, the offset, the fault and its fix.
func (e *SyntaxError) Error() string {
	s := "the " + e.Field + " template"
	switch e.Field {
	case "patient", "study", "series":
	default:
		s = e.Field
	}
	if e.Offset >= 0 {
		s += " at offset " + strconv.Itoa(e.Offset)
	}
	s += ": " + e.Msg
	if e.Fix != "" {
		s += "; " + e.Fix
	}
	return s
}

// levels are the templates' levels, in the order of Rule.templates.
var levels = [3]string{"patient", "study", "series"}

// Parse returns the rule written as s, or a *SyntaxError. Everything that
// can be checked without a file is checked here, so a rule that parses
// fails on a file only because of that file's values.
func Parse(s Spec) (*Rule, error) { return ParseWithParts(s, nil) }

// ParseWithParts is Parse for a rule whose templates may also use parts
// given from outside the file's attributes, named by given: the parts an
// import's layout takes from a file's path, and the one its map gives.
// A template part is then an extractor's when an extractor has a group of
// that name, else a given one; a name an extractor and given both hold is
// refused, since one placeholder would have two sources, and so is a
// template part neither has. That is how a rule that uses a part its
// receiver's layout never gives is refused when it is set, not on a file.
func ParseWithParts(s Spec, given []string) (*Rule, error) {
	r := &Rule{spec: s.Clone(), partOf: map[string]int{}}
	if err := r.parseExtractors(s.Extractors); err != nil {
		return nil, err
	}
	gave, err := givenSet(given, r.partOf)
	if err != nil {
		return nil, err
	}
	used := make([]bool, len(r.extractors))
	for i, text := range []string{s.Patient, s.Study, s.Series} {
		t, err := parseTemplate(levels[i], text)
		if err != nil {
			return nil, err
		}
		for j, p := range t.pieces {
			if p.part == "" {
				continue
			}
			if gave[p.part] {
				t.pieces[j].given = true
				continue
			}
			x, ok := r.partOf[p.part]
			if !ok {
				return nil, r.unknownPart(t.level, p, given)
			}
			t.pieces[j].ext = x
			used[x] = true
			if err := r.checkPart(t.level, t.pieces[j]); err != nil {
				return nil, err
			}
		}
		r.templates[i] = t
	}
	for i, u := range used {
		if !u {
			return nil, &SyntaxError{Field: extractorField(i), Offset: -1, Msg: "no template uses a part of it",
				Fix: "use one of its parts (" + joinParts(r.extractors[i].names) + ") in a template, or remove the extractor"}
		}
	}
	return r, nil
}

// unknownPart is the refusal of a template's part that no extractor and no
// given part holds.
func (r *Rule) unknownPart(level string, p piece, given []string) error {
	if len(r.extractors) == 0 && len(given) == 0 {
		return &SyntaxError{Field: level, Offset: p.off, Msg: "{" + p.part +
			"} names a part of an extractor, and the rule has none (part names start with a lower case letter; attribute keywords with an upper case one)",
			Fix: "add an extractor with a group (?P<" + p.part + ">...), or write the attribute's keyword"}
	}
	var names []string
	for _, x := range r.extractors {
		names = append(names, x.names...)
	}
	return &SyntaxError{Field: level, Offset: p.off, Msg: "{" + p.part + "} is not a named group of an extractor" + givenHint(given),
		Fix: "the extractors' parts are " + joinParts(names)}
}

// joinParts writes part names as a person reads them in a fix.
func joinParts(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	s := ""
	for i, n := range names {
		if i > 0 {
			s += ", "
		}
		s += "{" + n + "}"
	}
	return s
}

// Hashes reports whether the rule has a {#...} placeholder, and so needs a
// Hasher to make labels.
func (r *Rule) Hashes() bool {
	for _, t := range r.templates {
		for _, p := range t.pieces {
			if p.hash {
				return true
			}
		}
	}
	return false
}

// UsesVisit reports whether a template has {@visit}, so making its labels
// asks Counters for the study's visit number.
func (r *Rule) UsesVisit() bool { return r.uses(counterVisit) }

// UsesRun reports whether the series template has {@run}, so making its
// labels asks Counters for the series' run number, and two series of one
// study whose labels are the same but for it are told apart by it.
func (r *Rule) UsesRun() bool { return r.uses(counterRun) }

func (r *Rule) uses(c counter) bool {
	for _, t := range r.templates {
		for _, p := range t.pieces {
			if p.counter == c {
				return true
			}
		}
	}
	return false
}

// Plain returns the placeholders of the rule that put a value in a label as
// it is, not hashed, as they are written ("PatientID", or an extractor's
// part "site of PatientComments"), each once, in the order of the labels:
// a rule with any puts what the sender gave into labels, which a receiver
// that de-identifies must not. A filter does not make a value safe (a
// year of birth, a cleaned name), so a filtered placeholder is listed too;
// a counter is the archive's own number, never the sender's, and is not.
func (r *Rule) Plain() []string {
	var out []string
	seen := map[string]bool{}
	r.eachPlain(func(_ template, _ piece, name string) bool {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
		return true
	})
	return out
}

// PlainFault places the first placeholder Plain lists as a SyntaxError (the
// template it is in, its byte offset, what is wrong and how to write it), so
// the refusal of a plain value at a receiver that de-identifies is placed
// under its field as a rule's syntax error is. It is nil when the rule has
// no such placeholder.
func (r *Rule) PlainFault() *SyntaxError {
	var out *SyntaxError
	r.eachPlain(func(t template, p piece, name string) bool {
		out = &SyntaxError{Field: t.level, Offset: p.off, Msg: "puts " + name + " into a label as received, and a receiver that de-identifies makes its labels from hashed values only", Fix: "write it as {#...}"}
		if p.attr != "" && !p.given && p.part == "" {
			out.Fix = "write it as {#" + p.attr + "}"
		}
		return false
	})
	return out
}

// eachPlain calls f for each placeholder Plain lists, with its template, the
// piece and its name, until f returns false.
func (r *Rule) eachPlain(f func(t template, p piece, name string) bool) {
	for _, t := range r.templates {
		for _, p := range t.pieces {
			if p.literal != "" || p.hash || p.counter != 0 {
				continue
			}
			name := p.attr
			switch {
			case p.given:
				name = p.part + " of " + GivenSource
			case p.part != "":
				name = p.part + " of " + r.extractors[p.ext].attr
			}
			if !f(t, p, name) {
				return
			}
		}
	}
}
