// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
)

// TestAReceiverThatAdmitsNobodyIsNotReady guards the answer to "can this
// tenant receive": a DIMSE receiver that is up but lists no caller refuses
// every association, so the status says no and names the command that admits
// one, and the line after the create says it admits nobody.
func TestAReceiverThatAdmitsNobodyIsNotReady(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast")
	made := typed(r.env, "", "receiver", "create", "lab1", "closed", "--storage", "main", "--port", "11112", "--aet", "NOPACS", "--enabled")
	if !strings.Contains(made.stderr, "Next: it admits nobody yet: nopacs receiver update lab1 closed --allow-aet TITLE") {
		t.Errorf("the line after a receiver that admits nobody: %q", made.stderr)
	}
	r.fake.SetReceiverHealth("lab1", "closed", &v1.ReceiverHealth{State: v1.ReceiverState_RECEIVER_STATE_UP})
	st := r.run("tenant", "status", "lab1").stdout
	if !strings.HasPrefix(st, "Ready to receive: no\n") || !strings.Contains(st, "a receiver that admits callers") ||
		!strings.Contains(st, "closed is up and admits nobody; nopacs receiver update lab1 closed --allow-aet TITLE") {
		t.Errorf("status with a receiver that admits nobody:\n%s", st)
	}
	r.must("receiver", "update", "lab1", "closed", "--allow-aet", "PRISMA1")
	if st := r.run("tenant", "status", "lab1").stdout; !strings.HasPrefix(st, "Ready to receive: yes (closed on port 11112, AE NOPACS)\n") {
		t.Errorf("status once a caller is admitted:\n%s", st)
	}
}

