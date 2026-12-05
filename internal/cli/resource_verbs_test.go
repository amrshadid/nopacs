// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// verbCase is one command run under a verb and the method it must call.
type verbCase struct {
	args      []string
	procedure string
}

// receiverArgs, senderArgs and templateArgs are the flags a create needs
// beyond the names, shared by the old and the new verb.
var (
	receiverArgs = []string{"--storage", "main", "--port", "11112", "--aet", "NOPACS", "--allow-aet", "PRISMA1"}
	senderArgs   = []string{"--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS"}
	templateArgs = []string{"--manufacturer", "ACME", "--model", "One", "--rows", "32", "--columns", "32"}
)

// verbCases returns create, update and delete of each configured resource
// under verbs: verbs[0] makes, verbs[1] changes, verbs[2] removes; grant
// is its own word for removing a grant (unset, once remove).
func verbCases(verbs [3]string, unset string) []verbCase {
	with := func(base []string, more ...string) []string { return append(append([]string(nil), base...), more...) }
	return []verbCase{
		{[]string{"storage", verbs[0], "lab1", "main", "--type", "dir", "--root", "fast"}, nopacsv1connect.StorageServiceCreateStorageProcedure},
		{[]string{"storage", verbs[1], "lab1", "main", "--capacity", "2TiB"}, nopacsv1connect.StorageServiceUpdateStorageProcedure},
		{with([]string{"receiver", verbs[0], "lab1", "scanner1"}, receiverArgs...), nopacsv1connect.ReceiverServiceCreateReceiverProcedure},
		{[]string{"receiver", verbs[1], "lab1", "scanner1", "--quiet-period", "2m"}, nopacsv1connect.ReceiverServiceUpdateReceiverProcedure},
		{[]string{"receiver", verbs[2], "lab1", "scanner1", "--yes"}, nopacsv1connect.ReceiverServiceDeleteReceiverProcedure},
		{with([]string{"sender", verbs[0], "lab1", "pacs"}, senderArgs...), nopacsv1connect.SenderServiceCreateSenderProcedure},
		{[]string{"sender", verbs[1], "lab1", "pacs", "--max-associations", "3"}, nopacsv1connect.SenderServiceUpdateSenderProcedure},
		{[]string{"sender", verbs[2], "lab1", "pacs", "--yes"}, nopacsv1connect.SenderServiceDeleteSenderProcedure},
		{[]string{"storage", verbs[2], "lab1", "main", "--yes"}, nopacsv1connect.StorageServiceDeleteStorageProcedure},
		{[]string{"retention", "rule", verbs[0], "lab1", "seven-years", "--dispose-after", "10y", "--action", "delete"},
			nopacsv1connect.RetentionServiceCreateRetentionRuleProcedure},
		{[]string{"retention", "rule", verbs[1], "lab1", "seven-years", "--dispose-after", "11y"}, nopacsv1connect.RetentionServiceUpdateRetentionRuleProcedure},
		{[]string{"retention", "rule", verbs[2], "lab1", "seven-years", "--yes"}, nopacsv1connect.RetentionServiceDeleteRetentionRuleProcedure},
		{with([]string{"deid", "template", verbs[0], "lab1"}, with(templateArgs, "--rect", "0,0,8,8")...), nopacsv1connect.DeidServiceCreatePixelTemplatesProcedure},
		{with([]string{"deid", "template", verbs[1], "lab1"}, with(templateArgs, "--rect", "0,0,9,9")...), nopacsv1connect.DeidServiceUpdatePixelTemplateProcedure},
		{with([]string{"deid", "template", verbs[2], "lab1"}, templateArgs...), nopacsv1connect.DeidServiceDeletePixelTemplateProcedure},
		{[]string{"grant", unset, "k00000000001", "--tenant", "lab1", "--yes"}, nopacsv1connect.AccessServiceUnsetGrantProcedure},
		{[]string{"tenant", verbs[2], "lab2", "--yes"}, nopacsv1connect.TenantServiceDeleteTenantProcedure},
	}
}

// TestResourceVerbs guards the command line's verbs of a configured
// resource: create, update and delete call the contract's Create, Update
// and Delete, and the verbs the commands had before (add, set, remove) are
// names of the same commands, so a script written against them keeps
// working.
func TestResourceVerbs(t *testing.T) {
	for _, verbs := range []struct {
		name  string
		verbs [3]string
		unset string
	}{{"new", [3]string{"create", "update", "delete"}, "unset"}, {"old", [3]string{"add", "set", "remove"}, "remove"}} {
		t.Run(verbs.name, func(t *testing.T) {
			r := newRig(t)
			r.must("tenant", "create", "lab1")
			r.must("tenant", "create", "lab2")
			r.must("key", "create", "--holder", "ci")
			r.must("grant", "set", "k00000000001", "--role", "reader", "--tenant", "lab1")
			for _, c := range verbCases(verbs.verbs, verbs.unset) {
				before := r.fake.LastRequest(c.procedure)
				if res := r.run(c.args...); res.code != 0 {
					t.Fatalf("%s: exit %d, %s", strings.Join(c.args, " "), res.code, res.stderr)
				}
				if after := r.fake.LastRequest(c.procedure); after == nil || proto.Equal(before, after) && before != nil {
					t.Errorf("%s did not call %s", strings.Join(c.args, " "), c.procedure)
				}
			}
		})
	}
}

