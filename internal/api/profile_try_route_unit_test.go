// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/amrshadid/nopacs/internal/deid/engine"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// studiesByUID is a trial's catalog over a fixed list of studies, by
// Study Instance UID; it counts the lookups.
type studiesByUID struct {
	studies map[string]tenant.StudyLabels
	asked   []string
}

// CatalogLabels implements trialCatalog.
func (s *studiesByUID) CatalogLabels(_ context.Context, studyUID string, _ []string) (tenant.CatalogLabels, error) {
	s.asked = append(s.asked, studyUID)
	if x, ok := s.studies[studyUID]; ok {
		return tenant.CatalogLabels{Study: &x}, nil
	}
	return tenant.CatalogLabels{}, nil
}

// routingCT reads the public CT file the trial tests route.
func routingCT(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "receive", "testdata", "ct5n-2062.dcm"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// byCallingAE is a routing condition on the calling AE title.
func byCallingAE(ae string) string { return `calling_ae == "` + ae + `"` }

// TestATrialOfAHeldFileGoesByItsStudiesChoice guards a held file of a
// study the catalog already has a study for: it is tried by the
// study's recorded route, looked up by the study UID its record names,
// and never by a fresh routing of the receiver's routes, which would hold
// it as unrouted here; a file with no study (or one sent with the
// request) is routed by the receiver's routes.
func TestATrialOfAHeldFileGoesByItsStudiesChoice(t *testing.T) {
	t.Parallel()
	const studyUID = "2.25.1234"
	rcv := tenant.Receiver{Name: "deid", Profile: tenant.ProfileRef{Name: "research", Version: 1},
		Routing: tenant.RuleSet{Receiver: "deid", Version: 1, QuarantineUnmatched: true, Archive: []tenant.ArchiveRule{{Name: "lab-a", Storage: "main",
			When: byCallingAE("LAB-A")}}}}
	cat := &studiesByUID{studies: map[string]tenant.StudyLabels{studyUID: {Storage: "main", Route: tenant.ReceptionRoute{Route: "lab-a"}}}}
	tr := &trialRouting{catalog: cat, en: &engine.Engine{}, limit: 64 << 20, routed: map[tenant.ProfileRef]routedEngine{}}
	in := trialInput{record: "q1", file: routingCT(t), studyUID: studyUID, receiver: &rcv, received: engine.Reception{CallingAETitle: "OTHER"}}
	got, err := tr.of(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if got.unrouted != nil || got.routeName != "lab-a" || got.profile != nil {
		t.Errorf("a held file whose study is in the catalog: route %q, unrouted %v, profile %v; want lab-a, routed", got.routeName, got.unrouted, got.profile)
	}
	if len(cat.asked) != 1 || cat.asked[0] != studyUID {
		t.Errorf("the catalog was asked for %v, want the record's study", cat.asked)
	}
	in.studyUID = "2.25.999"
	if got, err = tr.of(context.Background(), in); err != nil || got.unrouted["cause"] != "no_match" {
		t.Errorf("a held file whose study is not in the catalog: unrouted %v (%v), want no_match", got.unrouted, err)
	}
	in.studyUID, in.record = "", ""
	if got, err = tr.of(context.Background(), in); err != nil || got.unrouted["cause"] != "no_match" || len(cat.asked) != 2 {
		t.Errorf("a file sent with the request: unrouted %v (%v), catalog asked %d times", got.unrouted, err, len(cat.asked))
	}
}

// TestATrialAtAnAsReceivedReceiverUsesNoRouteProfile guards the trial's
// agreement with reception (tenant.ReceptionRoute.ProfileFor): at a
// receiver that archives as received, neither a route's profile nor a
// study's recorded one is used; the file is tried with the profile
// asked for, and the route is still named.
func TestATrialAtAnAsReceivedReceiverUsesNoRouteProfile(t *testing.T) {
	t.Parallel()
	const studyUID = "2.25.1234"
	strict := tenant.ProfileRef{Name: "strict", Version: 1}
	// Stored past the validation that refuses it, as a receiver changed
	// meanwhile would be read.
	rcv := tenant.Receiver{Name: "raw", Routing: tenant.RuleSet{Receiver: "raw", Version: 1, Archive: []tenant.ArchiveRule{{Name: "lab-a", Storage: "main",
		When: byCallingAE("LAB-A"), Profile: strict}}}}
	cat := &studiesByUID{studies: map[string]tenant.StudyLabels{studyUID: {Storage: "main", Route: tenant.ReceptionRoute{Route: "lab-a", Profile: strict}}}}
	asked := &engine.Engine{}
	tr := &trialRouting{catalog: cat, en: asked, limit: 64 << 20, routed: map[tenant.ProfileRef]routedEngine{}}
	for what, in := range map[string]trialInput{
		"a route's profile": {file: routingCT(t), receiver: &rcv, received: engine.Reception{CallingAETitle: "LAB-A"}},
		"a study's profile": {record: "q1", studyUID: studyUID, file: routingCT(t), receiver: &rcv},
	} {
		got, err := tr.of(context.Background(), in)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got.profile != nil || got.en != asked || got.routeName != "lab-a" {
			t.Errorf("%s at a receiver that archives as received: profile %v, the engine asked for %v, route %q",
				what, got.profile, got.en == asked, got.routeName)
		}
	}
}

// TestATrialsLabelsAreJudgedBeforeItsRoute guards the order of a trial's holds
// for a file no route takes: one held for its labels, or for the prepared
// study that keeps them, stays held for that, as at reception; one held by
// de-identification is unrouted, since it would never have been de-identified.
func TestATrialsLabelsAreJudgedBeforeItsRoute(t *testing.T) {
	t.Parallel()
	for reason, want := range map[tenant.QuarantineReason]tenant.QuarantineReason{
		tenant.QuarantineBadLabel:      tenant.QuarantineBadLabel,
		tenant.QuarantineLabelConflict: tenant.QuarantineLabelConflict,
		tenant.QuarantineDeidFailed:    tenant.QuarantineUnrouted,
	} {
		tr := receive.Trial{Hold: &receive.TrialHold{Reason: reason}}
		trialFile{unrouted: map[string]string{"cause": "no_match"}}.hold(&tr)
		if tr.Hold.Reason != want {
			t.Errorf("a file held as %s that no route takes is held as %s, want %s", reason, tr.Hold.Reason, want)
		}
	}
}
