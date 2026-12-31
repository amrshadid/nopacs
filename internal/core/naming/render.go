// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"strconv"
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/uid"
)

// Counters gives a rule's counter placeholders their values. The caller
// keeps the numbers (a database, in the transaction that numbers the row),
// so this package reads no store: it asks, once per label that needs one,
// after the labels above it are made.
type Counters interface {
	// Visit returns the visit number of the study being named, of the
	// patient whose label is patient: the same number for the same study
	// every time it is asked.
	Visit(patient string) (int64, error)
	// Run returns the run number of the series being named among the
	// study's series of the run base base: the series' label with its
	// {@run} written as RunMark. The same series is given the same number
	// every time it is asked.
	Run(base string) (int64, error)
}

// FixedCounters gives every study the visit number VisitNumber and every
// series the run number RunNumber, each 1 when zero: the numbers of labels
// shown or checked and never written (a trial, a test of a rule), which
// reserve nothing.
type FixedCounters struct {
	VisitNumber, RunNumber int64
}

// Visit implements Counters.
func (f FixedCounters) Visit(string) (int64, error) { return max(f.VisitNumber, 1), nil }

// Run implements Counters.
func (f FixedCounters) Run(string) (int64, error) { return max(f.RunNumber, 1), nil }

// Labels returns the three labels the rule makes from a's attributes, or an
// *Error naming the label, the attribute and the fault. h gives the keyed
// hash of a value for each {#...} placeholder; it may be nil only for a rule
// without one (Hashes reports false), and a rule with one and no h is an
// error: a value is never put in a label unhashed because the hash was not
// at hand. A rule with a counter needs LabelsCounted.
func (r *Rule) Labels(a Attributes, h Hasher) (label.Path, error) {
	return r.LabelsCounted(a, nil, h, nil)
}

// LabelsWithParts is Labels for a rule parsed by ParseWithParts: given
// holds the value of each given part, by name. A given part the rule uses
// and given lacks is an *Error with the fault Missing; its value is held to
// the same rules as an attribute's.
func (r *Rule) LabelsWithParts(a Attributes, given map[string]string, h Hasher) (label.Path, error) {
	return r.LabelsCounted(a, given, h, nil)
}

// LabelsCounted is LabelsWithParts for a rule whose templates may hold
// counters: c gives their values. A rule with a counter and no c is an
// *Error with the fault NoCounter; a failed call of c is a *CounterError,
// never an *Error, since it is no fault of the file.
func (r *Rule) LabelsCounted(a Attributes, given map[string]string, h Hasher, c Counters) (label.Path, error) {
	return r.LabelsUnder(label.Path{}, a, given, h, c)
}

// LabelsUnder is LabelsCounted for a study whose patient label, or whose
// patient and study labels, are under's and not the rule's to make: a label
// under holds is taken as it is, and its template is not run, so a file that
// lacks what the template reads is still named. A visit is then counted for
// under's patient. The series label is always the rule's.
func (r *Rule) LabelsUnder(under label.Path, a Attributes, given map[string]string, h Hasher, c Counters) (label.Path, error) {
	st := renderState{counters: c}
	out := [3]string{under.Patient, under.Study}
	for i, t := range r.templates {
		if out[i] == "" {
			v, err := r.render(t, a, given, h, &st)
			if err != nil {
				return label.Path{}, err
			}
			out[i] = v
		}
		if i == 0 {
			st.patient = out[0]
		}
	}
	return label.Path{Patient: out[0], Study: out[1], Series: out[2]}, nil
}

// PatientWithParts returns the patient label alone that LabelsWithParts
// makes from a's attributes and the given parts, or its *Error: the label
// one file would be filed under by itself, which a caller compares with
// the patient its study was named under. The patient template holds no
// counter.
func (r *Rule) PatientWithParts(a Attributes, given map[string]string, h Hasher) (string, error) {
	var st renderState
	return r.render(r.templates[0], a, given, h, &st)
}

// renderState is what one file's labels read once: each extractor's
// submatches, the patient identity's key, the patient label made, and the
// visit number asked.
type renderState struct {
	parts    [][]string
	ident    []byte
	patient  string
	counters Counters
	visit    int64
}

