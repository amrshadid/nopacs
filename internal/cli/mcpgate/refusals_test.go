// SPDX-License-Identifier: Apache-2.0

package mcpgate_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/mcpgate"
)

// TestCodeRefusals guards the code exchange: a wrong PKCE verifier, a code
// used twice, a code past its 60 seconds and a code sent with another
// client are each refused invalid_grant, and a code is tried once, so a
// wrong verifier spends it.
func TestCodeRefusals(t *testing.T) {
	r := newRig(t, nil)
	id, c := r.codeFor(maskedKey)
	if res, m := r.exchange(id, c, strings.Repeat("x", 43)); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" || !strings.Contains(m["error_description"].(string), "code_verifier") {
		t.Errorf("a wrong verifier: %d %v", res.StatusCode, m)
	}
	if res, m := r.exchange(id, c, verifier); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("the code after a wrong verifier: %d %v", res.StatusCode, m)
	}

	id, c = r.codeFor(maskedKey)
	if res, _ := r.exchange(id, c, verifier); res.StatusCode != http.StatusOK {
		t.Fatalf("a first exchange: %d", res.StatusCode)
	}
	if res, m := r.exchange(id, c, verifier); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("a reused code: %d %v", res.StatusCode, m)
	}

	id, c = r.codeFor(maskedKey)
	r.now.add(mcpgate.CodeTTL + time.Second)
	if res, m := r.exchange(id, c, verifier); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("an expired code: %d %v", res.StatusCode, m)
	}

	_, c = r.codeFor(maskedKey)
	_, other := r.register(callback)
	if res, m := r.exchange(other["client_id"].(string), c, verifier); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("a code sent by another client: %d %v", res.StatusCode, m)
	}
}

// TestAuthorizationRefusals guards the authorization request: plain PKCE,
// or no method (which means plain), is sent back as invalid_request; a
// missing state is refused; a redirect URI not on the list is refused at
// registration, and one the client did not register is shown on the page
// and never redirected to, so the gateway redirects nowhere it was not
// told; a form without its cookie is refused as a forged one.
func TestAuthorizationRefusals(t *testing.T) {
	r := newRig(t, nil)
	if res, m := r.register("https://evil.example/cb"); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_redirect_uri" {
		t.Errorf("a redirect URI not on the list: %d %v", res.StatusCode, m)
	}
	_, reg := r.register(callback)
	id := reg["client_id"].(string)
	for name, change := range map[string]func(url.Values){
		"plain":     func(v url.Values) { v.Set("code_challenge_method", "plain") },
		"no method": func(v url.Values) { v.Del("code_challenge_method") },
		"no state":  func(v url.Values) { v.Del("state") },
		"no PKCE":   func(v url.Values) { v.Del("code_challenge") },
	} {
		p := authParams(id)
		change(p)
		req, _ := http.NewRequest(http.MethodGet, r.srv.URL+"/oauth/authorize?"+p.Encode(), nil)
		res, _ := r.do(req)
		loc, _ := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != http.StatusSeeOther || loc.Host != "assistant.example.org" || loc.Query().Get("error") != "invalid_request" {
			t.Errorf("%s: %d %s", name, res.StatusCode, loc)
		}
	}
	p := authParams(id)
	p.Set("redirect_uri", otherBack)
	req, _ := http.NewRequest(http.MethodGet, r.srv.URL+"/oauth/authorize?"+p.Encode(), nil)
	res, body := r.do(req)
	if res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" || !strings.Contains(body, "redirect URI") {
		t.Errorf("a redirect URI the client did not register: %d %q %s", res.StatusCode, res.Header.Get("Location"), body)
	}
	p = authParams("nopacs-mcp-client.forged")
	req, _ = http.NewRequest(http.MethodGet, r.srv.URL+"/oauth/authorize?"+p.Encode(), nil)
	if res, _ := r.do(req); res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" {
		t.Errorf("a forged client id: %d", res.StatusCode)
	}
	params := authParams(id)
	_, csrf, _ := r.openPage(params)
	if res, _ := r.approveWith(params, nil, csrf, maskedKey); res.StatusCode != http.StatusForbidden || res.Header.Get("Location") != "" {
		t.Errorf("a form without its cookie: %d", res.StatusCode)
	}
}

// TestKeyRefusals guards what key the approval takes: a key that is not
// masked is refused with the reason in plain words, unless the gateway
// allows it; a key the archive refuses is refused; a person who denies is
// sent back with access_denied.
func TestKeyRefusals(t *testing.T) {
	r := newRig(t, nil)
	_, reg := r.register(callback)
	params := authParams(reg["client_id"].(string))
	cookie, csrf, _ := r.openPage(params)
	res, body := r.approveWith(params, cookie, csrf, plainKey)
	if res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" || !strings.Contains(body, "not masked") || !strings.Contains(body, "outside service") {
		t.Errorf("an unmasked key: %d %s", res.StatusCode, body)
	}
	res, body = r.approveWith(params, cookie, csrf, unknownKey)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, "does not accept this key") {
		t.Errorf("an unknown key: %d %s", res.StatusCode, body)
	}
	form := url.Values{}
	for k, v := range params {
		form[k] = v
	}
	form.Set("csrf", csrf)
	form.Set("action", "deny")
	res, _ = r.postForm("/oauth/authorize", form, cookie)
	if loc, _ := url.Parse(res.Header.Get("Location")); res.StatusCode != http.StatusSeeOther || loc.Query().Get("error") != "access_denied" {
		t.Errorf("a denial: %d %s", res.StatusCode, res.Header.Get("Location"))
	}

	open := newRig(t, func(c *mcpgate.Config) { c.AllowUnmasked = true })
	_, reg = open.register(callback)
	params = authParams(reg["client_id"].(string))
	cookie, csrf, _ = open.openPage(params)
	if res, body := open.approveWith(params, cookie, csrf, plainKey); res.StatusCode != http.StatusSeeOther {
		t.Errorf("an unmasked key where it is allowed: %d %s", res.StatusCode, body)
	}
}

