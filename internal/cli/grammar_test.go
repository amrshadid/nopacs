// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
)

// TestMovedVerbsStillWork guards the verbs that moved under their noun:
// each earlier top-level name answers exactly as the command it became, and
// neither the root's help nor the agent guide lists it.
func TestMovedVerbsStillWork(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)
	for _, c := range []struct{ earlier, now []string }{
		{[]string{"link", "lab1", "pat-a/stu-1/ser-1", "--json"}, []string{"series", "link", "lab1", "pat-a/stu-1/ser-1", "--json"}},
		{[]string{"recall", "lab1", "pat-a", "--dry-run"}, []string{"replica", "recall", "lab1", "pat-a", "--dry-run"}},
	} {
		old, now := r.run(c.earlier...), r.run(c.now...)
		if old.code != now.code || stripIDs(old.stdout) != stripIDs(now.stdout) {
			t.Errorf("nopacs %s answered %+v; nopacs %s answered %+v", strings.Join(c.earlier, " "), old, strings.Join(c.now, " "), now)
		}
	}
	// The usage of each moved verb, read from its help, is the same.
	for _, verb := range [][]string{
		{"repair", "replica repair"}, {"switch", "replica switch"}, {"query", "node query"}, {"retrieve", "node retrieve"},
		{"export", "search export"}, {"download", "dataset download"}, {"watch", "tenant watch"},
	} {
		old := runWith(nil, append([]string{verb[0]}, "--help")...)
		now := runWith(nil, append(strings.Fields(verb[1]), "--help")...)
		if old.code != 0 || now.code != 0 || !strings.Contains(now.stdout, "nopacs "+verb[1]+" ") || !strings.Contains(old.stdout, "nopacs "+verb[0]+" ") {
			t.Errorf("help of %q and %q: %+v / %+v", verb[0], verb[1], old, now)
		}
	}

	help := runWith(nil, "--help")
	guide := runWith(nil, "agent-guide")
	for _, verb := range []string{"repair", "recall", "switch", "query", "retrieve", "link", "watch", "export", "download"} {
		if strings.Contains(help.stdout, "\n  "+verb+" ") {
			t.Errorf("the root's help lists the earlier verb %q", verb)
		}
		if strings.Contains(guide.stdout, "\nnopacs "+verb+" ") {
			t.Errorf("the agent guide lists the earlier verb %q", verb)
		}
	}
	for _, now := range []string{"nopacs replica repair ", "nopacs node retrieve ", "nopacs series link ", "nopacs tenant watch ", "nopacs search export ", "nopacs dataset download "} {
		if !strings.Contains(guide.stdout, "\n"+now) {
			t.Errorf("the agent guide lacks %q", now)
		}
	}
}

// stripIDs drops the request ids of a run's output, which differ between
// two runs of one command.
func stripIDs(s string) string {
	var b strings.Builder
	for line := range strings.Lines(s) {
		if !strings.Contains(line, "req-") {
			b.WriteString(line)
		}
	}
	return b.String()
}

