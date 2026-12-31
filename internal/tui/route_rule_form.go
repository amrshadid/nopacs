// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the form of one archive rule of the rule set editor: what it
// matches (a field of the file's header picked from the dictionary, a test and
// a value, or a condition written out), the storage a matching study goes to
// and, optionally, the profile version its files are de-identified with.

// The labels of the archive rule form's fields.
const (
	lblArchName     = "Name"
	lblArchMatch    = "Match"
	lblArchField    = "Field"
	lblArchTest     = "Test"
	lblArchValue    = "Value"
	lblArchWritten  = "Written as"
	lblArchStorage  = "Storage"
	lblArchProfile  = "Profile"
	lblArchVersion  = "Profile version"
	matchEveryStudy = "every study"
	matchAField     = "a field of the file"
	matchWritten    = "written out"
	// noRuleProfile and noRuleVersion are the picks that leave the receiver's
	// own profile in force: a rule can replace the profile, never turn
	// de-identification off.
	noRuleProfile = "(the receiver's own)"
	noRuleVersion = "(none)"
)

// ruleTest is one test a match makes.
type ruleTest struct{ word, op, hint string }

// ruleTests are the tests a match makes, by the words the form shows and the
// operator of the condition language each is written with.
var ruleTests = []ruleTest{
	{"equals", "=", "the text compared with case and accents folded"},
	{"equals exactly", "==", "the text compared exactly"},
	{"starts with", "prefix", "the value begins with the text"},
	{"contains", "contains", "the text is somewhere in the value"},
	{"is present", "present", "the file holds the field, whatever its value"},
	{"is absent", "absent", "the file does not hold the field"},
}

// routeFieldItems are the fields a match may read: the received file's catalog
// fields, then the standard elements of the data dictionary by keyword. It is
// built once.
var routeFieldItems = sync.OnceValue(func() []pickItem {
	items := []pickItem{
		{word: "calling_ae", desc: "the AE title the file was received from; absent for a file not received by DIMSE"},
		{word: "called_ae", desc: "the AE title the file was received with; absent for a file not received by DIMSE"},
	}
	return append(items, dictionaryItems()...)
})

// ruleNamePattern is a rule's name as the server holds it: a tenant's name.
var ruleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// ruleNameOK checks a rule's name before it is kept: well formed and unique
// among the set's rules, but the one at skip, counted over the discard rules
// and then the archive rules, as the editor lists them.
func ruleNameOK(name string, doc *v1.RuleSet, skip int) error {
	if !ruleNamePattern.MatchString(name) {
		return fault.New(fault.Invalid, "a rule's name is 1 to 63 of a-z, 0-9 and -, starting with a letter")
	}
	for i, r := range doc.GetDiscardRules() {
		if i != skip && r.GetName() == name {
			return fault.New(fault.Invalid, "another rule is named "+name+": a rule's name is unique in the version")
		}
	}
	for i, r := range doc.GetArchiveRules() {
		if i+len(doc.GetDiscardRules()) != skip && r.GetName() == name {
			return fault.New(fault.Invalid, "another rule is named "+name+": a rule's name is unique in the version")
		}
	}
	for _, r := range doc.GetForwardRules() {
		if r.GetName() == name {
			return fault.New(fault.Invalid, "a forward rule is named "+name+": a rule's name is unique across every kind")
		}
	}
	return nil
}

