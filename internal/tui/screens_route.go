// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newRuleSetList makes the list of a receiver's rule set versions, the newest
// first, with the one it runs marked. A version opens on its rules; the actions
// make the next version from the one under the cursor (its rules added to,
// removed and moved on a screen) or from a JSON file, activate one (an
// activation past an untried profile version is its own action, with a
// reason), explain what one decides for a file or an archived instance, try one
// on the latest studies and count the receptions each rule routed.
func newRuleSetList(c *ctx, tenant, receiver string) (screen, tea.Cmd) {
	l := newList(c, topicRuleSets, "Rule sets of "+clean(receiver), []column{{"VERSION", 7, 8}, {"RUNNING", 7, 7}, {"MADE", 8, 19}, {"BY", 6, 26}, {"DISCARD", 7, 8}, {"ARCHIVE", 7, 8}, {"FORWARD", 7, 8}, {"COMMENT", 7, 60}},
		"no rule set yet: tab, then make a version, builds the first from rules you add, or new from file takes a JSON file")
	l.crumbText = "rule sets"
	l.cmd = "nopacs route list " + shellArg(tenant) + " " + shellArg(receiver) + "     (versions of its rule set)"
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return ruleSetsPage(c, l.id, l.gen, token, tenant, receiver)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		rs, _ := r.ref.(*v1.RuleSet)
		return push(newRuleSetDetail(c, tenant, rs), nil)
	}
	l.note = func(row) string {
		return "tab, then new from file, makes a version from a JSON file; make a version starts from this one and edits its rules; activate, force activate and run none are chosen the same way"
	}
	version := func(ref any) int32 {
		rs, _ := ref.(*v1.RuleSet)
		return rs.GetVersion()
	}
	l.actions = append(l.actions, action{key: "h", help: "hits", needsRow: true, need: v1.Role_ROLE_READER, do: func(c *ctx, _ screen, ref any) tea.Cmd {
		s, cmd := newRouteHits(c, tenant, receiver, version(ref))
		return push(s, cmd)
	}})
	if c.acc.onTenant(tenant, v1.Role_ROLE_OPERATOR) {
		l.actions = append(l.actions,
			action{key: "x", help: "explain", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return push(newExplainForm(c, tenant, receiver, version(ref)), nil)
			}},
			action{key: "r", help: "dry run", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				return push(newDryRunForm(c, tenant, receiver, version(ref), 0), nil)
			}})
	}
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		// A masked key is refused every change of a receiver's rules.
		l.actions = append(l.actions,
			action{key: "v", help: "make a version (from this one; the first, with none yet)", do: func(c *ctx, _ screen, ref any) tea.Cmd {
				// With no row the first version is built from no rules.
				rs, _ := ref.(*v1.RuleSet)
				s, cmd := newRuleSetEditor(c, tenant, receiver, rs)
				return push(s, cmd)
			}},
			action{key: "n", help: "new from file", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newCreateRuleSetForm(c, tenant, receiver), nil) }},
			action{key: "g", help: "activate (tries it on the latest studies first)", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				// An activation changes what every later reception does, so
				// what the version would decide is shown before the name is
				// asked for; the dry run's result offers the activation.
				return push(newDryRunForm(c, tenant, receiver, version(ref), 0), nil)
			}},
			action{key: "f", help: "force activate", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				if rs, _ := ref.(*v1.RuleSet); len(rs.GetDiscardRules()) > 0 {
					// Such a version drops files for good, so what it would
					// have dropped is seen first; the dry run's result offers
					// the force too.
					return push(newDryRunForm(c, tenant, receiver, version(ref), 0), nil)
				}
				return push(newForceActivateForm(c, tenant, receiver, version(ref), 1), nil)
			}},
			action{key: "z", help: "run none", do: func(c *ctx, _ screen, _ any) tea.Cmd {
				return push(newActivateForm(c, tenant, receiver, 0, nil, 1), nil)
			}})
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newRuleSetDetail makes the screen of one rule set version: its archive rules
// in the order tried, what happens to a study none chooses, and its forward
// rules.
func newRuleSetDetail(c *ctx, tenant string, rs *v1.RuleSet) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Rule set " + clean(rs.GetReceiver()) + "@" + strconv.Itoa(int(rs.GetVersion())), ref: rs, panels: ruleSetPanels}
	d.purpose = placePurposes["tenant/receiver/rule-set"]
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		rs, _ := ref.(*v1.RuleSet)
		return getRuleSet(c, id, tenant, rs.GetReceiver(), rs.GetVersion())
	}
	return d
}

