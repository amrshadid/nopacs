// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"connectrpc.com/grpchealth/v2"

	"github.com/amrshadid/nopacs/internal/cli/client"
)

// TestHealthCommandAnswersServingAndNotServing guards "health": it prints
// "serving" and exits 0 for a server that serves, prints "not serving" and
// exits 1 for one answering NOT_SERVING, and with --json writes one document
// with schemaVersion, status and serving.
func TestHealthCommandAnswersServingAndNotServing(t *testing.T) {
	r := newRig(t)
	if res := r.run("health"); res.code != 0 || res.stdout != "serving\n" || res.stderr != "" {
		t.Errorf("serving: %+v", res)
	}
	js := r.run("health", "--json")
	var doc map[string]any
	if err := json.Unmarshal([]byte(js.stdout), &doc); err != nil || js.code != 0 {
		t.Fatalf("--json: %v: %+v", err, js)
	}
	if doc["schemaVersion"] == nil || doc["status"] != "serving" || doc["serving"] != true {
		t.Errorf("--json document = %v", doc)
	}

	r.fake.SetHealth(grpchealth.StatusNotServing)
	if res := r.run("health"); res.code != 1 || res.stdout != "not serving\n" {
		t.Errorf("not serving: %+v", res)
	}
	js = r.run("health", "--json")
	doc = nil
	if err := json.Unmarshal([]byte(js.stdout), &doc); err != nil || js.code != 1 {
		t.Fatalf("--json not serving: %v: %+v", err, js)
	}
	if doc["status"] != "not_serving" || doc["serving"] != false {
		t.Errorf("--json document = %v", doc)
	}
}

// TestHealthCommandUnreachableAndUnknownService guards the failures: no
// socket and a closed network address are exit 9 (unavailable) with one line
// that says why and nothing on standard output; a service the server does not
// know is not found, exit 4.
func TestHealthCommandUnreachableAndUnknownService(t *testing.T) {
	// A short directory: a long one is refused before any dial, with its own
	// message (TestLongDataDirNamesTheCause in the client's package).
	short, err := os.MkdirTemp("/tmp", "h")
	if err != nil {
		t.Skip("no short directory:", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(short) })
	res := runWith(map[string]string{client.EnvDataDir: short}, "health")
	if res.code != 9 || res.stdout != "" || !strings.Contains(res.stderr, "cannot reach the server at") {
		t.Errorf("no socket: %+v", res)
	}
	res = runWith(nil, "health", "--server", "http://127.0.0.1:1")
	if res.code != 9 || res.stdout != "" || !strings.Contains(res.stderr, "cannot reach the server at http://127.0.0.1:1") {
		t.Errorf("closed address: %+v", res)
	}
	r := newRig(t)
	res = r.run("health", "--service", "nopacs.v1.Nope")
	if res.code != 4 || res.stdout != "" {
		t.Errorf("unknown service: %+v", res)
	}
}

// TestHealthCommandSendsNoKey guards the promise that the command reads and
// sends no key, nor a TLS client certificate: with NOPACS_KEY set, with a key
// file named, through a context that holds a key file and with the key
// variable set (which every other command refuses there), with a client
// certificate that does not exist, and with no key at all, it asks the server
// and the server sees no Authorization header and no API call.
func TestHealthCommandSendsNoKey(t *testing.T) {
	n := newNetworkRig(t)
	env, _ := ctxEnv(t)
	addContext(t, env, n, "prod")
	missing := "/nonexistent/key"
	before := len(n.fake.AuthorizationHeaders())
	cases := map[string][]string{
		"the key variable":          {"health"},
		"a key file flag":           {"health", "--key-file", missing},
		"an unreadable client cert": {"health", "--tls-client-cert", missing, "--tls-client-key", missing},
	}
	for name, args := range cases {
		if res := n.run(args...); res.code != 0 || res.stdout != "serving\n" {
			t.Errorf("%s: %+v", name, res)
		}
	}
	// Without the key variable at all.
	nokey := map[string]string{client.EnvServer: n.env[client.EnvServer], client.EnvCAFile: n.env[client.EnvCAFile]}
	if res := runWith(nokey, "health"); res.code != 0 || res.stdout != "serving\n" {
		t.Errorf("no key at all: %+v", res)
	}
	// Through a context, with the key variable also set.
	env[client.EnvKey] = testKey
	if res := runWith(env, "health", "--context", "prod"); res.code != 0 || res.stdout != "serving\n" {
		t.Errorf("context: %+v", res)
	}
	if got := len(n.fake.AuthorizationHeaders()); got != before {
		t.Errorf("health made %d API calls", got-before)
	}
	if res := runWith(env, "whoami", "--context", "prod"); res.code == 0 {
		t.Errorf("whoami with the key variable and a context was not refused: %+v", res)
	}
	if got := n.fake.HealthAuthorizationHeaders(); len(got) != 5 {
		t.Fatalf("health requests = %d, want 5", len(got))
	} else {
		for _, h := range got {
			if h != "" {
				t.Errorf("a health request carried Authorization %q", h)
			}
		}
	}
}
