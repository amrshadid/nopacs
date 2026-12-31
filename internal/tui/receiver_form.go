// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file holds what the forms that add and change a receiver are made of:
// their fields, which read the tenant's storages, profile versions and
// senders first so a person picks among what exists, the caller list, and the
// way a form's values become the receiver (or the changes of one). The flow
// that tests and saves them is receiver_flow.go's.

// asReceivedChoice is the word the de-identification choice gives to archiving
// what arrives as it was received.
const asReceivedChoice = "as received (no de-identification)"

// The labels of the receiver forms' fields, read back by label because a field
// is offered or not by the type and the caller.
const (
	lblStorage  = "Storage"
	lblDeid     = "De-identify"
	lblAET      = "AE title"
	lblPort     = "Port"
	lblWho      = "Who may send"
	lblCallers  = "Callers"
	lblKeys     = "Who may store"
	lblRoot     = "Root"
	lblLayout   = "Layout"
	lblPattern  = "Pattern"
	lblDepth    = "Unit depth"
	lblEnabled  = "Enabled"
	lblForward  = "Forward to"
	lblForceWhy = "Force reason"
	lblSample   = "Sample file"
	lblGiven    = "Given labels"
	lblNaming   = "Naming"
	lblQuiet    = "Quiet period"
	lblOpenMost = "Max open time"
	lblFileMost = "Max file size"
)

// whoChoices are who may send to a DICOM receiver: only the callers listed, or
// everyone, which is asked for in so many words and never what an empty list
// means.
var whoChoices = []string{"only the callers listed", "any caller (open to everyone)"}

// layoutChoices are how an import reads a file's path, by the contract's words.
var layoutChoices = []string{"plain", "pattern", "dicomdir"}

// receiverKind is the type of receiver a person adds.
type receiverKind int

// The types of receiver the forms add.
const (
	kindDimse receiverKind = iota
	kindStow
	kindImport
)

// receiverTypeWords are the types in the first field of the add flow, in the
// order of receiverKind.
var receiverTypeWords = []string{"DICOM", "DICOMweb", "import"}

// receiverKindWords is how a heading names each type of receiver.
var receiverKindWords = map[receiverKind]string{
	kindDimse:  "DICOM receiver",
	kindStow:   "DICOMweb (STOW-RS) receiver",
	kindImport: "import receiver",
}

// storageField is the picker of the storage a receiver archives to: the
// tenant's primary storages of the online tier, the only ones a receiver may
// name, each with what it is; the one the receiver has now is offered even if
// it is no longer one.
func storageField(set choiceSet, current string) formField {
	var items []pickItem
	for _, st := range set.storageList {
		if slices.Contains(set.storages, st.GetName()) {
			items = append(items, storagePick(st))
		}
	}
	if current != "" && !slices.ContainsFunc(items, func(it pickItem) bool { return it.word == current }) {
		items = append([]pickItem{{word: current, desc: "its storage now"}}, items...)
	}
	if len(items) == 0 {
		return emptyChoice(lblStorage, "the tenant has no storage a receiver may write to: add one first")
	}
	return pickerField(lblStorage, "where what arrives is archived", "storage", items, current)
}

// deidField is the picker of what a receiver does to what arrives: each
// profile at its latest version, the version the receiver has now when it is
// older, and archiving as received only where the tenant allows it.
func deidField(tenant string, set choiceSet, current string) formField {
	var items []pickItem
	for _, p := range set.profiles {
		items = append(items, pickItem{word: p, desc: "de-identify with the profile's latest version"})
	}
	if current == "" && len(set.profiles) == 1 {
		// The tenant's one profile is what a receiver is given; archiving as
		// received, which the tenant may allow as well, is never chosen for a
		// person.
		current = set.profiles[0]
	}
	if current != "" && current != asReceivedChoice && !slices.ContainsFunc(items, func(it pickItem) bool { return it.word == current }) {
		items = append([]pickItem{{word: current, desc: "the version it runs now"}}, items...)
	}
	if set.asReceived || current == asReceivedChoice {
		items = append(items, pickItem{word: asReceivedChoice, desc: "archive what arrives as it is: the tenant allows it"})
	}
	if len(items) == 0 {
		return emptyChoice(lblDeid, "the tenant has no profile and does not allow archiving as received: make a profile first")
	}
	fld := pickerField(lblDeid, "a profile version, or as received where allowed; type name@version for an older version of a profile", "profile version", items, current)
	fld.pick.always = true
	fld.pick.narrow = profileVersionNarrow(tenant, items)
	fld.pick.typed = func(text string) error {
		if ref, err := profile.ParseRef(text); err != nil || ref.Version == 0 {
			return fault.New(fault.Invalid, "a profile version is written name@version, such as research@2")
		}
		return nil
	}
	return fld
}

