// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// authRequest is an authorization request (OAuth 2.1 4.1.1), checked.
type authRequest struct {
	clientID, redirect, state, challenge, resource string
	reg                                            registration
}

// authError is a refusal of an authorization request. One that may be sent
// back to the client (redirect) names an RFC 6749 4.1.2.1 code; one that may
// not, because the client or its redirect URI is not known good, is shown
// on the page and never redirected, so the gateway is no open redirector
// (OAuth 2.1 7.12).
type authError struct {
	redirect    bool
	code, about string
}

// Bounds of the parameters of an authorization request.
const (
	maxState    = 1024
	maxRedirect = 2048
)

// parseAuth reads and checks an authorization request's parameters, each
// at most once.
func (g *Gateway) parseAuth(v url.Values) (authRequest, *authError) {
	for name, vals := range v {
		if len(vals) != 1 {
			return authRequest{}, &authError{about: "the parameter " + clip(name) + " is given more than once"}
		}
	}
	a := authRequest{clientID: v.Get("client_id"), redirect: v.Get("redirect_uri"), state: v.Get("state"), challenge: v.Get("code_challenge"), resource: v.Get("resource")}
	reg, ok := g.client(a.clientID)
	if !ok {
		return a, &authError{about: "the client is not registered with this gateway, or registered before its secret changed; connect the assistant again"}
	}
	a.reg = reg
	known := false
	for _, r := range reg.Redirects {
		known = known || r == a.redirect
	}
	if len(a.redirect) > maxRedirect || !known || !g.redirects[a.redirect] {
		return a, &authError{about: "the redirect URI is not one this client registered, or is no longer on this gateway's list"}
	}
	switch {
	case v.Get("response_type") != "code":
		return a, &authError{redirect: true, code: "unsupported_response_type", about: "the response type served is code"}
	case a.state == "" || len(a.state) > maxState:
		return a, &authError{redirect: true, code: "invalid_request", about: "state is required, at most 1024 characters"}
	case a.challenge == "":
		return a, &authError{redirect: true, code: "invalid_request", about: "PKCE is required: send code_challenge with code_challenge_method S256"}
	case v.Get("code_challenge_method") != "S256":
		// RFC 7636 4.3: a missing method means plain, which sends the
		// verifier itself through the browser.
		return a, &authError{redirect: true, code: "invalid_request", about: "code_challenge_method must be S256; plain is refused"}
	case len(a.challenge) != 43 || !unreserved(a.challenge):
		return a, &authError{redirect: true, code: "invalid_request", about: "code_challenge must be a SHA-256 in base64url, 43 characters"}
	case a.resource != "" && !g.resourceOK(a.resource):
		return a, &authError{redirect: true, code: "invalid_target", about: "the resource is not this server's MCP endpoint"}
	}
	return a, nil
}

// authorize shows the approval page for a request, or refuses it.
func (g *Gateway) authorize(w http.ResponseWriter, r *http.Request) {
	a, aerr := g.parseAuth(r.URL.Query())
	if aerr != nil {
		g.refuseAuth(w, r, a, aerr)
		return
	}
	cookie := g.csrfCookie(w, r)
	g.page(w, http.StatusOK, a, cookie, "")
}

