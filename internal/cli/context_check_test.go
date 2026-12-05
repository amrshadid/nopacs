// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"connectrpc.com/grpchealth/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/testkit/fakeserver"
	"github.com/amrshadid/nopacs/internal/version"
)

// TestWhoamiWarnsOnVersionMismatch guards the warning about the server's
// build: one line on standard error when the server's version differs from the
// program's in the way version.Differ defines, none when they are the same,
// and the command succeeds either way with the server's version in its answer.
func TestWhoamiWarnsOnVersionMismatch(t *testing.T) {
	n := newNetworkRig(t)

	// The same build as the program: no warning.
	res := n.run("whoami")
	if res.code != 0 || res.stderr != "" || !strings.Contains(res.stdout, "Server:") || !strings.Contains(res.stdout, version.Get().Version) {
		t.Errorf("same version: %+v", res)
	}

	// A release the test binary (a development build) is not: a warning, and
	// the answer still shown.
	n.fake.Version = "v9.9.9"
	res = n.run("whoami")
	if res.code != 0 || !strings.Contains(res.stdout, "v9.9.9") {
		t.Errorf("differing version, whoami did not succeed with the version: %+v", res)
	}
	if lines := strings.Split(strings.TrimSpace(res.stderr), "\n"); len(lines) != 1 ||
		!strings.HasPrefix(lines[0], "nopacs: warning: the server is v9.9.9 and this program is ") {
		t.Errorf("differing version, standard error %q", res.stderr)
	}
	// The warning goes to standard error and leaves the document alone.
	js := n.run("whoami", "--json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(js.stdout), &doc); err != nil || js.code != 0 {
		t.Fatalf("whoami --json: %v: %+v", err, js)
	}
	if doc["serverVersion"] != "v9.9.9" {
		t.Errorf("--json serverVersion = %v", doc["serverVersion"])
	}
}

// TestContextAddWarnsOnVersionMismatch guards the same warning where a context
// is saved, the call that checks its key: the context is saved regardless and
// the warning names the context.
func TestContextAddWarnsOnVersionMismatch(t *testing.T) {
	n := newNetworkRig(t)
	n.fake.Version = "v9.9.9"
	env, _ := ctxEnv(t)
	keyFile := fakeserver.PrivateFile(t, testKey+"\n")
	res := runWith(env, "context", "add", "prod", "--server", n.env[client.EnvServer], "--key-file", keyFile, "--ca-file", n.env[client.EnvCAFile])
	if res.code != 0 || !strings.Contains(res.stderr, "warning: the server (prod) is v9.9.9") {
		t.Errorf("context add: %+v", res)
	}
	if got := runWith(env, "context", "show", "prod"); got.code != 0 {
		t.Errorf("the context was not saved: %+v", got)
	}
}

// checkDocs runs "context list --check --json" and returns the contexts by
// name with the exit code.
func checkDocs(t *testing.T, env map[string]string, args ...string) (map[string]map[string]any, result, map[string]any) {
	t.Helper()
	res := runWith(env, append([]string{"context", "list", "--check", "--json"}, args...)...)
	var doc map[string]any
	if err := json.Unmarshal([]byte(res.stdout), &doc); err != nil {
		t.Fatalf("the output is not a document: %v: %+v", err, res)
	}
	byName := map[string]map[string]any{}
	for _, c := range doc["contexts"].([]any) {
		m := c.(map[string]any)
		byName[m["name"].(string)] = m
	}
	return byName, res, doc
}

// TestContextListCheck guards "context list --check": with one reachable
// server and one address nothing listens on, both are shown with the fields
// the check gives (the reason for the one, the key, its holder, expiry,
// grants and the server's version for the other), the dead one does not stop
// the good one, the exit code is 1 while any context is not up and 0 when all
// are, and no key is printed.
func TestContextListCheck(t *testing.T) {
	n := newNetworkRig(t)
	n.fake.Version = "v9.9.9"
	env, file := ctxEnv(t)
	addContext(t, env, n, "good", "--tenant", "lab1")
	addContext(t, env, n, "dead")
	// Point "dead" at a loopback port nothing listens on.
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	f["contexts"].(map[string]any)["dead"].(map[string]any)["server"] = "http://127.0.0.1:1"
	raw, err = json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	// The table.
	res := runWith(env, "context", "list", "--check")
	if res.code != 1 {
		t.Errorf("exit code %d, want 1 while a context does not answer: %+v", res.code, res)
	}
	if !strings.Contains(res.stderr, "context list --check: 1 of 2 contexts are not up") {
		t.Errorf("standard error %q", res.stderr)
	}
	var goodRow, deadRow string
	for _, l := range strings.Split(res.stdout, "\n") {
		switch {
		case strings.Contains(l, "good"):
			goodRow = l
		case strings.Contains(l, "dead"):
			deadRow = l
		}
	}
	for _, want := range []string{"up", "k00000000001", "never", "installation admin", "v9.9.9"} {
		if !strings.Contains(goodRow, want) {
			t.Errorf("the good row lacks %q: %q", want, goodRow)
		}
	}
	if !strings.Contains(deadRow, "down: ") {
		t.Errorf("the dead row: %q", deadRow)
	}
	if strings.Contains(res.stdout+res.stderr, testKey) {
		t.Errorf("the key was printed: %+v", res)
	}

	// The document.
	byName, res, doc := checkDocs(t, env)
	if res.code != 1 || doc["reachable"] != float64(1) || doc["failed"] != float64(1) {
		t.Errorf("document: %+v", res)
	}
	good, dead := byName["good"], byName["dead"]
	if good["state"] != "up" || good["reachable"] != true || good["keyId"] != "k00000000001" || good["serverVersion"] != "v9.9.9" || good["versionDiffers"] != true {
		t.Errorf("good: %v", good)
	}
	grants, _ := good["grants"].([]any)
	if len(grants) != 1 || grants[0].(map[string]any)["scope"] != "installation" || grants[0].(map[string]any)["role"] != "admin" {
		t.Errorf("good grants: %v", good["grants"])
	}
	if dead["state"] != "down" || dead["reachable"] != false || dead["error"] == "" || dead["error"] == nil || dead["keyId"] != nil {
		t.Errorf("dead: %v", dead)
	}

	// With the dead context gone every one answers: exit 0.
	if res := runWith(env, "context", "remove", "dead"); res.code != 0 {
		t.Fatalf("remove: %+v", res)
	}
	if res := runWith(env, "context", "list", "--check"); res.code != 0 || strings.Contains(res.stdout, "down") {
		t.Errorf("all reachable: %+v", res)
	}
}

