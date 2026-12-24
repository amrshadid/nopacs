// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the parts of the rule form that write what a text of one
// field cannot say: the selectors of a private creator's block, of a content
// item's value and of a value pattern, and a rule's several conditions. Each
// field is checked here against what the profile document's own rules
// require, so the form never hands the editor a rule whose own words are
// malformed; the server still checks the rule as a whole (its action against
// its selector) before anything is stored.

// The labels of the fields of these selectors and of the conditions beyond
// the first.
const (
	lblCreator       = "Private creator"
	lblPrivGroup     = "Private group"
	lblPrivElement   = "Private element"
	lblConceptScheme = "Code scheme"
	lblConceptValue  = "Code value"
	lblCodeType      = "Item value type"
	lblValuePattern  = "Value pattern"
	lblPatternWhere  = "Pattern matches"
	lblPatternVR     = "Pattern VR"
	lblCondNegated   = "Condition negated"
	lblCondMore      = "More conditions"

	selectsPrivate = "private element"
	selectsContent = "content item"
	selectsPattern = "value pattern"

	anyWord = "any"
)

// patternVRs are the value representations a value pattern may be limited
// to: the ones whose text the file's character set governs (PS3.5 6.1.2.3).
var patternVRs = []string{"SH", "LO", "UC", "ST", "LT", "UT", "PN"}

// patternWhere are the two ways a pattern reads a value: all of a part, or
// anywhere in it.
var patternWhere = []string{"the whole value", "anywhere in it"}

// maxConditions is the most conditions a rule holds.
const maxConditions = 16

// selectorFields are the fields that say what a rule selects, for the kind
// of selector the form is on, preset from sel when it is of that kind: the
// data dictionary's picker for an element, what is written out for a tag, a
// group, a VR or a path, and the fields of the three kinds that need several.
// A selector kept as it is has none.
func selectorFields(kind string, sel *v1.ProfileSelector) []formField {
	switch kind {
	case selectsElement:
		return []formField{pickerField(lblElement, "the element, by keyword, name or tag as you type it: the data dictionary of PS3.6", "element", dictionaryItems(), sel.GetKeyword())}
	case "tag":
		return []formField{filled(lblSelector, "the element's tag: eight hex digits, such as 00081030", sel.GetTag())}
	case "group":
		return []formField{filled(lblSelector, "the group: four hex digits, such as 0010, or 60xx for the overlay groups", sel.GetGroup())}
	case "VR":
		return []formField{filled(lblSelector, "the value representation, such as PN or DA", sel.GetVr())}
	case "path":
		return []formField{filled(lblSelector, "an element at a place in sequences, such as ReferencedStudySequence[*]/StudyDescription", sel.GetPath())}
	case selectsPrivate:
		pe := sel.GetPrivateElement()
		return []formField{
			filled(lblCreator, "the creator as the file writes it, such as SIEMENS CSA HEADER (1 to 64 bytes)", pe.GetCreator()),
			filled(lblPrivGroup, "the odd private group, four hex digits from 0009 to FFFD, such as 0029", pe.GetGroup()),
			filled(lblPrivElement, "two hex digits of the element in the creator's block, such as 10, or xx for every element of the block", pe.GetElement()),
		}
	case selectsContent:
		ci := sel.GetContentItem()
		types := append([]string{anyWord}, profile.ValueTypes()...)
		return []formField{
			filled(lblConceptScheme, "the coding scheme of the concept name, such as DCM", ci.GetScheme()),
			filled(lblConceptValue, "the code value of the concept name, such as 121008", ci.GetValue()),
			{label: lblCodeType, choices: types, sel: max(slices.Index(types, ci.GetValueType()), 0), hint: "only items of this value type, or any"},
		}
	case selectsPattern:
		vp := sel.GetValuePattern()
		vrs := append([]string{anyWord}, patternVRs...)
		where := 0
		if vp.GetSearch() {
			where = 1
		}
		return []formField{
			filled(lblValuePattern, "a regular expression (RE2), at most 256 bytes, such as MRN\\d{6}", vp.GetPattern()),
			{label: lblPatternWhere, choices: patternWhere, sel: where, hint: "the pattern must match the whole value, or may be found anywhere in it"},
			{label: lblPatternVR, choices: vrs, sel: max(slices.Index(vrs, vp.GetVr()), 0), hint: "read only values of this VR, or any of " + strings.Join(patternVRs, ", ")},
		}
	}
	return nil
}

