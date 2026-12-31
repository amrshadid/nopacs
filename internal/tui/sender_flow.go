// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"google.golang.org/protobuf/types/known/fieldmaskpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/fault"
	tenantrules "github.com/amrshadid/nopacs/internal/tenant"
)

// This file is the flow that adds and changes a sender: a DICOM peer reached
// by C-STORE or a DICOMweb service reached by STOW-RS. The server connects to
// the peer without saving anything (a DICOM echo, or a search of one study)
// and the steps of that test are shown before the sender is saved. The flow
// itself is the trial flow's.

// The two types of sender, as the first field's words.
const (
	senderDimse = "DICOM peer"
	senderStow  = "DICOMweb"
)

// senderTypeWords are the types a person adds, in the first field.
var senderTypeWords = []string{senderDimse, senderStow}

// defaultCallingAET is the AE title offered as ours when the tenant has no
// DICOM receiver whose title the peer may already know.
const defaultCallingAET = "NOPACS"

// senderFlow is what the flow of one sender shares: the tenant's choices, the
// sender changed (nil for an add), the form a change started from, and the
// sender as the server saved it.
type senderFlow struct {
	tenant string
	set    choiceSet
	sd     *v1.Sender
	start  formScreen
	saved  *v1.Sender
}

// senderChoices are what the flow reads before it opens: the tenant's
// receivers (the AE title this server may call with is the first one's) and
// its senders, one of which is the sender as it is now, and its nodes, whose
// AE titles are offered beside the senders' for the peer's own.
var senderChoices = choiceWant{receivers: true, senders: true, nodes: true}

// newAddSenderFlow opens the flow that adds a sender of either type.
func newAddSenderFlow(c *ctx, tenant string) tea.Cmd {
	return withChoices(c, tenant, "Add a sender to "+clean(tenant), senderCreateCommand(tenant, "NAME", senderDimse, nil, true), senderChoices,
		func(c *ctx, set choiceSet) screen {
			sf := &senderFlow{tenant: tenant, set: set}
			return openTrial(c, sf.spec())
		})
}

// newEditSenderFlow reads the sender as it is now, with its etag, then opens
// the flow that changes it: a person who opened the change from a stale row
// still changes what is there now.
func newEditSenderFlow(c *ctx, tenant, name string) tea.Cmd {
	return withChoices(c, tenant, "Change sender "+clean(name), senderUpdateCommand(tenant, name, nil, "", true), senderChoices,
		func(c *ctx, set choiceSet) screen {
			for _, s := range set.senderList {
				if s.GetName() == name {
					sf := &senderFlow{tenant: tenant, set: set, sd: s}
					sf.start = formScreen{fields: senderEditFields(s, set)}
					return openTrial(c, sf.spec())
				}
			}
			return noticeScreen{base: base{c.newID()}, heading: "Change sender " + clean(name),
				lines: []string{"The tenant has no sender with this name now: it was removed."}}
		})
}

// ourAET is the AE title offered as the one this server calls with: the first
// DICOM receiver's, which a peer that already sends here may know.
func (sf *senderFlow) ourAET() string {
	if len(sf.set.dimseReceivers) > 0 {
		return sf.set.dimseReceivers[0].aet
	}
	return defaultCallingAET
}

// addFields are the fields of a new sender of a type: its name, where it is,
// how it is reached securely, and whether it sends as soon as it is added.
func (sf *senderFlow) addFields(typ string) []formField {
	fs := []formField{{label: lblName, hint: "1 to 63 lowercase letters, digits and hyphens, such as pacs1"}}
	if typ == senderStow {
		fs = append(fs, stowFields(0, "", "", "", "", "")...)
	} else {
		fs = append(fs,
			formField{label: lblSHost, hint: "the peer's name or address"},
			formField{label: lblPort, hint: "the peer's port, such as 104"},
			aePicker(lblSCalled, "the peer's AE title; offered: the titles of the tenant's other senders and nodes", peerAETItems(sf.set), ""),
			aePicker(lblSCalling, "the title this server calls with, which the peer commonly admits by; offered: a receiver's", receiverAETItems(sf.set), sf.ourAET()))
	}
	fs = append(fs, transcodeFields(typ == senderStow, v1.Transcode_TRANSCODE_LOSSLESS, nil)...)
	fs = append(fs, tlsFields(nil, "peer")...)
	return append(fs, formField{label: lblEnabled, choices: []string{"no", "yes"}, hint: "yes: its queued jobs start sending as soon as it is added"})
}

