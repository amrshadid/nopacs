// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// TestCreateKeyWithGrants guards CreateKey's grants: the key is made with
// every grant asked for, answered with them, and works on its tenant at
// once; a grant on a tenant that does not exist, and an admin grant from a
// masked caller, make no key at all (the list of keys does not grow, and
// the holder is in no key); a grant naming a key id, two grants on one
// scope and writer on the installation are refused as invalid; the entry
// names the grants.
func TestCreateKeyWithGrants(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	create := func(holder string, isMasked bool, grants ...*v1.Grant) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.access.CreateKey, &v1.CreateKeyRequest{Holder: holder, Masked: isMasked, Grants: grants})
		}
	}
	grant := func(scope *v1.Scope, role v1.Role) *v1.Grant { return &v1.Grant{Scope: scope, Role: role} }
	keyCount := func() int {
		t.Helper()
		res := mustCall[*v1.ListKeysResponse](t, "list keys", call(f.as(local).access.ListKeys, &v1.ListKeysRequest{PageSize: 1000}))
		return len(res.GetKeys())
	}
	holderMade := func(holder string) bool {
		res := mustCall[*v1.ListKeysResponse](t, "list keys", call(f.as(local).access.ListKeys, &v1.ListKeysRequest{PageSize: 1000}))
		for _, k := range res.GetKeys() {
			if k.GetHolder() == holder {
				return true
			}
		}
		return false
	}
	before := keyCount()
	var secret string
	f.run(t, []tcase{
		{name: "with grants", as: f.instAdmin, call: create("robot", false, grant(installation(), v1.Role_ROLE_OPERATOR), grant(tenantScope("lab1"), v1.Role_ROLE_READER)),
			audit: &wantAudit{outcome: master.OutcomeDone, details: map[string]string{"grants": "installation:operator,tenant/lab1:reader"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.CreateKeyResponse)
				secret = res.GetSecret()
				if g := res.GetKey().GetGrants(); len(g) != 2 || g[1].GetRole() != v1.Role_ROLE_READER || g[1].GetScope().GetTenant() != "lab1" {
					t.Errorf("answered grants %v", g)
				}
			}},
		{name: "a tenant that does not exist", as: f.instAdmin, call: create("nowhere", false, grant(installation(), v1.Role_ROLE_READER), grant(tenantScope("nope"), v1.Role_ROLE_READER)),
			code: connect.CodeNotFound},
		{name: "admin from a masked caller", as: masked, call: create("agent2", true, grant(tenantScope("lab1"), v1.Role_ROLE_ADMIN)), code: connect.CodePermissionDenied},
		{name: "operator from a masked caller", as: masked, call: create("agent3", true, grant(tenantScope("lab1"), v1.Role_ROLE_OPERATOR))},
		{name: "a key id", as: f.instAdmin, call: create("x", false, &v1.Grant{KeyId: "K1234567890a", Scope: installation(), Role: v1.Role_ROLE_READER}),
			code: connect.CodeInvalidArgument, msg: "key_id"},
		{name: "one scope twice", as: f.instAdmin, call: create("x", false, grant(installation(), v1.Role_ROLE_READER), grant(installation(), v1.Role_ROLE_ADMIN)),
			code: connect.CodeInvalidArgument, msg: "one grant per scope"},
		{name: "writer on the installation", as: f.instAdmin, call: create("x", false, grant(installation(), v1.Role_ROLE_WRITER)),
			code: connect.CodeInvalidArgument, msg: "writer"},
	})
	if n := keyCount(); n != before+2 {
		t.Errorf("%d keys made, want 2 (robot and agent3): a refused grant made a key", n-before)
	}
	for _, h := range []string{"nowhere", "agent2"} {
		if holderMade(h) {
			t.Errorf("a key for %q exists after its grant was refused", h)
		}
	}
	// The key works on its tenant at once, by the grant made with it.
	o := call(f.as(caller{key: secret}).storages.ListStorages, &v1.ListStoragesRequest{Tenant: "lab1"})
	if o.err != nil {
		t.Errorf("the key made with a reader grant on lab1 cannot list its storages: %v", o.err)
	}
}
