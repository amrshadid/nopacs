// SPDX-License-Identifier: Apache-2.0

package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	tea "charm.land/bubbletea/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
)

// trialAnswer is what the fake answers a trial of research@2: one file that
// would be archived, with two elements changed and one kept, the changed ones
// carrying values the answer holds for a run that asked for them.
func trialAnswer() *v1.TryProfileResponse {
	return &v1.TryProfileResponse{
		Version: &v1.ProfileVersion{Name: "research", Version: 2}, Checksum: "abc123",
		Results: []*v1.TrialResult{{
			Name: "series1.dcm", Verdict: v1.TrialVerdict_TRIAL_VERDICT_PASSED, DeidentificationOnly: true,
			Elements: []*v1.TrialElement{
				{Path: "(0010,0020)", Keyword: "PatientID", Vr: "LO", Action: "replace", Rule: 3, RuleName: "ids", Changed: true, PresentAfter: true,
					Before: "ORIGINAL-ID-77", After: "CODE0001", BeforeLength: 14, AfterLength: 8},
				{Path: "(0010,0010)", Keyword: "PatientName", Vr: "PN", Action: "remove", Changed: true, PresentAfter: false, Before: "Doe^Jane", BeforeLength: 8},
				{Path: "(0008,0060)", Keyword: "Modality", Vr: "CS", Action: "keep", Changed: false, PresentAfter: true, BeforeLength: 2, AfterLength: 2},
			}}},
		Summary: &v1.TrialSummary{Files: 1, Passed: 1},
	}
}

// profilesSetup is tenant t000 with a catalog of one instance to read, a
// storage, a held file and the trial's answer; profilesRig adds the profile.
func profilesSetup(f *fakeserver.Server) {
	seedReading(f)
	f.CreateStorage("t000", &v1.Storage{Name: "main"})
	f.SetTrialAnswer(trialAnswer())
	f.SetExplainAnswer(&v1.ExplainProfileResponse{Elements: []*v1.ExplainedElement{
		{Path: "(0010,0020)", Keyword: "PatientID", Action: "replace", Rule: 3, RuleName: "ids", SelectedBy: "keyword", Reason: "an identifier",
			Others: []*v1.ExplainedCandidate{{Rule: 1, Origin: "annex-e/basic:2026d", WhyNot: "a more specific rule decides"}}},
	}, ElementsOmitted: 2})
	f.AddQuarantined("t000", &v1.QuarantinedFile{Id: "q-0007", Receiver: "scanner1", Reason: v1.QuarantineReason_QUARANTINE_REASON_RESIDUAL_VALUE,
		State: v1.QuarantineState_QUARANTINE_STATE_HELD, QuarantineTime: timestamp(-1)}, "")
}

// profilesRig is a rig at the profile list of t000, whose profile research
// has two versions: version 1 runs on receiver scanner1, version 2 in the
// archive rule lab-a of the rule set scanner1 runs.
func profilesRig(t *testing.T, w, h int, setup func(*fakeserver.Server)) *rig {
	t.Helper()
	r := newRig(t, w, h, setup)
	addResearch(t, r)
	r.key("enter", "enter", "p")
	r.expect("Profiles of t000", "research")
	return r
}

// addResearch stores the two versions of research and puts them in force.
func addResearch(t *testing.T, r *rig) {
	t.Helper()
	ctx := context.Background()
	for _, shift := range []int32{100, 30} {
		if _, err := r.m.c.client.Profiles.CreateProfileVersion(ctx, &v1.CreateProfileVersionRequest{Tenant: "t000", Name: "research",
			Document: &v1.ProfileDocument{Bases: []string{"annex-e/basic:2026d"}, DateShiftDays: shift}, Note: "shift " + itoa(int64(shift))}); err != nil {
			t.Fatal(err)
		}
	}
	r.fake.CreateReceiver("t000", &v1.Receiver{Name: "scanner1", Storage: "main",
		Deidentification: &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}},
		Type:             &v1.Receiver_Dimse{Dimse: &v1.DimseReceiver{AeTitle: "ARCHIVE", Port: 11112}}})
	if _, err := r.m.c.client.Routes.CreateRuleSet(ctx, &v1.CreateRuleSetRequest{Tenant: "t000", Receiver: "scanner1", Activate: true, Force: true, ForceReason: "a test fixture",
		RuleSet: &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "lab-a", Storage: "main", Profile: &v1.ProfileVersionRef{Name: "research", Version: 2}}}}}); err != nil {
		t.Fatalf("making a rule set: %v", err)
	}
}

