// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"strings"
	"testing"

	connect "connectrpc.com/connect/v2"
	"github.com/spf13/cobra"
	"google.golang.org/protobuf/types/known/timestamppb"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/cli"
	"github.com/amrshadid/nopacs/internal/fault"
)

// TestRootHelpExplainsTheArchive guards the first page a person reads: it says
// what nopacs is, draws how the things connect, gives the first steps, and
// lists the commands by task; the connection rules and the exit codes are
// asked for by name and are not on it.
func TestRootHelpExplainsTheArchive(t *testing.T) {
	out := runWith(nil, "--help").stdout
	for _, want := range []string{
		"nopacs is a medical imaging archive. It receives DICOM, de-identifies it,",
		"How the things fit together:", "└ tenant", "├ storage", "├ receiver", "patient > study > series > instance",
		"First steps", "nopacs tenant create lab1", "nopacs tenant status lab1",
		"Set up a tenant:", "Find and read:", "Move data in and out:", "Watch arrivals:", "Change and keep:", "Access:",
		"Connect other systems:", "The installation:", "Other:",
		"nopacs help connecting", "nopacs help roles", "nopacs help exit-codes",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("root help lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"Exit codes:", "--tls-client-cert and --tls-client-key. A", "Additional Commands:"} {
		if strings.Contains(out, not) {
			t.Errorf("root help still holds %q", not)
		}
	}
	if strings.Index(out, "Set up a tenant:") > strings.Index(out, "Find and read:") {
		t.Errorf("the groups are not in the order of the work:\n%s", out)
	}
}

// TestHelpTopics guards the pages that name no command: connecting, roles and
// exit-codes, each printed by "nopacs help NAME", and the help of a command and
// of an unknown topic as before.
func TestHelpTopics(t *testing.T) {
	for topic, wants := range map[string][]string{
		"connecting": {"--tls-client-cert", "NOPACS_KEY", "context"},
		"roles":      {"reader    see the catalog", "writer    also store files", "operator  also send", "admin     also change configuration"},
		"exit-codes": {"   2  wrong usage", "  11  a job ended partial"},
	} {
		res := runWith(nil, "help", topic)
		if res.code != 0 {
			t.Errorf("help %s: %+v", topic, res)
		}
		for _, want := range wants {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("help %s lacks %q:\n%s", topic, want, res.stdout)
			}
		}
	}
	if res := runWith(nil, "help", "tenant", "create"); !strings.Contains(res.stdout, "Create a tenant and make its tables") {
		t.Errorf("help of a command: %+v", res)
	}
	if res := runWith(nil, "help", "nonsense"); res.code != 2 || res.stdout != "" || strings.Count(res.stderr, "\n") != 1 ||
		!strings.Contains(res.stderr, "no command or topic named nonsense; topics: connecting, roles, exit-codes") {
		t.Errorf("help of an unknown topic: %+v", res)
	}
	if grant := runWith(nil, "grant", "--help").stdout; !strings.Contains(grant, "Roles:\n  reader    see the catalog") {
		t.Errorf("grant help lacks what each role allows:\n%s", grant)
	}
}

// TestEveryCommandIsInAGroup guards the command list's grouping: every command
// the root shows, help and completion included, belongs to one group, so none
// falls under a heading of leftovers.
func TestEveryCommandIsInAGroup(t *testing.T) {
	for _, c := range cli.Command(cli.Env{}).Commands() {
		if c.Hidden {
			continue
		}
		if c.GroupID == "" {
			t.Errorf("%s is in no group", c.Name())
		}
	}
}

