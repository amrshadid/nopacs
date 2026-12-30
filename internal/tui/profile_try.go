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
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the trial of a profile version on a sample: a file on this
// machine, a file held in quarantine, or an instance already archived, read
// into memory within the trial's bound. The answer shows each element before
// and after with the rule that decides it, the check's verdict, and, on the
// same files, what the version before did, so a change is seen element by
// element before any receiver runs it. Nothing is stored. Values are
// answered only when asked for, which the server records in its audit log
// and refuses to a masked key; a masked key is never offered held files,
// whose bytes are what the archive was given before de-identification.

// The labels and words of the trial and explanation forms.
const (
	lblSampleFrom = "Sample from"
	lblSampleFile = "File"
	lblTrialHeld  = "Held file"
	lblInstance   = "Instance"
	lblCallingAE  = "Calling AE"
	lblCalledAE   = "Called AE"
	lblCompare    = "Compare with"

	sampleHere     = "a file on this machine"
	sampleHeld     = "a held file"
	sampleArchived = "an archived instance"
	compareBefore  = "the version before"
	compareNone    = "no comparison"
	// noReceiver is the receiver choice that tries the file as
	// de-identification alone; a receiver's name never holds a parenthesis.
	noReceiver = "(none)"
)

// sampleChoices are the places a sample may come from for this caller: a
// masked key is never offered held files.
func sampleChoices(c *ctx) []string {
	if c.acc.maskedKey() {
		return []string{sampleHere, sampleArchived}
	}
	return []string{sampleHere, sampleHeld, sampleArchived}
}

// trialWant is what the trial and explanation forms read before they open.
func trialWant(c *ctx) choiceWant {
	w := choiceWant{profiles: true, receivers: true}
	if !c.acc.maskedKey() {
		w.heldFiles = &heldFilter{}
	}
	return w
}

// versionFields are a profile picker and the picker of its versions, preset
// to name and version (0 for none picked: the latest). The versions are read
// by presetVersions as the form opens, so the preset stays picked among them.
func versionFields(tenant string, set choiceSet, profileLabel, versionLabel, name string, version int32) (formField, formField) {
	pf := pickerField(profileLabel, "the profile", "profile", set.picks[pickProfile], name)
	if len(set.picks[pickProfile]) == 0 {
		pf = emptyChoice(profileLabel, "the tenant has no profile: make one first (a on the profile list)")
	}
	var items []pickItem
	preset := ""
	if version > 0 {
		preset = strconv.Itoa(int(version))
		items = []pickItem{{word: preset}}
	}
	vf := pickerField(versionLabel, "empty: the latest; newest first", "profile version", items, preset)
	vf.pick.parent, vf.pick.read = profileLabel, profileVersionsOf(tenant)
	return pf, vf
}

// presetVersions reads the versions of the profile a form opened on into the
// version picker at field j, keeping the version preset picked. It answers
// under the picker's first generation, so a profile changed meanwhile wins.
func presetVersions(c *ctx, f formScreen, j int, tenant, name string) tea.Cmd {
	if name == "" || j < 0 || j >= len(f.fields) || f.fields[j].pick == nil {
		return nil
	}
	cl, gen, read := c.client, f.fields[j].pick.gen, profileVersionsOf(tenant)
	return c.call(f.id, func(ctx context.Context) tea.Msg {
		items, cut, err := read(ctx, cl, name)
		return pickReadMsg{field: j, gen: gen, items: items, cut: cut, err: err}
	})
}

// versionOf reads the profile and version a form's two pickers hold.
func versionOf(f formScreen, profileLabel, versionLabel string) (profile.Ref, error) {
	name := f.valueOf(profileLabel)
	if name == "" {
		return profile.Ref{}, errPick("a profile")
	}
	ref := profile.Ref{Name: name}
	if v := f.valueOf(versionLabel); v != "" {
		n, err := wholeIn(v, "the version", 1, 1<<20)
		if err != nil {
			return ref, err
		}
		ref.Version = n
	}
	return ref, nil
}