// spec is the trial spec of the flow: an add, or the change of a sender.
func (sf *senderFlow) spec() trialSpec {
	s := trialSpec{
		heading: "Add a sender to " + clean(sf.tenant), noun: "sender", topic: topicSenders,
		purpose: "A sender is a place this tenant sends studies to: a DICOM peer or a DICOMweb server.",
		intro:   []string{"The test connects from the server to the peer: a DICOM echo (C-ECHO), or for DICOMweb a search of one study. It waits as long as the connect wait and the answer wait allow (30 seconds and 5 minutes unless set) before a step fails; esc stops it."},
		fieldsFor: func(_ *ctx, typ string, prev map[string]string) []formField {
			if sf.sd != nil {
				return senderEditFields(sf.sd, sf.set)
			}
			return withValues(sf.addFields(typ), prev)
		},
		cmdOf: sf.command, test: sf.test, save: sf.save, land: sf.land, after: sf.after,
	}
	if sf.sd != nil {
		s.heading, s.change, s.etag = "Change sender "+clean(sf.sd.GetName()), true, sf.sd.GetEtag()
		s.reread = func(c *ctx) tea.Cmd { return newEditSenderFlow(c, sf.tenant, sf.sd.GetName()) }
		s.undo = func(ref string) string {
			return "nopacs sender update " + clean(sf.tenant) + " " + clean(ref) + " with the values it had"
		}
		return s
	}
	s.types = senderTypeWords
	s.undo = func(ref string) string { return "nopacs sender delete " + clean(sf.tenant) + " " + clean(ref) }
	return s
}

// senderFlagOf is the flag of the command line for each field of a sender's
// form.
//
//nolint:gosec // flag names, not credentials
var senderFlagOf = map[string]string{
	lblSHost: "--host", lblPort: "--port", lblSCalled: "--called-aet", lblSCalling: "--calling-aet",
	lblSURL: "--url", lblSAuth: "--authentication", lblSUser: "--username", lblSHeader: "--header-name",
	lblSPerReq: "--max-instances-per-request", lblSMaxReq: "--max-request-size",
	lblSAssoc: "--max-associations", lblSRate: "--max-bytes-per-second", lblSConnect: "--connect-timeout", lblSAnswer: "--response-timeout",
	lblSTLSCA: "--tls-ca-file", lblSTLSCert: "--tls-certificate-file", lblSTLSKey: "--tls-private-key-file", lblSTLSName: "--tls-server-name",
	lblSFile: "--credential-file", lblSCred: "--credential-file", lblEnabled: "--enabled",
	lblSTranscode: "--transcode", lblSSyntaxes: "--accepted-syntaxes",
}

// flagWords writes a form's values as the flags of the command line, by the
// flags map: with add every value given, with a change only the labels that
// changed. A credential is never written: the command names a file for it.
func flagWords(v trialValues, flags map[string]string, add bool) []string {
	var out []string
	cred := false
	for i, fld := range v.form.fields {
		flag, ok := flags[fld.label]
		if !ok || (!add && !slices.Contains(v.changed, fld.label)) {
			continue
		}
		val := v.form.value(i)
		switch fld.label {
		case lblSCred, lblSFile:
			switch {
			case val == "" || cred:
			case fld.label == lblSFile:
				out, cred = append(out, flag, flagArg(val)), true
			default:
				out, cred = append(out, flag, "FILE"), true
			}
			continue
		case lblEnabled:
			switch {
			case add && val == "yes":
				out = append(out, flag)
			case !add:
				out = append(out, flag+"="+map[string]string{"yes": "true", "no": "false"}[val])
			}
			continue
		case lblNWindows:
			for one := range strings.SplitSeq(val, ";") {
				if one = strings.TrimSpace(one); one != "" {
					out = append(out, flag, flagArg(one))
				}
			}
			if val == "" && !add {
				out = append(out, "--no-pull-windows")
			}
			continue
		case lblNZone, lblNStudies:
			// Emptied, each goes back to its default, which the command
			// line asks for in so many words.
			if val == "" && !add {
				out = append(out, flag, map[string]string{lblNZone: `""`, lblNStudies: "0"}[fld.label])
			}
		}
		if val == "" || (add && len(fld.choices) > 0 && !fld.multi && fld.pick == nil && fld.sel == 0 && fld.label != lblSAuth) {
			continue
		}
		if fld.label == lblNModel {
			val = strings.ReplaceAll(val, " ", "-")
		}
		out = append(out, flag, flagArg(val))
	}
	if !add && v.get(lblSTLS) == "off" && slices.Contains(v.changed, lblSTLS) {
		out = append(out, "--no-tls")
	}
	return out
}

