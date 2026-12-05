// SPDX-License-Identifier: Apache-2.0

package profile_test

import (
	"slices"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// setTemplate is a set action whose value is a template.
func setTemplate(t string) *v1.ProfileAction {
	return &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Template{Template: t}}}}
}

// TestLabelPlaceholdersNormalize guards the label and visit placeholders
// a person writes: each is kept as written in the expanded form, beside a
// hashed placeholder written as its tag, and a profile that uses one is of
// the language edition that has them, while one that does not keeps the
// edition (and so the checksum) it had before.
func TestLabelPlaceholdersNormalize(t *testing.T) {
	cat := testCatalog(t)
	e := mustExpand(t, &v1.ProfileDocument{Rules: []*v1.ProfileRule{
		rl("subject", kw("ClinicalTrialSubjectID"), setTemplate("{label:patient}")),
		rl("visit", kw("ClinicalTrialTimePointID"), setTemplate("ses-{@visit:2}")),
		rl("comments", kw("PatientComments"), replaceTemplate("{label:study}_{label:series}_{@visit}_{#PatientID}")),
	}}, cat)
	got := []string{}
	for _, er := range e.GetRules() {
		a := er.GetRule().GetAction()
		got = append(got, a.GetSet().GetTemplate()+a.GetReplace().GetTemplate())
	}
	want := []string{"{label:patient}", "ses-{@visit:2}", "{label:study}_{label:series}_{@visit}_{#00100020}"}
	if !slices.Equal(got, want) {
		t.Errorf("normalized %q, want %q", got, want)
	}
	if e.GetLanguageEdition() != 5 {
		t.Errorf("a profile writing labels is of edition %d, want 5", e.GetLanguageEdition())
	}
	if _, err := profile.Compile(e); err != nil {
		t.Fatalf("the expanded form does not compile: %v", err)
	}
	plain := mustExpand(t, &v1.ProfileDocument{Rules: []*v1.ProfileRule{rl("c", kw("PatientComments"), replaceTemplate("S-{#PatientID}"))}}, cat)
	if plain.GetLanguageEdition() != 1 {
		t.Errorf("a profile writing no label is of edition %d, want 1", plain.GetLanguageEdition())
	}
	// A stored form that claims an edition without the placeholders is
	// refused, so it never runs on a build that reads it otherwise.
	e.LanguageEdition = 4
	if _, err := profile.Compile(e); err == nil || !strings.Contains(err.Error(), string(profile.CodeBadEdition)) {
		t.Errorf("a label placeholder in edition 4 compiled: %v", err)
	}
}

// TestLabelPlaceholdersRefused guards the refusals of a label or visit
// placeholder, each when the version is made, naming the field, the byte
// where the placeholder starts and how to write it instead.
func TestLabelPlaceholdersRefused(t *testing.T) {
	cat := testCatalog(t)
	for _, c := range []struct {
		name, tmpl string
		sel        *v1.ProfileSelector
		code       profile.Code
		says       []string
	}{
		{"unknown level", "S-{label:visit}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 3", "{label:patient}"}},
		{"bare label", "{label}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 1", "{label:study}"}},
		{"run counter", "x{@run}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 2", "{@visit}"}},
		{"unknown counter", "{@series}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 1", "write {@visit}"}},
		{"width too wide", "V{@visit:12}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 2", "one digit from 1 to 9"}},
		{"width zero", "{@visit:0}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 1", "{@visit:2}"}},
		{"counter default", "{@visit|1}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 1", "default"}},
		{"value as received", "{PatientID}", kw("PatientComments"), profile.CodeBadTemplate, []string{"byte 1", "{#PatientID}", "{label:patient}"}},
		{"label into a code string", "{label:patient}", kw("BodyPartExamined"), profile.CodeBadTemplate, []string{"VR CS", "ClinicalTrialSubjectID"}},
		{"label into a number", "{label:patient}", kw("PatientWeight"), profile.CodeActionVR, nil},
		{"literal too long for SH", strings.Repeat("x", 16) + "{@visit}", kw("AccessionNumber"), profile.CodeBadValue, []string{"longest output"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, problems := profile.Expand(&v1.ProfileDocument{Rules: []*v1.ProfileRule{rl("r", c.sel, replaceTemplate(c.tmpl))}}, cat)
			if len(problems) != 1 {
				t.Fatalf("got %d problems, want 1: %v", len(problems), problems)
			}
			p := problems[0]
			if p.Code != c.code || p.Rule != 1 || p.Field != "action.replace.template" {
				t.Errorf("got %s at rule %d field %q (%s), want %s at action.replace.template", p.Code, p.Rule, p.Field, p.Message, c.code)
			}
			for _, s := range c.says {
				if !strings.Contains(p.Message, s) {
					t.Errorf("the message %q does not say %q", p.Message, s)
				}
			}
		})
	}
}

