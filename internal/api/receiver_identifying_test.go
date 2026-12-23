// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestIdentifyingLabelsAreAPersonsChoice guards a naming rule that puts a
// value identifying a person into the labels of a receiver that archives as
// received: labels are never withheld, so such a rule is refused, at add
// and at change, with a reason that names the placeholders and their hashed
// form and holds no value of a file; with allow_identifying_labels it is
// set, and its audit entry names what was let through. A rule of harmless
// or hashed placeholders needs no such word, a receiver that de-identifies
// is refused any plain placeholder as before, and a rule already stored is
// not refused when another field changes.
func TestIdentifyingLabelsAreAPersonsChoice(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "plain" archives as received, "deid" runs alpha
	identifying := &v1.NamingRule{Patient: "sub-{PatientID}", Study: "{#StudyInstanceUID}", Series: "{SeriesNumber}_{Modality}"}
	harmless := &v1.NamingRule{Patient: "sub-{#PatientID}", Study: "{#StudyInstanceUID}", Series: "{SeriesNumber}_{Modality}"}
	add := func(name string, port int32, n *v1.NamingRule, allow bool) func(clients) outcome {
		return func(c clients) outcome {
			r := dimseReceiver(name, "main", port)
			r.Naming = n
			return call(c.receivers.CreateReceiver, &v1.CreateReceiverRequest{Tenant: "lab1", Receiver: r, AllowIdentifyingLabels: allow})
		}
	}
	set := func(name string, n *v1.NamingRule, allow bool) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: &v1.Receiver{Name: name, Naming: n},
				UpdateMask: mask("naming"), AllowIdentifyingLabels: allow})
		}
	}
	noValue := func(t *testing.T, o outcome) {
		if strings.Contains(o.message(), "sub-") {
			t.Errorf("the refusal holds the template's text: %q", o.message())
		}
	}
	f.run(t, []tcase{
		{name: "added without the word", as: f.lab1Admin, call: add("named", 11122, identifying, false), code: connect.CodeFailedPrecondition,
			msg: "{#PatientID}", audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}, check: noValue},
		{name: "added with the word", as: f.lab1Admin, call: add("named", 11122, identifying, true),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "named", details: map[string]string{"identifying_labels": "PatientID"}}},
		{name: "harmless placeholders need no word", as: f.lab1Admin, call: add("hashed", 11123, harmless, false)},
		{name: "changed without the word", as: f.lab1Admin, call: set("plain", identifying, false), code: connect.CodeFailedPrecondition,
			msg: "{#PatientID}", audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}},
		{name: "changed with the word", as: f.lab1Admin, call: set("plain", identifying, true),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: "plain", details: map[string]string{"identifying_labels": "PatientID"}}},
		{name: "a stored rule stays", as: f.lab1Admin, call: func(c clients) outcome {
			return call(c.receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: &v1.Receiver{Name: "plain", QuietPeriod: seconds(90)},
				UpdateMask: mask("quiet_period")})
		}},
		{name: "a receiver that de-identifies takes no plain value", as: f.lab1Admin, call: set("deid", identifying, true),
			code: connect.CodeFailedPrecondition, msg: "de-identifies makes its labels from hashed values only"},
		{name: "nor a harmless one", as: f.lab1Admin, call: set("deid", harmless, false), code: connect.CodeFailedPrecondition, msg: "SeriesNumber"},
	})
	got := mustCall[*v1.GetReceiverResponse](t, "read the receiver", call(f.as(f.lab1Admin).receivers.GetReceiver,
		&v1.GetReceiverRequest{Tenant: "lab1", Name: "plain"}))
	if p := got.GetReceiver().GetNaming().GetPatient(); p != "sub-{PatientID}" {
		t.Errorf("the rule stored is %q", p)
	}
}

