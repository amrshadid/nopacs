// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds the small forms the naming screen opens, one for each step:
// a ready-made rule, a template, an extractor and a sample value. Each one
// helps build its input (a picker of the placeholders, the attributes and the
// examples), has the server test what it makes before it hands it back, and
// shows the server's refusal, with the position and the fix, under the form.

// The labels of the naming forms' fields.
const (
	lblPreset    = "Preset"
	lblTemplate  = "Template"
	lblAddTo     = "Add to the template"
	lblHash      = "Hash an attribute"
	lblExtractor = "Extractor"
	lblAttribute = "Attribute"
	lblExample   = "Start from an example"
	lblPattern2  = "Pattern to match"
	lblOptional  = "Optional"
	lblRemoveIt  = "Remove it"
	lblSampleOf  = "Sample"
	lblSampleVal = "Value"
	newWord      = "new"
)

// backAndDeliver leaves the form and gives the screen under it a message.
func backAndDeliver(to int, msg tea.Msg) tea.Cmd {
	return func() tea.Msg {
		return backMsg{then: func() tea.Msg { return deliverMsg{to: to, msg: msg} }}
	}
}

// namingAttributeItems are the attributes a rule may name by keyword, each
// with its tag, name and VR, the way the data dictionary's picker words
// them. Any other attribute is written as a tag, (gggg,eeee), in the typed
// row of the picker.
var namingAttributeItems = sync.OnceValue(func() []pickItem {
	known := naming.Keywords()
	var out []pickItem
	for _, it := range dictionaryItems() {
		if _, ok := known[it.word]; ok {
			out = append(out, it)
		}
	}
	return out
})

// typedAttribute accepts an attribute written as a tag in the picker's typed
// row; the server judges every attribute again.
func typedAttribute(allowCreator bool) func(string) error {
	return func(text string) error {
		if allowCreator && strings.HasPrefix(text, "(") && strings.Count(text, ",") == 2 {
			return nil
		}
		if _, err := naming.ParseAttribute(text); err != nil {
			return fault.New(fault.Invalid, "write an attribute by keyword (PatientComments) or as a tag, (0010,4000)")
		}
		return nil
	}
}

// templateOf is the template of a level.
func templateOf(r *v1.NamingRule, level string) string {
	switch level {
	case "study":
		return r.GetStudy()
	case "series":
		return r.GetSeries()
	}
	return r.GetPatient()
}

// withLabelTemplate is a copy of the rule with the template of a level replaced.
func withLabelTemplate(r *v1.NamingRule, level, text string) *v1.NamingRule {
	out := plainRule(r)
	switch level {
	case "study":
		out.Study = text
	case "series":
		out.Series = text
	default:
		out.Patient = text
	}
	return out
}

// setPicked puts a word in a picker field, adding it to the choices when it
// is not among them.
func setPicked(fld *formField, word string) {
	i := slices.Index(fld.choices, word)
	if i < 0 {
		fld.choices = append(slices.Clone(fld.choices), word)
		fld.descs = append(slices.Clone(fld.descs), "")
		i = len(fld.choices) - 1
	}
	fld.sel = i
}

// presetIntro is what the preset form says: what it does, and the rule of the
// preset picked, once one is.
func presetIntro(p *v1.NamingPreset) []string {
	intro := []string{
		"A ready-made rule replaces the templates and extractors of this screen; change any of them after. The samples are made again from what the rule reads.",
		"Nothing is saved: the receiver keeps its rule until you test and save.",
		"",
	}
	if p == nil {
		return append(intro, "Pick one to see what it gives and its rule here.")
	}
	intro = append(intro, clean(p.GetName())+": "+clean(p.GetDescription()))
	for _, l := range namingRuleLines(p.GetRule()) {
		intro = append(intro, "  "+l)
	}
	return intro
}

