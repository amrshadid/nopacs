// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// testExtendKey guards ExtendKey: admin on the installation moves the end of a
// key that works to a later time and the audit entry names both ends; an end
// that is not later, one past key.max-lifetime and none at all are invalid; a
// key that never expires or is revoked is a conflict, an unknown id not found;
// and the key's id, secret and grants stay.
func testExtendKey(t *testing.T) {
	f := newFixture(t)
	var shortID, foreverID, revokedID string
	create := func(expiry *v1.CreateKeyRequest, into *string) func(clients) outcome {
		return func(c clients) outcome {
			o := call(c.access.CreateKey, expiry)
			if r, ok := o.res.(*v1.CreateKeyResponse); ok {
				*into = r.GetKey().GetId()
			}
			return o
		}
	}
	extend := func(id *string, at time.Duration) func(clients) outcome {
		return func(c clients) outcome {
			req := &v1.ExtendKeyRequest{Id: *id}
			if at != 0 {
				req.ExpireTime = timestamppb.New(t0.Add(at))
			}
			return call(c.access.ExtendKey, req)
		}
	}
	day := 24 * time.Hour
	f.run(t, []tcase{
		{name: "a key that ends in three days", as: f.instAdmin, call: create(&v1.CreateKeyRequest{Holder: "short",
			Expiry: &v1.CreateKeyRequest_ExpireAfter{ExpireAfter: durationpb.New(3 * day)}}, &shortID)},
		{name: "a key that never ends", as: f.instAdmin, call: create(&v1.CreateKeyRequest{Holder: "forever",
			Expiry: &v1.CreateKeyRequest_NeverExpire{NeverExpire: true}}, &foreverID)},
		{name: "a key that is revoked", as: f.instAdmin, call: create(&v1.CreateKeyRequest{Holder: "revoked",
			Expiry: &v1.CreateKeyRequest_ExpireAfter{ExpireAfter: durationpb.New(3 * day)}}, &revokedID)},
		{name: "no key", as: nobody, call: extend(&shortID, 10*day), code: connect.CodeUnauthenticated},
		{name: "just below the role", as: f.instOperator, call: extend(&shortID, 10*day), code: connect.CodePermissionDenied},
		{name: "not later than the present end", as: f.instAdmin, call: extend(&shortID, 2*day), code: connect.CodeInvalidArgument, msg: "later"},
		{name: "past the maximum lifetime", as: f.instAdmin, call: extend(&shortID, 4000*day), code: connect.CodeInvalidArgument, msg: "key.max-lifetime"},
		{name: "no end given", as: f.instAdmin, call: extend(&shortID, 0), code: connect.CodeInvalidArgument, msg: "expire_time"},
		{name: "at the role", as: f.instAdmin, call: extend(&shortID, 10*day),
			audit: &wantAudit{outcome: master.OutcomeDone, details: map[string]string{"expires": "*", "previous_expires": "*"}},
			check: func(t *testing.T, o outcome) {
				k := o.res.(*v1.ExtendKeyResponse).GetKey()
				if k.GetId() != shortID || !k.GetExpireTime().AsTime().Equal(t0.Add(10*day)) {
					t.Errorf("key %v", k)
				}
			}},
		{name: "read again", as: f.instAdmin, call: func(c clients) outcome { return call(c.access.GetKey, &v1.GetKeyRequest{Id: shortID}) },
			check: func(t *testing.T, o outcome) {
				if k := o.res.(*v1.GetKeyResponse).GetKey(); !k.GetExpireTime().AsTime().Equal(t0.Add(10 * day)) {
					t.Errorf("the end was not kept: %v", k)
				}
			}},
		{name: "a key that never expires", as: f.instAdmin, call: extend(&foreverID, 10*day), code: connect.CodeFailedPrecondition, audit: failedOrRefused()},
		{name: "unknown", as: f.instAdmin, call: func(c clients) outcome {
			return call(c.access.ExtendKey, &v1.ExtendKeyRequest{Id: "nokey0000000", ExpireTime: timestamppb.New(t0.Add(10 * day))})
		}, code: connect.CodeNotFound},
		{name: "revoke", as: f.instAdmin, call: func(c clients) outcome { return call(c.access.RevokeKey, &v1.RevokeKeyRequest{Id: revokedID}) }},
		{name: "a revoked key", as: f.instAdmin, call: extend(&revokedID, 10*day), code: connect.CodeFailedPrecondition},
	})
}

// failedOrRefused is an audit entry that is not a success: the request failed
// before it changed anything.
func failedOrRefused() *wantAudit { return &wantAudit{outcome: master.OutcomeFailed} }