// detailSelectorFromForm is the selector of kind (selectsPrivate,
// selectsContent or selectsPattern) that the fields describe.
func detailSelectorFromForm(f formScreen, kind string) (*v1.ProfileSelector, error) {
	switch kind {
	case selectsPrivate:
		creator, group, element := f.valueOf(lblCreator), f.valueOf(lblPrivGroup), f.valueOf(lblPrivElement)
		switch {
		case creator == "" || len(creator) > 64 || strings.ContainsAny(creator, "\\") || hasControlByte(creator):
			return nil, fault.New(fault.Invalid, "write the private creator in "+lblCreator+": 1 to 64 bytes, no backslash")
		case !privateGroup(group):
			return nil, fault.New(fault.Invalid, lblPrivGroup+" is four hex digits, odd, from 0009 to FFFD, such as 0029")
		case !privateBlockElement(element):
			return nil, fault.New(fault.Invalid, lblPrivElement+" is two hex digits, such as 10, or xx for the whole block")
		}
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_PrivateElement{PrivateElement: &v1.PrivateElement{Creator: creator, Group: group, Element: element}}}, nil
	case selectsContent:
		scheme, value := f.valueOf(lblConceptScheme), f.valueOf(lblConceptValue)
		if scheme == "" || value == "" {
			return nil, fault.New(fault.Invalid, "write the concept name's code in "+lblConceptScheme+" and "+lblConceptValue)
		}
		ci := &v1.ContentItemSelector{Scheme: scheme, Value: value}
		if t := f.valueOf(lblCodeType); t != anyWord {
			ci.ValueType = t
		}
		return &v1.ProfileSelector{Kind: &v1.ProfileSelector_ContentItem{ContentItem: ci}}, nil
	}
	pattern := f.valueOf(lblValuePattern)
	if err := checkPattern(pattern, "the "+lblValuePattern); err != nil {
		return nil, err
	}
	vp := &v1.ValuePatternSelector{Pattern: pattern, Search: f.valueOf(lblPatternWhere) == patternWhere[1]}
	if v := f.valueOf(lblPatternVR); v != anyWord {
		vp.Vr = v
	}
	return &v1.ProfileSelector{Kind: &v1.ProfileSelector_ValuePattern{ValuePattern: vp}}, nil
}

// plainText says a value goes through a form field exactly: the field trims
// its text, drops every control character and cuts it at its length, and a
// value any of that would change (spaces around it, a line break, a very long
// prefix) is kept as it is, so opening a rule and saving it never rewrites it.
func plainText(s string) bool {
	return formText(s) == s
}

// selectorIsPlain says the form can write the selector back as it is.
func selectorIsPlain(sel *v1.ProfileSelector) bool {
	switch k := sel.GetKind().(type) {
	case *v1.ProfileSelector_PrivateElement:
		return plainText(k.PrivateElement.GetCreator()) && plainText(k.PrivateElement.GetGroup()) && plainText(k.PrivateElement.GetElement())
	case *v1.ProfileSelector_ContentItem:
		return plainText(k.ContentItem.GetScheme()) && plainText(k.ContentItem.GetValue())
	case *v1.ProfileSelector_ValuePattern:
		return plainText(k.ValuePattern.GetPattern())
	}
	return true
}

// hasControlByte says whether s holds a control character.
func hasControlByte(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0
}

// checkPattern refuses an empty or too long pattern and one the RE2 syntax
// does not read, with what the pattern is called in the message.
func checkPattern(pattern, what string) error {
	if pattern == "" || len(pattern) > 256 {
		return fault.New(fault.Invalid, what+" is a regular expression of 1 to 256 bytes")
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fault.New(fault.Invalid, what+" is not a regular expression: "+err.Error())
	}
	return nil
}

