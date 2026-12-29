// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
)

// newCorrectionList makes the list of a tenant's corrections, newest first.
// Its keys delete, relabel and replace, and undo and purge the one under the
// cursor; every one asks for what it acts on to be typed, and a delete shows
// its preview first.
func newCorrectionList(c *ctx, tenant string) (screen, tea.Cmd) {
	l := newList(c, topicCorrections, "Corrections of "+clean(tenant), []column{{"ID", 8, 26}, {"KIND", 4, 8}, {"STATE", 5, 10}, {"TARGET", 8, 50}, {"INSTANCES", 9, 10}, {"MADE", 8, 10}},
		"no correction yet; d: delete; tab, then relabel or replace")
	l.crumbText = "corrections"
	l.cmd = "nopacs correction list " + clean(tenant)
	l.fetch = func(c *ctx, l listScreen, token string) tea.Cmd {
		return correctionsPage(c, l.id, l.gen, token, tenant)
	}
	l.open = func(c *ctx, _ listScreen, r row) tea.Cmd {
		cr, _ := r.ref.(*v1.Correction)
		s, cmd := newCorrectionDetail(c, tenant, cr)
		return push(s, cmd)
	}
	if c.acc.onTenant(tenant, v1.Role_ROLE_ADMIN) {
		l.actions = []action{
			{key: "d", help: "delete", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newDeleteForm(c, tenant), nil) }},
			{key: "l", help: "relabel", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newRelabelForm(c, tenant, ""), nil) }},
			{key: "m", help: "replace", do: func(c *ctx, _ screen, _ any) tea.Cmd { return newReplaceFlow(c, tenant) }},
			{key: "u", help: "undo", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				cr, _ := ref.(*v1.Correction)
				return push(newUndoForm(c, tenant, cr.GetId()), nil)
			}},
			{key: "p", help: "purge", needsRow: true, do: func(c *ctx, _ screen, ref any) tea.Cmd {
				cr, _ := ref.(*v1.Correction)
				return push(newPurgeForm(c, tenant, cr.GetId()), nil)
			}},
		}
		// What writes into archived files, deletes in bulk or chooses where
		// data goes is refused to a masked key, so it is not offered.
		if !c.acc.maskedKey() {
			l.actions = append(l.actions,
				action{key: "e", help: "edit headers", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newEditForm(c, tenant, "", ""), nil) }},
				action{key: "o", help: "move", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newMoveForm(c, tenant, ""), nil) }},
				action{key: "g", help: "merge", do: func(c *ctx, _ screen, _ any) tea.Cmd { return push(newMergeForm(c, tenant, ""), nil) }},
				batchAction(tenant))
		}
	}
	nl, cmd := l.start(c)
	return nl, cmd
}

// newCorrectionDetail makes the screen of one correction and reads it whole:
// a list answers a correction without the values a delete holds arrivals by,
// which this screen shows and lets an admin allow, one at a time.
func newCorrectionDetail(c *ctx, tenant string, cr *v1.Correction) (screen, tea.Cmd) {
	d := detailScreen{base: base{c.newID()}, heading: "Correction " + clean(cr.GetId()), ref: cr, topic: topicCorrections,
		cmd: "nopacs correction show " + clean(tenant) + " " + clean(cr.GetId()),
		panels: func(c *ctx, ref any) []panelSpec {
			cr, _ := ref.(*v1.Correction)
			return append(correctionPanels(c, cr), heldValuesPanel(c, cr))
		}}
	d.refetch = func(c *ctx, id int, ref any) tea.Cmd {
		cr, _ := ref.(*v1.Correction)
		return getCorrection(c, id, tenant, cr.GetId())
	}
	d.actions = allowed(c, tenant, []action{{key: "w", help: "allow arrivals", need: v1.Role_ROLE_ADMIN, group: "Change", do: func(c *ctx, _ screen, ref any) tea.Cmd {
		cr, _ := ref.(*v1.Correction)
		switch {
		case cr.GetKind() != v1.CorrectionKind_CORRECTION_KIND_DELETE:
			return say("only a delete holds arrivals: nothing to allow on this correction")
		case cr.GetState() != v1.CorrectionState_CORRECTION_STATE_PURGED:
			return say("a delete's arrivals are allowed once it is purged: until then data arriving at its labels would sit where the purge works")
		case len(cr.GetHolds()) == 0:
			return say("this delete holds no value: its arrivals are already allowed")
		}
		return push(newAllowArrivalsForm(c, tenant, cr), nil)
	}}})
	d.loading = true
	return d, d.refetch(c, d.id, cr)
}

