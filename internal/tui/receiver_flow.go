// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/deid/profile"
	"github.com/amrshadid/nopacs/internal/fault"
)

// This file is the flow that adds and changes a receiver: its fields by type,
// the checks the server makes of it without listening (the port bound for a
// moment, the TLS files, the profile version loaded) before anything is saved,
// the profile tried on a sample file of this machine, and, once it is saved,
// what the sender must set to reach it. The steps are the trial flow's.

// receiverFlow is what the flow of one receiver shares: the tenant's choices
// read when it opened, the receiver changed (nil for an add), the block of a
// receiver a short change touches, and the receiver as the server saved it,
// which the panel after an add reads.
type receiverFlow struct {
	tenant string
	set    choiceSet
	rc     *v1.Receiver
	block  *receiverBlock
	// name and kind are an add's, when its first step chose them.
	name string
	kind receiverKind
	// start is the change form as it was filled, which what changed is
	// compared with.
	start formScreen
	saved *v1.Receiver
	// public is the installation's server.public-url read when the receiver
	// was added, empty when unset or not readable.
	public string
}

// addReceiverChoices are what the add flow reads before it opens.
func addReceiverChoices(c *ctx) choiceWant {
	return choiceWant{storages: true, profiles: true, asReceived: !c.acc.maskedKey(), importRoots: true, tenantKeys: true, namingPresets: true, ports: true}
}

// newAddReceiverFlow opens the flow that adds a receiver of any type, the
// type its first field.
func newAddReceiverFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Add a receiver to "+clean(tenant), receiverCommand(tenant, "NAME", kindDimse, nil, true), addReceiverChoices(c),
		func(c *ctx, set choiceSet) screen {
			rf := &receiverFlow{tenant: tenant, set: set}
			return openTrial(c, rf.spec(true))
		})
}

// changeChoices are what the change flow reads before it opens: the same
// lists as an add, the senders, and the receivers, one of which is the
// receiver as it is now.
func changeChoices(c *ctx, rc *v1.Receiver) choiceWant {
	return choiceWant{storages: true, profiles: true, asReceived: !c.acc.maskedKey(), senders: true, dimseSenders: rc.GetDimse() != nil || rc.GetType() == nil,
		tenantKeys: rc.GetStow() != nil, receivers: true, ports: rc.GetDimse() != nil}
}

// freshReceiver is the receiver named rc as the server holds it now, from the
// receivers read; rc itself when it is not among them.
func freshReceiver(set choiceSet, rc *v1.Receiver) *v1.Receiver {
	for _, r := range set.receiverList {
		if r.GetName() == rc.GetName() {
			return r
		}
	}
	return rc
}

// newEditReceiverFlow reads the receiver as it is now, with its etag, and the
// tenant's choices, then opens the flow that changes it.
func newEditReceiverFlow(c *ctx, tenant string, rc *v1.Receiver) tea.Cmd {
	return withChoices(c, tenant, "Change receiver "+clean(rc.GetName()), "nopacs receiver update "+shellArg(tenant)+" "+shellArg(rc.GetName())+" --test-only", changeChoices(c, rc),
		func(c *ctx, set choiceSet) screen {
			now := freshReceiver(set, rc)
			rf := &receiverFlow{tenant: tenant, set: set, rc: now}
			rf.start = formScreen{fields: rf.editFields(c)}
			return openTrial(c, rf.spec(false))
		})
}

// newBlockFlow reads the tenant's DICOM senders, which a C-MOVE and a
// commitment's report go to, and the receiver as it is now, then opens the
// flow that changes one block of it.
func newBlockFlow(c *ctx, tenant string, rc *v1.Receiver, b receiverBlock) tea.Cmd {
	heading := "Change " + blockWords[b].name + " of " + clean(rc.GetName())
	want := choiceWant{dimseSenders: b != blockWorklist, receivers: true}
	return withChoices(c, tenant, heading, blockCommand(tenant, rc, b), want, func(c *ctx, set choiceSet) screen {
		now := freshReceiver(set, rc)
		rf := &receiverFlow{tenant: tenant, set: set, rc: now, block: &b}
		rf.start = formScreen{fields: rf.blockFields(c)}
		return openTrial(c, rf.spec(false))
	})
}