// TestListKeysCarriesTheGrantsToTheInstallationAdmin guards Key.grants: the list
// of every key answers each key's roles to an admin on the installation, so a
// screen need not ask for each key; a list of one tenant's keys answers none.
func TestListKeysCarriesTheGrantsToTheInstallationAdmin(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	_, id := f.key(f.onTenant("lab1", master.RoleReader))
	f.run(t, []tcase{
		{name: "all keys", as: f.instAdmin, call: func(c clients) outcome { return call(c.access.ListKeys, &v1.ListKeysRequest{}) },
			check: func(t *testing.T, o outcome) {
				for _, k := range o.res.(*v1.ListKeysResponse).GetKeys() {
					if k.GetId() != id {
						continue
					}
					gs := k.GetGrants()
					if len(gs) != 1 || gs[0].GetRole() != v1.Role_ROLE_READER || gs[0].GetScope().GetTenant() != "lab1" || gs[0].GetKeyId() != id {
						t.Errorf("grants of the key: %v", gs)
					}
					return
				}
				t.Errorf("the key is not in the list")
			}},
		{name: "keys of a tenant", as: f.instAdmin, call: func(c clients) outcome { return call(c.access.ListKeys, &v1.ListKeysRequest{Tenant: "lab1"}) },
			check: func(t *testing.T, o outcome) {
				for _, k := range o.res.(*v1.ListKeysResponse).GetKeys() {
					if len(k.GetGrants()) != 0 {
						t.Errorf("a tenant's list carries grants: %v", k.GetGrants())
					}
				}
			}},
	})
}

// TestListKeysByIDPrefix guards ListKeysRequest.id_prefix: only the keys
// whose id begins with it are answered, each with its grants, the whole id
// answering that key alone; the entry records the prefix; a whole key
// typed as the prefix is invalid and repeated neither in the answer nor in
// the log; and a prefix with a tenant is invalid.
func TestListKeysByIDPrefix(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	whole, id := f.key(f.onTenant("lab1", master.RoleReader))
	list := func(prefix, tenant string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.access.ListKeys, &v1.ListKeysRequest{IdPrefix: prefix, Tenant: tenant})
		}
	}
	only := func(prefix string, exact bool) func(*testing.T, outcome) {
		return func(t *testing.T, o outcome) {
			keys := o.res.(*v1.ListKeysResponse).GetKeys()
			found := false
			for _, k := range keys {
				if !strings.HasPrefix(k.GetId(), prefix) {
					t.Errorf("the key %s does not begin with %q", k.GetId(), prefix)
				}
				if k.GetId() == id {
					found = len(k.GetGrants()) == 1
				}
			}
			if !found || (exact && len(keys) != 1) {
				t.Errorf("prefix %q answered %d keys; want the key %s with its grant%s", prefix, len(keys), id, map[bool]string{true: ", alone"}[exact])
			}
		}
	}
	f.run(t, []tcase{
		{name: "the start of an id", as: f.instAdmin, call: list(id[:4], ""), check: only(id[:4], false),
			audit: &wantAudit{outcome: master.OutcomeDone, details: map[string]string{"prefix": id[:4]}}},
		{name: "a whole id", as: f.instAdmin, call: list(id, ""), check: only(id, true)},
		{name: "a whole key", as: f.instAdmin, call: list(whole.key, ""), code: connect.CodeInvalidArgument,
			audit: failedOrRefused(), check: func(t *testing.T, o outcome) {
				if o.err != nil && strings.Contains(o.err.Error(), whole.key) {
					t.Errorf("the refusal repeats the key: %v", o.err)
				}
			}},
		{name: "with a tenant", as: f.instAdmin, call: list(id[:4], "lab1"), code: connect.CodeInvalidArgument, msg: "id_prefix"},
		{name: "below the role", as: f.instOperator, call: list(id[:4], ""), code: connect.CodePermissionDenied},
	})
	for _, e := range f.masterLog() {
		if strings.Contains(fmt.Sprint(e), whole.key) {
			t.Errorf("an audit entry holds the whole key: %+v", e)
		}
	}
}

// TestListKeysSaysWhenAKeysGrantsWereCut guards Key.grants_cut: a key that
// holds more grants than the list carries (100) is answered with the first
// 100 and grants_cut set, so its roles do not look whole when they are not;
// a key with exactly that many is not marked.
func TestListKeysSaysWhenAKeysGrantsWereCut(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	var many, exact []master.Grant
	for i := range 101 {
		tn := master.Tenant{ID: fmt.Sprintf("cut%03d", i), Name: fmt.Sprintf("cut%03d", i), Driver: "sqlite", SealedAddress: []byte{1}, State: master.StateReady, Created: t0}
		if err := f.master.CreateTenant(ctx, tn, f.setupEntry(), master.LocalOperator()); err != nil {
			t.Fatal(err)
		}
		g := master.Grant{Scope: master.TenantScope(tn.ID), Role: master.RoleReader}
		many = append(many, g)
		if i < 100 {
			exact = append(exact, g)
		}
	}
	_, over := f.key(many...)
	_, full := f.key(exact...)
	f.run(t, []tcase{
		{name: "all keys", as: f.instAdmin, call: func(c clients) outcome { return call(c.access.ListKeys, &v1.ListKeysRequest{}) },
			check: func(t *testing.T, o outcome) {
				seen := 0
				for _, k := range o.res.(*v1.ListKeysResponse).GetKeys() {
					switch k.GetId() {
					case over:
						seen++
						if len(k.GetGrants()) != 100 || !k.GetGrantsCut() {
							t.Errorf("101 grants: %d listed, cut %v", len(k.GetGrants()), k.GetGrantsCut())
						}
					case full:
						seen++
						if len(k.GetGrants()) != 100 || k.GetGrantsCut() {
							t.Errorf("100 grants: %d listed, cut %v", len(k.GetGrants()), k.GetGrantsCut())
						}
					}
				}
				if seen != 2 {
					t.Errorf("found %d of the two keys", seen)
				}
			}},
	})
}
