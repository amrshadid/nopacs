// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the preview of a pixel template on samples and the save that
// follows it. The server runs the profile over each sample with the template
// in place of the tenant's, and answers per sample whether the template fit
// and which regions it filled; the screen never shows a sample's pixels or
// header values. The save is offered from the preview, never before it.

// The samples a preview may run on.
const (
	tryHeldOfDevice = "the held files of this device"
	tryStartSample  = "the sample the template was made from"
	tryBothSamples  = "that sample and the held files"
	tryAFile        = "a file on this machine"
	tryAnInstance   = "an archived instance"
)

// maxPreviewSamples is how many samples one trial takes (the files and the
// held files together).
const maxPreviewSamples = 32

// previewData is what the preview's form is built from.
type previewData struct {
	set  choiceSet
	held []string
	more bool
}

// newPreviewFlow reads the profiles and the held files of the template's
// device, then opens the preview's form.
func newPreviewFlow(c *ctx, d *templateDraft) tea.Cmd {
	masked := c.acc.maskedKey()
	want := choiceWant{profiles: true, acc: c.acc, loc: c.loc}
	return readThen(c, "Preview on samples", "nopacs profile try "+clean(d.tenant)+" --profile P@N FILE --pixel-template ...", topicTemplates,
		func(ctx context.Context, cl *client.Client) (any, error) {
			set, err := readChoices(ctx, cl, d.tenant, want)
			if err != nil {
				return nil, err
			}
			out := previewData{set: set}
			if !masked {
				out.held, out.more, err = heldOfDevice(ctx, cl, d.tenant, d.t)
			}
			return out, err
		}, func(c *ctx, v any) (screen, tea.Cmd) {
			pd, _ := v.(previewData)
			return newPreviewForm(c, d, pd).startReads(c)
		})
}

// newPreviewForm asks which profile and which samples to try the template on.
func newPreviewForm(c *ctx, d *templateDraft, pd previewData) formScreen {
	var tries []string
	if len(pd.held) > 0 {
		tries = append(tries, tryHeldOfDevice)
	}
	if d.has {
		tries = append(tries, tryStartSample)
	}
	if d.has && len(pd.held) > 0 {
		tries = append(tries, tryBothSamples)
	}
	tries = append(tries, tryAFile, tryAnInstance)
	sel := 0
	if i := templateIndexOf(tries, tryBothSamples); i >= 0 {
		sel = i
	}
	ref, ok := profileFromUse(d.used)
	preset, version := "", ""
	if ok {
		preset, version = ref.Name, strconv.Itoa(int(ref.Version))
	}
	var names []pickItem
	for _, p := range pd.set.profiles {
		name, latest := splitProfile(p)
		names = append(names, pickItem{word: name, desc: "latest version " + latest})
	}
	pf := pickerField(lblTplProfile, "a profile with a pixel rule that fills by template", "profile", names, preset)
	if len(names) == 0 {
		pf = emptyChoice(lblTplProfile, "the tenant has no profile: a template is previewed through one")
	}
	var vitems []pickItem
	if version != "" {
		vitems = []pickItem{{word: version}}
	}
	vf := pickerField(lblTplVersion, "empty: the latest; newest first", "profile version", vitems, version)
	vf.pick.parent, vf.pick.read = lblTplProfile, profileVersionsOf(d.tenant)
	intro := []string{
		"The server runs the profile over each sample with this template in place of the tenant's, as a receiver would. It answers whether the template fit and the regions it filled; no pixel of a sample is shown, and nothing is stored.",
	}
	if len(pd.held) > 0 {
		more := ""
		if pd.more {
			more = " or more"
		}
		intro = append(intro, strconv.Itoa(len(pd.held))+more+" held file(s) of this device wait for a template.")
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Preview " + clean(d.t.GetManufacturer()) + " " + clean(d.t.GetModel()),
		intro:   intro,
		fields: []formField{
			{label: "Try on", choices: tries, sel: sel},
			{label: lblTemplateFile, hint: "when trying a file here: a DICOM file of 1 byte to 3 MiB"},
			catalogField(lblInstancePick, "when trying an archived instance: enter walks the catalog", catalogSpec{tenant: d.tenant, shallowest: levelInstance, deepest: levelInstance}, ""),
			pf, vf,
		},
		verb:    "preview",
		topic:   topicTemplates,
		refusal: true,
		cmd:     "nopacs profile try " + clean(d.tenant) + " --profile P@N FILE",
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		ref, err := versionOf(f, lblTplProfile, lblTplVersion)
		if err != nil {
			return nil, err
		}
		way, file, inst := f.valueOf("Try on"), f.valueOf(lblTemplateFile), f.valueOf(lblInstancePick)
		switch {
		case way == tryAFile && file == "":
			return nil, fault.New(fault.Invalid, "give the path of a file to try")
		case way == tryAnInstance && strings.Count(inst, "/") != 3:
			return nil, fault.New(fault.Invalid, "pick an instance (enter on Instance walks the catalog down to one)")
		}
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			m, err := runTemplatePreview(ctx, cl, d, pd.held, ref, way, file, inst)
			if err != nil {
				return failMsg{err}
			}
			return m
		}), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(templatePreviewMsg)
		if !ok {
			return nil, nil, false
		}
		f.busy = false
		return f, push(newTemplatePreviewScreen(c, d, m), nil), true
	}
	return f
}

