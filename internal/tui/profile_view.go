// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/cli/profiledoc"
	"github.com/amrshadid/nopacs/internal/deid/profile"
)

// This file is the seeing of a profile: its versions, each with its note,
// when and by whom it was made and where it is in force, and one version
// whole: what it does in plain words by class of element, its bases and
// their options, its own rules, the record its files carry, and the
// effective profile a receiver runs once the tenant's base is stacked under
// it. Nothing here changes anything; the keys lead to the editors and the
// trial.

// profileRefOf names a stored version.
func profileRefOf(name string, version int32) profile.Ref {
	return profile.Ref{Name: name, Version: version}
}

// versionWord writes a version as the commands name it: name@version.
func versionWord(name string, version int32) string { return name + "@" + strconv.Itoa(int(version)) }

// newProfileVersions makes the list of a profile's versions, newest first,
// each with where it is in force.
func newProfileVersions(c *ctx, tenant, name string) (screen, tea.Cmd) {
	l := newList(c, topicProfiles, "Profile "+clean(name)+" of "+clean(tenant),
		[]column{{"VERSION", 7, 7}, {"MADE", 8, 19}, {"BY", 6, 16}, {"IN FORCE", 8, 48}, {"NOTE", 8, 60}},
		"the profile has no version")
	l.crumbText = clean(name)
	l.cmd = "nopacs profile versions " + clean(tenant) + " " + clean(name)
	l.openWhat = "open the version"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return versionsPage(c, l.id, l.gen, token, tenant, name)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		vr, _ := r.ref.(versionRow)
		s, cmd := newVersionView(c, tenant, name, vr.v.GetVersion())
		return push(s, cmd)
	}
	l.paneRows, l.pane = 7, func(c *ctx, l listScreen, sel *row) []string {
		if sel == nil {
			return nil
		}
		vr, _ := sel.ref.(versionRow)
		where := "nowhere: a version runs once a receiver or an archive rule names it; tab, then put it in force, does that"
		if len(vr.where) > 0 {
			where = strings.Join(vr.where, ", ")
		}
		return paneCard(c, l.paneRoom(c), versionWord(name, vr.v.GetVersion()), []pair{
			{"In force", where},
			{"Note", output.Dash(vr.v.GetNote())},
			{"Open", "enter shows what it does in plain words, its bases and its own rules"},
		})
	}
	l.actions = versionActions(c, tenant, name, func(ref any) int32 {
		vr, _ := ref.(versionRow)
		return vr.v.GetVersion()
	})
	return l.start(c)
}

// versionActions are the keys that work on one version, on its list's rows
// and on its own screen: try it, explain a file by it, compare it with the
// version before, make a new version from it in the rules editor or in an
// editor of the document, put it in force on a receiver, and see a
// receiver's effective profile. version reads the version from what the
// cursor is on.
func versionActions(c *ctx, tenant, name string, version func(ref any) int32) []action {
	var as []action
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		as = append(as,
			action{key: "t", help: "try it on a sample", group: "Test", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return newTryFlow(c, tenant, name, version(ref))
			}},
			action{key: "x", help: "explain a file by it", group: "Test", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return newProfileExplainFlow(c, tenant, name, version(ref))
			}},
			action{key: "c", help: "compare with the version before", group: "Test", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				v := version(ref)
				if v <= 1 {
					return say("version 1 has no version before it; tab on the profile list, then compare two versions, compares any two")
				}
				return push(fetched(newDiffResult(c, tenant, profileRefOf(name, v-1), profileRefOf(name, v)), nil))
			}},
			action{key: "w", help: "effective at a receiver", group: "Open", do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return newEffectiveFlow(c, tenant)
			}})
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		as = append(as,
			action{key: "e", help: "edit its rules: a new version from it", group: "Change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return openRuleEditor(c, tenant, name, version(ref))
			}},
			action{key: "E", help: "open its document in your editor", group: "Change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return openDocumentEditor(c, tenant, name, version(ref))
			}},
			action{key: "f", help: "put it in force on a receiver", group: "Change", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return newInForceFlow(c, tenant, versionWord(name, version(ref)))
			}})
	}
	return as
}