// kindOf is the type of receiver a first-field word names.
func kindOf(word string) receiverKind {
	for i, w := range receiverTypeWords {
		if w == word {
			return receiverKind(i)
		}
	}
	return kindDimse
}

// addFields are the fields of a new receiver of a type: its name, where it
// archives, what it does to what arrives, what its type needs, and a sample
// file to try the profile on. It is added switched on.
func (rf *receiverFlow) addFields(name string, kind receiverKind) []formField {
	set := rf.set
	fields := []formField{
		{label: lblName, hint: "1 to 63 lowercase letters, digits and hyphens, starting with a letter, such as scanner-1", kind: kindName, in: field{}.set(name)},
		storageField(set, ""),
		deidField(rf.tenant, set, ""),
	}
	if nf, ok := namingPresetField(set); ok {
		fields = append(fields, nf)
	}
	switch kind {
	case kindDimse:
		fields = append(fields,
			formField{label: lblAET, hint: "up to 16 characters, such as NOPACS", kind: kindAE},
			portField(rf.tenant, set.ports, nil),
			formField{label: lblWho, choices: whoChoices},
			formField{label: lblCallers, hint: "AE titles, address ranges such as 10.20.0.0/24, or TITLE@RANGE, separated by commas"})
	case kindStow:
		fields = append(fields, stowKeysField(set, nil, "key ids separated by commas, from the keys screen; never a whole key"))
	case kindImport:
		fields = append(fields,
			choiceOr(lblRoot, set.importRoots, 0, "the name of a root allotted to the tenant"),
			formField{label: lblLayout, choices: layoutChoices, hint: "plain: every DICOM file under the root; pattern: labels read from the path; dicomdir: the root holds a DICOM file-set, and only the files its DICOMDIR names are read"},
			formField{label: lblPattern, hint: "pattern only: a regular expression with named parts, such as ^(?P<study>[^/]+)/.+$"},
			formField{label: lblDepth, hint: "pattern only: how many folders from the root make a unit, 1 to 16"})
	}
	return append(fields, defaceField(v1.DefaceMode_DEFACE_MODE_UNSPECIFIED), sampleField(), formField{label: lblEnabled, choices: []string{"no", "yes"}, sel: 1, hint: "yes: it listens as soon as it is added"})
}

// givenWords are the two choices of the switch for given labels, holding
// first.
var givenWords = []string{"held", "accepted"}

// givenField is the switch for the files of a study prepared in advance.
func givenField(accepts bool) formField {
	sel := 0
	if accepts {
		sel = 1
	}
	return formField{label: lblGiven, choices: givenWords, sel: sel,
		hint: "accepted: a prepared study's files take its labels"}
}

// givenOffHint says why the switch shows held after a move from as received.
const givenOffHint = "moving to a profile turns it off; pick accepted to keep it"

// givenOnDeid shows what saving will do to given labels when De-identify
// changes: a move from as received to a profile turns them off on the server
// unless the same change names them, so the switch shows held until the person
// picks accepted again. Moving back shows what the receiver holds.
func (rf *receiverFlow) givenOnDeid(f formScreen) formScreen {
	i := f.index(lblGiven)
	if i < 0 || rf.rc == nil || !rf.rc.GetAcceptGivenLabels() || rf.rc.GetAsReceived() == nil {
		return f
	}
	word := f.valueOf(lblDeid)
	moved := word != "" && word != asReceivedChoice
	if moved == (f.fields[i].hint == givenOffHint) {
		return f
	}
	f.fields = slices.Clone(f.fields)
	f.fields[i] = givenField(!moved)
	if moved {
		f.fields[i].hint = givenOffHint
	}
	return f
}

// sampleField is the optional file the profile version is tried on in the
// test: a DICOM file on this machine, read here and sent to the server, which
// shows the verdict and never a value.
func sampleField() formField {
	return formField{label: lblSample, hint: "optional: a DICOM file on this machine to try the profile version on; the test says whether it would be archived or held"}
}