// sampleFields are the fields that say which sample to try and how it
// arrives: its source and the source's own field, the receiver it is tried
// as arriving at, and the AE titles of the reception.
func sampleFields(c *ctx, tenant string, set choiceSet) []formField {
	held := pickerField(lblTrialHeld, "when the sample is a held file: the file in quarantine", "held file", set.picks[pickHeldFile], "")
	if len(set.picks[pickHeldFile]) == 0 {
		held = emptyChoice(lblTrialHeld, "no file is held in "+clean(tenant))
	}
	if c.acc.maskedKey() {
		held = emptyChoice(lblTrialHeld, "a masked key is never sent a held file: try a file it holds")
	}
	receivers := append([]pickItem{{word: noReceiver, desc: "de-identification alone, no receiver's checks"}}, set.picks[pickReceiver]...)
	return []formField{
		{label: lblSampleFrom, choices: sampleChoices(c)},
		{label: lblSampleFile, hint: "when the sample is a file here: its path, 1 byte to 3 MiB"},
		held,
		catalogField(lblInstance, "when the sample is an archived instance: enter walks the catalog", catalogSpec{tenant: tenant, shallowest: levelInstance, deepest: levelInstance}, ""),
		pickerField(lblReceiver, "try the file as arriving at it, its checks included", "receiver", receivers, noReceiver),
		{label: lblCallingAE, hint: "optional: the sender's AE title the file is tried as coming from", kind: kindAE},
		{label: lblCalledAE, hint: "optional: the AE title the file is tried as sent to", kind: kindAE},
	}
}

// sample is a sample read for a trial: the files sent with the request, or
// the held file's record, and how it is named on the answer's screen.
type sample struct {
	files  []*v1.TrialFile
	record string
	what   string
}

// sampleOf says which sample the form names, checked before any read.
func sampleOf(f formScreen) (from, value string, err error) {
	from = f.valueOf(lblSampleFrom)
	switch from {
	case sampleHeld:
		value = f.valueOf(lblTrialHeld)
		if value == "" {
			return from, "", errPick("a held file")
		}
	case sampleArchived:
		value = f.valueOf(lblInstance)
		if strings.Count(value, "/") != 3 {
			return from, "", errPick("an instance (enter on Instance walks the catalog down to one)")
		}
	default:
		value = f.valueOf(lblSampleFile)
		if value == "" {
			return from, "", fault.New(fault.Invalid, "give the path of a file to try")
		}
	}
	return from, value, nil
}

// readSample reads the sample in the command, never in the screen's update:
// a file here from the disk, an archived instance from the server into
// memory, a held file by its record, which the server reads.
func readSample(ctx context.Context, cl *client.Client, tenant, from, value string) (sample, error) {
	switch from {
	case sampleHeld:
		return sample{record: value, what: "held file " + value}, nil
	case sampleArchived:
		file, err := readArchived(ctx, cl, tenant, value)
		if err != nil {
			return sample{}, err
		}
		return sample{files: []*v1.TrialFile{file}, what: "instance " + value}, nil
	}
	file, err := readTrialFile(value)
	if err != nil {
		return sample{}, err
	}
	return sample{files: []*v1.TrialFile{file}, what: value}, nil
}

// receptionFrom is the reception the form's fields describe.
func receptionFrom(f formScreen) *v1.TrialReception {
	rcv := f.valueOf(lblReceiver)
	if rcv == noReceiver {
		rcv = ""
	}
	return receptionOf(rcv, f.valueOf(lblCallingAE), f.valueOf(lblCalledAE))
}

// trialCommand is the command that runs the same trial.
func trialCommand(tenant string, f formScreen) string {
	ver := orWords(clean(f.valueOf(lblTrialProfile)), "NAME")
	if v := f.valueOf(lblTrialVersion); v != "" {
		ver += "@" + clean(v)
	}
	cmd := "nopacs profile try " + clean(tenant) + " --profile " + ver
	switch f.valueOf(lblSampleFrom) {
	case sampleHeld:
		cmd += " --record " + orWords(clean(f.valueOf(lblTrialHeld)), "ID")
	case sampleArchived:
		cmd += " FILE   (download the instance first: nopacs dataset download " + clean(tenant) + " PATIENT --out DIR)"
	default:
		cmd += " " + orWords(clean(f.valueOf(lblSampleFile)), "FILE")
	}
	if f.valueOf(lblShowValues) == "yes" {
		cmd += " --show-values"
	}
	return cmd
}

// tryResult is a trial's answer with, when asked for, the answer of the
// version before on the same files.
type tryResult struct {
	tenant string
	now    trialMsg
	old    *v1.TryProfileResponse
	what   string
}