// TestRenamedFlagsStillWork guards the flags renamed so each name keeps one
// meaning: the earlier name is read as the name now on its own command
// only, and the help shows only the name now.
func TestRenamedFlagsStillWork(t *testing.T) {
	r := newArchiveRig(t)
	seedArchive(r)

	// catalog: --from/--to became --since/--until.
	old := r.run("catalog", "patients", "lab1", "--from", "30d", "--to", "2h", "--json")
	now := r.run("catalog", "patients", "lab1", "--since", "30d", "--until", "2h", "--json")
	if now.code != 0 || old.stdout != now.stdout {
		t.Errorf("catalog --from/--to answered %+v; --since/--until answered %+v", old, now)
	}
	if res := r.run("catalog", "patients", "lab1", "--from", "2026-11-17", "--to", "2026-11-16"); res.code != 2 || !strings.Contains(res.stderr, "--until must be after --since") {
		t.Errorf("the earlier names are not read as the names now: %+v", res)
	}

	// quarantine list: --reason/--receiver became --quarantine-reason/--from-receiver.
	if res := r.run("quarantine", "list", "lab1", "--reason", "odd"); res.code != 2 || !strings.Contains(res.stderr, "--quarantine-reason \"odd\"") {
		t.Errorf("quarantine list --reason: %+v", res)
	}
	if res := r.run("quarantine", "list", "lab1", "--receiver", "scanner1", "--json"); res.code != 0 {
		t.Errorf("quarantine list --receiver: %+v", res)
	}

	// route export, profile export and search export: --to became --out.
	dir := t.TempDir()
	r.fake.ExportHandler = wholeExport("patient\r\npat-a\r\n", "1")
	for _, args := range [][]string{
		{"search", "export", "lab1"},
		{"export", "lab1"},
	} {
		for _, flag := range []string{"--to", "--out"} {
			file := filepath.Join(dir, strings.Join(args, "-")+flag+".csv")
			res := r.run(append(args, flag, file)...)
			if b, err := os.ReadFile(file); res.code != 0 || err != nil || !strings.Contains(string(b), "pat-a") { //nolint:gosec // G304: the test's own file.
				t.Errorf("%s %s: %+v, file %q (%v)", strings.Join(args, " "), flag, res, b, err)
			}
		}
	}

	// A flag renamed on one command is not renamed on another: --to of
	// transfer create still names the tenant data goes to.
	transferHelp := r.run("transfer", "create", "--help")
	if !strings.Contains(transferHelp.stdout, "--to string") {
		t.Errorf("transfer create lost --to:\n%s", transferHelp.stdout)
	}

	for _, c := range []struct {
		cmd     []string
		earlier string
	}{
		{[]string{"catalog", "patients"}, "--from "},
		{[]string{"quarantine", "list"}, "--receiver "},
		{[]string{"dataset", "download"}, "--to "},
		{[]string{"search", "export"}, "--to "},
		{[]string{"route", "export"}, "--to "},
		{[]string{"profile", "export"}, "--to "},
		{[]string{"correction", "relabel"}, "--to "},
		{[]string{"audit", "export"}, "--from "},
		{[]string{"audit", "verify"}, "--to "},
	} {
		h := r.run(append(c.cmd, "--help")...)
		if h.code != 0 || strings.Contains(h.stdout, "  "+c.earlier) {
			t.Errorf("%s --help lists the earlier flag %q:\n%s", strings.Join(c.cmd, " "), c.earlier, h.stdout)
		}
	}
}

// TestJobsTakeIdempotencyKeys guards the repeat-safe jobs: node retrieve and
// job import send --idempotency-key as the request's idempotency_key.
func TestJobsTakeIdempotencyKeys(t *testing.T) {
	r := newArchiveRig(t)
	r.must("node", "create", "lab1", "pacs", "--host", "pacs.lab.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS", "--receiver", "scanner")
	if res := r.run("node", "retrieve", "lab1", "pacs", "--study", "1.2.3", "--reason", "trial intake", "--idempotency-key", "intake-7"); res.code != 0 {
		t.Fatalf("node retrieve: %+v", res)
	}
	if got, _ := r.fake.LastRequest(nopacsv1connect.NodeServiceRetrieveProcedure).(*v1.RetrieveRequest); got.GetIdempotencyKey() != "intake-7" {
		t.Errorf("retrieve sent idempotency key %q", got.GetIdempotencyKey())
	}

	ir := importRig(t)
	if res := ir.run("job", "import", "lab1", "old-tree", "proj1", "--idempotency-key", "import-1"); res.code != 0 {
		t.Fatalf("job import: %+v", res)
	}
	if got, _ := ir.fake.LastRequest(nopacsv1connect.JobServiceCreateJobProcedure).(*v1.CreateJobRequest); got.GetIdempotencyKey() != "import-1" || got.GetImportJob() == nil {
		t.Errorf("job import sent %v", got)
	}
}

// TestNodeDeleteAsks guards node delete's confirmation: without a terminal
// it is refused unless --yes is given, and nothing is sent; --dry-run says
// what would happen and sends nothing; --yes removes the node.
func TestNodeDeleteAsks(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast")
	r.must("receiver", "create", "lab1", "scanner", "--storage", "main", "--port", "11112", "--aet", "NOPACS")
	r.must("node", "create", "lab1", "pacs", "--host", "pacs.example", "--port", "104", "--called-aet", "PACS", "--calling-aet", "NOPACS", "--receiver", "scanner")
	before := r.fake.Requests()
	if res := r.run("node", "delete", "lab1", "pacs"); res.code != 2 || !strings.Contains(res.stderr, "--yes") {
		t.Errorf("node delete without --yes: %+v", res)
	}
	if res := r.run("node", "delete", "lab1", "pacs", "--dry-run"); res.code != 0 || !strings.Contains(res.stdout, `dry run: this would remove node "pacs"`) {
		t.Errorf("node delete --dry-run: %+v", res)
	}
	if got := r.fake.Requests(); got != before {
		t.Errorf("a refused or dry run sent %d requests", got-before)
	}
	if res := r.run("node", "delete", "lab1", "pacs", "--yes"); res.code != 0 || res.stdout != "node pacs removed\n" {
		t.Errorf("node delete --yes: %+v", res)
	}
	if res := r.run("node", "show", "lab1", "pacs"); res.code != 4 {
		t.Errorf("the node is still there: %+v", res)
	}
}
