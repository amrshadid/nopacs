// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// dropLocalizers is a rule set that drops the localizers of a CT study, the
// two images of ctStudy's first series.
func dropLocalizers() *v1.RuleSet {
	return &v1.RuleSet{
		DiscardRules: []*v1.DiscardRule{{Name: "localizer", When: `ImageType[2] == "LOCALIZER"`, Reason: "planning images are not read"}},
		ArchiveRules: []*v1.ArchiveRule{{Name: "ct", Storage: "main", When: `Modality == "CT" and calling_ae == "PRISMA1"`}},
	}
}

// dryRunOf tries the version on scanner1's latest studies.
func dryRunOf(t *testing.T, f *placeFixture, version int32) *v1.DryRunRoutesResponse {
	t.Helper()
	return mustCall[*v1.DryRunRoutesResponse](t, "dry run", call(f.as(f.lab1Operator).routes.DryRunRoutes,
		&v1.DryRunRoutesRequest{Tenant: "lab1", Receiver: "scanner1", Version: version, Studies: 10}))
}

// TestDryRunCountsWhatDiscardRulesWouldDrop guards the preview of a version
// with discard rules: every instance of the studies is judged by itself, so
// a study of 2 localizers and 5 images is said to lose 2, by rule, study and
// in total, and changed; the archive rules are tried over what is left; a
// rule for every image says the study is dropped whole; and nothing is
// changed by any of it.
func TestDryRunCountsWhatDiscardRulesWouldDrop(t *testing.T) {
	f := newPlaceFixture(t)
	a := routedArchive(t, f)
	mustCall[*v1.CreateRuleSetResponse](t, "version 2", createRuleSet("scanner1", dropLocalizers(), false)(f.as(local)))
	got := dryRunOf(t, f, 2)
	if len(got.GetStudies()) != 1 || len(got.GetDiscardRules()) != 1 {
		t.Fatalf("the dry run: %v", got)
	}
	s, d := got.GetStudies()[0], got.GetDiscardRules()[0]
	if got.GetInstances() != 7 || got.GetDroppedInstances() != 2 || got.GetUnknownInstances() != 0 || got.GetChanged() != 1 {
		t.Errorf("the totals: %v", got)
	}
	if s.GetInstances() != 7 || s.GetDroppedInstances() != 2 || s.GetArchiveRule() != "ct" || s.GetOutcome() != v1.DryRunOutcome_DRY_RUN_OUTCOME_CHANGED {
		t.Errorf("the study: %v", s)
	}
	if d.GetRule() != "localizer" || d.GetInstances() != 2 || d.GetStudies() != 1 || d.GetUnknownInstances() != 0 {
		t.Errorf("the rule: %v", d)
	}

	all := dropLocalizers()
	all.DiscardRules[0].When = `Modality == "CT"`
	mustCall[*v1.CreateRuleSetResponse](t, "version 3", createRuleSet("scanner1", all, false)(f.as(local)))
	if s := dryRunOf(t, f, 3).GetStudies()[0]; s.GetInstances() != 7 || s.GetDroppedInstances() != 7 || s.GetArchiveRule() != "" || s.GetArchiveUnknown() {
		t.Errorf("a version that drops the study whole: %v", s)
	}
	if held := len(a.seriesList(t)); held == 0 {
		t.Error("the archive holds no series after the dry runs")
	}
	hits := mustCall[*v1.GetRouteHitsResponse](t, "hits", call(f.as(f.lab1Reader).routes.GetRouteHits,
		&v1.GetRouteHitsRequest{Tenant: "lab1", Receiver: "scanner1"})).GetHits()
	for _, h := range hits {
		if h.GetPhase() == v1.RulePhase_RULE_PHASE_DISCARD {
			t.Errorf("a dry run was counted as a drop: %v", h)
		}
	}
}

// TestDryRunSaysWhatDiscardRulesCannotKnow guards that a value
// de-identification removed is said unknown, never "kept" and never
// "dropped": over the headers of a receiver that de-identifies, a rule on
// the institution's name, which the profile removed, cannot be judged.
func TestDryRunSaysWhatDiscardRulesCannotKnow(t *testing.T) {
	f := newPlaceFixture(t)
	f.receiving(t)
	storeVersion(t, f.env, "research", basicDocument())
	r := dimseReceiver("deid", "main", 11120)
	r.Deidentification = &v1.Receiver_Profile{Profile: &v1.ProfileVersionRef{Name: "research", Version: 1}}
	mustCall[*v1.CreateReceiverResponse](t, "add deid", createReceiver("lab1", r)(f.as(local)))
	receiveWithTenantKey(t, f, "deid", corpusFile(t, "ct5n-2062.dcm"))
	mustCall[*v1.CreateRuleSetResponse](t, "version 1", createRuleSet("deid", &v1.RuleSet{DiscardRules: []*v1.DiscardRule{
		{Name: "site", When: `InstitutionName == "ELSEWHERE"`, Reason: "sent here by mistake"}}}, false)(f.as(local)))
	got := mustCall[*v1.DryRunRoutesResponse](t, "dry run", call(f.as(f.lab1Operator).routes.DryRunRoutes,
		&v1.DryRunRoutesRequest{Tenant: "lab1", Receiver: "deid", Version: 1, Studies: 10}))
	if got.GetInstances() != 1 || got.GetDroppedInstances() != 0 || got.GetUnknownInstances() != 1 || got.GetDiscardRules()[0].GetUnknownInstances() != 1 {
		t.Errorf("the dry run: %v", got)
	}
}