// templatePreviewMsg is the answer of a preview: the trial with the candidate
// and, when a sample did not fit it, the trial with the tenant's own
// templates, each sample named by what it is.
type templatePreviewMsg struct {
	res, tenantRes *v1.TryProfileResponse
	labels         []string
	profile        profile.Ref
}

// runTemplatePreview reads the samples (in this command, never in an update)
// and asks the server to try the profile over them with the candidate.
func runTemplatePreview(ctx context.Context, cl *client.Client, d *templateDraft, held []string, ref profile.Ref, way, file, inst string) (templatePreviewMsg, error) {
	var files []*v1.TrialFile
	var records, labels []string
	addStart := func() error {
		switch d.sample.source {
		case startFile:
			f, err := readTrialFile(d.sample.value)
			if err != nil {
				return err
			}
			files, labels = append(files, f), append(labels, "file "+filepath.Base(d.sample.value))
		case startArchived:
			f, err := readArchived(ctx, cl, d.tenant, d.sample.value)
			if err != nil {
				return err
			}
			files, labels = append(files, f), append(labels, "instance "+d.sample.value)
		case startHeld:
			records, labels = append(records, d.sample.value), append(labels, "held file "+d.sample.value)
		}
		return nil
	}
	addHeld := func() {
		for _, id := range held {
			if id == d.sample.value && d.sample.source == startHeld && len(records) > 0 {
				continue
			}
			if len(files)+len(records) < maxPreviewSamples {
				records, labels = append(records, id), append(labels, "held file "+id)
			}
		}
	}
	switch way {
	case tryStartSample:
		if err := addStart(); err != nil {
			return templatePreviewMsg{}, err
		}
	case tryHeldOfDevice:
		addHeld()
	case tryBothSamples:
		if err := addStart(); err != nil {
			return templatePreviewMsg{}, err
		}
		addHeld()
	case tryAFile:
		f, err := readTrialFile(file)
		if err != nil {
			return templatePreviewMsg{}, err
		}
		files, labels = append(files, f), append(labels, "file "+filepath.Base(file))
	case tryAnInstance:
		f, err := readArchived(ctx, cl, d.tenant, inst)
		if err != nil {
			return templatePreviewMsg{}, err
		}
		files, labels = append(files, f), append(labels, "instance "+inst)
	}
	try := func(candidate bool) (*v1.TryProfileResponse, error) {
		req := &v1.TryProfileRequest{Tenant: d.tenant, Profile: trialProfileOf(ref), Files: files, QuarantineRecords: records}
		if candidate {
			req.PixelTemplates = []*v1.TrialPixelTemplate{templateTrial(d.t)}
		}
		return client.Call(ctx, cl, "profile try", func(ctx context.Context) (*v1.TryProfileResponse, error) {
			return cl.Profiles.TryProfile(ctx, req)
		})
	}
	res, err := try(true)
	if err != nil {
		return templatePreviewMsg{}, err
	}
	m := templatePreviewMsg{res: res, labels: labels, profile: ref}
	for _, r := range res.GetResults() {
		if r.GetPixels().GetTemplate() == nil {
			// Which template the tenant's own would give it instead.
			m.tenantRes, err = try(false)
			return m, err
		}
	}
	return m, nil
}