// parseTarget reads a path of labels a person typed: patient, patient/study
// or patient/study/series. The server judges the labels themselves.
func parseTarget(s, instance string) (*v1.CorrectionTarget, error) {
	parts := strings.Split(s, "/")
	if len(parts) > 3 {
		return nil, fault.New(fault.Invalid, "type patient, patient/study or patient/study/series")
	}
	for _, p := range parts {
		if p == "" {
			return nil, fault.New(fault.Invalid, "type patient, patient/study or patient/study/series")
		}
	}
	t := &v1.CorrectionTarget{PatientLabel: parts[0], InstanceId: instance}
	if len(parts) > 1 {
		t.StudyLabel = parts[1]
	}
	if len(parts) > 2 {
		t.SeriesLabel = parts[2]
	}
	if instance != "" && t.SeriesLabel == "" {
		return nil, fault.New(fault.Invalid, "an instance belongs to a series: type patient/study/series")
	}
	return t, nil
}

// parsePicked reads the path a catalog picker holds: patient, study, series
// or, with a fourth part, an instance of the series.
func parsePicked(path string) (*v1.CorrectionTarget, error) {
	parts := strings.Split(path, "/")
	if len(parts) == 4 {
		return parseTarget(strings.Join(parts[:3], "/"), parts[3])
	}
	return parseTarget(path, "")
}

// targetArgs words a picked path for a command: the labels, and an instance
// by its flag; a placeholder before anything is picked.
func targetArgs(path string) string {
	if path == "" {
		return "PATIENT[/STUDY[/SERIES]]"
	}
	parts := strings.Split(path, "/")
	if len(parts) == 4 {
		return clean(strings.Join(parts[:3], "/")) + " --instance " + clean(parts[3])
	}
	return clean(path)
}

// withTail makes an entry of the path's names the first of a target's
// instance when one is given apart, the one path a catalog field holds.
func withTail(target, instance string) string {
	if instance == "" || target == "" {
		return target
	}
	return target + "/" + instance
}

// The labels of the correction forms' fields.
const (
	lblCorrTarget   = "Target"
	lblOverride     = "Override retention"
	lblOverrideWhy  = "Override reason"
	lblNewLabel     = "New label"
	lblHeldFile     = "Quarantined file"
	lblTypeTarget   = "Type the target"
	lblTypeID       = "Type the id"
	lblWhyCorrected = "why, kept with the correction"
)

// targetField is the catalog picker of a correction's target: the patient,
// study, series or instance to act on, picked by walking the catalog, preset to
// the row a screen was opened from.
func targetField(tenant, preset string, deepest catalogLevel) formField {
	return catalogField(lblCorrTarget, "patient, study, series or instance: enter walks the catalog", catalogSpec{tenant: tenant, shallowest: levelPatient, deepest: deepest}, preset)
}

// newDeleteForm asks what to delete and why. Its answer is the preview of the
// delete, which says what would be removed and lets the person confirm it.
func newDeleteForm(c *ctx, tenant string) screen {
	return newDeleteFormOf(c, tenant, "")
}

// newDeleteFormOf is newDeleteForm with a target picked already: the row of
// the catalog it was opened from.
func newDeleteFormOf(c *ctx, tenant, target string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete data in " + clean(tenant),
		intro: []string{
			"The next screen shows what the delete would remove. Nothing is deleted until you confirm it there.",
			"A delete hides its data at once and keeps its bytes, unserved, for the tenant's grace period; undo shows it again until then.",
		},
		fields: []formField{
			targetField(tenant, target, levelInstance),
			{label: lblReason, hint: lblWhyCorrected},
			{label: lblOverride, choices: []string{"no", "yes"}},
			{label: lblOverrideWhy, hint: "only with the override: an installation admin may lift a retention rule"},
		},
		verb:  "preview",
		pop:   1,
		topic: topicCorrections,
	}
	f.cmdOf = func(f formScreen) string {
		cmd := "nopacs correction delete " + clean(tenant) + " " + targetArgs(f.valueOf(lblCorrTarget)) + " --reason TEXT"
		if f.valueOf(lblOverride) == "yes" {
			cmd += " --override-retention --override-reason TEXT"
		}
		return cmd + " --preview"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		t, err := parsePicked(f.valueOf(lblCorrTarget))
		if err != nil {
			return nil, err
		}
		if f.valueOf(lblReason) == "" {
			return nil, fault.New(fault.Invalid, "say why the data is deleted")
		}
		override := f.valueOf(lblOverride) == "yes"
		if override && f.valueOf(lblOverrideWhy) == "" {
			return nil, fault.New(fault.Invalid, "say why the retention rule is lifted")
		}
		req := &v1.DeleteRequest{Tenant: tenant, Target: t, Reason: f.valueOf(lblReason), OverrideRetention: override}
		if override {
			req.OverrideReason = f.valueOf(lblOverrideWhy)
		}
		return previewDelete(c, f.id, req), nil
	}
	f.result = func(c *ctx, f formScreen, msg tea.Msg) (screen, tea.Cmd, bool) {
		m, ok := msg.(deletePreviewMsg)
		if !ok {
			return nil, nil, false
		}
		return newDeletePreview(c, m, f.valueOf(lblCorrTarget)), nil, true
	}
	return f
}