// TestTemplateFaultsCarryParts guards the structured form of a template's
// refusal: a bad_template problem holds where (byte offset from 0, or -1 when
// the fault is not at one place), what is wrong and how to write it instead,
// beside its sentence; a problem of another code holds none.
func TestTemplateFaultsCarryParts(t *testing.T) {
	cat := testCatalog(t)
	for _, c := range []struct {
		tmpl       string
		sel        *v1.ProfileSelector
		offset     int
		fault, fix string
	}{
		{"S-{label:visit}", kw("PatientComments"), 2, "names no level", "{label:patient}"},
		{"x{@run}", kw("PatientComments"), 1, "visit number only", "{@visit}"},
		{"ab}", kw("PatientComments"), 2, "lone }", "}}"},
		{"ab{", kw("PatientComments"), 2, "not closed", "close the placeholder"},
		{"V{@visit:12}", kw("PatientComments"), 1, "digit", ""},
		{"{PatientID}", kw("PatientComments"), 0, "is not a placeholder", "{#PatientID}"},
		{"{label:patient}", kw("BodyPartExamined"), -1, "VR CS", "ClinicalTrialSubjectID"},
	} {
		_, problems := profile.Expand(&v1.ProfileDocument{Rules: []*v1.ProfileRule{rl("r", c.sel, replaceTemplate(c.tmpl))}}, cat)
		if len(problems) != 1 || problems[0].Template == nil {
			t.Errorf("%q: problems %v carry no template fault", c.tmpl, problems)
			continue
		}
		f := problems[0].Template
		if f.Offset != c.offset || !strings.Contains(f.Fault, c.fault) || !strings.Contains(f.Fix, c.fix) {
			t.Errorf("%q: fault %+v, want offset %d, fault with %q, fix with %q", c.tmpl, *f, c.offset, c.fault, c.fix)
		}
	}
	_, problems := profile.Expand(&v1.ProfileDocument{Rules: []*v1.ProfileRule{rl("r", kw("NoSuchKeyword"), replaceTemplate("x"))}}, cat)
	if len(problems) == 0 || problems[0].Template != nil {
		t.Errorf("a problem that is not about a template: %+v", problems)
	}
}

// TestTemplateParts guards the one reader of the normalized form: literal
// text with its braces written once, each kind of placeholder, and a text
// that is not of the form.
func TestTemplateParts(t *testing.T) {
	parts, ok := profile.TemplateParts("{{a}}-{#00100020}-{label:patient}{label:study}{label:series}-{@visit:3}{@visit}")
	if !ok {
		t.Fatal("a normalized template was not read")
	}
	want := []profile.TemplatePart{
		{Kind: profile.PartText, Text: "{a}-"}, {Kind: profile.PartHash, Tag: 0x00100020}, {Kind: profile.PartText, Text: "-"},
		{Kind: profile.PartPatientLabel}, {Kind: profile.PartStudyLabel}, {Kind: profile.PartSeriesLabel},
		{Kind: profile.PartText, Text: "-"}, {Kind: profile.PartVisit, Width: 3}, {Kind: profile.PartVisit},
	}
	if !slices.Equal(parts, want) {
		t.Errorf("parts %+v, want %+v", parts, want)
	}
	for _, bad := range []string{"{#PatientID}", "{label:visit}", "{@run}", "a}b", "{#00100020", "{PatientID}"} {
		if _, ok := profile.TemplateParts(bad); ok {
			t.Errorf("%q was read as a normalized template", bad)
		}
	}
	if !profile.ReadsArchive("x{@visit}") || profile.ReadsArchive("x{#00100020}") {
		t.Error("ReadsArchive tells a label or visit placeholder wrongly")
	}
}
