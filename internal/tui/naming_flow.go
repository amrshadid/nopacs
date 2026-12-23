// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
)

// This file is the screen that builds a receiver's naming rule: the three
// templates and the extractors, started from a ready-made rule, tried on
// sample values as each change is made, and saved only after the server
// tested the change. Each step opens a small form (naming_forms.go) that
// hands its result back here; the server judges every rule, and a refusal is
// shown under the template or extractor it names.

// maxNamingSampleRows bounds the samples a rule is tried on: the server's own
// bound of one test.
const maxNamingSampleRows = 20

// namingTestCommand is the command that tests the same rule.
func namingTestCommand(tenant, receiver string) string {
	return "nopacs receiver naming test " + clean(tenant) + " " + clean(receiver) + " --value ATTRIBUTE=VALUE"
}

// namingUpdateCommand is the command that sets the rule on the receiver.
func namingUpdateCommand(tenant, receiver string, r *v1.NamingRule, etag string, testOnly bool) string {
	cmd := "nopacs receiver update " + clean(tenant) + " " + clean(receiver) + " " + namingFlagsText(r)
	if testOnly {
		return cmd + " --test-only"
	}
	if etag != "" {
		cmd += " --if-match " + etag
	}
	return cmd
}

// The messages the naming screen and its forms exchange.
type (
	// namingRuleMsg replaces the rule (and, when set, the samples) the screen
	// holds: a preset picked, or a rule a form already had tested.
	namingRuleMsg struct {
		rule    *v1.NamingRule
		samples []map[string]string
		replace bool
		from    string
		res     *v1.TestNamingResponse
	}
	// namingSamplesMsg replaces the samples.
	namingSamplesMsg struct{ samples []map[string]string }
	// namingShowMsg flips whether the parts extractors read are shown.
	namingShowMsg struct{}
	// namingProbedMsg is the server's answer to a test of a rule on the
	// samples: the rule and samples tested, what came back or why it was
	// refused. gen tells an answer from an older test.
	namingProbedMsg struct {
		gen     int
		rule    *v1.NamingRule
		samples []map[string]string
		res     *v1.TestNamingResponse
		err     error
	}
	// namingValidatedMsg is the server's answer to the test of saving the
	// rule on the receiver.
	namingValidatedMsg struct {
		res *v1.UpdateReceiverResponse
		err error
	}
)

// namingView is what the screen's panels draw: a copy of the state, since the
// panels are a function of the thing shown.
type namingView struct {
	tenant, receiver string
	// rc is the receiver, to judge as saving does whether the rule's labels
	// identify a person.
	rc      *v1.Receiver
	from    string
	rule    *v1.NamingRule
	samples []map[string]string
	results []*v1.NamingResult
	fault   *namingFault
	changed bool
	show    bool
	busy    bool
	presets []*v1.NamingPreset
}

// namingScreen is the screen of a receiver's naming rule, built on the detail
// screen so its actions are a list picked with the arrows.
type namingScreen struct {
	detailScreen
	tenant, receiver string
	rc               *v1.Receiver
	presets          []*v1.NamingPreset
	state            namingView
	gen              int
}

// presetRule is the rule of the preset named name, as templates and
// extractors.
func presetRule(presets []*v1.NamingPreset, name string) *v1.NamingRule {
	for _, p := range presets {
		if p.GetName() == name {
			return plainRule(p.GetRule())
		}
	}
	return nil
}

// plainRule copies a rule without its preset name: the templates and
// extractors alone, which is how a receiver keeps it.
func plainRule(r *v1.NamingRule) *v1.NamingRule {
	out := &v1.NamingRule{Patient: r.GetPatient(), Study: r.GetStudy(), Series: r.GetSeries()}
	for _, e := range r.GetExtractors() {
		out.Extractors = append(out.Extractors, proto.Clone(e).(*v1.NamingExtractor))
	}
	return out
}

