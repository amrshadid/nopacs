// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/randid"
)

// This file holds the steps that add or change a retention rule: what it
// matches, then its periods and action, each a form, with the values the
// steps share kept in one flow.

// ruleFlow is what the steps of one rule share: the rule being changed (nil
// for an add), the receivers and storages to pick among, the key made once for
// the flow so a save sent again makes one rule, and where the flow lands.
type ruleFlow struct {
	tenant    string
	old       *v1.RetentionRule
	receivers []pickItem
	storages  []pickItem
	idemKey   string
	// fromRule says the flow began on the rule's own screen, which is read
	// again when the flow ends and not opened a second time.
	fromRule bool
}

// ruleLoadedMsg is the answer of the reads the first step needs.
type ruleLoadedMsg struct {
	rule      *v1.RetentionRule
	receivers []pickItem
	storages  []pickItem
}

// ruleLoadScreen is shown while the rule being changed, and the receivers and
// storages a rule can match, are read; the first step replaces it.
type ruleLoadScreen struct {
	base
	heading string
	cmd     string
	failed  string
	build   func(c *ctx, m ruleLoadedMsg) (screen, tea.Cmd)
}

// newRuleFlow opens the steps that add a rule or, with rule given, change it:
// what it matches, its periods and action, then the server's check of what it
// would make due, and only then the save. fromRule says it was opened on the
// rule's own screen.
func newRuleFlow(c *ctx, tenant string, rule *v1.RetentionRule, fromRule bool) tea.Cmd {
	fl := ruleFlow{tenant: tenant, old: rule, fromRule: fromRule}
	heading := "Create a retention rule in " + clean(tenant)
	cmd := "nopacs retention rule create " + clean(tenant) + " NAME"
	if rule != nil {
		heading = "Change rule " + clean(rule.GetName())
		cmd = "nopacs retention rule update " + clean(tenant) + " " + clean(rule.GetName())
	} else {
		fl.idemKey = randid.Base32(10)
	}
	l := ruleLoadScreen{base: base{c.newID()}, heading: heading, cmd: cmd, build: fl.firstStep}
	cl, name := c.client, rule.GetName()
	call := c.call(l.id, func(ctx context.Context) tea.Msg {
		m := ruleLoadedMsg{}
		if name != "" {
			res, err := client.Call(ctx, cl, "retention rule show", func(ctx context.Context) (*v1.GetRetentionRuleResponse, error) {
				return cl.Retention.GetRetentionRule(ctx, &v1.GetRetentionRuleRequest{Tenant: tenant, Name: name})
			})
			if err != nil {
				return failMsg{err}
			}
			m.rule = res.GetRule()
		}
		var err error
		if m.receivers, m.storages, err = readRuleChoices(ctx, cl, tenant); err != nil {
			return failMsg{err}
		}
		return m
	})
	return push(l, call)
}

// readRuleChoices reads the receivers and the primary storages a rule may
// match, each with what it is.
func readRuleChoices(ctx context.Context, cl *client.Client, tenant string) (receivers, storages []pickItem, err error) {
	set, err := readChoices(ctx, cl, tenant, choiceWant{receivers: true, storages: true})
	if err != nil {
		return nil, nil, err
	}
	for _, r := range set.receiverList {
		receivers = append(receivers, receiverPick(r))
	}
	for _, st := range set.storageList {
		if st.GetReplicaOf() == "" {
			storages = append(storages, storagePick(st))
		}
	}
	return receivers, storages, nil
}

// update builds the first step when the reads come.
func (l ruleLoadScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case ruleLoadedMsg:
		next, cmd := l.build(c, msg)
		return l, func() tea.Msg { return replaceMsg{s: next, cmd: cmd} }
	case failMsg:
		l.failed = refusalLine(msg.err)
	case canceledMsg:
		l.failed = "canceled"
	case tea.KeyPressMsg:
		if msg.String() == "esc" {
			return l, back(false, "")
		}
	}
	return l, nil
}

// view says what is being read, or why it could not be.
func (l ruleLoadScreen) view(c *ctx) []string {
	if l.failed != "" {
		return append(wrap("The rule's steps could not be started: "+clean(l.failed), c.w), "", "esc goes back.")
	}
	return []string{c.st.faint("reading what a rule can match from the server")}
}

// title is the heading of the step to come.
func (l ruleLoadScreen) title(*ctx) string { return l.heading }

// command is the command of the flow.
func (l ruleLoadScreen) command(*ctx) string { return l.cmd }