// previewSteps turns a preview's answers into one step per sample: matched
// and filling the regions the outline draws, or why the template did not fit
// and which template of the tenant would. The samples' own values are never
// in the phrases, only the image's size and the template's device, which are
// the device's and never a patient's.
func previewSteps(d *templateDraft, m templatePreviewMsg) trialResult {
	var out trialResult
	rows, cols := int(d.t.GetRows()), int(d.t.GetColumns())
	if len(m.res.GetResults()) == 0 {
		out.steps = append(out.steps, trialStep{name: "no sample", outcome: stepSkipped, phrase: "nothing was tried: the template is saved unchecked"})
		return out
	}
	for i, r := range m.res.GetResults() {
		name := "sample " + strconv.Itoa(i+1)
		if i < len(m.labels) {
			name = m.labels[i]
		}
		p := r.GetPixels()
		switch {
		case p.GetTemplate() != nil && sameBoxes(d.t.GetRectangles(), p.GetRegions(), rows, cols):
			out.steps = append(out.steps, trialStep{name: name, outcome: stepPassed,
				phrase: "matched; the " + strconv.Itoa(len(p.GetRegions())) + " region(s) filled are the outline's, on " + strconv.Itoa(int(p.GetRows())) + " rows by " + strconv.Itoa(int(p.GetColumns())) + " columns"})
		case p.GetTemplate() != nil:
			out.steps = append(out.steps, trialStep{name: name, outcome: stepFailed,
				phrase: "matched, but the regions filled differ from the outline's: " + regionsText(p.GetRegions())})
		case !p.GetAtRisk() && p != nil && p.GetRule() != "":
			out.steps = append(out.steps, trialStep{name: name, outcome: stepSkipped, phrase: "not at risk of burned-in text, so no template is used"})
		case p == nil || p.GetRule() == "":
			out.steps = append(out.steps, trialStep{name: name, outcome: stepFailed, phrase: "the profile has no pixel rule that fills by template for it: pick a profile that has one"})
		default:
			out.steps = append(out.steps, trialStep{name: name, outcome: stepFailed, phrase: noFitWhy(d, p, tenantInstead(m, i))})
		}
	}
	return out
}

// regionsText words regions as the rectangles a command takes.
func regionsText(rs []*v1.PixelRectangle) string {
	if len(rs) == 0 {
		return "none"
	}
	return rectsText(rs)
}

// tenantInstead is the template of the tenant that fit sample i when the
// candidate did not, if the second trial found one.
func tenantInstead(m templatePreviewMsg, i int) *v1.TrialPixelTemplate {
	if m.tenantRes == nil || i >= len(m.tenantRes.GetResults()) {
		return nil
	}
	return m.tenantRes.GetResults()[i].GetPixels().GetTemplate()
}

// noFitWhy says why the candidate did not fit an image that may carry
// burned-in text: its size, else its device.
func noFitWhy(d *templateDraft, p *v1.TrialPixels, instead *v1.TrialPixelTemplate) string {
	why := "no template fits: "
	switch {
	case p.GetRows() > 0 && (p.GetRows() != d.t.GetRows() || p.GetColumns() != d.t.GetColumns()):
		why += "the image is " + strconv.Itoa(int(p.GetRows())) + " rows by " + strconv.Itoa(int(p.GetColumns())) + " columns, the template's size is " + templateSizeText(d.t) + " (rows by columns)"
	default:
		why += "its device, station or SOP class is not the template's (a template for a station or a class fits only that one)"
	}
	if instead != nil {
		why += "; the tenant's template of " + instead.GetManufacturer() + " " + instead.GetModel() + " " + strconv.Itoa(int(instead.GetRows())) + "x" + strconv.Itoa(int(instead.GetColumns())) + " fits it instead"
	} else if p.GetRows() > 0 {
		why += "; none of the tenant's templates fits it either"
	}
	return why
}

