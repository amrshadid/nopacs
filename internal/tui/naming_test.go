// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// openNaming opens the naming screen of the lab's receiver from its screen.
func openNaming(r *rig) {
	r.t.Helper()
	r.key("1", "enter", "N", "enter")
	r.expect("Receiver scanner1")
	r.key("n")
	r.expect("Naming of scanner1")
}

// startFromPreset takes a ready-made rule on the naming screen.
func startFromPreset(r *rig, name string) {
	r.t.Helper()
	r.key("p")
	r.expect("start from a ready-made rule")
	r.pick(lblPreset, name)
	r.submitPicker()
}

// clearTemplate empties the template field of a naming form and leaves the
// cursor in it.
func clearTemplate(r *rig) {
	r.t.Helper()
	r.focus(lblTemplate)
	r.key("ctrl+u")
}

// addPlaceholder picks a placeholder, filter or attribute from the list of
// the template form by typing what narrows it.
func addPlaceholder(r *rig, narrow string) {
	r.t.Helper()
	r.focus(lblAddTo)
	r.key("enter")
	r.typeText(narrow)
	r.key("enter")
}

// TestNamingFormBuildsARuleFromAPresetToASavedChange guards the whole way of
// the naming screen at three sizes: the receiver's rule is tried at once on a
// sample made from what it reads, a ready-made rule is picked and its labels
// shown, a template is built by picking placeholders and tried on the
// server, the change is tested without saving and then saved with the
// receiver's etag, and each request carries what was built.
func TestNamingFormBuildsARuleFromAPresetToASavedChange(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addEtaggedScanner)
		openNaming(r)
		r.expect("$ nopacs receiver update lab1 scanner1 --naming-patient")
		r.expectWhole("the default rule", "pat-{#PatientIdentity}", "stu-{#StudyInstanceUID}", "Sample 1", `PatientID="PID0001"`,
			"patient pat-<hash>  study stu-<hash>  series ser-<hash>", "not changed: this is the rule the receiver has now")
		if r.calls("TestNaming") != 1 || r.calls("ListNamingPresets") != 1 {
			t.Fatalf("opening asked TestNaming %d and ListNamingPresets %d times, want once each", r.calls("TestNaming"), r.calls("ListNamingPresets"))
		}

		r.key("p")
		r.expect("Pick one to see what it gives and its rule here")
		r.pick(lblPreset, "subject-visit-comments")
		r.expect("patient {subject:clean}", "extract PatientComments")
		r.submitPicker()
		r.expectWhole("the ready-made rule subject-visit-comments", "Extractor 1", "PatientComments", "changed here, not saved",
			`PatientComments="SUBJECT1^VISIT1"`, "patient SUBJECT1  study SUBJECT1_VISIT1  series T1_MPRAGE_1")

		r.key("2")
		r.expect("Naming: study label", "{Keyword} an attribute's value", "{@visit:2}")
		clearTemplate(r)
		addPlaceholder(r, "{subject")
		addPlaceholder(r, ":clean")
		addPlaceholder(r, "visit:2")
		if got := r.formOnTop().valueOf(lblTemplate); got != "{subject:clean}{@visit:2}" {
			t.Fatalf("picking placeholders built %q, want {subject:clean}{@visit:2}", got)
		}
		r.expect("$ nopacs receiver update lab1 scanner1 --naming-patient")
		r.submit()
		r.expectWhole("{subject:clean}{@visit:2}", "study SUBJECT101")
		var tested v1.TestNamingRequest
		lastRequest(t, r, "TestNaming", &tested)
		if tested.GetNaming().GetStudy() != "{subject:clean}{@visit:2}" || tested.GetReceiver() != "scanner1" || tested.GetShowValues() {
			t.Errorf("the test sent %v", &tested)
		}

		// The ready-made rule reads PatientComments, an attribute that names a
		// person, into the labels of a receiver that archives as received: the
		// test says so, and saving asks first and sends the choice.
		r.key("s")
		r.expect("The step labels failed; nothing is saved.", "the rule names new patients, studies and series only",
			"PatientComments", "{#PatientID}")
		r.refuse("> Save the change")
		if cm, ok := r.m.top().(commander); !ok || !strings.Contains(cm.command(r.m.c), " --if-match ") || !strings.Contains(cm.command(r.m.c), " --allow-identifying-labels") {
			t.Errorf("the command at the save does not carry the etag it was read with and --allow-identifying-labels")
		}
		r.key("down", "enter")
		r.expect("The test failed at the step labels", "Save the change anyway?")
		r.pick("Save anyway", "yes")
		r.submit()
		r.expect("naming scanner1 saved", "Receiver scanner1")
		var req v1.UpdateReceiverRequest
		lastRequest(t, r, "UpdateReceiver", &req)
		if r.calls("UpdateReceiver") != 2 || req.GetValidateOnly() || req.GetEtag() == "" ||
			strings.Join(req.GetUpdateMask().GetPaths(), ",") != "naming" ||
			req.GetReceiver().GetNaming().GetPatient() != "{subject:clean}" || req.GetReceiver().GetNaming().GetStudy() != "{subject:clean}{@visit:2}" ||
			len(req.GetReceiver().GetNaming().GetExtractors()) != 1 || !req.GetAllowIdentifyingLabels() {
			t.Fatalf("the save made %d UpdateReceiver, the last %v", r.calls("UpdateReceiver"), &req)
		}
	})
}