// TestRefreshNeedsClientID guards the refresh of a public client (OAuth 2.1
// 4.3.1): without client_id, in the form or as Basic's user, it is
// invalid_request and spends nothing, so the same token then refreshes with
// its client named; another client's id is invalid_grant; and a code
// exchange without client_id is refused as well.
func TestRefreshNeedsClientID(t *testing.T) {
	r := newRig(t, nil)
	_, c := r.codeFor(maskedKey)
	res, body := r.postForm("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {c}, "code_verifier": {verifier}, "redirect_uri": {callback}}, nil)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, `"invalid_request"`) {
		t.Errorf("a code exchange without client_id: %d %s", res.StatusCode, body)
	}
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	rt, _ := tok["refresh_token"].(string)
	if rt == "" {
		t.Fatalf("exchange: %v", tok)
	}
	res, body = r.postForm("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}}, nil)
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(body, `"invalid_request"`) || !strings.Contains(body, "client_id") {
		t.Errorf("a refresh without client_id: %d %s", res.StatusCode, body)
	}
	other, _ := r.codeFor(maskedKey)
	if res, m := r.refresh(other, rt); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("a refresh with another client's id: %d %v", res.StatusCode, m)
	}
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusOK || m["refresh_token"] == nil {
		t.Errorf("the refresh with its client named, after the refused ones: %d %v", res.StatusCode, m)
	}
}

// TestEndpointRefusals guards the MCP endpoint: no token is 401 with the
// challenge naming the metadata; a tampered token, an expired one, a
// refresh token, and a token whose key the archive now refuses are 401
// invalid_token; a masked key sent directly works and one that is not
// masked is 403; an Origin not on the list is 403; GET and DELETE are 405;
// and a token never lives past its key's expiry.
func TestEndpointRefusals(t *testing.T) {
	r := newRig(t, nil)
	res, _ := r.mcpPost("", echoCall, nil)
	if res.StatusCode != http.StatusUnauthorized || res.Header.Get("WWW-Authenticate") != `Bearer resource_metadata="`+r.srv.URL+`/.well-known/oauth-protected-resource"` {
		t.Errorf("no token: %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
	id, c := r.codeFor(maskedKey)
	_, tok := r.exchange(id, c, verifier)
	at, rt := tok["access_token"].(string), tok["refresh_token"].(string)
	tampered := at[:len(at)-4] + strings.Map(func(r rune) rune {
		if r == 'A' {
			return 'B'
		}
		return 'A'
	}, at[len(at)-4:])
	for name, bearer := range map[string]string{"a tampered token": tampered, "a refresh token": rt, "a key the archive does not know": unknownKey} {
		res, _ := r.mcpPost(bearer, echoCall, nil)
		if res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), `error="invalid_token"`) {
			t.Errorf("%s: %d %q", name, res.StatusCode, res.Header.Get("WWW-Authenticate"))
		}
	}
	if res, body := r.mcpPost(maskedKey, echoCall, nil); res.StatusCode != http.StatusOK || !strings.Contains(body, "hello") {
		t.Errorf("a masked key sent directly: %d %s", res.StatusCode, body)
	}
	if res, _ := r.mcpPost(plainKey, echoCall, nil); res.StatusCode != http.StatusForbidden || !strings.Contains(res.Header.Get("WWW-Authenticate"), "insufficient_scope") {
		t.Errorf("an unmasked key sent directly: %d", res.StatusCode)
	}
	if res, _ := r.mcpPost(at, echoCall, map[string]string{"Origin": "https://evil.example"}); res.StatusCode != http.StatusForbidden {
		t.Errorf("a bad Origin: %d", res.StatusCode)
	}
	if res, _ := r.mcpPost(at, echoCall, map[string]string{"Origin": r.srv.URL}); res.StatusCode != http.StatusOK {
		t.Errorf("the gateway's own Origin: %d", res.StatusCode)
	}
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		req, _ := http.NewRequest(method, r.srv.URL+"/mcp", nil)
		req.Header.Set("Authorization", "Bearer "+at)
		if res, _ := r.do(req); res.StatusCode != http.StatusMethodNotAllowed || res.Header.Get("Allow") != "POST" {
			t.Errorf("%s: %d", method, res.StatusCode)
		}
	}
	r.arch.refuse(maskedKey)
	if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusUnauthorized {
		t.Errorf("a token whose key was revoked: %d", res.StatusCode)
	}
	if res, m := r.refresh(id, rt); res.StatusCode != http.StatusBadRequest || m["error"] != "invalid_grant" {
		t.Errorf("a refresh of a revoked key: %d %v", res.StatusCode, m)
	}

	id, c = r.codeFor(expiringKey)
	_, tok = r.exchange(id, c, verifier)
	if tok["expires_in"] != float64(600) {
		t.Errorf("a token of a key that expires in 10 minutes lives %v seconds", tok["expires_in"])
	}
	at = tok["access_token"].(string)
	r.now.add(mcpgate.AccessTTL + time.Minute)
	if res, _ := r.mcpPost(at, echoCall, nil); res.StatusCode != http.StatusUnauthorized || !strings.Contains(res.Header.Get("WWW-Authenticate"), "expired") {
		t.Errorf("an expired token: %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}
}