// setContextServer rewrites the server address of a saved context in the file.
func setContextServer(t *testing.T, file, name, server string) {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	f["contexts"].(map[string]any)[name].(map[string]any)["server"] = server
	if raw, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestContextListCheckStates guards the four states of "context list --check":
// up for a server that serves and took the key, not serving for a server whose
// health service says NOT_SERVING (and then no key is sent to it, nor a WhoAmI
// asked), down for an address nothing listens on, and key refused for a server
// that serves and does not know the key. Each is in the table and in the
// document, the exit code is 1 while any is not up, and the health service is
// asked with no Authorization header.
func TestContextListCheckStates(t *testing.T) {
	up := newNetworkRig(t)
	stopping := newNetworkRig(t)
	stopping.fake.SetHealth(grpchealth.StatusNotServing)
	env, file := ctxEnv(t)
	addContext(t, env, up, "up")
	addContext(t, env, stopping, "stopping")
	addContext(t, env, up, "wrongkey")
	addContext(t, env, up, "gone")
	setContextServer(t, file, "gone", "http://127.0.0.1:1")
	// A key the server does not know: the file of "wrongkey" is replaced.
	wrong := fakeserver.PrivateFile(t, "nopacs_k00000000002_"+"TTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTTT"+"\n")
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	f["contexts"].(map[string]any)["wrongkey"].(map[string]any)["keyFile"] = wrong
	if raw, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	whoBefore := stopping.fake.Requests()

	table := runWith(env, "context", "list", "--check")
	if table.code != 1 || !strings.Contains(table.stderr, "3 of 4 contexts are not up") {
		t.Errorf("exit code or summary: %+v", table)
	}
	rows := map[string]string{}
	for _, l := range strings.Split(table.stdout, "\n") {
		for _, name := range []string{"stopping", "wrongkey", "gone", "up"} {
			if strings.Contains(l, name) && rows[name] == "" && !strings.HasPrefix(strings.TrimSpace(l), "NAME") {
				rows[name] = l
				break
			}
		}
	}
	for name, want := range map[string]string{"up": "up", "stopping": "not serving", "wrongkey": "key refused: ", "gone": "down: "} {
		if !strings.Contains(rows[name], want) {
			t.Errorf("the row of %s lacks %q: %q", name, want, rows[name])
		}
	}

	byName, res, _ := checkDocs(t, env)
	if res.code != 1 {
		t.Errorf("--json exit code %d", res.code)
	}
	for name, want := range map[string]string{"up": "up", "stopping": "not_serving", "wrongkey": "key_refused", "gone": "down"} {
		if byName[name]["state"] != want {
			t.Errorf("state of %s = %v, want %s", name, byName[name]["state"], want)
		}
	}
	if byName["wrongkey"]["error"] == "" || byName["gone"]["error"] == "" {
		t.Errorf("a refused or down context has no reason: %v %v", byName["wrongkey"], byName["gone"])
	}
	if byName["stopping"]["keyId"] != nil {
		t.Errorf("a context not serving was asked who its key is: %v", byName["stopping"])
	}
	if got := stopping.fake.Requests(); got != whoBefore {
		t.Errorf("the server not serving answered %d API calls, want none", got-whoBefore)
	}

	// The key never goes to the health service, even to a server that serves.
	for _, rg := range []*rig{up, stopping} {
		hdr := rg.fake.HealthAuthorizationHeaders()
		if len(hdr) == 0 {
			t.Errorf("the health service was not asked")
		}
		for _, h := range hdr {
			if h != "" {
				t.Errorf("the health service received an Authorization header: %q", h)
			}
		}
	}
	if strings.Contains(table.stdout+table.stderr+res.stdout, testKey) {
		t.Errorf("a key was printed")
	}
}