// TestMaskedKeyDryRunOfDiscardRulesIsRefusedOverAsReceived guards that
// counting instances by a condition does not answer a masked key what
// headers archived as received hold: neither where the rules leave a file of a
// study nor where they would have dropped all of it, whose counts alone would say
// that the condition holds.
func TestMaskedKeyDryRunOfDiscardRulesIsRefusedOverAsReceived(t *testing.T) {
	f := newPlaceFixture(t)
	routedArchive(t, f)
	mustCall[*v1.CreateRuleSetResponse](t, "version 2", createRuleSet("scanner1", dropLocalizers(), false)(f.as(local)))
	every := dropLocalizers()
	every.DiscardRules[0].When = "SOPClassUID present"
	mustCall[*v1.CreateRuleSetResponse](t, "version 3", createRuleSet("scanner1", every, false)(f.as(local)))
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	for _, version := range []int32{2, 3} {
		if dry := call(f.as(masked).routes.DryRunRoutes, &v1.DryRunRoutesRequest{Tenant: "lab1", Receiver: "scanner1", Version: version}); dry.err == nil {
			t.Errorf("version %d answered to a masked key: %v", version, dry.res)
		}
	}
}

// TestExplainSaysAFileIsDropped guards the explanation of a file a discard
// rule holds for: it names the rule and what decided it, and no archive rule
// or storage, which the file never reaches; another image of the same study
// goes on to the archive rules, with the discard rule's result before them.
func TestExplainSaysAFileIsDropped(t *testing.T) {
	f := newPlaceFixture(t)
	f.receiving(t)
	mustCall[*v1.CreateRuleSetResponse](t, "version 1", createRuleSet("scanner1", dropLocalizers(), true)(f.as(local)))
	explain := func(name string) *v1.ExplainRouteResponse {
		t.Helper()
		return mustCall[*v1.ExplainRouteResponse](t, "explain", call(f.as(f.lab1Operator).routes.ExplainRoute, &v1.ExplainRouteRequest{Tenant: "lab1",
			Receiver: "scanner1", Source: &v1.ExplainRouteRequest_File{File: corpusFile(t, name)}, CallingAeTitle: "PRISMA1"}))
	}
	res := explain(ctStudy[0])
	d := res.GetDecision()
	if d.GetDiscardRule() != "localizer" || d.GetArchiveRule() != "" || d.GetStorage() != "" || len(res.GetRules()) != 1 {
		t.Errorf("a localizer: %v", res)
	}
	if r := res.GetRules()[0]; r.GetPhase() != v1.RulePhase_RULE_PHASE_DISCARD || r.GetTruth() != v1.RouteTruth_ROUTE_TRUTH_TRUE || r.GetDecidedBy().GetField() != "ImageType[2]" {
		t.Errorf("the rule that drops it: %v", r)
	}
	res = explain(ctStudy[2])
	if d := res.GetDecision(); d.GetDiscardRule() != "" || d.GetArchiveRule() != "ct" || res.GetRules()[0].GetPhase() != v1.RulePhase_RULE_PHASE_DISCARD {
		t.Errorf("an image: %v", res)
	}
}