// newActivateForm asks for the receiver's name to be typed, then makes the
// receiver run the version, or none (0). It applies to receptions identified
// from then on; a study already made keeps where it went. tried, when the
// version was just tried on the latest studies, is shown above the question so
// what the change does is read before it is made; pop is how many screens to
// leave when it is done.
func newActivateForm(c *ctx, tenant, receiver string, version int32, tried *v1.DryRunRoutesResponse, pop int) screen {
	word := strconv.Itoa(int(version))
	heading := "Run rule set " + word + " on " + clean(receiver)
	about := "The receiver runs this version for receptions identified from now on; a study already made keeps where it went."
	if version == 0 {
		heading = "Run no rule set on " + clean(receiver)
		about = "The receiver then runs no rule set: every study goes as the receiver says."
	}
	intro := []string{about}
	switch {
	case tried != nil:
		intro = append(intro, triedLines(tried)...)
		if len(tried.GetDiscardRules()) > 0 {
			intro = append(intro, "Its discard rules drop files as they arrive. A dropped file is not archived and cannot be had back: activating the earlier version again stops it, and brings nothing back.")
		}
	case version != 0:
		intro = append(intro, "It was not tried here first: the dry run, from the version's actions, shows what it would do to the latest studies.")
	}
	intro = append(intro,
		"An archive rule that names a storage or a profile the tenant lacks refuses the activation; a profile version not tried over the receiver's last receptions is refused too, and forcing it is its own action, with a reason.",
		"To undo, activate the earlier version again: every version is kept.")
	f := formScreen{
		base:     base{c.newID()},
		heading:  heading,
		intro:    intro,
		fields:   []formField{{label: lblTypeName, hint: clean(receiver)}},
		want:     receiver,
		confirms: true,
		verb:     "activate",
		pop:      pop,
		refusal:  true,
		cmd:      "nopacs route activate " + clean(tenant) + " " + clean(receiver) + " " + word,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return activateRuleSet(c, f.id, tenant, receiver, version, false, "", false), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		return keepIdentifyingLabels(c, f, msg, func(c *ctx, owner int) tea.Cmd {
			return activateRuleSet(c, owner, tenant, receiver, version, false, "", true)
		}, nil)
	}
	return f
}

// maxTriedChanged is how many changed studies the activation's question names.
const maxTriedChanged = 3

// triedDiscards say what a dry run's discard rules would have dropped: the
// whole in a sentence, then each rule; none for a version without any.
func triedDiscards(r *v1.DryRunRoutesResponse) []string {
	if len(r.GetDiscardRules()) == 0 {
		return nil
	}
	out := []string{output.DiscardSummary(r)}
	for _, d := range r.GetDiscardRules() {
		line := "rule " + clean(d.GetRule()) + " would drop " + itoa(d.GetInstances()) + " instances, in " + itoa(int64(d.GetStudies())) + " of the studies"
		if n := d.GetUnknownInstances(); n > 0 {
			line += "; not known for " + itoa(n)
		}
		out = append(out, line)
	}
	return out
}

// triedLines say what a dry run found, for the question that follows it: the
// totals and the first studies that would go elsewhere.
func triedLines(r *v1.DryRunRoutesResponse) []string {
	studies := itoa(int64(len(r.GetStudies()))) + " studies"
	if len(r.GetStudies()) == 1 {
		studies = "1 study"
	}
	out := []string{"Tried on the latest " + studies + ": " + itoa(int64(r.GetSame())) + " the same, " + itoa(int64(r.GetChanged())) + " changed, " +
		itoa(int64(r.GetUnknown())) + " unknown."}
	out = append(out, triedDiscards(r)...)
	shown := 0
	for _, s := range r.GetStudies() {
		if s.GetOutcome() != v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED || shown == maxTriedChanged {
			continue
		}
		shown++
		out = append(out, "  "+s.GetPatientLabel()+"/"+s.GetStudyLabel()+" went by "+ruleWords(s.GetRecordedArchiveRule(), s.GetRecordedVersion())+", would go by "+whenOr(s.GetArchiveRule(), "no rule: the receiver's own storage"))
	}
	return out
}

// newExplainForm asks what to explain: an archived instance, or a DICOM file on
// this machine as the receiver would receive it. Values are hidden in the answer
// unless they are asked for, and asking is audited.
func newExplainForm(c *ctx, tenant, receiver string, version int32) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Explain rule set " + strconv.Itoa(int(version)) + " of " + clean(receiver),
		intro: []string{
			"Each rule of the version is tried on one file, and the answer says its result and the comparison that decided it.",
			"An archived header is de-identified, so a comparison on an attribute its profile removed is unknown. Give an instance or a file, one of the two.",
		},
		fields: []formField{
			catalogField("Instance", "an archived series or instance, picked from the catalog", catalogSpec{tenant: tenant, shallowest: levelSeries, deepest: levelInstance}, ""),
			{label: "File", hint: "or the path of a DICOM file, up to 64 MiB"},
			{label: "Calling AE", hint: "a file only: the AE title it is received from", kind: kindAE},
			{label: "Called AE", hint: "a file only: the AE title it is received with", kind: kindAE},
			{label: "Show values", choices: valuesChoices(c), hint: "yes: the values each comparison saw; recorded in the audit log, refused to a masked key"},
		},
		verb:    "explain",
		pop:     1,
		refusal: true,
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		instance, file := f.value(0), f.value(1)
		if (instance == "") == (file == "") {
			return nil, fault.New(fault.Invalid, "give an instance or a file, one of the two")
		}
		req := &v1.ExplainRouteRequest{Tenant: tenant, Receiver: receiver, Version: version, CallingAeTitle: f.value(2), CalledAeTitle: f.value(3), ShowValues: f.value(4) == "yes"}
		if instance != "" {
			t, err := parseTarget(instance, "")
			if err != nil || t.GetSeriesLabel() == "" {
				return nil, fault.New(fault.Invalid, "an instance is patient/study/series, with /uid for one instance")
			}
			req.Source = &v1.ExplainRouteRequest_Instance{Instance: &v1.RouteInstance{PatientLabel: t.GetPatientLabel(), StudyLabel: t.GetStudyLabel(), SeriesLabel: t.GetSeriesLabel()}}
		}
		return explainRoute(c, f.id, req, file), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(explainMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Explanation by " + clean(receiver) + "@" + strconv.Itoa(int(m.res.GetVersion())), ref: m, panels: explainPanels}
		return d, nil, true
	}
	return f
}