// editFields are the fields that change a receiver, each starting at what the
// receiver holds; only the fields changed are sent.
func (rf *receiverFlow) editFields(c *ctx) []formField {
	set, rc := rf.set, rf.rc
	enabled := 0
	if rc.GetEnabled() {
		enabled = 1
	}
	fields := []formField{
		{label: lblEnabled, choices: []string{"no", "yes"}, sel: enabled},
		storageField(set, rc.GetStorage()),
		deidField(rf.tenant, set, deidWord(rc)),
	}
	// Forcing past a profile trial is a person's: a masked key points a
	// receiver only at a version a person's trial passed. The reason stands
	// beside the profile it forces. Where what arrives is sent on is a
	// person's choice too, which the server refuses a masked key.
	person := !c.acc.maskedKey()
	if person {
		fields = append(fields, formField{label: lblForceWhy, hint: "only to point it at a profile version not tried on it, or whose trial held files; audited"})
	}
	fields = append(fields, sampleField())
	if person {
		fields = append(fields, givenField(rc.GetAcceptGivenLabels()), forwardField(set.senders, rc.GetForwardTo()), defaceField(rc.GetDeface()))
	}
	switch {
	case rc.GetDimse() != nil:
		dm := rc.GetDimse()
		who := 0
		if dm.GetAnyCaller() {
			who = 1
		}
		fields = append(fields,
			withKind(kindAE, filled(lblAET, "up to 16 characters", dm.GetAeTitle())),
			portField(rf.tenant, set.ports, dm),
			formField{label: lblWho, choices: whoChoices, sel: who},
			filled(lblCallers, "AE titles, address ranges or TITLE@RANGE, separated by commas", callersText(dm.GetAllowedCallers())))
		// Taking what the server does not know at a receiver that archives
		// as received lets in what it refused: the server refuses a masked
		// key that, so it is not offered one.
		if person || rc.GetAsReceived() == nil {
			fields = append(fields, unknownFields(dm)...)
		}
	case rc.GetStow() != nil:
		fields = append(fields, stowKeysField(set, rc.GetStow().GetKeyIds(), "key ids separated by commas; empty: nobody may store"))
	}
	size := ""
	if n := rc.GetMaxFileBytes(); n > 0 {
		size = settings.FormatSize(n)
	}
	return append(fields,
		withKind(kindDuration, filled(lblQuiet, "how long with no new file before a study counts as arrived, 5s to 1h", spanText(rc.GetQuietPeriod()))),
		withKind(kindDuration, filled(lblOpenMost, "the longest a study stays open while files keep coming, 1m to 24h, not under the quiet period", spanText(rc.GetMaxOpenTime()))),
		withKind(kindSize, filled(lblFileMost, "the largest file it takes, 1KiB to 256GiB; a larger one is refused", size)))
}

// blockFields are the fields of one block of the receiver (Query/Retrieve,
// worklist, commitment), filled from what it holds.
func (rf *receiverFlow) blockFields(c *ctx) []formField {
	dm := rf.rc.GetDimse()
	switch *rf.block {
	case blockQR:
		return qrFields(c, rf.set, dm.GetQueryRetrieve())
	case blockWorklist:
		return wlFields(dm.GetWorklist())
	}
	return commitFields(rf.set, dm.GetCommitment())
}

// spec is the trial spec of the flow: an add (askType gives it the type as its
// first field), the change of a receiver, or the change of one of its blocks.
func (rf *receiverFlow) spec(askType bool) trialSpec {
	s := trialSpec{
		heading: "Add a receiver to " + clean(rf.tenant), noun: "receiver", topic: topicReceivers,
		purpose:   "A receiver is how data comes in: a DICOM listener, an upload endpoint or an import. It takes data only from the senders you list.",
		fieldsFor: rf.fieldsFor, changed: rf.givenOnDeid, cmdOf: rf.command, test: rf.test, save: rf.save, land: rf.land, after: rf.after,
	}
	switch {
	case rf.block != nil:
		s.heading, s.change, s.etag = "Change "+blockWords[*rf.block].name+" of "+clean(rf.rc.GetName()), true, rf.rc.GetEtag()
	case rf.rc != nil:
		s.heading, s.change, s.etag = "Change receiver "+clean(rf.rc.GetName()), true, rf.rc.GetEtag()
	case askType:
		s.types = receiverTypeWords
		if pc := rf.set.ports; pc.read && len(pc.free) == 0 && len(sharedPorts(pc, nil)) == 0 {
			s.intro = []string{"DICOM receivers: " + noFreePortWords(rf.tenant, pc) + "."}
		}
	default:
		s.heading, s.typ = "Add "+receiverKindWords[rf.kind]+" "+clean(rf.name), receiverTypeWords[rf.kind]
	}
	if s.change {
		s.reread = func(c *ctx) tea.Cmd { return rf.reread(c) }
		s.undo = func(ref string) string {
			return "nopacs receiver update " + shellArg(rf.tenant) + " " + shellArg(ref) + " with the values it had"
		}
	} else {
		s.undo = func(ref string) string { return "nopacs receiver delete " + shellArg(rf.tenant) + " " + shellArg(ref) }
	}
	return s
}