// defaultNamingRule is the rule a receiver has until one is set, from the
// presets when the server lists it.
func defaultNamingRule(presets []*v1.NamingPreset) *v1.NamingRule {
	if r := presetRule(presets, "default"); r != nil {
		return r
	}
	return &v1.NamingRule{Patient: "pat-{#PatientIdentity}", Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}
}

// newNamingFlow reads the receiver as it is now and the ready-made rules,
// then opens the screen that builds its naming rule.
func newNamingFlow(c *ctx, tenant string, rc *v1.Receiver) tea.Cmd {
	return withChoicesThen(c, tenant, "Naming of "+clean(rc.GetName()), namingTestCommand(tenant, rc.GetName()),
		choiceWant{receivers: true, namingPresets: true}, nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			return newNamingScreen(c, tenant, freshReceiver(set, rc), set.namingPresets)
		})
}

// newNamingScreen makes the screen, starting from the receiver's own rule and
// a sample made from what that rule reads, and tests it at once.
func newNamingScreen(c *ctx, tenant string, rc *v1.Receiver, presets []*v1.NamingPreset) (screen, tea.Cmd) {
	rule, from := defaultNamingRule(presets), "the default rule (the receiver has none of its own)"
	if n := rc.GetNaming(); n != nil {
		rule, from = plainRule(n), "the receiver's rule now"
	}
	s := namingScreen{detailScreen: detailScreen{base: base{c.newID()}, heading: "Naming of " + clean(rc.GetName()), topic: topicReceivers, arrowsOnly: true},
		tenant: tenant, receiver: rc.GetName(), rc: rc, presets: presets}
	s.state = namingView{tenant: tenant, receiver: rc.GetName(), rc: rc, from: from, rule: rule, samples: []map[string]string{exampleSample(rule)}, presets: presets}
	s.panels = namingPanels
	s.actions = s.namingActions(c)
	return s.probe(c)
}

// namingActions are the keys of the screen, each opening the small form that
// does one step or sending the screen the step it does itself.
func (s namingScreen) namingActions(c *ctx) []action {
	open := func(f func(c *ctx, id int, v namingView) screen) func(c *ctx, _ screen, _ any) tea.Cmd {
		return func(c *ctx, self screen, ref any) tea.Cmd {
			v, _ := ref.(namingView)
			return push(f(c, self.sid(), v), nil)
		}
	}
	level := func(l string) func(c *ctx, id int, v namingView) screen {
		return func(c *ctx, id int, v namingView) screen { return namingTemplateForm(c, id, v, l) }
	}
	send := func(msg tea.Msg) func(c *ctx, self screen, _ any) tea.Cmd {
		return func(_ *ctx, self screen, _ any) tea.Cmd { return deliver(self.sid(), msg) }
	}
	acts := []action{
		{key: "p", help: "start from a ready-made rule", group: "Rule", do: open(namingPresetForm)},
		{key: "1", help: "patient label", group: "Rule", do: open(level("patient"))},
		{key: "2", help: "study label", group: "Rule", do: open(level("study"))},
		{key: "3", help: "series label", group: "Rule", do: open(level("series"))},
		{key: "x", help: "add, change or remove an extractor", group: "Extractors", do: open(namingExtractorForm)},
		{key: "v", help: "add a sample value", group: "Try it", do: open(namingSampleForm)},
		{key: "f", help: "fill a sample with examples", group: "Try it", do: send(namingFillMsg{})},
		{key: "c", help: "clear the samples", group: "Try it", do: send(namingSamplesMsg{})},
		{key: "w", help: "show or hide the values extractors read", group: "Try it", plain: true, do: send(namingShowMsg{})},
		{key: "s", help: "test and save on the receiver", group: "Save", need: v1.Role_ROLE_ADMIN, do: send(namingSaveMsg{})},
	}
	return allowed(c, s.tenant, acts)
}

// namingFillMsg adds a sample made from what the rule reads; namingSaveMsg
// asks to test saving.
type (
	namingFillMsg struct{}
	namingSaveMsg struct{}
)