// TestUnknownClassesAndSyntaxesRoundTrip guards the two choices of a DIMSE
// receiver that take what the server does not know: off when a receiver is
// added without them, set at add and each by its own path at change, read
// back, and cleared; and a masked key may not turn either on at a receiver
// that archives as received, which would let in what was refused, but may
// turn it off.
func TestUnknownClassesAndSyntaxesRoundTrip(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t)
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	read := func(name string) *v1.DimseReceiver {
		return mustCall[*v1.GetReceiverResponse](t, "read "+name, call(f.as(f.lab1Admin).receivers.GetReceiver,
			&v1.GetReceiverRequest{Tenant: "lab1", Name: name})).GetReceiver().GetDimse()
	}
	if d := read("plain"); d.GetAcceptUnknownClasses() || d.GetAcceptUnknownSyntaxes() {
		t.Fatalf("a receiver added without them takes unknown classes %v, syntaxes %v", d.GetAcceptUnknownClasses(), d.GetAcceptUnknownSyntaxes())
	}
	r := dimseReceiver("both", "main", 11122)
	r.GetDimse().AcceptUnknownClasses, r.GetDimse().AcceptUnknownSyntaxes = true, true
	added := mustCall[*v1.CreateReceiverResponse](t, "add both", createReceiver("lab1", r)(f.as(f.lab1Admin))).GetReceiver().GetDimse()
	if !added.GetAcceptUnknownClasses() || !added.GetAcceptUnknownSyntaxes() {
		t.Errorf("the receiver added answers unknown classes %v, syntaxes %v", added.GetAcceptUnknownClasses(), added.GetAcceptUnknownSyntaxes())
	}
	change := func(as caller, name, path string, on bool) outcome {
		d := &v1.DimseReceiver{AcceptUnknownClasses: on, AcceptUnknownSyntaxes: on}
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: name, Type: &v1.Receiver_Dimse{Dimse: d}}, UpdateMask: mask(path)})
	}
	for _, c := range []struct {
		path             string
		classes, syntaxs bool
	}{{"dimse.accept_unknown_classes", true, false}, {"dimse.accept_unknown_syntaxes", true, true}} {
		if o := change(masked, "plain", c.path, true); connect.CodeOf(o.err) != connect.CodePermissionDenied {
			t.Errorf("a masked key turned %s on at a receiver that archives as received: %v", c.path, o.err)
		}
		if o := change(f.lab1Admin, "plain", c.path, true); o.err != nil {
			t.Fatalf("%s on: %v", c.path, o.err)
		}
		if d := read("plain"); d.GetAcceptUnknownClasses() != c.classes || d.GetAcceptUnknownSyntaxes() != c.syntaxs {
			t.Errorf("after %s on: classes %v, syntaxes %v", c.path, d.GetAcceptUnknownClasses(), d.GetAcceptUnknownSyntaxes())
		}
	}
	if o := change(masked, "plain", "dimse.accept_unknown_classes", false); o.err != nil {
		t.Errorf("a masked key turned unknown classes off: %v", o.err)
	}
	if o := change(f.lab1Admin, "plain", "dimse.accept_unknown_syntaxes", false); o.err != nil {
		t.Fatal(o.err)
	}
	if d := read("plain"); d.GetAcceptUnknownClasses() || d.GetAcceptUnknownSyntaxes() {
		t.Errorf("after both off: classes %v, syntaxes %v", d.GetAcceptUnknownClasses(), d.GetAcceptUnknownSyntaxes())
	}
	if o := change(masked, "deid", "dimse.accept_unknown_classes", true); o.err != nil {
		t.Errorf("a masked key turned unknown classes on at a receiver that de-identifies: %v", o.err)
	}
}

// TestRuleSetLabelsAreJudgedAsTheReceivers guards the other way into a
// receiver's labels: an archive rule's own naming rule labels the studies
// it chooses, so a rule set is judged as a change of the receiver's rule
// is. At a receiver that archives as received, a rule set whose archive
// rule puts a value identifying a person into labels is refused at
// creation and at activation unless allow_identifying_labels says a person
// meant it, the audit entry then naming the placeholders; a masked key is
// refused any plain placeholder in an archive rule at such a receiver, as
// in the receiver's own rule; at a receiver that de-identifies every key
// gets the same refusal of a plain placeholder, a masked one's included.
func TestRuleSetLabelsAreJudgedAsTheReceivers(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "plain" archives as received, "deid" runs alpha
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleAdmin))
	plain := &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "all", Storage: "main",
		Naming: &v1.NamingRule{Patient: "sub-{PatientID}", Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}}}}
	harmless := &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "all", Storage: "main",
		Naming: &v1.NamingRule{Patient: "sub-{#PatientID}", Study: "stu-{#StudyInstanceUID}", Series: "{Modality}"}}}}
	create := func(rs *v1.RuleSet, activate, allow bool) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.routes.CreateRuleSet, &v1.CreateRuleSetRequest{Tenant: "lab1", Receiver: "plain", RuleSet: rs, Activate: activate, AllowIdentifyingLabels: allow})
		}
	}
	activate := func(version int32, allow bool) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.routes.ActivateRuleSet, &v1.ActivateRuleSetRequest{Tenant: "lab1", Receiver: "plain", Version: version, AllowIdentifyingLabels: allow})
		}
	}
	atDeid := func(rs *v1.RuleSet) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.routes.CreateRuleSet, &v1.CreateRuleSetRequest{Tenant: "lab1", Receiver: "deid", RuleSet: rs, Activate: true, AllowIdentifyingLabels: true})
		}
	}
	const deidPlain = "rule set: archive rule all: a receiver that de-identifies makes its labels from hashed values only"
	f.run(t, []tcase{
		{name: "made and run without the word", as: f.lab1Admin, call: create(plain, true, false), code: connect.CodeFailedPrecondition,
			msg: "archive rule all", audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}},
		{name: "made without the word", as: f.lab1Admin, call: create(plain, false, false), code: connect.CodeFailedPrecondition, msg: "{#PatientID}"},
		{name: "a masked key", as: masked, call: create(harmless, true, true), code: connect.CodePermissionDenied},
		{name: "made with the word", as: f.lab1Admin, call: create(plain, false, true),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"identifying_labels": "all: PatientID"}}},
		{name: "run without the word", as: f.lab1Admin, call: activate(1, false), code: connect.CodeFailedPrecondition, msg: "{#PatientID}"},
		{name: "run by a masked key", as: masked, call: activate(1, true), code: connect.CodePermissionDenied},
		{name: "run with the word", as: f.lab1Admin, call: activate(1, true),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"identifying_labels": "all: PatientID"}}},
		{name: "harmless placeholders need no word", as: f.lab1Admin, call: create(harmless, true, false)},
		// At a receiver that de-identifies every key is refused a plain
		// placeholder alike, as the receiver's own rule is: a masked key's
		// answer says no more than an admin's.
		{name: "plain at the de-identifying receiver", as: f.lab1Admin, call: atDeid(plain), code: connect.CodeFailedPrecondition, msg: deidPlain},
		{name: "plain at the de-identifying receiver by a masked key", as: masked, call: atDeid(plain), code: connect.CodeFailedPrecondition, msg: deidPlain},
	})
}