// keys lists the one key.
func (ruleLoadScreen) keys() []keyHelp { return []keyHelp{{"esc", "back"}} }

// editing is false: the loader takes no text.
func (ruleLoadScreen) editing() bool { return false }

// helpTopic is the retention page.
func (ruleLoadScreen) helpTopic() topic { return topicRetention }

// ruleValues are what the steps hold so far, by label.
type ruleValues map[string]string

// ruleMode is which of ruleMatches a selector is.
func ruleMode(s *v1.RetentionSelector) int {
	switch {
	case s.GetStorage() != "":
		return 3
	case s.GetRoute() != "":
		return 2
	case s.GetReceiver() != "":
		return 1
	}
	return 0
}

// selectorOf is the selector the first step's values name: nil for every
// study.
func ruleSelector(v ruleValues) *v1.RetentionSelector {
	switch slices.Index(ruleMatches, v[lblRuleMatches]) {
	case 1:
		return &v1.RetentionSelector{Receiver: v[lblRuleReceiver]}
	case 2:
		return &v1.RetentionSelector{Receiver: v[lblRuleReceiver], Route: v[lblRuleRoute]}
	case 3:
		return &v1.RetentionSelector{Storage: v[lblRuleStorage]}
	}
	return nil
}

// ruleCommand is the command that does what the steps have gathered, with a
// placeholder for what is not chosen yet; testOnly asks only for the check.
func (fl ruleFlow) ruleCommand(v ruleValues, testOnly bool) string {
	verb, name := "create", orWords(clean(v[lblRuleName]), "NAME")
	if fl.old != nil {
		verb, name = "update", clean(fl.old.GetName())
	}
	cmd := "nopacs retention rule " + verb + " " + clean(fl.tenant) + " " + name
	switch sel := ruleSelector(v); {
	case sel.GetStorage() != "":
		cmd += " --storage " + clean(sel.GetStorage())
	case sel.GetReceiver() != "":
		cmd += " --receiver " + clean(sel.GetReceiver())
		if sel.GetRoute() != "" {
			cmd += " --route " + clean(sel.GetRoute())
		}
	}
	if p := v[lblRuleKeep]; p != "" {
		cmd += " --keep-at-least " + clean(p)
	}
	if p := v[lblRuleDue]; p != "" {
		cmd += " --dispose-after " + clean(p)
	}
	if a := v[lblRuleAction]; a != "" {
		cmd += " --action " + clean(a)
	}
	if testOnly {
		cmd += " --test-only"
	}
	return cmd
}

// firstStep builds the step that asks what the rule matches.
func (fl ruleFlow) firstStep(c *ctx, m ruleLoadedMsg) (screen, tea.Cmd) {
	fl.receivers, fl.storages = m.receivers, m.storages
	fl.old = m.rule
	v := ruleValues{}
	mode := 0
	if m.rule != nil {
		mode = ruleMode(m.rule.GetSelector())
		v[lblRuleReceiver], v[lblRuleRoute], v[lblRuleStorage] = m.rule.GetSelector().GetReceiver(), m.rule.GetSelector().GetRoute(), m.rule.GetSelector().GetStorage()
	}
	f := fl.matchForm(c, mode, v)
	return f.startReads(c)
}

// matchForm builds the first step with the fields its choice of what to
// match needs, holding the values given.
func (fl ruleFlow) matchForm(c *ctx, mode int, v ruleValues) formScreen {
	heading := "Create a retention rule in " + clean(fl.tenant) + ": what it matches"
	if fl.old != nil {
		heading = "Change rule " + clean(fl.old.GetName()) + ": what it matches"
	}
	f := formScreen{
		base: base{c.newID()}, heading: heading, verb: "next", topic: topicRetention, refusal: true,
		intro: []string{"A rule matches every study of the tenant, the studies that arrived at a receiver or were archived by one of its routes, or those archived first to a primary storage.",
			"Nothing is saved until the check at the end of the steps and your choice after it."},
	}
	f.fields = fl.matchFields(mode, v)
	f.cmdOf = func(f formScreen) string { return fl.ruleCommand(fl.firstValues(f), true) }
	f.changed = func(c *ctx, f formScreen, i int) (formScreen, tea.Cmd) {
		if f.fields[i].label != lblRuleMatches {
			return f, nil
		}
		nf := fl.matchForm(c, f.fields[i].sel, fl.firstValues(f))
		f.fields, f.focus = nf.fields, i
		return f.startReads(c)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		v := fl.firstValues(f)
		if fl.old == nil && v[lblRuleName] == "" {
			return nil, fault.New(fault.Invalid, "name the rule")
		}
		switch slices.Index(ruleMatches, v[lblRuleMatches]) {
		case 1, 2:
			if v[lblRuleReceiver] == "" {
				return nil, fault.New(fault.Invalid, "pick the receiver: enter opens the list")
			}
			if v[lblRuleMatches] == ruleMatches[2] && v[lblRuleRoute] == "" {
				return nil, fault.New(fault.Invalid, "pick the route of the receiver: enter opens the list")
			}
		case 3:
			if v[lblRuleStorage] == "" {
				return nil, fault.New(fault.Invalid, "pick the storage: enter opens the list")
			}
		}
		// The next step is the form's own answer, so the form stops waiting
		// before it is covered and is ready when the person comes back to it.
		return c.call(f.id, func(context.Context) tea.Msg { return ruleStepMsg{} }), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		if _, ok := msg.(ruleStepMsg); !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(fl.periodsForm(c, fl.firstValues(f)), nil), true
	}
	return f
}