// TestNamingTemplateRefusalShowsTheFixOnTheForm guards a refused template:
// the form stays, the server's refusal names the label, the byte and the fix
// under it, and nothing reaches the screen under it until it is accepted.
func TestNamingTemplateRefusalShowsTheFixOnTheForm(t *testing.T) {
	forSizes3(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, addEtaggedScanner)
		openNaming(r)
		r.key("2")
		clearTemplate(r)
		r.typeText("x{nope}")
		r.submit()
		r.expect("Naming: study label", "refused (study label")
		got := r.formOnTop().msg
		if !strings.Contains(got, "nope") {
			t.Errorf("the refusal does not name the part: %q", got)
		}
		r.key("esc")
		r.expectWhole("stu-{#StudyInstanceUID}")
		r.refuseWhole("x{nope}")
	})
}

// TestNamingRefusedRuleIsShownUnderItsField guards a rule that becomes
// invalid on the screen itself: removing the extractor whose part a template
// uses is refused by the server, and the refusal stands under the template it
// names, with the mark where it stopped, while the preview waits.
func TestNamingRefusedRuleIsShownUnderItsField(t *testing.T) {
	r := newRig(t, 140, 50, addEtaggedScanner)
	openNaming(r)
	startFromPreset(r, "subject-visit-comments")
	r.key("x")
	r.expect("Naming: extractors")
	r.pick(lblExtractor, "1")
	r.expect("PatientComments")
	r.pick(lblRemoveIt, "yes")
	r.submit()
	r.expect("Naming of scanner1")
	whole := r.whole()
	for _, want := range []string{"refused at the mark ‸", "Preview", "waits: the rule is refused, fix it above"} {
		if !strings.Contains(whole, want) {
			t.Errorf("the screen does not hold %q:\n%s", want, whole)
		}
	}
	// The refusal is under the label it belongs to, not at the foot.
	lines := strings.Split(whole, "\n")
	for i, l := range lines {
		if strings.Contains(l, "refused at the mark") && !strings.Contains(strings.Join(lines[max(i-1, 0):i], "\n"), "label") {
			t.Errorf("the refusal is not under a label row:\n%s", whole)
		}
	}
}

// TestNamingExtractorIsBuiltFromAnExampleAndTested guards the extractor form:
// the attribute is picked, an example fills the pattern, and a pattern no
// template uses is refused by the server on the form, naming extractor 1.
func TestNamingExtractorIsBuiltFromAnExampleAndTested(t *testing.T) {
	r := newRig(t, 120, 40, addEtaggedScanner)
	openNaming(r)
	r.key("x")
	r.expect("Naming: extractors", "At most 8")
	r.pick(lblAttribute, "PatientComments")
	r.focus(lblExample)
	r.key("enter")
	r.typeText("two parts after a ^")
	r.key("enter")
	if got := r.formOnTop().valueOf(lblPattern2); got != `(?P<subject>[^^]+)\^(?P<visit>[^^]+)` {
		t.Fatalf("the example filled %q", got)
	}
	r.submit()
	r.expect("refused (extractor 1", "Naming: extractors")
	if !strings.Contains(r.formOnTop().msg, "template") {
		t.Errorf("the refusal does not say a template must use the parts: %q", r.formOnTop().msg)
	}
}

