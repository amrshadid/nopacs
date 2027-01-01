// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"maps"
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/core/settings"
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
	// record, when set, is committed instead, an empty one as none.
	record *tenant.SeriesDefacing
}

func (d defacingInjector) CommitSeries(ctx context.Context, c tenant.SeriesCommit) (tenant.Series, error) {
	c.Defacing = &tenant.SeriesDefacing{Defaced: true, Method: "NoPACs test defacing, MNI ICBM152 2009c", HeadOverlap: 0.97,
		MaskInView: 1, VoxelsChanged: 1234}
	if d.record != nil {
		if c.Defacing = nil; *d.record != (tenant.SeriesDefacing{}) {
			c.Defacing = d.record
		}
	}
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

// TestCatalogHidesWhyASeriesWasLeftAlone guards what a masked key learns of
// a series archived as received that defacing left alone: not_a_head tells
// the body part or the field of view, not_a_volume the images' geometry and
// localizer the Image Type, none of which the key is given, so the catalog
// answers it no record, while a plain key reads the reason. A reason that
// says how removing the face went tells no such value and is answered to
// both. No caller reads either as defaced.
func TestCatalogHidesWhyASeriesWasLeftAlone(t *testing.T) {
	t.Parallel()
	for reason, hidden := range map[string]bool{"not_a_head": true, "not_a_volume": true, "localizer": true, "tilt": false, "partly_defaced": false} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			f := newPlaceFixture(t)
			files, _ := metaFiles(t)
			receiveArchiveVia(t, f, files, func(p tenant.Pipeline) tenant.Pipeline {
				return defacingInjector{Pipeline: p, record: &tenant.SeriesDefacing{Reason: reason, Method: "test"}}
			})
			masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
			for name, as := range map[string]caller{"plain": f.lab1Reader, "masked": masked} {
				list := mustCall[*v1.ListSeriesResponse](t, "list series", call(f.as(as).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", PageSize: 100}))
				if len(list.GetSeries()) == 0 {
					t.Fatal("no series archived")
				}
				for _, s := range list.GetSeries() {
					one := mustCall[*v1.GetSeriesResponse](t, "get series", call(f.as(as).catalog.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", Id: s.GetId()}))
					for _, d := range []*v1.Defacing{s.GetDefacing(), one.GetSeries().GetDefacing()} {
						if name == "masked" && hidden {
							if d != nil {
								t.Errorf("a masked key is answered %v", d)
							}
						} else if d.GetReason() != reason || d.GetDefaced() {
							t.Errorf("a %s key is answered %v", name, d)
						}
					}
				}
			}
		})
	}
}

// TestListSeriesWithoutDefacingRecord guards the list that finds what was
// archived with nothing saying it was judged: a CT or MR series with no
// record is in it and one with a record is not; and a masked key is not told of the series archived as
// received, since the list would say which of them hold a record the catalog
// keeps from it. A modality defacing never looks at is refused.
func TestListSeriesWithoutDefacingRecord(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		record tenant.SeriesDefacing
		found  bool
	}{"no record": {found: true}, "left alone": {record: tenant.SeriesDefacing{Reason: "not_a_head", Method: "test"}}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newPlaceFixture(t)
			files, _ := metaFiles(t)
			receiveArchiveVia(t, f, files, func(p tenant.Pipeline) tenant.Pipeline { return defacingInjector{Pipeline: p, record: &c.record} })
			masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
			req := &v1.ListSeriesRequest{Tenant: "lab1", PageSize: 100}
			judged := 0
			for _, s := range mustCall[*v1.ListSeriesResponse](t, "list series", call(f.as(f.lab1Reader).catalog.ListSeries, req)).GetSeries() {
				if tenant.DefacedModality(s.GetModality()) {
					judged++
				}
			}
			if judged == 0 {
				t.Fatal("the fixture archives no CT or MR series")
			}
			req.WithoutDefacingRecord = true
			got := mustCall[*v1.ListSeriesResponse](t, "list series", call(f.as(f.lab1Reader).catalog.ListSeries, req))
			if want := map[bool]int{true: judged}[c.found]; len(got.GetSeries()) != want || got.TotalCount != nil || got.GetNextPageToken() != "" {
				t.Errorf("the list answers %d of %d CT and MR series, total %v, next %q; want %d", len(got.GetSeries()), judged, got.TotalCount, got.GetNextPageToken(), want)
			}
			for _, mask := range []string{"off", "on"} {
				f.setSetting(tenantScope("lab1"), settings.Mask, mask)
				if got := mustCall[*v1.ListSeriesResponse](t, "list series", call(f.as(masked).catalog.ListSeries, req)); len(got.GetSeries()) != 0 {
					t.Errorf("with the mask %s a masked key is answered %d series archived as received", mask, len(got.GetSeries()))
				}
			}
			req.Modality = "PT"
			if _, err := f.as(f.lab1Reader).catalog.ListSeries(context.Background(), req); err == nil {
				t.Error("a modality defacing never looks at was taken")
			}
		})
	}
}

