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

// TestRuleSetDefacingRoundTripsAndBelowTheTenantIsTheInstallationsChoice
// guards the defacing an archive rule chooses. A rule's mode is answered as it
// was written, by create and by get, and an unspecified one stays unspecified.
// Where the tenant requires defacing a tenant's admin may not write a rule
// whose mode is off or on, whether the version is activated or only stored,
// nor activate a stored version that does; raising a rule to required stays
// theirs; a mode left as the running version has it is never refused; a
// masked key may not change a mode at all; an admin on both writes it.
// Without checkRuleSetDeface a tenant's admin would archive faces the
// installation required removed.
func TestRuleSetDefacingRoundTripsAndBelowTheTenantIsTheInstallationsChoice(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t)
	both, _ := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	rules := func(mode v1.DefaceMode) *v1.RuleSet {
		return &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "heads", When: `Modality = "MR"`, Storage: "main", Deface: mode},
			{Name: "rest", Storage: "main"}}}
	}
	created := mustCall[*v1.CreateRuleSetResponse](t, "write a rule that defaces", createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_ON), false)(f.as(f.lab1Admin)))
	if got := created.GetRuleSet().GetArchiveRules(); got[0].GetDeface() != v1.DefaceMode_DEFACE_MODE_ON || got[1].GetDeface() != v1.DefaceMode_DEFACE_MODE_UNSPECIFIED {
		t.Errorf("the rule set answers defacing %v and %v, want on and unspecified", got[0].GetDeface(), got[1].GetDeface())
	}
	read := mustCall[*v1.GetRuleSetResponse](t, "read it", call(f.as(f.lab1Admin).routes.GetRuleSet,
		&v1.GetRuleSetRequest{Tenant: "lab1", Receiver: "plain", Version: created.GetRuleSet().GetVersion()}))
	if got := read.GetRuleSet().GetArchiveRules()[0].GetDeface(); got != v1.DefaceMode_DEFACE_MODE_ON {
		t.Errorf("the rule set reads defacing %v, want on", got)
	}
	o := call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "deface", Scope: tenantScope("lab1"), Value: "required"}})
	if o.err != nil {
		t.Fatalf("the installation sets the tenant's deface: %v", o.err)
	}
	for _, mode := range []v1.DefaceMode{v1.DefaceMode_DEFACE_MODE_OFF, v1.DefaceMode_DEFACE_MODE_ON} {
		for _, activate := range []bool{false, true} {
			if o := createRuleSet("plain", rules(mode), activate)(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodePermissionDenied || !strings.Contains(o.err.Error(), "archive rule deface") {
				t.Errorf("the tenant's admin wrote %v (activate %v) under required: %v", mode, activate, o.err)
			}
		}
	}
	if o := call(f.as(f.lab1Admin).routes.ActivateRuleSet, &v1.ActivateRuleSetRequest{Tenant: "lab1", Receiver: "plain", Version: created.GetRuleSet().GetVersion()}); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("the tenant's admin activated a version that sets defacing on under required: %v", o.err)
	}
	if o := createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_REQUIRED), true)(f.as(f.lab1Admin)); o.err != nil {
		t.Errorf("the tenant's admin raised a rule's defacing: %v", o.err)
	}
	if o := createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_ON), false)(f.as(masked)); connect.CodeOf(o.err) != connect.CodePermissionDenied || !strings.Contains(o.err.Error(), "masked key") {
		t.Errorf("a masked key set a rule's defacing: %v", o.err)
	}
	// The running version names heads as required; a version that keeps it is
	// not refused, and one that lowers it is.
	o = createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_REQUIRED), true)(f.as(f.lab1Admin))
	if o.err != nil {
		t.Errorf("the tenant's admin wrote a version that keeps a rule's mode: %v", o.err)
	}
	if o := createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_OFF), true)(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("the tenant's admin lowered the running rule's defacing: %v", o.err)
	}
	if o := createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_OFF), true)(f.as(both)); o.err != nil {
		t.Errorf("an admin on both wrote defacing off: %v", o.err)
	}
	if o := createRuleSet("plain", rules(v1.DefaceMode(9)), false)(f.as(both)); connect.CodeOf(o.err) != connect.CodeInvalidArgument {
		t.Errorf("a mode the contract does not define was written: %v", o.err)
	}
}

// TestWatchAnswersTheDefacedSeriesOfAnArchivedStep guards
// ReceptionStepReached.series_defaced: the count an archived step event holds
// is answered by Watch. Without the conversion the field stays 0.
func TestWatchAnswersTheDefacedSeriesOfAnArchivedStep(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	// The whole reception runs before the step is told, in a few seconds here;
	// a loaded hosted Windows machine has taken more than 30.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s, err := f.as(f.lab1Reader).monitor.Watch(ctx, &v1.WatchRequest{Scope: tenantScope("lab1"), Types: []v1.EventType{v1.EventType_EVENT_TYPE_RECEPTION_STEP}})
	if err != nil {
		t.Fatal(err)
	}
	if first, err := s.Receive(); err != nil || first.GetKeepAlive() == nil {
		t.Fatalf("the first message: %v (%v), want a keep-alive", first, err)
	}
	// A reception whose series are recorded as defaced, as a reception that
	// defaced them commits them.
	files, _ := metaFiles(t)
	receiveArchiveVia(t, f, files, func(p tenant.Pipeline) tenant.Pipeline { return defacingInjector{Pipeline: p} })
	for {
		m, err := s.Receive()
		if err != nil {
			t.Fatalf("the stream ended without an archived step: %v", err)
		}
		if e := m.GetEvent(); e != nil && e.GetReceptionStep().GetStep() == v1.ReceptionStep_RECEPTION_STEP_ARCHIVED {
			if got := e.GetReceptionStep().GetSeriesDefaced(); got < 1 {
				t.Fatalf("the archived step answers %d defaced series, want at least 1", got)
			}
			return
		}
	}
}
