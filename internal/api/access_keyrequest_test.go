// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/api/codes"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// asked is a key request made over the API: its id, its code, and the key
// its asker builds from the id and the secret it kept.
type asked struct {
	id, code string
	key      caller
}

// openKeyRequests lists lab1 in key.request.tenants, as the local operator,
// and moves the clock past the time package access keeps the settings of
// key requests read, so the next keyless call reads them.
func (f *fixture) openKeyRequests(t *testing.T) {
	t.Helper()
	f.setKeyRequestTenants(t, "lab1")
}

// setKeyRequestTenants sets key.request.tenants to value, as the local
// operator, and moves the clock past the time the settings are kept read.
func (f *fixture) setKeyRequestTenants(t *testing.T, value string) {
	t.Helper()
	req := &v1.SetSettingRequest{Setting: &v1.Setting{Name: "key.request.tenants", Scope: installation(), Value: value}}
	if _, err := f.as(local).settings.SetSetting(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	f.advance(6 * time.Second)
}

// askKey asks, as a caller without a key, for a reader key on tenant, and
// fails the test unless the request is made.
func (f *fixture) askKey(t *testing.T, tenant string) asked {
	t.Helper()
	made, err := secret.MakeAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	_, sec, err := secret.ParseAPIKey(made.Key())
	if err != nil {
		t.Fatal(err)
	}
	o := call(f.as(nobody).access.RequestKey, &v1.RequestKeyRequest{
		Tenant: tenant, Role: v1.Role_ROLE_READER, Holder: "Dr. Ada Example",
		Justification: "reading the lab's studies", Hash: made.Hash[:],
	})
	if o.err != nil {
		t.Fatalf("RequestKey: %v", o.err)
	}
	r := o.res.(*v1.RequestKeyResponse)
	if r.GetId() == "" || r.GetCode() == "" || !r.GetExpireTime().IsValid() || r.GetPollInterval().AsDuration() != access.KeyRequestPollInterval {
		t.Fatalf("RequestKey answered %v; want an id, a code, an expiry and the poll interval", r)
	}
	return asked{id: r.GetId(), code: r.GetCode(), key: caller{key: secret.APIKeyPrefix + r.GetId() + "_" + sec}}
}

// approve is a call of ApproveKeyRequest of id with code.
func approve(id, code string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.access.ApproveKeyRequest, &v1.ApproveKeyRequestRequest{Id: id, Code: code})
	}
}

// refuseOne is a call of RefuseKeyRequest of id.
func refuseOne(id string) func(clients) outcome {
	return func(c clients) outcome {
		return call(c.access.RefuseKeyRequest, &v1.RefuseKeyRequestRequest{Id: id, Reason: "not this lab's study"})
	}
}

// listRequests is a call of ListKeyRequests with req.
func listRequests(req *v1.ListKeyRequestsRequest) func(clients) outcome {
	return func(c clients) outcome { return call(c.access.ListKeyRequests, req) }
}

