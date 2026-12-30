// SPDX-License-Identifier: Apache-2.0

package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
)

// The audit entries the front step writes for a caller it authenticated
// whose request no handler took up. The contract has every request write
// one entry; each of these is failed, as a request that did not do what it
// asked.
const (
	// notServedReason is the reason of a request for a path nothing serves.
	notServedReason = "no handler serves this method"
	// notServedDetail is the detail key of that entry, with the value
	// "false".
	notServedDetail = "served"
	// uncheckedReason is the reason of a request for a served method that
	// was answered before its check: the RPC library refused its form (the
	// HTTP method, the content type, the compression, the timeout header,
	// the codec), so the check never ran and no handler did.
	uncheckedReason = "answered before the check: not a well-formed call of this method"
	// statusDetail is the detail key that records the HTTP status of that
	// answer: three digits, whatever the request sent.
	statusDetail = "http_status"
)

// The points of a request at which a test may stop it (Server.at), to
// show what each moment of a cancel leaves in the audit log.
const (
	// pointFront is the front step, before the credential is judged.
	pointFront = "front"
	// pointChecked is the request path, after the check allowed the
	// request and before its handler runs.
	pointChecked = "checked"
	// pointReceive is the handler's read of the request's message from
	// the wire, before it reads.
	pointReceive = "receive"
	// pointHandled is the request path, after the handler returned and
	// before the entry of a request that has none is written.
	pointHandled = "handled"
)

// at runs the server's test hook at point, if one is set; in a server
// that is serving, it is nil and at does nothing.
func (s *Server) at(ctx context.Context, point string) {
	if s.hook != nil {
		s.hook(ctx, point)
	}
}

// noSuchMethod and noSuchRoute are the answers to an authenticated caller
// who asks for something nothing serves: UNIMPLEMENTED in an RPC protocol,
// NOT_FOUND to a plain HTTP request (RFC 9110 15.5.5).
const (
	noSuchMethod = "no such method"
	noSuchRoute  = "no such route"
)

// identityKey is the context key of the credential the front step
// accepted for a request.
type identityKey struct{}

// identityFrom returns the credential the front step accepted for the
// request ctx belongs to.
func identityFrom(ctx context.Context) (access.Credential, bool) {
	c, ok := ctx.Value(identityKey{}).(access.Credential)
	return c, ok
}

// public reports whether r asks for one of the paths anyone may call
// without a key: the health service's Check and Watch, matched exactly
// (isPath). Nothing else is public.
func public(r *http.Request) bool {
	return isPath(r, HealthCheckProcedure) || isPath(r, HealthWatchProcedure)
}

// isPath reports whether r's path is exactly p, as sent: byte for byte, case
// included, with no percent-encoding (an empty raw path). It is the one
// match by which the server names a path as public or as the health check.
func isPath(r *http.Request, p string) bool {
	return r.URL.RawPath == "" && r.URL.Path == p
}