// newVersionView makes the screen of one version (0 for the latest): what it
// does in plain words, its bases, its own rules and its record, read as it
// opens.
func newVersionView(c *ctx, tenant, name string, version int32) (screen, tea.Cmd) {
	heading := "Profile " + clean(name) + " (latest)"
	cmdWord := clean(name)
	if version > 0 {
		heading = "Profile " + versionWord(clean(name), version)
		cmdWord = versionWord(clean(name), version)
	}
	d := detailScreen{base: base{c.newID()}, heading: heading, ref: versionView{tenant: tenant}, topic: topicProfiles,
		cmd: "nopacs profile describe " + clean(tenant) + " " + cmdWord}
	d.panels = func(c *ctx, ref any) []panelSpec { return versionPanels(c, ref) }
	d.refetch = func(c *ctx, id int, _ any) tea.Cmd {
		cl := c.client
		return c.call(id, func(ctx context.Context) tea.Msg {
			vv, err := readVersionView(ctx, cl, tenant, name, version)
			if err != nil {
				return failMsg{err}
			}
			return detailMsg{ref: vv}
		})
	}
	d.actions = versionActions(c, tenant, name, func(ref any) int32 {
		vv, _ := ref.(versionView)
		if vv.v != nil {
			return vv.v.GetVersion()
		}
		return version
	})
	return fetched(d, nil)
}

// versionPanels draws a version: what it is and where it runs, what it does
// by class of element, its bases with what each does, its own rules, its
// text lists by their sizes, and the record its files carry.
func versionPanels(c *ctx, ref any) []panelSpec {
	vv, _ := ref.(versionView)
	v := vv.v
	if v == nil {
		return []panelSpec{rowsPanel(c, "Version", []pair{{"Reading", "the version, its description and the bases"}})}
	}
	where := "nowhere: a version runs once a receiver or an archive rule names it"
	if len(vv.where) > 0 {
		where = strings.Join(vv.where, ", ")
	}
	by := v.GetCreatedByKeyId()
	if by == "" {
		by = "local operator"
	}
	head := []pair{{"Version", versionWord(v.GetName(), v.GetVersion())}, {"Made", whenText(c, v.GetCreateTime()) + " by " + by},
		{"Note", output.Dash(v.GetNote())}, {"In force", where}, {"Checksum", output.Dash(v.GetChecksum())}}
	if e := v.GetExpanded(); e != nil {
		head = append(head, pair{"Unnamed elements", enumText(e.GetUnnamed().String(), "UNNAMED_ELEMENTS_")},
			pair{"Largest date shift", strconv.Itoa(int(e.GetDateShiftDays())) + " days"})
	}
	if v.GetTermsWithheld() {
		head = append(head, pair{"Withheld", "this key is masked and the version has text lists: their terms, its expanded form and what it does are not answered"})
	}
	panels := []panelSpec{rowsPanel(c, "Version", head)}
	if d := vv.desc; d != nil {
		var does []pair
		for _, cl := range d.GetClasses() {
			for _, e := range cl.GetEffects() {
				words := profiledoc.ActionWords[e.GetAction()]
				if words == "" {
					words = e.GetAction()
				}
				if e.GetConditional() {
					words += " (some under conditions)"
				}
				list := strings.Join(e.GetElements(), ", ")
				if n := e.GetElementsOmitted(); n > 0 {
					list += ", and " + itoa(int64(n)) + " more"
				}
				does = append(does, pair{profiledoc.ClassWords[cl.GetClass()] + ": " + words, list})
			}
		}
		for _, n := range d.GetNotes() {
			does = append(does, pair{"Whole profile", n})
		}
		panels = append(panels, panelSpec{title: "What it does", wide: true, lines: func(inner int) []string { return labeledLines(c, does, inner) }})
	}
	panels = append(panels, rowsPanel(c, "Bases", basePairs(v.GetDocument().GetBases(), vv.bases)))
	panels = append(panels, panelSpec{title: "Own rules", wide: true, lines: func(inner int) []string {
		return labeledLines(c, rulePairs(v.GetDocument().GetRules(), nil), inner)
	}})
	if lists := v.GetDocument().GetTextLists(); len(lists) > 0 {
		var ps []pair
		for _, l := range lists {
			ps = append(ps, pair{"List " + l.GetName(), "version " + itoa(int64(l.GetVersion())) + ", " + itoa(int64(len(l.GetTerms()))) + " terms (never shown)"})
		}
		panels = append(panels, rowsPanel(c, "Text lists", ps))
	}
	if m := vv.desc.GetMethod(); m != nil {
		var ps []pair
		for _, code := range m.GetCodes() {
			ps = append(ps, pair{"Code " + code.GetValue(), code.GetMeaning()})
		}
		if len(m.GetCodes()) == 0 {
			ps = append(ps, pair{"Codes", orWords(m.GetWithheld(), "none: it is built on no PS3.15 Annex E profile")})
		}
		ps = append(ps, pair{"Identity removed", output.Dash(m.GetIdentityRemoved())})
		panels = append(panels, rowsPanel(c, "Record each file carries (PS3.15 E.1.1)", ps))
	}
	return panels
}