// profileVersionNarrow makes the narrowing of the de-identification picker: a
// text that names a profile and a version (name@) reads that profile's
// versions, every one and not the latest alone, and any other text narrows the
// choices the picker opened with.
func profileVersionNarrow(tenant string, base []pickItem) func(ctx context.Context, cl *client.Client, prefix string) ([]pickItem, bool, error) {
	return func(ctx context.Context, cl *client.Client, text string) ([]pickItem, bool, error) {
		name, _, named := strings.Cut(text, "@")
		if !named {
			var out []pickItem
			for _, it := range base {
				if strings.HasPrefix(it.word, text) {
					out = append(out, it)
				}
			}
			return out, false, nil
		}
		versions, _, err := profileVersionsOf(tenant)(ctx, cl, name)
		if err != nil {
			return nil, false, err
		}
		var out []pickItem
		for _, v := range versions {
			if w := name + "@" + v.word; strings.HasPrefix(w, text) {
				out = append(out, pickItem{word: w, desc: orWords(v.desc, "version "+v.word)})
			}
		}
		return out, false, nil
	}
}

// defaultNamingPreset is the ready-made rule a receiver has until another is
// set, which an add leaves unsent.
const defaultNamingPreset = "default"

// namingPresetField is the picker of the ready-made naming rule a new
// receiver starts with, preset to the default; a rule of its own is built on
// the receiver's screen once it exists. False when the server lists none.
func namingPresetField(set choiceSet) (formField, bool) {
	if len(set.namingPresets) == 0 {
		return formField{}, false
	}
	items := make([]pickItem, len(set.namingPresets))
	for i, p := range set.namingPresets {
		items[i] = pickItem{word: p.GetName(), desc: p.GetDescription()}
	}
	return pickerField(lblNaming, "how the labels of what it archives are made; a rule of your own is built on the receiver's screen (naming of labels) after it is added", "ready-made naming rule", items, defaultNamingPreset), true
}

// identifyingLabels returns the placeholders of rule that would put a value
// identifying a person into the labels of rc, a receiver that archives as
// received; none at a receiver that de-identifies, which takes no plain
// value at all. A receiver with no profile archives as received, as the
// server judges it. The rule is read by the one conversion the command line
// uses, with the parts of rc's import configuration.
func identifyingLabels(rc *v1.Receiver, rule *v1.NamingRule) []string {
	if rc.GetProfile() != nil || rule == nil {
		return nil
	}
	names, _ := output.IdentifyingPlaceholders(rule, rc.GetImporter())
	return names
}

// identifyingStep is the step of a test that says what such placeholders let
// every reader of the labels see. It fails, so saving asks first, naming
// it: labels are never withheld, and the server takes such a rule only when
// a person says so (allow_identifying_labels).
func identifyingStep(names []string) trialStep {
	return trialStep{name: "labels", outcome: stepFailed, phrase: "the labels would hold " + strings.Join(names, ", ") +
		" as received, read by every key that lists the archive, a masked key's too, and by the logs, events, audit entries and webhooks; " +
		"saving anyway keeps them readable, or pick a rule of hashed placeholders such as {#PatientID}"}
}

// deidWord is a receiver's de-identification as the form's choice names it.
func deidWord(rc *v1.Receiver) string {
	switch {
	case rc.GetProfile() != nil:
		return rc.GetProfile().GetName() + "@" + strconv.Itoa(int(rc.GetProfile().GetVersion()))
	case rc.GetAsReceived() != nil:
		return asReceivedChoice
	}
	return ""
}

// setDeid puts a de-identification choice on a receiver.
func setDeid(rc *v1.Receiver, word string) error {
	if word == asReceivedChoice {
		rc.Deidentification = &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}
		return nil
	}
	ref, err := profile.ParseRef(word)
	if err != nil || ref.Version == 0 {
		return fault.New(fault.Invalid, "choose a profile version to de-identify with")
	}
	rc.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: ref.Name, Version: ref.Version}}
	return nil
}