// TestDroppedFilesAreCountedAndTold guards what the API answers of files
// dropped: the rule's hits with their files, bytes and studies; of one study
// by its labels, what was dropped of it; a study that is not there not
// found; the counts withheld from a masked key; and the event a watcher
// gets, with the rule's reason and counts alone.
func TestDroppedFilesAreCountedAndTold(t *testing.T) {
	f := newPlaceFixture(t)
	f.receiving(t)
	mustCall[*v1.CreateRuleSetResponse](t, "version 1", createRuleSet("scanner1", dropLocalizers(), true)(f.as(local)))
	wctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	w, err := f.as(f.lab1Reader).monitor.Watch(wctx, &v1.WatchRequest{Scope: tenantScope("lab1"), Types: []v1.EventType{v1.EventType_EVENT_TYPE_FILES_DROPPED}})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := w.Receive(); err != nil || first.GetKeepAlive() == nil {
		t.Fatalf("the first message: %v (%v)", first, err)
	}
	a := receiveArchive(t, f, [][]byte{corpusFile(t, ctStudy[2]), corpusFile(t, ctStudy[3])})
	path := a.seriesList(t)[0]
	study, err := f.pipelineOf("lab1").CatalogStudy(ctx, path.Patient, path.Study)
	if err != nil {
		t.Fatal(err)
	}
	// Two of its files, dropped as the pipeline records them.
	var files []tenant.DiscardedFile
	for _, place := range []string{"scanner1/one", "scanner1/two"} {
		files = append(files, tenant.DiscardedFile{Receiver: "scanner1", Version: 1, Rule: "localizer", Reason: "planning images are not read",
			StudyUID: study.StudyUID, Size: 100, Incoming: place})
	}
	if err := f.pipelineOf("lab1").RecordDiscards(ctx, "lab1", files, f.now()); err != nil {
		t.Fatal(err)
	}
	hits := func(c clients, req *v1.GetRouteHitsRequest) []*v1.RouteHit {
		t.Helper()
		req.Tenant, req.Receiver = "lab1", "scanner1"
		var out []*v1.RouteHit
		for _, h := range mustCall[*v1.GetRouteHitsResponse](t, "hits", call(c.routes.GetRouteHits, req)).GetHits() {
			if h.GetPhase() == v1.RulePhase_RULE_PHASE_DISCARD {
				out = append(out, h)
			}
		}
		return out
	}
	reader := f.as(f.lab1Reader)
	if got := hits(reader, &v1.GetRouteHitsRequest{}); len(got) != 1 || got[0].GetRule() != "localizer" || got[0].GetFiles() != 2 || got[0].GetBytes() != 200 ||
		got[0].GetStudies() != 1 || got[0].GetFirstTime() == nil || got[0].GetLastTime() == nil {
		t.Errorf("the hits: %v", got)
	}
	if got := hits(reader, &v1.GetRouteHitsRequest{PatientLabel: path.Patient, StudyLabel: path.Study}); len(got) != 1 || got[0].GetFiles() != 2 {
		t.Errorf("the study's: %v", got)
	}
	if got := call(reader.routes.GetRouteHits, &v1.GetRouteHitsRequest{Tenant: "lab1", Receiver: "scanner1", PatientLabel: path.Patient, StudyLabel: "absent"}); connect.CodeOf(got.err) != connect.CodeNotFound {
		t.Errorf("a study that is not there: %v", got.err)
	}
	if got := call(reader.routes.GetRouteHits, &v1.GetRouteHitsRequest{Tenant: "lab1", Receiver: "scanner1", PatientLabel: path.Patient}); connect.CodeOf(got.err) != connect.CodeInvalidArgument {
		t.Errorf("a patient with no study: %v", got.err)
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	if got := hits(f.as(masked), &v1.GetRouteHitsRequest{}); len(got) != 1 || !got[0].GetCountsWithheld() || got[0].GetFiles() != 0 || got[0].GetBytes() != 0 || got[0].GetStudies() != 0 {
		t.Errorf("a masked key's: %v", got)
	}
	for {
		m, err := w.Receive()
		if err != nil {
			t.Fatalf("the stream ended without the event: %v", err)
		}
		e := m.GetEvent().GetFilesDropped()
		if e == nil {
			continue
		}
		if e.GetRule() != "localizer" || e.GetReceiver() != "scanner1" || e.GetRuleSet() != 1 || e.GetFiles() != 2 || e.GetBytes() != 200 || e.GetStudies() != 1 ||
			e.GetReason() != "planning images are not read" || strings.Contains(m.String(), study.StudyUID) {
			t.Errorf("the event: %v", m)
		}
		return
	}
}

// TestDiscardRulesAreCheckedWhenMade guards what a discard rule must hold: a
// condition (an empty one would drop every file), a reason of one line, a
// condition the language reads that asks nothing of who the patient is, and
// a name no other rule of the version has. Each is refused before a version
// is made, and a version's rules are answered as given.
func TestDiscardRulesAreCheckedWhenMade(t *testing.T) {
	f := newPlaceFixture(t)
	f.receiving(t)
	for name, change := range map[string]func(*v1.DiscardRule){
		"no condition":            func(r *v1.DiscardRule) { r.When = "" },
		"no reason":               func(r *v1.DiscardRule) { r.Reason = "" },
		"a reason of two lines":   func(r *v1.DiscardRule) { r.Reason = "one\ntwo" },
		"a reason too long":       func(r *v1.DiscardRule) { r.Reason = strings.Repeat("a", tenant.MaxDiscardRuleReason+1) },
		"the patient's name":      func(r *v1.DiscardRule) { r.When = `PatientName present` },
		"a condition not read":    func(r *v1.DiscardRule) { r.When = `ImageType[2] ==` },
		"the archive rule's name": func(r *v1.DiscardRule) { r.Name = "ct" },
	} {
		rs := dropLocalizers()
		change(rs.DiscardRules[0])
		if got := createRuleSet("scanner1", rs, true)(f.as(local)); connect.CodeOf(got.err) != connect.CodeInvalidArgument {
			t.Errorf("%s: %v, want invalid argument", name, got.err)
		}
	}
	made := mustCall[*v1.CreateRuleSetResponse](t, "version 1", createRuleSet("scanner1", dropLocalizers(), true)(f.as(local))).GetRuleSet()
	if d := made.GetDiscardRules(); made.GetVersion() != 1 || len(d) != 1 || d[0].GetWhen() != `ImageType[2] == "LOCALIZER"` || d[0].GetReason() != "planning images are not read" {
		t.Errorf("the version made: %v", made)
	}
}