// reread opens the flow again on the receiver as it is now.
func (rf *receiverFlow) reread(c *ctx) tea.Cmd {
	if rf.block != nil {
		return newBlockFlow(c, rf.tenant, rf.rc, *rf.block)
	}
	return newEditReceiverFlow(c, rf.tenant, rf.rc)
}

// fieldsFor makes the fields of a type, keeping what typed so far still
// applies; a change has the one set of fields.
func (rf *receiverFlow) fieldsFor(c *ctx, typ string, prev map[string]string) []formField {
	switch {
	case rf.block != nil:
		return rf.blockFields(c)
	case rf.rc != nil:
		return rf.editFields(c)
	}
	name := rf.name
	if v, ok := prev[lblName]; ok {
		name = v
	}
	kind := kindOf(typ)
	if typ == "" {
		kind = rf.kind
	}
	fields := rf.addFields(name, kind)
	// Accepting given labels is a person's decision, which the server refuses
	// a masked key.
	if !c.acc.maskedKey() {
		at := slices.IndexFunc(fields, func(f formField) bool { return f.label == lblDeface })
		fields = slices.Insert(fields, at, givenField(false))
	}
	return withValues(fields, prev)
}

// receiverFlags writes the receiver the form describes as the flags of the
// command line, never a secret.
func receiverFlags(rc *v1.Receiver) []string {
	var w []string
	if rc.GetStorage() != "" {
		w = append(w, "--storage", shellArg(rc.GetStorage()))
	}
	if d := deidWord(rc); d == asReceivedChoice {
		w = append(w, "--as-received")
	} else if d != "" {
		w = append(w, "--profile", shellArg(d))
	}
	if dm := rc.GetDimse(); dm != nil {
		w = append(w, "--aet", shellArg(dm.GetAeTitle()))
		if dm.GetPort() != 0 {
			w = append(w, "--port", itoa(int64(dm.GetPort())))
		}
		w = append(w, callerFlags(dm)...)
	}
	for _, k := range rc.GetStow().GetKeyIds() {
		w = append(w, "--allow-key", shellArg(k))
	}
	if im := rc.GetImporter(); im != nil {
		w = append(w, "--root", shellArg(im.GetRoot()), "--layout", strings.ToLower(strings.TrimPrefix(im.GetLayout().String(), "IMPORT_LAYOUT_")))
		if im.GetPathPattern() != "" {
			w = append(w, "--pattern", shellWord(im.GetPathPattern()), "--unit-depth", itoa(int64(im.GetUnitDepth())))
		}
	}
	if p := rc.GetNaming().GetPreset(); p != "" {
		w = append(w, "--naming-preset", shellArg(p))
	}
	if len(identifyingLabels(rc, rc.GetNaming())) > 0 {
		w = append(w, "--allow-identifying-labels")
	}
	w = append(w, defaceFlags(rc.GetDeface())...)
	if rc.GetAcceptGivenLabels() {
		w = append(w, "--accept-given-labels")
	}
	if rc.GetEnabled() {
		w = append(w, "--enabled")
	}
	return w
}

// callerFlags are the flags that list who may send to a DICOM receiver.
func callerFlags(dm *v1.DimseReceiver) []string {
	if dm.GetAnyCaller() {
		return []string{"--any-caller"}
	}
	var w []string
	for _, r := range dm.GetAllowedCallers().GetRules() {
		switch {
		case r.GetCallingAeTitle() != "" && r.GetAddressRange() != "":
			w = append(w, "--allow-aet-from", shellArg(r.GetCallingAeTitle()+"@"+r.GetAddressRange()))
		case r.GetAddressRange() != "":
			w = append(w, "--allow-from", shellArg(r.GetAddressRange()))
		default:
			w = append(w, "--allow-aet", shellArg(r.GetCallingAeTitle()))
		}
	}
	return w
}

