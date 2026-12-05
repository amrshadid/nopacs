// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"strings"
	"sync"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestIdempotencyKeyReusedWithAnotherRequest guards the fingerprint a claim
// keeps of its request: the key sent again with the same request is
// answered what the first made, but with another request (another holder,
// another grant, a masked key) it is refused FAILED_PRECONDITION with the
// reason IDEMPOTENCY_KEY_REUSED and makes nothing, so a client that reused a
// key by mistake is never told its key exists as it asked. A repeat of a
// key made with grants answers the grants too.
func TestIdempotencyKeyReusedWithAnotherRequest(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	grant := func(role v1.Role) []*v1.Grant { return []*v1.Grant{{Scope: tenantScope("lab1"), Role: role}} }
	first := mustCall[*v1.CreateKeyResponse](t, "first", createKey(&v1.CreateKeyRequest{Holder: "svc", Grants: grant(v1.Role_ROLE_READER),
		IdempotencyKey: "k-1"})(f.as(f.instAdmin)))
	again := mustCall[*v1.CreateKeyResponse](t, "again", createKey(&v1.CreateKeyRequest{Holder: "svc", Grants: grant(v1.Role_ROLE_READER),
		IdempotencyKey: "k-1"})(f.as(f.instAdmin)))
	if again.GetKey().GetId() != first.GetKey().GetId() || again.GetSecret() != "" {
		t.Errorf("the same request again: key %s, secret %q; want %s without a secret", again.GetKey().GetId(), again.GetSecret(), first.GetKey().GetId())
	}
	if g := again.GetKey().GetGrants(); len(g) != 1 || g[0].GetRole() != v1.Role_ROLE_READER || g[0].GetScope().GetTenant() != "lab1" {
		t.Errorf("the repeat answered the grants %v, want reader on lab1 as the first did", g)
	}
	for name, req := range map[string]*v1.CreateKeyRequest{
		"another holder": {Holder: "other", Grants: grant(v1.Role_ROLE_READER), IdempotencyKey: "k-1"},
		"another grant":  {Holder: "svc", Grants: grant(v1.Role_ROLE_ADMIN), IdempotencyKey: "k-1"},
		"masked":         {Holder: "svc", Masked: true, Grants: grant(v1.Role_ROLE_READER), IdempotencyKey: "k-1"},
	} {
		o := createKey(req)(f.as(f.instAdmin))
		if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
			t.Errorf("%s under the first key: %v, want FAILED_PRECONDITION with IDEMPOTENCY_KEY_REUSED", name, o.err)
		}
	}
	keys := mustCall[*v1.ListKeysResponse](t, "list", call(f.as(f.instAdmin).access.ListKeys, &v1.ListKeysRequest{}))
	n := 0
	for _, k := range keys.GetKeys() {
		if k.GetHolder() == "svc" || k.GetHolder() == "other" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d keys of those holders, want the first alone", n)
	}

	// The same holds in a tenant's log: a storage's key sent again with
	// another storage is refused, the first answered as it was.
	p := newPlaceFixture(t)
	mk := func(name string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1", Storage: dirStorage(name, "fast", name), IdempotencyKey: "s-1"})
		}
	}
	mustCall[*v1.CreateStorageResponse](t, "storage", mk("one")(p.as(p.lab1Admin)))
	if o := mk("two")(p.as(p.lab1Admin)); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
		t.Errorf("another storage under the first key: %v, want IDEMPOTENCY_KEY_REUSED", o.err)
	}
}

// TestRacingRetriesAreAnsweredTheFirst guards a retry that races the request
// it repeats: eight calls with one idempotency key at once make one storage
// (or one hold, which has no name to clash on) and are each answered it,
// none refused, so a client that retried on a timeout while its first call
// still ran is never told a request failed that succeeded.
func TestRacingRetriesAreAnsweredTheFirst(t *testing.T) {
	t.Parallel()
	const calls = 8
	race := func(t *testing.T, call func() outcome) []outcome {
		t.Helper()
		out := make([]outcome, calls)
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range out {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				out[i] = call()
			}()
		}
		close(start)
		wg.Wait()
		return out
	}
	t.Run("CreateStorage", func(t *testing.T) {
		f := newPlaceFixture(t)
		got := race(t, func() outcome {
			return call(f.as(f.lab1Admin).storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1",
				Storage: dirStorage("one", "fast", "one"), IdempotencyKey: "race-1"})
		})
		for i, o := range got {
			if o.err != nil {
				t.Errorf("call %d: %v, want the storage the first call made", i, o.err)
			} else if n := o.res.(*v1.CreateStorageResponse).GetStorage().GetName(); n != "one" {
				t.Errorf("call %d answered %q", i, n)
			}
		}
	})
	t.Run("PlaceHold", func(t *testing.T) {
		c := newCorrectionArchive(t)
		got := race(t, func() outcome {
			return call(c.as(c.lab1Admin).retention.PlaceHold, &v1.PlaceHoldRequest{Tenant: "lab1",
				Target: &v1.HoldTarget{PatientLabel: c.patient}, Reason: "a lawsuit", IdempotencyKey: "race-h"})
		})
		ids := map[string]bool{}
		for i, o := range got {
			if o.err != nil {
				t.Errorf("call %d: %v, want the hold the first call placed", i, o.err)
				continue
			}
			ids[o.res.(*v1.PlaceHoldResponse).GetHold().GetId()] = true
		}
		if len(ids) > 1 {
			t.Errorf("the calls were answered %d holds, want one", len(ids))
		}
	})
}

// TestValidateOnlyWithAKeyIsServedOnce guards that a create that only
// validates is never served a second time as a race lost to its key: it
// claims no key, so its conflict (a name taken) is answered as it is, with
// the one entry its request wrote.
func TestValidateOnlyWithAKeyIsServedOnce(t *testing.T) {
	t.Parallel()
	f := newPlaceFixture(t)
	mustCall[*v1.CreateStorageResponse](t, "add", createStorage("lab1", dirStorage("main", "fast", "mri"))(f.as(local)))
	o := call(f.as(f.lab1Admin).storages.CreateStorage, &v1.CreateStorageRequest{Tenant: "lab1", Storage: dirStorage("main", "fast", "other"),
		ValidateOnly: true, IdempotencyKey: "v-1"})
	if connect.CodeOf(o.err) != connect.CodeAlreadyExists {
		t.Fatalf("a taken name validated: %v, want ALREADY_EXISTS", o.err)
	}
	f.flush()
	if got := entriesOf(f.tenantLog("lab1"), o.requestID); len(got) != 1 {
		t.Errorf("the request's entries: %+v, want one", got)
	}
}