// front is the step every request takes before any route is chosen, inside
// the envelope. It decides who the caller is and nothing else:
//
//  1. A public path (public) goes straight to the router, unauthenticated,
//     as the health service has always been.
//  2. Otherwise the installation's networks and a blocked address are
//     judged. A keyless call (keylessOpen: asking for a key, or following
//     the request, while key requests are on) then goes to the router
//     without a key, with its own body bound, and its handler judges it
//     (serveKeyless). Any other request's credential is read from its
//     headers alone (a bearer key, else the local operator on the local
//     socket, else none) and Authenticate judges it, reading the key once.
//  3. A caller who is not authenticated is answered at once, by
//     writeWireError, with a refusal chosen by the request's protocol
//     family alone (wireOf): not by the path, the HTTP method, whether
//     anything serves the path, or the body, which is never read.
//  4. Only an authenticated caller, or a keyless call, reaches the router
//     (route), with the accepted credential in its context, which the
//     request path then uses.
//
// Each request writes exactly one audit entry, but for those deliberately
// not audited: a request to a public path (the health service), a request
// refused because the server is stopping (answered by the envelope before
// this step), and an allowed scrape of the metrics. The one entry is
// written by:
//
//   - Authenticate, for a caller who is not authenticated (refused), or
//     whose check could not finish (failed);
//   - notServed, for a path nothing serves (failed, served=false);
//   - the check, for a caller it refuses;
//   - the access package, for a keyless call its handler took up; or pass,
//     when such a call wrote none (keylessPass); or serveKeyless, when the
//     RPC library answered it before its handler ran;
//   - the handler, for a request the check allowed; or pass, when such a
//     request ends without one (its message could not be read or came too
//     late, the handler failed, panicked, was canceled or ran past its
//     deadline, or succeeded without recording);
//   - this step, when the request was answered and pass never took it up
//     (the RPC library refused the call's form before the check): failed,
//     with the HTTP status.
func (s *Server) front(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if public(r) {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		ctx := r.Context()
		id, _ := requestIDFrom(ctx)
		method, metric := s.nameOf(r)
		x := exchange{method: method, metric: metric}
		m, matched := s.matchPattern(r)
		// who is the caller once its credential is accepted, for the log line
		// of a refusal that follows; nobody until then.
		var who access.Credential
		refuse := func(err error) {
			ce := s.answer(err)
			writeWireError(w, wireOf(r), ce.Code(), ce.Message())
			if r.ProtoMajor == 1 {
				// The answer says Connection: close, and net/http reads what
				// is left of the body looking for its end before it closes:
				// long enough for the client to finish sending and read the
				// refusal, never as long as the read bound a body that never
				// ends would stretch it to.
				lingerAfterRefusal(ctx, w)
			}
			s.finish(ctx, x, &Call{RequestID: id, Method: method, Credential: who}, start, err)
		}
		// The local socket is judged by no network rule nor limit, so its
		// requests do not read the rules: the operator on the machine is
		// let in even when they cannot be read.
		var rules AccessRules
		if _, isLocal := localFrom(ctx); !isLocal {
			var ok bool
			if rules, ok = s.guard.current(ctx); !ok {
				// The installation's access settings were never read: the
				// master does not answer, and no request can be judged.
				refuse(errRulesUnread)
				return
			}
		}
		o := originOf(ctx, r, rules.TrustedProxies, rules.ForwardedHeader)
		ctx = context.WithValue(ctx, originKey{}, o)
		x.remote = o.remote
		local, isLocal := localFrom(ctx)
		facts := access.Request{Method: method, RemoteAddress: o.remote, RequestID: id, Local: o.local, ClientCert: o.clientCert}
		s.at(ctx, pointFront)
		// The installation's networks are judged before anything else, and
		// a blocked address before its key is read: neither costs the
		// master a read, but for a value of a key's form from a blocked
		// address, which is read as any key is.
		if rule := installationRefusal(rules, o); rule != "" {
			// Counted and slowed as a bad key is, so a refused network
			// cannot probe the server at full speed either.
			err := s.access.RecordRefusal(facts, "", rule, false, time.Time{})
			if s.failAddress(o, rules, facts) {
				s.guard.wait(ctx)
			}
			refuse(err)
			return
		}
		cred := s.credentialOf(r, local, isLocal)
		linkToken, shaped := "", false
		if matched {
			linkToken, shaped = m.linkToken(r)
		}
		if !o.local && o.addr.IsValid() {
			// A blocked address is often shared (a NAT, a proxy): a block
			// that refused every request from it would let anyone behind it
			// lock the others out with a stream of junk values. So a value
			// of a key's exact form is still checked, and a good key with
			// its grant is served; a refused one counts against the address
			// again below. So is a value of the exact form of a link's token
			// on a route that says it (PatternRoute.Shaped). Anything else is
			// refused here, on its characters alone, without a read of a
			// database.
			if blocked, _ := s.guard.addresses.blocked(addressKey(o.addr), s.guard.now()); blocked && !cred.KeyShaped() && !shaped {
				refuse(s.access.RecordRefusal(facts, "", access.RuleAddressBlocked, false, time.Time{}))
				return
			}
		}
		switch {
		case matched && shaped && m.route.Bearer != nil:
			m.values(r)
			c, err := m.route.Bearer(ctx, r.WithContext(ctx), linkToken)
			if err != nil {
				s.lookupFailed(ctx, facts, err)
				c = access.UnreadLink()
			}
			cred = c
		case matched && m.route.Token != nil:
			c, miss, err := s.tokenCredential(ctx, r, m)
			switch {
			case err != nil:
				s.lookupFailed(ctx, facts, err)
				if m.route.RetryLookup {
					// Audited and slowed as below, and answered as what it is.
					_, _ = s.access.Authenticate(ctx, access.UnreadLink(), facts)
					if s.failUnread(o, rules) {
						s.guard.wait(ctx)
					}
					refuse(err)
					return
				}
				c = access.UnreadLink()
			case miss:
				// Counted and slowed as a bad key is, and audited as the
				// refusal of a key that names nothing; the answer is 404
				// (RFC 9110 15.5.5), as for any link that names nothing.
				_, authErr := s.access.Authenticate(ctx, access.APIKey(malformedKey), facts)
				if s.failAddress(o, rules, facts) {
					s.guard.wait(ctx)
				}
				x.metric = m.route.Pattern
				writeWireError(w, wireOf(r), connect.CodeNotFound, "not found")
				s.finish(ctx, x, &Call{RequestID: id, Method: method}, start, authErr)
				return
			}
			cred = c
		}
		if k, ok := s.keylessOpen(ctx, r); ok {
			if compressedRequest(r) {
				// Answered as a call without a key, before any of its body is
				// read: the answer says nothing of the feature or a tenant,
				// and the call is counted and slowed as a bad key is.
				k.RecordKeyless(facts, reasonKeylessCompressed)
				if s.failAddress(o, rules, facts) {
					s.guard.wait(ctx)
				}
				refuse(errKeylessCompressed)
				return
			}
			s.serveKeyless(w, r.WithContext(ctx), next, k, facts, o, rules)
			return
		}
		accepted, err := s.access.Authenticate(ctx, cred, facts)
		if err != nil {
			slow := false
			switch {
			case cred.Unread():
				slow = s.failUnread(o, rules)
			case fault.KindOf(err) == fault.Unauthenticated:
				slow = s.failAddress(o, rules, facts)
			}
			if slow {
				s.guard.wait(ctx)
			}
			refuse(err)
			return
		}
		who = accepted
		if keyID := accepted.KeyID(); keyID != "" && !o.local {
			if blocked, _ := s.guard.keys.blocked(keyID, s.guard.now()); blocked {
				refuse(s.access.RecordRefusal(facts, keyID, access.RuleKeyBlocked, false, time.Time{}))
				return
			}
		}
		ctx = context.WithValue(ctx, identityKey{}, accepted)
		if m, ok := ctx.Value(pathMarkKey{}).(*pathMark); ok {
			m.caller.Store(&accepted)
		}
		defer func() {
			if m, ok := ctx.Value(pathMarkKey{}).(*pathMark); ok && m.audited.Load() {
				return
			}
			f := facts
			if sw, ok := w.(*statusWriter); ok {
				f.Details = map[string]string{statusDetail: strconv.Itoa(sw.Status())}
			}
			reason := uncheckedReason
			switch {
			case errors.Is(ctx.Err(), context.Canceled):
				// The caller went away before any check took the request
				// up: what was answered, if anything, is not its fault.
				reason = reasonCanceled
			case errors.Is(ctx.Err(), context.DeadlineExceeded):
				reason = reasonDeadline
			}
			s.access.RecordUnchecked(accepted, f, reason)
		}()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// lookupFailed writes to the operational log why a link's token could not be
// looked up, which neither the answer nor the audit entry says: whoever sent
// it has shown nothing yet, and a tenant's state is not theirs to learn.
func (s *Server) lookupFailed(ctx context.Context, facts access.Request, err error) {
	s.log.LogAttrs(ctx, slog.LevelWarn, "a link's token could not be looked up; the request is refused as one with a forged token",
		slog.String("request_id", facts.RequestID), slog.String("method", facts.Method),
		slog.String("kind", s.kindOf(err)), slog.String("error", err.Error()))
}

// KeylessBodyBytes bounds the message of a keyless call, both as sent and
// as decoded: a key request's fields (a holder of 256 bytes, a
// justification of 500, a hash of 32) fit in 4 KiB with room to spare, and a
// caller with no key gets no more of the server's memory for its message
// than that (OWASP API4:2023). The body is bounded as sent (serveKeyless);
// a compressed body, which could decode to many times its size, is never
// read (compressedRequest); and the RPC library reads no keyless message
// past this bound whatever its form (keylessReadBound). The read still ends
// at the body's read bound.
const KeylessBodyBytes = 4 << 10

// The request headers and the query parameter that name a request's
// compression, in each wire form the RPC library reads: the Connect
// protocol's unary (Content-Encoding, or the compression parameter of a GET)
// and streaming forms, and gRPC's and gRPC-Web's (Grpc-Encoding).
const (
	headerContentEncoding        = "Content-Encoding"
	headerConnectContentEncoding = "Connect-Content-Encoding"
	headerGRPCEncoding           = "Grpc-Encoding"
	queryCompression             = "compression"
	// identityEncoding is the one encoding that is no compression.
	identityEncoding = "identity"
)

// compressedRequest reports whether r names any compression of its body
// other than identity, in any of the forms the RPC library reads. A gzip
// body of 4 KiB decodes to some 4 MB, which the library would decode before
// any handler could judge the call; a keyless call with one is refused
// before its body is read.
func compressedRequest(r *http.Request) bool {
	for _, name := range []string{headerContentEncoding, headerConnectContentEncoding, headerGRPCEncoding} {
		for _, v := range r.Header.Values(name) {
			if v = strings.TrimSpace(v); v != "" && v != identityEncoding {
				return true
			}
		}
	}
	for _, v := range r.URL.Query()[queryCompression] {
		if v != "" && v != identityEncoding {
			return true
		}
	}
	return false
}

// reasonKeylessCompressed is the reason of the entry of a keyless call
// refused because it named a compression of its body.
const reasonKeylessCompressed = "a keyless call's body may not be compressed"

// errKeylessCompressed answers a keyless call that named a compression of
// its body: the answer any call without a key gets.
var errKeylessCompressed = fault.New(fault.Unauthenticated, access.MessageUnauthenticated)

// keylessFrontKey is the context key that marks a request the front step
// let through as a keyless call; its value is a *keylessFront.
type keylessFrontKey struct{}

// keylessOpen reports whether r is a keyless call to serve now: its path is
// exactly one of the keyless procedures, a handler serves it, and the
// access check serves key requests and says they are on. It returns the
// check as a KeylessChecker. A keyless procedure while key requests are off
// is judged as any request without a key is, so an installation without
// the feature answers nothing new.
func (s *Server) keylessOpen(ctx context.Context, r *http.Request) (KeylessChecker, bool) {
	if r.URL.RawPath != "" || !slices.Contains(keylessProcedures, r.URL.Path) {
		return nil, false
	}
	if _, served := s.procs[r.URL.Path]; !served {
		return nil, false
	}
	k, ok := s.access.(KeylessChecker)
	if !ok || !k.KeyRequestsOpen(ctx) {
		return nil, false
	}
	return k, true
}

// serveKeyless lets a keyless call through to the router without a key:
// its body bounded to KeylessBodyBytes, its read bound kept (it is never
// lifted, as a check lifts it, and its HTTP/1 connection is not kept), and
// the request marked so the request path runs it as one (keylessPass). The
// call's handler judges it through the access package and writes its one
// entry. A call the RPC library answered before the handler ran (its form
// refused) has its entry written here, failed with the HTTP status, and is
// counted against the address as a failed call.
func (s *Server) serveKeyless(w http.ResponseWriter, r *http.Request, next http.Handler, k KeylessChecker, facts access.Request, o origin, rules AccessRules) {
	front := &keylessFront{w: newKeylessWriter(w), wire: wireOf(r), http1: r.ProtoMajor == 1}
	ctx := context.WithValue(r.Context(), keylessFrontKey{}, front)
	r.Body = http.MaxBytesReader(w, r.Body, KeylessBodyBytes)
	defer func() {
		if m, ok := ctx.Value(pathMarkKey{}).(*pathMark); ok && m.audited.Load() {
			return
		}
		f := facts
		if sw, ok := w.(*statusWriter); ok {
			f.Details = map[string]string{statusDetail: strconv.Itoa(sw.Status())}
		}
		reason := uncheckedReason
		switch {
		case errors.Is(ctx.Err(), context.Canceled):
			reason = reasonCanceled
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			reason = reasonDeadline
		}
		k.RecordKeyless(f, reason)
		if reason == uncheckedReason {
			// The answer is already written, so the call is counted and not
			// held.
			s.failAddress(o, rules, facts)
		}
	}()
	next.ServeHTTP(front.w, r.WithContext(ctx))
}

// errRulesUnread answers a request when the installation's access settings
// have never been read: the master does not answer, so no request can be
// judged by them, and none is let through unjudged.
var errRulesUnread = fault.New(fault.Unavailable, "the master database does not answer")

// credentialOf reads the credential of r: a download link from its query
// when r is for a route that takes links (PatternRoute.Links), names
// LinkParam and carries no Authorization header; otherwise credentialFrom.
// The query is read one way only, as the route's handler reads it: split
// on "&", and a parameter is the link when its key is LinkParam exactly as
// sent. A key that only decodes to LinkParam ("%6Cink"), LinkParam named
// more than once, or a request that carries both a link and an
// Authorization header, is a malformed key: which of two credentials to
// believe is not the server's to guess.
func (s *Server) credentialOf(r *http.Request, local localPeer, isLocal bool) access.Credential {
	m, ok := s.matchPattern(r)
	if !ok || !m.route.Links {
		return credentialFrom(r.Header, local, isLocal)
	}
	tokens, bad := linkTokens(r.URL.RawQuery)
	switch {
	case !bad && len(tokens) == 0:
		return credentialFrom(r.Header, local, isLocal)
	case bad || len(tokens) != 1 || len(r.Header["Authorization"]) != 0:
		return access.APIKey(malformedKey)
	default:
		return access.LinkToken(tokens[0])
	}
}

// linkTokens returns the values of the parameters of raw whose key is
// LinkParam as sent, and bad when another key decodes to LinkParam. A key
// that does not decode is left to the route's handler, which refuses it.
func linkTokens(raw string) (tokens []string, bad bool) {
	if raw == "" {
		return nil, false
	}
	for part := range strings.SplitSeq(raw, "&") {
		k, v, _ := strings.Cut(part, "=")
		if k == LinkParam {
			tokens = append(tokens, v)
			continue
		}
		if !strings.Contains(k, "%") && !strings.Contains(k, "+") {
			continue
		}
		if dk, err := url.QueryUnescape(k); err == nil && dk == LinkParam {
			return nil, true
		}
	}
	return tokens, false
}

// credentialFrom reads the credential of a request from its headers and
// the connection it came on. More than one Authorization header is a
// malformed key: the field holds one credential (RFC 9110 11.6.2), and
// which of several to believe is not the server's to guess.
func credentialFrom(h http.Header, local localPeer, isLocal bool) access.Credential {
	switch v := h["Authorization"]; len(v) {
	case 0:
		return credential("", local, isLocal)
	case 1:
		return credential(v[0], local, isLocal)
	default:
		return access.APIKey(malformedKey)
	}
}

// nameOf returns the name a request is audited and logged under, and its
// metric label. A served procedure or a plain route, asked for exactly, is
// named by itself; any other path by methodName (the path when it has the
// shape of a procedure, else one fixed name) and counted under "unknown",
// so a caller cannot write what it likes into the log or make metric series
// without bound. A path with percent-encoding is never exact: it is asked
// for under a name the server does not serve.
func (s *Server) nameOf(r *http.Request) (method, metric string) {
	if m, ok := s.matchPattern(r); ok {
		// A pattern route is named by its pattern whatever its path holds:
		// the path holds the tenant's labels and ids, which no log keeps.
		return m.route.Pattern, m.route.Pattern
	}
	if r.URL.RawPath != "" {
		return unnamedMethod, unknownMetric
	}
	p := r.URL.Path
	if _, ok := s.procs[p]; ok {
		return p, p
	}
	if pattern, ok := s.plain[p]; ok {
		return pattern, pattern
	}
	// A path under a pattern route's first segment that no route served (a
	// part or a tenant missing) may hold that route's token or a tenant's
	// label in what looks like a method's name: it is never kept as one.
	if head, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/"); s.patternHeads[head] {
		return unnamedMethod, unknownMetric
	}
	return methodName(p), unknownMetric
}

// unknownMetric is the metric label of every request for a path nothing
// serves.
const unknownMetric = "unknown"

// route is the router, which only a request front let through reaches:
// one whose caller is authenticated, or one for a public path. It
// dispatches a served procedure to its handler from the one checked
// connect.Server, and a plain route's path to the mux, which holds the
// route's HTTP method, by exact match only; a path with the shape and the
// method of a pattern route to servePattern, which checks the route's
// requirement before it reads the rest of the path; anything else, a path
// with any percent-encoding, a double slash, a trailing slash or a
// different case included, is answered by notServed and reaches no
// handler.
func (s *Server) route(w http.ResponseWriter, r *http.Request) {
	if r.URL.RawPath == "" {
		if h, ok := s.procs[r.URL.Path]; ok {
			h.ServeHTTP(w, r)
			return
		}
		if _, ok := s.plain[r.URL.Path]; ok {
			s.mux.ServeHTTP(w, r)
			return
		}
	}
	if m, ok := s.matchPattern(r); ok {
		s.servePattern(w, r, m)
		return
	}
	s.notServed(w, r)
}

// notServed answers an authenticated caller who asked for something nothing
// serves, over any HTTP version: UNIMPLEMENTED in its RPC protocol, NOT_FOUND
// to a plain HTTP request; and writes the request's one audit entry, failed,
// with the detail served=false, in the installation's log. The request is
// logged and counted as one request path's would be, under the label
// "unknown".
func (s *Server) notServed(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	ctx := r.Context()
	id, _ := requestIDFrom(ctx)
	method, _ := s.nameOf(r)
	x := exchange{method: method, metric: unknownMetric, remote: remoteOf(ctx, r.RemoteAddr)}
	p := wireOf(r)
	ce := connect.NewError(connect.CodeUnimplemented, noSuchMethod)
	if !p.rpc() {
		ce = connect.NewError(connect.CodeNotFound, noSuchRoute)
	}
	cred, ok := identityFrom(ctx)
	if ok {
		s.access.RecordUnchecked(cred, access.Request{
			Method: method, RemoteAddress: x.remote, RequestID: id,
			Details: map[string]string{notServedDetail: "false"},
		}, notServedReason)
		// The caller was authenticated; as for an allowed request, its
		// connection may be kept.
		markAuthenticated(ctx)
	}
	markAudited(ctx)
	writeWireError(w, p, ce.Code(), ce.Message())
	s.finish(ctx, x, &Call{RequestID: id, Method: method, Credential: cred}, start, ce)
}

// plainPattern checks a plain route's pattern and returns its path: an
// exact path, with or without an HTTP method before it, and no wildcard, no
// trailing slash (a subtree), no host, nothing a client could write in more
// than one way. The router matches a path exactly, so a pattern that is not
// one path could never be reached as written.
func plainPattern(pattern string) (string, bool) {
	p := pattern
	if m, rest, ok := strings.Cut(pattern, " "); ok {
		if m == "" || strings.ContainsAny(m, "/{}") {
			return "", false
		}
		p = rest
	}
	if len(p) < 2 || p[0] != '/' || p[len(p)-1] == '/' || strings.ContainsAny(p, "{}%? \t") || strings.Contains(p, "//") ||
		strings.Contains(p, "/./") || strings.Contains(p, "/../") || strings.HasSuffix(p, "/.") || strings.HasSuffix(p, "/..") {
		return "", false
	}
	return p, true
}

// tokenCredential reads the credential of a request for a route that
// carries its secret in its path (PatternRoute.Token). A request that also
// presents an Authorization header or a LinkParam, or whose path values are
// malformed, gets a malformed key, which Authenticate refuses. On a route
// that knows its token's form (PatternRoute.Shaped) a malformed value beside
// the token does not: the token is judged first, and a good one's holder is
// told the path names nothing (servePattern), so a viewer that asks for a
// path with a trailing slash is not counted as a bad key. miss is true for a
// token that names nothing.
func (s *Server) tokenCredential(ctx context.Context, r *http.Request, m patternMatch) (cred access.Credential, miss bool, err error) {
	if clean := m.values(r); (!clean && m.route.Shaped == nil) || len(r.Header["Authorization"]) != 0 {
		return access.APIKey(malformedKey), false, nil
	}
	if tokens, bad := linkTokens(r.URL.RawQuery); bad || len(tokens) != 0 {
		return access.APIKey(malformedKey), false, nil
	}
	cred, found, err := m.route.Token(ctx, r.WithContext(ctx))
	if err != nil {
		return access.Credential{}, false, err
	}
	return cred, !found, nil
}

// linkToken returns the token r presents that has the exact form of the
// route's (PatternRoute.Shaped): the one bearer token of its header on a
// Bearer route, the path's {token} on a Token one. Nothing is decoded and no
// database read.
func (m patternMatch) linkToken(r *http.Request) (string, bool) {
	if m.route.Shaped == nil {
		return "", false
	}
	token := ""
	if m.route.Bearer != nil {
		h := r.Header["Authorization"]
		if len(h) != 1 {
			return "", false
		}
		token, _ = bearerOf(h[0])
	} else {
		for i, p := range m.route.segs {
			if p.name == tokenWildcard {
				token = m.segs[i]
			}
		}
	}
	if token == "" || !m.route.Shaped(token) {
		return "", false
	}
	return token, true
}