// deleteCommand is the command that deletes what a preview showed.
func deleteCommand(m deletePreviewMsg, typed string, confirmed bool) string {
	cmd := "nopacs correction delete " + clean(m.req.GetTenant()) + " " + targetArgs(typed) + " --reason TEXT"
	if m.req.GetOverrideRetention() {
		cmd += " --override-retention --override-reason TEXT"
	}
	if confirmed {
		return cmd + " --yes"
	}
	return cmd + " --preview"
}

// newDeletePreview shows what a delete would remove, with the key that goes
// on to the confirmation.
func newDeletePreview(c *ctx, m deletePreviewMsg, typed string) screen {
	d := detailScreen{base: base{c.newID()}, heading: "Delete " + clean(targetWord(m.req.GetTarget())), ref: m, panels: deletePreviewPanels,
		topic: topicCorrections, cmd: deleteCommand(m, typed, false)}
	d.actions = []action{{key: "c", help: "confirm", do: func(c *ctx, _ screen, _ any) tea.Cmd {
		if m.prev.GetConfirm() == "" {
			return nil
		}
		return push(newDeleteConfirm(c, m, typed), nil)
	}}}
	return d
}

// newDeleteConfirm asks for the target to be typed again, then deletes with
// the preview's token.
func newDeleteConfirm(c *ctx, m deletePreviewMsg, typed string) screen {
	what := itoa(m.prev.GetCounts().GetInstances()) + " instances"
	if m.prev.GetCountsWithheld() {
		what = "every instance of the target (their count withheld)"
	}
	f := formScreen{
		base:    base{c.newID()},
		heading: "Delete " + clean(targetWord(m.req.GetTarget())),
		intro: []string{
			"This hides " + what + " from every read. Their bytes are purged from every storage when the grace period ends.",
			"If anything changed since the preview, the server refuses and you preview again.",
		},
		fields:   []formField{{label: lblTypeTarget, hint: typed}},
		want:     typed,
		confirms: true,
		verb:     "delete",
		pop:      2,
		topic:    topicCorrections,
		cmd:      deleteCommand(m, typed, true),
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return deleteData(c, f.id, m.req, m.prev.GetConfirm()), nil
	}
	return f
}

// newReplaceFlow reads the held quarantined files, then opens the replace
// form with them to pick from.
func newReplaceFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Replace an instance in "+clean(tenant), "nopacs correction replace "+clean(tenant)+" FILE --reason TEXT",
		choiceWant{heldFiles: &heldFilter{}},
		func(c *ctx, set choiceSet) screen { return newReplaceForm(c, tenant, set) })
}

// newReplaceForm asks which held quarantined file replaces its archived
// instance, picked among the tenant's held files.
func newReplaceForm(c *ctx, tenant string, set choiceSet) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Replace an instance in " + clean(tenant),
		intro: []string{
			"A held quarantined file is de-identified as its receiver says, then put in place of the archived instance with its SOP Instance UID.",
			"The old revision stays, unserved, until the correction is purged; the way back is another replace from the old file.",
		},
		fields: []formField{
			pickerField(lblHeldFile, "a held file: enter lists them", "held file", set.picks[pickHeldFile], ""),
			{label: lblReason, hint: lblWhyCorrected},
			{label: lblTypeID, hint: "the file's id again, exactly, to go ahead"},
		},
		verb:  "replace",
		pop:   1,
		topic: topicCorrections,
	}
	f.cmdOf = func(f formScreen) string {
		file := f.valueOf(lblHeldFile)
		if file == "" {
			file = "FILE"
		}
		return "nopacs correction replace " + clean(tenant) + " " + clean(file) + " --reason TEXT"
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.valueOf(lblHeldFile) == "" || f.valueOf(lblReason) == "" {
			return nil, fault.New(fault.Invalid, "pick the file and say why")
		}
		if f.valueOf(lblTypeID) != f.valueOf(lblHeldFile) {
			return nil, fault.New(fault.Invalid, "not done: type "+f.valueOf(lblHeldFile)+" again, exactly, to go ahead")
		}
		return replaceInstance(c, f.id, tenant, f.valueOf(lblHeldFile), f.valueOf(lblReason)), nil
	}
	return f
}

