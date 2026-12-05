// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// maxForm bounds the body of a registration, a token request and the
// approval form: each is a few hundred bytes.
const maxForm = 16 << 10

// maxRedirects bounds the redirect URIs one registration may name.
const maxRedirects = 10

// register answers dynamic client registration (RFC 7591 3): a client
// names its redirect URIs, each of which must be on the gateway's list, and
// is answered a client id that holds the registration, sealed, so nothing
// is kept. Every client is public: it authenticates at the token endpoint
// by PKCE alone, and the method answered is "none" whatever it asked for
// (RFC 7591 3.2.1 lets the server replace what it does not support).
func (g *Gateway) register(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the registration must be a JSON document, Content-Type application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxForm))
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the registration is longer than this server reads")
		return
	}
	var req struct {
		RedirectURIs  []string `json:"redirect_uris"`
		ClientName    string   `json:"client_name"`
		GrantTypes    []string `json:"grant_types"`
		ResponseTypes []string `json:"response_types"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the registration is not a JSON object of client metadata")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > maxRedirects {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", fmt.Sprintf("a client registers 1 to %d redirect URIs", maxRedirects))
		return
	}
	for _, u := range req.RedirectURIs {
		if !g.redirects[u] {
			g.log("refused a registration: redirect URI %q is not on the list (--redirect-uri)", clip(u))
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", fmt.Sprintf("the redirect URI %q is not one this gateway allows; its operator adds one with --redirect-uri", clip(u)))
			return
		}
	}
	for _, gt := range req.GrantTypes {
		if gt != "authorization_code" && gt != "refresh_token" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the grant types served are authorization_code and refresh_token")
			return
		}
	}
	for _, rt := range req.ResponseTypes {
		if rt != "code" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "the response type served is code")
			return
		}
	}
	name := clip(strings.TrimSpace(req.ClientName))
	if name == "" {
		name = "an unnamed client"
	}
	reg := registration{Name: name, Redirects: req.RedirectURIs, Issued: g.now().Unix()}
	id, err := g.seal(clientPrefix, kindClient, reg)
	if err != nil {
		oauthError(w, http.StatusInternalServerError, "server_error", "the client id could not be made")
		return
	}
	g.log("registered client %q (redirects to %s)", name, hosts(reg.Redirects))
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        reg.Issued,
		"client_name":                name,
		"redirect_uris":              reg.Redirects,
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	})
}

// client opens a client id.
func (g *Gateway) client(id string) (registration, bool) {
	var reg registration
	if len(id) > maxBearer || g.open(clientPrefix, kindClient, id, &reg) != nil {
		return registration{}, false
	}
	return reg, true
}

// token answers the token endpoint (RFC 6749 3.2): the exchange of a code
// (OAuth 2.1 4.1.3) and of a refresh token (OAuth 2.1 4.3). Its errors are
// RFC 6749 5.2's.
func (g *Gateway) token(w http.ResponseWriter, r *http.Request) {
	noStore(w)
	form, ok := readForm(w, r)
	if !ok {
		oauthError(w, http.StatusBadRequest, "invalid_request", "the request must be a form, Content-Type application/x-www-form-urlencoded, each parameter once")
		return
	}
	clientID := form.Get("client_id")
	if user, _, basic := r.BasicAuth(); basic && clientID == "" {
		clientID = user
	}
	if res := form.Get("resource"); res != "" && !g.resourceOK(res) {
		oauthError(w, http.StatusBadRequest, "invalid_target", "the resource is not this server's MCP endpoint")
		return
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		g.exchange(w, form, clientID)
	case "refresh_token":
		g.refresh(r.Context(), w, form, clientID, clientAddress(r))
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "the grant types served are authorization_code and refresh_token")
	}
}

// exchange turns a code into tokens, once: the client, the redirect URI and
// the PKCE verifier must be the ones the code was issued for.
func (g *Gateway) exchange(w http.ResponseWriter, form url.Values, clientID string) {
	c, verifier, redirect := form.Get("code"), form.Get("code_verifier"), form.Get("redirect_uri")
	if c == "" || verifier == "" || clientID == "" || redirect == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request", "a code exchange needs code, code_verifier, redirect_uri and client_id")
		return
	}
	now := g.now()
	rec := g.st.takeCode(c, now)
	switch {
	case rec == nil:
		g.log("refused a code exchange: the code is unknown or was used")
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is unknown, expired or already used")
		return
	case !now.Before(rec.expires):
		g.log("refused a code exchange: the code expired")
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is unknown, expired or already used")
		return
	case rec.clientID != clientID || rec.redirect != redirect:
		g.log("refused a code exchange: another client or redirect URI")
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was issued to another client or for another redirect URI")
		return
	case !verifierOK(verifier, rec.challenge):
		g.log("refused a code exchange: the PKCE verifier does not match")
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code_verifier does not match the code_challenge")
		return
	}
	_, refreshUntil, err := g.lifetimes(rec.keyExpires)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the key has expired")
		return
	}
	if err := g.st.startFamily(rec.family, rec.keyDigest, refreshUntil, now); err != nil {
		g.log("refused a code exchange: %s", err.Error())
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", err.Error())
		return
	}
	t, err := g.issue(clientDigest(clientID), rec.family, 1, rec.key, rec.keyExpires)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the key has expired")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// refresh turns a refresh token into new tokens, and rotates it: the token
// is good once, and presented again it revokes every token of its approval
// (OAuth 2.1 4.3.1). The key is asked of the archive again, so a key
// revoked since is refused here too.
func (g *Gateway) refresh(ctx context.Context, w http.ResponseWriter, form url.Values, clientID, addr string) {
	// Every client here is public, and a public client names itself on a
	// refresh (OAuth 2.1 4.3.1): without client_id a stolen refresh token
	// would be redeemed with nothing else to show, so it is refused before
	// the token is read or its rotation spent.
	if clientID == "" {
		oauthError(w, http.StatusBadRequest, "invalid_request", "a refresh needs refresh_token and client_id")
		return
	}
	gr, err := g.openGrant(kindRefresh, form.Get("refresh_token"))
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", err.Error())
		return
	}
	if clientDigest(clientID) != gr.Client {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token was issued to another client")
		return
	}
	if err := g.st.current(gr.Family, gr.Gen, g.now()); err != nil {
		if errors.Is(err, errReused) {
			g.log("refused a refresh: the refresh token was used before; its approval is revoked")
		}
		oauthError(w, http.StatusBadRequest, "invalid_grant", err.Error())
		return
	}
	rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	defer cancel()
	c, err := g.lookup(rctx, gr.Key, addr, true)
	var slow *errThrottled
	switch {
	case errors.As(err, &slow):
		g.log("refused a refresh: %s", slow.Error())
		w.Header().Set("Retry-After", strconv.Itoa(slow.seconds()))
		oauthError(w, http.StatusTooManyRequests, "temporarily_unavailable", slow.Error())
		return
	case errors.Is(err, ErrKeyRefused):
		g.log("refused a refresh: the archive refuses the key")
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the archive refuses the key this approval holds: it is unknown, expired, suspended or revoked")
		return
	case err != nil:
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "the archive did not answer; try again later")
		return
	case !c.Masked && !g.cfg.AllowUnmasked:
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the key this approval holds is not masked")
		return
	}
	_, refreshUntil, err := g.lifetimes(c.Expires)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the key has expired")
		return
	}
	gen, err := g.st.advance(gr.Family, gr.Gen, refreshUntil, g.now())
	switch {
	case errors.Is(err, errSave):
		g.log("refused a refresh: %s", err.Error())
		oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", err.Error())
		return
	case err != nil:
		oauthError(w, http.StatusBadRequest, "invalid_grant", err.Error())
		return
	}
	t, err := g.issue(gr.Client, gr.Family, gen, gr.Key, c.Expires)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the key has expired")
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// verifierOK checks a PKCE verifier against its S256 challenge (RFC 7636
// 4.6): 43 to 128 unreserved characters (RFC 7636 4.1) whose SHA-256, in
// base64url without padding, is the challenge.
func verifierOK(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 || !unreserved(verifier) {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	got := base64.RawURLEncoding.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(got), []byte(challenge)) == 1
}

// unreserved says whether s holds only RFC 3986 2.3's unreserved
// characters, the alphabet of a PKCE verifier.
func unreserved(s string) bool {
	for i := range len(s) {
		c := s[i]
		alnum := c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
		if !alnum && c != '-' && c != '.' && c != '_' && c != '~' {
			return false
		}
	}
	return true
}

// readForm reads a bounded form body, refusing another content type and a
// parameter given twice (RFC 6749 3.1, 3.2).
func readForm(w http.ResponseWriter, r *http.Request) (url.Values, bool) {
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/x-www-form-urlencoded" {
		return nil, false
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxForm))
	if err != nil {
		return nil, false
	}
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return nil, false
	}
	for _, v := range form {
		if len(v) != 1 {
			return nil, false
		}
	}
	return form, true
}

// oauthError answers an RFC 6749 5.2 error.
func oauthError(w http.ResponseWriter, status int, code, description string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": description})
}

// noStore marks an answer that holds a token or a client id as not to be
// cached (RFC 6749 5.1).
func noStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

// hosts names the hosts of redirect URIs, for a log line.
func hosts(uris []string) string {
	var out []string
	for _, u := range uris {
		if p, err := url.Parse(u); err == nil && !slices.Contains(out, p.Host) {
			out = append(out, p.Host)
		}
	}
	return strings.Join(out, ", ")
}