// receiverCommand is the command that adds the receiver the values describe:
// as far as they are filled, with --test-only while testing.
func receiverCommand(tenant, name string, kind receiverKind, rc *v1.Receiver, testOnly bool) string {
	words := []string{"nopacs receiver create", shellArg(tenant), shellArg(name)}
	switch kind {
	case kindStow:
		words = append(words, "--type stow")
	case kindImport:
		words = append(words, "--type import")
	}
	if rc != nil {
		words = append(words, receiverFlags(rc)...)
	}
	if testOnly {
		words = append(words, "--test-only")
	}
	return strings.Join(words, " ")
}

// command is the command the flow's values stand for.
func (rf *receiverFlow) command(v trialValues, testOnly bool) string {
	switch {
	case rf.block != nil:
		return blockCommand(rf.tenant, rf.rc, *rf.block) + testOnlyWord(testOnly)
	case rf.rc != nil:
		var flags []string
		if next, paths, err := receiverChanges(v.form, rf.start, rf.rc); err == nil {
			flags = changeFlags(paths, next)
		}
		cmd := "nopacs receiver update " + shellArg(rf.tenant) + " " + shellArg(rf.rc.GetName())
		if len(flags) > 0 {
			cmd += " " + strings.Join(flags, " ")
		}
		if why := v.get(lblForceWhy); why != "" {
			cmd += " --force --force-reason " + shellWord(why)
		}
		if testOnly {
			return cmd + " --test-only"
		}
		if rf.rc.GetEtag() != "" {
			cmd += " --if-match " + rf.rc.GetEtag()
		}
		return cmd
	}
	kind := kindOf(v.typ)
	if v.typ == "" {
		kind = rf.kind
	}
	name := orWords(v.get(lblName), "NAME")
	rc, err := receiverFromAddForm(v.form, name, kind)
	if err != nil {
		rc = nil
	}
	return receiverCommand(rf.tenant, name, kind, rc, testOnly)
}

// testOnlyWord is the flag of a test.
func testOnlyWord(testOnly bool) string {
	if testOnly {
		return " --test-only"
	}
	return ""
}

// changeFlags are the flags of the command line for the paths a change names.
func changeFlags(paths []string, next *v1.Receiver) []string {
	var w []string
	dm := next.GetDimse()
	for _, p := range paths {
		switch p {
		case "enabled":
			w = append(w, "--enabled="+strconv.FormatBool(next.GetEnabled()))
		case "storage":
			w = append(w, "--storage", shellArg(next.GetStorage()))
		case "deidentification":
			if next.GetAsReceived() != nil {
				w = append(w, "--as-received")
			} else {
				w = append(w, "--profile", shellArg(deidWord(next)))
			}
		case "accept_given_labels":
			w = append(w, "--accept-given-labels="+strconv.FormatBool(next.GetAcceptGivenLabels()))
		case "forward_to":
			for _, f := range next.GetForwardTo() {
				w = append(w, "--forward-to", shellArg(f))
			}
		case "deface":
			w = append(w, "--deface", defaceChoices[next.GetDeface()])
		case "quiet_period":
			w = append(w, "--quiet-period", spanText(next.GetQuietPeriod()))
		case "max_open_time":
			w = append(w, "--max-open-time", spanText(next.GetMaxOpenTime()))
		case "max_file_bytes":
			w = append(w, "--max-file-size", settings.FormatSize(next.GetMaxFileBytes()))
		case "dimse.ae_title":
			w = append(w, "--aet", shellArg(dm.GetAeTitle()))
		case "dimse.port":
			w = append(w, "--port", itoa(int64(dm.GetPort())))
		case "dimse.allowed_callers", "dimse.any_caller":
			w = append(w, callerFlags(dm)...)
		case "dimse.accept_unknown_classes":
			w = append(w, "--accept-unknown-classes="+strconv.FormatBool(dm.GetAcceptUnknownClasses()))
		case "dimse.accept_unknown_syntaxes":
			w = append(w, "--accept-unknown-syntaxes="+strconv.FormatBool(dm.GetAcceptUnknownSyntaxes()))
		case "stow.key_ids":
			for _, k := range next.GetStow().GetKeyIds() {
				w = append(w, "--allow-key", shellArg(k))
			}
		}
	}
	return w
}