// basePairs are a document's bases, each with what it does from the list the
// server ships: the first is the profile the others are options of.
func basePairs(names []string, known []*v1.ProfileBase) []pair {
	what := map[string]string{}
	for _, b := range known {
		what[b.GetName()] = b.GetDescription()
		if !b.GetAvailable() {
			what[b.GetName()] = "not available: " + b.GetUnavailableReason()
		}
	}
	if len(names) == 0 {
		return []pair{{"Bases", "none: only its own rules"}}
	}
	ps := make([]pair, 0, len(names))
	for i, n := range names {
		label := "Option"
		if i == 0 {
			label = "Base"
		}
		ps = append(ps, pair{label + " " + n, orWords(what[n], "a base this server does not list")})
	}
	return ps
}

// rulePairs are a document's own rules, each by its position and name with
// what it selects, what it does, when, and why; problems, by position, are
// shown under the rule they are in.
func rulePairs(rules []*v1.ProfileRule, problems map[int][]string) []pair {
	if len(rules) == 0 {
		return []pair{{"Rules", "none of its own: its bases decide every element"}}
	}
	ps := make([]pair, 0, len(rules))
	for i, r := range rules {
		ps = append(ps, pair{strconv.Itoa(i+1) + " " + output.Dash(r.GetName()), ruleText(r)})
		for _, p := range problems[i+1] {
			ps = append(ps, pair{"  problem", p})
		}
	}
	return ps
}

// ruleText is one rule in a line: what it selects, what it does, its
// conditions and its reason.
func ruleText(r *v1.ProfileRule) string {
	t := output.ProfileOneof(r.GetSelector()) + " -> " + output.ProfileOneof(r.GetAction())
	if n := len(r.GetWhen()); n > 0 {
		t += ", when " + conditionText(r.GetWhen()[0])
		if n > 1 {
			t += " and " + itoa(int64(n-1)) + " more"
		}
	}
	if r.GetReason() != "" {
		t += ": " + r.GetReason()
	}
	return t
}

// newEffectiveFlow reads the tenant's receivers and asks which one's
// effective profile to see: its profile stacked over the tenant's base.
func newEffectiveFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Effective profile in "+clean(tenant), "nopacs profile describe --effective "+clean(tenant)+" RECEIVER",
		choiceWant{receivers: true}, func(c *ctx, set choiceSet) screen { return newEffectiveForm(c, tenant, set) })
}

// deidReceivers are the tenant's receivers that de-identify, as a picker
// offers them, with the version each runs.
func deidReceivers(set choiceSet) []pickItem {
	var items []pickItem
	for _, r := range set.receiverList {
		if p := r.GetProfile(); p != nil {
			items = append(items, pickItem{word: r.GetName(), desc: "runs " + versionWord(p.GetName(), p.GetVersion())})
		}
	}
	return items
}