// namingPresetForm picks a ready-made rule from the server's list, showing
// each one's description and, for the one picked, its templates.
func namingPresetForm(c *ctx, id int, v namingView) screen {
	items := make([]pickItem, len(v.presets))
	for i, p := range v.presets {
		items[i] = pickItem{word: p.GetName(), desc: p.GetDescription()}
	}
	pick := pickerField(lblPreset, "a ready-made rule by name; each is shown with what it gives", "ready-made rule", items, "")
	if len(items) == 0 {
		pick = emptyChoice(lblPreset, "the server lists no ready-made rule")
	}
	byName := func(name string) *v1.NamingPreset {
		for _, p := range v.presets {
			if p.GetName() == name {
				return p
			}
		}
		return nil
	}
	f := formScreen{
		base: base{id: c.newID()}, heading: "Naming: start from a ready-made rule", fields: []formField{pick},
		verb: "use it", refusal: true, topic: topicReceivers, cmd: "nopacs receiver naming presets " + clean(v.tenant),
	}
	f.intro = presetIntro(byName(f.valueOf(lblPreset)))
	f.changed = func(c *ctx, f formScreen, _ int) (formScreen, tea.Cmd) {
		f.intro = presetIntro(byName(f.valueOf(lblPreset)))
		return f, nil
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		p := byName(f.valueOf(lblPreset))
		if p == nil {
			return nil, fault.New(fault.Invalid, "pick the ready-made rule to start from")
		}
		rule := plainRule(p.GetRule())
		return backAndDeliver(id, namingRuleMsg{rule: rule, replace: true, samples: []map[string]string{exampleSample(rule)},
			from: "the ready-made rule " + clean(p.GetName())}), nil
	}
	return f
}

// namingTemplateForm edits the template of one label: the text is typed or
// built by picking placeholders from a list, which inserts them, and the
// server tests the result on the samples before the form hands it back.
func namingTemplateForm(c *ctx, id int, v namingView, level string) screen {
	items := namingPlaceholderItems(level, v.rule.GetExtractors())
	add := pickerField(lblAddTo, "a placeholder, a filter or a default; picking inserts it, and you can type a keyword or a tag, (0010,4000), to find others", "placeholder", items, "")
	add.pick.typed = typedAttribute(false)
	intro := []string{"The label of a new " + level + ": literal text and placeholders. A label holds " + labelCharacters + "; the text outside braces is used as it is.", ""}
	intro = append(intro, placeholderHelp...)
	f := formScreen{
		base: base{id: c.newID()}, heading: "Naming: " + level + " label", intro: intro, verb: "test",
		fields: []formField{
			filled(lblTemplate, "the template of a new "+level+"'s label, such as "+exampleTemplate(level), templateOf(v.rule, level)),
			add,
			{label: lblHash, choices: []string{"no", "yes"}, hint: "yes: an attribute picked above is inserted as its keyed hash, {#Keyword}, so nothing of its value is in the label"},
		},
		refusal: true, topic: topicReceivers,
	}
	f.typed = func(f formScreen) string { return literalFault(f.valueOf(lblTemplate)) }
	f.cmdOf = func(f formScreen) string {
		return namingUpdateCommand(v.tenant, v.receiver, withLabelTemplate(v.rule, level, f.valueOf(lblTemplate)), "", true)
	}
	f.changed = func(c *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
		if f.fields[i].label != lblAddTo || f.fields[i].sel < 0 {
			return f, nil
		}
		ti := f.index(lblTemplate)
		text := insertPlaceholder(f.fields[ti].in.value(), f.fields[i].choices[f.fields[i].sel], f.valueOf(lblHash) == "yes")
		f.fields = slices.Clone(f.fields)
		f.fields[ti].in = f.fields[ti].in.set(text)
		f.fields[i].sel = -1
		f.focus, f.armed = ti, false
		f.msg = literalFault(text)
		return f, nil
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		text := f.valueOf(lblTemplate)
		if text == "" {
			return nil, fault.New(fault.Invalid, "write the template, or pick a placeholder to start it")
		}
		return probeNaming(c, f.id, 0, v.tenant, v.receiver, withLabelTemplate(v.rule, level, text), v.samples, v.show), nil
	}
	f.result = probedResult(id)
	return f
}

// exampleTemplate is a template a level might hold, for a hint.
func exampleTemplate(level string) string {
	switch level {
	case "study":
		return "ses-{@visit:2}"
	case "series":
		return "{SeriesDescription:clean}_run-{@run:2}"
	}
	return "sub-{subject:clean}"
}

// probedResult is a form's reaction to the server's test of what it made: a
// refusal stays on the form, under the field, and an accepted rule goes back
// to the screen with its answer.
func probedResult(id int) func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
	return func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(namingProbedMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		if m.err != nil {
			f.msg = namingFaultLine(m.err)
			return f, nil, true
		}
		return f, backAndDeliver(id, namingRuleMsg{rule: m.rule, samples: m.samples, replace: true, res: m.res}), true
	}
}

// extractorChoices are the words of the extractor picker: a new one, or one
// of the rule's, by its number.
func extractorChoices(r *v1.NamingRule) []pickItem {
	items := []pickItem{{word: newWord, desc: "add an extractor"}}
	for i, e := range r.GetExtractors() {
		items = append(items, pickItem{word: itoa(int64(i + 1)), desc: extractorWords(e)})
	}
	return items
}

