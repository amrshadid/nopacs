// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/amrshadid/nopacs/internal/fault"
)

// TestExistsOK guards repeat-safe provisioning: a create whose name is
// taken exits 8 without --exists-ok; with it, the same values exit 0 and
// print the thing as it is, and other values still exit 8 naming the
// fields that differ, so a script never takes another configuration for
// its own.
func TestExistsOK(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")

	// A tenant made twice.
	if res := r.run("tenant", "create", "lab1"); res.code != 8 {
		t.Errorf("tenant create again: exit %d, want 8: %+v", res.code, res)
	}
	if res := r.run("tenant", "create", "lab1", "--exists-ok"); res.code != 0 || !strings.Contains(res.stdout, "lab1") {
		t.Errorf("tenant create again --exists-ok: %+v", res)
	}

	// A storage: the same values pass, another path is named.
	dir := []string{"storage", "create", "lab1", "main", "--type", "dir", "--root", "fast", "--path", "main"}
	r.must(dir...)
	if res := r.run(dir...); res.code != 8 {
		t.Errorf("storage create again: exit %d, want 8: %+v", res.code, res)
	}
	same := r.run(append(dir, "--exists-ok")...)
	if same.code != 0 || !strings.Contains(same.stdout, "Path:              main\n") {
		t.Errorf("storage create again --exists-ok: %+v", same)
	}
	doc := document(t, r.run(append(dir, "--exists-ok", "--json")...))
	if st, _ := doc["storage"].(map[string]any); st["name"] != "main" {
		t.Errorf("storage create --exists-ok --json: %v", doc)
	}
	other := r.run("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast", "--path", "elsewhere", "--exists-ok")
	if other.code != 8 || !strings.Contains(other.stderr, "already exists with other values: --path") {
		t.Errorf("storage create with another path --exists-ok: %+v", other)
	}
	// An S3 storage where a directory one is: the kind itself differs.
	r.env["S3SECRET"] = s3Secret
	s3 := r.run("storage", "create", "lab1", "main", "--type", "s3", "--endpoint", "https://s3.example", "--region", "eu-central-1",
		"--bucket", "b", "--access-key-id", "AKIAEXAMPLE", "--credential-env", "S3SECRET", "--exists-ok")
	if s3.code != 8 || !strings.Contains(s3.stderr, "s3") || strings.Contains(s3.stderr, s3Secret) {
		t.Errorf("storage create s3 over dir --exists-ok: %+v", s3)
	}

	// A webhook made again shows no secret: it was shown once, when made.
	hook := []string{"webhook", "create", "lab1", "platform", "https://platform.example/in", "--type", "study-settled"}
	made := r.run(hook...)
	if made.code != 0 || !strings.HasPrefix(made.stdout, "whsec_") {
		t.Fatalf("webhook create: %+v", made)
	}
	again := r.run(append(hook, "--exists-ok")...)
	if again.code != 0 || strings.Contains(again.stdout, "whsec_") || !strings.Contains(again.stdout, "platform.example") {
		t.Errorf("webhook create again --exists-ok: %+v", again)
	}
	if res := r.run("webhook", "create", "lab1", "platform", "https://elsewhere.example/in", "--exists-ok"); res.code != 8 || !strings.Contains(res.stderr, "url") {
		t.Errorf("webhook create with another URL --exists-ok: %+v", res)
	}
}

