// SPDX-License-Identifier: Apache-2.0

package cli_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/cli"
	"github.com/amrshadid/nopacs/internal/cli/client"
	"github.com/amrshadid/nopacs/internal/filelock"
	"github.com/amrshadid/nopacs/internal/secret"
)

// movingClock is a clock a test moves.
type movingClock struct {
	mu  sync.Mutex
	now time.Time
}

// Now reads it.
func (c *movingClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// add moves it.
func (c *movingClock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// gateway is "nopacs mcp --listen" running in this process.
type gateway struct {
	t      *testing.T
	url    string
	stderr *lockedBuffer
	clock  *movingClock
	stop   context.CancelFunc
	code   chan int
}

// servedAt finds the endpoint in the start line.
var servedAt = regexp.MustCompile(`serving MCP at (http://127\.0\.0\.1:\d+)/mcp`)

// startGateway runs the gateway against a rig's server, without the rig's
// key: the gateway needs none of its own.
func startGateway(t *testing.T, r *rig, args ...string) *gateway {
	t.Helper()
	env := map[string]string{}
	for k, v := range r.env {
		if k != client.EnvKey {
			env[k] = v
		}
	}
	ctx, stop := context.WithCancel(context.Background())
	g := &gateway{t: t, stderr: &lockedBuffer{}, clock: &movingClock{now: fixedNow}, stop: stop, code: make(chan int, 1)}
	full := append([]string{"mcp", "--listen", "127.0.0.1:0", "--gateway-key-file", filepath.Join(t.TempDir(), "gateway.key"), "--redirect-uri", "https://assistant.example.org/oauth/callback"}, args...)
	go func() {
		g.code <- cli.Run(ctx, full, cli.Env{Stderr: g.stderr, Getenv: func(k string) string { return env[k] }, Now: g.clock.Now, Location: zone})
	}()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m := servedAt.FindStringSubmatch(g.stderr.String()); m != nil {
			g.url = m[1]
			t.Cleanup(func() { g.close() })
			return g
		}
		select {
		case c := <-g.code:
			t.Fatalf("the gateway ended with %d: %s", c, g.stderr.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
	stop()
	t.Fatalf("the gateway did not start: %s", g.stderr.String())
	return nil
}

// close stops the gateway and returns its exit code.
func (g *gateway) close() int {
	g.stop()
	select {
	case c := <-g.code:
		g.code <- c
		return c
	case <-time.After(10 * time.Second):
		g.t.Error("the gateway did not stop")
		return -1
	}
}

// do sends a request without following redirects.
func (g *gateway) do(req *http.Request) (*http.Response, string) {
	g.t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		g.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// form posts a form.
func (g *gateway) form(path string, v url.Values, cookie *http.Cookie) (*http.Response, string) {
	g.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, g.url+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return g.do(req)
}

// rpc posts one message to /mcp with a bearer value, in the 2025-11-25 era.
func (g *gateway) rpc(bearer, body string) (*http.Response, string) {
	g.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, g.url+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	req.Header.Set("Authorization", "Bearer "+bearer)
	return g.do(req)
}

// gatewayKey is the made-up key the gateway's tests sign in with. It has a
// real key's shape (base58 id and secret), which the gateway checks before
// it asks the archive; the rig's own key does not.
const gatewayKey = "nopacs_kAAAAAAAAAA1_" + "SSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSS"

// withGatewayKey makes the rig's fake archive accept gatewayKey in place of
// the rig's own key.
func withGatewayKey(r *rig) *rig {
	r.fake.RequireKey = gatewayKey
	return r
}

// The PKCE pair of the tests.
const gatewayVerifier = "a-verifier-of-the-tests-that-is-long-enough-0123456789"

// signIn drives the sign-in a provider runs, with key, up to the approval:
// it returns the client id and the approval's answer.
func (g *gateway) signIn(key string) (string, *http.Response, string) {
	g.t.Helper()
	reg, _ := json.Marshal(map[string]any{"client_name": "Test assistant", "redirect_uris": []string{"https://assistant.example.org/oauth/callback"}})
	req, _ := http.NewRequest(http.MethodPost, g.url+"/oauth/register", strings.NewReader(string(reg)))
	req.Header.Set("Content-Type", "application/json")
	res, body := g.do(req)
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	id, _ := m["client_id"].(string)
	if res.StatusCode != http.StatusCreated || id == "" {
		g.t.Fatalf("registration: %d %s", res.StatusCode, body)
	}
	sum := sha256.Sum256([]byte(gatewayVerifier))
	params := url.Values{
		"response_type": {"code"}, "client_id": {id}, "redirect_uri": {"https://assistant.example.org/oauth/callback"}, "state": {"s1"},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"}, "resource": {g.url + "/mcp"},
	}
	req, _ = http.NewRequest(http.MethodGet, g.url+"/oauth/authorize?"+params.Encode(), nil)
	res, page := g.do(req)
	csrf := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindStringSubmatch(page)
	if res.StatusCode != http.StatusOK || csrf == nil || len(res.Cookies()) == 0 {
		g.t.Fatalf("the approval page: %d %s", res.StatusCode, page)
	}
	params.Set("csrf", html.UnescapeString(csrf[1]))
	params.Set("key", key)
	params.Set("action", "approve")
	res, body = g.form("/oauth/authorize", params, res.Cookies()[0])
	return id, res, body
}

// tokensFor signs in with key and exchanges the code.
func (g *gateway) tokensFor(key string) (clientID, access, refresh string) {
	g.t.Helper()
	id, res, body := g.signIn(key)
	loc, _ := url.Parse(res.Header.Get("Location"))
	if res.StatusCode != http.StatusSeeOther || loc.Query().Get("code") == "" {
		g.t.Fatalf("approval: %d %s", res.StatusCode, body)
	}
	res, body = g.form("/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {loc.Query().Get("code")}, "code_verifier": {gatewayVerifier},
		"client_id": {id}, "redirect_uri": {"https://assistant.example.org/oauth/callback"}, "resource": {g.url + "/mcp"},
	}, nil)
	var m map[string]string
	_ = json.Unmarshal([]byte(body), &m)
	if res.StatusCode != http.StatusOK || m["access_token"] == "" {
		g.t.Fatalf("exchange: %d %s", res.StatusCode, body)
	}
	return id, m["access_token"], m["refresh_token"]
}

// TestMCPListenFlow guards "nopacs mcp --listen" against the API: a person
// signs in with a masked key and the token runs the same tools as the
// standard-input server, as that key (every call to the API carries it);
// the masked key sent directly works too; a refresh gives new tokens; the
// gateway needs no key of its own; and once the archive refuses the key a
// token made from it is refused within the recheck time.
func TestMCPListenFlow(t *testing.T) {
	r := withGatewayKey(maskedRig(t))
	g := startGateway(t, r)
	id, at, rt := g.tokensFor(gatewayKey)
	res, body := g.rpc(at, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var list struct {
		Result struct {
			Tools []any `json:"tools"`
		} `json:"result"`
	}
	_ = json.Unmarshal([]byte(body), &list)
	if res.StatusCode != http.StatusOK || len(list.Result.Tools) != mcpToolCount {
		t.Fatalf("tools/list with a token: %d, %d tools: %s", res.StatusCode, len(list.Result.Tools), body)
	}
	res, body = g.rpc(at, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list_patients","arguments":{"tenant":"lab1"}}}`)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `pat-01`) || strings.Contains(body, `"isError":true`) {
		t.Errorf("a tool call with a token: %d %s", res.StatusCode, body)
	}
	res, body = g.rpc(gatewayKey, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_tenants","arguments":{}}}`)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, `lab1`) {
		t.Errorf("a tool call with the key as the bearer: %d %s", res.StatusCode, body)
	}
	res, body = g.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {id}}, nil)
	if res.StatusCode != http.StatusOK || !strings.Contains(body, "access_token") {
		t.Errorf("refresh: %d %s", res.StatusCode, body)
	}
	for _, h := range r.fake.AuthorizationHeaders() {
		if h != "Bearer "+gatewayKey {
			t.Errorf("a call to the API carried %q, not the signed-in key", h)
		}
	}
	r.fake.FailWith(nopacsv1connect.AccessServiceWhoAmIProcedure, connect.CodeUnauthenticated, "the key is missing, unknown, expired or revoked")
	g.clock.add(16 * time.Second)
	if res, _ := g.rpc(at, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`); res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), "resource_metadata=") {
		t.Errorf("a token whose key the archive refuses: %d %v", res.StatusCode, res.Header)
	}
	if code := g.close(); code != 0 {
		t.Errorf("exit %d: %s", code, g.stderr.String())
	}
	logs := g.stderr.String()
	for _, secretText := range []string{gatewayKey, at, rt, "pat-01"} {
		if strings.Contains(logs, secretText) {
			t.Errorf("standard error holds a key, a token or a value:\n%s", logs)
		}
	}
	if !strings.Contains(logs, "approved client \"Test assistant\" with key k00000000001") || !strings.Contains(logs, "key k00000000001: tools/call list_patients: done") {
		t.Errorf("standard error lacks the approval or the request lines:\n%s", logs)
	}
}

// TestMCPListenRefusesAnUnmaskedKey guards the rule that an assistant gets
// only a masked key: the approval page refuses a key that is not masked,
// saying why, and the same key sent directly is answered 403; with
// --allow-unmasked both are accepted.
func TestMCPListenRefusesAnUnmaskedKey(t *testing.T) {
	r := withGatewayKey(newNetworkRigAs(t, false))
	r.fake.AddKey(&v1.Key{Id: "k00000000001", Holder: "a person"})
	g := startGateway(t, r)
	_, res, body := g.signIn(gatewayKey)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "not masked") {
		t.Errorf("approval with an unmasked key: %d %s", res.StatusCode, body)
	}
	if res, _ := g.rpc(gatewayKey, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != http.StatusForbidden {
		t.Errorf("an unmasked key sent directly: %d", res.StatusCode)
	}
	open := startGateway(t, r, "--allow-unmasked")
	if _, res, body := open.signIn(gatewayKey); res.StatusCode != http.StatusSeeOther {
		t.Errorf("approval with --allow-unmasked: %d %s", res.StatusCode, body)
	}
	if !strings.Contains(open.stderr.String(), "--allow-unmasked: keys that are not masked are accepted") {
		t.Errorf("the gateway does not warn of --allow-unmasked: %s", open.stderr.String())
	}
}

// TestMCPListenRefusals guards the gateway's start: plain HTTP on an address
// other machines reach is refused, as the server refuses it; a non-loopback
// address needs --public-url; half a certificate is refused; a gateway flag
// without --listen is a usage error; and the local socket is refused, since
// it would make every caller the local operator.
func TestMCPListenRefusals(t *testing.T) {
	r := maskedRig(t)
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"mcp", "--listen", "0.0.0.0:0"}, "without TLS is refused"},
		{[]string{"mcp", "--listen", "192.0.2.1:8765", "--tls-cert", "c.pem", "--tls-key", "k.pem"}, "give --public-url"},
		{[]string{"mcp", "--listen", "127.0.0.1:0", "--tls-cert", "c.pem"}, "give both --tls-cert and --tls-key"},
		{[]string{"mcp", "--public-url", "https://mcp.example.org"}, "give it with --listen"},
	}
	for _, c := range cases {
		res := r.run(c.args...)
		if res.code != 2 || !strings.Contains(res.stderr, c.want) {
			t.Errorf("%v: exit %d, %s; want %q", c.args, res.code, res.stderr, c.want)
		}
	}
	local := newRig(t)
	if res := local.run("mcp", "--listen", "127.0.0.1:0", "--gateway-key-file", filepath.Join(t.TempDir(), "s.key")); res.code != 2 || !strings.Contains(res.stderr, "not the local socket") {
		t.Errorf("the local socket: exit %d, %s", res.code, res.stderr)
	}
}

// TestMCPListenRefusesASecondGateway guards the table of approvals: a
// second gateway on the same key file is refused while the first runs,
// saying so and naming the first one's process, since its copy of the table would bring back what the first
// revoked; once the first stops, a gateway starts on it again.
func TestMCPListenRefusesASecondGateway(t *testing.T) {
	r := withGatewayKey(maskedRig(t))
	keyFile := filepath.Join(t.TempDir(), "shared.key")
	first := startGateway(t, r, "--gateway-key-file", keyFile)
	env := map[string]string{}
	for k, v := range r.env {
		if k != client.EnvKey {
			env[k] = v
		}
	}
	var stderr lockedBuffer
	// Bounded, so a second gateway that is not refused ends the test
	// instead of serving forever.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	code := cli.Run(ctx, []string{"mcp", "--listen", "127.0.0.1:0", "--gateway-key-file", keyFile},
		cli.Env{Stderr: &stderr, Getenv: func(k string) string { return env[k] }, Now: func() time.Time { return fixedNow }, Location: zone})
	if code == 0 || !strings.Contains(stderr.String(), "another nopacs mcp --listen, or a nopacs mcp rotate-key, uses the table of approvals") ||
		!strings.Contains(stderr.String(), "(process "+strconv.Itoa(os.Getpid())+")") {
		t.Errorf("a second gateway on one key file: %d %s", code, stderr.String())
	}
	first.close()
	startGateway(t, r, "--gateway-key-file", keyFile)
}

// TestMCPListenReadsTheCAFileOnce guards the gateway's trust in the
// archive: the CA file is read once, at start, and shared by every key's
// client, so a file gone or unreadable later neither fails a sign-in nor
// is taken for the archive refusing the key.
func TestMCPListenReadsTheCAFileOnce(t *testing.T) {
	r := withGatewayKey(maskedRig(t))
	g := startGateway(t, r)
	if err := os.Remove(r.env[client.EnvCAFile]); err != nil {
		t.Fatal(err)
	}
	_, at, _ := g.tokensFor(gatewayKey)
	if res, body := g.rpc(at, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != http.StatusOK {
		t.Errorf("a token made after the CA file went: %d %s", res.StatusCode, body)
	}
}

// TestMCPRotateKey guards "mcp rotate-key": refused while a gateway holds
// the key file's table of approvals, naming it; once the gateway stops it
// adds version 2 and seals the table again under it, and its JSON says so;
// the gateway started again on the rotated file answers the access token
// issued before, and a refresh token of before still refreshes. A rotation
// stopped after the file took its version is finished by the next run,
// which adds none and exits 11 with its document on standard output and
// the error line of --json on standard error; the run after adds one. A
// gateway started while a rotation holds the lock is refused before it
// reads the key file, so it makes none.
func TestMCPRotateKey(t *testing.T) {
	r := withGatewayKey(maskedRig(t))
	keyFile := filepath.Join(t.TempDir(), "rotated.key")
	// One address for both runs: a token names the gateway it was issued
	// by, so the second run must be the same gateway, as a restart is.
	free, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := free.Addr().String()
	_ = free.Close()
	first := startGateway(t, r, "--gateway-key-file", keyFile, "--listen", addr)
	id, at, rt := first.tokensFor(gatewayKey)
	if res := r.run("mcp", "rotate-key", "--gateway-key-file", keyFile); res.code == 0 ||
		!strings.Contains(res.stderr, "another nopacs mcp --listen, or a nopacs mcp rotate-key, uses the table of approvals") {
		t.Errorf("a rotation while the gateway runs: exit %d, %s", res.code, res.stderr)
	}
	if code := first.close(); code != 0 {
		t.Fatalf("the gateway stopped with %d", code)
	}
	res := r.run("mcp", "rotate-key", "--gateway-key-file", keyFile, "--json")
	var doc struct {
		Version  int  `json:"version"`
		Added    bool `json:"addedVersion"`
		Earlier  bool `json:"finishedEarlier"`
		Resealed bool `json:"resealedApprovals"`
	}
	var keys *secret.Keys
	if err := json.Unmarshal([]byte(res.stdout), &doc); res.code != 0 || err != nil || doc.Version != 2 || !doc.Added || doc.Earlier || !doc.Resealed {
		t.Fatalf("mcp rotate-key --json: exit %d, %s %s (%v)", res.code, res.stdout, res.stderr, err)
	}
	keys, err = secret.LoadKeyFile(keyFile)
	if err != nil || keys.SealVersion() != 2 {
		t.Fatalf("the key file after the rotation: %v", err)
	}
	again := startGateway(t, r, "--gateway-key-file", keyFile, "--listen", addr)
	if res, body := again.rpc(at, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`); res.StatusCode != http.StatusOK {
		t.Errorf("the access token of before, on the rotated file: %d %s", res.StatusCode, body)
	}
	if res, body := again.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {id}}, nil); res.StatusCode != http.StatusOK ||
		!strings.Contains(body, "access_token") {
		t.Errorf("the refresh token of before, on the rotated file: %d %s", res.StatusCode, body)
	}
	again.close()
	if res := r.run("mcp", "rotate-key", "--gateway-key-file", filepath.Join(t.TempDir(), "none.key")); res.code != 4 || !strings.Contains(res.stderr, "no gateway key file") {
		t.Errorf("a rotation of no file: exit %d, %s", res.code, res.stderr)
	}

	// A rotation stopped after the file took version 3, before the table
	// was sealed again under it.
	if _, err := secret.AddKeyVersion(keyFile); err != nil {
		t.Fatal(err)
	}
	res = r.run("mcp", "rotate-key", "--gateway-key-file", keyFile, "--json")
	doc.Version, doc.Added, doc.Earlier, doc.Resealed = 0, true, false, false
	var failed struct {
		Error struct {
			ExitCode int    `json:"exitCode"`
			Message  string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(res.stdout), &doc); res.code != 11 || err != nil || doc.Version != 3 || doc.Added || !doc.Earlier || !doc.Resealed {
		t.Errorf("mcp rotate-key --json finishing a rotation: exit %d, %s (%v)", res.code, res.stdout, err)
	}
	if err := json.Unmarshal([]byte(res.stderr), &failed); err != nil || failed.Error.ExitCode != 11 || !strings.Contains(failed.Error.Message, "no version was added") {
		t.Errorf("mcp rotate-key --json finishing a rotation writes on standard error: %s (%v)", res.stderr, err)
	}
	if res := r.run("mcp", "rotate-key", "--gateway-key-file", keyFile); res.code != 0 || !strings.Contains(res.stderr, "added version 4") {
		t.Errorf("the rotation after: exit %d, %s", res.code, res.stderr)
	}

	// A gateway started while a rotation holds the lock.
	fresh := filepath.Join(t.TempDir(), "fresh.key")
	held, busy, err := filelock.Take(strings.TrimSuffix(fresh, ".key") + ".approvals.lock")
	if err != nil || busy {
		t.Fatalf("taking the lock: %v %v", busy, err)
	}
	defer func() { _ = filelock.Release(held) }()
	res = r.run("mcp", "--listen", "127.0.0.1:0", "--gateway-key-file", fresh, "--redirect-uri", "https://assistant.example.org/oauth/callback")
	if res.code == 0 || !strings.Contains(res.stderr, "or wait for the rotation to end") {
		t.Errorf("a gateway started during a rotation: exit %d, %s", res.code, res.stderr)
	}
	if _, err := os.Lstat(fresh); err == nil {
		t.Errorf("a gateway refused for the lock made the key file %s: it read it before taking the lock", fresh)
	}
}
