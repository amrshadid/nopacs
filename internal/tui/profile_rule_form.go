// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/amrshadid/go-dicom/tag"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the form of one rule of the rules editor and the form of a
// profile's options: what a rule selects (an element picked from the data
// dictionary by its keyword, name or tag as typed, or a tag, a group, a VR or
// a path written out), what it does with the action's one parameter, one
// conditions, and why; and the bases, the default for an element no rule
// names and the largest date shift. A selector or a condition of a kind the
// form does not know is kept as it is, so opening and saving a rule never
// loses what the form cannot show.

// The labels of the rule form's fields.
const (
	lblProfileRuleName = "Name"
	lblSelects         = "Selects"
	lblElement         = "Element"
	lblSelector        = "Written as"
	lblProfileAction   = "Action"
	lblRuleValue       = "Value"
	lblCondOn          = "Condition on"
	lblCondTest        = "Condition test"
	lblCondValue       = "Condition value"
	lblRuleReason      = "Reason"
	lblBases           = "Bases"
	lblUnnamed         = "Unnamed elements"
	lblDateShift       = "Date shift days"
	keptAsItIs         = "as it is"
	selectsElement     = "element"
)

// selectorKinds are the selectors the form writes: an element by keyword from
// the dictionary, a tag, group, VR or path written out, a private creator's
// element or block, the value of the content items a concept names, or the
// elements whose value matches a pattern.
var selectorKinds = []string{selectsElement, "tag", "group", "VR", "path", selectsPrivate, selectsContent, selectsPattern}

// actionKinds are the actions, as ProfileAction's fields name them, in the
// order a person reaches for them.
var actionKinds = []string{"keep", "remove", "empty", "replace", "set", "hash", "uid", "shift", "generalize", "clean", "dummy",
	"remove_unless_required", "redact", "lookup", "quarantine"}

// valueHints say what the Value field takes for each action that has a
// parameter; an action not listed takes none.
var valueHints = map[string]string{
	"replace":                "the new value: a constant, or a template such as SUBJ-{#PatientID}",
	"set":                    "the value: a constant, or a template such as SUBJ-{#PatientID}",
	"remove_unless_required": "what a Type 1 element becomes: empty, dummy or uid",
	"redact":                 "the regular expression whose matches are cut out, such as MRN\\d{6}",
	"lookup":                 "the name of the tenant's lookup table",
}

// conditionSubjects are the facts a condition may read, by the words the
// form shows them in.
var conditionSubjects = []struct {
	word string
	s    v1.ConditionSubject
}{
	{"modality", v1.ConditionSubject_CONDITION_SUBJECT_MODALITY}, {"SOP class UID", v1.ConditionSubject_CONDITION_SUBJECT_SOP_CLASS_UID},
	{"manufacturer", v1.ConditionSubject_CONDITION_SUBJECT_MANUFACTURER}, {"model name", v1.ConditionSubject_CONDITION_SUBJECT_MODEL_NAME},
	{"software versions", v1.ConditionSubject_CONDITION_SUBJECT_SOFTWARE_VERSIONS}, {"receiver name", v1.ConditionSubject_CONDITION_SUBJECT_RECEIVER},
	{"calling AE title", v1.ConditionSubject_CONDITION_SUBJECT_CALLING_AE_TITLE}, {"called AE title", v1.ConditionSubject_CONDITION_SUBJECT_CALLED_AE_TITLE},
}

// conditionTests are a condition's tests, by the words the form shows them in.
var conditionTests = []string{"equals", "starts with", "matches", "is present", "is absent"}

// dictionaryItems are the standard elements of go-dicom's data dictionary as
// a picker offers them: the keyword, with the tag written both ways, the name
// and the VR beside it, so typing a keyword, a name or a tag narrows to it. It
// is built once and filtered in memory as text is typed: no request is made
// for a key press.
var dictionaryItems = sync.OnceValue(func() []pickItem {
	items := make([]pickItem, 0, len(tag.StandardDicomDictionary))
	for t, info := range tag.StandardDicomDictionary {
		if info == nil || info.Keyword == "" {
			continue
		}
		hex := strings.ToUpper(strconv.FormatUint(uint64(t)|1<<32, 16)[1:])
		desc := hex + " (" + hex[:4] + "," + hex[4:] + ") " + info.Name + ", " + info.VR
		if info.Retired {
			desc += ", retired"
		}
		items = append(items, pickItem{word: info.Keyword, desc: desc})
	}
	slices.SortFunc(items, func(a, b pickItem) int { return cmp.Compare(a.word, b.word) })
	return items
})