// newDryRunForm asks how many of the latest studies a version is tried on; a
// dry run only reads. Its result is where running the version is chosen, with
// the receiver's name typed; under is how many screens lie below the one the
// form was opened from that the activation also leaves.
func newDryRunForm(c *ctx, tenant, receiver string, version int32, under int) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Try rule set " + strconv.Itoa(int(version)) + " of " + clean(receiver),
		intro: []string{
			"The version is tried on the receiver's latest studies, and each is shown with the rules that routed it beside those the version would choose. Nothing is changed.",
			"A study whose result depends on a value its profile removed is unknown, never counted as matching or not.",
			"A version with discard rules is tried on every instance of those studies, and the result says how many each rule would have dropped.",
			"The result then offers to run the version on the receiver, so what it does is read before it is chosen.",
		},
		fields:  []formField{filled("Studies", "how many of the latest, 1 to 1000", "100")},
		verb:    "try",
		pop:     1,
		refusal: true,
		cmd:     "nopacs route dry-run " + clean(tenant) + " " + clean(receiver) + " --version " + strconv.Itoa(int(version)) + " --studies N",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		n, err := wholeIn(f.value(0), "studies", 1, 1000)
		if err != nil {
			return nil, err
		}
		return dryRunRoutes(c, f.id, tenant, receiver, version, n), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(dryRunMsg)
		if !ok {
			return nil, nil, false
		}
		d := detailScreen{base: base{c.newID()}, heading: "Dry run of " + clean(receiver) + "@" + strconv.Itoa(int(m.res.GetVersion())), ref: m, panels: dryRunPanels, topic: topicRuleSets,
			cmd: "nopacs route activate " + clean(tenant) + " " + clean(receiver) + " " + strconv.Itoa(int(m.res.GetVersion()))}
		// The version run is the one the server tried, never the one the form
		// was asked for: version 0 of a dry run is the running one, and
		// activating 0 would run none.
		if v := m.res.GetVersion(); v > 0 && c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
			pop := 2 + under
			d.panels = func(c *ctx, ref any) []panelSpec {
				next := rowsPanel(c, "What next", []pair{
					{"Shows", "what version " + strconv.Itoa(int(v)) + " would decide for the latest studies"},
					{"Run it", "from the next reception; the receiver's name is typed to confirm"},
					{"Force it", "past an untried profile version, with a reason in the audit log"},
					{"Not now", "esc leaves the receiver as it is; nothing was changed"},
				})
				next.wide = true
				return append([]panelSpec{next}, dryRunPanels(c, ref)...)
			}
			d.actions = []action{
				{key: "r", help: "run it on the receiver", group: "Run it", do: func(c *ctx, _ screen, _ any) tea.Cmd {
					return push(newActivateForm(c, tenant, receiver, v, m.res, pop), nil)
				}},
				{key: "f", help: "force it past an untried profile version, with a reason", group: "Run it", do: func(c *ctx, _ screen, _ any) tea.Cmd {
					return push(newForceActivateForm(c, tenant, receiver, v, pop), nil)
				}},
			}
		}
		return d, nil, true
	}
	return f
}

// newRouteHits makes the list of the receptions each rule routed, from the
// record each reception keeps, and of the files each discard rule dropped;
// "(default)" is a reception no archive rule chose, and NOT JUDGED the files
// kept because a discard rule could not be judged over them.
func newRouteHits(c *ctx, tenant, receiver string, version int32) (screen, tea.Cmd) {
	l := newList(c, topicRoutes, "Route hits of "+clean(receiver)+"@"+strconv.Itoa(int(version)), []column{{"VERSION", 7, 8}, {"PHASE", 5, 8}, {"RULE", 6, 40}, {"RECEPTIONS", 10, 12}, {"SERIES", 6, 12}, {"DROPPED", 7, 12}, {"OF STUDIES", 10, 10}, {"NOT JUDGED", 10, 10}, {"LAST", 8, 19}},
		"no rule routed a reception or dropped a file of this version")
	l.fetch = func(c *ctx, l listScreen, _ string) tea.Cmd {
		return routeHitsPage(c, l.id, l.gen, tenant, receiver, version)
	}
	nl, cmd := l.start(c)
	return nl, cmd
}