// TestUsedByNamesRoutesAndNodes guards the relations the server enforces on a
// delete: a storage an active route archives to, a sender a forward rule
// sends to and a profile a rule runs say so, a receiver names the nodes that
// pull in through it, and a read that cannot be made is not "nothing yet".
func TestUsedByNamesRoutesAndNodes(t *testing.T) {
	r := newArchiveRig(t)
	r.must("storage", "create", "lab1", "spare", "--type", "dir", "--root", "fast")
	r.must("sender", "create", "lab1", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS")
	rules := writeFile(t, t.TempDir(), "rules.json", `{"archiveRules":[{"name":"ct","when":"Modality == \"CT\"","storage":"spare"}],"forwardRules":[{"name":"all","when":"Modality == \"CT\"","senders":["pacs"]}]}`)
	r.must("route", "create", "lab1", "scanner1", rules, "--activate")
	if got := field(r.run("storage", "show", "lab1", "spare").stdout, "Used by"); got != "route of scanner1 (rule ct)" {
		t.Errorf("storage show of a storage a route archives to: Used by is %q", got)
	}
	if got := field(r.run("sender", "show", "lab1", "pacs").stdout, "Used by"); got != "route of scanner1 (forward rule all)" {
		t.Errorf("sender show of a sender a forward rule sends to: Used by is %q", got)
	}
	r.must("node", "create", "lab1", "pacs", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS", "--receiver", "scanner1")
	if got := field(r.run("receiver", "show", "lab1", "scanner1").stdout, "Used by"); got != "node pacs" {
		t.Errorf("receiver show: Used by is %q", got)
	}
	if got := field(r.run("receiver", "show", "lab1", "scanner1", "--json").stdout, "Used by"); got != "" {
		t.Errorf("--json holds a Used by line: %q", got)
	}
}

// TestNextLinesAfterTheOtherCreates guards the line after a sender, a node, a
// grant, a rule set and a webhook: each says what to do with what was made.
func TestNextLinesAfterTheOtherCreates(t *testing.T) {
	r := newArchiveRig(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"sender", "create", "lab1", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS"},
			"Next: nopacs sender test lab1 pacs checks that it reaches the peer; then a job sends to it"},
		{[]string{"node", "create", "lab1", "pacs", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS", "--receiver", "scanner1"},
			"Next: nopacs node echo lab1 pacs checks that it answers"},
		{[]string{"key", "create", "--holder", "alice"}, "Next: this key can do nothing yet"},
	} {
		if res := typed(r.env, "", c.args...); res.code != 0 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: %+v, want a line with %q", c.args, res, c.want)
		}
	}
	rules := writeFile(t, t.TempDir(), "rules.json", `{"archiveRules":[{"name":"ct","when":"Modality == \"CT\"","storage":"main"}]}`)
	if res := typed(r.env, "", "route", "create", "lab1", "scanner1", rules); !strings.Contains(res.stderr, "Next: it is stored, not running: nopacs route activate lab1 scanner1 1") {
		t.Errorf("route create: %+v", res)
	}
	if res := typed(r.env, "", "grant", "set", "k00000000001", "--role", "reader", "--tenant", "lab1"); !strings.Contains(res.stderr, "Next: the key can do that now") {
		t.Errorf("grant set: %+v", res)
	}
	if res := typed(r.env, "", "webhook", "create", "lab1", "platform", "https://platform.lab.example/hook"); !strings.Contains(res.stderr, "Next: nopacs webhook test lab1 platform") {
		t.Errorf("webhook create: %+v", res)
	}
}

// TestStorageNextLineForAReplicaAndForTenantsWithReceivers guards the line
// after a storage: a replica is copied to by the server, not written by a
// receiver, and a tenant that has a receiver is told to point it, not to
// create another.
func TestStorageNextLineForAReplicaAndForTenantsWithReceivers(t *testing.T) {
	r := newArchiveRig(t)
	rep := typed(r.env, "", "storage", "create", "lab1", "copy", "--type", "dir", "--root", "fast", "--replica-of", "main")
	if !strings.Contains(rep.stderr, "Next: the server copies main's data to it; nopacs replica list lab1 shows how far it is.") || strings.Contains(rep.stderr, "receiver create") {
		t.Errorf("after a replica: %+v", rep)
	}
	prim := typed(r.env, "", "storage", "create", "lab1", "second", "--type", "dir", "--root", "fast")
	if !strings.Contains(prim.stderr, "nopacs receiver update lab1 scanner1 --storage second") || strings.Contains(prim.stderr, "receiver create") {
		t.Errorf("after a storage in a tenant that has a receiver: %+v", prim)
	}
}

// TestRolesAndRootHelpAnswerWhatAKeyCanDo guards the help pages: the roles
// topic says a key with no role can do nothing, the receiver page and its
// --type flag name the job type, the root's --verbose names the archive ids,
// and the pages of the transfer and key nouns no longer repeat the roles.
func TestRolesAndRootHelpAnswerWhatAKeyCanDo(t *testing.T) {
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"help", "roles"}, "A key made with no role can do\nnothing until a grant gives it one."},
		{[]string{"receiver", "--help"}, "(type job)"},
		{[]string{"receiver", "create", "--help"}, "or job, which takes only what a transfer"},
		{[]string{"--help"}, "the archive ids of patients, studies and series"},
	} {
		if res := runWith(nil, c.args...); res.code != 0 || !strings.Contains(strings.ReplaceAll(res.stdout, "\n                               ", " "), strings.ReplaceAll(c.want, "\n", "\n")) {
			t.Errorf("%v lacks %q:\n%s", c.args, c.want, res.stdout)
		}
	}
	if key := runWith(nil, "key", "--help").stdout; strings.Count(key, "admin role on the installation") > 1 {
		t.Errorf("the key page says its role twice:\n%s", key)
	}
	if tr := runWith(nil, "transfer", "--help").stdout; strings.Count(tr, "writer on the target") > 1 {
		t.Errorf("the transfer page says its roles twice:\n%s", tr)
	}
}

// TestSearchHelpIsNotCutMidSentence guards where a noun's Needs and Used by
// lines go: after a whole paragraph, never between a sentence that leads into
// a list and the list.
func TestSearchHelpIsNotCutMidSentence(t *testing.T) {
	out := runWith(nil, "search", "--help").stdout
	if !strings.Contains(out, "are written in:\n\n  Modality in (\"MR\", \"CT\")") {
		t.Errorf("the search help lost the list after its lead:\n%s", out)
	}
	if i, j := strings.Index(out, "Needs:"), strings.Index(out, "Quote the\ncondition for the shell."); i < j || j < 0 {
		t.Errorf("the Needs line is inside the text of search:\n%s", out)
	}
}

