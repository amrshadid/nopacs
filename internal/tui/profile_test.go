package tui

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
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

// heldAnswer is the answer for a file the profile cannot archive.
func heldAnswer() *v1.TryProfileResponse {
	return &v1.TryProfileResponse{
		Version: &v1.ProfileVersion{Name: "research", Version: 2}, Checksum: "abc123",
		Results: []*v1.TrialResult{{
			Name: "series1.dcm", Verdict: v1.TrialVerdict_TRIAL_VERDICT_HELD, Reason: "deid_failed", Cause: "pixel_text_risk", Path: "(7FE0,0010)", Rule: "pix-1",
		}},
		Summary: &v1.TrialSummary{Files: 1, Held: 1, ByReason: []*v1.TrialCount{{Key: "deid_failed", Count: 1}}},
	}
}

// profileTrialRig is a rig on tenant t000 with two versions of the profile
// research, at the profile list, and a file to try.
func profileTrialRig(t *testing.T, size [2]int) (*rig, string) {
	t.Helper()
	r := newRig(t, size[0], size[1], func(f *fakeserver.Server) {
		addTenants(f, 1)
		f.SetTrialAnswer(trialAnswer())
		f.SetExplainAnswer(&v1.ExplainProfileResponse{Elements: []*v1.ExplainedElement{
			{Path: "(0010,0020)", Keyword: "PatientID", Action: "replace", Rule: 3, RuleName: "ids", SelectedBy: "keyword", Reason: "an identifier",
				Others: []*v1.ExplainedCandidate{{Rule: 1, Origin: "annex-e/basic:2026d", WhyNot: "a more specific rule decides"}}},
		}, ElementsOmitted: 2})
	})
	for _, shift := range []int32{100, 30} {
		if _, err := r.m.c.client.Profiles.CreateProfileVersion(context.Background(), &v1.CreateProfileVersionRequest{Tenant: "t000", Name: "research",
			Document: &v1.ProfileDocument{Bases: []string{"annex-e/basic:2026d"}, DateShiftDays: shift}}); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "series1.dcm")
	if err := os.WriteFile(file, []byte("DICM"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.key("enter", "enter", "p")
	r.expect("Profiles of t000", "research")
	return r, file
}

// TestProfileTrialShowsWhatChangedAndWhatIsRefused guards the trial of a profile
// over a file on this machine: the form sends the version, the file and the
// reception as the command does; the answer lists the elements that changed
// with their rules and no value, counts the ones kept, and says a held file is
// refused with its reason and cause; values come only when asked for.
func TestProfileTrialShowsWhatChangedAndWhatIsRefused(t *testing.T) {
	forSizes(t, func(t *testing.T, w, h int) {
		r, file := profileTrialRig(t, [2]int{w, h})
		r.key("t")
		r.expect("Try a profile of t000", "Profile", "research", "File", "Show values", "[no]")

		// Nothing is sent without a file, and a file that is not there is refused.
		before := len(r.fake.TrialRequests())
		r.key("enter", "enter", "enter", "enter", "enter", "enter")
		r.expect("give the path of a file to try")
		r.key("up", "up", "up", "up")
		r.typeText(filepath.Join(t.TempDir(), "absent.dcm"))
		r.key("enter", "enter", "enter", "enter", "enter")
		r.expect("cannot read")
		if len(r.fake.TrialRequests()) != before {
			t.Fatalf("a trial was sent for a file that is not there")
		}

		r.key("up", "up", "up", "up", "ctrl+u")
		r.typeText(file)
		r.key("tab")
		r.typeText("scanner1")
		r.key("enter", "enter", "enter", "enter")
		reqs := r.fake.TrialRequests()
		if len(reqs) != before+1 {
			t.Fatalf("the trial was not sent")
		}
		q := reqs[len(reqs)-1]
		if q.GetTenant() != "t000" || q.GetProfile().GetVersion().GetName() != "research" || q.GetProfile().GetVersion().GetVersion() != 0 ||
			len(q.GetFiles()) != 1 || string(q.GetFiles()[0].GetContent()) != "DICM" || q.GetFiles()[0].GetName() != file ||
			q.GetReception().GetReceiver() != "scanner1" || q.GetShowValues() {
			t.Fatalf("the trial asked: %v", q)
		}
		r.expect("Trial of research", "research@2", "File series1.dcm", "passed: it would be archived",
			"PatientID", "replace, length 14 -> 8, ids", "PatientName", "remove, length 8 -> absent", "Unchanged", "1 elements kept as they were",
			"1 file(s): 1 passed, 0 held, 0 undecided")
		r.refuse("ORIGINAL-ID-77", "Doe^Jane", "Modality")

		// Values asked for: drawn.
		r.key("esc", "t", "tab")
		r.typeText(file)
		r.key("tab", "tab", "tab", "tab", "right", "enter")
		r.expectWhole("before", "ORIGINAL-ID-77", "CODE0001")
		if !r.fake.TrialRequests()[len(r.fake.TrialRequests())-1].GetShowValues() {
			t.Fatalf("the values were not asked for")
		}

		// A held file is refused, with the reason and the cause.
		r.fake.SetTrialAnswer(heldAnswer())
		r.key("esc", "t", "tab")
		r.typeText(file)
		r.key("enter", "enter", "enter", "enter", "enter")
		r.expect("REFUSED, held in quarantine: deid_failed", "pixel_text_risk", "(7FE0,0010)", "rule pix-1", "1 file(s): 0 passed, 1 held", "Held for", "deid_failed: 1")
	})
}

// TestProfileExplainAndDiffShowTheirAnswers guards the two detail views of a
// profile: the explanation names the rule that decides each element, how it was
// selected and the rules that did not decide, with the omitted count; the
// comparison names both versions and what differs, and refuses a version that is
// not NAME or NAME@VERSION on the form.
func TestProfileExplainAndDiffShowTheirAnswers(t *testing.T) {
	r, file := profileTrialRig(t, [2]int{140, 40})
	r.key("x")
	r.expect("Explain a profile of t000")
	r.key("tab")
	r.typeText(file)
	r.key("enter", "enter", "enter", "enter")
	r.expect("Explanation of research", "PatientID", "replace, decided by ids", "selected by keyword", "an identifier",
		"not deciding: rule 1 (annex-e/basic:2026d)", "specific rule decides", "2 more elements not shown")
	r.refuse("ORIGINAL-ID-77")

	r.key("esc", "d")
	r.expect("Compare profile versions of t000", "research@1")
	r.key("ctrl+u")
	r.typeText("research@x")
	r.key("enter", "enter")
	r.expect("a profile version is NAME or NAME@VERSION", "Compare profile versions of t000")
	r.key("up", "ctrl+u")
	r.typeText("research@1")
	r.key("down", "ctrl+u")
	r.typeText("research@2")
	r.key("enter")
	r.expect("Comparison of research@1 and research@2", "─ Versions ")
	r.expectRow("From", "research@1")
	r.expectRow("To", "research@2")
	r.expectRow("Same effect", "")
	r.expectRow("Largest date shift", "100 -> 30 days")
}

// TestProfileTrialKeysFollowTheRole guards the keys of the profile list: a reader
// is not offered the profiles at all (an operator's screen), an operator is
// offered the trial, the explanation and the comparison, and the server's refusal
// of an operator's trial is shown on the form.
func TestProfileTrialKeysFollowTheRole(t *testing.T) {
	r := openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_READER}}, deidSetup)
	helpOf(r, "Tenant t000")
	r.refuse("profiles")

	r = openKeyTenant(t, []keyGrant{{tenant: "t000", role: v1.Role_ROLE_OPERATOR}}, func(f *fakeserver.Server) {
		deidSetup(f)
	})
	r.key("p")
	helpOf(r, "Profiles of t000")
	r.expect("try on a file", "explain on a file", "diff two versions")
	r.key("x")
	r.key("t")
	file := filepath.Join(t.TempDir(), "series1.dcm")
	if err := os.WriteFile(file, []byte("DICM"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.typeText("research")
	r.key("tab")
	r.typeText(file)
	r.key("enter", "enter", "enter", "enter", "enter")
	r.expect("Try a profile of t000", "the fake has no trial answer set")
}