// ruleFields are the fields of the rule form, preset from prev (nil for a new
// rule).
func ruleFields(prev *v1.ProfileRule) []formField {
	sel := prev.GetSelector()
	kinds, kindAt := slices.Clone(selectorKinds), 0
	switch sel.GetKind().(type) {
	case nil, *v1.ProfileSelector_Keyword:
	case *v1.ProfileSelector_Tag:
		kindAt = 1
	case *v1.ProfileSelector_Group:
		kindAt = 2
	case *v1.ProfileSelector_Vr:
		kindAt = 3
	case *v1.ProfileSelector_Path:
		kindAt = 4
	case *v1.ProfileSelector_PrivateElement:
		kindAt = 5
	case *v1.ProfileSelector_ContentItem:
		kindAt = 6
	case *v1.ProfileSelector_ValuePattern:
		kindAt = 7
	default:
		kinds = append(kinds, keptAsItIs)
		kindAt = len(kinds) - 1
	}
	if kindAt >= 5 && kindAt < len(selectorKinds) && !selectorIsPlain(sel) {
		// Text the form would trim or break is kept as written, not rewritten.
		kinds = append(kinds, keptAsItIs)
		kindAt = len(kinds) - 1
	}
	act, value := "keep", ""
	if a := prev.GetAction(); a != nil {
		act, value = actionOf(a)
	}
	fields := []formField{
		filled(lblProfileRuleName, "optional, unique among the rules: 1 to 64 of a-z, 0-9, '.', '_' and '-'; required for quarantine, whose name is the reason", prev.GetName()),
		{label: lblSelects, choices: kinds, sel: kindAt, hint: "an element from the dictionary, a tag, a group, a VR or a path written out, a private creator's element or block, a structured report's content item, or the elements whose value matches a pattern"},
	}
	fields = append(fields, selectorFields(kinds[kindAt], sel)...)
	fields = append(fields, []formField{
		{label: lblProfileAction, choices: actionKinds, sel: max(slices.Index(actionKinds, act), 0), hint: "what happens to each element it selects"},
		filled(lblRuleValue, valueHintOf(act), value),
	}...)
	fields = append(fields, conditionFields(prev.GetWhen())...)
	return append(fields, filled(lblRuleReason, "why the rule exists, shown wherever its effect is shown", prev.GetReason()))
}

// untouched is what the rule holds, prev, when the form's text for it is prev
// as the form shows it (trimmed): a value the person did not change is never
// rewritten, though the form trims it. Otherwise it is the text written.
func untouched(written, prev string) string {
	if written == formText(prev) {
		return prev
	}
	return written
}

// formText is text as a form's text field holds it: trimmed, and with the
// control characters the field cannot hold left out.
func formText(s string) string {
	return formScreen{fields: []formField{filled("", "", s)}}.value(0)
}

// selectorKindWord is the word of the "Selects" choice a selector is shown as.
func selectorKindWord(sel *v1.ProfileSelector) string {
	switch sel.GetKind().(type) {
	case *v1.ProfileSelector_Keyword:
		return selectsElement
	case *v1.ProfileSelector_Tag:
		return "tag"
	case *v1.ProfileSelector_Group:
		return "group"
	case *v1.ProfileSelector_Vr:
		return "VR"
	case *v1.ProfileSelector_Path:
		return "path"
	case *v1.ProfileSelector_PrivateElement:
		return selectsPrivate
	case *v1.ProfileSelector_ContentItem:
		return selectsContent
	case *v1.ProfileSelector_ValuePattern:
		return selectsPattern
	}
	return ""
}