// TestEveryNounSaysWhatItNeedsAndWhatUsesIt guards the page of every noun: it
// has a Needs line, a Used by line and an example, so a person reads what a
// thing depends on and what depends on it where they already look.
func TestEveryNounSaysWhatItNeedsAndWhatUsesIt(t *testing.T) {
	for _, c := range cli.Command(cli.Env{}).Commands() {
		if c.Hidden || len(c.Commands()) == 0 || c.Name() == "help" || c.Name() == "completion" {
			continue
		}
		long := c.Long
		if !strings.Contains(long, "\nNeeds:    ") || !strings.Contains(long, "\nUsed by:  ") || strings.TrimSpace(c.Example) == "" {
			t.Errorf("%s: no Needs, Used by or example in its help", c.Name())
		}
		first, _, _ := strings.Cut(long, "\n\n")
		if strings.Contains(first, "Needs:") {
			t.Errorf("%s: the Needs line is before the definition", c.Name())
		}
	}
	out := runWith(nil, "receiver", "--help").stdout
	for _, want := range []string{"Needs:    a storage (nopacs storage create)", "Used by:  receptions", "Examples:", "nopacs receiver create lab1 scanner1"} {
		if !strings.Contains(out, want) {
			t.Errorf("receiver help lacks %q:\n%s", want, out)
		}
	}
	// A senders' page names no product.
	if sender := runWith(nil, "sender", "--help").stdout; strings.Contains(strings.ToLower(sender), "orthanc") {
		t.Errorf("the sender help names a product:\n%s", sender)
	}
}

// TestNextLineAfterACreate guards the line that names the step after a create,
// written only for a person: on a terminal, never with --json and never when
// standard output is a pipe.
func TestNextLineAfterACreate(t *testing.T) {
	r := newRig(t)
	piped := r.run("tenant", "create", "lab0")
	if strings.Contains(piped.stderr, "Next:") {
		t.Errorf("a pipe was given a Next line: %q", piped.stderr)
	}
	asked := typed(r.env, "", "tenant", "create", "lab1", "--json")
	if strings.Contains(asked.stderr, "Next:") {
		t.Errorf("--json was given a Next line: %q", asked.stderr)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"tenant", "create", "lab2"}, "Next: give it a storage (nopacs storage create lab2 main --type dir --root NAME), then a profile and a receiver that admits your scanner; nopacs tenant status lab2 shows what is missing."},
		{[]string{"storage", "create", "lab2", "main", "--type", "dir", "--root", "fast"}, "Next: a receiver writes to it (nopacs receiver create lab2 scanner1 --storage main"},
		{[]string{"receiver", "create", "lab2", "scanner1", "--storage", "main", "--port", "11112", "--aet", "NOPACS", "--allow-aet", "PRISMA1", "--enabled"},
			"Next: send to it: point the scanner at this server, port 11112, called AE title NOPACS; then nopacs reception list lab2 shows what arrives."},
		{[]string{"receiver", "create", "lab2", "scanner2", "--storage", "main", "--port", "11113", "--aet", "NOPACS2", "--allow-aet", "PRISMA1"},
			"Next: it is off: nopacs receiver update lab2 scanner2 --enabled turns it on."},
		{[]string{"profile", "create", "lab2", "research", "--base", "annex-e/basic:2026d"}, "Next: try it (nopacs profile try lab2 --profile research@1 FILE), then point a receiver at it (--profile research@1)."},
		{[]string{"key", "create", "--holder", "alice"}, "Next: this key can do nothing yet: nopacs grant set k00000000001 --role reader --tenant TENANT. Use it with NOPACS_KEY or --key-file, and --server."},
		{[]string{"key", "create", "--holder", "bob", "--role", "reader", "--tenant", "lab2"}, "Next: Use it with NOPACS_KEY or --key-file, and --server."},
	} {
		res := typed(r.env, "", c.args...)
		if res.code != 0 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: exit %d, standard error %q, want it to hold %q", c.args, res.code, res.stderr, c.want)
		}
	}
	r.must("sender", "add", "lab2", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS")
	seedArchive(r)
	if job := typed(r.env, "", "job", "create", "lab2", "--sender", "pacs", "pat-a"); !strings.Contains(job.stderr, "Next: nopacs job watch lab2 ") || !strings.HasSuffix(job.stderr, "(or add --wait).\n") {
		t.Errorf("job create: %+v", job)
	}
}