// namingExtractorForm adds, changes or removes an extractor: the attribute is
// picked, the pattern is typed or started from an example, and the server
// tests the rule before the form hands it back.
func namingExtractorForm(c *ctx, id int, v namingView) screen {
	which := pickerField(lblExtractor, "a new extractor, or one of this rule's by its number", "extractor", extractorChoices(v.rule), newWord)
	attr := pickerField(lblAttribute, "the attribute the pattern reads; type a keyword or a tag, (0010,4000), or a private one as (0029,\"CREATOR\",10)", "attribute", namingAttributeItems(), "")
	attr.pick.typed = typedAttribute(true)
	var examples []pickItem
	for _, e := range namingExamples {
		examples = append(examples, pickItem{word: e.word, desc: e.desc + ": " + e.pattern})
	}
	ex := pickerField(lblExample, "optional: a pattern to start from; it fills the pattern below, which you then adapt", "example", examples, "")
	fields := []formField{which, attr, ex,
		filled(lblPattern2, "an RE2 pattern that matches the whole value; each (?P<name>...) is a part the templates use as {name}, with a lower case name", ""),
		{label: lblOptional, choices: []string{"no", "yes"}, hint: "yes: a file whose attribute is missing or does not match gets empty parts instead of being held; every part used needs a default, {name|none}"}}
	if len(v.rule.GetExtractors()) > 0 {
		fields = append(fields, formField{label: lblRemoveIt, choices: []string{"no", "yes"}, hint: "yes: remove the extractor picked above; a template that uses its parts is then refused until it is changed"})
	}
	f := formScreen{
		base: base{id: c.newID()}, heading: "Naming: extractors",
		intro: []string{"An extractor takes named parts out of one attribute, such as the subject and the visit an operator typed into Patient Comments as SUBJECT^VISIT. At most 8; a part's name is used once across them.", ""},
		verb:  "test", fields: fields, refusal: true, topic: topicReceivers,
	}
	chosen := func(f formScreen) int {
		n, err := strconv.Atoi(f.valueOf(lblExtractor))
		if err != nil || n < 1 || n > len(v.rule.GetExtractors()) {
			return -1
		}
		return n - 1
	}
	f.cmdOf = func(f formScreen) string {
		rule := plainRule(v.rule)
		if i := chosen(f); i < 0 && f.valueOf(lblPattern2) != "" {
			rule.Extractors = append(rule.Extractors, &v1.NamingExtractor{Attribute: f.valueOf(lblAttribute), Pattern: f.valueOf(lblPattern2), Optional: f.valueOf(lblOptional) == "yes"})
		}
		return namingUpdateCommand(v.tenant, v.receiver, rule, "", true)
	}
	f.typed = func(f formScreen) string {
		p := f.valueOf(lblPattern2)
		if p == "" {
			return ""
		}
		if _, err := regexp.Compile(p); err != nil {
			return "the pattern is not a regular expression: " + clean(err.Error())
		}
		if len(partsOf(p)) == 0 {
			return "the pattern names no part: write (?P<subject>...) around what a template will use"
		}
		return ""
	}
	f.changed = func(c *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
		f.fields = slices.Clone(f.fields)
		switch f.fields[i].label {
		case lblExtractor:
			ai, pi, oi := f.index(lblAttribute), f.index(lblPattern2), f.index(lblOptional)
			if k := chosen(f); k >= 0 {
				e := v.rule.GetExtractors()[k]
				setPicked(&f.fields[ai], e.GetAttribute())
				f.fields[pi].in = f.fields[pi].in.set(e.GetPattern())
				f.fields[oi].sel = map[bool]int{false: 0, true: 1}[e.GetOptional()]
			} else {
				f.fields[ai].sel = -1
				f.fields[pi].in = field{}
				f.fields[oi].sel = 0
			}
		case lblExample:
			if f.fields[i].sel < 0 {
				return f, nil
			}
			pi := f.index(lblPattern2)
			f.fields[pi].in = f.fields[pi].in.set(namingExamples[slices.IndexFunc(namingExamples, func(e struct{ word, pattern, desc string }) bool {
				return e.word == f.fields[i].choices[f.fields[i].sel]
			})].pattern)
			f.fields[i].sel = -1
			f.focus, f.armed = pi, false
			f.msg = f.typed(f)
		}
		return f, nil
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		rule, at := plainRule(v.rule), chosen(f)
		if f.valueOf(lblRemoveIt) == "yes" {
			if at < 0 {
				return nil, fault.New(fault.Invalid, "pick the extractor to remove, by its number")
			}
			rule.Extractors = slices.Delete(rule.Extractors, at, at+1)
			// Templates that used its parts are refused on the screen, under
			// the template, where they are changed.
			return backAndDeliver(id, namingRuleMsg{rule: rule}), nil
		}
		x := &v1.NamingExtractor{Attribute: f.valueOf(lblAttribute), Pattern: f.valueOf(lblPattern2), Optional: f.valueOf(lblOptional) == "yes"}
		switch {
		case x.GetAttribute() == "":
			return nil, fault.New(fault.Invalid, "pick the attribute the pattern reads")
		case x.GetPattern() == "":
			return nil, fault.New(fault.Invalid, "write the pattern, or start from an example")
		case at < 0 && len(rule.Extractors) >= naming.MaxExtractors:
			return nil, fault.New(fault.Invalid, "a rule has at most "+itoa(naming.MaxExtractors)+" extractors")
		case at < 0:
			rule.Extractors = append(rule.Extractors, x)
		default:
			rule.Extractors[at] = x
		}
		return probeNaming(c, f.id, 0, v.tenant, v.receiver, rule, v.samples, v.show), nil
	}
	f.result = probedResult(id)
	return f
}