// newTryFlow reads the tenant's profiles, receivers and held files, then
// opens the trial form on a version (0: the latest).
func newTryFlow(c *ctx, tenant, name string, version int32) tea.Cmd {
	return withChoicesThen(c, tenant, "Try a profile of "+clean(tenant), "nopacs profile try "+clean(tenant)+" --profile NAME FILE",
		trialWant(c), nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			f := newTryForm(c, tenant, name, version, set)
			return f, presetVersions(c, f, 1, tenant, name)
		})
}

// newTryForm asks which version to try on which sample. The answer is what
// the version would do to each element, whether the file would be archived
// or held and why, and what changes from the version before.
func newTryForm(c *ctx, tenant, name string, version int32, set choiceSet) formScreen {
	pf, vf := versionFields(tenant, set, lblTrialProfile, lblTrialVersion, name, version)
	fields := append([]formField{pf, vf}, sampleFields(c, tenant, set)...)
	fields = append(fields,
		formField{label: lblShowValues, choices: valuesChoices(c), hint: "yes: the values before and after; recorded in the audit log, refused to a masked key"},
		formField{label: lblCompare, choices: []string{compareBefore, compareNone}, hint: "the version before, run on the same files, element by element"})
	f := formScreen{
		base:    base{c.newID()},
		heading: "Try a profile of " + clean(tenant),
		intro: []string{
			"The sample is de-identified in memory exactly as a receiver naming the version would, then checked for every value the version removed. Nothing is stored.",
			"Keys made for the run are used, never the tenant's, so a remapped UID or a shifted date never equals the archive's.",
		},
		fields:  fields,
		verb:    "try",
		refusal: true,
		topic:   topicProfiles,
	}
	f.cmdOf = func(f formScreen) string { return trialCommand(tenant, f) }
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		ref, err := versionOf(f, lblTrialProfile, lblTrialVersion)
		if err != nil {
			return nil, err
		}
		from, value, err := sampleOf(f)
		if err != nil {
			return nil, err
		}
		show := f.valueOf(lblShowValues) == "yes"
		compare := f.valueOf(lblCompare) == compareBefore
		reception := receptionFrom(f)
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			smp, err := readSample(ctx, cl, tenant, from, value)
			if err != nil {
				return failMsg{err}
			}
			try := func(ref profile.Ref) (*v1.TryProfileResponse, error) {
				req := &v1.TryProfileRequest{Tenant: tenant, Profile: trialProfileOf(ref), Files: smp.files, Reception: reception, ShowValues: show}
				if smp.record != "" {
					req.QuarantineRecords = []string{smp.record}
				}
				return client.Call(ctx, cl, "profile try", func(ctx context.Context) (*v1.TryProfileResponse, error) {
					return cl.Profiles.TryProfile(ctx, req)
				})
			}
			now, err := try(ref)
			if err != nil {
				return failMsg{err}
			}
			res := tryResult{tenant: tenant, now: trialMsg{res: now, show: show}, what: smp.what}
			if v := now.GetVersion().GetVersion(); compare && v > 1 {
				// The version before is tried on the same bytes and the
				// same reception; its failure leaves the trial whole and
				// says why the comparison is missing.
				old, err := try(profileRefOf(ref.Name, v-1))
				if err != nil {
					res.old = &v1.TryProfileResponse{ReceptionRefusal: "the version before could not be tried: " + refusalLine(err)}
				} else {
					res.old = old
				}
			}
			return res
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(tryResult)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newTryResult(c, m, trialCommand(tenant, f)), nil), true
	}
	return f
}