// TestMaskedKeyCannotTellAScoutFromAShortSeries guards what a masked key
// reads of a file held because defacing is required: localizer tells its
// Image Type, and awaiting_series that it is none, so both read as
// not_a_volume, in a listing, alone, and under a filter, where not_a_volume
// finds both and either true cause finds none, as a cause no record has. A
// cause that says how removing the face went stays, and a key that is not
// masked reads the true ones.
func TestMaskedKeyCannotTellAScoutFromAShortSeries(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	ids := map[string]string{}
	for _, cause := range []string{"localizer", "awaiting_series", "tilt"} {
		id := f.newID()
		q := tenant.QuarantinedFile{ID: id, Reason: tenant.QuarantineDefaceFailed, Receiver: "scanner1", Details: map[string]string{"cause": cause},
			Size: 10, SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", Incoming: "q/" + id, ContentKept: true, Quarantined: f.now()}
		if _, err := f.pipelineOf("lab1").HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
			t.Fatal(err)
		}
		ids[cause] = id
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	list := func(c caller, r *v1.ListQuarantinedFilesRequest) *v1.ListQuarantinedFilesResponse {
		r.Tenant = "lab1"
		return mustCall[*v1.ListQuarantinedFilesResponse](t, "list", call(f.as(c).quarantine.ListQuarantinedFiles, r))
	}
	const failed = v1.QuarantineReason_QUARANTINE_REASON_DEFACE_FAILED
	for _, reason := range []v1.QuarantineReason{0, failed} {
		for cause, want := range map[string]map[string]string{
			"":             {ids["localizer"]: "not_a_volume", ids["awaiting_series"]: "not_a_volume", ids["tilt"]: "tilt"},
			"not_a_volume": {ids["localizer"]: "not_a_volume", ids["awaiting_series"]: "not_a_volume"},
			"tilt":         {ids["tilt"]: "tilt"},
		} {
			got := map[string]string{}
			for _, q := range list(masked, &v1.ListQuarantinedFilesRequest{Cause: cause, Reason: reason}).GetFiles() {
				got[q.GetId()] = q.GetDetails()["cause"]
			}
			if !maps.Equal(got, want) {
				t.Errorf("a masked key listing by %q and %s reads %v, want %v", cause, reason, got, want)
			}
		}
		none := list(masked, &v1.ListQuarantinedFilesRequest{Cause: "no_such_cause", Reason: reason, PageSize: 1})
		for _, cause := range []string{"localizer", "awaiting_series"} {
			if got := list(masked, &v1.ListQuarantinedFilesRequest{Cause: cause, Reason: reason, PageSize: 1}); !proto.Equal(got, none) {
				t.Errorf("a masked key listing by %s is answered %v, want the answer of a cause no record has, %v", cause, got, none)
			}
		}
	}
	for cause, id := range ids {
		read := mustCall[*v1.GetQuarantinedFileResponse](t, "get", call(f.as(masked).quarantine.GetQuarantinedFile,
			&v1.GetQuarantinedFileRequest{Tenant: "lab1", Id: id})).GetFile().GetDetails()["cause"]
		if want := map[string]string{"tilt": "tilt"}[cause]; want == "" && read != "not_a_volume" || want != "" && read != want {
			t.Errorf("a masked key reads the record held for %s as %q", cause, read)
		}
		if got := list(f.lab1Reader, &v1.ListQuarantinedFilesRequest{Cause: cause}).GetFiles(); len(got) != 1 || got[0].GetDetails()["cause"] != cause {
			t.Errorf("a key that is not masked listing by %s reads %v", cause, got)
		}
	}
}

// TestMaskedKeyIsNotToldTheAgeTheViewOrTheLabel guards what a masked key reads
// of a series turned down for what its file says: a head outside the proven
// size, which Patient's Age may be the cause of, and one that may hold a head
// not found, which tells a wide field of view or a label of another part. A
// held file reads as a fit too poor, alone, in a listing and under that filter,
// which finds all three, and a filter by a true cause finds nothing. A key that
// is not masked reads the true ones.
func TestMaskedKeyIsNotToldTheAgeTheViewOrTheLabel(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	f.receiving(t)
	ids := map[string]string{}
	for _, cause := range []string{"outside_proven_size", "head_not_found_in_view", "fit_too_poor", "face_left"} {
		id := f.newID()
		q := tenant.QuarantinedFile{ID: id, Reason: tenant.QuarantineDefaceFailed, Receiver: "scanner1", Details: map[string]string{"cause": cause},
			Size: 10, SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", Incoming: "q/" + id, ContentKept: true, Quarantined: f.now()}
		if _, err := f.pipelineOf("lab1").HoldFiles(ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
			t.Fatal(err)
		}
		ids[cause] = id
	}
	masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleOperator))
	read := func(c caller, cause string) map[string]string {
		got := map[string]string{}
		for _, q := range mustCall[*v1.ListQuarantinedFilesResponse](t, "list", call(f.as(c).quarantine.ListQuarantinedFiles,
			&v1.ListQuarantinedFilesRequest{Tenant: "lab1", Cause: cause})).GetFiles() {
			got[q.GetId()] = q.GetDetails()["cause"]
		}
		return got
	}
	size, view, fit, left := ids["outside_proven_size"], ids["head_not_found_in_view"], ids["fit_too_poor"], ids["face_left"]
	for cause, want := range map[string]map[string]string{
		"":                       {size: "fit_too_poor", view: "fit_too_poor", fit: "fit_too_poor", left: "face_left"},
		"fit_too_poor":           {size: "fit_too_poor", view: "fit_too_poor", fit: "fit_too_poor"},
		"outside_proven_size":    {},
		"head_not_found_in_view": {},
		"face_left":              {left: "face_left"},
	} {
		if got := read(masked, cause); !maps.Equal(got, want) {
			t.Errorf("a masked key listing by %q reads %v, want %v", cause, got, want)
		}
	}
	for cause, id := range map[string]string{"outside_proven_size": size, "head_not_found_in_view": view} {
		if got := read(f.lab1Reader, cause); !maps.Equal(got, map[string]string{id: cause}) {
			t.Errorf("a key that is not masked listing by %s reads %v", cause, got)
		}
		one := mustCall[*v1.GetQuarantinedFileResponse](t, "get", call(f.as(masked).quarantine.GetQuarantinedFile,
			&v1.GetQuarantinedFileRequest{Tenant: "lab1", Id: id}))
		if got := one.GetFile().GetDetails()["cause"]; got != "fit_too_poor" {
			t.Errorf("a masked key reads the record of %s alone as %q", cause, got)
		}
	}
}