// namingSampleForm adds one attribute's value to a sample, a new one or one
// that exists, the attribute picked and preset to the first the rule reads
// that the sample lacks; the server tests the rule on the result.
func namingSampleForm(c *ctx, id int, v namingView) screen {
	choices := []pickItem{{word: newWord, desc: "a new sample"}}
	for i, s := range v.samples {
		choices = append(choices, pickItem{word: itoa(int64(i + 1)), desc: sampleWords(s)})
	}
	start := newWord
	if n := len(v.samples); n > 0 {
		start = itoa(int64(n))
	}
	next := func(word string) string {
		have := map[string]string{}
		if n, err := strconv.Atoi(word); err == nil && n >= 1 && n <= len(v.samples) {
			have = v.samples[n-1]
		}
		for _, a := range attributesOf(v.rule) {
			if _, ok := have[a]; !ok {
				return a
			}
		}
		return ""
	}
	attr := pickerField(lblAttribute, "the attribute the sample gives, preset to one the rule reads; type a keyword or a tag, (0010,4000)", "attribute", namingAttributeItems(), next(start))
	attr.pick.typed = typedAttribute(false)
	if a := next(start); a != "" {
		setPicked(&attr, a)
	}
	f := formScreen{
		base: base{id: c.newID()}, heading: "Naming: a sample value",
		intro: []string{"A sample stands for one file's header. Give the values the rule reads, such as Patient Comments SUBJ042^V2, and the screen shows the labels the rule would make. Samples are tried and forgotten: nothing is archived or stored.", ""},
		fields: []formField{
			pickerField(lblSampleOf, "which sample the value goes into", "sample", choices, start),
			attr,
			filled(lblSampleVal, "the value as the file's header holds it, such as SUBJ042^V2", ""),
		},
		verb: "try it", refusal: true, topic: topicReceivers, cmd: namingTestCommand(v.tenant, v.receiver),
	}
	f.changed = func(c *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
		if f.fields[i].label == lblSampleOf {
			f.fields = slices.Clone(f.fields)
			if a := next(f.valueOf(lblSampleOf)); a != "" {
				setPicked(&f.fields[f.index(lblAttribute)], a)
			}
		}
		return f, nil
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		a, val := f.valueOf(lblAttribute), f.valueOf(lblSampleVal)
		if a == "" || val == "" {
			return nil, fault.New(fault.Invalid, "pick the attribute and give its value")
		}
		samples := slices.Clone(v.samples)
		if n, err := strconv.Atoi(f.valueOf(lblSampleOf)); err == nil && n >= 1 && n <= len(samples) {
			cp := map[string]string{}
			for k, x := range samples[n-1] {
				cp[k] = x
			}
			cp[a], samples[n-1] = val, cp
		} else {
			if len(samples) >= maxNamingSampleRows {
				return nil, fault.New(fault.Invalid, "a test names at most "+itoa(maxNamingSampleRows)+" samples: add to one that exists")
			}
			samples = append(samples, map[string]string{a: val})
		}
		return probeNaming(c, f.id, 0, v.tenant, v.receiver, v.rule, samples, v.show), nil
	}
	f.result = probedResult(id)
	return f
}