// privateGroup says whether s is a private group: four hexadecimal digits,
// odd, from 0009 to FFFD (PS3.5 7.8).
func privateGroup(s string) bool {
	if len(s) != 4 {
		return false
	}
	n, err := strconv.ParseUint(s, 16, 32)
	return err == nil && n%2 == 1 && n >= 0x0009 && n <= 0xFFFD
}

// privateBlockElement says whether s names an element of a creator's block:
// two hexadecimal digits, or xx for every element (PS3.5 7.8.1).
func privateBlockElement(s string) bool {
	if strings.EqualFold(s, "xx") {
		return true
	}
	if len(s) != 2 {
		return false
	}
	_, err := strconv.ParseUint(s, 16, 32)
	return err == nil
}

// conditionWords is a condition as the form shows it: the subject's word, the
// test's word and the text the test compares with. ok is false for a
// condition of a subject or a test the form does not know.
func conditionWords(w *v1.ProfileCondition) (subject, test, value string, ok bool) {
	for _, s := range conditionSubjects {
		if s.s == w.GetSubject() {
			subject = s.word
		}
	}
	switch t := w.GetTest().(type) {
	case *v1.ProfileCondition_Equals:
		test, value = conditionTests[0], t.Equals
	case *v1.ProfileCondition_Prefix:
		test, value = conditionTests[1], t.Prefix
	case *v1.ProfileCondition_Pattern:
		test, value = conditionTests[2], t.Pattern
	case *v1.ProfileCondition_Present:
		test = conditionTests[3]
		if !t.Present {
			test = conditionTests[4]
		}
	}
	return subject, test, value, subject != "" && test != ""
}

// conditionTestWord is the word of the test a condition makes.
func conditionTestWord(w *v1.ProfileCondition) string {
	_, test, _, _ := conditionWords(w)
	return test
}

// conditionFields are the condition fields of the form, preset from a rule's
// conditions: the first in three fields and a negation, the others one to a
// line. A condition of a subject or a test the form does not know is kept as
// it is.
func conditionFields(when []*v1.ProfileCondition) []formField {
	subjects := []string{"always"}
	for _, s := range conditionSubjects {
		subjects = append(subjects, s.word)
	}
	on, test, value, negated, more := 0, 0, "", 0, ""
	if len(when) > 0 {
		known := true
		for _, w := range when {
			_, _, v, ok := conditionWords(w)
			// A condition with no text to compare with is one the form
			// refuses to write, though the profile holds it.
			empty := v == "" && w.GetTest() != nil && conditionTestWord(w) != conditionTests[3] && conditionTestWord(w) != conditionTests[4]
			known = known && ok && plainText(v) && !empty
		}
		if !known {
			subjects = append(subjects, keptAsItIs)
			on = len(subjects) - 1
		} else {
			subject, t, v, _ := conditionWords(when[0])
			on, test, value = slices.Index(subjects, subject), slices.Index(conditionTests, t), v
			if when[0].GetNegate() {
				negated = 1
			}
			var lines []string
			for _, w := range when[1:] {
				lines = append(lines, conditionLine(w))
			}
			more = strings.Join(lines, "\n")
		}
	}
	return []formField{
		{label: lblCondOn, choices: subjects, sel: on, hint: "always, or what of the file or its reception decides whether the rule applies"},
		{label: lblCondTest, choices: conditionTests, sel: test},
		filled(lblCondValue, "the text the test compares with; empty for is present and is absent", value),
		{label: lblCondNegated, choices: []string{"no", "yes"}, sel: negated, hint: "yes: the rule applies when the condition does not hold"},
		linesField(lblCondMore, "all of them must hold; one to a line: [not] SUBJECT TEST [TEXT], such as manufacturer starts with GE; ctrl+j starts a new line", more, 3),
	}
}

// conditionLine is a condition as one line of the More conditions field.
func conditionLine(w *v1.ProfileCondition) string {
	subject, test, value, ok := conditionWords(w)
	if !ok {
		return ""
	}
	line := subject + " " + test
	if value != "" {
		line += " " + value
	}
	if w.GetNegate() {
		line = "not " + line
	}
	return line
}

