// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"slices"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// setRuleField puts a value in the field of the rule form with a label: a
// choice by its word, a text as typed.
func setRuleField(t *testing.T, f *formScreen, label, value string) {
	t.Helper()
	i := f.index(label)
	if i < 0 {
		t.Fatalf("the rule form has no field %q", label)
	}
	fld := &f.fields[i]
	if len(fld.choices) > 0 {
		at := slices.Index(fld.choices, value)
		if at < 0 {
			t.Fatalf("field %q does not offer %q", label, value)
		}
		fld.sel = at
		return
	}
	fld.in = fld.in.set(value)
}

// ruleForm is a new rule's form with the fields set as given, label then
// value, in pairs.
func ruleForm(t *testing.T, pairs ...string) formScreen {
	t.Helper()
	f := formScreen{fields: ruleFields(nil)}
	for i := 0; i+1 < len(pairs); i += 2 {
		setRuleField(t, &f, pairs[i], pairs[i+1])
		if pairs[i] == lblSelects {
			f = ruleFormChanged(f, f.index(lblSelects), nil)
		}
	}
	return f
}

// editorDocument is the document a person writes in the editor for the
// rules, as the file form the profile package reads.
func editorDocument(t *testing.T, rules string) *v1.ProfileDocument {
	t.Helper()
	doc, err := profile.ParseDocument([]byte(`{"rules":[` + rules + `]}`))
	if err != nil {
		t.Fatalf("the editor's document does not parse: %v", err)
	}
	return doc
}

// sameAsEditor fails unless the rule the form wrote, put in a document,
// formats to the very bytes of the document the editor's text gives, and the
// profile's own check takes it.
func sameAsEditor(t *testing.T, got *v1.ProfileRule, rules string) {
	t.Helper()
	want := editorDocument(t, rules)
	have := &v1.ProfileDocument{Rules: []*v1.ProfileRule{got}}
	a, err := profile.FormatDocument(have)
	if err != nil {
		t.Fatal(err)
	}
	b, err := profile.FormatDocument(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Errorf("the form wrote\n%s\nthe editor's text gives\n%s", a, b)
	}
	cat, err := profile.NewCatalog()
	if err != nil {
		t.Fatal(err)
	}
	if _, problems := profile.Expand(have, cat); len(problems) > 0 {
		t.Errorf("the profile's check refuses what the form wrote: %v", problems)
	}
}

