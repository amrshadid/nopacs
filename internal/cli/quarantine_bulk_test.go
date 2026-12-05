// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/fault"
)

// seedBulk puts six records in lab1, newest first: three held for a bad
// label (two at scanner1, in reception rcp-1, one at scanner2, in rcp-2), a
// held file too large whose bytes were never kept, a held file that is not
// DICOM at scanner2, and a released one.
func seedBulk(r *rig) {
	add := func(id string, reason v1.QuarantineReason, state v1.QuarantineState, receiver, reception string, kept bool, age time.Duration) {
		r.fake.AddQuarantined("lab1", &v1.QuarantinedFile{Id: id, Reason: reason, State: state, Receiver: receiver, Reception: reception,
			SizeBytes: 100, ContentKept: kept, QuarantineTime: timestamppb.New(fixedNow.Add(-age))}, "")
	}
	held, bad := v1.QuarantineState_QUARANTINE_STATE_HELD, v1.QuarantineReason_QUARANTINE_REASON_BAD_LABEL
	add("b1", bad, held, "scanner1", "rcp-1", true, 1*time.Hour)
	add("b2", bad, held, "scanner1", "rcp-1", true, 2*time.Hour)
	add("b3", bad, held, "scanner2", "rcp-2", true, 3*time.Hour)
	add("b4", v1.QuarantineReason_QUARANTINE_REASON_TOO_LARGE, held, "scanner1", "", false, 4*time.Hour)
	add("b5", v1.QuarantineReason_QUARANTINE_REASON_NOT_DICOM, held, "scanner2", "", true, 5*time.Hour)
	add("b6", v1.QuarantineReason_QUARANTINE_REASON_LABEL_CONFLICT, v1.QuarantineState_QUARANTINE_STATE_RELEASED, "scanner1", "", true, 6*time.Hour)
}

// stateOf returns the states of the files b1 to b6, one letter each: h
// held, r released, x rejected.
func stateOf(t *testing.T, r *rig) string {
	t.Helper()
	letters := map[string]string{"held": "h", "released": "r", "rejected": "x"}
	out := make([]string, 6)
	doc := document(t, r.run("quarantine", "list", "lab1", "--json"))
	for _, x := range doc["files"].([]any) {
		f := x.(map[string]any)
		id := f["id"].(string)
		out[int(id[1]-'1')] = letters[strings.TrimPrefix(strings.ToLower(f["state"].(string)), "quarantine_state_")]
	}
	return strings.Join(out, "")
}

