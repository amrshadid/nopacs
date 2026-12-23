// SPDX-License-Identifier: Apache-2.0

package servecmd_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestExistsOKOnTheServer guards --exists-ok against the real server, which
// fills the contract's defaults and chooses what a create leaves to it: each
// kind made with the fewest flags, then made again the same way with
// --exists-ok, exits 0, so a provisioning script runs twice; and one made
// again where either run opens, identifies or forwards what the other does
// not (a flag given once, or left out once: a false, an empty list and an
// unset choice are values too) exits 8 naming the field, so a script never
// takes another configuration for its own. A receiver made again without a
// port is told its name is taken, not that no port is free; one that follows
// the installation's address and SOP Classes is not one that names its own;
// and a refusal by a setting is never read back as "it exists".
func TestExistsOKOnTheServer(t *testing.T) {
	if testing.Short() {
		t.Skip("runs a server process; left out under -short")
	}
	s := newSTOWSite(t, 1<<20)
	tn := s.tenant
	cli := func(args ...string) (int, string) {
		t.Helper()
		code, out, errOut := nopacs(t.Context(), s.dataDir, args...)
		return code, out + errOut
	}
	must := func(args ...string) {
		t.Helper()
		if code, out := cli(args...); code != 0 {
			t.Fatalf("nopacs %s: exit %d\n%s", strings.Join(args, " "), code, out)
		}
	}
	bound := strconv.Itoa(freePort(t))
	must("setting", "set", "receiver.ports", strconv.Itoa(freePort(t))+","+strconv.Itoa(freePort(t))+","+bound, "--tenant", tn)
	must("setting", "set", "receiver.bind-addresses", "127.0.0.1,0.0.0.0")
	must("setting", "set", "receiver.allow-as-received", "true", "--tenant", tn)
	must("setting", "set", "sender.destinations", "127.0.0.1")
	must("setting", "set", "webhook.destinations", "127.0.0.1")
	must("setting", "set", "webhook.allow-plain-http", "true")

	peer := strconv.Itoa(freePort(t))
	sender := func(name string, more ...string) []string {
		return append([]string{"sender", "create", tn, name, "--type", "dimse", "--host", "127.0.0.1", "--port", peer, "--called-aet", "PACS", "--calling-aet", "NOPACS"}, more...)
	}
	receiver := func(name string, callers []string, more ...string) []string {
		return append(append([]string{"receiver", "create", tn, name, "--storage", "main", "--aet", "NOPACS"}, callers...), more...)
	}
	listed := []string{"--allow-aet", "PRISMA1"}
	anyone := []string{"--any-caller"}
	webhook := func(name string, more ...string) []string {
		return append([]string{"webhook", "create", tn, name, "http://127.0.0.1:" + peer + "/in"}, more...)
	}
	node := func(more ...string) []string {
		return append([]string{"node", "create", tn, "remote", "--host", "127.0.0.1", "--port", peer, "--called-aet", "REMOTE", "--calling-aet", "NOPACS", "--receiver", "scanner"}, more...)
	}
	storage := func(more ...string) []string {
		return append([]string{"storage", "create", tn, "second", "--type", "dir", "--root", "fast", "--path", "second"}, more...)
	}
	rule := func(name string, more ...string) []string {
		return append([]string{"retention", "rule", "create", tn, name}, more...)
	}
	for _, c := range []struct {
		what  string
		first []string
		again []string // nil: the same command again
		field string   // empty: the same, exit 0
	}{
		// The server opens a new tenant's file within the time the call
		// allows; the default of 30 seconds left a loaded runner too
		// little, and this test is about --exists-ok, not the disk.
		{"a tenant", []string{"tenant", "create", tn + "x", "--timeout", "2m"}, nil, ""},
		{"a storage", storage(), nil, ""},
		{"a storage given a capacity", storage(), storage("--capacity", "1GiB"), "--capacity"},
		{"a sender", sender("pacs"), nil, ""},
		{"a sender enabled", sender("pacs"), sender("pacs", "--enabled"), "enabled"},
		{"a sender enabled, then not", sender("live", "--enabled"), sender("live"), "enabled"},
		{"a sender allowed identified data, then not", sender("open", "--allow-identified"), sender("open"), "--allow-identified"},
		{"a receiver on an address and SOP Class of its own, then on the installation's", receiver("bound", listed, "--port", bound, "--bind-address", "0.0.0.0", "--sop-class", "1.2.840.10008.5.1.4.1.1.2"), receiver("bound", listed, "--port", bound), "--bind-address"},
		{"a receiver", receiver("scanner", listed), nil, ""},
		{"a receiver enabled", receiver("scanner", listed), receiver("scanner", listed, "--enabled"), "enabled"},
		{"a receiver open to any caller", receiver("scanner", listed), receiver("scanner", anyone), "callers"},
		{"a receiver forwarding", receiver("scanner", listed), receiver("scanner", listed, "--forward-to", "pacs"), "--forward-to"},
		{"an open, enabled, forwarding receiver, then none of it", receiver("open", anyone, "--enabled", "--forward-to", "pacs"), receiver("open", listed), "--any-caller"},
		{"a webhook", webhook("platform", "--type", "study-settled"), nil, ""},
		{"a webhook of other types", webhook("platform", "--type", "study-settled"), webhook("platform", "--type", "study-completed"), "--type"},
		{"a webhook of one type, then every type", webhook("narrow", "--type", "study-settled"), webhook("narrow"), "--type"},
		{"a node", node("--allow-identified"), nil, ""},
		{"a node allowed identified data, then not", node("--allow-identified"), node(), "--allow-identified"},
		{"a retention rule", rule("keep", "--keep-at-least", "10y"), nil, ""},
		{"a retention rule that deletes, then reviews", rule("purge", "--dispose-after", "10y", "--action", "delete"), rule("purge", "--dispose-after", "10y"), "action"},
	} {
		// The first run makes it; a name listed before is already made.
		if code, out := cli(append(slices.Clone(c.first), "--exists-ok")...); code != 0 {
			t.Fatalf("%s: nopacs %s --exists-ok: exit %d\n%s", c.what, strings.Join(c.first, " "), code, out)
		}
		again := c.again
		if again == nil {
			again = c.first
		}
		code, out := cli(append(slices.Clone(again), "--exists-ok")...)
		switch {
		case c.field == "" && code != 0:
			t.Errorf("%s made again the same way with --exists-ok: exit %d\n%s", c.what, code, out)
		case c.field != "" && (code != 8 || !strings.Contains(out, c.field)):
			t.Errorf("%s: nopacs %s --exists-ok: exit %d, want 8 naming %q\n%s", c.what, strings.Join(again, " "), code, c.field, out)
		}
	}

	// The creates that are not refused for a name alone.
	dir := t.TempDir()
	write := func(name, text string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	keepRule := `"rules": [{"name": "keep-study-id", "selector": {%s}, "action": {"keep": {}}, "reason": "the site's study number"}]`
	byKeyword := write("keyword.json", `{"bases": ["annex-e/basic:2026d"], `+fmt.Sprintf(keepRule, `"keyword": "StudyID"`)+`}`)
	byTag := write("tag.json", `{"bases": ["annex-e/basic:2026d"], `+fmt.Sprintf(keepRule, `"tag": "00200010"`)+`}`)
	must("profile", "create", tn, "research", "--document", byKeyword, "--expect-latest", "0")
	if code, out := cli("profile", "create", tn, "research", "--document", byTag, "--expect-latest", "0", "--exists-ok"); code != 0 || !strings.Contains(out, "Version:        1\n") {
		t.Errorf("a profile of the same expanded form with --exists-ok: exit %d\n%s", code, out)
	}
	if code, out := cli("profile", "create", tn, "research", "--document", write("basic.json", `{"bases": ["annex-e/basic:2026d"]}`), "--expect-latest", "0", "--exists-ok"); code != 5 {
		t.Errorf("another profile document past --expect-latest with --exists-ok: exit %d\n%s", code, out)
	}
	rules := write("rules.json", `{"archiveRules":[{"name":"all","when":"calling_ae == \"PRISMA1\"","storage":"main"}]}`)
	must("route", "create", tn, "scanner", rules)
	if code, out := cli("route", "create", tn, "scanner", rules, "--exists-ok", "--json"); code != 0 || !strings.Contains(out, `"version": 1`) {
		t.Errorf("the same rules with --exists-ok: exit %d\n%s", code, out)
	}
	tmpl := []string{"deid", "template", "create", tn, "--manufacturer", "ACME", "--model", "One", "--rows", "32", "--columns", "32", "--rect", "0,0,8,8"}
	must(tmpl...)
	if code, out := cli(append(slices.Clone(tmpl), "--exists-ok")...); code != 0 {
		t.Errorf("the same template with --exists-ok: exit %d\n%s", code, out)
	}
	if code, out := cli(append(slices.Clone(tmpl[:len(tmpl)-1]), "0,0,9,9", "--exists-ok")...); code != 8 || !strings.Contains(out, "rectangles") {
		t.Errorf("a template of other rectangles with --exists-ok: exit %d\n%s", code, out)
	}
	step := write("step.json", `{"00080005":{"vr":"CS","Value":["ISO_IR 192"]},"00100010":{"vr":"PN","Value":[{"Alphabetic":"INVENTED^ONE"}]},`+
		`"00100020":{"vr":"LO","Value":["P900"]},"00080050":{"vr":"SH","Value":["A900"]},"00401001":{"vr":"SH","Value":["RP900"]},`+
		`"00100030":{"vr":"DA","Value":["19700101"]},"00100040":{"vr":"CS","Value":["O"]},"0020000D":{"vr":"UI","Value":["2.25.9990000000000000000000000001"]},`+
		`"00321060":{"vr":"LO","Value":["invented requested procedure"]},"00400100":{"vr":"SQ","Value":[{"00080060":{"vr":"CS","Value":["MR"]},`+
		`"00400002":{"vr":"DA","Value":["20261203"]},"00400003":{"vr":"TM","Value":["090000"]},"00400009":{"vr":"SH","Value":["SPS900"]},`+
		`"00400007":{"vr":"LO","Value":["invented procedure"]},"00400001":{"vr":"AE","Value":["SCANNER"]},"00400006":{"vr":"PN","Value":[{"Alphabetic":"TECH^ONE"}]}}]}}`)
	must("worklist", "create", tn, "--file", step)
	if code, out := cli("worklist", "create", tn, "--file", step, "--exists-ok"); code != 0 || !strings.Contains(out, "exists;") {
		t.Errorf("the same step with --exists-ok: exit %d\n%s", code, out)
	}

	// A setting that refuses what was asked stays a refusal with
	// --exists-ok: a receiver archiving as received, once the tenant no
	// longer allows one, is not "already there" because its name is.
	must("setting", "set", "receiver.allow-as-received", "false", "--tenant", tn)
	for _, more := range [][]string{nil, {"--exists-ok"}} {
		if code, out := cli(append(receiver("scanner", listed), more...)...); code != 5 || !strings.Contains(out, "allow-as-received") {
			t.Errorf("a receiver the setting refuses, made again %v: exit %d, want 5\n%s", more, code, out)
		}
	}
}
