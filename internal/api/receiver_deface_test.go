// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// TestReceiverDefacingBelowTheTenantIsTheInstallationsChoice guards who may
// set a receiver's defacing. The tenant's setting deface is set by the
// installation, not by the tenant's admin. Where it is required, a tenant's
// admin may not turn a receiver's defacing off or down to on, at add or at
// change, while raising it or leaving it stays theirs; a masked key may not
// change it at all, even with admin on both; an admin on both turns it off,
// and the receiver answers the mode. Where the tenant does not require it,
// the tenant's admin turns it off. Without the check a tenant's admin would
// archive faces the installation required removed.
func TestReceiverDefacingBelowTheTenantIsTheInstallationsChoice(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t) // "plain" archives as received, "deid" runs alpha
	both, _ := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	setting := func(as caller, value string) outcome {
		return call(f.as(as).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "deface", Scope: tenantScope("lab1"), Value: value}})
	}
	if o := setting(f.lab1Admin, "off"); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("the tenant's admin set the tenant's deface: %v", o.err)
	}
	if o := setting(local, "required"); o.err != nil {
		t.Fatalf("the installation sets the tenant's deface: %v", o.err)
	}
	set := func(as caller, mode v1.DefaceMode) outcome {
		return call(f.as(as).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
			Receiver: &v1.Receiver{Name: "plain", Deface: mode}, UpdateMask: mask(string(tenant.FieldDeface))})
	}
	for _, mode := range []v1.DefaceMode{v1.DefaceMode_DEFACE_MODE_OFF, v1.DefaceMode_DEFACE_MODE_ON} {
		if o := set(f.lab1Admin, mode); connect.CodeOf(o.err) != connect.CodePermissionDenied || !strings.Contains(o.err.Error(), "receiver.deface") {
			t.Errorf("the tenant's admin set %v under required: %v", mode, o.err)
		}
	}
	added := dimseReceiver("added", "main", 11123)
	added.Deface = v1.DefaceMode_DEFACE_MODE_OFF
	if o := createReceiver("lab1", added)(f.as(f.lab1Admin)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("the tenant's admin added a receiver with defacing off under required: %v", o.err)
	}
	if o := set(f.lab1Admin, v1.DefaceMode_DEFACE_MODE_REQUIRED); o.err != nil {
		t.Errorf("the tenant's admin raised the receiver's defacing: %v", o.err)
	}
	if o := call(f.as(f.lab1Admin).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
		Receiver: &v1.Receiver{Name: "plain", QuietPeriod: seconds(90)}, UpdateMask: mask("quiet_period")}); o.err != nil {
		t.Errorf("the tenant's admin changed another field: %v", o.err)
	}
	if o := set(masked, v1.DefaceMode_DEFACE_MODE_ON); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked key changed the receiver's defacing: %v", o.err)
	}
	o := set(both, v1.DefaceMode_DEFACE_MODE_OFF)
	if o.err != nil {
		t.Fatalf("an admin on both turned defacing off: %v", o.err)
	}
	if got := o.res.(*v1.UpdateReceiverResponse).GetReceiver().GetDeface(); got != v1.DefaceMode_DEFACE_MODE_OFF {
		t.Errorf("the receiver answers defacing %v, want off", got)
	}
	got := mustCall[*v1.GetReceiverResponse](t, "read the receiver", call(f.as(f.lab1Admin).receivers.GetReceiver,
		&v1.GetReceiverRequest{Tenant: "lab1", Name: "plain"}))
	if got.GetReceiver().GetDeface() != v1.DefaceMode_DEFACE_MODE_OFF {
		t.Errorf("the receiver reads defacing %v, want off", got.GetReceiver().GetDeface())
	}
	if o := setting(local, "on"); o.err != nil {
		t.Fatalf("the installation sets the tenant's deface: %v", o.err)
	}
	if o := set(f.lab1Admin, v1.DefaceMode_DEFACE_MODE_ON); o.err != nil {
		t.Errorf("the tenant's admin set on where the tenant does not require defacing: %v", o.err)
	}
}