// TestTenantStatusSaysWhetherItCanReceive guards the checklist at the top of
// the status: a tenant with nothing says what each step needs and the command
// that makes it, the steps filled in turn become yes, and one that has an up
// receiver says so on one line with its port and AE title.
func TestTenantStatusSaysWhetherItCanReceive(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	res := r.run("tenant", "status", "lab1")
	if res.code != 0 {
		t.Fatalf("status: %+v", res)
	}
	for _, want := range []string{"Ready to receive: no\n", "NEEDED", "HAVE IT",
		"a storage              no  ", "nopacs storage create lab1 main --type dir --root NAME",
		"a receiver that is up  no", "nopacs receiver create lab1 scanner1 --storage main --profile basic@1 --aet NOPACS --allow-aet-from SCANNER@10.0.0.0/24 --enabled"} {
		if !strings.Contains(res.stdout, want) {
			t.Errorf("a new tenant's status lacks %q:\n%s", want, res.stdout)
		}
	}
	r.must("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast")
	if res := r.run("tenant", "status", "lab1"); !strings.Contains(res.stdout, "a storage              yes      main") ||
		!strings.Contains(res.stdout, "nopacs receiver create lab1 scanner1 --storage main") {
		t.Errorf("status with a storage:\n%s", res.stdout)
	}
	r.must("receiver", "create", "lab1", "scanner1", "--storage", "main", "--port", "11112", "--aet", "NOPACS", "--allow-aet", "PRISMA1", "--enabled")
	if down := r.run("tenant", "status", "lab1"); !strings.Contains(down.stdout, "scanner1 is unknown; nopacs receiver show lab1 scanner1") {
		t.Errorf("status of a receiver that is not up:\n%s", down.stdout)
	}
	r.fake.SetReceiverHealth("lab1", "scanner1", &v1.ReceiverHealth{State: v1.ReceiverState_RECEIVER_STATE_UP})
	up := r.run("tenant", "status", "lab1")
	if !strings.HasPrefix(up.stdout, "Ready to receive: yes (scanner1 on port 11112, AE NOPACS)\n\n") {
		t.Errorf("status of a tenant that can receive:\n%s", up.stdout)
	}
	if !strings.Contains(up.stdout, "RECEIVER") || !strings.Contains(up.stdout, "PORT") || !strings.Contains(up.stdout, "PROFILE") || !strings.Contains(up.stdout, "11112") {
		t.Errorf("the receiver table lacks its port and profile:\n%s", up.stdout)
	}
	if doc := r.run("tenant", "status", "lab1", "--json"); strings.Contains(doc.stdout, "Ready to receive") {
		t.Errorf("--json holds the checklist:\n%s", doc.stdout)
	}
}

// TestProfileCreateFromABase guards "profile create --base": a first profile
// from a base the server ships, with no file; the flag is refused beside a
// document, and one of the three is required.
func TestProfileCreateFromABase(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	res := r.run("profile", "create", "lab1", "research", "--base", "annex-e/basic:2026d")
	if res.code != 0 || field(res.stdout, "Name") != "research" || field(res.stdout, "Version") != "1" || field(res.stdout, "Bases") != "annex-e/basic:2026d" || field(res.stdout, "Own rules") != "0" {
		t.Errorf("profile create --base: %+v", res)
	}
	if res := r.run("profile", "create", "lab1", "other", "--base", "annex-e/basic:2026d", "--document", "x.json"); res.code != 2 {
		t.Errorf("--base with --document: %+v, want exit 2", res)
	}
	if res := r.run("profile", "create", "lab1", "other"); res.code != 2 || !strings.Contains(res.stderr, "base") {
		t.Errorf("no document: %+v, want exit 2 naming --base", res)
	}
	r.fake.SetCallerMasked(false)
	if bases := r.run("profile", "bases"); !strings.Contains(bases.stdout, "Start a profile from one: nopacs profile create <tenant> NAME --base ") {
		t.Errorf("profile bases does not point to --base:\n%s", bases.stdout)
	}
}

