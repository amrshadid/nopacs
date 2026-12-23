// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestKeyBlocksCommand guards key blocks and key unblock: an empty table is
// said in words; the blocks are a table aligned left, with their kind, what
// is blocked and both times in the reader's zone; --json writes the whole
// answer; an argument with a "." or ":" is sent as an address and any other
// as a key id, refused before any request when it is not one; the lift is
// said with what was lifted, and a block that is not held is answered as
// not found, with no output on standard output.
func TestKeyBlocksCommand(t *testing.T) {
	r := newRig(t)
	if res := r.run("key", "blocks"); res.code != 0 || res.stdout != "no address or key is blocked on this server\n" {
		t.Fatalf("no blocks: %+v", res)
	}
	since := timestamppb.New(fixedNow)
	until := timestamppb.New(fixedNow.Add(15 * time.Minute))
	r.fake.AddBlock(&v1.Block{Kind: v1.BlockKind_BLOCK_KIND_KEY, KeyId: "k00000000007", BlockedTime: since, UntilTime: until})
	r.fake.AddBlock(&v1.Block{Kind: v1.BlockKind_BLOCK_KIND_ADDRESS, Address: "203.0.113.7", BlockedTime: since, UntilTime: until})
	want := "KIND     BLOCKED       SINCE                       UNTIL\n" +
		"address  203.0.113.7   2026-11-17 15:00:00 +03:00  2026-11-17 15:15:00 +03:00\n" +
		"key      k00000000007  2026-11-17 15:00:00 +03:00  2026-11-17 15:15:00 +03:00\n"
	if res := r.run("key", "blocks"); res.code != 0 || res.stdout != want {
		t.Errorf("key blocks:\n%s\nwant:\n%s", res.stdout, want)
	}
	doc := document(t, r.run("key", "blocks", "--json"))
	if blocks, _ := doc["blocks"].([]any); len(blocks) != 2 || doc["total"] != "2" {
		t.Errorf("key blocks --json: %v", doc)
	}

	res := r.run("key", "unblock", "203.0.113.7")
	if res.code != 0 || res.stdout != "address 203.0.113.7 unblocked (blocked since 2026-11-17 15:00:00 +03:00, until 2026-11-17 15:15:00 +03:00)\n" {
		t.Errorf("unblock an address: %+v", res)
	}
	if got, _ := r.fake.LastRequest(nopacsv1connect.AccessServiceLiftBlockProcedure).(*v1.LiftBlockRequest); got.GetAddress() != "203.0.113.7" || got.GetKeyId() != "" {
		t.Errorf("sent %v; want the address", got)
	}
	if res := r.run("key", "unblock", "k00000000007"); res.code != 0 || !strings.HasPrefix(res.stdout, "key k00000000007 unblocked") {
		t.Errorf("unblock a key: %+v", res)
	}
	if got, _ := r.fake.LastRequest(nopacsv1connect.AccessServiceLiftBlockProcedure).(*v1.LiftBlockRequest); got.GetKeyId() != "k00000000007" || got.GetAddress() != "" {
		t.Errorf("sent %v; want the key id", got)
	}
	if res := r.run("key", "unblock", "203.0.113.7"); res.code == 0 || res.stdout != "" || !strings.Contains(res.stderr, "no block") {
		t.Errorf("unblock again: %+v, want not found", res)
	}
	before := r.fake.Requests()
	if res := r.run("key", "unblock", "nopacs_k00000000007_"+strings.Repeat("R", 44)); res.code != 2 || res.stdout != "" {
		t.Errorf("a whole key: %+v, want a refusal with exit 2", res)
	}
	if r.fake.Requests() != before {
		t.Error("a whole key given to unblock was sent")
	}
}
