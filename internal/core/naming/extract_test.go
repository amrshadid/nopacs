// SPDX-License-Identifier: Apache-2.0

package naming

import (
	"errors"
	"strings"
	"testing"
)

// TestExtractorsMakeLabels guards several extractors over several
// attributes, each giving its own parts, and an optional extractor whose
// attribute is missing giving its default.
func TestExtractorsMakeLabels(t *testing.T) {
	r, err := Parse(Spec{
		Patient: "{site}-{subject}",
		Study:   "{subject}_{visit|V0}",
		Series:  "{desc:clean}",
		Extractors: []Extractor{
			{Attribute: "PatientComments", Pattern: `(?P<site>[A-Za-z]+)\^(?P<subject>[A-Za-z0-9]+)`},
			{Attribute: "StudyDescription", Pattern: `.*visit (?P<visit>\d+).*`, Optional: true},
			{Attribute: "SeriesDescription", Pattern: `(?P<desc>.+)`},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := studyAttrs(t)
	a[kw(t, "PatientComments")] = "Neuro^SUB042"
	a[kw(t, "StudyDescription")] = "brain visit 2 follow up"
	a[kw(t, "SeriesDescription")] = "T1 MPRAGE sag"
	got, err := r.Labels(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Patient != "Neuro-SUB042" || got.Study != "SUB042_2" || got.Series != "T1_MPRAGE_sag" {
		t.Fatalf("%+v", got)
	}
	// The optional extractor's attribute missing, or not matched: the
	// default; the required one missing: held.
	for _, v := range []string{"<missing>", "", "baseline"} {
		b := studyAttrs(t)
		b[kw(t, "PatientComments")] = "Neuro^SUB042"
		b[kw(t, "SeriesDescription")] = "T1"
		if v != "<missing>" {
			b[kw(t, "StudyDescription")] = v
		}
		got, err := r.Labels(b, nil)
		if err != nil || got.Study != "SUB042_V0" {
			t.Errorf("optional %q: %+v %v", v, got, err)
		}
	}
	b := studyAttrs(t)
	b[kw(t, "SeriesDescription")] = "T1"
	delete(b, kw(t, "PatientComments"))
	if _, err := r.Labels(b, nil); !isFault(err, Missing) {
		t.Errorf("required missing: %v", err)
	}
}

// privAttrs is a data set with a private block: (0019,0010) reserves block
// 10 for creator "ACME 1.0", whose element 08 is (0019,1008).
func privAttrs(t *testing.T, creatorTag Tag, value string) attrs {
	a := studyAttrs(t)
	a[creatorTag] = "ACME 1.0 "
	a[NewTag(0x0019, creatorTag.Element()<<8|0x08)] = value
	return a
}

// TestExtractorPrivateByCreator guards an extractor over a private tag named
// by its creator (PS3.5 7.8.1): found in whichever block the creator
// reserved, its creator's padding removed, and missing when no block is
// the creator's.
func TestExtractorPrivateByCreator(t *testing.T) {
	r, err := Parse(Spec{Patient: "{proto}", Study: "{#StudyInstanceUID}", Series: "{#SeriesInstanceUID}",
		Extractors: ex(`(0019,"ACME 1.0",08)`, `(?P<proto>[A-Z0-9]+)`)})
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range []Tag{NewTag(0x0019, 0x10), NewTag(0x0019, 0x11), NewTag(0x0019, 0xFF)} {
		p, err := r.Labels(privAttrs(t, block, "PROTO7"), testHasher(t))
		if err != nil || p.Patient != "PROTO7" {
			t.Errorf("block %s: %+v %v", block, p, err)
		}
	}
	a := studyAttrs(t)
	a[NewTag(0x0019, 0x10)] = "OTHER"
	a[NewTag(0x0019, 0x1008)] = "PROTO7"
	if _, err := r.Labels(a, testHasher(t)); !isFault(err, Missing) {
		t.Errorf("another creator's block was read: %v", err)
	}
	for _, bad := range []string{`(0018,"ACME",08)`, `(0019,"",08)`, `(0019,"ACME",108)`, `(0019,"A\"B",08)`, `(0019, "ACME",08)`, `(0005,"ACME",08)`,
		`(0019,"` + strings.Repeat("a", MaxCreatorLength+1) + `",08)`} {
		_, err := Parse(Spec{Patient: "{p}", Study: "s", Series: "x", Extractors: ex(bad, `(?P<p>.+)`)})
		var se *SyntaxError
		if !errors.As(err, &se) || se.Field != "extractor 1" {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

// TestExtractorRefusals guards each refusal of an extractor when the rule is
// set, each naming the extractor and a fix, and each failing without its
// check (the rule would otherwise hold every file).
func TestExtractorRefusals(t *testing.T) {
	base := func(e ...Extractor) Spec { return Spec{Patient: "{a}", Study: "s", Series: "x", Extractors: e} }
	nine := make([]Extractor, MaxExtractors+1)
	for i := range nine {
		nine[i] = Extractor{Attribute: "PatientComments", Pattern: `(?P<a` + string(rune('a'+i)) + `>.+)`}
	}
	for name, c := range map[string]struct {
		s     Spec
		field string
		msg   string
	}{
		"too many":           {Spec{Patient: "{aa}", Study: "s", Series: "x", Extractors: nine}, "extractors", "at most 8"},
		"no attribute":       {base(Extractor{Pattern: `(?P<a>.+)`}), "extractor 1", "no attribute"},
		"no pattern":         {base(Extractor{Attribute: "PatientComments"}), "extractor 1", "no pattern"},
		"part in two":        {base(Extractor{"PatientComments", `(?P<a>.+)`, false}, Extractor{"ImageComments", `(?P<a>.+)`, false}), "extractor 2", "also a group of extractor 1"},
		"unused extractor":   {base(Extractor{"PatientComments", `(?P<a>.+)`, false}, Extractor{"ImageComments", `(?P<b>.+)`, false}), "extractor 2", "no template uses"},
		"repeat bound":       {base(Extractor{"PatientComments", `(?P<a>x{101})`, false}), "extractor 1", "repetition"},
		"non-label group":    {base(Extractor{"PatientComments", `(?P<a>\^+)`, false}), "patient", "only hold characters a label may not"},
		"optional no def":    {base(Extractor{"PatientComments", `(?P<a>.+)`, true}), "patient", "optional extractor"},
		"reserved part name": {base(Extractor{"PatientComments", `(?P<run>.+)`, false}), "patient", "not a named group"},
	} {
		_, err := Parse(c.s)
		var se *SyntaxError
		if !errors.As(err, &se) || se.Field != c.field || !strings.Contains(se.Msg, c.msg) {
			t.Errorf("%s: got %v", name, err)
			continue
		}
		if se.Fix == "" && name != "repeat bound" {
			t.Errorf("%s: no fix named: %v", name, err)
		}
	}
	// A group that holds only characters a label may not is taken when it
	// is cleaned or hashed.
	for _, tmpl := range []string{"{a:clean|x}", "{#a}"} {
		if _, err := Parse(Spec{Patient: tmpl, Study: "s", Series: "x", Extractors: ex("PatientComments", `(?P<a>\^+)`)}); err != nil {
			t.Errorf("%s: %v", tmpl, err)
		}
	}
}

// TestLabelCharsReach guards the judgment of what a group can hold, case by
// case of the parsed tree.
func TestLabelCharsReach(t *testing.T) {
	for p, want := range map[string]bool{
		`(?P<a>.+)`: true, `(?P<a>[^^]+)`: true, `(?P<a>\^)`: false, `(?P<a>[ ^]+)`: false, `(?P<a>\^|b)`: true,
		`(?P<a>\^*x)`: true, `(?P<a>\d{2})`: true, `(?P<a>\s+)`: false, `(?P<a>(?i)abc)`: true, `(?P<a>a\^b)`: false,
		`(?P<a>é+)`: false, `(?P<a>(?:\^)?)`: false,
	} {
		_, err := Parse(Spec{Patient: "{a}", Study: "s", Series: "x", Extractors: ex("PatientComments", p)})
		if (err == nil) != want {
			t.Errorf("%s: %v", p, err)
		}
	}
}

// TestPartsAreWhatTheExtractorsTake guards Parts: each matched extractor's
// named groups, and nothing of an extractor whose attribute is missing or
// not matched, so a test of a rule shows what a pattern took.
func TestPartsAreWhatTheExtractorsTake(t *testing.T) {
	r, err := Parse(Spec{
		Patient: "{subject}",
		Study:   "{subject}_{visit|V0}",
		Series:  "{desc|x}",
		Extractors: []Extractor{
			{Attribute: "PatientComments", Pattern: `(?P<subject>[A-Za-z0-9]+)\^(?P<visit>[A-Za-z0-9]+)`},
			{Attribute: "SeriesDescription", Pattern: `T1 (?P<desc>\w+)`, Optional: true},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := studyAttrs(t)
	a[kw(t, "PatientComments")] = "SUB042^V2"
	a[kw(t, "SeriesDescription")] = "T2 flair"
	got := r.Parts(a)
	if len(got) != 2 || got["subject"] != "SUB042" || got["visit"] != "V2" {
		t.Fatalf("parts %v, want subject SUB042 and visit V2 alone", got)
	}
	a[kw(t, "SeriesDescription")] = "T1 mprage"
	if got := r.Parts(a); got["desc"] != "mprage" {
		t.Fatalf("parts %v, want desc mprage", got)
	}
}