// quoteValue writes text as a string of the condition language.
func quoteValue(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// conditionOf is the condition the match fields describe, empty for every
// study.
func conditionOf(f formScreen) (string, error) {
	switch f.valueOf(lblArchMatch) {
	case matchEveryStudy:
		return "", nil
	case matchWritten:
		w := f.valueOf(lblArchWritten)
		if w == "" {
			return "", fault.New(fault.Invalid, "write the condition in "+lblArchWritten+", or match every study")
		}
		return w, nil
	}
	field := f.valueOf(lblArchField)
	if field == "" {
		return "", fault.New(fault.Invalid, "pick the field the match reads")
	}
	test := f.valueOf(lblArchTest)
	i := slices.IndexFunc(ruleTests, func(t ruleTest) bool { return t.word == test })
	if i < 0 {
		return "", fault.New(fault.Invalid, "pick the test")
	}
	op := ruleTests[i].op
	if op == "present" || op == "absent" {
		return field + " " + op, nil
	}
	value := f.valueOf(lblArchValue)
	if value == "" {
		return "", fault.New(fault.Invalid, "give the text the test compares with")
	}
	return field + " " + op + " " + quoteValue(value), nil
}

// storageItems are the storages a rule may name: the tenant's primary storages
// of the online tier, since nothing is archived to a replica or to the archive
// tier first.
func storageItems(set choiceSet) []pickItem {
	var out []pickItem
	for _, st := range set.storageList {
		if slices.Contains(set.storages, st.GetName()) {
			out = append(out, storagePick(st))
		}
	}
	return out
}

// ruleFormFields are the archive rule form's fields, preset from prev (nil for
// a new rule).
func ruleFormFields(set choiceSet, prev *v1.ArchiveRule, name, tenant string) []formField {
	match, written := matchAField, ""
	if prev != nil {
		switch {
		case prev.GetWhen() == "":
			match = matchEveryStudy
		default:
			match, written = matchWritten, prev.GetWhen()
		}
	}
	storage := emptyChoice(lblArchStorage, "the tenant has no primary storage of the online tier for a rule to name")
	if items := storageItems(set); len(items) > 0 {
		storage = pickerField(lblArchStorage, "where a study this rule chooses is archived; a picker of the tenant's storages", "storage", items, prev.GetStorage())
	}
	profiles := []pickItem{{word: noRuleProfile, desc: "the files keep the receiver's profile"}}
	for _, p := range set.profiles {
		n, latest := splitProfile(p)
		profiles = append(profiles, pickItem{word: n, desc: "latest version " + latest})
	}
	preset := noRuleProfile
	if prev.GetProfile() != nil {
		preset = prev.GetProfile().GetName()
	}
	profile := pickerField(lblArchProfile, "optional: de-identify a study this rule chooses with this profile in place of the receiver's; only a receiver that de-identifies may run one", "profile", profiles, preset)
	version := pickerField(lblArchVersion, "the version of that profile, newest first; none when the receiver's own profile stays", "profile version", nil, "")
	version.pick.parent, version.pick.read = lblArchProfile, ruleProfileVersions(tenant)
	fields := []formField{filled(lblArchName, "1 to 63 of a-z, 0-9 and -, starting with a letter; unique in the version; kept in a reception's record as the rule that routed it", name)}
	fields = append(fields, matchFields([]string{matchEveryStudy, matchAField, matchWritten}, match, written,
		"every study takes this rule when no earlier one did; a field is read from the file's header; written out is a condition in the language a search uses",
		"such as Modality in (\"CT\", \"MR\") and SeriesDescription contains \"t1\"")...)
	return append(fields, storage, profile, version, defaceField(prev.GetDeface()))
}

// matchFields are the fields that say what a rule matches: the kind of match,
// one of matches, then the field, test and value of matchAField and the
// condition of matchWritten. example is one such condition.
func matchFields(matches []string, match, written, hint, example string) []formField {
	tests := make([]string, len(ruleTests))
	for i, t := range ruleTests {
		tests[i] = t.word
	}
	return []formField{
		{label: lblArchMatch, choices: matches, sel: max(slices.Index(matches, match), 0), hint: hint},
		pickerField(lblArchField, "the field to read: a catalog field or a standard element, by keyword, name or tag as you type it; never a patient's name or ID", "field", routeFieldItems(), ""),
		{label: lblArchTest, choices: tests, hint: "how the field is compared with the value"},
		filled(lblArchValue, "the text the test compares with; empty for is present and is absent", ""),
		filled(lblArchWritten, "only for written out, "+example+"; the server checks it when the version is made", written),
	}
}

// ruleProfileVersions reads the versions of the profile picked, or says there
// is none to pick when the receiver's own profile stays.
func ruleProfileVersions(tenant string) func(context.Context, *client.Client, string) ([]pickItem, bool, error) {
	read := profileVersionsOf(tenant)
	return func(ctx context.Context, cl *client.Client, profile string) ([]pickItem, bool, error) {
		if profile == noRuleProfile {
			return []pickItem{{word: noRuleVersion, desc: "the receiver's own profile stays"}}, false, nil
		}
		return read(ctx, cl, profile)
	}
}

// newArchiveRuleForm asks for one archive rule: a new one put at position at,
// or the rule prev at position at changed. The rule goes back to the editor.
func newArchiveRuleForm(c *ctx, e ruleSetEditor, prev *v1.ArchiveRule, at int, add bool) (screen, tea.Cmd) {
	heading := "Change rule " + strconv.Itoa(at+1) + " of " + clean(e.receiver)
	name := prev.GetName()
	if add {
		heading = "Add a rule to " + clean(e.receiver)
		name = "rule-" + strconv.Itoa(len(e.doc.GetArchiveRules())+1)
		for ruleNameOK(name, e.doc, -1) != nil && len(name) < 60 {
			name += "x"
		}
	}
	f := formScreen{base: base{c.newID()}, heading: heading, topic: topicRuleSets, verb: "keep it", refusal: true,
		intro: []string{
			"One archive rule: which studies it takes (the match), where they go (the storage) and, if you choose, the profile version their files are de-identified with. It goes into the working copy; nothing is stored yet.",
			"A match reads the file's header, and may not read who the patient is. The first rule whose match holds chooses, so the order of the rules, set on the editor, is the priority.",
		},
		fields: ruleFormFields(e.choices, prev, name, e.tenant),
		cmd:    "nopacs route create " + clean(e.tenant) + " " + clean(e.receiver) + " FILE",
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(pickReadMsg)
		if !ok {
			return nil, nil, false
		}
		// The version of the rule's own profile is picked again as the list
		// of versions arrives, so changing a rule keeps what it named.
		f = f.applyRead(m)
		if p := prev.GetProfile(); p != nil && f.valueOf(lblArchProfile) == p.GetName() && f.valueOf(lblArchVersion) == "" {
			f.fields = slices.Clone(f.fields)
			j := f.index(lblArchVersion)
			if i := slices.Index(f.fields[j].choices, strconv.Itoa(int(p.GetVersion()))); i >= 0 {
				f.fields[j].sel = i
			}
		}
		return f, nil, true
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		r, err := archiveRuleFromForm(f, prev, e.doc, at, add)
		if err != nil {
			return nil, err
		}
		m := ruleSetRuleMsg{at: at, add: add, rule: r}
		return func() tea.Msg {
			return backMsg{then: func() tea.Msg { return deliverMsg{to: e.id, msg: m} }}
		}, nil
	}
	// The versions of the profile already picked are read as the form opens.
	return f.startReads(c)
}

// archiveRuleFromForm is the rule the form describes, keeping what the form
// does not show of prev (its naming rule).
func archiveRuleFromForm(f formScreen, prev *v1.ArchiveRule, doc *v1.RuleSet, at int, add bool) (*v1.ArchiveRule, error) {
	skip := at + len(doc.GetDiscardRules())
	if add {
		skip = -1
	}
	name := f.valueOf(lblArchName)
	if err := ruleNameOK(name, doc, skip); err != nil {
		return nil, err
	}
	when, err := conditionOf(f)
	if err != nil {
		return nil, err
	}
	storage := f.valueOf(lblArchStorage)
	if storage == "" {
		return nil, fault.New(fault.Invalid, "pick the storage a study this rule chooses goes to")
	}
	r := &v1.ArchiveRule{Name: name, When: when, Storage: storage, Naming: prev.GetNaming(), Deface: defaceModeOf(f.valueOf(lblDeface))}
	if p := f.valueOf(lblArchProfile); p != "" && p != noRuleProfile {
		v, err := strconv.ParseInt(f.valueOf(lblArchVersion), 10, 32)
		if err != nil || v < 1 {
			return nil, fault.New(fault.Invalid, "pick the version of the profile "+p)
		}
		r.Profile = &v1.ProfileVersionRef{Name: p, Version: int32(v)}
	}
	return r, nil
}
