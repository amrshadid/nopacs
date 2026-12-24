// SPDX-License-Identifier: Apache-2.0

package mcpgate_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/mcpgate"
	"github.com/amrshadid/nopacs/internal/mcp"
	"github.com/amrshadid/nopacs/internal/secret"
)

// The made-up keys of the tests; the stub archive knows them because the
// test says so. None is a real credential.
const (
	maskedKey   = "nopacs_kAAAAAAAAAA1_" + "MMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMMM"
	plainKey    = "nopacs_kAAAAAAAAAA2_" + "PPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPP"
	expiringKey = "nopacs_kAAAAAAAAAA3_" + "EEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEE"
	otherKey    = "nopacs_kAAAAAAAAAA4_" + "QQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQQ"
	unknownKey  = "nopacs_kAAAAAAAAAA9_" + "UUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUUU"
	callback    = "https://assistant.example.org/oauth/callback"
	otherBack   = "https://other.example.org/callback"
	verifier    = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXkdBjftJeZ4CVP"
)

// challenge is verifier's S256 challenge.
var challenge = func() string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}()

// clock is a test clock that can be moved.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

// Now reads it.
func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// add moves it.
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// archive stands in for the archive: the keys it knows, which a test may
// refuse later.
type archive struct {
	mu      sync.Mutex
	calls   int
	broken  bool
	refused map[string]bool
	extra   map[string]bool
	server  *mcp.Server
	now     *clock
}

// resolve answers who a key is.
func (a *archive) resolve(_ context.Context, key string) (mcpgate.Caller, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls++
	if a.broken {
		return mcpgate.Caller{}, errors.New("who am i: the CA file cannot be read")
	}
	if a.refused[key] {
		return mcpgate.Caller{}, fmt.Errorf("who am i: %w", mcpgate.ErrKeyRefused)
	}
	if a.extra[key] {
		return mcpgate.Caller{Server: a.server, KeyID: key[7:19], Masked: true}, nil
	}
	switch key {
	case maskedKey:
		return mcpgate.Caller{Server: a.server, KeyID: "kAAAAAAAAAA1", Masked: true}, nil
	case plainKey:
		return mcpgate.Caller{Server: a.server, KeyID: "kAAAAAAAAAA2"}, nil
	case otherKey:
		return mcpgate.Caller{Server: a.server, KeyID: "kAAAAAAAAAA4", Masked: true}, nil
	case expiringKey:
		return mcpgate.Caller{Server: a.server, KeyID: "kAAAAAAAAAA3", Masked: true, Expires: a.now.Now().Add(10 * time.Minute)}, nil
	}
	return mcpgate.Caller{}, mcpgate.ErrKeyRefused
}

// refuse makes the archive refuse a key from now on, as when it is revoked.
func (a *archive) refuse(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.refused[key] = true
}

// rig is a gateway served over HTTP, with its clock, archive and log.
type rig struct {
	t    *testing.T
	g    *mcpgate.Gateway
	keys *secret.Keys
	// path is the gateway's key file.
	path string
	srv  *httptest.Server
	now  *clock
	arch *archive
	logs *strings.Builder
	mu   *sync.Mutex
	cfg  mcpgate.Config
	h    atomic.Pointer[http.Handler]
}