// newTryResult shows a trial: the files with each element before and after,
// the summary, and what changes from the version before; the keys go on to a
// receiver's trial and to putting the version in force.
func newTryResult(c *ctx, m tryResult, cmd string) screen {
	v := m.now.res.GetVersion()
	ver := versionWord(v.GetName(), v.GetVersion())
	d := detailScreen{base: base{c.newID()}, heading: "Trial of " + clean(ver) + " on " + clean(m.what), ref: m, topic: topicProfiles, cmd: cmd}
	d.panels = func(c *ctx, ref any) []panelSpec {
		r, _ := ref.(tryResult)
		panels := trialPanels(c, r.now)
		if r.old != nil {
			ps := compareTrials(r.old, r.now.res)
			panels = append(panels, panelSpec{title: "Against the version before", wide: true, lines: func(inner int) []string { return labeledLines(c, ps, inner) }})
		}
		return panels
	}
	tenant := m.tenant
	if c.acc.onTenantPlain(tenant, v1.Role_ROLE_ADMIN) {
		d.actions = append(d.actions, action{key: "r", help: "try it on a receiver's last files", group: "Next", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newReceiverPickFlow(c, tenant, "Try "+clean(ver)+" on a receiver", "tenant/receiver/try",
				"The receiver's trial opens next: pick "+clean(ver)+" there. It runs the version over the first file of each series the receiver last archived, and the server records it.",
				"nopacs receiver try-profile "+clean(tenant)+" RECEIVER --profile "+clean(ver))
		}})
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		d.actions = append(d.actions, action{key: "f", help: "put it in force on a receiver", group: "Next", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return newInForceFlow(c, tenant, ver)
		}})
	}
	return d
}

// compareTrials says, file by file, what the newer version does differently
// from the version before on the same files: the verdict when it differs,
// then each element whose action, rule or outcome differs. No value is in
// it, whatever the trial was asked.
func compareTrials(old, now *v1.TryProfileResponse) []pair {
	if r := old.GetReceptionRefusal(); r != "" && len(old.GetResults()) == 0 {
		return []pair{{"Version before", r}}
	}
	ov := old.GetVersion()
	ps := []pair{{"Version before", versionWord(ov.GetName(), ov.GetVersion())}}
	differs := 0
	for i, nr := range now.GetResults() {
		if i >= len(old.GetResults()) {
			break
		}
		or := old.GetResults()[i]
		name := nr.GetName()
		if nr.GetQuarantineRecord() != "" {
			name = "record " + nr.GetQuarantineRecord()
		}
		if or.GetVerdict() != nr.GetVerdict() {
			differs++
			ps = append(ps, pair{"File " + name, "was " + verdictWord(or.GetVerdict()) + ", now " + verdictWord(nr.GetVerdict())})
		}
		before := map[string]*v1.TrialElement{}
		for _, e := range or.GetElements() {
			before[e.GetPath()] = e
		}
		for _, e := range nr.GetElements() {
			o := before[e.GetPath()]
			delete(before, e.GetPath())
			if o != nil && o.GetAction() == e.GetAction() && o.GetChanged() == e.GetChanged() && o.GetPresentAfter() == e.GetPresentAfter() && o.GetRule() == e.GetRule() {
				continue
			}
			differs++
			was := "not answered"
			if o != nil {
				was = elementOutcome(o)
			}
			ps = append(ps, pair{"  " + e.GetPath() + " " + output.Dash(e.GetKeyword()), "was " + was + "; now " + elementOutcome(e)})
		}
		for path, o := range before {
			differs++
			ps = append(ps, pair{"  " + path + " " + output.Dash(o.GetKeyword()), "was " + elementOutcome(o) + "; now not answered"})
		}
	}
	if differs == 0 {
		ps = append(ps, pair{"Difference", "none on these files: both versions do the same to every element"})
	}
	return ps
}

// elementOutcome words what a version did to one element, without its value.
func elementOutcome(e *v1.TrialElement) string {
	t := e.GetAction()
	switch {
	case !e.GetPresentAfter():
		t += " (absent after)"
	case !e.GetChanged():
		t += " (kept as it was)"
	}
	return t + ", " + output.RuleText(e.GetRule(), e.GetRuleName(), e.GetOrigin())
}

// verdictWord is a trial's verdict in a word.
func verdictWord(v v1.TrialVerdict) string {
	switch v {
	case v1.TrialVerdict_TRIAL_VERDICT_HELD:
		return "held"
	case v1.TrialVerdict_TRIAL_VERDICT_UNDECIDED:
		return "undecided"
	}
	return "archived"
}

// newProfileExplainFlow reads the choices, then opens the explanation form on a
// version (0: the latest).
func newProfileExplainFlow(c *ctx, tenant, name string, version int32) tea.Cmd {
	return withChoicesThen(c, tenant, "Explain a profile of "+clean(tenant), "nopacs profile explain "+clean(tenant)+" --profile NAME FILE",
		trialWant(c), nil, func(c *ctx, set choiceSet) (screen, tea.Cmd) {
			f := newProfileExplainForm(c, tenant, name, version, set)
			return f, presetVersions(c, f, 1, tenant, name)
		})
}

