// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestTrialShowsTheLabelsItWouldWrite guards a trial of a profile that
// writes the archive's labels into Clinical Trial Subject ID and Clinical
// Trial Time Point ID (PS3.3 C.7.1.3, C.7.2.3): with no receiver named
// there is no naming rule, and the answer shows the stand-ins written where
// the labels go, the visit as 1; with a receiver named it shows the label
// that receiver's naming rule makes of the file (its keyed hash made under
// the trial's own key), as a reception there would write it.
func TestTrialShowsTheLabelsItWouldWrite(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	set := func(tmpl string) *v1.ProfileAction {
		return &v1.ProfileAction{Kind: &v1.ProfileAction_Set{Set: &v1.SetAction{Value: &v1.SetAction_Template{Template: tmpl}}}}
	}
	doc := basicDocument()
	doc.Rules = append(doc.Rules,
		&v1.ProfileRule{Name: "subject", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "ClinicalTrialSubjectID"}}, Action: set("{label:patient}")},
		&v1.ProfileRule{Name: "visit", Selector: &v1.ProfileSelector{Kind: &v1.ProfileSelector_Keyword{Keyword: "ClinicalTrialTimePointID"}}, Action: set("ses-{@visit:2}")})
	ct := corpusFile(t, "ct5n-2062.dcm")
	r := mustCall[*v1.TryProfileResponse](t, "try", tryShowing(unsaved(doc), ct)(f.as(f.lab1Operator))).GetResults()[0]
	if r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_PASSED {
		t.Fatalf("result %v", r)
	}
	if e := elementAt(r, "00120040"); e.GetAfter() != "patient-label" || e.GetAction() != "create" || e.GetRuleName() != "subject" {
		t.Errorf("Clinical Trial Subject ID with no receiver: %v, want the stand-in made by rule subject", e)
	}
	if e := elementAt(r, "00120050"); e.GetAfter() != "ses-01" {
		t.Errorf("Clinical Trial Time Point ID with no receiver: %v, want ses-01", e)
	}

	named := dimseReceiver("named", "main", 11121)
	named.Naming = &v1.NamingRule{Patient: "p-{#PatientID}", Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}
	mustCall[*v1.CreateReceiverResponse](t, "add named", createReceiver("lab1", named)(f.as(local)))
	res := mustCall[*v1.TryProfileResponse](t, "try at named", call(f.as(f.lab1Operator).profiles.TryProfile, &v1.TryProfileRequest{
		Tenant: "lab1", Profile: unsaved(doc), Files: []*v1.TrialFile{{Content: ct}}, ShowValues: true,
		Reception: &v1.TrialReception{Receiver: "named"}}))
	r = res.GetResults()[0]
	if r.GetVerdict() != v1.TrialVerdict_TRIAL_VERDICT_PASSED {
		t.Fatalf("result at named %v", r)
	}
	if got := elementAt(r, "00120040").GetAfter(); !strings.HasPrefix(got, "p-") || len(got) != len("p-")+16 {
		t.Errorf("Clinical Trial Subject ID at named: %q, want the label its rule makes, p- and a code", got)
	}
	if e := elementAt(r, "00120050"); e.GetAfter() != "ses-01" {
		t.Errorf("Clinical Trial Time Point ID at named: %v, want ses-01", e)
	}
}