// newRig serves a gateway on loopback.
func newRig(t *testing.T, change func(*mcpgate.Config)) *rig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gateway.key")
	if err := secret.CreateKeyFile(path); err != nil {
		t.Fatal(err)
	}
	keys, err := secret.LoadKeyFile(path)
	if err != nil {
		t.Fatal(err)
	}
	now := &clock{now: time.Date(2026, 11, 17, 12, 0, 0, 0, time.UTC)}
	echo := mcp.Tool{
		Name: "echo", Description: "Answers its text.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
		Call: func(_ context.Context, a mcp.Args) (string, error) {
			return a.String("text", 100)
		},
	}
	arch := &archive{refused: map[string]bool{}, extra: map[string]bool{}, server: &mcp.Server{Name: "t", Version: "1", Tools: []mcp.Tool{echo}}, now: now}
	r := &rig{t: t, now: now, arch: arch, logs: &strings.Builder{}, mu: &sync.Mutex{}}
	// The listener is made first so the public URL names its port.
	r.srv = httptest.NewUnstartedServer(nil)
	cfg := mcpgate.Config{
		PublicURL: "http://" + r.srv.Listener.Addr().String(), RedirectURIs: []string{callback, otherBack},
		Keys: keys, Resolve: arch.resolve, Now: now.Now, Archive: "https://archive.example.org:8443",
		Log: func(s string) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.logs.WriteString(s + "\n")
		},
	}
	r.cfg, r.keys, r.path = cfg, keys, path
	r.serve(change)
	r.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { (*r.h.Load()).ServeHTTP(w, req) })
	r.srv.Start()
	t.Cleanup(r.srv.Close)
	return r
}

// serve makes the gateway of the rig's configuration, changed, and serves
// it at the rig's address in place of the one before.
func (r *rig) serve(change func(*mcpgate.Config)) {
	r.t.Helper()
	cfg := r.cfg
	if change != nil {
		change(&cfg)
	}
	g, err := mcpgate.New(cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	h := g.Handler()
	r.g = g
	r.h.Store(&h)
}

// restart replaces the gateway with a new one of the same key file and
// address, as a restart of the process does.
func (r *rig) restart(change func(*mcpgate.Config)) *rig {
	r.serve(change)
	return r
}

// log returns what the gateway logged.
func (r *rig) log() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.logs.String()
}

// do sends a request and returns its answer and body; redirects are not
// followed.
func (r *rig) do(req *http.Request) (*http.Response, string) {
	r.t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := c.Do(req)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// postForm posts a form.
func (r *rig) postForm(path string, form url.Values, cookie *http.Cookie) (*http.Response, string) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	return r.do(req)
}

// register registers a client with the redirect URIs given.
func (r *rig) register(uris ...string) (*http.Response, map[string]any) {
	r.t.Helper()
	b, _ := json.Marshal(map[string]any{"client_name": "Test assistant", "redirect_uris": uris})
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/oauth/register", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	res, body := r.do(req)
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	return res, m
}

// authParams are an authorization request's parameters.
func authParams(clientID string) url.Values {
	return url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {callback}, "state": {"st-123"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"},
	}
}

// csrfField finds the CSRF token in a page.
var csrfField = regexp.MustCompile(`name="csrf" value="([^"]+)"`)

// openPage asks for the approval page and returns its cookie and CSRF token.
func (r *rig) openPage(params url.Values) (*http.Cookie, string, string) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodGet, r.srv.URL+"/oauth/authorize?"+params.Encode(), nil)
	res, body := r.do(req)
	if res.StatusCode != http.StatusOK {
		r.t.Fatalf("the approval page: %d %s", res.StatusCode, body)
	}
	var cookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "nopacs-mcp-csrf" {
			cookie = c
		}
	}
	m := csrfField.FindStringSubmatch(body)
	if cookie == nil || m == nil {
		r.t.Fatalf("the page has no CSRF cookie or field: %v %s", res.Cookies(), body)
	}
	return cookie, html.UnescapeString(m[1]), body
}

// approveWith posts the approval form with a key.
func (r *rig) approveWith(params url.Values, cookie *http.Cookie, csrf, key string) (*http.Response, string) {
	r.t.Helper()
	form := url.Values{}
	for k, v := range params {
		form[k] = v
	}
	form.Set("csrf", csrf)
	form.Set("key", key)
	form.Set("action", "approve")
	return r.postForm("/oauth/authorize", form, cookie)
}

// codeFor drives registration and approval with a key and returns the
// client id and the code.
func (r *rig) codeFor(key string) (string, string) {
	r.t.Helper()
	_, reg := r.register(callback)
	id, _ := reg["client_id"].(string)
	params := authParams(id)
	cookie, csrf, _ := r.openPage(params)
	res, body := r.approveWith(params, cookie, csrf, key)
	if res.StatusCode != http.StatusSeeOther {
		r.t.Fatalf("approval: %d %s", res.StatusCode, body)
	}
	loc, _ := url.Parse(res.Header.Get("Location"))
	return id, loc.Query().Get("code")
}