// parseCallers reads a comma list of callers: an AE title, an address range
// in CIDR form (it holds a "/"), or both as TITLE@RANGE.
func parseCallers(list string) *v1.AllowedCallers {
	out := &v1.AllowedCallers{}
	for t := range strings.SplitSeq(list, ",") {
		t = strings.TrimSpace(t)
		switch aet, cidr, both := strings.Cut(t, "@"); {
		case t == "":
		case both:
			out.Rules = append(out.Rules, &v1.CallerRule{CallingAeTitle: strings.TrimSpace(aet), AddressRange: strings.TrimSpace(cidr)})
		case strings.Contains(t, "/"):
			out.Rules = append(out.Rules, &v1.CallerRule{AddressRange: t})
		default:
			out.Rules = append(out.Rules, &v1.CallerRule{CallingAeTitle: t})
		}
	}
	return out
}

// callersText writes caller rules back as the comma list parseCallers reads.
func callersText(a *v1.AllowedCallers) string {
	parts := make([]string, 0, len(a.GetRules()))
	for _, r := range a.GetRules() {
		switch {
		case r.GetCallingAeTitle() != "" && r.GetAddressRange() != "":
			parts = append(parts, r.GetCallingAeTitle()+"@"+r.GetAddressRange())
		case r.GetAddressRange() != "":
			parts = append(parts, r.GetAddressRange())
		default:
			parts = append(parts, r.GetCallingAeTitle())
		}
	}
	return strings.Join(parts, ",")
}

// commaList splits a comma list into its non-empty items.
func commaList(s string) []string {
	var out []string
	for t := range strings.SplitSeq(s, ",") {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// choiceOr is a choice field of the words given, or a hint field saying there
// are none when the list is empty, so a form never offers an empty choice.
func choiceOr(label string, words []string, sel int, none string) formField {
	if len(words) == 0 {
		return formField{label: label, hint: none}
	}
	return formField{label: label, choices: words, sel: sel}
}

// forwardField is the choice of the senders a receiver forwards what it
// archives to: a set to mark, among the tenant's senders and any it holds that
// is gone, none marked forwarding to none. A tenant with no sender and a receiver
// forwarding to none have nothing to choose, and the field says so and takes
// no text.
func forwardField(senders, held []string) formField {
	if len(senders) == 0 && len(held) == 0 {
		return emptyChoice(lblForward, "the tenant has no sender to forward to: add one first (choose nodes on the tenant)")
	}
	return multiOf(lblForward, "space marks the senders what is archived is sent on to; none marked forwards to none", senders, nil, held)
}

// stowKeysField is the choice of the keys a DICOMweb receiver lists: a set to
// mark among the keys that hold a grant on the tenant, each shown with its
// holder, and any listed that no longer does. A caller who may not list the
// keys types their ids, as the command line takes them, never a whole key.
func stowKeysField(set choiceSet, held []string, textHint string) formField {
	if len(set.tenantKeys) == 0 {
		f := filled(lblKeys, textHint, strings.Join(held, ","))
		f.keyID = true
		return f
	}
	ids := make([]string, 0, len(set.tenantKeys))
	labels := map[string]string{}
	for _, k := range set.tenantKeys {
		ids = append(ids, k.id)
		labels[k.id] = k.id + " " + orWords(k.holder, "no holder")
	}
	return multiOf(lblKeys, "space marks the keys that may store; each holds the writer role or more on the tenant. None marked: nobody may store", ids, labels, held)
}

// receiverFromAddForm builds the receiver an add form describes.
func receiverFromAddForm(f formScreen, name string, kind receiverKind) (*v1.Receiver, error) {
	if len(f.fields[f.index(lblStorage)].choices) == 0 {
		return nil, fault.New(fault.Precondition, lblStorage+": the tenant has no storage a receiver may write to: add one first")
	}
	if len(f.fields[f.index(lblDeid)].choices) == 0 {
		return nil, fault.New(fault.Precondition, lblDeid+": the tenant has no profile and does not allow archiving as received: make a profile first")
	}
	if f.valueOf(lblStorage) == "" {
		return nil, fault.New(fault.Invalid, lblStorage+": pick the storage it archives to")
	}
	rc := &v1.Receiver{Name: name, Storage: f.valueOf(lblStorage), Enabled: f.valueOf(lblEnabled) == "yes"}
	if err := setDeid(rc, f.valueOf(lblDeid)); err != nil {
		return nil, inField(lblDeid, err)
	}
	if p := f.valueOf(lblNaming); p != "" && p != defaultNamingPreset {
		rc.Naming = &v1.NamingRule{Preset: p}
	}
	rc.Deface = defaceModeOf(f.valueOf(lblDeface))
	rc.AcceptGivenLabels = f.valueOf(lblGiven) == givenWords[1]
	switch kind {
	case kindDimse:
		var port int32
		if pf := f.fields[f.index(lblPort)]; pf.empty {
			return nil, fault.New(fault.Precondition, lblPort+": "+strings.TrimPrefix(pf.hint, "none to choose: "))
		}
		if p := f.valueOf(lblPort); p != "" {
			var err error
			if port, err = parsePort(p); err != nil {
				return nil, inField(lblPort, err)
			}
		}
		if f.valueOf(lblAET) == "" {
			return nil, fault.New(fault.Invalid, lblAET+": the AE title is required")
		}
		dm := &v1.DimseReceiver{Port: port, AeTitle: f.valueOf(lblAET)}
		if f.valueOf(lblWho) == whoChoices[1] {
			dm.Callers = &v1.DimseReceiver_AnyCaller{AnyCaller: true}
		} else {
			dm.Callers = &v1.DimseReceiver_AllowedCallers{AllowedCallers: parseCallers(f.valueOf(lblCallers))}
		}
		rc.Type = &v1.Receiver_Dimse{Dimse: dm}
	case kindStow:
		rc.Type = &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: commaList(f.valueOf(lblKeys))}}
	case kindImport:
		im := &v1.ImportReceiver{Root: f.valueOf(lblRoot), Layout: v1.ImportLayout_IMPORT_LAYOUT_PLAIN}
		if im.Root == "" {
			return nil, fault.New(fault.Invalid, lblRoot+": name the root its jobs read")
		}
		if f.valueOf(lblLayout) == "dicomdir" {
			im.Layout = v1.ImportLayout_IMPORT_LAYOUT_DICOMDIR
		}
		if f.valueOf(lblLayout) == "pattern" {
			im.Layout, im.PathPattern = v1.ImportLayout_IMPORT_LAYOUT_PATTERN, f.valueOf(lblPattern)
			depth, err := wholeIn(f.valueOf(lblDepth), "the unit depth", 1, 16)
			if err != nil {
				return nil, inField(lblDepth, err)
			}
			im.UnitDepth = depth
		}
		rc.Type = &v1.Receiver_Importer{Importer: im}
	}
	return rc, nil
}