// TestQuarantineReleaseAll guards "quarantine release --all": the filters of
// "quarantine list" select the files (held when no state is given, the
// receiver by --from-receiver and the reason by --quarantine-reason), how
// many there are of each reason is shown, the tenant's name is typed, and
// each file is released by the one-file call; with a file the server
// refuses, the summary says why and the exit status is 5, the files it
// accepted stay released.
func TestQuarantineReleaseAll(t *testing.T) {
	r := newArchiveRig(t)
	seedBulk(r)

	// With no terminal and no --yes nothing is sent that changes a file.
	res := r.run("quarantine", "release", "lab1", "--all")
	if res.code != 2 || !strings.Contains(res.stderr, "nothing was released: this would release 5 held files of tenant lab1") {
		t.Errorf("--all with no terminal and no --yes: %+v", res)
	}
	if got := stateOf(t, r); got != "hhhhhr" {
		t.Fatalf("states after a release that was not confirmed: %s, want hhhhhr", got)
	}
	// Another name typed releases nothing.
	res = typed(r.env, "lab2\n", "quarantine", "release", "lab1", "--all")
	if res.code != 2 || !strings.Contains(res.stderr, "Type the name of tenant lab1 again to go on: ") || stateOf(t, r) != "hhhhhr" {
		t.Errorf("--all with another name typed: %+v, states %s", res, stateOf(t, r))
	}

	// The tenant's name typed: the two bad-label files of scanner1 only.
	res = typed(r.env, "lab1\n", "quarantine", "release", "lab1", "--all", "--quarantine-reason", "bad-label", "--from-receiver", "scanner1", "--reason", "naming rule fixed")
	want := "REASON     FILES\nbad label  2\nreleased 2 of 2 files of tenant lab1\n"
	if res.code != 0 || res.stdout != want {
		t.Errorf("--all by reason and receiver: %+v, want stdout %q", res, want)
	}
	if got := stateOf(t, r); got != "rrhhhr" {
		t.Errorf("states after releasing the bad-label files of scanner1: %s, want rrhhhr", got)
	}
	if show := r.run("quarantine", "show", "lab1", "b1"); !strings.Contains(show.stdout, "Release reason:   naming rule fixed\n") {
		t.Errorf("the reason given reaches each record:\n%s", show.stdout)
	}

	// The rest: one file's bytes were never kept, so the server refuses it.
	res = r.run("quarantine", "release", "lab1", "--all", "--yes")
	wantOut := "released 2 of 3 files of tenant lab1\nrefused 1, left as they were:\n  1  the file is rejected, or its content was never kept\n"
	if res.code != 5 || res.stdout != wantOut || !strings.Contains(res.stderr, "1 of 3 files were refused and left as they were") {
		t.Errorf("--all with a file refused: %+v, want exit 5 and stdout %q", res, wantOut)
	}
	if got := stateOf(t, r); got != "rrrhrr" {
		t.Errorf("states after the rest: %s, want rrrhrr (the file refused stays held)", got)
	}

	// The summary as a document, and nothing to do once nothing matches.
	doc := document(t, r.run("quarantine", "release", "lab1", "--all", "--yes", "--quarantine-reason", "not-dicom", "--json"))
	if doc["matched"] != float64(0) || doc["done"] != float64(0) {
		t.Errorf("--all --json with no file held for the reason: %v", doc)
	}
	res = r.run("quarantine", "release", "lab1", "--all", "--yes", "--since", "30m")
	if res.code != 0 || res.stdout != "no quarantined file of tenant lab1 matches; nothing was released\n" {
		t.Errorf("--all with no file selected: %+v", res)
	}
}

// TestQuarantineRejectAll guards "quarantine reject --all": one reason for
// every file selected, the tenant's name typed, --reception selecting the
// files of one reception, a file the server will not reject (a released one,
// asked for by --state) refused with its reason and exit 5, and the summary
// as a document.
func TestQuarantineRejectAll(t *testing.T) {
	r := newArchiveRig(t)
	seedBulk(r)

	if res := r.run("quarantine", "reject", "lab1", "--all"); res.code != 2 || !strings.Contains(res.stderr, `required flag(s) "reason" not set`) {
		t.Errorf("--all with no reason: %+v", res)
	}
	res := r.run("quarantine", "reject", "lab1", "--all", "--reason", "stray files")
	if res.code != 2 || !strings.Contains(res.stderr, "nothing was rejected: this would remove for good the bytes of 5 held files of tenant lab1; their records stay") {
		t.Errorf("--all with no terminal and no --yes: %+v", res)
	}
	if got := stateOf(t, r); got != "hhhhhr" {
		t.Fatalf("states after a reject that was not confirmed: %s", got)
	}
	res = typed(r.env, "lab1\n", "quarantine", "reject", "lab1", "--all", "--reception", "rcp-2", "--reason", "sent by mistake")
	if res.code != 0 || !strings.HasSuffix(res.stdout, "rejected 1 of 1 files of tenant lab1\n") || stateOf(t, r) != "hhxhhr" {
		t.Errorf("--all for one reception: %+v, states %s", res, stateOf(t, r))
	}
	if show := r.run("quarantine", "show", "lab1", "b3"); !strings.Contains(show.stdout, "Reject reason:    sent by mistake\n") {
		t.Errorf("the reason reaches the record:\n%s", show.stdout)
	}

	// A released file is selected by --state and refused by the server.
	res = r.run("quarantine", "reject", "lab1", "--all", "--state", "released", "--yes", "--reason", "x")
	wantOut := "rejected 0 of 1 files of tenant lab1\nrefused 1, left as they were:\n  1  the file is released\n"
	if res.code != 5 || res.stdout != wantOut {
		t.Errorf("--all --state released: %+v, want exit 5 and stdout %q", res, wantOut)
	}
	doc := document(t, r.run("quarantine", "reject", "lab1", "--all", "--yes", "--reason", "clean up", "--json"))
	if doc["matched"] != float64(4) || doc["done"] != float64(4) || doc["failed"] != float64(0) || len(doc["refused"].([]any)) != 0 {
		t.Errorf("--all --json: %v", doc)
	}
	if got := stateOf(t, r); got != "xxxxxr" {
		t.Errorf("states after rejecting everything held: %s, want xxxxxr", got)
	}
}