// actionOf is an action's kind and its one parameter as the Value field
// holds it.
func actionOf(a *v1.ProfileAction) (kind, value string) {
	switch k := a.GetKind().(type) {
	case *v1.ProfileAction_Keep:
		return "keep", ""
	case *v1.ProfileAction_Remove:
		return "remove", ""
	case *v1.ProfileAction_Empty:
		return "empty", ""
	case *v1.ProfileAction_Replace:
		return "replace", k.Replace.GetConstant() + k.Replace.GetTemplate()
	case *v1.ProfileAction_Set:
		return "set", k.Set.GetConstant() + k.Set.GetTemplate()
	case *v1.ProfileAction_Hash:
		return "hash", ""
	case *v1.ProfileAction_Uid:
		return "uid", ""
	case *v1.ProfileAction_Shift:
		return "shift", ""
	case *v1.ProfileAction_Generalize:
		return "generalize", ""
	case *v1.ProfileAction_Clean:
		return "clean", ""
	case *v1.ProfileAction_Dummy:
		return "dummy", ""
	case *v1.ProfileAction_RemoveUnlessRequired:
		return "remove_unless_required", enumText(k.RemoveUnlessRequired.GetFallback().String(), "REQUIRED_FALLBACK_")
	case *v1.ProfileAction_Redact:
		return "redact", k.Redact.GetPattern()
	case *v1.ProfileAction_Lookup:
		return "lookup", k.Lookup.GetTable()
	case *v1.ProfileAction_Quarantine:
		return "quarantine", ""
	}
	return "keep", ""
}

// valueHintOf is what the Value field takes for an action.
func valueHintOf(act string) string {
	if h, ok := valueHints[act]; ok {
		return h
	}
	return "nothing: " + act + " takes no value"
}

// ruleFormChanged fits the form to what was picked: the Value field's hint to
// the action, and the fields that say what the rule selects to the kind of
// selector, those of the old kind going and those of the new one coming, preset
// from prev when it selected the same kind. What is written in a field the
// new kind has too (a tag, a group, a VR and a path share one) stays.
func ruleFormChanged(f formScreen, i int, prev *v1.ProfileRule) formScreen {
	switch f.fields[i].label {
	case lblProfileAction:
		if j := f.index(lblRuleValue); j >= 0 {
			f.fields = append([]formField{}, f.fields...)
			f.fields[j].hint = valueHintOf(f.value(i))
		}
	case lblSelects:
		from, to := i+1, f.index(lblProfileAction)
		if to < from {
			return f
		}
		block := selectorFields(f.value(i), prev.GetSelector())
		for k := range block {
			if old := f.index(block[k].label); old >= from && old < to && block[k].pick == nil && len(block[k].choices) == 0 {
				block[k].in = block[k].in.set(f.fields[old].in.value())
			}
		}
		f.fields = slices.Concat(f.fields[:from:from], block, f.fields[to:])
	}
	return f
}