// conditionLineParsed reads one line of the More conditions field: a subject's
// word, a test's word and the text, after an optional "not".
func conditionLineParsed(line string) (*v1.ProfileCondition, error) {
	bad := func(why string) error {
		return fault.New(fault.Invalid, lblCondMore+": "+why+" in "+strconv.Quote(line)+"; write [not] SUBJECT TEST [TEXT]")
	}
	rest := strings.TrimSpace(line)
	w := &v1.ProfileCondition{}
	if r, ok := strings.CutPrefix(rest, "not:"); ok {
		rest, w.Negate = strings.TrimSpace(r), true
	} else if r, ok := strings.CutPrefix(rest, "not "); ok {
		rest, w.Negate = strings.TrimSpace(r), true
	}
	for _, s := range conditionSubjects {
		if r, ok := strings.CutPrefix(rest, s.word+" "); ok {
			w.Subject, rest = s.s, strings.TrimSpace(r)
			break
		}
	}
	if w.Subject == v1.ConditionSubject_CONDITION_SUBJECT_UNSPECIFIED {
		return nil, bad("no known subject")
	}
	test := ""
	for _, t := range conditionTests {
		if rest == t || strings.HasPrefix(rest, t+" ") {
			test, rest = t, strings.TrimSpace(strings.TrimPrefix(rest, t))
			break
		}
	}
	if test == "" {
		return nil, bad("no known test")
	}
	value := rest
	switch test {
	case "is present", "is absent":
		if value != "" {
			return nil, bad(test + " takes no text")
		}
		w.Test = &v1.ProfileCondition_Present{Present: test == "is present"}
		return w, nil
	}
	if value == "" {
		return nil, bad(test + " needs the text it compares with")
	}
	switch test {
	case "equals":
		w.Test = &v1.ProfileCondition_Equals{Equals: value}
	case "starts with":
		w.Test = &v1.ProfileCondition_Prefix{Prefix: value}
	default:
		if err := checkPattern(value, "the condition's pattern"); err != nil {
			return nil, err
		}
		w.Test = &v1.ProfileCondition_Pattern{Pattern: value}
	}
	return w, nil
}

// conditionFromForm is the rule's conditions: none for "always", the ones it
// had for "as it is", else the first the three fields and the negation
// describe, then one for each line of the More conditions field.
func conditionFromForm(f formScreen, prev []*v1.ProfileCondition) ([]*v1.ProfileCondition, error) {
	on := f.valueOf(lblCondOn)
	more := strings.TrimSpace(f.valueOf(lblCondMore))
	switch on {
	case "always":
		if more != "" || f.valueOf(lblCondNegated) == "yes" {
			return nil, fault.New(fault.Invalid, "set what the first condition reads in "+lblCondOn+" before adding more")
		}
		return nil, nil
	case keptAsItIs:
		return appendMoreConditions(slices.Clone(prev), more)
	}
	w := &v1.ProfileCondition{Negate: f.valueOf(lblCondNegated) == "yes"}
	for _, s := range conditionSubjects {
		if s.word == on {
			w.Subject = s.s
		}
	}
	value, test := f.valueOf(lblCondValue), f.valueOf(lblCondTest)
	if value == "" && test != "is present" && test != "is absent" {
		return nil, fault.New(fault.Invalid, "the condition needs the text its test compares with")
	}
	switch test {
	case "equals":
		w.Test = &v1.ProfileCondition_Equals{Equals: value}
	case "starts with":
		w.Test = &v1.ProfileCondition_Prefix{Prefix: value}
	case "matches":
		if err := checkPattern(value, "the condition's pattern"); err != nil {
			return nil, err
		}
		w.Test = &v1.ProfileCondition_Pattern{Pattern: value}
	default:
		w.Test = &v1.ProfileCondition_Present{Present: test == "is present"}
	}
	return appendMoreConditions([]*v1.ProfileCondition{w}, more)
}

// appendMoreConditions adds the conditions written one to a line, at most
// maxConditions in all.
func appendMoreConditions(out []*v1.ProfileCondition, more string) ([]*v1.ProfileCondition, error) {
	for line := range strings.SplitSeq(more, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		w, err := conditionLineParsed(line)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	if len(out) > maxConditions {
		return nil, fault.New(fault.Invalid, "a rule holds at most "+strconv.Itoa(maxConditions)+" conditions")
	}
	return out, nil
}