// TestExitCodesNamed guards the exit codes a script branches on, as the
// help and the agent guide list them: 8 already exists, 9 unavailable, 10
// data loss, beside the earlier ones.
func TestExitCodesNamed(t *testing.T) {
	help := runWith(nil, "help", "exit-codes")
	for _, want := range []string{"   8  already exists", "   9  unavailable:", "  10  data loss:", "   2  wrong usage"} {
		if !strings.Contains(help.stdout, want) {
			t.Errorf("help exit-codes lacks %q:\n%s", want, help.stdout)
		}
	}
	if root := runWith(nil, "--help"); !strings.Contains(root.stdout, "nopacs help exit-codes") {
		t.Errorf("root help does not point to the exit codes:\n%s", root.stdout)
	}
	// No server on the socket: a retry may help, so 9, not 1.
	down := runWith(nil, "--data-dir", t.TempDir(), "--json", "tenant", "list")
	if down.code != 9 || !strings.Contains(down.stderr, `"exitCode":9`) || !strings.Contains(down.stderr, `"reason":"UNAVAILABLE"`) {
		t.Errorf("tenant list with no server: %+v", down)
	}
	guide := runWith(nil, "agent-guide")
	for _, want := range []string{"  8  already exists", "  9  unavailable:", "  10  data loss:"} {
		if !strings.Contains(guide.stdout, want) {
			t.Errorf("agent guide lacks %q", want)
		}
	}
	// Every kind's exit code is one the agent-guide command explains.
	for k := fault.Internal; !strings.HasPrefix(k.String(), "Kind("); k++ {
		if !strings.Contains(guide.stdout, fmt.Sprintf("\n  %d  ", k.ExitCode())) {
			t.Errorf("the exit code %d of the kind %s is not in the agent guide", k.ExitCode(), k)
		}
	}
}

// TestExistsOKComparesWhatWasLeftOut guards that --exists-ok compares every
// value a create controls, not only those its flags set: a receiver with
// TLS, de-identified by a profile, or open to any caller, made again
// without them (plain TCP, as received, the callers listed) is not the
// same, nor a webhook of FHIR bodies made again with none, nor one that
// may carry identified values made again without; each exits 8 naming
// what differs.
func TestExistsOKComparesWhatWasLeftOut(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast", "--path", "main")
	base := []string{"--storage", "main", "--port", "11112", "--aet", "NOPACS"}
	for _, c := range []struct {
		name  string
		first []string
		again []string
		field string
	}{
		{"tls", []string{"--allow-aet", "A", "--tls-certificate-file", "c.pem", "--tls-private-key-file", "k.pem"}, []string{"--allow-aet", "A"}, "dimse.tls"},
		{"deid", []string{"--allow-aet", "A", "--profile", "research@3"}, []string{"--allow-aet", "A", "--as-received"}, "profile"},
		{"deid-unset", []string{"--allow-aet", "A", "--profile", "research@3"}, []string{"--allow-aet", "A"}, "profile"},
		{"open", []string{"--any-caller"}, []string{"--allow-aet", "A"}, "--any-caller"},
		{"enabled", []string{"--allow-aet", "A", "--enabled"}, []string{"--allow-aet", "A"}, "enabled"},
	} {
		make := append(append([]string{"receiver", "create", "lab1", c.name}, base...), c.first...)
		r.must(make...)
		again := append(append([]string{"receiver", "create", "lab1", c.name}, base...), c.again...)
		if res := r.run(append(again, "--exists-ok")...); res.code != 8 || !strings.Contains(res.stderr, c.field) {
			t.Errorf("receiver %s made again without what it had: %+v, want exit 8 naming %q", c.name, res, c.field)
		}
		if res := r.run(append(make, "--exists-ok")...); res.code != 0 {
			t.Errorf("receiver %s made again the same way: %+v", c.name, res)
		}
	}
	r.must("webhook", "create", "lab1", "fhir", "https://platform.example/fhir", "--format", "fhir-imagingstudy", "--allow-identified")
	if res := r.run("webhook", "create", "lab1", "fhir", "https://platform.example/fhir", "--allow-identified", "--exists-ok"); res.code != 8 || !strings.Contains(res.stderr, "format") {
		t.Errorf("a FHIR webhook made again with event bodies: %+v", res)
	}
	if res := r.run("webhook", "create", "lab1", "fhir", "https://platform.example/fhir", "--format", "fhir-imagingstudy", "--exists-ok"); res.code != 8 || !strings.Contains(res.stderr, "--allow-identified") {
		t.Errorf("a webhook allowed identified values made again without: %+v", res)
	}
}