// receiverChanges compares an edit form with the form as it was filled from
// the receiver, and returns the receiver to send and the mask paths of what the
// person changed: a field left as it was is never sent, even where the
// receiver's own value had no choice of its own to start from.
func receiverChanges(f, start formScreen, rc *v1.Receiver) (*v1.Receiver, []string, error) {
	next := &v1.Receiver{Name: rc.GetName()}
	var paths []string
	changed := func(label string) bool { return f.index(label) >= 0 && f.valueOf(label) != start.valueOf(label) }
	if changed(lblEnabled) {
		next.Enabled, paths = f.valueOf(lblEnabled) == "yes", append(paths, "enabled")
	}
	if changed(lblStorage) {
		next.Storage, paths = f.valueOf(lblStorage), append(paths, "storage")
	}
	if changed(lblDeid) {
		if err := setDeid(next, f.valueOf(lblDeid)); err != nil {
			return nil, nil, err
		}
		paths = append(paths, "deidentification")
	}
	if changed(lblForward) {
		next.ForwardTo, paths = commaList(f.valueOf(lblForward)), append(paths, "forward_to")
	}
	if changed(lblDeface) {
		next.Deface, paths = defaceModeOf(f.valueOf(lblDeface)), append(paths, "deface")
	}
	// A move from as received to a profile turns given labels off unless the
	// change names them, so keeping them on is said even when the switch is
	// where it started.
	kept := rc.GetAsReceived() != nil && next.GetProfile() != nil && f.valueOf(lblGiven) == givenWords[1]
	if changed(lblGiven) || kept {
		next.AcceptGivenLabels, paths = f.valueOf(lblGiven) == givenWords[1], append(paths, "accept_given_labels")
	}
	var err error
	if changed(lblQuiet) {
		if next.QuietPeriod, err = parseSpanField(lblQuiet, f.valueOf(lblQuiet)); err != nil {
			return nil, nil, err
		}
		paths = append(paths, "quiet_period")
	}
	if changed(lblOpenMost) {
		if next.MaxOpenTime, err = parseSpanField(lblOpenMost, f.valueOf(lblOpenMost)); err != nil {
			return nil, nil, err
		}
		paths = append(paths, "max_open_time")
	}
	if changed(lblFileMost) {
		if next.MaxFileBytes, err = sizeField(lblFileMost, f.valueOf(lblFileMost)); err != nil {
			return nil, nil, err
		}
		paths = append(paths, "max_file_bytes")
	}
	switch {
	case rc.GetDimse() != nil:
		dm := &v1.DimseReceiver{}
		next.Type = &v1.Receiver_Dimse{Dimse: dm}
		if changed(lblAET) {
			if f.valueOf(lblAET) == "" {
				return nil, nil, fault.New(fault.Invalid, "the AE title is required")
			}
			dm.AeTitle, paths = f.valueOf(lblAET), append(paths, "dimse.ae_title")
		}
		if changed(lblPort) {
			port, err := parsePort(f.valueOf(lblPort))
			if err != nil {
				return nil, nil, err
			}
			dm.Port, paths = port, append(paths, "dimse.port")
		}
		anyNow := f.valueOf(lblWho) == whoChoices[1]
		switch {
		case anyNow && changed(lblWho):
			dm.Callers, paths = &v1.DimseReceiver_AnyCaller{AnyCaller: true}, append(paths, "dimse.any_caller")
		case !anyNow && (changed(lblWho) || changed(lblCallers)):
			dm.Callers = &v1.DimseReceiver_AllowedCallers{AllowedCallers: parseCallers(f.valueOf(lblCallers))}
			paths = append(paths, "dimse.allowed_callers")
		}
		paths = unknownChange(f, changed, dm, paths)
		q, differs, err := qrChange(f, changed, rc.GetDimse().GetQueryRetrieve())
		if err != nil {
			return nil, nil, err
		}
		if differs {
			dm.QueryRetrieve, paths = q, append(paths, "dimse.query_retrieve")
		}
		w, differs, err := wlChange(f, changed, rc.GetDimse().GetWorklist())
		if err != nil {
			return nil, nil, err
		}
		if differs {
			dm.Worklist, paths = w, append(paths, "dimse.worklist")
		}
		s, differs, err := commitChange(f, changed, rc.GetDimse().GetCommitment())
		if err != nil {
			return nil, nil, err
		}
		if differs {
			dm.Commitment, paths = s, append(paths, "dimse.commitment")
		}
	case rc.GetStow() != nil:
		if changed(lblKeys) {
			next.Type, paths = &v1.Receiver_Stow{Stow: &v1.StowReceiver{KeyIds: commaList(f.valueOf(lblKeys))}}, append(paths, "stow.key_ids")
		}
	}
	return next, paths, nil
}