// flagArg is a value as one word of a command: quoted when it has a space.
func flagArg(val string) string {
	val = clean(val)
	if strings.ContainsAny(val, " \t'\"") {
		return strconv.Quote(val)
	}
	return val
}

// senderCreateCommand is the command that adds the sender a form describes:
// as far as it is filled, with --test-only while testing.
func senderCreateCommand(tenant, name, typ string, v *trialValues, testOnly bool) string {
	words := []string{"nopacs sender create", clean(tenant), clean(name)}
	if typ == senderStow {
		words = append(words, "--type stow")
	} else {
		words = append(words, "--type dimse")
	}
	if v != nil {
		words = append(words, flagWords(*v, senderFlagOf, true)...)
	}
	if testOnly {
		words = append(words, "--test-only")
	}
	return strings.Join(words, " ")
}

// senderUpdateCommand is the command that changes a sender: the flags of what
// changed, --test-only while testing and the etag it was read with after.
func senderUpdateCommand(tenant, name string, v *trialValues, etag string, testOnly bool) string {
	words := []string{"nopacs sender update", clean(tenant), clean(name)}
	if v != nil {
		words = append(words, flagWords(*v, senderFlagOf, false)...)
	}
	switch {
	case testOnly:
		words = append(words, "--test-only")
	case etag != "":
		words = append(words, "--if-match", etag)
	}
	return strings.Join(words, " ")
}

// command is the command the flow's values stand for.
func (sf *senderFlow) command(v trialValues, testOnly bool) string {
	if sf.sd != nil {
		return senderUpdateCommand(sf.tenant, sf.sd.GetName(), &v, sf.sd.GetEtag(), testOnly)
	}
	return senderCreateCommand(sf.tenant, orWords(v.get(lblName), "NAME"), v.typ, &v, testOnly)
}

// fromAdd is the sender a new-sender form describes, and where a DICOMweb
// sender's credential comes from. A TLS field counts as given when it holds a
// value, so TLS on without a file is refused here with what is missing.
func (sf *senderFlow) fromAdd(v trialValues) (sd *v1.Sender, credFile, typed string, err error) {
	name := v.get(lblName)
	if name == "" {
		return nil, "", "", fault.New(fault.Invalid, "give the sender a name")
	}
	sd = &v1.Sender{Name: name, Enabled: v.get(lblEnabled) == "yes"}
	f := v.form
	given := func(label string) bool {
		return f.valueOf(label) != "" || (label == lblSTLS && f.valueOf(label) == "on")
	}
	prefix := "dimse"
	var setTLS func(*v1.SenderTls)
	if v.typ == senderStow {
		st, err := stowFromForm(f)
		if err != nil {
			return nil, "", "", err
		}
		sd.Type, credFile, typed, prefix = &v1.Sender_Stow{Stow: st}, f.valueOf(lblSFile), f.valueOf(lblSCred), "stow"
		setTLS = func(t *v1.SenderTls) { st.Tls = t }
	} else {
		port, err := parsePort(f.valueOf(lblPort))
		if err != nil {
			return nil, "", "", err
		}
		if f.valueOf(lblSHost) == "" || f.valueOf(lblSCalled) == "" || f.valueOf(lblSCalling) == "" {
			return nil, "", "", fault.New(fault.Invalid, "the host and both AE titles are required")
		}
		d := &v1.DimseSender{Host: f.valueOf(lblSHost), Port: port, CalledAeTitle: f.valueOf(lblSCalled), CallingAeTitle: f.valueOf(lblSCalling)}
		sd.Type = &v1.Sender_Dimse{Dimse: d}
		setTLS = func(t *v1.SenderTls) { d.Tls = t }
	}
	if _, err := tlsEdit(f, given, prefix, setTLS); err != nil {
		return nil, "", "", err
	}
	mode := transcodeModes[f.fields[f.index(lblSTranscode)].sel]
	if st := sd.GetStow(); st != nil {
		st.Transcode = mode
		if st.AcceptedSyntaxes = commaList(f.valueOf(lblSSyntaxes)); len(st.AcceptedSyntaxes) > tenantrules.MaxAcceptedSyntaxes {
			return nil, "", "", fault.New(fault.Invalid, "a sender names at most 32 transfer syntaxes")
		}
	} else {
		sd.GetDimse().Transcode = mode
	}
	return sd, credFile, typed, nil
}