// TestNamingSamplesAreBuiltAndShowValuesIsAsked guards the preview: a sample
// is made one value at a time with the attribute picked and preset to what
// the rule reads, the labels follow, the values an extractor read are shown
// only after asking, and the request says so.
func TestNamingSamplesAreBuiltAndShowValuesIsAsked(t *testing.T) {
	r := newRig(t, 140, 50, addEtaggedScanner)
	openNaming(r)
	startFromPreset(r, "subject-visit-comments")
	r.key("c")
	r.expectWhole("none: add a value, or fill a sample with examples")
	r.key("v")
	r.expect("Naming: a sample value")
	if got := r.formOnTop().valueOf(lblAttribute); got != "PatientComments" {
		t.Fatalf("the attribute is preset to %q, want the one the rule reads", got)
	}
	r.put(lblSampleVal, "ABC^V2")
	r.submit()
	r.expectWhole(`PatientComments="ABC^V2"`, "patient ABC  study ABC_V2", "series series_1")
	r.refuseWhole("parts subject")
	r.key("w")
	r.expectWhole(`parts subject="ABC"  visit="V2"`)
	var req v1.TestNamingRequest
	lastRequest(t, r, "TestNaming", &req)
	if !req.GetShowValues() {
		t.Errorf("the request did not ask for the values: %v", &req)
	}
	r.key("f")
	r.expectWhole("Sample 2")
}

// TestNamingFormOfACreatedReceiverStartsFromAReadyMadeRule guards the add:
// the form offers the ready-made naming rules from the server, preset to the
// default, and a rule picked is sent as that preset's name, tested first
// without saving.
func TestNamingFormOfACreatedReceiverStartsFromAReadyMadeRule(t *testing.T) {
	r := newRig(t, 120, 40, func(f *fakeserver.Server) {
		addPeers(f)
		addProfile(f, "lab1", "basic")
	})
	r.key("1", "enter", "r", "a")
	r.expect("Add a receiver to lab1", lblNaming)
	if got := r.formOnTop().valueOf(lblNaming); got != "default" {
		t.Fatalf("the naming starts at %q, want default", got)
	}
	r.put(lblName, "ct-9")
	r.pick(lblStorage, "main")
	r.pick(lblDeid, "basic@1")
	r.pick(lblNaming, "bids")
	r.put(lblAET, "CT9")
	r.submit()
	r.expect("Every step passed", "--naming-preset bids")
	var req v1.CreateReceiverRequest
	lastRequest(t, r, "CreateReceiver", &req)
	if req.GetReceiver().GetNaming().GetPreset() != "bids" || !req.GetValidateOnly() {
		t.Errorf("the test sent naming %v, validate_only %v", req.GetReceiver().GetNaming(), req.GetValidateOnly())
	}
}

// TestNamingKeysFollowTheCallersRole guards what the naming screen offers: a
// reader may try a rule but is offered no save, and a masked admin may save
// but is offered no way to see the values an extractor read.
func TestNamingKeysFollowTheCallersRole(t *testing.T) {
	for _, g := range []struct {
		name         string
		grants       []keyGrant
		masked       bool
		save, values bool
	}{
		{"reader", []keyGrant{{tenant: "lab1", role: v1.Role_ROLE_READER}}, false, false, true},
		{"masked admin", []keyGrant{{role: v1.Role_ROLE_ADMIN}}, true, true, false},
	} {
		t.Run(g.name, func(t *testing.T) {
			setup := addEtaggedScanner
			if g.masked {
				setup = maskedKeySetup(addEtaggedScanner)
			}
			r := newKeyRig(t, 120, 50, g.grants, setup)
			r.key("enter", "enter", "N", "enter", "n")
			r.expect("Naming of scanner1")
			for word, want := range map[string]bool{"test and save on the receiver": g.save, "show or hide the values extractors read": g.values, "start from a ready-made rule": true} {
				if got := strings.Contains(r.whole(), word); got != want {
					t.Errorf("%s: %q offered is %v, want %v:\n%s", g.name, word, got, want, r.whole())
				}
			}
		})
	}
}