// TestExistsOKOnTheOtherCreates guards --exists-ok where a create is not
// refused for a name alone: a profile stored again with --expect-latest 0
// answers its latest version when the document is the same, and is refused
// (exit 8) for another; a rule set made again makes no version when the
// receiver's latest holds the same rules; a pixel template made again
// answers when its rectangles are the same and exits 8 when they are not;
// a worklist step made again with the same Study Instance UID and
// attributes makes none, and one with other attributes exits 8. key create
// has no --exists-ok, which its help says.
func TestExistsOKOnTheOtherCreates(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	dir := t.TempDir()

	// The same rule, its element named by keyword, then by tag: two
	// documents, one expanded form.
	byKeyword := writeFile(t, dir, "keyword.json", keepStudyIDJSON)
	byTag := writeFile(t, dir, "tag.json", strings.Replace(keepStudyIDJSON, `{"keyword": "StudyID"}`, `{"tag": "00200010"}`, 1))
	r.must("profile", "create", "lab1", "research", "--document", byKeyword, "--expect-latest", "0")
	if res := r.run("profile", "create", "lab1", "research", "--document", byTag, "--expect-latest", "0"); res.code != 5 {
		t.Errorf("a profile stored again past --expect-latest: %+v", res)
	}
	if res := r.run("profile", "create", "lab1", "research", "--document", byTag, "--expect-latest", "0", "--exists-ok"); res.code != 0 || !strings.Contains(res.stdout, "Version:        1\n") {
		t.Errorf("the same expanded form stored again with --exists-ok: %+v", res)
	}
	basic := writeFile(t, dir, "basic.json", basicJSON)
	if res := r.run("profile", "create", "lab1", "research", "--document", basic, "--expect-latest", "0", "--exists-ok"); res.code != 5 {
		t.Errorf("another document past --expect-latest with --exists-ok: %+v", res)
	}

	r.must("storage", "create", "lab1", "main", "--type", "dir", "--root", "fast")
	r.must("receiver", "create", "lab1", "scanner1", "--storage", "main", "--port", "11112", "--aet", "NOPACS", "--any-caller")
	rules := writeFile(t, dir, "rules.json", `{"archiveRules":[{"name":"all","when":"calling_ae == \"A\"","storage":"main"}]}`)
	r.must("route", "create", "lab1", "scanner1", rules, "--activate")
	if doc := document(t, r.run("route", "create", "lab1", "scanner1", rules, "--activate", "--exists-ok", "--json")); doc["version"] != float64(1) {
		t.Errorf("the same rules again with --exists-ok: %v", doc)
	}
	if doc := document(t, r.run("route", "create", "lab1", "scanner1", rules, "--comment", "changed", "--exists-ok", "--json")); doc["version"] != float64(2) {
		t.Errorf("rules with another comment and --exists-ok: %v", doc)
	}

	tmpl := []string{"deid", "template", "create", "lab1", "--manufacturer", "ACME", "--model", "One", "--rows", "32", "--columns", "32", "--rect", "0,0,8,8"}
	r.must(tmpl...)
	if res := r.run(tmpl...); res.code != 5 {
		t.Errorf("a template made again: %+v", res)
	}
	if res := r.run(append(tmpl, "--exists-ok")...); res.code != 0 || !strings.Contains(res.stdout, "already has this template") {
		t.Errorf("a template made again with --exists-ok: %+v", res)
	}
	if res := r.run(append(tmpl[:len(tmpl)-1:len(tmpl)-1], "0,0,9,9", "--exists-ok")...); res.code != 8 || !strings.Contains(res.stderr, "rectangles") {
		t.Errorf("a template with other rectangles and --exists-ok: %+v", res)
	}

	step := writeFile(t, dir, "step.json", `{"00400100":{"vr":"SQ","Value":[{"00080060":{"vr":"CS","Value":["MR"]}}]},"0020000D":{"vr":"UI","Value":["1.2.3.4"]}}`)
	r.must("worklist", "create", "lab1", "--file", step)
	if res := r.run("worklist", "create", "lab1", "--file", step, "--exists-ok"); res.code != 0 || !strings.Contains(res.stdout, "exists; Study Instance UID 1.2.3.4") {
		t.Errorf("a step made again with --exists-ok: %+v", res)
	}
	steps := document(t, r.run("worklist", "list", "lab1", "--json"))["steps"].([]any)
	if len(steps) != 1 {
		t.Fatalf("--exists-ok made a second step: %v", steps)
	}
	changed := writeFile(t, dir, "changed.json", `{"00400100":{"vr":"SQ","Value":[{"00080060":{"vr":"CS","Value":["CT"]}}]},"0020000D":{"vr":"UI","Value":["1.2.3.4"]}}`)
	if res := r.run("worklist", "create", "lab1", "--file", changed, "--exists-ok"); res.code != 8 || !strings.Contains(res.stderr, "attributes") {
		t.Errorf("a step with other attributes and --exists-ok: %+v", res)
	}
	noUID := writeFile(t, dir, "nouid.json", `{"00400100":{"vr":"SQ","Value":[{"00080060":{"vr":"CS","Value":["MR"]}}]}}`)
	if res := r.run("worklist", "create", "lab1", "--file", noUID, "--exists-ok"); res.code != 2 || !strings.Contains(res.stderr, "Study Instance UID") {
		t.Errorf("a step naming no Study Instance UID with --exists-ok: %+v", res)
	}
	// A canceled order is ended: placing it again with --exists-ok makes a
	// new step rather than answering the canceled one.
	r.must("worklist", "cancel", "lab1", steps[0].(map[string]any)["id"].(string))
	if res := r.run("worklist", "create", "lab1", "--file", step, "--exists-ok"); res.code != 0 || !strings.Contains(res.stdout, "made; Study Instance UID 1.2.3.4") {
		t.Errorf("a canceled step's order placed again with --exists-ok: %+v", res)
	}
	if steps := document(t, r.run("worklist", "list", "lab1", "--json"))["steps"].([]any); len(steps) != 2 {
		t.Errorf("a canceled step's order placed again: %d steps, want 2", len(steps))
	}

	help := r.run("key", "create", "--help")
	if !strings.Contains(help.stdout, "There is no --exists-ok") || strings.Contains(help.stdout, "  --exists-ok") {
		t.Errorf("key create's help: %s", help.stdout)
	}
	if guide := r.run("agent-guide"); !strings.Contains(guide.stdout, "worklist create") || !strings.Contains(guide.stdout, "key create has none") {
		t.Errorf("the agent guide's repeat: %s", guide.stdout)
	}
}