// TestQuarantineAllStopsWhenUnavailable guards that a bulk decision of one
// call a file (a release naming a storage) stops at a server that cannot be reached, with what it did and what it left: the
// first file is released, the second is answered unavailable, and the
// summary says two files were not asked; the exit status is the error's,
// and the files left are still held so running it again goes on.
func TestQuarantineAllStopsWhenUnavailable(t *testing.T) {
	r := newArchiveRig(t)
	seedBulk(r)
	r.fake.FailAfter(nopacsv1connect.QuarantineServiceReleaseQuarantinedFileProcedure, 1, connect.CodeUnavailable, "the tenant's database does not answer")
	res := r.run("quarantine", "release", "lab1", "--all", "--yes", "--quarantine-reason", "bad-label", "--storage", "main")
	if res.code != 9 || !strings.HasPrefix(res.stdout, "released 1 of 3 files of tenant lab1\nnot asked 2: stopped (the tenant's database does not answer)") ||
		!strings.Contains(res.stderr, "the tenant's database does not answer") {
		t.Errorf("--all against a server that stops answering: %+v", res)
	}
	if got := stateOf(t, r); got != "rhhhhr" {
		t.Errorf("states after the stop: %s, want only the first released", got)
	}
}

// TestQuarantineAllStopsWhenTenantMoved guards that a precondition failure
// naming the tenant (moved or fenced) stops a bulk decision of one call a
// file (a release naming a storage) after the first
// file rather than being counted as a refusal of each file: nothing more is
// asked, the summary says how many were not asked, and the exit status is 5.
func TestQuarantineAllStopsWhenTenantMoved(t *testing.T) {
	for _, reason := range []string{"TENANT_MOVED", "TENANT_FENCED"} {
		r := newArchiveRig(t)
		seedBulk(r)
		r.fake.FailWithReason(nopacsv1connect.QuarantineServiceReleaseQuarantinedFileProcedure, fault.Precondition, "the tenant cannot be changed", reason, 0)
		before := r.fake.Requests()
		res := r.run("quarantine", "release", "lab1", "--all", "--yes", "--quarantine-reason", "bad-label", "--storage", "main")
		if res.code != 5 || !strings.HasPrefix(res.stdout, "released 0 of 3 files of tenant lab1\nnot asked 3: stopped (") || strings.Contains(res.stdout, "refused") {
			t.Errorf("%s: %+v, want exit 5 and a stop with three files not asked", reason, res)
		}
		// One list call and one release call: the loop ended at the first answer.
		if got := r.fake.Requests() - before; got != 2 {
			t.Errorf("%s: %d requests were sent, want 2", reason, got)
		}
	}
}