// testListKeyRequests guards ListKeyRequests: a caller without a key is
// unauthenticated; a tenant's admin and the installation's operator are
// denied; a masked admin key is denied as a decider, with its refusal on the
// record; the installation's admin is answered the requests, without codes,
// filtered by state and tenant, and a tenant no tenant has is not found.
func testListKeyRequests(t *testing.T) {
	f := newFixture(t)
	f.openKeyRequests(t)
	first := f.askKey(t, "lab1")
	second := f.askKey(t, "lab1")
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	all := listRequests(&v1.ListKeyRequestsRequest{})
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: all, code: connect.CodeUnauthenticated},
		{name: "a tenant's admin", as: f.lab1Admin, call: all, code: connect.CodePermissionDenied},
		{name: "the installation's operator", as: f.instOperator, call: all, code: connect.CodePermissionDenied},
		{name: "a masked admin", as: masked, call: all, code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision,
			audit: refused()},
		{name: "an unknown tenant", as: f.instAdmin, call: listRequests(&v1.ListKeyRequestsRequest{Tenant: "nolab"}), code: connect.CodeNotFound},
		{name: "every request", as: f.instAdmin, call: all, check: func(t *testing.T, o outcome) {
			got := o.res.(*v1.ListKeyRequestsResponse).GetKeyRequests()
			if len(got) != 2 || got[0].GetId() != first.id || got[1].GetId() != second.id {
				t.Fatalf("listed %v; want the two requests in order of creation", got)
			}
			r := got[0]
			if r.GetTenant() != "lab1" || r.GetRole() != v1.Role_ROLE_READER || r.GetHolder() != "Dr. Ada Example" ||
				r.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING || r.GetAddress() == "" || !r.GetCreateTime().IsValid() {
				t.Errorf("request %v; want what was asked, pending, with its address and time", r)
			}
			if strings.Contains(r.String(), first.code) {
				t.Errorf("a listed request carries its code: %v", r)
			}
		}},
		{name: "refused only", as: f.instAdmin, call: listRequests(&v1.ListKeyRequestsRequest{State: v1.KeyRequestState_KEY_REQUEST_STATE_REFUSED}),
			check: func(t *testing.T, o outcome) {
				if got := o.res.(*v1.ListKeyRequestsResponse).GetKeyRequests(); len(got) != 0 {
					t.Errorf("listed %v; want none refused", got)
				}
			}},
		{name: "a page of one", as: f.instAdmin, call: listRequests(&v1.ListKeyRequestsRequest{PageSize: 1}),
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.ListKeyRequestsResponse)
				if len(r.GetKeyRequests()) != 1 || r.GetNextPageToken() == "" {
					t.Errorf("answered %v; want one request and a next page", r)
				}
			}},
	})
}

// testApproveKeyRequest guards ApproveKeyRequest: a caller without a key is
// unauthenticated; a tenant's admin and the installation's operator are
// denied; a masked admin key is denied as a decider whatever it sends; a
// wrong code is refused and leaves the request pending; the right code makes
// the key the asker builds, which works at once, and the request cannot be
// approved twice.
func testApproveKeyRequest(t *testing.T) {
	f := newFixture(t)
	f.openKeyRequests(t)
	a := f.askKey(t, "lab1")
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	whoAmI := func(c clients) outcome { return call(c.access.WhoAmI, &v1.WhoAmIRequest{}) }
	wrong := "BBBB-BBBB"
	if a.code == wrong {
		wrong = "CCCC-CCCC"
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: approve(a.id, a.code), code: connect.CodeUnauthenticated},
		{name: "a tenant's admin", as: f.lab1Admin, call: approve(a.id, a.code), code: connect.CodePermissionDenied},
		{name: "the installation's operator", as: f.instOperator, call: approve(a.id, a.code), code: connect.CodePermissionDenied},
		{name: "a masked admin", as: masked, call: approve(a.id, a.code), code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision,
			audit: refused()},
		{name: "a masked admin's malformed request", as: masked, call: func(c clients) outcome {
			return call(c.access.ApproveKeyRequest, &v1.ApproveKeyRequestRequest{Id: "not valid", Networks: []string{"no"}})
		}, code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "the key before approval", as: a.key, call: whoAmI, code: connect.CodeUnauthenticated},
		{name: "a wrong code", as: f.instAdmin, call: approve(a.id, wrong), code: connect.CodeFailedPrecondition},
		{name: "an unknown request", as: f.instAdmin, call: approve("nokey0000000", a.code), code: connect.CodeNotFound},
		{name: "the right code", as: f.instAdmin, call: approve(a.id, a.code), check: func(t *testing.T, o outcome) {
			k := o.res.(*v1.ApproveKeyRequestResponse).GetKey()
			if k.GetId() != a.id || k.GetHolder() != "Dr. Ada Example" || !k.GetExpireTime().IsValid() {
				t.Errorf("key %v; want the request's id and holder, with an expiry", k)
			}
			if len(k.GetGrants()) != 1 || k.GetGrants()[0].GetRole() != v1.Role_ROLE_READER {
				t.Errorf("grants %v; want the one reader grant asked for", k.GetGrants())
			}
		}},
		{name: "the approved key works", as: a.key, call: whoAmI},
		{name: "approved twice", as: f.instAdmin, call: approve(a.id, a.code), code: connect.CodeFailedPrecondition},
	})
}