// TestExistsOKHelpNamesItsOwnSecret guards the help of --exists-ok: each
// create names the one value of its own kind that is not compared, not a list
// of every kind's, and a kind without one names none.
func TestExistsOKHelpNamesItsOwnSecret(t *testing.T) {
	r := newRig(t)
	for _, c := range []struct {
		args []string
		has  string
		not  []string
	}{
		{[]string{"tenant", "create"}, "the database address", []string{"credential"}},
		{[]string{"storage", "create"}, "the secret access key", []string{"database address", "credential"}},
		{[]string{"sender", "create"}, "the credential", []string{"database address", "access key"}},
		{[]string{"receiver", "create"}, "every value this command sets, its defaults included)", []string{"credential", "database address", "access key"}},
	} {
		help := r.run(append(c.args, "--help")...).stdout
		flat := strings.Join(strings.Fields(help), " ")
		i := strings.Index(flat, "--exists-ok")
		if i < 0 {
			t.Fatalf("%v --help has no --exists-ok:\n%s", c.args, help)
		}
		flat = flat[i+len("--exists-ok"):]
		if j := strings.Index(flat, " --"); j >= 0 {
			flat = flat[:j]
		}
		if !strings.Contains(flat, c.has) {
			t.Errorf("%v --help lacks %q:\n%s", c.args, c.has, help)
		}
		for _, no := range c.not {
			if strings.Contains(flat, no) {
				t.Errorf("%v --help names %q, another kind's secret:\n%s", c.args, no, help)
			}
		}
	}
}

// TestExistsOKNamesTheFlags guards the fields a conflict names: the flags a
// person gave, not the contract's snake_case names.
func TestExistsOKNamesTheFlags(t *testing.T) {
	r := newRig(t)
	r.must("tenant", "create", "lab1")
	r.must("storage", "add", "lab1", "main", "--type", "dir", "--root", "fast")
	r.must("receiver", "create", "lab1", "a", "--storage", "main", "--port", "11112", "--aet", "A", "--allow-aet", "S", "--quiet-period", "10s")
	res := r.run("receiver", "create", "lab1", "a", "--storage", "main", "--port", "11112", "--aet", "A", "--allow-aet", "S", "--quiet-period", "20s", "--exists-ok")
	if res.code != 8 || !strings.Contains(res.stderr, "other values: --quiet-period\n") {
		t.Errorf("a changed quiet period: %+v, want the flag --quiet-period named", res)
	}
}