// TestQuarantineAllDecidedByTheServer guards that a bulk decision the
// server's bulk call takes is one list, one preview and one confirm, not a
// call a file; and that a server that stops answering between the preview
// and its confirm stops the command with every file still held and named
// not asked.
func TestQuarantineAllDecidedByTheServer(t *testing.T) {
	r := newArchiveRig(t)
	seedBulk(r)
	before := r.fake.Requests()
	if res := r.run("quarantine", "reject", "lab1", "--all", "--yes", "--quarantine-reason", "bad-label", "--reason", "stray files"); res.code != 0 ||
		res.stdout != "rejected 3 of 3 files of tenant lab1\n" {
		t.Errorf("reject --all: %+v", res)
	}
	if got := r.fake.Requests() - before; got != 3 {
		t.Errorf("reject --all of 3 files sent %d requests, want a list, a preview and a confirm", got)
	}

	r = newArchiveRig(t)
	seedBulk(r)
	r.fake.FailAfter(nopacsv1connect.QuarantineServiceDecideQuarantinedFilesProcedure, 1, connect.CodeUnavailable, "the tenant's database does not answer")
	res := r.run("quarantine", "release", "lab1", "--all", "--yes", "--quarantine-reason", "bad-label")
	if res.code != 9 || !strings.HasPrefix(res.stdout, "released 0 of 3 files of tenant lab1\nnot asked 3: stopped (the tenant's database does not answer)") {
		t.Errorf("--all against a server that stops answering: %+v", res)
	}
	if got := stateOf(t, r); got != "hhhhhr" {
		t.Errorf("states after the stop: %s, want every bad-label file still held", got)
	}
}

// TestQuarantineAllStateWording guards what a bulk decision tells the person
// to confirm for a state other than held: it names the state chosen and what
// the server does with it, not "held files" nor the removal of bytes.
func TestQuarantineAllStateWording(t *testing.T) {
	r := newArchiveRig(t)
	seedBulk(r)
	res := r.run("quarantine", "release", "lab1", "--all", "--state", "released")
	if res.code != 2 || !strings.Contains(res.stderr, "this would ask the server to release 1 released files of tenant lab1: a released file is answered as it stands, and a rejected one is refused") ||
		strings.Contains(res.stderr, "held files") {
		t.Errorf("release --all --state released: %+v", res)
	}
	res = r.run("quarantine", "reject", "lab1", "--all", "--state", "released", "--reason", "x")
	if res.code != 2 || !strings.Contains(res.stderr, "this would ask the server to reject 1 released files of tenant lab1: a rejected file is answered as it stands, a released one is refused, and no held file's bytes are removed") ||
		strings.Contains(res.stderr, "remove for good") {
		t.Errorf("reject --all --state released: %+v", res)
	}
}

// TestQuarantineAllUsage guards the usage rules of --all: it takes the tenant
// alone, an id needs no --all, the filters need --all, and --receiver (the
// receiver a file is released at) is refused beside it, each before anything
// is sent.
func TestQuarantineAllUsage(t *testing.T) {
	r := newArchiveRig(t)
	seedBulk(r)
	before := r.fake.Requests()
	for name, args := range map[string][]string{
		"--all and an id":                {"quarantine", "release", "lab1", "b1", "--all", "--yes"},
		"no id and no --all":             {"quarantine", "release", "lab1"},
		"a filter and an id":             {"quarantine", "release", "lab1", "b1", "--since", "7d"},
		"--receiver with --all":          {"quarantine", "release", "lab1", "--all", "--receiver", "scanner2", "--yes"},
		"reject --all and an id":         {"quarantine", "reject", "lab1", "b1", "--all", "--reason", "x", "--yes"},
		"reject a filter and an id":      {"quarantine", "reject", "lab1", "b1", "--from-receiver", "scanner1", "--reason", "x", "--yes"},
		"reject no id and no --all":      {"quarantine", "reject", "lab1", "--reason", "x", "--yes"},
		"a state that is not a state":    {"quarantine", "release", "lab1", "--all", "--state", "sideways", "--yes"},
		"an until before its since":      {"quarantine", "release", "lab1", "--all", "--since", "1d", "--until", "2d", "--yes"},
		"a quarantine reason not a name": {"quarantine", "reject", "lab1", "--all", "--quarantine-reason", "sideways", "--reason", "x", "--yes"},
	} {
		if res := r.run(args...); res.code != 2 || res.stdout != "" {
			t.Errorf("%s: %+v, want a usage error", name, res)
		}
	}
	if got := r.fake.Requests(); got != before {
		t.Errorf("%d requests were sent for commands that are wrong", got-before)
	}
	offered := runWith(nil, "__complete", "quarantine", "release", "lab1", "--quarantine-reason", "").stdout
	if !strings.Contains(offered, "bad-label\n") {
		t.Errorf("--quarantine-reason completion does not offer the reasons:\n%s", offered)
	}
}