// deliver sends a message to the screen with an id.
func deliver(to int, msg tea.Msg) tea.Cmd {
	return func() tea.Msg { return deliverMsg{to: to, msg: msg} }
}

// withState puts the state where the panels read it.
func (s namingScreen) withState() namingScreen {
	v := s.state
	s.ref = v
	s.cmd = namingUpdateCommand(s.tenant, s.receiver, v.rule, "", true)
	return s
}

// probe tests the rule on the samples; with none, on one empty sample, which
// is only a way to have the rule checked.
func (s namingScreen) probe(c *ctx) (screen, tea.Cmd) {
	s.gen++
	s.state.busy = true
	s = s.withState()
	return s, probeNaming(c, s.id, s.gen, s.tenant, s.rc, s.state.rule, s.state.samples, s.state.show)
}

// probeNaming asks the server what a rule gives each sample, writing nothing.
// A rule whose labels identify a person is tested with the allowance saving
// takes (the steps screen asks before it is saved), so the labels are shown
// and a person sees them before deciding.
func probeNaming(c *ctx, owner, gen int, tenant string, rc *v1.Receiver, rule *v1.NamingRule, samples []map[string]string, show bool) tea.Cmd {
	cl := c.client
	req := &v1.TestNamingRequest{Tenant: tenant, Receiver: rc.GetName(), Naming: rule, ShowValues: show,
		AllowIdentifyingLabels: len(identifyingLabels(rc, rule)) > 0}
	for _, vals := range samples {
		req.Samples = append(req.Samples, &v1.NamingSample{Values: vals})
	}
	if len(req.Samples) == 0 {
		req.Samples = []*v1.NamingSample{{Values: map[string]string{}}}
	}
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "receiver naming test", func(ctx context.Context) (*v1.TestNamingResponse, error) {
			return cl.Receivers.TestNaming(ctx, req)
		})
		return namingProbedMsg{gen: gen, rule: rule, samples: samples, res: res, err: err}
	})
}

// update applies what the forms hand back and the answers of the server.
func (s namingScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case namingRuleMsg:
		s.state.rule, s.state.changed = msg.rule, true
		if msg.from != "" {
			s.state.from = msg.from
		}
		if msg.replace {
			s.state.samples = msg.samples
		}
		if msg.res != nil {
			// A form that tested the rule hands the answer over: the rule is
			// shown tested without a second request.
			s.state.results, s.state.fault, s.state.busy = resultsOf(msg.res, len(s.state.samples)), nil, false
			return s.withState(), nil
		}
		return s.probe(c)
	case namingSamplesMsg:
		s.state.samples = msg.samples
		return s.probe(c)
	case namingFillMsg:
		if len(s.state.samples) >= maxNamingSampleRows {
			return s, say("a test names at most " + itoa(maxNamingSampleRows) + " samples: clear some first")
		}
		s.state.samples = append(slices.Clone(s.state.samples), exampleSample(s.state.rule))
		return s.probe(c)
	case namingShowMsg:
		if c.acc.maskedKey() {
			return s, say("a masked key is never shown the values a rule reads")
		}
		s.state.show = !s.state.show
		return s.probe(c)
	case namingProbedMsg:
		if msg.gen != s.gen {
			return s, nil
		}
		s.state.busy = false
		if msg.err != nil {
			f := readNamingFault(msg.err)
			s.state.fault, s.state.results = &f, nil
			return s.withState(), nil
		}
		s.state.fault, s.state.results = nil, resultsOf(msg.res, len(s.state.samples))
		return s.withState(), nil
	case namingSaveMsg:
		return s.validate(c)
	case namingValidatedMsg:
		s.state.busy = false
		if msg.err != nil {
			f := readNamingFault(msg.err)
			s.state.fault = &f
			return s.withState(), nil
		}
		return s.withState(), push(s.stepsScreen(c, msg.res), nil)
	}
	next, cmd := s.detailScreen.update(c, msg)
	if d, ok := next.(detailScreen); ok {
		s.detailScreen = d
		return s, cmd
	}
	return next, cmd
}