// The choices of the preview screen.
const (
	tplSave    = "Save the template"
	tplSaveAny = "Save anyway"
	tplBack    = "Change the rectangles"
	tplLeave   = "Cancel"
	tplDone    = "Done"
	tplAgain   = "Read it again"
)

// templatePreviewScreen shows what the server answered for each sample and
// what may be done next: save (when every sample fit), save anyway (when one
// did not, which asks first), go back to the rectangles, or leave saving
// nothing. A preview of a template already stored has none of the saves.
type templatePreviewScreen struct {
	base
	d      *templateDraft
	m      templatePreviewMsg
	res    trialResult
	cursor int
	busy   bool
	msg    string
	stale  bool
}

// newTemplatePreviewScreen builds the screen of a preview.
func newTemplatePreviewScreen(c *ctx, d *templateDraft, m templatePreviewMsg) screen {
	return templatePreviewScreen{base: base{c.newID()}, d: d, m: m, res: previewSteps(d, m)}
}

// templateSavedMsg is the answer of the save: the held files of the device
// still waiting for it.
type templateSavedMsg struct {
	held int
	more bool
}

// templateForceMsg tells the screen the person confirmed saving though a
// sample did not fit.
type templateForceMsg struct{}

// items are the choices the screen offers now.
func (s templatePreviewScreen) items() []stepChoice {
	if s.d.readOnly {
		return []stepChoice{{tplDone, "back to the template"}}
	}
	save, anyway := tplSave, tplSaveAny
	var out []stepChoice
	sampled := len(s.m.res.GetResults()) > 0
	switch {
	case s.stale:
		out = append(out, stepChoice{tplAgain, "open the template as it is now"})
	case s.res.passed() && sampled:
		out = append(out, stepChoice{save, "every sample fit: save it now"})
	case s.res.passed():
		out = append(out, stepChoice{save, "nothing was tried: save it unchecked"})
	}
	out = append(out, stepChoice{tplBack, "back to the rectangles, every one kept"})
	if !s.res.passed() && !s.stale {
		out = append(out, stepChoice{anyway, "save though a sample did not fit: one more question comes first, so a slip saves nothing"})
	}
	return append(out, stepChoice{tplLeave, "leave, saving nothing"})
}

// title is the screen's heading.
func (s templatePreviewScreen) title(*ctx) string {
	return "Preview of " + clean(s.d.t.GetManufacturer()) + " " + clean(s.d.t.GetModel())
}

// helpTopic is the templates' page.
func (templatePreviewScreen) helpTopic() topic { return topicTemplates }

// editing is false: the screen takes no text.
func (templatePreviewScreen) editing() bool { return false }

// keys lists the screen's keys.
func (templatePreviewScreen) keys() []keyHelp {
	return []keyHelp{{"up/down", "move"}, {"enter", "choose"}, {"esc", "back"}}
}

// command is the save's command, which is what Save does.
func (s templatePreviewScreen) command(*ctx) string {
	verb := "create"
	if s.d.change {
		verb = "update"
	}
	return "nopacs deid template " + verb + " " + clean(s.d.tenant) + " --manufacturer " + argText(s.d.t.GetManufacturer()) + " --model " + argText(s.d.t.GetModel()) +
		" --rows " + strconv.Itoa(int(s.d.t.GetRows())) + " --columns " + strconv.Itoa(int(s.d.t.GetColumns())) + " " + rectFlags(s.d)
}