// test makes the add or the change with validate_only and answers the steps of
// the checks, the callers and the sample as warnings and a step; nothing is
// saved. The server's own refusal (a name taken, a storage that is not the
// tenant's) is the form's, beside what was typed.
func (rf *receiverFlow) test(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error) {
	var checks *v1.ReceiverChecks
	var warnings, identifying []string
	var rc *v1.Receiver
	if rf.rc == nil {
		kind := kindOf(v.typ)
		if v.typ == "" {
			kind = rf.kind
		}
		in, err := receiverFromAddForm(v.form, v.get(lblName), kind)
		if err != nil {
			return trialResult{}, err
		}
		// Asked with the word that keeps such labels: the step below fails on
		// them, so saving asks the person first.
		identifying = identifyingLabels(in, in.GetNaming())
		res, err := client.Call(ctx, cl, "receiver create", func(ctx context.Context) (*v1.CreateReceiverResponse, error) {
			return cl.Receivers.CreateReceiver(ctx, &v1.CreateReceiverRequest{Tenant: rf.tenant, Receiver: in, ValidateOnly: true,
				AllowIdentifyingLabels: len(identifying) > 0})
		})
		if err != nil {
			return trialResult{}, err
		}
		checks, rc = res.GetChecks(), res.GetReceiver()
		warnings = addWarnings(in)
	} else {
		next, paths, err := receiverChanges(v.form, rf.start, rf.rc)
		if err != nil {
			return trialResult{}, err
		}
		if len(paths) == 0 {
			return trialResult{}, fault.New(fault.Invalid, "nothing changed: change a field, or esc to leave it as it is")
		}
		why := v.get(lblForceWhy)
		res, err := client.Call(ctx, cl, "receiver update", func(ctx context.Context) (*v1.UpdateReceiverResponse, error) {
			return cl.Receivers.UpdateReceiver(ctx, &v1.UpdateReceiverRequest{Tenant: rf.tenant, Receiver: next, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
				Force: why != "", ForceReason: why, ValidateOnly: true})
		})
		if err != nil {
			return trialResult{}, wrapTrialRefusal(err, v)
		}
		checks, rc = res.GetChecks(), res.GetReceiver()
		warnings = changeWarnings(paths, rf.rc, next)
		if rf.block != nil && *rf.block == blockCommitment && containsWord(paths, "dimse.commitment") {
			if w := commitWarning(next.GetDimse().GetCommitment(), rf.set.senderAETs); w != "" {
				warnings = append(warnings, w)
			}
		}
	}
	out := receiverSteps(checks, rc)
	if len(identifying) > 0 {
		out.steps = append(out.steps, identifyingStep(identifying))
	}
	out.warnings = append(out.warnings, warnings...)
	if path := v.get(lblSample); path != "" {
		out.steps = append(out.steps, rf.sampleStep(ctx, cl, v.get(lblDeid), path))
	}
	return out, nil
}

// wrapTrialRefusal leads a refusal of a profile change that names a trial with
// where the trial is made.
func wrapTrialRefusal(err error, v trialValues) error {
	if v.get(lblDeid) == "" {
		return err
	}
	if msg := refusalLine(err); pointsToTrial(msg) != msg {
		return fault.New(fault.KindOf(err), pointsToTrial(msg))
	}
	return err
}

// The words of the checks a receiver is given before it is saved.
var receiverStepWords = map[v1.ReceiverCheckStep]struct{ name, passed string }{
	v1.ReceiverCheckStep_RECEIVER_CHECK_STEP_PORT:    {"port", "the port can be bound on the server's address"},
	v1.ReceiverCheckStep_RECEIVER_CHECK_STEP_TLS:     {"TLS files", "the certificate and key match and are valid now"},
	v1.ReceiverCheckStep_RECEIVER_CHECK_STEP_PROFILE: {"profile version", "loaded and able to de-identify the receiver's files"},
}