// resultsOf are the answers for the samples the screen holds: none when it
// holds none, since the server was then asked about an empty sample only to
// check the rule.
func resultsOf(res *v1.TestNamingResponse, samples int) []*v1.NamingResult {
	if samples == 0 {
		return nil
	}
	return res.GetResults()
}

// validate tests the change on the server without saving it.
func (s namingScreen) validate(c *ctx) (screen, tea.Cmd) {
	s.state.busy = true
	cl, tenant, rule := c.client, s.tenant, s.state.rule
	next := &v1.Receiver{Name: s.receiver, Naming: rule}
	// Labels that would identify a person are tested as kept; the steps
	// screen fails on them, so saving asks first (identifyingStep).
	allow := len(identifyingLabels(s.rc, rule)) > 0
	cmd := c.call(s.id, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "receiver update", func(ctx context.Context) (*v1.UpdateReceiverResponse, error) {
			return cl.Receivers.UpdateReceiver(ctx, &v1.UpdateReceiverRequest{Tenant: tenant, Receiver: next,
				UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"naming"}}, ValidateOnly: true, AllowIdentifyingLabels: allow})
		})
		return namingValidatedMsg{res: res, err: err}
	})
	return s.withState(), cmd
}

// stepsScreen is the test of saving the rule, shown as every test of a change
// is: the server's checks, what a new rule does and does not touch, and the
// choice to save.
func (s namingScreen) stepsScreen(c *ctx, res *v1.UpdateReceiverResponse) screen {
	rule, tenant, name, etag := s.state.rule, s.tenant, s.receiver, s.rc.GetEtag()
	identifying := identifyingLabels(s.rc, rule)
	spec := trialSpec{
		heading: "Naming of " + clean(name), noun: "naming", topic: topicReceivers, change: true, etag: etag,
		cmdOf: func(_ trialValues, testOnly bool) string {
			if len(identifying) > 0 {
				return namingUpdateCommand(tenant, name, rule, etag, testOnly) + " --allow-identifying-labels"
			}
			return namingUpdateCommand(tenant, name, rule, etag, testOnly)
		},
		save: func(ctx context.Context, cl *client.Client, _ trialValues, etag, _ string) (string, error) {
			_, err := client.Call(ctx, cl, "receiver update", func(ctx context.Context) (*v1.UpdateReceiverResponse, error) {
				return cl.Receivers.UpdateReceiver(ctx, &v1.UpdateReceiverRequest{Tenant: tenant, Receiver: &v1.Receiver{Name: name, Naming: rule},
					UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"naming"}}, Etag: etag, AllowIdentifyingLabels: len(identifying) > 0})
			})
			if err != nil {
				return "", err
			}
			return name, nil
		},
		land: func(*ctx, string) tea.Cmd { return nil },
		undo: func(string) string {
			return "nopacs receiver update " + clean(tenant) + " " + clean(name) + " --naming-preset default"
		},
	}
	out := receiverSteps(res.GetChecks(), res.GetReceiver())
	if len(identifying) > 0 {
		out.steps = append(out.steps, identifyingStep(identifying))
	}
	out.warnings = append(out.warnings,
		"the rule names new patients, studies and series only: labels already made stay as they are (a correction relabels them)")
	return trialStepsScreen{base: base{id: c.newID()}, flow: trialFlow{spec: spec}, form: formScreen{}, res: out}
}