// update applies a message.
func (s templatePreviewScreen) update(c *ctx, msg tea.Msg) (screen, tea.Cmd) {
	switch msg := msg.(type) {
	case templateForceMsg:
		return s.save(c)
	case templateSavedMsg:
		return s.saved(c, msg)
	case failMsg:
		s.busy = false
		s.msg = refusalLine(msg.err)
		if s.d.change && fault.KindOf(msg.err) == fault.Aborted {
			s.stale, s.cursor = true, 0
			s.msg = "not saved: it changed since you opened it (" + s.msg + ")"
		}
	case canceledMsg:
		s.busy = false
	case tea.KeyPressMsg:
		if s.busy {
			return s, nil
		}
		items := s.items()
		switch msg.String() {
		case "up":
			s.cursor = max(s.cursor-1, 0)
		case "down":
			s.cursor = min(s.cursor+1, len(items)-1)
		case "esc":
			return s, back(false, "")
		case "enter":
			return s.choose(c, items[min(s.cursor, len(items)-1)].label)
		}
	}
	return s, nil
}

// choose does what the item under the cursor says.
func (s templatePreviewScreen) choose(c *ctx, label string) (screen, tea.Cmd) {
	switch label {
	case tplSave:
		return s.save(c)
	case tplBack, tplDone:
		return s, backThen(2, "", nil)
	case tplLeave:
		return s, func() tea.Msg { return backMsg{n: s.d.depth} }
	case tplAgain:
		return s, backThen(s.d.depth, "", openTemplateCmd(c, s.d.tenant, s.d.orig))
	case tplSaveAny:
		return s, push(s.confirmAnyway(c), nil)
	}
	return s, nil
}

// confirmAnyway is the question asked before saving a template a sample did
// not fit: it names the first sample that did not and what is wrong.
func (s templatePreviewScreen) confirmAnyway(c *ctx) formScreen {
	step, _ := s.res.failed()
	to := s.id
	f := formScreen{
		base: base{c.newID()}, heading: "Save the template anyway",
		intro:  []string{"The sample " + clean(step.name) + " did not fit: " + clean(step.phrase) + ".", "Images like it will be held for want of a template until one fits."},
		fields: []formField{{label: "Save anyway", choices: []string{"no", "yes"}}},
		verb:   "go ahead", topic: topicTemplates,
	}
	f.cmdOf = func(formScreen) string { return s.command(c) }
	f.submit = func(_ *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(0) != "yes" {
			return back(false, "nothing saved"), nil
		}
		return func() tea.Msg {
			return backMsg{then: func() tea.Msg { return deliverMsg{to: to, msg: templateForceMsg{}} }}
		}, nil
	}
	return f
}

// save stores the template: an add with the flow's idempotency key, a change
// in one UpdatePixelTemplate call with the etag it was read with. The answer
// counts the held files of the device waiting for it.
func (s templatePreviewScreen) save(c *ctx) (screen, tea.Cmd) {
	if s.busy {
		return s, nil
	}
	s.busy, s.msg = true, ""
	d, cl := s.d, c.client
	return s, c.call(s.id, func(ctx context.Context) tea.Msg {
		var err error
		if d.change {
			err = updateTemplate(ctx, cl, d.tenant, d.t, d.orig.GetEtag())
		} else {
			_, err = createTemplates(ctx, cl, d.tenant, []*v1.PixelTemplate{d.t}, d.idem)
		}
		if err != nil {
			return failMsg{err}
		}
		out := templateSavedMsg{}
		if ids, more, err := heldOfDevice(ctx, cl, d.tenant, d.t); err == nil {
			out.held, out.more = len(ids), more
		}
		return out
	})
}