// request is the sender to send, the update-mask paths of a change (nil for
// an add), with a DICOMweb sender's credential read from its file or field
// now, when the call is made.
func (sf *senderFlow) request(v trialValues) (*v1.Sender, []string, error) {
	if sf.sd == nil {
		sd, file, typed, err := sf.fromAdd(v)
		if err != nil {
			return nil, nil, err
		}
		if st := sd.GetStow(); st != nil {
			if st.Credential, err = readStowCredential(file, typed); err != nil {
				return nil, nil, err
			}
		}
		return sd, nil, nil
	}
	next, paths, file, typed, err := senderChanges(v.form, sf.start, sf.sd)
	if err != nil {
		return nil, nil, err
	}
	if len(paths) == 0 {
		return nil, nil, fault.New(fault.Invalid, "nothing changed: change a value, or esc")
	}
	if next.GetStow() != nil && slices.Contains(paths, "stow.credential") {
		if next.GetStow().Credential, err = readStowCredential(file, typed); err != nil {
			return nil, nil, err
		}
	}
	return next, paths, nil
}

// test makes the add or the change with validate_only and answers the steps of
// the server's test of the peer; nothing is saved. A destination the
// installation refuses is the server's refusal, shown on the form beside what
// was typed, and not a failed step.
func (sf *senderFlow) test(ctx context.Context, cl *client.Client, v trialValues) (trialResult, error) {
	sd, paths, err := sf.request(v)
	if err != nil {
		return trialResult{}, err
	}
	var test *v1.TestSenderResponse
	if sf.sd == nil {
		res, err := client.Call(ctx, cl, "sender create", func(ctx context.Context) (*v1.CreateSenderResponse, error) {
			return cl.Senders.CreateSender(ctx, &v1.CreateSenderRequest{Tenant: sf.tenant, Sender: sd, ValidateOnly: true})
		})
		if err != nil {
			return trialResult{}, err
		}
		test = res.GetTest()
	} else {
		res, err := client.Call(ctx, cl, "sender update", func(ctx context.Context) (*v1.UpdateSenderResponse, error) {
			return cl.Senders.UpdateSender(ctx, &v1.UpdateSenderRequest{Tenant: sf.tenant, Sender: sd, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, ValidateOnly: true})
		})
		if err != nil {
			return trialResult{}, err
		}
		test = res.GetTest()
	}
	return senderSteps(test, sd.GetDimse() != nil || sf.sd.GetDimse() != nil), nil
}

// senderStepWords say what each step of a sender's test did, for a step that
// passed; a DICOM peer's request step is a C-ECHO.
func senderStepWords(step v1.SenderTestStep, dimse bool) string {
	switch step {
	case v1.SenderTestStep_SENDER_TEST_STEP_RESOLVE:
		return "the host resolves to an address the installation allows"
	case v1.SenderTestStep_SENDER_TEST_STEP_CONNECT:
		return "the connection opened"
	case v1.SenderTestStep_SENDER_TEST_STEP_TLS:
		return "the TLS handshake passed"
	case v1.SenderTestStep_SENDER_TEST_STEP_ASSOCIATE:
		return "the peer accepted the association"
	case v1.SenderTestStep_SENDER_TEST_STEP_REQUEST:
		if dimse {
			return "the peer answered the C-ECHO"
		}
		return "the peer answered the request"
	case v1.SenderTestStep_SENDER_TEST_STEP_RELEASE:
		return "the association ended cleanly"
	}
	return "passed"
}