// sampleFile writes a small file to try.
func sampleFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "series1.dcm")
	if err := os.WriteFile(file, []byte("DICM"), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

// TestProfileOpensOnItsVersionsAndAVersionOnWhatItDoes guards the seeing of a
// profile at both sizes: enter on a profile lists its versions, each with
// its note, who made it and where it is in force (a receiver, an archive rule
// of a rule set), and enter on a version shows what it does in plain words,
// its bases with what each is, its own rules and the record its files carry.
func TestProfileOpensOnItsVersionsAndAVersionOnWhatItDoes(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := profilesRig(t, w, h, profilesSetup)
		r.key("enter")
		r.expect("Profile research of t000", "VERSION", "IN FORCE", "receiver scanner1", "rule lab-a of scanner1@1", "shift 30")
		if r.calls("ListProfileVersions") == 0 || r.calls("GetRuleSet") == 0 {
			t.Fatalf("the versions or the rule set were not read")
		}
		r.key("enter")
		r.expect("Profile research@2")
		r.expectWhole("─ What it does ", "─ Bases ", "Base annex-e/basic:2026d", "─ Own rules ", "none of its own", "PS3.15 E.1.1",
			"rule lab-a of scanner1@1", "Largest date shift", "30 days")
		if r.calls("DescribeProfile") == 0 || r.calls("ListProfileBases") == 0 {
			t.Fatalf("the version was not described")
		}
		r.key("esc", "down", "enter")
		r.expect("Profile research@1")
		r.expectWhole("receiver scanner1", "100 days")
	})
}

// TestRulesEditorAddsARuleFromTheDictionaryAndStoresItAfterThePreview guards
// the rules editor at both sizes: a rule that keeps StudyDescription is
// added with the element picked from the dictionary, filtered in memory with
// no request while the name is typed; the server checks the working copy at
// each change; s shows the preview (the comparison, line by line) and asks
// for a note; the version is stored only while the version the edit began
// from is still the latest (expected_latest_version), and nothing is stored
// before the note.
func TestRulesEditorAddsARuleFromTheDictionaryAndStoresItAfterThePreview(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := profilesRig(t, w, h, profilesSetup)
		r.key("e")
		r.expect("New version of research from research@2", "the server takes it", "none of its own")
		r.key("a")
		r.expect("Add a rule to research", "Element", "Action")
		r.focus(lblElement)
		r.key("enter")
		before := len(r.fake.SeenRequests())
		r.typeText("StudyDescr")
		if n := len(r.fake.SeenRequests()); n != before {
			t.Fatalf("typing in the dictionary made %d requests; it must filter in memory", n-before)
		}
		r.expect("StudyDescription", "00081030")
		r.key("enter")
		if got := r.formOnTop().valueOf(lblElement); got != "StudyDescription" {
			t.Fatalf("the element picked is %q", got)
		}
		r.pick(lblProfileAction, "keep")
		r.put(lblRuleReason, "the study's description names no one")
		checks := r.calls("ValidateProfile")
		r.submit()
		r.expect("New version of research", "keyword StudyDescription", "keep", "the server takes it")
		if r.calls("ValidateProfile") <= checks {
			t.Fatalf("the change was not checked by the server")
		}
		r.key("s")
		r.expect("Store research as its next version", "Changes from research@2", "StudyDescription")
		if r.calls("CreateProfileVersion") != 2 {
			t.Fatalf("the preview stored a version")
		}
		r.key("s")
		r.expect("Note for research@3")
		r.key("enter")
		r.expect("a version needs a note")
		r.typeText("keep the study's description")
		r.key("enter")
		r.expect("Profile research version 3", "created")
		stored := &v1.CreateProfileVersionRequest{}
		lastRequest(t, r, "CreateProfileVersion", stored)
		rules := stored.GetDocument().GetRules()
		if stored.ExpectedLatestVersion == nil || stored.GetExpectedLatestVersion() != 2 || stored.GetNote() != "keep the study's description" ||
			len(rules) != 1 || rules[0].GetSelector().GetKeyword() != "StudyDescription" || rules[0].GetAction().GetKeep() == nil {
			t.Fatalf("the version was stored with %v", stored)
		}
	})
}