// TestMaskedSeriesRecordDoesNotTellTheAgeOrTheView guards the record of a
// series archived as it came because its head is outside the proven size, or
// because one that may be in it was not found: a masked key's answer is the
// same as for a fit too poor, the measures left out of all three, and a plain
// key reads the true reason and how well the head fitted.
func TestMaskedSeriesRecordDoesNotTellTheAgeOrTheView(t *testing.T) {
	t.Parallel()
	for reason, overlap := range map[string]float64{"outside_proven_size": 0.95, "head_not_found_in_view": 0, "fit_too_poor": 0.6} {
		t.Run(reason, func(t *testing.T) {
			t.Parallel()
			f := newPlaceFixture(t)
			files, _ := metaFiles(t)
			receiveArchiveVia(t, f, files, func(p tenant.Pipeline) tenant.Pipeline {
				return defacingInjector{Pipeline: p, record: &tenant.SeriesDefacing{Reason: reason, Method: "test", HeadOverlap: overlap, MaskInView: overlap}}
			})
			masked, _ := f.maskedKey(f.onTenant("lab1", master.RoleReader))
			for name, c := range map[string]struct {
				as   caller
				want *v1.Defacing
			}{
				"masked": {masked, &v1.Defacing{Reason: "fit_too_poor", Method: "test"}},
				"plain":  {f.lab1Reader, &v1.Defacing{Reason: reason, Method: "test", HeadOverlap: overlap, MaskInView: overlap}},
			} {
				list := mustCall[*v1.ListSeriesResponse](t, "list series", call(f.as(c.as).catalog.ListSeries, &v1.ListSeriesRequest{Tenant: "lab1", PageSize: 100}))
				if len(list.GetSeries()) == 0 {
					t.Fatal("no series archived")
				}
				for _, s := range list.GetSeries() {
					one := mustCall[*v1.GetSeriesResponse](t, "get series", call(f.as(c.as).catalog.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", Id: s.GetId()}))
					for _, d := range []*v1.Defacing{s.GetDefacing(), one.GetSeries().GetDefacing()} {
						if !proto.Equal(d, c.want) {
							t.Errorf("a %s key is answered %v, want %v", name, d, c.want)
						}
					}
				}
			}
		})
	}
}