// exchange posts a code exchange.
func (r *rig) exchange(clientID, c, v string) (*http.Response, map[string]any) {
	r.t.Helper()
	res, body := r.postForm("/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "code": {c}, "code_verifier": {v}, "client_id": {clientID},
		"redirect_uri": {callback}, "resource": {r.srv.URL + "/mcp"},
	}, nil)
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	return res, m
}

// refresh posts a refresh.
func (r *rig) refresh(clientID, token string) (*http.Response, map[string]any) {
	r.t.Helper()
	res, body := r.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {clientID}}, nil)
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	return res, m
}

// mcpPost posts one JSON-RPC message to /mcp with a bearer value.
func (r *rig) mcpPost(bearer, body string, header map[string]string) (*http.Response, string) {
	r.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, r.srv.URL+"/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	return r.do(req)
}

// echoCall is a tools/call of the echo tool.
const echoCall = `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"echo","arguments":{"text":"hello"}}}`

// TestTheWholeFlow guards the sign-in a provider runs: registration with an
// allowed redirect URI, the approval page (naming the client and where it
// sends the person, under a strict policy and refused to frames), approval
// with a masked key, the code sent back with the state and the issuer, the
// exchange with the PKCE verifier, tools/list and a tool call with the
// access token, and a refresh that rotates the refresh token: the old one
// presented again is refused and revokes the approval's tokens.
func TestTheWholeFlow(t *testing.T) {
	r := newRig(t, nil)
	res, reg := r.register(callback)
	id, _ := reg["client_id"].(string)
	if res.StatusCode != http.StatusCreated || !strings.HasPrefix(id, "nopacs-mcp-client.") || reg["token_endpoint_auth_method"] != "none" {
		t.Fatalf("registration: %d %v", res.StatusCode, reg)
	}
	params := authParams(id)
	req, _ := http.NewRequest(http.MethodGet, r.srv.URL+"/oauth/authorize?"+params.Encode(), nil)
	page, body := r.do(req)
	csp := page.Header.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "frame-ancestors 'none'", "form-action 'self' https://assistant.example.org", "style-src 'sha256-"} {
		if !strings.Contains(csp, want) {
			t.Errorf("the page's policy lacks %q: %s", want, csp)
		}
	}
	if page.Header.Get("X-Frame-Options") != "DENY" || page.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("the page's headers: %v", page.Header)
	}
	for _, want := range []string{"Test assistant", "assistant.example.org", callback, "archive.example.org", "masked"} {
		if !strings.Contains(body, want) {
			t.Errorf("the page does not show %q", want)
		}
	}
	if strings.Contains(strings.ToLower(body), "<script") {
		t.Error("the page holds a script")
	}
	// The page's style is the one the policy's hash allows, or a browser
	// would show it unstyled.
	if m := regexp.MustCompile(`<style>([^<]*)</style>`).FindStringSubmatch(body); m == nil {
		t.Error("the page has no style")
	} else if sum := sha256.Sum256([]byte(m[1])); !strings.Contains(csp, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
		t.Errorf("the policy's style hash does not match the page's style: %s", csp)
	}
	cookie, csrf, _ := r.openPage(params)
	res, _ = r.approveWith(params, cookie, csrf, maskedKey)
	loc, _ := url.Parse(res.Header.Get("Location"))
	q := loc.Query()
	if res.StatusCode != http.StatusSeeOther || loc.Host != "assistant.example.org" || q.Get("state") != "st-123" || q.Get("iss") != r.srv.URL || q.Get("code") == "" {
		t.Fatalf("approval: %d %s", res.StatusCode, loc)
	}
	res, tok := r.exchange(id, q.Get("code"), verifier)
	at, _ := tok["access_token"].(string)
	rt, _ := tok["refresh_token"].(string)
	if res.StatusCode != http.StatusOK || !strings.HasPrefix(at, "nopacs-mcp-at.") || tok["expires_in"] != float64(3600) || res.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("exchange: %d %v", res.StatusCode, tok)
	}
	if strings.Contains(at, "MMMM") || strings.Contains(rt, "MMMM") {
		t.Error("a token shows the key")
	}
	mres, mbody := r.mcpPost(at, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	if mres.StatusCode != http.StatusOK || !strings.Contains(mbody, `"name":"echo"`) {
		t.Fatalf("tools/list: %d %s", mres.StatusCode, mbody)
	}
	mres, mbody = r.mcpPost(at, echoCall, nil)
	if mres.StatusCode != http.StatusOK || !strings.Contains(mbody, `"text":"hello"`) {
		t.Fatalf("tools/call: %d %s", mres.StatusCode, mbody)
	}
	res, tok2 := r.refresh(id, rt)
	at2, _ := tok2["access_token"].(string)
	rt2, _ := tok2["refresh_token"].(string)
	if res.StatusCode != http.StatusOK || at2 == "" || rt2 == "" || rt2 == rt {
		t.Fatalf("refresh: %d %v", res.StatusCode, tok2)
	}
	if mres, _ := r.mcpPost(at2, echoCall, nil); mres.StatusCode != http.StatusOK {
		t.Errorf("the refreshed token: %d", mres.StatusCode)
	}
	res, again := r.refresh(id, rt)
	if res.StatusCode != http.StatusBadRequest || again["error"] != "invalid_grant" {
		t.Errorf("a used refresh token: %d %v", res.StatusCode, again)
	}
	if mres, _ := r.mcpPost(at2, echoCall, nil); mres.StatusCode != http.StatusUnauthorized {
		t.Errorf("a token of a revoked approval: %d", mres.StatusCode)
	}
	for _, secretText := range []string{maskedKey, at, rt, q.Get("code")} {
		if strings.Contains(r.log(), secretText) {
			t.Errorf("the log holds a key, a token or a code:\n%s", r.log())
		}
	}
}

