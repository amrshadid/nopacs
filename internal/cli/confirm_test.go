// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestOneConfirmationModel guards the one model of the commands that remove,
// revoke or skip something for good: without a terminal and without --yes
// nothing is sent and the exit is 2; --dry-run says what would happen, sends
// nothing and exits 0; --dry-run with --yes is wrong usage; on a terminal a
// wrong name typed stops it (exit 2, nothing sent) and the right name goes
// on; --yes goes on without asking.
func TestOneConfirmationModel(t *testing.T) {
	r := newArchiveRig(t)
	r.must("storage", "add", "lab1", "old", "--type", "dir", "--root", "fast")
	r.must("receiver", "add", "lab1", "scanner2", "--storage", "main", "--port", "11113", "--aet", "NOPACS2", "--allow-aet", "PRISMA2")
	r.must("sender", "add", "lab1", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS")
	r.must("tenant", "create", "lab9")
	r.must("webhook", "create", "lab1", "platform", "https://hooks.lab.example/in")
	r.must("webhook", "create", "lab1", "gone", "https://hooks.lab.example/gone")
	r.must("key", "create", "--holder", "ci")
	r.must("grant", "set", "k00000000001", "--role", "reader", "--tenant", "lab1")
	for _, c := range []struct {
		args []string
		name string
		done string
		// reads says the command reads the tenant's receivers before it asks,
		// to name what would block the removal; it still changes nothing.
		reads bool
	}{
		{[]string{"tenant", "remove", "lab9"}, "lab9", "unregistered", false},
		{[]string{"storage", "remove", "lab1", "old"}, "old", "removed", true},
		{[]string{"receiver", "remove", "lab1", "scanner2"}, "scanner2", "removed", false},
		{[]string{"sender", "remove", "lab1", "pacs"}, "pacs", "removed", false},
		{[]string{"webhook", "skip", "lab1", "platform"}, "platform", "moved past one event", false},
		{[]string{"webhook", "delete", "lab1", "gone"}, "gone", "removed", false},
		{[]string{"grant", "remove", "k00000000001", "--tenant", "lab1"}, "k00000000001", "holds no grant", false},
		{[]string{"key", "revoke", "k00000000001"}, "k00000000001", "revoked", false},
	} {
		what := strings.Join(c.args[:2], " ")
		before := r.fake.Requests()
		if res := r.run(c.args...); res.code != 2 || !strings.Contains(res.stderr, "run it again with --yes") {
			t.Errorf("%s without a terminal and --yes: %+v, want exit 2", what, res)
		}
		res := r.run(append(c.args, "--dry-run")...)
		if res.code != 0 || !strings.HasPrefix(res.stdout, "dry run: this would ") || !strings.HasSuffix(res.stdout, "; nothing was sent\n") {
			t.Errorf("%s --dry-run: %+v", what, res)
		}
		if res := r.run(append(c.args, "--dry-run", "--yes")...); res.code != 2 {
			t.Errorf("%s --dry-run --yes: %+v, want exit 2", what, res)
		}
		if res := typed(r.env, "not-it\n", c.args...); res.code != 2 || !strings.Contains(res.stderr, "typed is not") ||
			!strings.Contains(res.stderr, "Type ") {
			t.Errorf("%s with a wrong name typed: %+v", what, res)
		}
		if got := r.fake.Requests(); got != before && !c.reads {
			t.Errorf("%s: the refusals and the dry run sent %d requests", what, got-before)
		}
		if res := typed(r.env, c.name+"\n", c.args...); res.code != 0 || !strings.Contains(res.stdout, c.done) {
			t.Errorf("%s with the name typed: %+v", what, res)
		}
	}
	// --yes goes on without asking, with nothing on standard input.
	r.must("webhook", "create", "lab1", "again", "https://hooks.lab.example/again")
	if res := r.run("webhook", "delete", "lab1", "again", "--yes"); res.code != 0 || !strings.Contains(res.stdout, "removed") {
		t.Errorf("webhook delete --yes: %+v", res)
	}
}

// TestTransferCreateWait guards "transfer create --wait": the job the
// transfer made is followed until it ends, as "job watch" does, and the
// exit code says how it ended; --wait with --preview is wrong usage.
func TestTransferCreateWait(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("tenant", "create", "lab2")
	r.fake.FailAfter(nopacsv1connect.MonitorServiceWatchProcedure, 0, connect.CodeUnavailable, streamEndedMessage)
	finishLater(t, r, "job_1", v1.JobState_JOB_STATE_DONE)
	res := r.run("transfer", "create", "lab1", "pat-a/stu-1", "--to", "lab2", "--via", "from-lab1", "--reason", "study belongs to lab2", "--wait")
	if res.code != 0 || field(res.stdout, "State") != "done" {
		t.Errorf("transfer create --wait: %+v", res)
	}
	if res := r.run("transfer", "create", "lab1", "pat-a/stu-1", "--to", "lab2", "--reason", "x", "--preview", "--wait"); res.code != 2 {
		t.Errorf("--preview with --wait: %+v, want exit 2", res)
	}
}