// TestRulesEditorShowsTheServersProblemOnItsRule guards the check of each
// change: a rule the server refuses is shown with the server's problem under
// it, and s stores nothing while a problem stands.
func TestRulesEditorShowsTheServersProblemOnItsRule(t *testing.T) {
	r := profilesRig(t, 140, 40, profilesSetup)
	r.key("e", "a")
	r.choose(lblElement, "Modality")
	r.pick(lblProfileAction, "replace")
	r.put(lblRuleValue, "A VALUE FAR TOO LONG FOR A CODE STRING")
	r.submit()
	r.expect("refused: 1 problem", "keyword Modality")
	r.expectWhole("constant")
	r.key("s")
	r.expect("not stored: 1 problem to fix first")
	if r.calls("CreateProfileVersion") != 2 {
		t.Fatalf("a version was stored with a problem")
	}
	// Undone, the rule goes and the problem with it.
	r.key("u")
	r.expect("undone", "none of its own")
}

// TestStoringAfterANewerVersionOffersToStartFromIt guards the stale edit:
// a version made by someone else while the edit was open refuses the store
// (expected_latest_version), the screen says so, keeps the edit, and n opens
// the editor again on the newer version.
func TestStoringAfterANewerVersionOffersToStartFromIt(t *testing.T) {
	r := profilesRig(t, 140, 40, profilesSetup)
	r.key("e", "a")
	r.choose(lblElement, "StudyDescription")
	r.submit()
	if _, err := r.m.c.client.Profiles.CreateProfileVersion(context.Background(), &v1.CreateProfileVersionRequest{Tenant: "t000", Name: "research",
		Document: &v1.ProfileDocument{Bases: []string{"annex-e/basic:2026d"}, DateShiftDays: 7}, Note: "made meanwhile"}); err != nil {
		t.Fatal(err)
	}
	r.key("s", "s")
	r.typeText("keep the description")
	r.key("enter")
	r.expect("Not stored: research has a newer version", "research@2", "start again from the newer version")
	r.key("n")
	r.expect("New version of research from research@3", "none of its own")
}

// TestDocumentEditorEditsAPrivateFileAndStoresAfterThePreview guards the
// editing of a document in the person's editor: the file handed to the
// editor is readable by its owner alone, in a directory of its own, and is
// gone once read; what the editor wrote is checked by the server, compared
// line by line and stored only after the note.
func TestDocumentEditorEditsAPrivateFileAndStoresAfterThePreview(t *testing.T) {
	r := profilesRig(t, 140, 40, profilesSetup)
	r.m.c.getenv = func(name string) string {
		if name == "EDITOR" {
			return "test-editor --wait"
		}
		return ""
	}
	var seen string
	r.m.c.runEditor = editWith(t, &seen, `{"bases":["annex-e/basic:2026d"],"dateShiftDays":30,
		"rules":[{"name":"keep-description","selector":{"keyword":"StudyDescription"},"action":{"keep":{}}}]}`)
	r.key("E")
	r.expect("Store research as its next version", "Changes from research@2", "keep-description")
	if _, err := os.Stat(filepath.Dir(seen)); !os.IsNotExist(err) {
		t.Fatalf("the document's directory %s is still there: %v", filepath.Dir(seen), err)
	}
	if r.calls("ValidateProfile") == 0 || r.calls("CreateProfileVersion") != 2 {
		t.Fatalf("the edit was not checked first, or was stored before the note")
	}
	r.key("s")
	r.typeText("keep the description")
	r.key("enter")
	r.expect("Profile research version 3", "created")
}

// editWith is an editor for a test: it checks that the file it is given is
// its owner's alone, in a directory of its own, then writes text over it.
func editWith(t *testing.T, seen *string, text string) func(*exec.Cmd, tea.ExecCallback) tea.Cmd {
	return func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
		path := cmd.Args[len(cmd.Args)-1]
		*seen = path
		if cmd.Args[1] != "--wait" {
			t.Errorf("the editor's own words were not passed: %v", cmd.Args)
		}
		if err := testkit.CheckPrivateFile(path); err != nil {
			t.Errorf("the document's file is not its owner's alone: %v", err)
		}
		// Windows keeps no mode bits: there the directory is made in the
		// user's own temporary directory, whose access list it inherits,
		// and the file's list is checked above.
		if runtime.GOOS != "windows" {
			dir, err := os.Stat(filepath.Dir(path))
			if err != nil || dir.Mode().Perm() != 0o700 {
				t.Errorf("the document's directory is %v (%v), want 0700", dir.Mode(), err)
			}
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return func() tea.Msg { return done(nil) }
	}
}