// senderSteps is the server's test of a sender as the steps panel draws it:
// each step with how it ended, the fault of a failed one in the server's
// words, the peer's answer and the time it took.
func senderSteps(res *v1.TestSenderResponse, dimse bool) trialResult {
	var out trialResult
	for _, r := range res.GetResults() {
		step := trialStep{name: output.SenderTestStep(r.GetStep()), took: r.GetDuration().AsDuration()}
		switch r.GetOutcome() {
		case v1.SenderTestOutcome_SENDER_TEST_OUTCOME_PASSED:
			step.outcome, step.phrase = stepPassed, senderStepWords(r.GetStep(), dimse)
			if r.GetDetail() != "" {
				step.phrase += " (" + r.GetDetail() + ")"
			}
		case v1.SenderTestOutcome_SENDER_TEST_OUTCOME_FAILED:
			step.outcome, step.phrase = stepFailed, "failed"
			if f := r.GetFault(); f != v1.SenderFault_SENDER_FAULT_UNSPECIFIED {
				step.phrase += ": " + output.SenderFault(f)
			}
			if r.GetDetail() != "" {
				step.phrase += ", " + r.GetDetail()
			}
		default:
			step.outcome, step.phrase = stepSkipped, "not reached"
		}
		out.steps = append(out.steps, step)
	}
	return out
}

// save makes the add (with the flow's idempotency key) or the change (with the
// etag it was read with), and keeps the sender as saved.
func (sf *senderFlow) save(ctx context.Context, cl *client.Client, v trialValues, etag, idemKey string) (string, error) {
	sd, paths, err := sf.request(v)
	if err != nil {
		return "", err
	}
	if sf.sd == nil {
		res, err := client.Call(ctx, cl, "sender create", func(ctx context.Context) (*v1.CreateSenderResponse, error) {
			return cl.Senders.CreateSender(ctx, &v1.CreateSenderRequest{Tenant: sf.tenant, Sender: sd, IdempotencyKey: idemKey})
		})
		if err != nil {
			return "", err
		}
		sf.saved = res.GetSender()
		return sf.saved.GetName(), nil
	}
	res, err := client.Call(ctx, cl, "sender update", func(ctx context.Context) (*v1.UpdateSenderResponse, error) {
		return cl.Senders.UpdateSender(ctx, &v1.UpdateSenderRequest{Tenant: sf.tenant, Sender: sd, UpdateMask: &fieldmaskpb.FieldMask{Paths: paths}, Etag: etag})
	})
	if err != nil {
		return "", err
	}
	sf.saved = res.GetSender()
	return sf.sd.GetName(), nil
}

// land opens the screen of the sender saved.
func (sf *senderFlow) land(c *ctx, _ string) tea.Cmd {
	return push(newSenderDetail(c, sf.tenant, sf.saved), nil)
}

// after is what the person reads before the sender's screen opens: what the
// peer must accept, and that it was added switched off or on.
func (sf *senderFlow) after(_ *ctx, _ string) []string {
	if sf.sd != nil || sf.saved == nil {
		return nil
	}
	s := sf.saved
	lines := []string{"What the peer must allow so sender " + clean(s.GetName()) + " can send to it:", ""}
	switch {
	case s.GetDimse() != nil:
		d := s.GetDimse()
		lines = append(lines,
			"Accept associations from AE title "+clean(d.GetCallingAeTitle())+", the title this server calls with, and store what it sends.",
			"This server connects to "+clean(d.GetHost())+":"+itoa(int64(d.GetPort()))+" and calls the peer by AE title "+clean(d.GetCalledAeTitle())+".")
	case s.GetStow() != nil:
		lines = append(lines, "Accept STOW-RS requests at "+output.PeerURL(s.GetStow().GetUrl(), s.GetStow().GetUrlWithheld())+" signed in as "+
			strings.ToLower(strings.TrimPrefix(s.GetStow().GetAuthentication().String(), "STOW_AUTHENTICATION_"))+".")
	}
	if s.GetEnabled() {
		return append(lines, "", "It is switched on: its queued jobs start sending now.")
	}
	return append(lines, "", "It is added switched off: choose switch on or off on it to switch it on, and t to test the connection again.")
}