// newEffectiveForm asks for the receiver whose effective profile to show.
func newEffectiveForm(c *ctx, tenant string, set choiceSet) screen {
	items := deidReceivers(set)
	fld := pickerField(lblReceiver, "a receiver that de-identifies", "receiver", items, "")
	if len(items) == 0 {
		fld = emptyChoice(lblReceiver, "no receiver of the tenant de-identifies")
	}
	f := formScreen{base: base{c.newID()}, heading: "Effective profile in " + clean(tenant), topic: topicProfiles, verb: "show", refusal: true,
		intro:  []string{"What a receiver runs: its profile version stacked over the tenant's base profile (deid.base-profile), each element with the layer that decides it."},
		fields: []formField{fld},
	}
	f.cmdOf = func(f formScreen) string {
		return "nopacs profile describe --effective " + clean(tenant) + " " + orWords(clean(f.value(0)), "RECEIVER")
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		rcv := f.value(0)
		if rcv == "" {
			return nil, errPick("a receiver")
		}
		cl := c.client
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "profile describe", func(ctx context.Context) (*v1.DescribeProfileResponse, error) {
				return cl.Profiles.DescribeProfile(ctx, &v1.DescribeProfileRequest{Tenant: tenant, EffectiveReceiver: rcv})
			})
			return answer(res, err, func(r *v1.DescribeProfileResponse) tea.Msg { return effectiveMsg{receiver: rcv, res: r} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(effectiveMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		d := detailScreen{base: base{c.newID()}, heading: "Effective profile of " + clean(m.receiver), ref: m, topic: topicProfiles,
			cmd: "nopacs profile describe --effective " + clean(tenant) + " " + clean(m.receiver), panels: effectivePanels}
		return f, push(d, nil), true
	}
	return f
}

// effectiveMsg is a receiver's effective profile as described.
type effectiveMsg struct {
	receiver string
	res      *v1.DescribeProfileResponse
}

// effectivePanels draw a receiver's effective profile: for each class, what
// decides each element and the layer it came from.
func effectivePanels(c *ctx, ref any) []panelSpec {
	m, _ := ref.(effectiveMsg)
	head := []pair{{"Receiver", m.receiver}, {"Runs", versionWord(m.res.GetVersion().GetName(), m.res.GetVersion().GetVersion())},
		{"Layers", "the tenant's base profile, then the receiver's; a layer may only tighten the one under it"}}
	var ps []pair
	for _, e := range m.res.GetEffective() {
		t := e.GetAction() + " (" + e.GetLayer() + " " + e.GetLayerProfile() + ", " + output.RuleText(e.GetRule(), e.GetRuleName(), e.GetOrigin()) + ")"
		if e.GetConditional() {
			t += ", under conditions"
		}
		ps = append(ps, pair{profiledoc.ClassWords[e.GetClass()] + ": " + e.GetWhat(), t})
	}
	if len(ps) == 0 {
		ps = []pair{{"Elements", "none named"}}
	}
	return []panelSpec{rowsPanel(c, "Receiver", head),
		{title: "What decides each element", wide: true, lines: func(inner int) []string { return labeledLines(c, ps, inner) }}}
}

// newInForceFlow asks which receiver to run a version on; the receiver's own
// change flow follows, which tests the change on the server before it is
// saved.
func newInForceFlow(c *ctx, tenant, ver string) tea.Cmd {
	return newReceiverPickFlow(c, tenant, "Put "+clean(ver)+" in force", "tenant/receiver/change",
		"The receiver's change opens next with its values: pick "+clean(ver)+" for its de-identification, then the server tests the change (with a sample file, the version is tried on it) before anything is saved.",
		"nopacs receiver update "+clean(tenant)+" RECEIVER --profile "+clean(ver)+" --test-only")
}