// testRefuseKeyRequest guards RefuseKeyRequest: a caller without a key is
// unauthenticated; a tenant's admin and the installation's operator are
// denied; a masked admin key is denied as a decider; a request without an id
// or all_pending, or with both, or a tenant without all_pending, is invalid;
// one request is refused and its asker is answered the reason; every pending
// request is refused at once and counted; and a refused request cannot be
// approved.
func testRefuseKeyRequest(t *testing.T) {
	f := newFixture(t)
	f.openKeyRequests(t)
	one := f.askKey(t, "lab1")
	two := f.askKey(t, "lab1")
	three := f.askKey(t, "lab1")
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	refuse := func(req *v1.RefuseKeyRequestRequest) func(clients) outcome {
		return func(c clients) outcome { return call(c.access.RefuseKeyRequest, req) }
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: refuseOne(one.id), code: connect.CodeUnauthenticated},
		{name: "a tenant's admin", as: f.lab1Admin, call: refuseOne(one.id), code: connect.CodePermissionDenied},
		{name: "the installation's operator", as: f.instOperator, call: refuseOne(one.id), code: connect.CodePermissionDenied},
		{name: "a masked admin", as: masked, call: refuseOne(one.id), code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision,
			audit: refused()},
		{name: "a masked admin's malformed request", as: masked, call: refuse(&v1.RefuseKeyRequestRequest{}),
			code: connect.CodePermissionDenied, msg: access.MessageMaskedDecision},
		{name: "neither id nor all", as: f.instAdmin, call: refuse(&v1.RefuseKeyRequestRequest{Reason: "r"}), code: connect.CodeInvalidArgument},
		{name: "id and all", as: f.instAdmin, call: refuse(&v1.RefuseKeyRequestRequest{Id: one.id, AllPending: true, Reason: "r"}), code: connect.CodeInvalidArgument},
		{name: "a tenant without all", as: f.instAdmin, call: refuse(&v1.RefuseKeyRequestRequest{Id: one.id, Tenant: "lab1", Reason: "r"}), code: connect.CodeInvalidArgument},
		{name: "one", as: f.instAdmin, call: refuseOne(one.id), check: func(t *testing.T, o outcome) {
			if n := o.res.(*v1.RefuseKeyRequestResponse).GetRefused(); n != 1 {
				t.Errorf("refused %d; want 1", n)
			}
		}},
		{name: "the asker sees the reason", as: one.key, call: func(c clients) outcome {
			return call(c.access.KeyRequestStatus, &v1.KeyRequestStatusRequest{})
		}, check: func(t *testing.T, o outcome) {
			r := o.res.(*v1.KeyRequestStatusResponse)
			if r.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_REFUSED || r.GetReason() != "not this lab's study" || r.GetCode() != "" {
				t.Errorf("status %v; want refused with its reason and no code", r)
			}
		}},
		{name: "one again", as: f.instAdmin, call: refuseOne(one.id), code: connect.CodeFailedPrecondition},
		{name: "a refused one approved", as: f.instAdmin, call: approve(one.id, one.code), code: connect.CodeFailedPrecondition},
		{name: "every pending one", as: f.instAdmin, call: refuse(&v1.RefuseKeyRequestRequest{AllPending: true, Tenant: "lab1", Reason: "a flood"}),
			check: func(t *testing.T, o outcome) {
				if n := o.res.(*v1.RefuseKeyRequestResponse).GetRefused(); n != 2 {
					t.Errorf("refused %d; want the two still pending", n)
				}
			}},
		{name: "the others are refused", as: f.instAdmin, call: approve(two.id, two.code), code: connect.CodeFailedPrecondition},
		{name: "the third is refused", as: f.instAdmin, call: approve(three.id, three.code), code: connect.CodeFailedPrecondition},
	})
}