// render makes one label of template t, held to the rule for a label.
func (r *Rule) render(t template, a Attributes, given map[string]string, h Hasher, st *renderState) (string, error) {
	var b strings.Builder
	var from []string
	run := -1
	var runPiece piece
	for _, p := range t.pieces {
		switch {
		case p.literal != "":
			b.WriteString(p.literal)
		case p.counter != 0:
			if p.counter == counterRun {
				run, runPiece = b.Len(), p
				continue
			}
			n, err := r.visit(t.level, st)
			if err != nil {
				return "", err
			}
			b.WriteString(padded(n, p.width))
		case p.given:
			v, ok := given[p.part]
			s, err := placeOrDefault(v, ok, p, h)
			if err != nil {
				err.Level, err.Attribute, err.Part = t.level, GivenSource, p.part
				return "", err
			}
			b.WriteString(s)
			from = append(from, p.part+" of "+GivenSource)
		case p.part != "":
			x := r.extractors[p.ext]
			if st.parts == nil {
				st.parts = make([][]string, len(r.extractors))
			}
			if st.parts[p.ext] == nil {
				m, err := x.match(t.level, a)
				if err != nil {
					return "", err
				}
				st.parts[p.ext] = m
			}
			s, err := placeOrDefault(st.parts[p.ext][x.re.SubexpIndex(p.part)], true, p, h)
			if err != nil {
				err.Level, err.Attribute, err.Part = t.level, x.attr, p.part
				return "", err
			}
			b.WriteString(s)
			from = append(from, p.part+" of "+x.attr)
		case p.ident:
			if st.ident == nil {
				id, err := readIdentity(a, r.namespace)
				if err != nil {
					err.Level = t.level
					return "", err
				}
				st.ident = id.Key()
			}
			v, err := place(string(st.ident), p, h)
			if err != nil {
				err.Level, err.Attribute = t.level, "PatientID"
				return "", err
			}
			b.WriteString(v)
			from = append(from, "PatientID", "IssuerOfPatientID")
		default:
			v, ok := a.Lookup(p.tag)
			s, err := placeOrDefault(v, ok, p, h)
			if err != nil {
				err.Level, err.Attribute = t.level, p.attr
				return "", err
			}
			b.WriteString(s)
			from = append(from, p.attr)
		}
	}
	out := b.String()
	if run >= 0 {
		if st.counters == nil {
			return "", &Error{Level: t.level, Attribute: "@" + RunCounter, Fault: NoCounter}
		}
		n, err := st.counters.Run(out[:run] + RunMark + out[run:])
		if err != nil {
			return "", &CounterError{Err: err}
		}
		out = out[:run] + padded(n, runPiece.width) + out[run:]
	}
	if err := label.Check(out); err != nil {
		return "", &Error{Level: t.level, Attribute: strings.Join(from, ", "), Fault: BadLabel, Err: err}
	}
	return out, nil
}

// visit returns the study's visit number, asked of the counters once per
// file's labels.
func (r *Rule) visit(level string, st *renderState) (int64, error) {
	if st.visit > 0 {
		return st.visit, nil
	}
	if st.counters == nil {
		return 0, &Error{Level: level, Attribute: "@" + VisitCounter, Fault: NoCounter}
	}
	n, err := st.counters.Visit(st.patient)
	if err != nil {
		return 0, &CounterError{Err: err}
	}
	st.visit = n
	return n, nil
}

// padded writes n with leading zeros to width; a number wider than width
// is written whole, never cut.
func padded(n int64, width int) string {
	s := strconv.FormatInt(n, 10)
	if len(s) < width {
		s = strings.Repeat("0", width-len(s)) + s
	}
	return s
}

// placeOrDefault returns what placeholder p puts in a label for the value v
// (present says the data set holds it): a hashed value as place makes it;
// else v through p's filters, the default in its place when it is missing
// or comes out empty, held to the rule for a label's characters.
func placeOrDefault(v string, present bool, p piece, h Hasher) (string, *Error) {
	if p.hash {
		if !present {
			return "", &Error{Fault: Missing}
		}
		return place(v, p, h)
	}
	if !present {
		if p.hasDef {
			return p.def, nil
		}
		return "", &Error{Fault: Missing}
	}
	if len(v) > MaxValueLength {
		return "", &Error{Fault: TooLong}
	}
	if len(p.filters) > 0 {
		var err *Error
		if v, err = p.apply(v); err != nil {
			return "", err
		}
	}
	if v == "" && p.hasDef {
		return p.def, nil
	}
	// A filtered value is no longer the attribute's own, so it is held to
	// the rule for a label alone, not to the UID's.
	if err := checkValue(v, p.uid && len(p.filters) == 0); err != nil {
		return "", err
	}
	return v, nil
}