// TestCatalogShowsVisitAndRunWhereTheServerAnswersThem guards the catalog
// lists: a patient's studies show their visit and visit number columns only
// when the server answers them, the sort steps on to the visit order, and a
// study's series show the run number likewise.
func TestCatalogShowsVisitAndRunWhereTheServerAnswersThem(t *testing.T) {
	forSizes2(t, func(t *testing.T, w, h int) {
		r := newRig(t, w, h, func(f *fakeserver.Server) {
			addLab(f)
			f.AddPatient("lab1", &v1.Patient{Label: "sub-042", StudyCount: 2, InstanceCount: 4, SizeBytes: 1 << 20, ArchiveTime: timestamp(-1), UpdateTime: timestamp(-1)})
			f.AddStudy("lab1", &v1.Study{PatientLabel: "sub-042", Label: "ses-01", StudyDate: "20240201", Modalities: []string{"MR"}, SeriesCount: 1,
				VisitNumber: 1, VisitIndex: 2, ArchiveTime: timestamp(-2), UpdateTime: timestamp(-2)})
			f.AddStudy("lab1", &v1.Study{PatientLabel: "sub-042", Label: "ses-02", StudyDate: "20240105", Modalities: []string{"MR"}, SeriesCount: 1,
				VisitNumber: 2, VisitIndex: 1, ArchiveTime: timestamp(-1), UpdateTime: timestamp(-1)})
			f.AddSeries("lab1", &v1.Series{PatientLabel: "sub-042", StudyLabel: "ses-02", Label: "T1_run-02", Modality: "MR", RunNumber: 2, InstanceCount: 1,
				ArchiveTime: timestamp(-1)})
		})
		r.key("1", "enter", "c")
		r.expect("Patients of lab1")
		r.refuse("VISIT")
		r.key("enter")
		r.expect("Studies of sub-042", "VISIT", "VISIT NO", "ses-01", "ses-02")
		r.key("s", "s", "s")
		r.expect("sorted in visit order, the earliest study first", "--order visit")
		var req v1.ListStudiesRequest
		lastRequest(t, r, "ListStudies", &req)
		if req.GetOrder() != v1.CatalogOrder_CATALOG_ORDER_VISIT || req.GetPatientLabel() != "sub-042" {
			t.Errorf("the visit order asked for %v", &req)
		}
		lines := r.lines()
		first, second := -1, -1
		for i, l := range lines {
			if strings.Contains(l, "ses-02") && first < 0 {
				first = i
			}
			if strings.Contains(l, "ses-01") && second < 0 {
				second = i
			}
		}
		if first < 0 || second < 0 || first > second {
			t.Errorf("the visit order does not list ses-02 (visit 1) before ses-01:\n%s", r.screen())
		}
		r.key("enter")
		r.expect("Series of sub-042/ses-02", "RUN", "T1_run-02")
	})
}

// TestNamingRefusalIsPlacedFromTheDetailNotTheWords guards the placement of a
// refused rule: the server's message is worded nothing like the usual text,
// yet the refusal stands under the series template with the mark at byte 4,
// since the NamingFault detail names the field and the offset.
func TestNamingRefusalIsPlacedFromTheDetailNotTheWords(t *testing.T) {
	r := newRig(t, 140, 50, addEtaggedScanner)
	r.fake.FailWithNamingFault(nopacsv1connect.ReceiverServiceTestNamingProcedure, "this rule cannot be used as it is",
		&naming.SyntaxError{Field: "series", Offset: 4, Msg: "{zz} reads nothing", Fix: "write {#SeriesInstanceUID}"})
	openNaming(r)
	whole := r.whole()
	for _, want := range []string{"refused at the mark ‸", "(byte 4)", "{zz} reads nothing; write {#SeriesInstanceUID}"} {
		if !strings.Contains(whole, want) {
			t.Errorf("the screen does not hold %q:\n%s", want, whole)
		}
	}
	lines := strings.Split(whole, "\n")
	for i, l := range lines {
		if strings.Contains(l, "refused at the mark") && !strings.Contains(strings.Join(lines[max(i-1, 0):i], "\n"), "Series label") {
			t.Errorf("the refusal is not under the series label:\n%s", whole)
		}
	}
}

// TestReadNamingFaultFallsBackToTheTextOnlyWithoutADetail guards an older
// server's answer, which has no detail: the field, the byte and the extractor
// are read from the message's words; and with a detail the words are ignored.
func TestReadNamingFaultFallsBackToTheTextOnlyWithoutADetail(t *testing.T) {
	old := fault.New(fault.Invalid, "naming: the study template at offset 2: {a} is wrong; write {b}")
	if f := readNamingFault(old); f.where != "study" || f.offset != 2 || f.text != "{a} is wrong; write {b}" {
		t.Errorf("template text read as %+v", f)
	}
	old = fault.New(fault.Invalid, "naming: extractor 3: its parts are unused")
	if f := readNamingFault(old); f.where != "extractor" || f.index != 2 || f.offset != -1 {
		t.Errorf("extractor text read as %+v", f)
	}
	if f := readNamingFault(fault.New(fault.Invalid, "something else")); f.where != "" || f.text != "something else" {
		t.Errorf("other text read as %+v", f)
	}
	off := int32(5)
	nf := &v1.NamingFault{Field: "extractor", Index: 2, Fault: "m", Fix: "f", Offset: &off}
	if f := namingFaultOf(nf); f.where != "extractor" || f.index != 1 || f.offset != 5 || f.text != "m; f" {
		t.Errorf("detail read as %+v", f)
	}
	if f := namingFaultOf(&v1.NamingFault{Field: "parts", Fault: "p"}); f.where != "" || f.offset != -1 || f.text != "p" {
		t.Errorf("a refusal of the parts read as %+v", f)
	}
}