// namingPanels draw the rule, the samples and what the rule gives them.
func namingPanels(c *ctx, ref any) []panelSpec {
	v, _ := ref.(namingView)
	if v.rule == nil {
		return nil
	}
	var rows []pair
	state := "not changed: this is the rule the receiver has now"
	if v.changed {
		state = "changed here, not saved: test and save puts it on the receiver"
	}
	rows = append(rows, pair{"Starting from", v.from}, pair{"State", state})
	for i, level := range namingLevels {
		text := []string{v.rule.GetPatient(), v.rule.GetStudy(), v.rule.GetSeries()}[i]
		rows = append(rows, pair{strings.ToUpper(level[:1]) + level[1:] + " label", text})
		if f := v.fault; f != nil && f.where == level {
			rows = append(rows, pair{"", faultText(f, text)})
		}
	}
	for i, e := range v.rule.GetExtractors() {
		rows = append(rows, pair{"Extractor " + itoa(int64(i+1)), extractorWords(e)})
		if f := v.fault; f != nil && f.where == "extractor" && f.index == i {
			rows = append(rows, pair{"", faultText(f, "")})
		}
	}
	if len(v.rule.GetExtractors()) == 0 {
		rows = append(rows, pair{"Extractors", "none: every placeholder reads an attribute or a counter"})
	}
	if f := v.fault; f != nil && f.where == "" {
		rows = append(rows, pair{"Refused", clean(f.text)})
	}
	rule := rowsPanel(c, "Rule", rows)
	rule.wide = true

	samples := make([]pair, 0, len(v.samples))
	for i, vals := range v.samples {
		samples = append(samples, pair{"Sample " + itoa(int64(i+1)), sampleWords(vals)})
	}
	if len(samples) == 0 {
		samples = append(samples, pair{"Samples", "none: add a value, or fill a sample with examples; the rule is checked either way"})
	}
	sp := rowsPanel(c, "Samples", samples)
	sp.wide = true

	preview := []pair{}
	switch {
	case v.fault != nil:
		preview = append(preview, pair{"Preview", "waits: the rule is refused, fix it above"})
	case v.busy && len(v.results) == 0:
		preview = append(preview, pair{"Preview", "asking the server..."})
	case len(v.samples) == 0:
		preview = append(preview, pair{"Preview", "no sample to try the rule on"})
	}
	for i, r := range v.results {
		preview = append(preview, pair{"Sample " + itoa(int64(i+1)), resultLine(r)})
		if v.show && len(r.GetParts()) > 0 {
			preview = append(preview, pair{"", "parts " + partsText(r.GetParts())})
		}
	}
	pp := rowsPanel(c, "What each sample would be named", preview)
	pp.wide = true
	return []panelSpec{rule, sp, pp}
}

// faultText words a refusal under the field it belongs to: where in the text
// it stopped, marked, and what the server said and how to fix it.
func faultText(f *namingFault, template string) string {
	out := "refused: " + clean(f.text)
	if f.offset >= 0 {
		out = "refused at the mark ‸"
		if template != "" {
			out += " in " + clean(marked(template, f.offset))
		}
		out += " (byte " + itoa(int64(f.offset)) + "): " + clean(f.text)
	}
	return out
}

// sampleWords write a sample as its values, by attribute.
func sampleWords(vals map[string]string) string {
	if len(vals) == 0 {
		return "no value"
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = clean(k) + "=" + strconv.Quote(clean(vals[k]))
	}
	return strings.Join(parts, "  ")
}

// partsText write the parts an extractor read, by name.
func partsText(parts map[string]string) string {
	keys := make([]string, 0, len(parts))
	for k := range parts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = clean(k) + "=" + strconv.Quote(clean(parts[k]))
	}
	return strings.Join(out, "  ")
}

// namingFaultLine is a refusal worded for the line under a form: where it
// is, then what the server said.
func namingFaultLine(err error) string {
	f := readNamingFault(err)
	if f.where == "" {
		return clean(f.text)
	}
	text := f.where
	if f.where == "extractor" {
		text += " " + itoa(int64(f.index+1))
	} else {
		text += " label"
	}
	if f.offset >= 0 {
		text += ", at byte " + itoa(int64(f.offset))
	}
	return "refused (" + text + "): " + clean(f.text)
}