// TestDocumentEditorProblemsAndNoEditor guards the editor's other ends: with
// neither VISUAL nor EDITOR set the screen says how to set one and runs
// nothing; a document the server refuses is shown with its problem and e
// opens it again as it was left; the screen is drawn again after the editor.
func TestDocumentEditorProblemsAndNoEditor(t *testing.T) {
	r := profilesRig(t, 140, 40, profilesSetup)
	r.m.c.getenv = func(string) string { return "" }
	ran := false
	r.m.c.runEditor = func(*exec.Cmd, tea.ExecCallback) tea.Cmd { ran = true; return nil }
	r.key("E")
	r.expect("no editor is set: set VISUAL or EDITOR", "EDITOR=vi")
	r.key("e")
	if ran {
		t.Fatalf("an editor was run with none set")
	}

	r.key("esc")
	r.m.c.getenv = func(name string) string {
		if name == "VISUAL" {
			return "test-editor --wait"
		}
		return ""
	}
	var seen string
	r.m.c.runEditor = editWith(t, &seen, `{"bases":["no-such-base"]}`)
	r.key("E")
	r.expect("not stored: 1 problem", "e opens the document again as you left it", "no-such-base")
	var again []byte
	r.m.c.runEditor = func(cmd *exec.Cmd, done tea.ExecCallback) tea.Cmd {
		again, _ = os.ReadFile(cmd.Args[len(cmd.Args)-1])
		return func() tea.Msg { return done(nil) }
	}
	r.key("e")
	if string(again) != `{"bases":["no-such-base"]}` {
		t.Fatalf("the editor opened again on %q, not on what was left", again)
	}

	// After the editor the whole screen is drawn again.
	e, _ := r.m.top().(docEditor)
	_, cmd := e.edited(r.m.c, docEditedMsg{text: []byte(`{}`)})
	if !holdsClearScreen(cmd) {
		t.Fatalf("the screen is not drawn again after the editor")
	}
}

// holdsClearScreen says a command, run, asks for the whole screen to be
// drawn again.
func holdsClearScreen(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	want := fmt.Sprintf("%T", tea.ClearScreen())
	switch m := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range m {
			if holdsClearScreen(c) {
				return true
			}
		}
	default:
		return fmt.Sprintf("%T", m) == want
	}
	return false
}

// TestTrialOnASampleFromEachSourceAgainstTheVersionBefore guards the trial at
// both sizes: from a file here, from a held file (sent as its record) and
// from an archived instance (read into memory whole); the version and the
// version before are tried on the same files and what differs is shown; no
// value is drawn or asked for unless asked; then r and f lead on.
func TestTrialOnASampleFromEachSourceAgainstTheVersionBefore(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r := profilesRig(t, w, h, profilesSetup)
		file := sampleFile(t)
		r.key("t")
		r.expect("Try a profile of t000", "research", "Sample from", "Show values", "[no]")
		if got := r.formOnTop().valueOf(lblTrialVersion); got != "2" {
			t.Fatalf("the version preset is %q, want the latest, 2", got)
		}
		r.put(lblSampleFile, file)
		r.choose(lblReceiver, "scanner1")
		r.submit()
		reqs := r.fake.TrialRequests()
		if len(reqs) != 2 {
			t.Fatalf("%d trials were sent, want the version and the one before", len(reqs))
		}
		now, old := reqs[0], reqs[1]
		if now.GetProfile().GetVersion().GetVersion() != 2 || old.GetProfile().GetVersion().GetVersion() != 1 ||
			string(now.GetFiles()[0].GetContent()) != "DICM" || string(old.GetFiles()[0].GetContent()) != "DICM" ||
			now.GetReception().GetReceiver() != "scanner1" || now.GetShowValues() {
			t.Fatalf("the trials asked: %v and %v", now, old)
		}
		r.expect("Trial of research@2")
		r.expectWhole("passed: it would be archived", "PatientID", "replace, length 14 -> 8, ids", "Against the version before", "research@2",
			"none on these files")
		r.refuseWhole("ORIGINAL-ID-77", "Doe^Jane")

		// A held file goes as its record, never as bytes read here.
		r.key("esc")
		r.pick(lblSampleFrom, sampleHeld)
		r.choose(lblTrialHeld, "q-0007")
		r.submit()
		q := r.fake.TrialRequests()[2]
		if len(q.GetQuarantineRecords()) != 1 || q.GetQuarantineRecords()[0] != "q-0007" || len(q.GetFiles()) != 0 {
			t.Fatalf("the held file was asked as %v", q)
		}

		// An archived instance is read whole into memory and sent.
		r.key("esc")
		r.pick(lblSampleFrom, sampleArchived)
		r.focus(lblInstance)
		r.key("enter", "right", "right", "right", "enter")
		if got := r.formOnTop().valueOf(lblInstance); got != "pat-a/stu-1/ser-1/1.2.3.1" {
			t.Fatalf("the instance picked is %q", got)
		}
		r.pick(lblShowValues, "yes")
		r.submit()
		q = r.fake.TrialRequests()[len(r.fake.TrialRequests())-2]
		if len(q.GetFiles()) != 1 || len(q.GetFiles()[0].GetContent()) != 1200 || !q.GetShowValues() {
			t.Fatalf("the instance was sent as %d files of %d bytes, values %v", len(q.GetFiles()), len(q.GetFiles()[0].GetContent()), q.GetShowValues())
		}
		r.expectWhole("ORIGINAL-ID-77", "CODE0001")
		r.expect("r", "f")
	})
}