// newProfileExplainForm asks which version to explain on which sample. The answer
// says, for each element, the rule that decides it and every other rule that
// matches it and why that one does not. No value of the file is shown.
func newProfileExplainForm(c *ctx, tenant, name string, version int32, set choiceSet) formScreen {
	pf, vf := versionFields(tenant, set, lblTrialProfile, lblTrialVersion, name, version)
	f := formScreen{
		base:    base{c.newID()},
		heading: "Explain a profile of " + clean(tenant),
		intro: []string{
			"For one file, each element is shown with the rule that decides it, how the rule selects it, and the rules that match it and do not decide.",
			"No value of the file is shown. Nothing is stored.",
		},
		fields:  append([]formField{pf, vf}, sampleFields(c, tenant, set)...),
		verb:    "explain",
		refusal: true,
		topic:   topicProfiles,
	}
	f.cmdOf = func(f formScreen) string {
		return strings.Replace(trialCommand(tenant, f), "profile try", "profile explain", 1)
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		ref, err := versionOf(f, lblTrialProfile, lblTrialVersion)
		if err != nil {
			return nil, err
		}
		from, value, err := sampleOf(f)
		if err != nil {
			return nil, err
		}
		reception := receptionFrom(f)
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			smp, err := readSample(ctx, cl, tenant, from, value)
			if err != nil {
				return failMsg{err}
			}
			req := &v1.ExplainProfileRequest{Tenant: tenant, Profile: trialProfileOf(ref), Reception: reception, QuarantineRecord: smp.record}
			if len(smp.files) > 0 {
				req.File = smp.files[0]
			}
			res, err := client.Call(ctx, cl, "profile explain", func(ctx context.Context) (*v1.ExplainProfileResponse, error) {
				return cl.Profiles.ExplainProfile(ctx, req)
			})
			return answer(res, err, func(r *v1.ExplainProfileResponse) tea.Msg { return profileExplainMsg{res: r} })
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(profileExplainMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		ver := orWords(f.valueOf(lblTrialProfile), "the profile")
		if v := f.valueOf(lblTrialVersion); v != "" {
			ver += "@" + v
		}
		d := detailScreen{base: base{c.newID()}, heading: "Explanation of " + clean(ver), ref: m, panels: profileExplainPanels, topic: topicProfiles, cmd: f.command(c)}
		return f, push(d, nil), true
	}
	return f
}

// newReceiverPickFlow reads the tenant's receivers that de-identify and asks
// for one, then opens a place of that receiver: its change, its trial.
func newReceiverPickFlow(c *ctx, tenant, heading, placeID, intro, cmd string) tea.Cmd {
	return withChoices(c, tenant, heading, cmd, choiceWant{receivers: true}, func(c *ctx, set choiceSet) screen {
		return newReceiverPickForm(c, tenant, heading, placeID, intro, cmd, set)
	})
}

// newReceiverPickForm asks for the receiver the next place opens on. The form
// gives way to that place, so esc from there comes back to where the flow
// began and not to a form left waiting.
func newReceiverPickForm(c *ctx, tenant, heading, placeID, intro, cmd string, set choiceSet) screen {
	items := deidReceivers(set)
	fld := pickerField(lblReceiver, "a receiver that de-identifies", "receiver", items, "")
	if len(items) == 0 {
		fld = emptyChoice(lblReceiver, "no receiver of the tenant de-identifies; add one that names a profile")
	}
	f := formScreen{base: base{c.newID()}, heading: heading, topic: topicProfiles, verb: "go on", intro: []string{intro}, fields: []formField{fld}}
	f.cmdOf = func(f formScreen) string {
		return strings.Replace(cmd, "RECEIVER", orWords(clean(f.value(0)), "RECEIVER"), 1)
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		rcv := f.value(0)
		if rcv == "" {
			return nil, errPick("a receiver")
		}
		p, ok := placeByID(placeID)
		if !ok {
			return nil, fault.New(fault.Internal, "no place "+placeID)
		}
		open := openPlace(c, p, placeArgs{tenant: tenant, name: rcv})
		return func() tea.Msg { return backMsg{then: open} }, nil
	}
	return f
}