// ruleFromForm is the rule the form describes. What the form does not show of
// prev is kept: a selector or conditions kept as they are, a clean's or a
// redact's text lists, a redact's replacement, a lookup's missing value.
func ruleFromForm(f formScreen, prev *v1.ProfileRule) (*v1.ProfileRule, error) {
	r := &v1.ProfileRule{Name: untouched(f.valueOf(lblProfileRuleName), prev.GetName()), Reason: untouched(f.valueOf(lblRuleReason), prev.GetReason())}
	written := f.valueOf(lblSelector)
	switch f.valueOf(lblSelects) {
	case selectsElement:
		kw := f.valueOf(lblElement)
		if kw == "" {
			return nil, fault.New(fault.Invalid, "pick the element the rule selects")
		}
		r.Selector = &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: kw}}
	case "tag":
		r.Selector = &v1.ProfileSelector{Kind: &v1.ProfileSelector_Tag{Tag: written}}
	case "group":
		r.Selector = &v1.ProfileSelector{Kind: &v1.ProfileSelector_Group{Group: written}}
	case "VR":
		r.Selector = &v1.ProfileSelector{Kind: &v1.ProfileSelector_Vr{Vr: strings.ToUpper(written)}}
	case "path":
		r.Selector = &v1.ProfileSelector{Kind: &v1.ProfileSelector_Path{Path: written}}
	case selectsPrivate, selectsContent, selectsPattern:
		sel, err := detailSelectorFromForm(f, f.valueOf(lblSelects))
		if err != nil {
			return nil, err
		}
		r.Selector = sel
	default:
		r.Selector = prev.GetSelector()
	}
	if r.GetSelector().GetKind() == nil {
		return nil, fault.New(fault.Invalid, "say what the rule selects")
	}
	if k := f.valueOf(lblSelects); slices.Contains([]string{"tag", "group", "VR", "path"}, k) && written == "" {
		return nil, fault.New(fault.Invalid, "write the "+k+" the rule selects in "+lblSelector)
	}
	// Private elements are selected too only with a group, a VR or a value
	// pattern; every other kind refuses the setting, and a setting made for one
	// kind says nothing of another, so it is carried over only when the rule
	// keeps its kind.
	if k := f.valueOf(lblSelects); prev.GetSelector() != nil && slices.Contains([]string{"group", "VR", selectsPattern}, k) && selectorKindWord(prev.GetSelector()) == k {
		r.Selector.IncludePrivate = prev.GetSelector().GetIncludePrivate()
	}
	act, err := actionFromForm(f.valueOf(lblProfileAction), f.valueOf(lblRuleValue), prev.GetAction())
	if err != nil {
		return nil, err
	}
	// An action whose text the form trims (a value with spaces around it or a
	// line break in it) is the rule's own again when the person left it alone.
	if pa := prev.GetAction(); pa != nil {
		if pk, pv := actionOf(pa); pk == f.valueOf(lblProfileAction) && untouched(f.valueOf(lblRuleValue), pv) == pv {
			act = pa
		}
	}
	r.Action = act
	when, err := conditionFromForm(f, prev.GetWhen())
	if err != nil {
		return nil, err
	}
	r.When = when
	return r, nil
}

// actionFromForm is the action of a kind with the Value field's text,
// keeping what the form does not show of prev.
func actionFromForm(kind, value string, prev *v1.ProfileAction) (*v1.ProfileAction, error) {
	need := func() error {
		if value == "" {
			return fault.New(fault.Invalid, kind+" needs a value: "+valueHintOf(kind))
		}
		return nil
	}
	a := &v1.ProfileAction{}
	switch kind {
	case "keep":
		a.Kind = &v1.ProfileAction_Keep{Keep: &v1.KeepAction{}}
	case "remove":
		a.Kind = &v1.ProfileAction_Remove{Remove: &v1.RemoveAction{}}
	case "empty":
		a.Kind = &v1.ProfileAction_Empty{Empty: &v1.EmptyAction{}}
	case "replace", "set":
		if err := need(); err != nil {
			return nil, err
		}
		if kind == "replace" {
			ra := &v1.ReplaceAction{Value: &v1.ReplaceAction_Constant{Constant: value}}
			if strings.Contains(value, "{#") {
				ra.Value = &v1.ReplaceAction_Template{Template: value}
			}
			a.Kind = &v1.ProfileAction_Replace{Replace: ra}
			break
		}
		sa := &v1.SetAction{Value: &v1.SetAction_Constant{Constant: value}}
		if strings.Contains(value, "{#") {
			sa.Value = &v1.SetAction_Template{Template: value}
		}
		a.Kind = &v1.ProfileAction_Set{Set: sa}
	case "hash":
		a.Kind = &v1.ProfileAction_Hash{Hash: &v1.HashAction{}}
	case "uid":
		a.Kind = &v1.ProfileAction_Uid{Uid: &v1.UidAction{}}
	case "shift":
		a.Kind = &v1.ProfileAction_Shift{Shift: &v1.ShiftAction{}}
	case "generalize":
		a.Kind = &v1.ProfileAction_Generalize{Generalize: &v1.GeneralizeAction{}}
	case "clean":
		a.Kind = &v1.ProfileAction_Clean{Clean: &v1.CleanAction{Lists: prev.GetClean().GetLists()}}
	case "dummy":
		a.Kind = &v1.ProfileAction_Dummy{Dummy: &v1.DummyAction{}}
	case "remove_unless_required":
		fb, ok := v1.RequiredFallback_value["REQUIRED_FALLBACK_"+strings.ToUpper(value)]
		if !ok || fb == 0 {
			return nil, fault.New(fault.Invalid, "remove_unless_required takes empty, dummy or uid as its value")
		}
		a.Kind = &v1.ProfileAction_RemoveUnlessRequired{RemoveUnlessRequired: &v1.RemoveUnlessRequiredAction{Fallback: v1.RequiredFallback(fb)}}
	case "redact":
		if value == "" && len(prev.GetRedact().GetLists()) == 0 {
			return nil, need()
		}
		a.Kind = &v1.ProfileAction_Redact{Redact: &v1.RedactAction{Pattern: value, Replacement: prev.GetRedact().GetReplacement(), Lists: prev.GetRedact().GetLists()}}
	case "lookup":
		if err := need(); err != nil {
			return nil, err
		}
		a.Kind = &v1.ProfileAction_Lookup{Lookup: &v1.LookupAction{Table: value, OnMissing: prev.GetLookup().GetOnMissing()}}
	case "quarantine":
		a.Kind = &v1.ProfileAction_Quarantine{Quarantine: &v1.QuarantineAction{}}
	default:
		return nil, fault.New(fault.Invalid, "pick an action")
	}
	return a, nil
}