// TestRefusedCallerIsShownWithTheFlagThatAdmitsIt guards what a person sees
// when a receiver turned a caller away: the caller, how often and when, and
// the real update flag that admits it, on the receiver's page and on the
// tenant's status; a caller without a title is said so and admitted by its
// address alone.
func TestRefusedCallerIsShownWithTheFlagThatAdmitsIt(t *testing.T) {
	r := newArchiveRig(t)
	when := timestamppb.New(fixedNow)
	r.fake.SetRefusedLately("lab1", "scanner1", &v1.RefusedCaller{CallingAeTitle: "STRANGER", Address: "127.0.0.1", Count: 3, LastTime: when, Total: 5})
	show := field(r.run("receiver", "show", "lab1", "scanner1").stdout, "Refused lately")
	if !strings.HasPrefix(show, "STRANGER from 127.0.0.1, 3 times, last 2026-") ||
		!strings.Contains(show, "(5 refused since the server started); to admit it: nopacs receiver update lab1 scanner1 --allow-aet-from STRANGER@127.0.0.1/32 (the list is replaced whole") {
		t.Errorf("receiver show: Refused lately is %q", show)
	}
	if st := field(r.run("tenant", "status", "lab1").stdout, "Refused lately"); !strings.HasPrefix(st, "scanner1: STRANGER from 127.0.0.1, 3 times") {
		t.Errorf("tenant status: Refused lately is %q", st)
	}
	r.fake.SetRefusedLately("lab1", "scanner1", &v1.RefusedCaller{Address: "::1", Count: 1, LastTime: when, Total: 1})
	none := field(r.run("receiver", "show", "lab1", "scanner1").stdout, "Refused lately")
	if !strings.HasPrefix(none, "(no title) from ::1, 1 time, last") || !strings.Contains(none, "--allow-from ::1/128") || strings.Contains(none, "since the server started") {
		t.Errorf("a caller with no title: %q", none)
	}
	// The service it was refused names the list that admits it: the
	// Query/Retrieve block's callers for a viewer, the receiver's for storage.
	r.fake.SetRefusedLately("lab1", "scanner1", &v1.RefusedCaller{CallingAeTitle: "VIEWER", Address: "127.0.0.1", Count: 1, LastTime: when, Total: 1,
		Service: "query_retrieve"})
	if qr := field(r.run("receiver", "show", "lab1", "scanner1").stdout, "Refused lately"); !strings.HasPrefix(qr, "refused query/retrieve: VIEWER from 127.0.0.1") ||
		!strings.Contains(qr, "--qr-caller VIEWER@127.0.0.1/32 (any --qr-* flag sets the whole block") || strings.Contains(qr, "--allow-aet-from") {
		t.Errorf("a caller refused query/retrieve: %q", qr)
	}
	if st := field(r.run("tenant", "status", "lab1").stdout, "Refused lately"); !strings.HasPrefix(st, "scanner1: refused query/retrieve: VIEWER") {
		t.Errorf("tenant status of a caller refused query/retrieve: %q", st)
	}
	r.fake.SetRefusedLately("lab1", "scanner1", &v1.RefusedCaller{CallingAeTitle: "MR1", Address: "127.0.0.1", Count: 1, LastTime: when, Total: 1,
		Service: "worklist"})
	if wl := field(r.run("receiver", "show", "lab1", "scanner1").stdout, "Refused lately"); !strings.HasPrefix(wl, "refused worklist: MR1") ||
		!strings.Contains(wl, "--wl-caller MR1@127.0.0.1/32") {
		t.Errorf("a caller refused the worklist: %q", wl)
	}
	r.fake.SetRefusedLately("lab1", "scanner1", &v1.RefusedCaller{CallingAeTitle: "CT1", Address: "127.0.0.1", Count: 1, LastTime: when, Total: 1,
		Service: "storage"})
	if st := field(r.run("receiver", "show", "lab1", "scanner1").stdout, "Refused lately"); !strings.HasPrefix(st, "refused storage: CT1") ||
		!strings.Contains(st, "--allow-aet-from CT1@127.0.0.1/32") {
		t.Errorf("a caller refused storage: %q", st)
	}
	r.fake.SetRefusedLately("lab1", "scanner1", nil)
	if got := field(r.run("receiver", "show", "lab1", "scanner1").stdout, "Refused lately"); got != "" {
		t.Errorf("a receiver that refused nobody shows %q", got)
	}
	// The flag named is one the update command has.
	if res := r.run("receiver", "update", "lab1", "scanner1", "--allow-aet-from", "STRANGER@127.0.0.1/32"); res.code != 0 {
		t.Errorf("the flag the line names is refused: %+v", res)
	}
}