// TestRefusalsSayHowToMendThem guards the line after a refusal the server
// words by its cause: each is followed by the command that mends it, from the
// one table of hints.
func TestRefusalsSayHowToMendThem(t *testing.T) {
	r := newArchiveRig(t)
	for _, c := range []struct {
		proc string
		msg  string
		args []string
		want string
	}{
		{nopacsv1connect.StorageServiceCreateStorageProcedure, "storage.directory.root: the installation lists no directory root named fast",
			[]string{"storage", "create", "lab1", "x", "--type", "dir", "--root", "fast"}, "an admin of the installation allows it with: nopacs setting add storage.directory-roots fast=/path/to/dir"},
		{nopacsv1connect.ReceiverServiceCreateReceiverProcedure, "receiver.dimse.port: the port 12281 is not among the ports the installation allotted to this tenant (its setting receiver.ports)",
			[]string{"receiver", "create", "lab1", "x", "--storage", "main", "--port", "12281", "--aet", "X"}, "nopacs setting add receiver.ports 12281 --tenant lab1"},
		{nopacsv1connect.ReceiverServiceCreateReceiverProcedure, "receiver.as_received: the tenant's setting receiver.allow-as-received does not allow a receiver that archives as received; name a profile version",
			[]string{"receiver", "create", "lab1", "x", "--storage", "main", "--port", "11200", "--aet", "X"}, "nopacs profile list lab1; none yet: nopacs profile create lab1 NAME --base annex-e/basic:2026d), or, for test data only, an admin of the installation lets receivers keep what arrives as received with: nopacs setting set receiver.allow-as-received true --tenant lab1"},
		{nopacsv1connect.NodeServiceCreateNodeProcedure, "node.dimse.port: the port is not among those the installation's sender.destinations allows for this host",
			[]string{"node", "create", "lab1", "pacs", "--receiver", "scanner1", "--host", "pacs.lab.example", "--port", "11115", "--called-aet", "PACS", "--calling-aet", "NOPACS"},
			"nopacs setting add sender.destinations 'pacs.lab.example ports=...,11115'"},
		{nopacsv1connect.StorageServiceCreateStorageProcedure, "storage.directory: the directory is, contains or lies inside the directory of the storage main; give this storage a directory of its own with a path",
			[]string{"storage", "create", "lab1", "second", "--type", "dir", "--root", "fast"}, "--path NAME"},
		{nopacsv1connect.ReceiverServiceUpdateReceiverProcedure, "receiver.profile: the tenant has no profile version research@7",
			[]string{"receiver", "update", "lab1", "scanner1", "--profile", "research@7"}, "the tenant's versions of research: nopacs profile versions lab1 research"},
	} {
		r.fake.FailWith(c.proc, connect.CodeFailedPrecondition, c.msg)
		res := r.run(c.args...)
		// The command line names the flag for the server's field, so only the
		// words after the field are the server's own.
		words := c.msg[strings.Index(c.msg, ": ")+2:]
		if res.code != 5 || !strings.Contains(res.stderr, words) || !strings.Contains(res.stderr, "\nnopacs: ") || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: exit %d, standard error %q, want the hint %q", c.args, res.code, res.stderr, c.want)
		}
		if json := r.run(append(c.args, "--json")...); strings.Contains(json.stderr, "nopacs setting add") && strings.Count(json.stderr, "\n") != 1 {
			t.Errorf("--json error with a hint line: %q", json.stderr)
		}
	}
}

// TestHeldRefusalIsNotDoubled guards the line of a delete a hold refuses: the
// server's sentence already ends with the reason, so the line says it once, and
// then says how to find and release the hold.
func TestHeldRefusalIsNotDoubled(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	r.fake.FailWithReason(nopacsv1connect.CorrectionServiceDeleteProcedure, fault.Precondition, "a hold covers the data (hold_a)", fault.ReasonHeld, 0)
	res := r.run("correction", "delete", "lab1", "pat-a", "--reason", "x", "--yes")
	if res.code != 5 || strings.Count(res.stderr, "HELD") != 1 || !strings.Contains(res.stderr, "HELD: a hold covers the data (hold_a)") {
		t.Errorf("a delete refused for a hold: %+v", res)
	}
	if !strings.Contains(res.stderr, "nopacs: a hold covers it: nopacs hold list lab1 --state active; release one with nopacs hold release lab1 HOLD_ID --reason TEXT") {
		t.Errorf("no hint after the refusal: %q", res.stderr)
	}
}

// TestHeldRefusalEndingInItsReasonSaysItOnce guards the line of a refusal
// whose message already ends with its reason in parentheses, as the server's
// hold refusals do: the reason is the prefix only.
func TestHeldRefusalEndingInItsReasonSaysItOnce(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	r.fake.FailWithReason(nopacsv1connect.CorrectionServiceDeleteProcedure, fault.Precondition, "a hold covers the data the delete would remove (HELD)", fault.ReasonHeld, 0)
	res := r.run("correction", "delete", "lab1", "pat-a", "--reason", "x", "--yes")
	if res.code != 5 || strings.Count(res.stderr, "HELD") != 1 || !strings.Contains(res.stderr, "HELD: a hold covers the data the delete would remove") {
		t.Errorf("a delete refused for a hold: %+v", res)
	}
	if !strings.Contains(res.stderr, "--reason TEXT --yes") {
		t.Errorf("the hint to release a hold leaves out --yes: %q", res.stderr)
	}
}