// place returns what placeholder p puts in a label for value v: v itself,
// held to the rule for a label's characters, or for a hashed placeholder
// the hash of v. A hashed value need not be made of label characters, since
// it never reaches the label, but it must be present, not empty, within
// MaxValueLength, and a well-formed UID if its attribute is one: the empty
// string hashes to a label as well as any value, and would make every file
// without the attribute one patient.
func place(v string, p piece, h Hasher) (string, *Error) {
	if !p.hash {
		if err := checkValue(v, p.uid); err != nil {
			return "", err
		}
		return v, nil
	}
	switch {
	case v == "":
		return "", &Error{Fault: Empty}
	case len(v) > MaxValueLength:
		return "", &Error{Fault: TooLong}
	case h == nil:
		return "", &Error{Fault: NoHasher}
	case p.tag == TagPatientID && !p.ident && strings.IndexByte(v, 0) >= 0:
		// A Patient ID holding a NUL could spell another patient
		// identity's encoding (identityMark), so its hash could equal
		// another population's patient's code; LO text holds no NUL.
		return "", &Error{Fault: BadCharacter}
	}
	if p.uid {
		if err := uid.Check(v); err != nil {
			return "", &Error{Fault: BadUID, Err: err}
		}
	}
	s := h.Hash([]byte(v))
	if !isHashText(s) {
		return "", &Error{Fault: BadHash}
	}
	return s, nil
}

// checkValue holds one value to the rule for the characters of a label,
// before it is joined to the others, so the error names the attribute that
// broke it. The value's place in the label (first or last) is checked on
// the whole label.
func checkValue(v string, isUID bool) *Error {
	switch {
	case v == "":
		return &Error{Fault: Empty}
	case len(v) > label.MaxLength:
		return &Error{Fault: TooLong}
	}
	for i := 0; i < len(v); i++ {
		if !label.Allowed(v[i]) {
			return &Error{Fault: BadCharacter, Err: &label.Error{Value: v, Fault: label.BadCharacter, Index: i}}
		}
	}
	if isUID {
		if err := uid.Check(v); err != nil {
			return &Error{Fault: BadUID, Err: err}
		}
	}
	return nil
}

// HashedPatient returns the patient label the rule makes for a file whose
// attribute t has the value v, and true, when the patient template holds
// only literal text and keyed hashes of t ({#X} of t's keyword or tag);
// and false when it reads anything else (another attribute, a part, or a
// value as it is), whose label one value cannot decide. It is the label
// Labels makes for such a file, so a person who knows a patient's
// identifier finds the patient's label (the forward lookup), while nothing
// in the archive leads back. An *Error names a value the placeholder
// refuses, as Labels would.
//
// A {#PatientIdentity} placeholder is decided too when t is Patient ID:
// issuer gives the Issuer of Patient ID and its qualifiers of the patient
// asked for (its PatientID and Namespace are not read; v is the Patient
// ID, and the namespace is the rule's, WithNamespace), so the label is the
// one a file of that Patient ID from that issuer, or from no issuer
// through this receiver, is given.
func (r *Rule) HashedPatient(t Tag, v string, issuer PatientIdentity, h Hasher) (string, bool, error) {
	tmpl := r.templates[0]
	var b strings.Builder
	for _, p := range tmpl.pieces {
		switch {
		case p.literal != "":
			b.WriteString(p.literal)
		case p.ident && t == TagPatientID:
			id := issuer
			id.PatientID, id.Namespace = v, r.namespace
			if v == "" {
				return "", true, &Error{Level: tmpl.level, Attribute: "PatientID", Fault: Empty}
			}
			if strings.IndexByte(v, 0) >= 0 {
				return "", true, &Error{Level: tmpl.level, Attribute: "PatientID", Fault: BadCharacter}
			}
			s, err := place(string(id.Key()), p, h)
			if err != nil {
				err.Level, err.Attribute = tmpl.level, "PatientID"
				return "", true, err
			}
			b.WriteString(s)
		case p.hash && p.part == "" && !p.ident && p.tag == t:
			s, err := place(v, p, h)
			if err != nil {
				err.Level, err.Attribute = tmpl.level, p.attr
				return "", true, err
			}
			b.WriteString(s)
		default:
			return "", false, nil
		}
	}
	out := b.String()
	if err := label.Check(out); err != nil {
		return "", true, &Error{Level: tmpl.level, Attribute: t.String(), Fault: BadLabel, Err: err}
	}
	return out, true, nil
}