// newUndoForm asks for the correction's id typed and a reason.
func newUndoForm(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Undo correction " + clean(id),
		intro: []string{
			"A committed delete shows its data again as it was; a relabel still copying stops and its copies are removed.",
			"A delete whose purge has started cannot be undone.",
		},
		fields:   []formField{{label: lblTypeID, hint: id}, {label: lblReason, hint: lblWhyCorrected}},
		want:     id,
		confirms: true,
		verb:     "undo",
		pop:      1,
		topic:    topicCorrections,
		cmd:      "nopacs correction undo " + clean(tenant) + " " + clean(id) + " --reason TEXT",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		if f.value(1) == "" {
			return nil, fault.New(fault.Invalid, "say why it is undone")
		}
		return undoCorrection(c, f.id, tenant, id, f.value(1)), nil
	}
	return f
}

// newPurgeForm asks for the correction's id typed before its bytes are
// removed for good.
func newPurgeForm(c *ctx, tenant, id string) screen {
	f := formScreen{
		base:    base{c.newID()},
		heading: "Purge correction " + clean(id),
		intro: []string{
			"This removes for good the bytes the correction hid or superseded, from every storage, before its grace period ends.",
			"Once a purge has started nothing is undone.",
		},
		fields:   []formField{{label: lblTypeID, hint: id}},
		want:     id,
		confirms: true,
		verb:     "purge",
		pop:      1,
		topic:    topicCorrections,
		cmd:      "nopacs correction purge " + clean(tenant) + " " + clean(id) + " --yes",
	}
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) { return purgeCorrection(c, f.id, tenant, id), nil }
	return f
}

// correctionPanels are the panels of a correction: what it changes, why and
// when, what it touched, and what each storage did with the bytes, never
// worded more strongly than the storages said. more are rows a screen adds
// to what it changes.
func correctionPanels(c *ctx, cr *v1.Correction, more ...pair) []panelSpec {
	n := cr.GetCounts()
	rewrite := ""
	if cr.GetIdentityRewriteRefused() != "" {
		rewrite = "refused: " + cr.GetIdentityRewriteRefused() + "; the move stands and the moved instances keep the identity they have"
	}
	what := append([]pair{
		{"Kind", correctionWord(cr.GetKind().String(), correctionKindPrefix)},
		{"State", correctionWord(cr.GetState().String(), correctionStatePrefix)},
		{"Target", targetWord(cr.GetTarget())}, {"New label", cr.GetToLabel()}, {"From file", cr.GetQuarantinedFile()},
		{"Why", cr.GetStateReason()}, {"Identity rewrite", rewrite},
	}, more...)
	retention := ""
	if cr.GetOrigin() == v1.CorrectionOrigin_CORRECTION_ORIGIN_RETENTION {
		retention = "made by rule " + cr.GetRetentionRule()
	}
	overridden := ""
	if cr.GetOverrideRetention() {
		overridden = cr.GetOverrideReason()
	}
	when := append([]pair{{"Reason", cr.GetReason()}, {"Made by", makerWords(cr.GetCreatedByKeyId(), output.PassMaker(cr.GetReason()))}},
		pair{"Made", whenText(c, cr.GetCreateTime())}, pair{"Committed", whenText(c, cr.GetCommitTime())},
		pair{"Purge after", whenText(c, cr.GetPurgeTime())}, pair{"Ended", whenText(c, cr.GetEndTime())},
		pair{"Undo reason", cr.GetUndoReason()}, pair{"Retention", retention}, pair{"Rule lifted", overridden}, pair{"Job", cr.GetJob()},
		pair{"Rejection", rejectionGroup(cr.GetRejectionId())})
	touched := []pair{
		{"Instances", countAndBytes(n.GetInstances(), n.GetBytes())},
		{"Removed", num(n.GetObjectsRemoved()) + " objects, " + output.Human(n.GetBytesRemoved())},
	}
	withheld := cr.GetCountsWithheld()
	if withheld {
		// Cleared counts read 0: said withheld, never a change of nothing.
		touched = []pair{{"Instances", "counts withheld"}, {"Removed", "counts withheld"}}
	}
	var stores []pair
	for _, d := range cr.GetDispositions() {
		label := "On " + d.GetStorage()
		if d.GetReplicaOf() != "" {
			label += " (replica of " + d.GetReplicaOf() + ")"
		}
		claim := output.PurgeClaim(d)
		if withheld {
			claim = "its counts withheld"
		}
		stores = append(stores, pair{label, claim})
	}
	if len(cr.GetCopiesAbandoned()) > 0 {
		stores = append(stores, pair{"Abandoned", strings.Join(cr.GetCopiesAbandoned(), ", ") +
			": detached before the purge reached them; their objects are unknown and may still hold the bytes"})
	}
	return []panelSpec{
		rowsPanel(c, "What it changes", what),
		rowsPanel(c, "Why and when", when),
		rowsPanel(c, "What it touched", touched),
		rowsPanel(c, "Storages", stores),
	}
}
