package cli_test

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/types/known/timestamppb"
)

// TestRetentionDisposeSession guards "retention dispose --session": the
// preview names exactly the session given, and the command it prints to
// confirm sends the same session with the token; a value that is not
// SUBJECT/SESSION or an id, and --session with --max-sessions, are refused
// before any request (exit 2); the confirmation with the session queues
// the job.
func TestRetentionDisposeSession(t *testing.T) {
	r := newArchiveRig(t)
	r.must("retention", "rule", "add", "lab1", "seven-years", "--dispose-after", "10y", "--action", "delete")
	r.fake.AddDueSession("lab1", dueSession("sub-1", "ses-1", "seven-years", false))
	r.fake.AddDueSession("lab1", dueSession("sub-2", "ses-1", "seven-years", false))
	before := r.fake.Requests()
	for _, args := range [][]string{
		{"retention", "dispose", "lab1", "--rule", "seven-years", "--reason", "x", "--preview", "--session", "a/b/c"},
		{"retention", "dispose", "lab1", "--rule", "seven-years", "--reason", "x", "--preview", "--session", "/ses-1"},
		{"retention", "dispose", "lab1", "--rule", "seven-years", "--reason", "x", "--preview", "--session", "sub-1/ses-1", "--max-sessions", "5"},
	} {
		if res := r.run(args...); res.code != 2 {
			t.Errorf("nopacs %v: %+v, want exit 2", args, res)
		}
	}
	if r.fake.Requests() != before {
		t.Errorf("refused commands sent %d requests", r.fake.Requests()-before)
	}
	res := r.run("retention", "dispose", "lab1", "--rule", "seven-years", "--reason", "withdrawn", "--preview", "--session", "sub-2/ses-1")
	if res.code != 0 || !strings.Contains(res.stdout, "sub-2/ses-1") || strings.Contains(res.stdout, "sub-1/ses-1") ||
		!strings.Contains(res.stdout, `--reason "withdrawn" --session sub-2/ses-1 --confirm dp.seven-years.1.chosen`) {
		t.Errorf("a preview of one session: %+v", res)
	}
	if res := r.run("retention", "dispose", "lab1", "--rule", "seven-years", "--reason", "withdrawn", "--preview", "--session", "sub-3/ses-1"); res.code != 5 ||
		!strings.Contains(res.stderr, "not due") {
		t.Errorf("a session not due: %+v", res)
	}
	res = r.run("retention", "dispose", "lab1", "--rule", "seven-years", "--reason", "withdrawn", "--session", "sub-2/ses-1", "--confirm", "dp.seven-years.1.chosen")
	if res.code != 0 || r.fake.Job("lab1", "job_1") == nil {
		t.Errorf("the disposal of one session: %+v", res)
	}
}

// TestRetentionDueBefore guards "retention due --before": a date lists the
// sessions coming due by then and not those after; a value that is not a
// span, a date or a time is refused (exit 2).
func TestRetentionDueBefore(t *testing.T) {
	r := newArchiveRig(t)
	r.must("retention", "rule", "add", "lab1", "seven-years", "--dispose-after", "10y", "--action", "delete")
	r.fake.AddDueSession("lab1", dueSession("sub-1", "ses-1", "seven-years", false))
	later := dueSession("sub-2", "ses-1", "seven-years", false)
	later.DueTime = timestamppb.New(fixedNow.AddDate(0, 3, 0))
	r.fake.AddDueSession("lab1", later)
	out := mustOut(r, "retention", "due", "lab1", "--before", fixedNow.AddDate(0, 1, 0).Format("2006-01-02"))
	if !strings.Contains(out, "sub-1/ses-1") || strings.Contains(out, "sub-2") {
		t.Errorf("due --before a month on:\n%s", out)
	}
	out = mustOut(r, "retention", "due", "lab1", "--before", fixedNow.AddDate(1, 0, 0).Format("2006-01-02T15:04:05Z07:00"))
	if !strings.Contains(out, "sub-1/ses-1") || !strings.Contains(out, "sub-2/ses-1") {
		t.Errorf("due --before a year on:\n%s", out)
	}
	if res := r.run("retention", "due", "lab1", "--before", "soon"); res.code != 2 || !strings.Contains(res.stderr, "--before") {
		t.Errorf("due --before soon: %+v", res)
	}
}

// TestRetentionRuleTestOnly guards "--test-only" on the rule commands: it
// prints the preview of 12 months and the command that makes the change,
// and saves nothing: the rule added only as a test is not listed, and a
// removal asked as a test asks nothing and removes nothing.
func TestRetentionRuleTestOnly(t *testing.T) {
	r := newArchiveRig(t)
	res := r.run("retention", "rule", "add", "lab1", "trial-end", "--dispose-after", "2y", "--action", "delete", "--test-only")
	if res.code != 0 || !strings.Contains(res.stdout, "test only:") || !strings.Contains(res.stdout, "Coming due by month (UTC):") ||
		!strings.Contains(res.stdout, "Due now after the change:") || !strings.Contains(res.stdout, "the same command without --test-only") {
		t.Errorf("add --test-only: %+v", res)
	}
	if out := mustOut(r, "retention", "rule", "list", "lab1"); strings.Contains(out, "trial-end") {
		t.Errorf("a rule added as a test was saved:\n%s", out)
	}
	r.must("retention", "rule", "add", "lab1", "trial-end", "--dispose-after", "2y")
	if res := r.run("retention", "rule", "set", "lab1", "trial-end", "--dispose-after", "1y", "--test-only"); res.code != 0 || field(res.stdout, "Due after") != "1y" {
		t.Errorf("set --test-only: %+v", res)
	}
	if out := mustOut(r, "retention", "rule", "show", "lab1", "trial-end"); field(out, "Due after") != "2y" {
		t.Errorf("a change asked as a test was saved:\n%s", out)
	}
	if res := r.run("retention", "rule", "remove", "lab1", "trial-end", "--test-only"); res.code != 0 || !strings.Contains(res.stdout, "test only:") {
		t.Errorf("remove --test-only: %+v", res)
	}
	if out := mustOut(r, "retention", "rule", "list", "lab1"); !strings.Contains(out, "trial-end") {
		t.Errorf("a removal asked as a test removed:\n%s", out)
	}
}