// getReceiver reads one receiver again, for its screen after a change.
func getReceiver(c *ctx, owner int, tenant, name string) tea.Cmd {
	cl := c.client
	return c.call(owner, func(ctx context.Context) tea.Msg {
		res, err := client.Call(ctx, cl, "receiver show", func(ctx context.Context) (*v1.GetReceiverResponse, error) {
			return cl.Receivers.GetReceiver(ctx, &v1.GetReceiverRequest{Tenant: tenant, Name: name})
		})
		return answer(res, err, func(r *v1.GetReceiverResponse) tea.Msg { return detailMsg{ref: r.GetReceiver()} })
	})
}

// newDeleteReceiver asks for the receiver's name to be typed, then stops it
// and removes its configuration; its receptions stay. Opened with only the
// name it cannot say what uses the receiver: newDeleteReceiverFlow reads that
// first.
func newDeleteReceiver(c *ctx, tenant, name string, pop int) screen {
	return deleteReceiverForm(c, tenant, name, pop, nil, nil)
}

// newDeleteReceiverFlow reads the tenant's nodes, then opens the form that
// removes a receiver, saying what stops with it: its listener or service.
func newDeleteReceiverFlow(c *ctx, tenant string, rc *v1.Receiver, pop int) tea.Cmd {
	name := rc.GetName()
	return withChoices(c, tenant, "Delete receiver "+clean(name), receiverDeleteCommand(tenant, name), choiceWant{receivers: true},
		func(c *ctx, set choiceSet) screen {
			var stops []string
			now := rc
			for _, r := range set.receiverList {
				if r.GetName() == name {
					now = r
				}
			}
			if d := now.GetDimse(); d != nil {
				stops = append(stops, "its DICOM listener on port "+itoa(int64(d.GetPort()))+" (AE title "+clean(d.GetAeTitle())+")")
			}
			if now.GetStow() != nil {
				stops = append(stops, "its DICOMweb service")
			}
			return deleteReceiverForm(c, tenant, name, pop, stops, now)
		})
}

