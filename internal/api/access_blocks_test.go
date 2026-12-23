// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
)

// testBlocks stands for the server's tables of failed calls: a test puts
// blocks in it, and the handlers list, find and lift them.
type testBlocks struct {
	mu   sync.Mutex
	list []access.Block
	// lifts counts the calls of Lift, so a test sees a lift that was not
	// made.
	lifts int
}

// put adds a block, as the front step starts one.
func (b *testBlocks) put(kind access.BlockKind, who string, since, until time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.list = append([]access.Block{{Kind: kind, Who: who, Since: since, Until: until}}, b.list...)
}

// List implements api.Blocks.
func (b *testBlocks) List(limit int) ([]access.Block, int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := append([]access.Block(nil), b.list...)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, len(b.list)
}

// Find implements api.Blocks.
func (b *testBlocks) Find(kind access.BlockKind, who string) (access.Block, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, x := range b.list {
		if x.Kind == kind && x.Who == who {
			return x, true
		}
	}
	return access.Block{}, false
}

// Lift implements api.Blocks.
func (b *testBlocks) Lift(kind access.BlockKind, who string) (access.Block, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lifts++
	for i, x := range b.list {
		if x.Kind == kind && x.Who == who {
			b.list = append(b.list[:i], b.list[i+1:]...)
			return x, true
		}
	}
	return access.Block{}, false
}

// testListBlocks guards ListBlocks: only an admin of the installation is
// answered, a masked one included, since a block names an address or a
// key's id and no value of the archive; the blocks come as the server
// holds them, the one started last first, with the count of all, and the
// read is audited.
func testListBlocks(t *testing.T) {
	f := newFixture(t)
	since := f.now()
	f.blocks.put(access.BlockKey, f.noGrantID, since.Add(-time.Minute), since.Add(14*time.Minute))
	f.blocks.put(access.BlockAddress, "203.0.113.7", since, since.Add(15*time.Minute))
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	list := func(c clients) outcome { return call(c.access.ListBlocks, &v1.ListBlocksRequest{}) }
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: list, code: connect.CodeUnauthenticated},
		{name: "a tenant's admin", as: f.lab1Admin, call: list, code: connect.CodePermissionDenied},
		{name: "an installation's operator", as: f.instOperator, call: list, code: connect.CodePermissionDenied},
		{name: "an admin", as: f.instAdmin, call: list, audit: done(),
			check: func(t *testing.T, o outcome) {
				r := o.res.(*v1.ListBlocksResponse)
				if r.GetTotal() != 2 || len(r.GetBlocks()) != 2 {
					t.Fatalf("answer %v; want the two blocks", r)
				}
				a, k := r.GetBlocks()[0], r.GetBlocks()[1]
				if a.GetKind() != v1.BlockKind_BLOCK_KIND_ADDRESS || a.GetAddress() != "203.0.113.7" || a.GetKeyId() != "" ||
					!a.GetBlockedTime().AsTime().Equal(since) || !a.GetUntilTime().AsTime().Equal(since.Add(15*time.Minute)) {
					t.Errorf("first block %v; want the address, started last", a)
				}
				if k.GetKind() != v1.BlockKind_BLOCK_KIND_KEY || k.GetKeyId() != f.noGrantID || k.GetAddress() != "" {
					t.Errorf("second block %v; want the key", k)
				}
			}},
		{name: "a masked admin", as: masked, call: list},
		{name: "the local operator", as: local, call: list},
	})
}