// TestIdempotencyKeyAndIfMatch guards the flags of a retry and of a
// concurrent change: --idempotency-key reaches each create's
// idempotency_key, --request-id is still a name of it where a command
// took it, and --if-match reaches each update's etag; the server's refusal
// of a stale etag exits 5 with its reason.
func TestIdempotencyKeyAndIfMatch(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1", "--idempotency-key", "t-1")
	if got := r.fake.LastRequest(nopacsv1connect.TenantServiceCreateTenantProcedure).(*v1.CreateTenantRequest).GetIdempotencyKey(); got != "t-1" {
		t.Errorf("tenant create sent idempotency_key %q", got)
	}
	r.must("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast", "--idempotency-key", "s-1")
	if got := r.fake.LastRequest(nopacsv1connect.StorageServiceCreateStorageProcedure).(*v1.CreateStorageRequest).GetIdempotencyKey(); got != "s-1" {
		t.Errorf("storage create sent idempotency_key %q", got)
	}
	r.must(append([]string{"receiver", "create", "lab1", "scanner1", "--idempotency-key", "r-1"}, receiverArgs...)...)
	if got := r.fake.LastRequest(nopacsv1connect.ReceiverServiceCreateReceiverProcedure).(*v1.CreateReceiverRequest).GetIdempotencyKey(); got != "r-1" {
		t.Errorf("receiver create sent idempotency_key %q", got)
	}
	r.must(append([]string{"sender", "create", "lab1", "pacs", "--idempotency-key", "p-1"}, senderArgs...)...)
	if got := r.fake.LastRequest(nopacsv1connect.SenderServiceCreateSenderProcedure).(*v1.CreateSenderRequest).GetIdempotencyKey(); got != "p-1" {
		t.Errorf("sender create sent idempotency_key %q", got)
	}
	r.must(append(append([]string{"deid", "template", "create", "lab1", "--idempotency-key", "pt-1"}, templateArgs...), "--rect", "0,0,8,8")...)
	if got := r.fake.LastRequest(nopacsv1connect.DeidServiceCreatePixelTemplatesProcedure).(*v1.CreatePixelTemplatesRequest).GetIdempotencyKey(); got != "pt-1" {
		t.Errorf("deid template create sent idempotency_key %q", got)
	}
	r.must("key", "create", "--holder", "robot", "--request-id", "k-1")
	if got := r.fake.LastRequest(nopacsv1connect.AccessServiceCreateKeyProcedure).(*v1.CreateKeyRequest).GetIdempotencyKey(); got != "k-1" {
		t.Errorf("key create --request-id sent idempotency_key %q", got)
	}
	if res := r.run("key", "create", "--holder", "robot", "--request-id", "k-2", "--idempotency-key", "k-3"); res.code != 2 {
		t.Errorf("both names of the key at once: exit %d, %s", res.code, res.stderr)
	}

	// A resource is changed on the etag its read gave: the server compares
	// it with the stored one, so a made-up etag is refused as stale.
	storageEtag := shownEtag(t, r, "storage", "main")
	r.must("storage", "update", "lab1", "main", "--capacity", "2TiB", "--if-match", storageEtag)
	if got := r.fake.LastRequest(nopacsv1connect.StorageServiceUpdateStorageProcedure).(*v1.UpdateStorageRequest).GetEtag(); got != storageEtag {
		t.Errorf("storage update sent etag %q, want %q", got, storageEtag)
	}
	if res := r.run("storage", "update", "lab1", "main", "--capacity", "3TiB", "--if-match", storageEtag); res.code != 5 || !strings.Contains(res.stderr, "STALE_ETAG") {
		t.Errorf("the etag of a storage already changed: exit %d, %q; want 5 and STALE_ETAG", res.code, res.stderr)
	}
	senderEtag := shownEtag(t, r, "sender", "pacs")
	r.must("sender", "update", "lab1", "pacs", "--max-associations", "3", "--if-match", senderEtag)
	if got := r.fake.LastRequest(nopacsv1connect.SenderServiceUpdateSenderProcedure).(*v1.UpdateSenderRequest).GetEtag(); got != senderEtag {
		t.Errorf("sender update sent etag %q, want %q", got, senderEtag)
	}
	var listed struct {
		Templates []struct {
			Etag string `json:"etag"`
		} `json:"templates"`
	}
	if err := json.Unmarshal([]byte(r.must("deid", "template", "list", "lab1", "--json").stdout), &listed); err != nil || len(listed.Templates) != 1 || listed.Templates[0].Etag == "" {
		t.Fatalf("deid template list --json gave no etag: %v %+v", err, listed)
	}
	templateEtag := listed.Templates[0].Etag
	r.must(append(append([]string{"deid", "template", "update", "lab1", "--if-match", templateEtag}, templateArgs...), "--rect", "0,0,9,9")...)
	if got := r.fake.LastRequest(nopacsv1connect.DeidServiceUpdatePixelTemplateProcedure).(*v1.UpdatePixelTemplateRequest).GetEtag(); got != templateEtag {
		t.Errorf("deid template update sent etag %q, want %q", got, templateEtag)
	}
	// The fake holds a receiver's etag as the server does; one another
	// change made stale is refused, and the command says so.
	res := r.run("receiver", "update", "lab1", "scanner1", "--quiet-period", "2m", "--if-match", "t0")
	if res.code != 5 || !strings.Contains(res.stderr, "STALE_ETAG") {
		t.Errorf("a stale etag: exit %d, %q; want 5 and STALE_ETAG", res.code, res.stderr)
	}
}

// shownEtag returns the etag a "show --json" of a resource of the tenant lab1
// gives, the one an update must send back.
func shownEtag(t *testing.T, r *rig, kind, name string) string {
	t.Helper()
	var shown map[string]json.RawMessage
	out := r.must(kind, "show", "lab1", name, "--json").stdout
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatalf("%s show --json: %v", kind, err)
	}
	var res struct {
		Etag string `json:"etag"`
	}
	if err := json.Unmarshal(shown[kind], &res); err != nil || res.Etag == "" {
		t.Fatalf("%s show --json gave no etag: %v\n%s", kind, err, out)
	}
	return res.Etag
}