// ruleStepMsg tells a step that its checks passed and the next one opens.
type ruleStepMsg struct{}

// matchFields are the fields of the first step for what the rule matches:
// the name of a new rule, the choice, and the pickers that choice needs.
func (fl ruleFlow) matchFields(mode int, v ruleValues) []formField {
	var fields []formField
	if fl.old == nil {
		fields = append(fields, formField{label: lblRuleName, hint: "1 to 63 lowercase letters, digits and hyphens", in: field{}.set(v[lblRuleName])})
	}
	fields = append(fields, formField{label: lblRuleMatches, choices: ruleMatches, sel: mode})
	if mode == 1 || mode == 2 {
		fields = append(fields, pickerField(lblRuleReceiver, "the receiver the studies arrived at", "receiver", fl.receivers, v[lblRuleReceiver]))
	}
	if mode == 2 {
		route := pickerField(lblRuleRoute, "an archive rule of the receiver's rule sets, read when the receiver is picked", "route", nil, "")
		route.pick.parent, route.pick.read = lblRuleReceiver, routesOf(fl.tenant)
		fields = append(fields, route)
	}
	if mode == 3 {
		fields = append(fields, pickerField(lblRuleStorage, "a primary storage the studies were first archived to", "storage", fl.storages, v[lblRuleStorage]))
	}
	return fields
}

// firstValues are the values of the first step, by label.
func (fl ruleFlow) firstValues(f formScreen) ruleValues {
	v := ruleValues{}
	for i, fld := range f.fields {
		v[fld.label] = f.value(i)
	}
	return v
}

// routesOf reads the routes of a receiver: the names of the archive rules of
// its rule sets, each once, which is what a rule's route names.
func routesOf(tenant string) func(ctx context.Context, cl *client.Client, receiver string) ([]pickItem, bool, error) {
	return func(ctx context.Context, cl *client.Client, receiver string) ([]pickItem, bool, error) {
		seen := map[string]bool{}
		var items []pickItem
		cut, err := readList(ctx, func(ctx context.Context, token string) (int, string, error) {
			res, err := client.Call(ctx, cl, "rule set list", func(ctx context.Context) (*v1.ListRuleSetsResponse, error) {
				return cl.Routes.ListRuleSets(ctx, &v1.ListRuleSetsRequest{Tenant: tenant, Receiver: receiver, PageSize: pageSize, PageToken: token})
			})
			for _, rs := range res.GetRuleSets() {
				for _, ar := range rs.GetArchiveRules() {
					if !seen[ar.GetName()] {
						seen[ar.GetName()] = true
						items = append(items, pickItem{word: ar.GetName(), desc: "archives to " + ar.GetStorage()})
					}
				}
			}
			return len(res.GetRuleSets()), res.GetNextPageToken(), err
		})
		return items, cut, err
	}
}

