// SPDX-License-Identifier: Apache-2.0

package mcpgate

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/mcp"
)

// maxBearer bounds the bearer value read: a key is under 100 bytes and an
// access token under 1 KiB.
const maxBearer = 4096

// resolveTimeout bounds asking the archive who a key is, below the ten
// seconds a provider gives an endpoint before it gives up.
const resolveTimeout = 8 * time.Second

// The JSON-RPC codes of a refusal made before a message is read.
const (
	codeInvalidRequest = -32600
	codeInternal       = -32603
)

// serveMCP answers the MCP endpoint (MCP 2026-07-28, "Streamable HTTP"): the
// Origin is checked first, as a defense against DNS rebinding, then the
// method (only POST: this server opens no stream, so GET and DELETE are 405,
// as the transport asks of a server without one), then the caller, then the
// body. The message itself is answered by the caller's server.
func (g *Gateway) serveMCP(w http.ResponseWriter, r *http.Request) {
	if o := r.Header.Get("Origin"); o != "" && !g.origins[normalOrigin(o)] {
		g.log("refused a request to /mcp from origin %q: not on the list (--allow-origin)", clip(o))
		rpcRefusal(w, http.StatusForbidden, codeInvalidRequest, "the Origin of this request is not one this gateway allows")
		return
	}
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		rpcRefusal(w, http.StatusMethodNotAllowed, codeInvalidRequest, "only POST is served: this server opens no event stream and keeps no session")
		return
	}
	caller, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		rpcRefusal(w, http.StatusUnsupportedMediaType, codeInvalidRequest, "the body must be one JSON-RPC message, Content-Type application/json")
		return
	}
	if a := r.Header.Get("Accept"); a != "" && !accepts(a, "application/json") {
		rpcRefusal(w, http.StatusNotAcceptable, codeInvalidRequest, "this server answers application/json; the Accept header must allow it")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(g.cfg.MaxBody)))
	if err != nil {
		var tooLong *http.MaxBytesError
		if errors.As(err, &tooLong) {
			rpcRefusal(w, http.StatusRequestEntityTooLarge, codeInvalidRequest, "the message is longer than this server reads")
			return
		}
		rpcRefusal(w, http.StatusBadRequest, codeInvalidRequest, "the body could not be read")
		return
	}
	// A host may send several requests at once; they wait their turn for
	// one of MaxInFlight slots, and only past MaxQueued is one refused, at
	// once, so a flood holds no more than MaxQueued requests.
	select {
	case g.queue <- struct{}{}:
	default:
		w.Header().Set("Retry-After", "1")
		rpcRefusal(w, http.StatusServiceUnavailable, codeInternal, "busy: too many requests are waiting or running; send this again when one has answered")
		return
	}
	defer func() { <-g.queue }()
	share, ok := g.enterShare(caller.KeyID)
	if !ok {
		w.Header().Set("Retry-After", "1")
		rpcRefusal(w, http.StatusServiceUnavailable, codeInternal, "busy: this key has too many requests waiting or running; send this again when one has answered")
		return
	}
	defer g.leaveShare(caller.KeyID, share)
	wait := time.NewTimer(g.cfg.Wait)
	defer wait.Stop()
	select {
	case share.run <- struct{}{}:
	case <-wait.C:
		w.Header().Set("Retry-After", "1")
		rpcRefusal(w, http.StatusServiceUnavailable, codeInternal, "busy: waited too long for this key's running requests to answer; send this again")
		return
	case <-r.Context().Done():
		return
	}
	defer func() { <-share.run }()
	select {
	case g.slots <- struct{}{}:
	case <-wait.C:
		w.Header().Set("Retry-After", "1")
		rpcRefusal(w, http.StatusServiceUnavailable, codeInternal, "busy: waited too long for a running request to answer; send this again")
		return
	case <-r.Context().Done():
		return
	}
	defer func() { <-g.slots }()
	ans := caller.Server.ServeHTTPMessage(r.Context(), mcp.HTTPRequest{
		Body:            body,
		ProtocolVersion: r.Header.Get("Mcp-Protocol-Version"),
		Method:          r.Header.Get("Mcp-Method"),
		Name:            r.Header.Get("Mcp-Name"),
	})
	if ans.Body == nil {
		w.WriteHeader(ans.Status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(ans.Status)
	_, _ = w.Write(ans.Body)
}

// authenticate finds who calls: the key the bearer token holds, or the key
// sent as the bearer value itself. A request without one, or with one that
// does not open, has expired or names a key the archive refuses, is
// answered 401 with the challenge that tells a client where to sign in (RFC
// 6750 3, RFC 9728 5.1); a key that is not masked, 403.
func (g *Gateway) authenticate(w http.ResponseWriter, r *http.Request) (Caller, bool) {
	scheme, bearer, found := strings.Cut(r.Header.Get("Authorization"), " ")
	bearer = strings.TrimSpace(bearer)
	if !found || !strings.EqualFold(scheme, "Bearer") || bearer == "" {
		g.challenge(w, http.StatusUnauthorized, "", "")
		return Caller{}, false
	}
	if len(bearer) > maxBearer {
		g.challenge(w, http.StatusUnauthorized, "invalid_token", "the token is longer than any this gateway issues")
		return Caller{}, false
	}
	key, via := bearer, "key"
	switch {
	case strings.HasPrefix(bearer, accessPrefix):
		gr, err := g.openGrant(kindAccess, bearer)
		if err != nil {
			g.log("refused a request to /mcp: %s", err.Error())
			g.challenge(w, http.StatusUnauthorized, "invalid_token", err.Error())
			return Caller{}, false
		}
		key, via = gr.Key, "token"
	case strings.HasPrefix(bearer, refreshPrefix), strings.HasPrefix(bearer, clientPrefix):
		g.challenge(w, http.StatusUnauthorized, "invalid_token", "this is not an access token")
		return Caller{}, false
	}
	ctx, cancel := context.WithTimeout(r.Context(), resolveTimeout)
	defer cancel()
	c, err := g.lookup(ctx, key, clientAddress(r), via == "token")
	var slow *errThrottled
	switch {
	case errors.As(err, &slow):
		g.log("refused a request to /mcp: %s", slow.Error())
		w.Header().Set("Retry-After", strconv.Itoa(slow.seconds()))
		rpcRefusal(w, http.StatusTooManyRequests, codeInternal, slow.Error())
		return Caller{}, false
	case errors.Is(err, ErrKeyRefused):
		g.log("refused a request to /mcp with a %s: %s", via, err.Error())
		g.challenge(w, http.StatusUnauthorized, "invalid_token", "the archive refuses this key: it is unknown, expired, suspended or revoked")
		return Caller{}, false
	case err != nil:
		g.log("a request to /mcp failed: the archive could not be asked who the key is")
		rpcRefusal(w, http.StatusBadGateway, codeInternal, "the archive did not answer; try again later")
		return Caller{}, false
	case !c.Masked && !g.cfg.AllowUnmasked:
		g.log("refused a request to /mcp: key %s is not masked", c.KeyID)
		g.challenge(w, http.StatusForbidden, "insufficient_scope", "this key is not masked; an assistant is served only with a masked key")
		return Caller{}, false
	}
	return c, true
}

// challenge answers a refusal of the caller with the Bearer challenge,
// which names the protected resource metadata (RFC 9728 5.1) and, for a
// token that was sent, the error (RFC 6750 3.1). The description is one of
// this package's fixed texts, never the caller's, so it needs no escaping.
func (g *Gateway) challenge(w http.ResponseWriter, status int, code, description string) {
	v := `Bearer resource_metadata="` + g.metadata + `"`
	if code != "" {
		v += `, error="` + code + `", error_description="` + description + `"`
	}
	w.Header().Set("WWW-Authenticate", v)
	body := map[string]string{"error": "invalid_token", "error_description": "this request needs a bearer token: a masked key of the archive, or a token from this gateway's sign-in"}
	if code != "" {
		body = map[string]string{"error": code, "error_description": description}
	}
	writeJSON(w, status, body)
}

// rpcRefusal answers a refusal made before a message was read: a JSON-RPC
// error with no id, which the transport allows in the body of such an
// answer.
func rpcRefusal(w http.ResponseWriter, status, code int, message string) {
	writeJSON(w, status, map[string]any{"jsonrpc": "2.0", "error": map[string]any{"code": code, "message": message}})
}

// accepts says whether an Accept header allows a media type (RFC 9110
// 12.5.1), by type, its family's wildcard or */*, ignoring q values other
// than zero.
func accepts(header, mediaType string) bool {
	family := mediaType[:strings.IndexByte(mediaType, '/')] + "/*"
	for _, part := range strings.Split(header, ",") {
		mt, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		if q := params["q"]; q == "0" || q == "0.0" || q == "0.00" || q == "0.000" {
			continue
		}
		if mt == mediaType || mt == family || mt == "*/*" {
			return true
		}
	}
	return false
}

// keyShare is one key's share of the requests: its running slots, and how
// many of its requests wait or run.
type keyShare struct {
	run    chan struct{}
	queued int
}

// enterShare counts a request of a key among its waiting ones, refusing it
// past the key's share; the share is made on its first request and
// dropped with its last, so the table holds only keys with requests.
func (g *Gateway) enterShare(keyID string) (*keyShare, bool) {
	g.sharesMu.Lock()
	defer g.sharesMu.Unlock()
	s := g.shares[keyID]
	if s == nil {
		s = &keyShare{run: make(chan struct{}, g.cfg.MaxInFlightPerKey)}
		g.shares[keyID] = s
	}
	if s.queued >= g.cfg.MaxQueuedPerKey {
		return nil, false
	}
	s.queued++
	return s, true
}

// leaveShare ends a request's count in its key's share.
func (g *Gateway) leaveShare(keyID string, s *keyShare) {
	g.sharesMu.Lock()
	defer g.sharesMu.Unlock()
	if s.queued--; s.queued == 0 && g.shares[keyID] == s {
		delete(g.shares, keyID)
	}
}