// TestDefaceMarkFollowsWhoSetTheMode guards the mark of who set a
// receiver's or an archive rule's defacing, which decides whether its off or
// on stands under the tenant's required. A tenant's admin sets a receiver
// and a rule off while the tenant does not require defacing: neither is
// marked, so once the installation requires it both give way, and the
// setting's audit entry names them. An admin on both sets them off again:
// both are marked and stand. A tenant's admin then changes another field of
// the receiver, and writes a version that keeps the rule's mode: the marks
// stay. A tenant's admin who changes the mode where the tenant does not
// require defacing clears the mark. Without the mark a receiver set off
// before the requirement keeps archiving faces after it.
func TestDefaceMarkFollowsWhoSetTheMode(t *testing.T) {
	t.Parallel()
	f := doorsFixture(t)
	both, _ := f.key(onInstallation(master.RoleAdmin), f.onTenant("lab1", master.RoleAdmin))
	p := f.pipelineOf("lab1")
	setReceiver := func(as caller, mode v1.DefaceMode) {
		t.Helper()
		mustCall[*v1.UpdateReceiverResponse](t, "set the receiver's defacing", call(f.as(as).receivers.UpdateReceiver,
			&v1.UpdateReceiverRequest{Tenant: "lab1", Receiver: &v1.Receiver{Name: "plain", Deface: mode}, UpdateMask: mask(string(tenant.FieldDeface))}))
	}
	rules := func(mode v1.DefaceMode) *v1.RuleSet {
		return &v1.RuleSet{ArchiveRules: []*v1.ArchiveRule{{Name: "heads", Storage: "main", Deface: mode}}}
	}
	stood := func(want tenant.DefaceMode) {
		t.Helper()
		r, err := p.Receiver(context.Background(), "plain")
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Routing.Archive) != 1 {
			t.Fatalf("the receiver runs %d archive rules", len(r.Routing.Archive))
		}
		if got := tenant.EffectiveDeface(tenant.DefaceRequired, tenant.ReceiverDeface(r), tenant.DefaceLevel{}); got != want {
			t.Errorf("the receiver's defacing (%+v) under required is %q, want %q", tenant.ReceiverDeface(r), got, want)
		}
		rule := r.Routing.Archive[0]
		if got := tenant.EffectiveDeface(tenant.DefaceRequired, tenant.DefaceLevel{}, tenant.DefaceLevel{Mode: rule.Deface,
			ByInstallation: rule.DefaceByInstallation}); got != want {
			t.Errorf("the rule's defacing (%q, by the installation %v) under required is %q, want %q", rule.Deface, rule.DefaceByInstallation, got, want)
		}
	}
	setReceiver(f.lab1Admin, v1.DefaceMode_DEFACE_MODE_OFF)
	mustCall[*v1.CreateRuleSetResponse](t, "write a rule off", createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_OFF), true)(f.as(f.lab1Admin)))
	if o := call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "deface", Scope: tenantScope("lab1"), Value: "required"}}); o.err != nil {
		t.Fatalf("the installation sets the tenant's deface: %v", o.err)
	}
	stood(tenant.DefaceRequired)
	var gives string
	for _, e := range f.tenantLog("lab1") {
		if v, ok := e.Details["deface_gives_way"]; ok {
			gives = v
		}
	}
	if gives != "receiver/plain,rule/plain/heads" {
		t.Errorf("the setting's entry names %q as giving way, want the receiver and its rule", gives)
	}

	setReceiver(both, v1.DefaceMode_DEFACE_MODE_ON)
	setReceiver(both, v1.DefaceMode_DEFACE_MODE_OFF)
	mustCall[*v1.CreateRuleSetResponse](t, "write a rule on", createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_ON), true)(f.as(both)))
	mustCall[*v1.CreateRuleSetResponse](t, "write a rule off", createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_OFF), true)(f.as(both)))
	stood(tenant.DefaceOff)
	mustCall[*v1.UpdateReceiverResponse](t, "change another field", call(f.as(f.lab1Admin).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{Tenant: "lab1",
		Receiver: &v1.Receiver{Name: "plain", QuietPeriod: seconds(90)}, UpdateMask: mask("quiet_period")}))
	mustCall[*v1.CreateRuleSetResponse](t, "keep the rule's mode", createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_OFF), true)(f.as(f.lab1Admin)))
	stood(tenant.DefaceOff)

	if o := call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: "deface", Scope: tenantScope("lab1"), Value: "on"}}); o.err != nil {
		t.Fatalf("the installation sets the tenant's deface: %v", o.err)
	}
	setReceiver(f.lab1Admin, v1.DefaceMode_DEFACE_MODE_ON)
	setReceiver(f.lab1Admin, v1.DefaceMode_DEFACE_MODE_OFF)
	mustCall[*v1.CreateRuleSetResponse](t, "write a rule on", createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_ON), true)(f.as(f.lab1Admin)))
	mustCall[*v1.CreateRuleSetResponse](t, "write a rule off", createRuleSet("plain", rules(v1.DefaceMode_DEFACE_MODE_OFF), true)(f.as(f.lab1Admin)))
	stood(tenant.DefaceRequired)
}

// defacingInjector is a tenant's store that records each series it commits
// as defaced, the record a reception that defaced it would commit.
type defacingInjector struct {
	tenant.Pipeline
}

func (d defacingInjector) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	c.Defacing = &tenant.SeriesDefacing{Defaced: true, Method: "NoPACs test defacing, MNI ICBM152 2009c", HeadOverlap: 0.97,
		MaskInView: 1, VoxelsChanged: 1234}
	return d.Pipeline.CommitSeries(ctx, c)
}

// TestCatalogAnswersASeriesDefacing guards Series.defacing: a series whose
// reception recorded its defacing is answered with it by ListSeries and by
// GetSeries, to a masked key too, since what defacing did names no value of
// a file. Without withDefacing the field stays empty.
func TestCatalogAnswersASeriesDefacing(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	files, _ := metaFiles(t)
	receiveArchiveVia(t, f, files, func(p tenant.Pipeline) tenant.Pipeline { return defacingInjector{Pipeline: p} })
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
	for _, as := range []caller{f.lab1Reader, masked} {
		list := mustCall[*v1.ListSeriesResponse](t, "list series", call(f.as(as).catalog.ListSeries,
			&v1.ListSeriesRequest{Tenant: "lab1", PageSize: 100}))
		if len(list.GetSeries()) == 0 {
			t.Fatal("no series archived")
		}
		for _, s := range list.GetSeries() {
			d := s.GetDefacing()
			if !d.GetDefaced() || d.GetVoxelsChanged() != 1234 || d.GetMethod() == "" || d.GetHeadOverlap() != 0.97 {
				t.Fatalf("series %s answers defacing %v", s.GetLabel(), d)
			}
		}
		one := list.GetSeries()[0]
		got := mustCall[*v1.GetSeriesResponse](t, "get series", call(f.as(as).catalog.GetSeries,
			&v1.GetSeriesRequest{Tenant: "lab1", Id: one.GetId()}))
		if !got.GetSeries().GetDefacing().GetDefaced() {
			t.Fatalf("GetSeries answers defacing %v", got.GetSeries().GetDefacing())
		}
	}
}
