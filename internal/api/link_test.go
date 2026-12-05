// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// testMakeLinks guards MakeLinks: a reader gets one signed link for each
// instance of a series (or for the one named), each with its length and
// digest, all ending together; a link's lifetime, page size and token are
// bounded; a caller without a grant on the tenant is refused; and the
// entry in the tenant's log counts the links without holding a token.
func testMakeLinks(t *testing.T) {
	f := newPlaceFixture(t)
	files, _ := metaFiles(t)
	a := receiveArchive(t, f, files)
	path := a.seriesList(t)[0]
	held := a.held(t, path)
	req := func(mod func(*v1.MakeLinksRequest)) func(caller) outcome {
		return func(c caller) outcome {
			r := &v1.MakeLinksRequest{Tenant: "lab1", PatientLabel: path.Patient, StudyLabel: path.Study, SeriesLabel: path.Series}
			mod(r)
			return call(f.as(c).data.MakeLinks, r)
		}
	}
	none := func(*v1.MakeLinksRequest) {}
	for _, c := range []struct {
		name string
		as   caller
		do   func(caller) outcome
		code connect.Code
		msg  string
	}{
		{"without a key", nobody, req(none), connect.CodeUnauthenticated, ""},
		{"without a grant", f.noGrant, req(none), connect.CodePermissionDenied, ""},
		{"a grant on another tenant", f.lab2Admin, req(none), connect.CodePermissionDenied, ""},
		{"a series that is not there", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.SeriesLabel = "nothere" }), connect.CodeNotFound, "no series"},
		{"an instance that is not there", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.InstanceId = "1.2.3.4.5" }), connect.CodeNotFound, "no instance"},
		{"an instance id that is not a UID", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.InstanceId = "../x" }), connect.CodeInvalidArgument, "instance_id"},
		{"no patient", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.PatientLabel = "" }), connect.CodeInvalidArgument, "patient_label"},
		{"a label that is not one", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.SeriesLabel = "Smith^John" }), connect.CodeInvalidArgument, "label"},
		{"a lifetime under a second", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.Lifetime = durationpb.New(time.Millisecond) }), connect.CodeInvalidArgument, "lifetime"},
		{"a lifetime over the setting", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.Lifetime = durationpb.New(24 * time.Hour) }), connect.CodeInvalidArgument, "lifetime"},
		{"a negative page size", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.PageSize = -1 }), connect.CodeInvalidArgument, "page_size"},
		{"a page size over 1000", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.PageSize = 1001 }), connect.CodeInvalidArgument, "page_size"},
		{"a page token that is not one", f.lab1Reader, req(func(r *v1.MakeLinksRequest) { r.PageToken = "x" }), connect.CodeInvalidArgument, "page_token"},
	} {
		o := c.do(c.as)
		if o.code() != c.code || !strings.Contains(o.message(), c.msg) {
			t.Errorf("%s: %v, want %v with %q", c.name, o.err, c.code, c.msg)
		}
	}

	o := req(func(r *v1.MakeLinksRequest) { r.Lifetime = durationpb.New(time.Minute) })(f.lab1Reader)
	res := mustCall[*v1.MakeLinksResponse](t, "the series", o)
	if len(res.GetLinks()) != len(held) || res.GetExpireTime() == nil {
		t.Fatalf("got %d links for %d instances, ends %v", len(res.GetLinks()), len(held), res.GetExpireTime())
	}
	for _, l := range res.GetLinks() {
		if !strings.HasPrefix(l.GetUrl(), "/tenants/lab1/instances/"+path.Patient+"/"+path.Study+"/"+path.Series+"/"+l.GetInstanceId()+"?link=") ||
			len(l.GetSha256()) != 64 || l.GetLength() < 1 {
			t.Errorf("a link: %v", l)
		}
	}
	f.checkAudit(t, "MakeLinks", o.requestID, wantAudit{log: "lab1", outcome: master.OutcomeDone, tenant: "lab1",
		object:  path.Patient + "/" + path.Study + "/" + path.Series,
		details: map[string]string{"links": strconv.Itoa(len(held)), "lifetime_seconds": "60"}})
	for _, en := range f.tenantLog("lab1") {
		for k, v := range en.Details {
			for _, l := range res.GetLinks() {
				if v != "" && strings.Contains(l.GetUrl(), v) && len(v) > 20 {
					t.Errorf("an entry's detail %s holds a link's token", k)
				}
			}
		}
	}

	// One instance, and the pages of a series.
	one := mustCall[*v1.MakeLinksResponse](t, "an instance", req(func(r *v1.MakeLinksRequest) { r.InstanceId = held[0].SOPInstanceUID })(f.lab1Reader))
	if len(one.GetLinks()) != 1 || one.GetLinks()[0].GetInstanceId() != held[0].SOPInstanceUID {
		t.Errorf("an instance: %v", one.GetLinks())
	}
	if len(held) > 1 {
		page := mustCall[*v1.MakeLinksResponse](t, "a page", req(func(r *v1.MakeLinksRequest) { r.PageSize = 1 })(f.lab1Reader))
		if len(page.GetLinks()) != 1 || page.GetNextPageToken() == "" {
			t.Errorf("a page of one: %d links, token %q", len(page.GetLinks()), page.GetNextPageToken())
		}
	}
}