// TestRuleFormWritesWhatTheEditorWrites guards the four kinds the form could
// not write before: a private creator's block, a content item's value, a
// value pattern and several conditions each give, byte for byte, the document
// a person writes by hand in the editor, and the profile's own check takes
// it. Without the kinds the form had no way to write them at all.
func TestRuleFormWritesWhatTheEditorWrites(t *testing.T) {
	for _, c := range []struct {
		name  string
		pairs []string
		want  string
	}{
		{"private block", []string{lblProfileRuleName, "csa", lblSelects, selectsPrivate, lblCreator, "SIEMENS CSA HEADER", lblPrivGroup, "0029",
			lblPrivElement, "xx", lblProfileAction, "remove", lblRuleReason, "vendor header"},
			`{"name":"csa","selector":{"privateElement":{"creator":"SIEMENS CSA HEADER","group":"0029","element":"xx"}},"action":{"remove":{}},"reason":"vendor header"}`},
		{"one private element", []string{lblSelects, selectsPrivate, lblCreator, "ACME", lblPrivGroup, "0019", lblPrivElement, "10", lblProfileAction, "empty"},
			`{"selector":{"privateElement":{"creator":"ACME","group":"0019","element":"10"}},"action":{"empty":{}}}`},
		{"content item", []string{lblSelects, selectsContent, lblConceptScheme, "DCM", lblConceptValue, "121008", lblCodeType, "PNAME",
			lblProfileAction, "replace", lblRuleValue, "ANON"},
			`{"selector":{"contentItem":{"scheme":"DCM","value":"121008","valueType":"PNAME"}},"action":{"replace":{"constant":"ANON"}}}`},
		{"content item of any type", []string{lblSelects, selectsContent, lblConceptScheme, "DCM", lblConceptValue, "121008", lblProfileAction, "remove"},
			`{"selector":{"contentItem":{"scheme":"DCM","value":"121008"}},"action":{"remove":{}}}`},
		{"value pattern", []string{lblSelects, selectsPattern, lblValuePattern, `MRN\d{6}`, lblPatternWhere, patternWhere[1], lblPatternVR, "LO", lblProfileAction, "empty"},
			`{"selector":{"valuePattern":{"pattern":"MRN\\d{6}","search":true,"vr":"LO"}},"action":{"empty":{}}}`},
		{"value pattern, whole value, any VR", []string{lblSelects, selectsPattern, lblValuePattern, `[A-Z]{2}\d+`, lblProfileAction, "remove"},
			`{"selector":{"valuePattern":{"pattern":"[A-Z]{2}\\d+"}},"action":{"remove":{}}}`},
		{"several conditions", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondOn, "modality", lblCondTest, "equals", lblCondValue, "CT",
			lblCondMore, "not manufacturer starts with GE\nreceiver name is present\nSOP class UID matches 1\\.2\\..*"},
			`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[` +
				`{"subject":"CONDITION_SUBJECT_MODALITY","equals":"CT"},` +
				`{"subject":"CONDITION_SUBJECT_MANUFACTURER","prefix":"GE","negate":true},` +
				`{"subject":"CONDITION_SUBJECT_RECEIVER","present":true},` +
				`{"subject":"CONDITION_SUBJECT_SOP_CLASS_UID","pattern":"1\\.2\\..*"}]}`},
		{"a negated first condition", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondOn, "called AE title", lblCondTest, "is absent", lblCondNegated, "yes"},
			`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_CALLED_AE_TITLE","present":false,"negate":true}]}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			pairs := c.pairs
			if !slices.Contains(pairs, lblSelects) {
				pairs = append([]string{lblSelects, selectsElement}, pairs...)
			}
			r, err := ruleFromForm(ruleForm(t, pairs...), nil)
			if err != nil {
				t.Fatal(err)
			}
			sameAsEditor(t, r, c.want)
		})
	}
}

// TestRuleFormShowsTheRulesItWritesAgain guards opening a rule of these
// kinds: the form is preset from the rule, and saving it unchanged gives the
// same rule back, so changing a rule never alters what it was not asked to.
func TestRuleFormShowsTheRulesItWritesAgain(t *testing.T) {
	doc := editorDocument(t, strings.Join([]string{
		`{"name":"csa","selector":{"privateElement":{"creator":"SIEMENS CSA HEADER","group":"0029","element":"xx"}},"action":{"remove":{}}}`,
		`{"selector":{"contentItem":{"scheme":"DCM","value":"121008","valueType":"PNAME"}},"action":{"remove":{}}}`,
		`{"selector":{"valuePattern":{"pattern":"MRN\\d+","search":true,"vr":"LO"},"includePrivate":true},"action":{"remove":{}},"reason":"ids"}`,
		`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_MODALITY","equals":"CT"},` +
			`{"subject":"CONDITION_SUBJECT_MANUFACTURER","prefix":"GE","negate":true},{"subject":"CONDITION_SUBJECT_MODEL_NAME","present":true}]}`,
		`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_MODALITY","equals":"CT","negate":true}]}`,
		// Text the form would trim or split: kept as written, never rewritten.
		`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_MODALITY","equals":"CT"},` +
			`{"subject":"CONDITION_SUBJECT_MANUFACTURER","equals":"X\nnot modality equals CT"}]}`,
		`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_MANUFACTURER","equals":"GE "}]}`,
		`{"selector":{"valuePattern":{"pattern":" X","vr":"PN"}},"action":{"remove":{}}}`,
		`{"selector":{"privateElement":{"creator":" ACME","group":"0029","element":"10"}},"action":{"remove":{}}}`,
		`{"selector":{"contentItem":{"scheme":"DCM ","value":"121008"}},"action":{"remove":{}}}`,
		`{"selector":{"privateElement":{"creator":"ACME","group":"0029","element":"XX"}},"action":{"remove":{}}}`,
		`{"selector":{"keyword":"PatientName"},"action":{"keep":{}},"when":[{"subject":"CONDITION_SUBJECT_MANUFACTURER","prefix":"` + strings.Repeat("A", 300) + `"}]}`,
		`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_MANUFACTURER","equals":"A\u0090B"}]}`,
		`{"selector":{"contentItem":{"scheme":"DCM","value":"12\u0090"}},"action":{"remove":{}}}`,
		`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_MODALITY","equals":""}]}`,
		`{"selector":{"keyword":"PatientName"},"action":{"remove":{}},"when":[{"subject":"CONDITION_SUBJECT_MODALITY","equals":"CT"},{"subject":"CONDITION_SUBJECT_MANUFACTURER","equals":""}]}`,
		`{"selector":{"keyword":"PatientName"},"action":{"replace":{"constant":" X"}}}`,
		`{"selector":{"keyword":"PatientName"},"action":{"set":{"constant":"A\nB"}}}`,
		`{"name":" n2 ","selector":{"keyword":"PatientName"},"action":{"remove":{}}}`,
		`{"name":" n1 ","selector":{"keyword":"PatientName"},"action":{"remove":{}},"reason":" why "}`,
	}, ","))
	for i, prev := range doc.GetRules() {
		got, err := ruleFromForm(formScreen{fields: ruleFields(prev)}, prev)
		if err != nil {
			t.Fatalf("rule %d: %v", i+1, err)
		}
		if !proto.Equal(got, prev) {
			t.Errorf("rule %d came back as %v, want %v", i+1, got, prev)
		}
	}
}