// TestUsedByOnShow guards the relations a show names: a storage, a profile and
// a sender say what uses them, read from the tenant's receivers and jobs.
func TestUsedByOnShow(t *testing.T) {
	r := newArchiveRig(t)
	r.must("storage", "create", "lab1", "spare", "--type", "dir", "--root", "fast")
	if main := r.run("storage", "show", "lab1", "main"); field(main.stdout, "Used by") != "receiver scanner1" {
		t.Errorf("storage show:\n%s", main.stdout)
	}
	if spare := r.run("storage", "show", "lab1", "spare"); field(spare.stdout, "Used by") != "nothing yet" {
		t.Errorf("storage show of an unused storage:\n%s", spare.stdout)
	}
	r.must("profile", "create", "lab1", "research", "--base", "annex-e/basic:2026d")
	r.must("profile", "create", "lab1", "research", "--document", writeFile(t, t.TempDir(), "v2.json", keepStudyIDJSON))
	r.must("receiver", "update", "lab1", "scanner1", "--profile", "research@1")
	show := r.run("profile", "show", "lab1", "research")
	if field(show.stdout, "Used by") != "receiver scanner1 (research@1)" || field(show.stdout, "Latest version") != "2" ||
		field(show.stdout, "Not the latest") != "receiver scanner1 runs research@1; latest is 2" {
		t.Errorf("profile show:\n%s", show.stdout)
	}
	r.must("sender", "create", "lab1", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS")
	r.must("receiver", "update", "lab1", "scanner1", "--forward-to", "pacs")
	if sender := r.run("sender", "show", "lab1", "pacs"); field(sender.stdout, "Used by") != "receiver scanner1 (forward-to)" {
		t.Errorf("sender show:\n%s", sender.stdout)
	}
	if list := r.run("receiver", "list", "lab1"); !strings.Contains(list.stdout, "research@1") || !strings.Contains(list.stdout, "PROFILE") {
		t.Errorf("receiver list has no PROFILE:\n%s", list.stdout)
	}
}

// TestPatientAndStudyShowTheirChildren guards the two pages that walk down the
// archive: a patient lists its studies and a study its series, each with what
// to name next, a covering hold is said where it applies, and the archive ids
// wait for --verbose.
func TestPatientAndStudyShowTheirChildren(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	r.fake.AddHold("lab1", &v1.Hold{Id: "hold_a", Target: &v1.HoldTarget{PatientLabel: "pat-a"}, Reason: "litigation 114", State: v1.HoldState_HOLD_STATE_ACTIVE, PlaceTime: timestamppb.New(fixedNow)})
	p := r.run("patient", "show", "lab1", "pat-a")
	for _, want := range []string{"Held:      yes, hold hold_a (litigation 114)\n", "Studies (show one: nopacs study show lab1 pat-a/STUDY):\n", "STUDY  DATE      MODALITIES  SERIES  SIZE\n", "stu-1  20240105  CT, MR"} {
		if !strings.Contains(p.stdout, want) {
			t.Errorf("patient show lacks %q:\n%s", want, p.stdout)
		}
	}
	if strings.Contains(p.stdout, "ID:") {
		t.Errorf("patient show holds an archive id without --verbose:\n%s", p.stdout)
	}
	if v := r.run("patient", "show", "lab1", "pat-a", "--verbose"); !strings.Contains(v.stdout, "ID:") {
		t.Errorf("--verbose lacks the id:\n%s", v.stdout)
	}
	if b := r.run("patient", "show", "lab1", "pat-b"); field(b.stdout, "Held") != "no" {
		t.Errorf("a patient no hold covers:\n%s", b.stdout)
	}
	s := r.run("study", "show", "lab1", "pat-a/stu-1")
	for _, want := range []string{"Held:       yes, hold hold_a", "Series (show one: nopacs series show lab1 pat-a/stu-1/SERIES):\n", "SERIES  MODALITY  DESCRIPTION  INSTANCES  SIZE\n", "ser-1   MR        T1 axial     2          2.0 KiB"} {
		if !strings.Contains(s.stdout, want) {
			t.Errorf("study show lacks %q:\n%s", want, s.stdout)
		}
	}
	if doc := r.run("patient", "show", "lab1", "pat-a", "--json"); strings.Contains(doc.stdout, "Studies (show") {
		t.Errorf("--json holds the table")
	}
}

// TestDeletePreviewsNameWhatBlocks guards the preview of a storage delete: a
// storage a receiver archives to names that receiver at once, on a dry run and
// when a person is asked.
func TestDeletePreviewsNameWhatBlocks(t *testing.T) {
	r := newArchiveRig(t)
	dry := r.run("storage", "delete", "lab1", "main", "--dry-run")
	if dry.code != 5 || !strings.Contains(dry.stdout, "Blocked by: receiver scanner1 archives to it") || !strings.Contains(dry.stderr, "blocked by receiver scanner1, which archives to storage main") ||
		!strings.Contains(dry.stderr, "nopacs receiver update lab1 scanner1 --storage OTHER") {
		t.Errorf("storage delete --dry-run of a storage in use: %+v", dry)
	}
	if asked := typed(r.env, "main\n", "storage", "delete", "lab1", "main"); asked.code != 5 || !strings.Contains(asked.stderr, "nothing was removed: blocked by receiver scanner1") {
		t.Errorf("storage delete asked on a terminal: %+v", asked)
	}
	r.must("storage", "create", "lab1", "spare", "--type", "dir", "--root", "fast")
	if ok := r.run("storage", "delete", "lab1", "spare", "--dry-run"); ok.code != 0 || strings.Contains(ok.stdout, "Blocked by") {
		t.Errorf("a storage nothing uses: %+v", ok)
	}

}

// TestSendJobsShowTheirSenderAsKind guards the KIND column of a job list: a
// send job reads "send <sender>" like every other kind names itself, and a
// finished job with no instance to count shows a dash, not 0%.
func TestSendJobsShowTheirSenderAsKind(t *testing.T) {
	r := newArchiveRig(t)
	r.must("sender", "create", "lab1", "pacs", "--type", "dimse", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS")
	seedArchive(r)
	r.must("job", "create", "lab1", "--sender", "pacs", "pat-a")
	r.must("job", "create", "lab1", "--sender", "pacs", "pat-b")
	r.fake.SetJob("lab1", "job_1", v1.JobState_JOB_STATE_DONE, &v1.JobCounts{Instances: 4, InstancesSent: 4})
	r.fake.SetJob("lab1", "job_2", v1.JobState_JOB_STATE_DONE, &v1.JobCounts{})
	out := r.run("job", "list", "lab1").stdout
	if !strings.Contains(out, "send pacs") {
		t.Errorf("job list names no send kind:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "job_2") && (!strings.Contains(line, "-") || strings.Contains(line, "0%")) {
			t.Errorf("a finished job with nothing to count: %q", line)
		}
		if strings.HasPrefix(line, "job_1") && !strings.Contains(line, "100%") {
			t.Errorf("a finished job: %q", line)
		}
	}
}

// TestSizesAndPluralsInPreviews guards the words of the previews: a size is
// read as a person reads it, and one instance is not "1 instances".
func TestSizesAndPluralsInPreviews(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	res := r.run("correction", "delete", "lab1", "pat-b", "--reason", "x")
	if !strings.Contains(res.stdout, "Bytes:") || !strings.Contains(res.stdout, "1.0 KiB") || strings.Contains(res.stdout, "1024") ||
		!strings.Contains(res.stderr, "(1 instance)") || strings.Contains(res.stderr, "1 instances") {
		t.Errorf("correction delete preview: %+v", res)
	}
}

// TestEveryNounRelationNamesRealCommands guards the Needs and Used by lines:
// each "nopacs NOUN VERB" they name is a command that exists.
func TestEveryNounRelationNamesRealCommands(t *testing.T) {
	root := cli.Command(cli.Env{})
	var walk func(c *cobra.Command)
	checked := 0
	walk = func(c *cobra.Command) {
		for _, line := range strings.Split(c.Long, "\n") {
			for i, part := range strings.Split(line, "(nopacs ") {
				if i == 0 {
					continue
				}
				words := strings.Fields(strings.TrimSuffix(strings.SplitN(part, ")", 2)[0], ","))
				if len(words) == 0 {
					continue
				}
				found, _, err := root.Find(words)
				if err != nil || found == root {
					t.Errorf("%s names the command %q, which does not exist", c.Name(), strings.Join(words, " "))
				}
				checked++
			}
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	if checked < 10 {
		t.Errorf("only %d commands named in the nouns' help", checked)
	}
}

// TestStaleDeleteTokenShowsTheNewPreview guards a delete whose confirm token
// the server refuses as stale: even with --yes the command shows the new
// preview and deletes nothing, exit 5, and makes exactly one confirming call.
func TestStaleDeleteTokenShowsTheNewPreview(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	r.fake.FailOnceAfter(nopacsv1connect.CorrectionServiceDeleteProcedure, 1, connect.CodeFailedPrecondition,
		"the confirm token is not one this server's preview gave, or the target changed since")
	res := r.run("correction", "delete", "lab1", "pat-b", "--reason", "x", "--yes")
	if res.code != 5 || !strings.Contains(res.stderr, "nothing was deleted: the target changed since the preview; run it again") ||
		!strings.Contains(res.stdout, "Target:") || strings.Contains(res.stdout, "deleted pat-b") {
		t.Errorf("a delete with a stale token and --yes: %+v", res)
	}
	if again := r.run("correction", "delete", "lab1", "pat-b", "--reason", "x", "--yes"); again.code != 0 || !strings.Contains(again.stdout, "deleted pat-b") {
		t.Errorf("the same delete run again: %+v", again)
	}
}

// TestMissingThingsAndFullPortsSayWhereToLook guards the line after a refusal
// that has an answer on another page: a missing key, tenant, labeled thing or
// profile version names the command that lists what exists, and a tenant with
// every allotted port held names the setting that allots another.
func TestMissingThingsAndFullPortsSayWhereToLook(t *testing.T) {
	r := newArchiveRig(t)
	for _, c := range []struct {
		proc string
		code connect.Code
		msg  string
		args []string
		want string
	}{
		{nopacsv1connect.AccessServiceSetGrantProcedure, connect.CodeNotFound, "no key has this id",
			[]string{"grant", "set", "kmissing", "--role", "reader", "--tenant", "lab1"}, "nopacs: find the id with: nopacs key list"},
		{nopacsv1connect.AccessServiceSetGrantProcedure, connect.CodeNotFound, "no key has this id",
			[]string{"grant", "set", "kmissing", "--role", "reader", "--tenant", "lab1"}, `no key with id "kmissing"`},
		{nopacsv1connect.CatalogServiceGetPatientProcedure, connect.CodeNotFound, "the tenant has no patient with this label",
			[]string{"patient", "show", "lab1", "pat-x"}, "nopacs: the labels are listed by: nopacs catalog patients lab1"},
		{nopacsv1connect.ProfileServiceGetProfileVersionProcedure, connect.CodeNotFound, "the tenant has no such profile version",
			[]string{"profile", "show", "lab1", "research"}, "nopacs: its versions are listed by: nopacs profile versions lab1 research"},
		{nopacsv1connect.ProfileServiceGetProfileVersionProcedure, connect.CodeNotFound, "the tenant has no such profile version",
			[]string{"profile", "show", "lab1", "research@9"}, "nopacs: its versions are listed by: nopacs profile versions lab1 research\n"},
		{nopacsv1connect.ProfileServiceGetProfileVersionProcedure, connect.CodeNotFound, "the tenant has no such profile version",
			[]string{"profile", "diff", "lab1", "research@1", "research@9"}, `tenant "lab1" does not have both "research@1" and "research@9"`},
		{nopacsv1connect.TransferServiceCreateTransferProcedure, connect.CodeNotFound, "target_tenant: no tenant has this name",
			[]string{"transfer", "create", "lab1", "pat-x", "--to", "zzz", "--reason", "x", "--preview"}, `no tenant named "zzz"`},
		{nopacsv1connect.ReceiverServiceCreateReceiverProcedure, connect.CodeFailedPrecondition, "receiver.dimse.port: every port of the tenant's setting receiver.ports is held by a receiver or by another program",
			[]string{"receiver", "create", "lab1", "x", "--storage", "main", "--aet", "X"}, "nopacs setting add receiver.ports 11112 --tenant lab1"},
	} {
		r.fake.FailWith(c.proc, c.code, c.msg)
		res := r.run(c.args...)
		if !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: standard error %q lacks %q", c.args, res.stderr, c.want)
		}
	}
}