// approve answers the approval form: a person's denial is sent back to the
// client; a key is checked with the archive and, when it is one the gateway
// serves, a code is issued and the browser sent back with it.
func (g *Gateway) approve(w http.ResponseWriter, r *http.Request) {
	form, ok := readForm(w, r)
	if !ok {
		g.errorPage(w, http.StatusBadRequest, "the form could not be read; open the assistant's sign-in again")
		return
	}
	key, csrf, action := form.Get("key"), form.Get("csrf"), form.Get("action")
	form.Del("key")
	form.Del("csrf")
	form.Del("action")
	a, aerr := g.parseAuth(form)
	if aerr != nil {
		g.refuseAuth(w, r, a, aerr)
		return
	}
	c, err := r.Cookie(g.cookieName())
	if err != nil || !hmac.Equal([]byte(csrf), []byte(g.csrfToken(c.Value, a))) {
		g.log("refused an approval: the form's CSRF token does not match its cookie")
		g.errorPage(w, http.StatusForbidden, "this form was not sent from the page this gateway showed; open the assistant's sign-in again")
		return
	}
	if action == "deny" {
		g.log("a person denied client %q", a.reg.Name)
		g.sendBack(w, r, a, url.Values{"error": {"access_denied"}, "error_description": {"the person denied access"}})
		return
	}
	key = strings.TrimSpace(key)
	if key == "" || len(key) > maxBearer || !printable(key) {
		g.page(w, http.StatusBadRequest, a, c.Value, "Paste a key of the archive: one line, as \"nopacs key create\" showed it.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), resolveTimeout)
	defer cancel()
	caller, err := g.lookup(ctx, key, clientAddress(r), false)
	var slow *errThrottled
	switch {
	case errors.As(err, &slow):
		g.log("refused an approval for client %q: %s", a.reg.Name, slow.Error())
		w.Header().Set("Retry-After", strconv.Itoa(slow.seconds()))
		g.page(w, http.StatusTooManyRequests, a, c.Value, fmt.Sprintf("Too many keys were refused here lately, so this one was not checked. Try again in %d seconds.", slow.seconds()))
		return
	case errors.Is(err, ErrKeyRefused):
		g.log("refused an approval for client %q: %s", a.reg.Name, err.Error())
		g.page(w, http.StatusBadRequest, a, c.Value, "The archive does not accept this key: it is unknown, expired, suspended or revoked.")
		return
	case err != nil:
		g.page(w, http.StatusBadGateway, a, c.Value, "The archive did not answer, so the key could not be checked. Try again in a moment.")
		return
	case !caller.Masked && !g.cfg.AllowUnmasked:
		g.log("refused an approval for client %q: key %s is not masked", a.reg.Name, caller.KeyID)
		g.page(w, http.StatusBadRequest, a, c.Value, "This key is not masked, so it can read original patient values, and the assistant's provider is an outside service. "+
			"Make a masked key (nopacs key create --masked --holder NAME), grant it what the assistant needs, and paste that key here.")
		return
	}
	issued := randomID() + randomID()
	rec := &code{clientID: a.clientID, redirect: a.redirect, challenge: a.challenge, family: randomID(), key: key, keyDigest: keyDigest(key), keyExpires: caller.Expires, expires: g.now().Add(CodeTTL)}
	if !g.st.roomForFamily(g.now()) {
		g.log("refused an approval for client %q: the table of approvals is full", a.reg.Name)
		g.page(w, http.StatusServiceUnavailable, a, c.Value, "This gateway holds as many approvals as it can. Try again later, or ask its operator.")
		return
	}
	if err := g.st.addCode(issued, rec, g.now()); err != nil {
		g.page(w, http.StatusServiceUnavailable, a, c.Value, "Too many approvals of this key, or of everyone, wait to be completed. Try again in a minute.")
		return
	}
	g.log("approved client %q with key %s (redirects to %s)", a.reg.Name, caller.KeyID, hosts([]string{a.redirect}))
	g.sendBack(w, r, a, url.Values{"code": {issued}})
}

// refuseAuth answers a refused authorization request: on the page, or sent
// back to a client whose redirect URI is known good.
func (g *Gateway) refuseAuth(w http.ResponseWriter, r *http.Request, a authRequest, e *authError) {
	g.log("refused an authorization request: %s", e.about)
	if !e.redirect {
		g.errorPage(w, http.StatusBadRequest, e.about)
		return
	}
	g.sendBack(w, r, a, url.Values{"error": {e.code}, "error_description": {e.about}})
}

// sendBack sends the browser to the client's redirect URI with the answer,
// the state and the issuer (RFC 9207 2), with 303 so a form's POST becomes a
// GET.
func (g *Gateway) sendBack(w http.ResponseWriter, r *http.Request, a authRequest, answer url.Values) {
	u, err := url.Parse(a.redirect)
	if err != nil {
		g.errorPage(w, http.StatusBadRequest, "the redirect URI cannot be read")
		return
	}
	q := u.Query()
	for k, v := range answer {
		q[k] = v
	}
	if a.state != "" {
		q.Set("state", a.state)
	}
	q.Set("iss", g.base)
	u.RawQuery = q.Encode()
	noStore(w)
	http.Redirect(w, r, u.String(), http.StatusSeeOther)
}

// cookieName is the CSRF cookie's name: with the __Host- prefix over https,
// which binds it to this host and path / and requires Secure (RFC 6265bis
// 4.1.3.2).
func (g *Gateway) cookieName() string {
	if g.secure {
		return "__Host-nopacs-mcp-csrf"
	}
	return "nopacs-mcp-csrf"
}

// csrfCookie returns the browser's CSRF cookie value, setting a new one when
// it has none, so two pages open at once both work.
func (g *Gateway) csrfCookie(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(g.cookieName()); err == nil && len(c.Value) == 43 && unreserved(c.Value) {
		return c.Value
	}
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails (Go 1.24)
	v := base64.RawURLEncoding.EncodeToString(b)
	// Secure is set whenever the gateway serves https; it is left out only
	// for a loopback gateway without TLS, where a browser would drop a
	// Secure cookie and the form could never be sent.
	http.SetCookie(w, &http.Cookie{Name: g.cookieName(), Value: v, Path: "/", HttpOnly: true, Secure: g.secure, SameSite: http.SameSiteStrictMode, MaxAge: 3600}) //nolint:gosec // G124: Secure follows the scheme, as above.
	return v
}

// csrfToken is the form's CSRF token: an HMAC, under a key of this process,
// of the cookie and of the request the page shows, so a form posted from
// elsewhere (no cookie) or for another request is refused.
func (g *Gateway) csrfToken(cookie string, a authRequest) string {
	m := hmac.New(sha256.New, g.csrfKey)
	for _, part := range []string{cookie, a.clientID, a.redirect, a.state, a.challenge, a.resource} {
		_, _ = m.Write([]byte(part))
		_, _ = m.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// printable says whether s is one line of visible ASCII, the shape of a key.
func printable(s string) bool {
	for i := range len(s) {
		if s[i] <= ' ' || s[i] > '~' {
			return false
		}
	}
	return true
}