// receiverUndoWords say how a removed receiver is made again: the command that
// adds it with the values it has now, and what that command does not carry
// back (a naming rule of its own, forwarding, a block's service, TLS files),
// which is set again on its screen. A receiver of a type the command cannot
// add again is said to be gone for good, with what is lost. nil, a receiver
// not read, says how to read it first.
func receiverUndoWords(tenant string, rc *v1.Receiver) string {
	if rc == nil {
		return "add it again with the same values: read them on its screen first, then nopacs receiver create " + shellArg(tenant) + " NAME with them."
	}
	var lost []string
	if rc.GetNaming() != nil && rc.GetNaming().GetPreset() == "" {
		lost = append(lost, "its naming rule")
	}
	if len(rc.GetForwardTo()) > 0 {
		lost = append(lost, "where it forwards")
	}
	if dm := rc.GetDimse(); dm != nil {
		if dm.GetQueryRetrieve() != nil || dm.GetWorklist() != nil || dm.GetCommitment() != nil {
			lost = append(lost, "its Query/Retrieve, worklist and commitment services")
		}
		if dm.GetTls() != nil {
			lost = append(lost, "its TLS files")
		}
	}
	if rc.GetJob() != nil {
		return "cannot be undone here: a receiver of the type jobs is made by the server's own setup, not by nopacs receiver create."
	}
	kind := kindDimse
	switch {
	case rc.GetStow() != nil:
		kind = kindStow
	case rc.GetImporter() != nil:
		kind = kindImport
	}
	words := "add it again with the same values: " + receiverCommand(tenant, rc.GetName(), kind, rc, false) + "."
	if len(lost) > 0 {
		words += " That command does not carry back " + strings.Join(lost, ", ") + "; set them again on its screen."
	}
	return words
}

// receiverDeleteCommand is the command that removes a receiver.
func receiverDeleteCommand(tenant, name string) string {
	return "nopacs receiver delete " + shellArg(tenant) + " " + shellArg(name) + " --yes"
}

// deleteReceiverForm is the confirmation: what removing does and, when read,
// what stops with the receiver (nil: not read).
func deleteReceiverForm(c *ctx, tenant, name string, pop int, stops []string, now *v1.Receiver) screen {
	intro := []string{
		"This stops the receiver, after the stores in flight finish, and removes its configuration. Its receptions stay, and those in progress go on to their end.",
		"Its name stays held while a reception or a quarantined file names it, so a name in a record always means one receiver.",
	}
	if len(stops) > 0 {
		intro = append(intro, "Stops with it: "+strings.Join(stops, "; ")+".")
	}
	if now != nil && now.GetEnabled() {
		intro = append(intro, "It is switched on now, so nothing more is received through it once it is removed.")
	}
	intro = append(intro, "Undo: "+receiverUndoWords(tenant, now))
	f := formScreen{
		base:     base{c.newID()},
		heading:  "Delete receiver " + clean(name),
		intro:    intro,
		fields:   []formField{{label: "Type the name", hint: name}},
		want:     name,
		confirms: true,
		verb:     "remove",
		pop:      pop,
		refusal:  true,
		cmd:      receiverDeleteCommand(tenant, name),
		topic:    topicReceivers,
	}
	cl := c.client
	f.submit = func(c *ctx, f formScreen) (tea.Cmd, error) {
		return c.call(f.id, func(ctx context.Context) tea.Msg {
			res, err := client.Call(ctx, cl, "receiver delete", func(ctx context.Context) (*v1.DeleteReceiverResponse, error) {
				return cl.Receivers.DeleteReceiver(ctx, &v1.DeleteReceiverRequest{Tenant: tenant, Name: name})
			})
			return answer(res, err, func(*v1.DeleteReceiverResponse) tea.Msg {
				return actionDoneMsg{note: "receiver " + clean(name) + " stopped and removed; its receptions stay; undo: " + receiverUndoWords(tenant, now)}
			})
		}), nil
	}
	return f
}