// receiverSteps are the server's checks of a receiver as the steps panel
// draws them, the port the server would choose said in the port's phrase.
func receiverSteps(checks *v1.ReceiverChecks, rc *v1.Receiver) trialResult {
	var out trialResult
	for _, ch := range checks.GetResults() {
		w := receiverStepWords[ch.GetStep()]
		step := trialStep{name: orWords(w.name, "check")}
		switch ch.GetOutcome() {
		case v1.ReceiverCheckOutcome_RECEIVER_CHECK_OUTCOME_PASSED:
			step.outcome, step.phrase = stepPassed, orWords(ch.GetDetail(), w.passed)
			if ch.GetStep() == v1.ReceiverCheckStep_RECEIVER_CHECK_STEP_PORT && rc.GetDimse().GetPort() != 0 {
				step.phrase = "port " + itoa(int64(rc.GetDimse().GetPort())) + " can be bound on the server's address"
			}
		case v1.ReceiverCheckOutcome_RECEIVER_CHECK_OUTCOME_FAILED:
			step.outcome, step.phrase = stepFailed, orWords(ch.GetDetail(), "failed")
		default:
			step.outcome, step.phrase = stepSkipped, orWords(ch.GetDetail(), "does not apply to this receiver")
		}
		out.steps = append(out.steps, step)
	}
	return out
}

// addWarnings say what the receiver being added will and will not do, which
// the checks do not: who may send, whether it listens, what it archives as.
func addWarnings(rc *v1.Receiver) []string {
	var w []string
	switch {
	case rc.GetDimse() != nil:
		w = append(w, callerWarning(rc.GetDimse()))
	case rc.GetStow() != nil && len(rc.GetStow().GetKeyIds()) == 0:
		w = append(w, "no key is listed: nobody may store until one is")
	case rc.GetStow() != nil:
		w = append(w, "keys that may store: "+strings.Join(rc.GetStow().GetKeyIds(), ", "))
	}
	if !rc.GetEnabled() && rc.GetImporter() == nil {
		w = append(w, "it is added switched off: nothing listens until it is switched on")
	}
	if rc.GetAsReceived() != nil {
		w = append(w, "it archives what arrives as received, without de-identification")
	}
	return w
}

// callerWarning says who may send to a DICOM receiver.
func callerWarning(dm *v1.DimseReceiver) string {
	switch {
	case dm.GetAnyCaller():
		return "open to every caller that reaches the port"
	case len(dm.GetAllowedCallers().GetRules()) == 0:
		return "no caller is listed: nobody may send until one is"
	}
	return "callers allowed: " + callersText(dm.GetAllowedCallers()) + "; nobody else may send"
}

// changeWarnings say what a change does that the checks do not: a change of
// the port, the AE title or the callers restarts the listener.
func changeWarnings(paths []string, was, next *v1.Receiver) []string {
	var w []string
	for _, p := range paths {
		switch p {
		case "dimse.port", "dimse.ae_title", "dimse.allowed_callers", "dimse.any_caller", "dimse.accept_unknown_classes", "dimse.accept_unknown_syntaxes":
			w = append(w, "the listener restarts after the stores in flight finish; a sender using the old port or AE title is refused after")
			if dm := next.GetDimse(); dm != nil && (p == "dimse.allowed_callers" || p == "dimse.any_caller") {
				w = append(w, callerWarning(dm))
			}
			return w
		}
	}
	return w
}

// sampleStep tries the profile version on a file of this machine: the file is
// read here and sent to the server, which de-identifies it in memory and says
// whether the receiver would archive it or hold it, and why; nothing is stored.
func (rf *receiverFlow) sampleStep(ctx context.Context, cl *client.Client, deid, path string) trialStep {
	step := trialStep{name: "sample file"}
	ref, err := profile.ParseRef(deid)
	if err != nil || ref.Version == 0 {
		step.outcome, step.phrase = stepSkipped, "pick a profile version to try it on"
		return step
	}
	file, err := readTrialFile(path)
	if err != nil {
		step.outcome, step.phrase = stepFailed, refusalLine(err)
		return step
	}
	res, err := client.Call(ctx, cl, "profile try", func(ctx context.Context) (*v1.TryProfileResponse, error) {
		return cl.Profiles.TryProfile(ctx, &v1.TryProfileRequest{Tenant: rf.tenant, Profile: trialProfileOf(ref), Files: []*v1.TrialFile{file}})
	})
	if err != nil {
		step.outcome, step.phrase = stepFailed, refusalLine(err)
		return step
	}
	r := res.GetResults()[0:min(1, len(res.GetResults()))]
	switch {
	case len(r) == 0:
		step.outcome, step.phrase = stepFailed, "the server returned no verdict"
	case r[0].GetVerdict() == v1.TrialVerdict_TRIAL_VERDICT_PASSED:
		step.outcome, step.phrase = stepPassed, fmt.Sprintf("the file would be archived; %s decides %d elements", clean(ref.String()), len(r[0].GetElements()))
	default:
		step.outcome, step.phrase = stepFailed, "the file would be held: "+clean(r[0].GetReason()+"/"+r[0].GetCause())
	}
	return step
}