// conditionText is one condition in words.
func conditionText(w *v1.ProfileCondition) string {
	subject := enumText(w.GetSubject().String(), "CONDITION_SUBJECT_")
	t := ""
	switch k := w.GetTest().(type) {
	case *v1.ProfileCondition_Equals:
		t = "equals " + k.Equals
	case *v1.ProfileCondition_Prefix:
		t = "starts with " + k.Prefix
	case *v1.ProfileCondition_Pattern:
		t = "matches " + k.Pattern
	case *v1.ProfileCondition_Present:
		t = "is present"
		if !k.Present {
			t = "is absent"
		}
	}
	if w.GetNegate() {
		t = "not: " + t
	}
	return subject + " " + t
}

// optionFields are the fields of a profile's options: its bases (the Annex E
// profile and the options after it, as the server ships them), what happens
// to an element no rule names, and the largest date shift.
func optionFields(doc *v1.ProfileDocument, known []*v1.ProfileBase) []formField {
	words := slices.Clone(doc.GetBases())
	labels := map[string]string{}
	for _, b := range known {
		if !b.GetAvailable() {
			continue
		}
		if !slices.Contains(words, b.GetName()) {
			words = append(words, b.GetName())
		}
		labels[b.GetName()] = b.GetName() + ": " + trunc(b.GetDescription(), 60)
	}
	unnamed := []string{"as the bases say", "keep", "remove"}
	shift := ""
	if d := doc.GetDateShiftDays(); d > 0 {
		shift = strconv.Itoa(int(d))
	}
	return []formField{
		multiOf(lblBases, "space marks a base; the first marked is the profile, the ones after it its options, in the order shown", words, labels, doc.GetBases()),
		{label: lblUnnamed, choices: unnamed, sel: int(doc.GetUnnamed()), hint: "what happens to an element no rule decides, other than a private one"},
		filled(lblDateShift, "the largest date shift, 1 to 3650 days; empty takes the bases', 365 when none says", shift),
	}
}

// applyOptions puts the options form's values on a copy of the document.
func applyOptions(doc *v1.ProfileDocument, f formScreen) error {
	doc.Bases = f.fields[f.index(lblBases)].chosenWords()
	doc.Unnamed = v1.UnnamedElements(f.fields[f.index(lblUnnamed)].sel) //nolint:gosec // G115: an index among three choices.
	doc.DateShiftDays = 0
	if s := f.valueOf(lblDateShift); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 3650 {
			return fault.New(fault.Invalid, "the date shift is a number of days from 1 to 3650, or empty")
		}
		doc.DateShiftDays = int32(n) //nolint:gosec // G115: bounded to 3650 above.
	}
	return nil
}