// saved ends the flow: the held files waiting for the template first when
// there are some, else the template's own screen.
func (s templatePreviewScreen) saved(c *ctx, m templateSavedMsg) (screen, tea.Cmd) {
	d := s.d
	note := "template of " + clean(d.t.GetManufacturer()) + " " + clean(d.t.GetModel()) + " saved; undo: nopacs deid template delete " + clean(d.tenant) + " --manufacturer " +
		argText(d.t.GetManufacturer()) + " --model " + argText(d.t.GetModel()) + " --rows " + strconv.Itoa(int(d.t.GetRows())) + " --columns " + strconv.Itoa(int(d.t.GetColumns()))
	if d.change {
		note = "template of " + clean(d.t.GetManufacturer()) + " " + clean(d.t.GetModel()) + " changed; undo: change it back from the template's screen"
	}
	if m.held > 0 {
		w := newHeldWaiting(c, d, m, note)
		return s, func() tea.Msg { return replaceMsg{s: w} }
	}
	return s, backThen(d.depth, note, openTemplateCmd(c, d.tenant, d.t))
}

// view draws the samples' steps, the outline of the candidate, the choices
// and why the last save was refused.
func (s templatePreviewScreen) view(c *ctx) []string {
	head := "The server tried the template on the samples; nothing is saved yet."
	switch {
	case s.d.readOnly:
		head = "The server tried the stored template on the samples; nothing is changed."
	case s.res.passed() && len(s.m.res.GetResults()) > 0:
		head = "Every sample fit; nothing is saved yet."
	case !s.res.passed():
		head = "A sample did not fit; nothing is saved."
	}
	lines := append(wrap(head, c.w), "")
	lines = append(lines, stepsLines(c.st, s.res, c.w)...)
	rows, cols := int(s.d.t.GetRows()), int(s.d.t.GetColumns())
	if c.bodyHeight() >= len(templateOutline(s.d.t.GetRectangles(), rows, cols))+len(s.res.steps)+14 {
		lines = append(lines, "")
		lines = append(lines, templateOutline(s.d.t.GetRectangles(), rows, cols)...)
		for _, l := range outlineLegend(rows, cols) {
			lines = append(lines, c.st.faint(trunc(l, c.w)))
		}
	}
	lines = append(lines, "")
	lines = append(lines, choiceLines(c.st, s.items(), s.cursor, c.w)...)
	switch {
	case s.busy:
		lines = append(lines, "", c.st.faint("saving; esc cancels"))
	case s.msg != "":
		lines = append(lines, "")
		for _, l := range wrap(clean(s.msg), c.w) {
			lines = append(lines, c.st.bad(l))
		}
	}
	return lines
}

// newHeldWaiting is the screen after a save when held files of the device
// wait for the template: it says how many and offers the server's preview of
// releasing them, which takes only those files.
func newHeldWaiting(c *ctx, d *templateDraft, m templateSavedMsg, note string) screen {
	more := ""
	if m.more {
		more = " or more"
	}
	det := detailScreen{base: base{c.newID()}, heading: "Held files of this device", topic: topicQuarantine, crumbText: "held files",
		cmd: "nopacs quarantine release " + clean(d.tenant) + " --all --cause " + causeNoTemplate + " --device-manufacturer " + argText(d.t.GetManufacturer()) + " --device-model " + argText(d.t.GetModel()),
		ref: m,
		panels: func(c *ctx, _ any) []panelSpec {
			return []panelSpec{rowsPanel(c, "Waiting", []pair{
				{"Saved", clean(note)},
				{"Held files", strconv.Itoa(m.held) + more + " of " + clean(d.t.GetManufacturer()) + " " + clean(d.t.GetModel()) + " are held for want of a template"},
				{"Next", "release them to run through the pipeline again; the server counts exactly those files first and releases nothing until you confirm. A file of another image size is held again."},
			})}
		}}
	det.actions = []action{
		{key: "p", help: "preview releasing them", group: "Held files", need: v1.Role_ROLE_OPERATOR, do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return push(newDecideFiltered(c, d.tenant, deviceFilter(d.tenant, d.t), "the held files of this device"), nil)
		}},
		{key: "o", help: "open the template", group: "Held files", do: func(c *ctx, _ screen, _ any) tea.Cmd {
			return backThen(d.depth, "", openTemplateCmd(c, d.tenant, d.t))
		}},
	}
	return det
}