// TestMetadata guards the two discovery documents: the resource is the MCP
// endpoint with this gateway as its authorization server (RFC 9728), and
// the server metadata names S256 only, public clients, registration and the
// issuer parameter (RFC 8414, RFC 9207).
func TestMetadata(t *testing.T) {
	r := newRig(t, nil)
	for _, path := range []string{"/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp"} {
		req, _ := http.NewRequest(http.MethodGet, r.srv.URL+path, nil)
		res, body := r.do(req)
		var m map[string]any
		_ = json.Unmarshal([]byte(body), &m)
		if res.StatusCode != http.StatusOK || m["resource"] != r.srv.URL+"/mcp" || m["authorization_servers"].([]any)[0] != r.srv.URL {
			t.Errorf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	req, _ := http.NewRequest(http.MethodGet, r.srv.URL+"/.well-known/oauth-authorization-server", nil)
	_, body := r.do(req)
	var m map[string]any
	_ = json.Unmarshal([]byte(body), &m)
	if m["issuer"] != r.srv.URL || fmt.Sprint(m["code_challenge_methods_supported"]) != "[S256]" ||
		fmt.Sprint(m["token_endpoint_auth_methods_supported"]) != "[none]" || m["authorization_response_iss_parameter_supported"] != true ||
		m["registration_endpoint"] != r.srv.URL+"/oauth/register" {
		t.Errorf("server metadata: %s", body)
	}
}

// callCount is how many times the archive was asked who a key is.
func (a *archive) callCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.calls
}

// accept makes the archive accept a masked key, as when one is made.
func (a *archive) accept(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.extra[key] = true
}

// allow makes the archive accept a key it refused, as when a network rule
// set wrong is put right.
func (a *archive) allow(key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.refused, key)
}

// breakDown makes every question to the archive fail with an error that
// is not a refusal, or answer again.
func (a *archive) breakDown(broken bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.broken = broken
}