// testLiftBlock guards LiftBlock: only an admin of the installation that
// is not masked may lift; a request that names both or neither, an address
// that is not one, an IPv6 network other than a /64 and a whole key are
// invalid; a block that does not run is not found; a lift is audited with
// the key that made it, the address or key id as its object, and the
// block's kind and times, before it is lifted, and a log that cannot be
// written lifts nothing; an IPv6 address lifts its /64's block; a lift of a
// key's block names the key and leaves it working as it did.
func testLiftBlock(t *testing.T) {
	f := newFixture(t)
	since := f.now()
	until := since.Add(15 * time.Minute)
	f.blocks.put(access.BlockAddress, "203.0.113.7", since, until)
	f.blocks.put(access.BlockAddress, "2001:db8:1:2::/64", since, until)
	f.blocks.put(access.BlockKey, f.lab1ReaderID, since, until)
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	lift := func(addr, id string) func(clients) outcome {
		return func(c clients) outcome {
			return call(c.access.LiftBlock, &v1.LiftBlockRequest{Address: addr, KeyId: id})
		}
	}
	listed := func() int {
		n, _ := f.blocks.List(access.MaxListedBlocks)
		return len(n)
	}
	f.run(t, []tcase{
		{name: "no key", as: nobody, call: lift("203.0.113.7", ""), code: connect.CodeUnauthenticated},
		{name: "a tenant's admin", as: f.lab1Admin, call: lift("203.0.113.7", ""), code: connect.CodePermissionDenied},
		{name: "a masked admin", as: masked, call: lift("203.0.113.7", ""), code: connect.CodePermissionDenied,
			msg: access.MessageMaskedDecision, audit: &wantAudit{outcome: master.OutcomeRefused, reason: "masked"}},
		{name: "both", as: f.instAdmin, call: lift("203.0.113.7", f.lab1ReaderID), code: connect.CodeInvalidArgument, audit: failed("key_id")},
		{name: "neither", as: f.instAdmin, call: lift("", ""), code: connect.CodeInvalidArgument},
		{name: "not an address", as: f.instAdmin, call: lift("example.org", ""), code: connect.CodeInvalidArgument},
		{name: "a /48", as: f.instAdmin, call: lift("2001:db8:1::/48", ""), code: connect.CodeInvalidArgument, msg: "/64"},
		{name: "a zone", as: f.instAdmin, call: lift("fe80::1%eth0", ""), code: connect.CodeInvalidArgument},
		{name: "a whole key", as: f.instAdmin, call: lift("", "nopacs_"+f.lab1ReaderID+"_secret"), code: connect.CodeInvalidArgument},
		{name: "no such block", as: f.instAdmin, call: lift("198.51.100.1", ""), code: connect.CodeNotFound,
			audit: &wantAudit{outcome: master.OutcomeFailed, object: "198.51.100.1", details: map[string]string{"block_kind": "address"}}},
	})
	if n := listed(); n != 3 {
		t.Fatalf("%d blocks after the refusals; want the three put", n)
	}

	// A log that cannot be written lifts nothing.
	f.faulty.failAppendAudit.Store(true)
	o := lift("203.0.113.7", "")(f.as(f.instAdmin))
	f.faulty.failAppendAudit.Store(false)
	if o.code() != connect.CodeUnavailable {
		t.Errorf("with the log down: code %v (%v); want unavailable", o.code(), o.err)
	}
	if n := listed(); n != 3 || f.blocks.lifts != 0 {
		t.Fatalf("with the log down: %d blocks, %d lifts; want nothing lifted", n, f.blocks.lifts)
	}

	stamp := func(at time.Time) string { return at.UTC().Format(time.RFC3339Nano) }
	f.run(t, []tcase{
		{name: "an address", as: f.instAdmin, call: lift("203.0.113.7", ""),
			audit: &wantAudit{outcome: master.OutcomeDone, object: "203.0.113.7",
				details: map[string]string{"block_kind": "address", "blocked_at": stamp(since), "until": stamp(until)}},
			check: func(t *testing.T, o outcome) {
				b := o.res.(*v1.LiftBlockResponse).GetBlock()
				if b.GetKind() != v1.BlockKind_BLOCK_KIND_ADDRESS || b.GetAddress() != "203.0.113.7" || !b.GetUntilTime().AsTime().Equal(until) {
					t.Errorf("answer %v; want the address's block", b)
				}
				got := entriesOf(f.masterLog(), o.requestID)
				if len(got) != 1 || got[0].KeyID != f.instAdminID {
					t.Errorf("entries %+v; want one, naming the key that lifted", got)
				}
			}},
		{name: "the same again", as: f.instAdmin, call: lift("203.0.113.7", ""), code: connect.CodeNotFound},
		{name: "an IPv6 address in a blocked /64", as: f.instAdmin, call: lift("2001:db8:1:2::99", ""),
			audit: &wantAudit{outcome: master.OutcomeDone, object: "2001:db8:1:2::/64"}},
		{name: "a key", as: local, call: lift("", f.lab1ReaderID),
			audit: &wantAudit{outcome: master.OutcomeDone, object: f.lab1ReaderID, details: map[string]string{"block_kind": "key"}},
			check: func(t *testing.T, o outcome) {
				if b := o.res.(*v1.LiftBlockResponse).GetBlock(); b.GetKeyId() != f.lab1ReaderID || b.GetKind() != v1.BlockKind_BLOCK_KIND_KEY {
					t.Errorf("answer %v; want the key's block", b)
				}
			}},
		{name: "the key is unchanged", as: f.instAdmin, call: func(c clients) outcome {
			return call(c.access.GetKey, &v1.GetKeyRequest{Id: f.lab1ReaderID})
		}, check: func(t *testing.T, o outcome) {
			if k := o.res.(*v1.GetKeyResponse).GetKey(); k.GetRevokeTime() != nil || k.GetSuspended() {
				t.Errorf("key %v; want it as it was", k)
			}
		}},
	})
	if n := listed(); n != 0 {
		t.Errorf("%d blocks left; want none", n)
	}
}