// save makes the add (with the flow's idempotency key) or the change (with the
// etag it was read with), and keeps the receiver as saved for the panel after.
func (rf *receiverFlow) save(ctx context.Context, cl *client.Client, v trialValues, etag, idemKey string) (string, error) {
	if rf.rc == nil {
		kind := kindOf(v.typ)
		if v.typ == "" {
			kind = rf.kind
		}
		in, err := receiverFromAddForm(v.form, v.get(lblName), kind)
		if err != nil {
			return "", err
		}
		res, err := client.Call(ctx, cl, "receiver create", func(ctx context.Context) (*v1.CreateReceiverResponse, error) {
			return cl.Receivers.CreateReceiver(ctx, &v1.CreateReceiverRequest{Tenant: rf.tenant, Receiver: in, IdempotencyKey: idemKey,
				AllowIdentifyingLabels: len(identifyingLabels(in, in.GetNaming())) > 0})
		})
		if err != nil {
			return "", err
		}
		rf.saved = res.GetReceiver()
		rf.public = readPublicURL(ctx, cl, rf.tenant)
		return rf.saved.GetName(), nil
	}
	next, paths, err := receiverChanges(v.form, rf.start, rf.rc)
	if err != nil {
		return "", err
	}
	why := v.get(lblForceWhy)
	res, err := client.Call(ctx, cl, "receiver update", func(ctx context.Context) (*v1.UpdateReceiverResponse, error) {
		return cl.Receivers.UpdateReceiver(ctx, &v1.UpdateReceiverRequest{Tenant: rf.tenant, Receiver: next, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths},
			Force: why != "", ForceReason: why, Etag: etag})
	})
	if err != nil {
		return "", wrapTrialRefusal(err, v)
	}
	rf.saved = res.GetReceiver()
	return rf.rc.GetName(), nil
}

// land opens the screen of the receiver saved.
func (rf *receiverFlow) land(c *ctx, _ string) tea.Cmd {
	s, cmd := newReceiverDetail(c, rf.tenant, rf.saved)
	s, cmd = fetched(s, cmd)
	return push(s, cmd)
}

// after is what the person reads before the receiver's screen opens: what the
// sender must set to reach the receiver just added.
func (rf *receiverFlow) after(c *ctx, _ string) []string {
	if rf.rc != nil || rf.saved == nil {
		return nil
	}
	return senderMustSet(rf.saved, serverHost(c.where, rf.public))
}

// senderMustSet is what the other side of a receiver must be given: for a DICOM
// receiver its AE title, port and host, and who it admits; for a DICOMweb one
// the service and its keys.
func senderMustSet(rc *v1.Receiver, host string) []string {
	lines := []string{"What the sender must set to reach receiver " + clean(rc.GetName()) + ":", ""}
	switch {
	case rc.GetDimse() != nil:
		dm := rc.GetDimse()
		lines = append(lines,
			"Called AE title: "+clean(dm.GetAeTitle())+"  (the title the sender calls)",
			"Port: "+itoa(int64(dm.GetPort())),
			"Host: "+host,
			callerWarning(dm)+".")
		if !rc.GetEnabled() {
			lines = append(lines, "", "It is switched off: switch it on before anyone sends.")
		}
		lines = append(lines, "", "Check it from the sender's side with a DICOM echo (C-ECHO) to this AE title and port.")
	case rc.GetStow() != nil:
		lines = append(lines, "Service: the tenant's DICOMweb STOW-RS endpoint, on the server at "+host,
			"Keys that may store: "+orWords(strings.Join(rc.GetStow().GetKeyIds(), ", "), "none listed: nobody may store yet"))
	default:
		lines = append(lines, "An import receiver listens for nothing: files are read from its root when an import job is started.")
	}
	return lines
}