// TestKeyRequestJourney guards the two keyless calls through the API: with
// requests off, both answer as a call without a key; with lab1 listed, a
// caller without a key asks and is answered an id, a code and the poll
// interval; its status is pending with the same code; a poll sooner than the
// interval is RESOURCE_EXHAUSTED with RFC 8628's slow_down and a
// google.rpc.RetryInfo of the interval; after the admin approves with the
// code, the status is approved with no code; a role the contract does not
// name, or admin, is refused as not valid.
func TestKeyRequestJourney(t *testing.T) {
	f := newFixture(t)
	status := func(c caller) outcome {
		return call(f.as(c).access.KeyRequestStatus, &v1.KeyRequestStatusRequest{})
	}
	ask := &v1.RequestKeyRequest{Tenant: "lab1", Role: v1.Role_ROLE_READER, Holder: "h", Justification: "j", Hash: make([]byte, 32)}

	if o := call(f.as(nobody).access.RequestKey, ask); o.code() != connect.CodeUnauthenticated || o.message() != access.MessageUnauthenticated {
		t.Fatalf("RequestKey with requests off: %v; want the answer of a call without a key", o.err)
	}
	if o := status(f.lab1Reader); o.code() != connect.CodeUnauthenticated || o.message() != access.MessageUnauthenticated {
		t.Fatalf("KeyRequestStatus with requests off: %v; want the answer of a call without a key", o.err)
	}

	f.openKeyRequests(t)
	a := f.askKey(t, "lab1")
	o := status(a.key)
	if o.err != nil {
		t.Fatalf("status: %v", o.err)
	}
	if r := o.res.(*v1.KeyRequestStatusResponse); r.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_PENDING || r.GetCode() != a.code ||
		r.GetTenant() != "lab1" || r.GetRole() != v1.Role_ROLE_READER || r.GetPollInterval().AsDuration() != access.KeyRequestPollInterval {
		t.Fatalf("status %v; want pending with the code %s", r, a.code)
	}

	o = status(a.key)
	if o.code() != connect.CodeResourceExhausted || !strings.HasPrefix(o.message(), "slow_down") {
		t.Fatalf("a poll at once: %v; want RESOURCE_EXHAUSTED slow_down", o.err)
	}
	var ce *connect.Error
	if !errors.As(o.err, &ce) {
		t.Fatalf("a poll at once: %T is not a Connect error", o.err)
	}
	if delay, has := codes.RetryOfError(ce); !has || delay != access.KeyRequestPollInterval {
		t.Errorf("slow_down carries RetryInfo %v (present %v); want %v", delay, has, access.KeyRequestPollInterval)
	}

	if o := call(f.as(f.instAdmin).access.ApproveKeyRequest, &v1.ApproveKeyRequestRequest{
		Id: a.id, Code: a.code, ExpireAfter: durationpb.New(24 * time.Hour),
	}); o.err != nil {
		t.Fatalf("approve: %v", o.err)
	}
	f.advance(access.KeyRequestPollInterval + time.Second)
	o = status(a.key)
	if o.err != nil {
		t.Fatalf("status after approval: %v", o.err)
	}
	if r := o.res.(*v1.KeyRequestStatusResponse); r.GetState() != v1.KeyRequestState_KEY_REQUEST_STATE_APPROVED || r.GetCode() != "" {
		t.Errorf("status after approval %v; want approved without a code", r)
	}

	for _, role := range []v1.Role{v1.Role_ROLE_ADMIN, v1.Role_ROLE_UNSPECIFIED, v1.Role(99)} {
		bad := &v1.RequestKeyRequest{Tenant: "lab1", Role: role, Holder: "h", Justification: "j", Hash: make([]byte, 32)}
		if o := call(f.as(nobody).access.RequestKey, bad); o.code() != connect.CodeInvalidArgument {
			t.Errorf("RequestKey of role %v: %v; want INVALID_ARGUMENT", role, o.err)
		}
	}
}

// TestKeylessCallUnmarked guards that a keyless call reaching its handler
// without the server's mark, by a path that did not judge it, is refused as
// INTERNAL and logged, never served.
func TestKeylessCallUnmarked(t *testing.T) {
	f := newFixture(t)
	f.openKeyRequests(t)
	f.keylessUnmarked.Store(true)
	o := call(f.as(nobody).access.RequestKey, &v1.RequestKeyRequest{Tenant: "lab1", Role: v1.Role_ROLE_READER, Holder: "h", Justification: "j", Hash: make([]byte, 32)})
	if o.code() != connect.CodeInternal {
		t.Errorf("an unmarked RequestKey: %v; want INTERNAL", o.err)
	}
	if o := call(f.as(nobody).access.KeyRequestStatus, &v1.KeyRequestStatusRequest{}); o.code() != connect.CodeInternal {
		t.Errorf("an unmarked KeyRequestStatus: %v; want INTERNAL", o.err)
	}
	if !strings.Contains(f.log.String(), "without the server's mark") {
		t.Error("the unmarked call was not logged")
	}
}
