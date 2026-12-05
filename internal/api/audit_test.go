// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// testListAuditEntries guards ListAuditEntries: admin on the scope asked
// for; the installation's log or the tenant's, newest first; each filter,
// the reads left out and one request's entries among them; each entry's
// read, seq and sealed; paging with its limits; each invalid filter; the
// listing recorded in the log it read, with its filters.
func testListAuditEntries(t *testing.T) {
	f := settingsFixture(t)
	// A hundred and fifty entries in the installation's log, so the default
	// page of 100 shows.
	var many []master.AuditEntry
	for range 150 {
		many = append(many, master.AuditEntry{ID: f.newID(), Time: f.now(), Method: "test.fill", Outcome: master.OutcomeRefused, KeyID: f.noGrantID})
	}
	if err := f.master.AppendAudit(ctx, many...); err != nil {
		t.Fatal(err)
	}
	call(f.as(f.lab1Admin).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testRetention, Scope: tenantScope("lab1"), Value: "30d"}})
	list := func(r *v1.ListAuditEntriesRequest) func(clients) outcome {
		return func(c clients) outcome { return call(c.audit.ListAuditEntries, r) }
	}
	count := func(want int) func(t *testing.T, o outcome) {
		return func(t *testing.T, o outcome) {
			if got := len(o.res.(*v1.ListAuditEntriesResponse).GetEntries()); got != want {
				t.Errorf("%d entries, want %d", got, want)
			}
		}
	}
	at := func(d time.Duration) *timestamppb.Timestamp { return timestamppb.New(t0.Add(d)) }
	var token, setID string
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: list(&v1.ListAuditEntriesRequest{Scope: installation()}), code: connect.CodeUnauthenticated},
		{name: "installation, just below the role", as: f.instOperator, call: list(&v1.ListAuditEntriesRequest{Scope: installation()}), code: connect.CodePermissionDenied},
		{name: "installation, at the role, the default page", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation()}),
			audit: &wantAudit{outcome: master.OutcomeDone, details: map[string]string{"scope": "installation"}},
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.ListAuditEntriesResponse)
				token = r.GetNextPageToken()
				es := r.GetEntries()
				if len(es) != 100 || token == "" {
					t.Fatalf("%d entries, token %q", len(es), token)
				}
				for i := 1; i < len(es); i++ {
					if es[i].GetTime().AsTime().After(es[i-1].GetTime().AsTime()) {
						t.Errorf("not newest first at %d", i)
					}
				}
			}},
		{name: "the next page", as: f.instAdmin, call: func(c clients) outcome {
			return list(&v1.ListAuditEntriesRequest{Scope: installation(), PageToken: token})(c)
		}},
		{name: "the token with another filter", as: f.instAdmin, call: func(c clients) outcome {
			return list(&v1.ListAuditEntriesRequest{Scope: installation(), Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE, PageToken: token})(c)
		}, code: connect.CodeInvalidArgument, msg: "page_token"},
		{name: "by key and outcome", as: f.instAdmin,
			call:  list(&v1.ListAuditEntriesRequest{Scope: installation(), KeyId: f.noGrantID, Outcome: v1.AuditOutcome_AUDIT_OUTCOME_REFUSED, PageSize: 1000}),
			audit: &wantAudit{outcome: master.OutcomeDone, details: map[string]string{"key_id": f.noGrantID, "outcome": "refused"}},
			check: count(150)},
		{name: "by time", as: f.instAdmin,
			call:  list(&v1.ListAuditEntriesRequest{Scope: installation(), StartTime: at(0), EndTime: at(time.Hour), PageSize: 1000}),
			audit: &wantAudit{outcome: master.OutcomeDone, details: map[string]string{"start_time": "*", "end_time": "*"}}},
		{name: "a time before every entry", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), EndTime: at(-time.Hour)}), check: count(0)},
		{name: "end not after start", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), StartTime: at(time.Hour), EndTime: at(time.Hour)}),
			code: connect.CodeInvalidArgument, msg: "end_time", audit: failed("end_time")},
		{name: "a time before 1970", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), StartTime: timestamppb.New(time.Date(1969, 1, 1, 0, 0, 0, 0, time.UTC))}),
			code: connect.CodeInvalidArgument, msg: "start_time"},
		{name: "a timestamp that is not valid", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), EndTime: &timestamppb.Timestamp{Nanos: -1}}),
			code: connect.CodeInvalidArgument, msg: "end_time"},
		{name: "an unknown outcome", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), Outcome: v1.AuditOutcome(9)}),
			code: connect.CodeInvalidArgument, msg: "outcome"},
		{name: "a malformed key id", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), KeyId: "a b"}),
			code: connect.CodeInvalidArgument, msg: "key_id"},
		{name: "page_size at 1000", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), PageSize: 1000})},
		{name: "page_size at 1001", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), PageSize: 1001}), code: connect.CodeInvalidArgument, msg: "page_size"},
		{name: "page_token at 1025 bytes", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), PageToken: strings.Repeat("t", 1025)}), code: connect.CodeInvalidArgument, msg: "page_token"},
		{name: "no scope", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{}), code: connect.CodeInvalidArgument, msg: "scope"},
		{name: "tenant, an installation admin", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1")}), code: connect.CodePermissionDenied},
		{name: "tenant, just below the role", as: f.lab1Operator, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1")}), code: connect.CodePermissionDenied},
		{name: "tenant, at the role", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1")}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1", details: map[string]string{"scope": "tenant/lab1"}},
			check: func(t *testing.T, o outcome) {
				es := o.res.(*v1.ListAuditEntriesResponse).GetEntries()
				if len(es) == 0 || es[0].GetMethod() != "/nopacs.v1.SettingsService/SetSetting" || es[0].GetTenant() != "lab1" || es[0].GetObject() != testRetention {
					t.Errorf("the tenant's log starts with %v", es)
				}
			}},
		{name: "tenant, the listing is in its log", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), Outcome: v1.AuditOutcome_AUDIT_OUTCOME_DONE}),
			check: func(t *testing.T, o outcome) {
				es := o.res.(*v1.ListAuditEntriesResponse).GetEntries()
				if len(es) == 0 || es[0].GetMethod() != "/nopacs.v1.AuditService/ListAuditEntries" {
					t.Errorf("the newest entry is not the last listing: %v", es)
				}
			}},
		{name: "tenant, a read is marked read", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1")}),
			check: func(t *testing.T, o outcome) {
				for _, e := range o.res.(*v1.ListAuditEntriesResponse).GetEntries() {
					want := e.GetMethod() == "/nopacs.v1.AuditService/ListAuditEntries" && e.GetOutcome() == v1.AuditOutcome_AUDIT_OUTCOME_DONE
					if e.GetRead() != want || e.GetSealed() || e.GetSeq() != 0 {
						t.Errorf("%s %s: read %v, sealed %v, seq %d", e.GetMethod(), e.GetOutcome(), e.GetRead(), e.GetSealed(), e.GetSeq())
					}
				}
			}},
		{name: "tenant, without the reads", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ExcludeReads: true}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"exclude_reads": "true"}},
			check: func(t *testing.T, o outcome) {
				es := o.res.(*v1.ListAuditEntriesResponse).GetEntries()
				if len(es) == 0 {
					t.Fatal("no entries: the setting's change is not a read")
				}
				for _, e := range es {
					if e.GetRead() {
						t.Errorf("a read is listed: %v", e)
					}
				}
				if es[0].GetMethod() != "/nopacs.v1.SettingsService/SetSetting" {
					t.Errorf("the newest entry that is not a read is %v", es[0])
				}
				setID = es[0].GetRequestId()
			}},
		{name: "tenant, one request's entries", as: f.lab1Admin, call: func(c clients) outcome {
			return list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), RequestId: setID})(c)
		}, check: func(t *testing.T, o outcome) {
			es := o.res.(*v1.ListAuditEntriesResponse).GetEntries()
			if len(es) != 1 || es[0].GetRequestId() != setID || es[0].GetMethod() != "/nopacs.v1.SettingsService/SetSetting" {
				t.Errorf("the entries of request %s: %v", setID, es)
			}
		}},
		{name: "a request id past its bound", as: f.instAdmin, call: list(&v1.ListAuditEntriesRequest{Scope: installation(), RequestId: strings.Repeat("r", 257)}),
			code: connect.CodeInvalidArgument, msg: "request_id"},
		{name: "tenant, page_size at 1001", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), PageSize: 1001}),
			code: connect.CodeInvalidArgument, msg: "page_size", audit: inTenant("lab1", master.OutcomeFailed)},
		{name: "no such tenant, may list", as: local, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("nolab")}), code: connect.CodeNotFound},
		{name: "no such tenant, no right to know", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("nolab")}), code: connect.CodePermissionDenied},
		{name: "a tenant that is not ready", as: local, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("down")}), code: connect.CodeUnavailable, audit: inMasterRerouted("down")},
	})

	// Who asked for one patient, study or series: reads of series the
	// tenant does not hold still record the labels they named, so the
	// prefix finds pat-1's by whole labels and never pat-10's.
	for _, p := range []string{"pat-1", "pat-10"} {
		call(f.as(f.lab1Reader).catalog.GetSeries, &v1.GetSeriesRequest{Tenant: "lab1", PatientLabel: p, StudyLabel: "st-1", SeriesLabel: "se-1"})
	}
	// A read's entry is written in a batch; the listing reads what is
	// written.
	f.flush()
	objects := func(want ...string) func(t *testing.T, o outcome) {
		return func(t *testing.T, o outcome) {
			var got []string
			for _, e := range o.res.(*v1.ListAuditEntriesResponse).GetEntries() {
				got = append(got, e.GetObject())
			}
			if strings.Join(got, ",") != strings.Join(want, ",") {
				t.Errorf("objects %v, want %v", got, want)
			}
		}
	}
	f.run(t, []tcase{
		{name: "by object prefix, a patient", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ObjectPrefix: "pat-1"}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"object_prefix": "pat-1"}},
			check: objects("pat-1/st-1/se-1")},
		{name: "by object prefix, a series", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ObjectPrefix: "pat-10/st-1/se-1"}),
			check: objects("pat-10/st-1/se-1")},
		{name: "by method, its short form", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), Method: "CatalogService/GetSeries"}),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, details: map[string]string{"method": "/nopacs.v1.CatalogService/GetSeries"}},
			check: objects("pat-10/st-1/se-1", "pat-1/st-1/se-1")},
		{name: "by object prefix and another method", as: f.lab1Admin,
			call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ObjectPrefix: "pat-1", Method: "/nopacs.v1.DataService/ReadFiles"}), check: objects()},
		{name: "an object prefix ending in /", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ObjectPrefix: "pat-1/"}),
			code: connect.CodeInvalidArgument, msg: "object_prefix"},
		{name: "an object prefix of four labels", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ObjectPrefix: "a/b/c/d"}),
			code: connect.CodeInvalidArgument, msg: "object_prefix"},
		{name: "an object prefix that is no label", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), ObjectPrefix: "pat 1"}),
			code: connect.CodeInvalidArgument, msg: "object_prefix", audit: &wantAudit{log: "lab1", outcome: master.OutcomeFailed, details: map[string]string{"object_prefix": "invalid"}}},
		{name: "a method with a control byte", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), Method: "a\tb"}),
			code: connect.CodeInvalidArgument, msg: "method"},
		{name: "a method past its bound", as: f.lab1Admin, call: list(&v1.ListAuditEntriesRequest{Scope: tenantScope("lab1"), Method: strings.Repeat("m", 257)}),
			code: connect.CodeInvalidArgument, msg: "method"},
	})
}