// TestNamingPreviewRefusesWhatSavingRefuses guards the test of a naming rule:
// a rule that puts a value identifying a person into the labels of a receiver
// that archives as received is refused by the preview with the words saving
// uses, so a preview never passes a rule the save refuses; a hashed rule
// passes, a receiver that de-identifies is judged by its own check, and the
// receiver's stored rule, tested with none given, is not refused.
func TestNamingPreviewRefusesWhatSavingRefuses(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "plain" archives as received, "deid" runs alpha
	sample := &v1.NamingSample{Values: map[string]string{"PatientID": "P1", "StudyInstanceUID": "1.2.3", "SeriesNumber": "4", "Modality": "MR"}}
	preview := func(receiver string, n *v1.NamingRule) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.TestNaming, &v1.TestNamingRequest{Tenant: "lab1", Receiver: receiver, Naming: n, Samples: []*v1.NamingSample{sample}})
		}
	}
	allowed := func(receiver string, n *v1.NamingRule) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.receivers.TestNaming, &v1.TestNamingRequest{Tenant: "lab1", Receiver: receiver, Naming: n, Samples: []*v1.NamingSample{sample},
				AllowIdentifyingLabels: true})
		}
	}
	identifying := &v1.NamingRule{Patient: "sub-{PatientID}", Study: "{#StudyInstanceUID}", Series: "{SeriesNumber}_{Modality}"}
	harmless := &v1.NamingRule{Patient: "sub-{#PatientID}", Study: "{#StudyInstanceUID}", Series: "{SeriesNumber}_{Modality}"}
	f.run(t, []tcase{
		{name: "an identifying rule", as: f.lab1Admin, call: preview("plain", identifying), code: connect.CodeFailedPrecondition,
			msg: "puts {PatientID} into labels as received", audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed}},
		{name: "the refusal names the hashed form", as: f.lab1Admin, call: preview("plain", identifying), code: connect.CodeFailedPrecondition, msg: "{#PatientID}"},
		{name: "an identifying rule with the allowance saving takes", as: f.lab1Admin, call: allowed("plain", identifying), check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.TestNamingResponse).GetResults()
			if len(r) != 1 || r[0].GetPatientLabel() != "sub-P1" || r[0].GetFault() != "" {
				t.Errorf("the preview with the allowance answered %v, want the label sub-P1", r)
			}
		}},
		{name: "the allowance at a receiver that de-identifies", as: f.lab1Admin, call: allowed("deid", identifying), code: connect.CodeFailedPrecondition, msg: "de-identifies"},
		{name: "a hashed rule", as: f.lab1Admin, call: preview("plain", harmless)},
		{name: "the stored rule", as: f.lab1Admin, call: preview("plain", nil)},
		{name: "a receiver that de-identifies", as: f.lab1Admin, call: preview("deid", identifying), code: connect.CodeFailedPrecondition, msg: "de-identifies"},
	})
}