// periodsForm builds the second step: the periods and the action, the
// periods checked as they are typed.
func (fl ruleFlow) periodsForm(c *ctx, first ruleValues) formScreen {
	action := 0
	if fl.old.GetAction() == v1.RetentionAction_RETENTION_ACTION_DELETE {
		action = 1
	}
	heading := "Create a retention rule in " + clean(fl.tenant) + ": periods and action"
	if fl.old != nil {
		heading = "Change rule " + clean(fl.old.GetName()) + ": periods and action"
	}
	f := formScreen{
		base: base{c.newID()}, heading: heading, verb: "check", topic: topicRetention, refusal: true,
		intro: []string{
			"A period is whole years and days from the study's start: 7y, 90d or 2y90d; empty or none for no period. A delete is refused until the keep period has passed, and a study is due after the due period, which is not shorter than the keep period.",
			"review: the due studies are listed for a person to decide. delete: the daily pass queues their deletion, undoable in the grace period.",
		},
		fields: []formField{
			{label: lblRuleKeep, hint: "until then a delete is refused", in: field{}.set(periodText(fl.old.GetKeepAtLeast())), kind: kindPeriod},
			{label: lblRuleDue, hint: "not shorter than the keep period", in: field{}.set(periodText(fl.old.GetDisposeAfter())), kind: kindPeriod},
			{label: lblRuleAction, choices: []string{"review", "delete"}, sel: action},
		},
	}
	f.typed = func(f formScreen) string {
		_, _, err := periodsOf(f)
		return fault.Message(err)
	}
	f.cmdOf = func(f formScreen) string { return fl.ruleCommand(fl.allValues(first, f), true) }
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		keep, due, err := periodsOf(f)
		if err != nil {
			return nil, err
		}
		if keep == nil && due == nil {
			return nil, fault.New(fault.Invalid, "give a keep period or a due period")
		}
		ask, err := fl.askOf(first, f, keep, due)
		if err != nil {
			return nil, err
		}
		return previewRule(c, f.id, ask), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(rulePreviewMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(fl.previewScreen(c, m, first, f), nil), true
	}
	return f
}

// periodsOf reads the two periods of the second step, and says what is wrong
// with them: a period that is not one, or a due period shorter than the keep
// period.
func periodsOf(f formScreen) (keep, due *v1.RetentionPeriod, err error) {
	if keep, err = periodField(lblRuleKeep, f.valueOf(lblRuleKeep)); err != nil {
		return nil, nil, err
	}
	if due, err = periodField(lblRuleDue, f.valueOf(lblRuleDue)); err != nil {
		return nil, nil, err
	}
	if keep != nil && due != nil && periodShorter(due, keep) {
		return nil, nil, fault.New(fault.Invalid, lblRuleDue+" is shorter than "+lblRuleKeep+": a study cannot be due while it is kept")
	}
	return keep, due, nil
}

// allValues are the values of both steps.
func (fl ruleFlow) allValues(first ruleValues, f formScreen) ruleValues {
	v := ruleValues{}
	for k, x := range first {
		v[k] = x
	}
	for i, fld := range f.fields {
		v[fld.label] = f.value(i)
	}
	return v
}

// askOf makes the request of the steps: the whole rule as the steps show it,
// and for a change the fields that differ from the rule as it was read, so a
// change names only what it changes.
func (fl ruleFlow) askOf(first ruleValues, f formScreen, keep, due *v1.RetentionPeriod) (ruleAsk, error) {
	act := v1.RetentionAction_RETENTION_ACTION_REVIEW
	if f.valueOf(lblRuleAction) == "delete" {
		act = v1.RetentionAction_RETENTION_ACTION_DELETE
	}
	rule := &v1.RetentionRule{Name: first[lblRuleName], Selector: ruleSelector(first), KeepAtLeast: keep, DisposeAfter: due, Action: act}
	ask := ruleAsk{tenant: fl.tenant, rule: rule, idemKey: fl.idemKey}
	if fl.old == nil {
		return ask, nil
	}
	rule.Name = fl.old.GetName()
	ask.change, ask.etag = true, fl.old.GetEtag()
	if ruleMode(fl.old.GetSelector()) != slices.Index(ruleMatches, first[lblRuleMatches]) || output.RetentionSelector(fl.old.GetSelector()) != output.RetentionSelector(rule.GetSelector()) {
		ask.paths = append(ask.paths, "selector")
	}
	if periodText(fl.old.GetKeepAtLeast()) != periodText(keep) {
		ask.paths = append(ask.paths, "keep_at_least")
	}
	if periodText(fl.old.GetDisposeAfter()) != periodText(due) {
		ask.paths = append(ask.paths, "dispose_after")
	}
	if fl.old.GetAction() != act && (fl.old.GetAction() != v1.RetentionAction_RETENTION_ACTION_UNSPECIFIED || act != v1.RetentionAction_RETENTION_ACTION_REVIEW) {
		ask.paths = append(ask.paths, "action")
	}
	if len(ask.paths) == 0 {
		return ask, fault.New(fault.Invalid, "nothing changed: change a value, or esc")
	}
	return ask, nil
}