// TestTrialHidesValuesAndHeldFilesFromAMaskedKey guards the trial's
// refusals: a reader is not offered profiles, an operator is offered the
// trial, a masked key is offered neither values nor held files and the
// server refuses it values asked anyway.
func TestTrialHidesValuesAndHeldFilesFromAMaskedKey(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, profilesSetup)
	helpOf(r, "Tenant t000")
	r.refuse("profiles")

	r = openKeyTenant(t, []keyGrant{{role: v1.Role_ROLE_OPERATOR}}, maskedKeySetup(profilesSetup))
	addResearch(t, r)
	r.key("p", "t")
	r.expect("Try a profile of t000")
	f := r.formOnTop()
	for _, fld := range f.fields {
		switch fld.label {
		case lblShowValues:
			if len(fld.choices) != 1 || fld.choices[0] != "no" {
				t.Fatalf("a masked key is offered values: %v", fld.choices)
			}
		case lblSampleFrom:
			for _, c := range fld.choices {
				if c == sampleHeld {
					t.Fatalf("a masked key is offered held files: %v", fld.choices)
				}
			}
		}
	}
	r.expect("a masked key is never sent a held file")
	r.fake.SetCallerMasked(true)
	if _, err := r.m.c.client.Profiles.TryProfile(context.Background(), &v1.TryProfileRequest{Tenant: "t000",
		Profile: trialProfileOf(profileRefOf("research", 2)), Files: []*v1.TrialFile{{Name: "a", Content: []byte("DICM")}}, ShowValues: true}); err == nil {
		t.Fatalf("a masked key was answered values")
	}
}

// TestProfileExplainAndCompareShowTheirAnswers guards the explanation and
// the comparison: the explanation names the rule that decides each element,
// how it was selected and the rules that did not decide; the comparison is
// of two versions picked, each from its profile's list.
func TestProfileExplainAndCompareShowTheirAnswers(t *testing.T) {
	r := profilesRig(t, 140, 40, profilesSetup)
	file := sampleFile(t)
	r.key("x")
	r.expect("Explain a profile of t000")
	r.put(lblSampleFile, file)
	r.submit()
	r.expect("Explanation of research@2", "PatientID", "replace, decided by ids", "selected by keyword", "an identifier",
		"not deciding: rule 1 (annex-e/basic:2026d)", "2 more elements not shown")
	r.refuse("ORIGINAL-ID-77")

	r.key("esc", "esc", "c")
	r.expect("Compare profile versions of t000", "From version", "To version")
	r.choose(lblFromVersion, "1")
	r.choose(lblToVersion, "2")
	r.submitPicker()
	r.expect("Comparison of research@1 and research@2", "─ Versions ")
	r.expectRow("Largest date shift", "100 -> 30 days")
}

// TestTrialAnswerFollowsTheVersionTried guards that the trial screen shows what
// the server answered for each version and not one answer for every trial: the
// latest version holds the sample and the version before archives it, and the
// screen says the verdict of each and where they differ.
func TestTrialAnswerFollowsTheVersionTried(t *testing.T) {
	r := profilesRig(t, 120, 40, profilesSetup)
	r.fake.SetTrialAnswerFunc(func(req *v1.TryProfileRequest) *v1.TryProfileResponse {
		res := trialAnswer()
		v := req.GetProfile().GetVersion().GetVersion()
		res.Version = &v1.ProfileVersion{Name: "research", Version: v}
		if v == 2 {
			res.Results[0].Verdict = v1.TrialVerdict_TRIAL_VERDICT_HELD
			res.Summary = &v1.TrialSummary{Files: 1, Held: 1}
		}
		return res
	})
	r.key("t")
	r.put(lblSampleFile, sampleFile(t))
	r.choose(lblReceiver, "scanner1")
	r.submit()
	r.expect("Trial of research@2")
	r.expectWhole("held", "research@1")
	r.refuseWhole("passed: it would be archived")
}