// TestRuleFormRefusesWhatTheProfileRefuses guards each field of these kinds:
// a private group that is even, an element that is not two hex digits, a
// missing creator or code, a pattern that is not a regular expression, a
// condition line the form cannot read and a second condition with no first
// are refused in the form's words, and a selector changed to a kind that
// takes no private elements does not carry the setting along.
func TestRuleFormRefusesWhatTheProfileRefuses(t *testing.T) {
	private := func(over ...string) []string {
		return append([]string{lblSelects, selectsPrivate, lblCreator, "ACME", lblPrivGroup, "0019", lblPrivElement, "10", lblProfileAction, "remove"}, over...)
	}
	for _, c := range []struct {
		name  string
		pairs []string
		says  string
	}{
		{"an even group", private(lblPrivGroup, "0018"), "four hex digits, odd"},
		{"a group too long", private(lblPrivGroup, "00190"), "four hex digits, odd"},
		{"an element of one digit", private(lblPrivElement, "1"), "two hex digits"},
		{"no creator", private(lblCreator, ""), "private creator"},
		{"a creator with a backslash", private(lblCreator, `A\B`), "no backslash"},
		{"no code scheme", []string{lblSelects, selectsContent, lblConceptValue, "121008", lblProfileAction, "remove"}, "code"},
		{"a pattern that does not compile", []string{lblSelects, selectsPattern, lblValuePattern, "(", lblProfileAction, "remove"}, "not a regular expression"},
		{"no pattern", []string{lblSelects, selectsPattern, lblProfileAction, "remove"}, "1 to 256 bytes"},
		{"a pattern too long in bytes", []string{lblSelects, selectsPattern, lblValuePattern, strings.Repeat("é", 130), lblProfileAction, "remove"}, "1 to 256 bytes"},
		{"an unknown subject", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondOn, "modality", lblCondTest, "equals", lblCondValue, "CT", lblCondMore, "color equals red"}, "no known subject"},
		{"an unknown test", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondOn, "modality", lblCondTest, "equals", lblCondValue, "CT", lblCondMore, "modality sounds like CT"}, "no known test"},
		{"a test with no text", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondOn, "modality", lblCondTest, "equals", lblCondValue, "CT", lblCondMore, "modality equals"}, "needs the text"},
		{"text after is present", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondOn, "modality", lblCondTest, "equals", lblCondValue, "CT", lblCondMore, "modality is present CT"}, "takes no text"},
		{"more with no first", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondMore, "modality equals CT"}, "before adding more"},
		{"too many", []string{lblElement, "PatientName", lblProfileAction, "remove", lblCondOn, "modality", lblCondTest, "equals", lblCondValue, "CT",
			lblCondMore, strings.Repeat("modality equals CT\n", 16)}, "at most 16"},
	} {
		t.Run(c.name, func(t *testing.T) {
			pairs := c.pairs
			if !slices.Contains(pairs, lblSelects) {
				pairs = append([]string{lblSelects, selectsElement}, pairs...)
			}
			_, err := ruleFromForm(ruleForm(t, pairs...), nil)
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("the form wrote it, or said %v, want a refusal with %q", err, c.says)
			}
		})
	}

	prev := editorDocument(t, `{"selector":{"group":"0029","includePrivate":true},"action":{"remove":{}}}`).GetRules()[0]
	f := formScreen{fields: ruleFields(prev)}
	setRuleField(t, &f, lblSelects, "tag")
	f = ruleFormChanged(f, f.index(lblSelects), prev)
	setRuleField(t, &f, lblSelector, "00100010")
	got, err := ruleFromForm(f, prev)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetSelector().GetIncludePrivate() {
		t.Errorf("a tag selector kept include_private, which the profile refuses with a tag: %v", got)
	}
}

// TestRuleFormCarriesIncludePrivateOnlyWithinAKind guards the setting that
// private elements are selected too: a group selector that has it, changed to
// a value pattern, does not gain it on the pattern.
func TestRuleFormCarriesIncludePrivateOnlyWithinAKind(t *testing.T) {
	prev := editorDocument(t, `{"selector":{"group":"0029","includePrivate":true},"action":{"remove":{}}}`).GetRules()[0]
	f := formScreen{fields: ruleFields(prev)}
	setRuleField(t, &f, lblSelects, selectsPattern)
	f = ruleFormChanged(f, f.index(lblSelects), prev)
	setRuleField(t, &f, lblValuePattern, "X")
	got, err := ruleFromForm(f, prev)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetSelector().GetIncludePrivate() {
		t.Errorf("a pattern made from a group selector gained include_private: %v", got)
	}
	same, err := ruleFromForm(formScreen{fields: ruleFields(prev)}, prev)
	if err != nil || !same.GetSelector().GetIncludePrivate() {
		t.Errorf("a group selector kept as a group lost include_private: %v, %v", same, err)
	}
}

// TestPrivateBlockElementAcceptsEitherCaseOfXX guards the element that stands
// for a whole private block: the server reads xx in either case, so the form
// does not refuse what the server holds.
func TestPrivateBlockElementAcceptsEitherCaseOfXX(t *testing.T) {
	for _, s := range []string{"xx", "XX", "1a", "1A"} {
		if !privateBlockElement(s) {
			t.Errorf("%q is refused", s)
		}
	}
	for _, s := range []string{"x", "xxx", "1g", ""} {
		if privateBlockElement(s) {
			t.Errorf("%q is accepted", s)
		}
	}
}
