// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/server"
)

// tokenPattern is the stand-in of a route whose path carries its own secret.
const tokenPattern = "GET /packages/{tenant}/{token}/{part}" //nolint:gosec // G101: the pattern of a route, not a credential.

// TestTokenRouteTakesNoKeyAndActsForTheKeyTheTokenNames guards a route that
// carries its credential in its path (PatternRoute.Token): a request with
// the token and nothing else reaches the handler as the key the token names,
// whose grant is judged at that request; a token that names nothing is 404,
// counted as a bad key and audited as refused; a request that also presents
// an Authorization header or a link parameter is refused as a malformed key
// and never reaches the token's lookup; a key that lost its grant, or was
// revoked, ends the token's use at its next request; and neither the log nor
// any audit entry ever holds the token.
func TestTokenRouteTakesNoKeyAndActsForTheKeyTheTokenNames(t *testing.T) {
	const good, grantless, bad = "GOODTOKENGOODTOKENGOODTOKENGOODTOKENGOODTOKEN", "NOGRANTTOKENNOGRANTTOKENNOGRANTTOKENNOGRANT", "UNKNOWNTOKENUNKNOWNTOKENUNKNOWNTOKENUNKNOWN"
	var ran, looked atomic.Int64
	var e *env
	owners := map[string]string{}
	routes := []server.PatternRoute{{
		Pattern: tokenPattern,
		Need: func(r *http.Request) (access.Requirement, access.Request) {
			return access.OnTenant(r.PathValue("tenant"), master.RoleReader), access.Request{Details: map[string]string{"part": r.PathValue("part")}}
		},
		Handler: func(_ context.Context, w http.ResponseWriter, _ *http.Request) error {
			ran.Add(1)
			w.WriteHeader(http.StatusOK)
			return nil
		},
		Token: func(_ context.Context, r *http.Request) (access.Credential, bool, error) {
			looked.Add(1)
			owner, ok := owners[r.PathValue("token")]
			if !ok {
				return access.Credential{}, false, nil
			}
			return access.ForKey(owner), true, nil
		},
	}}
	e = newEnv(t, options{patterns: routes, level: slog.LevelDebug})
	e.makeTenants("lab")
	idOf := func(key string) string {
		id, _, err := secret.ParseAPIKey(key)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	reader := e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	noGrant := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	owners[good], owners[grantless] = idOf(reader), idOf(noGrant)
	hc := e.tlsClient(false)
	path := func(tok string) string { return "/packages/lab/" + tok + "/1" }

	for _, c := range []struct {
		name, path, auth string
		want             int
		runs             int64
	}{
		{"the token alone", path(good), "", http.StatusOK, 1},
		{"HEAD with the token alone", path(good), "", http.StatusOK, 1},
		{"a token that names nothing", path(bad), "", http.StatusNotFound, 0},
		{"a key that holds no grant", path(grantless), "", http.StatusForbidden, 0},
		{"the token and a key", path(good), "Bearer " + reader, http.StatusUnauthorized, 0},
		{"the token and a link parameter", path(good) + "?link=x", "", http.StatusUnauthorized, 0},
		{"the token and an encoded link parameter", path(good) + "?%6Cink=x", "", http.StatusUnauthorized, 0},
		{"a tenant that is not one", "/packages/Lab%201/" + good + "/1", "", http.StatusUnauthorized, 0},
	} {
		before, lookedBefore := ran.Load(), looked.Load()
		method := "GET"
		if strings.HasPrefix(c.name, "HEAD") {
			method = "HEAD"
		}
		status, _, h := rawGet(t, hc, e.netURL, method, c.path, c.auth)
		if status != c.want || ran.Load()-before != c.runs {
			t.Errorf("%s: %d, handler ran %d times; want %d and %d", c.name, status, ran.Load()-before, c.want, c.runs)
		}
		if h.Get(server.RequestIDHeader) == "" {
			t.Errorf("%s: no request id", c.name)
		}
		if strings.Contains(c.name, "and a") && looked.Load() != lookedBefore {
			t.Errorf("%s: the token was looked up though the request carried a second credential", c.name)
		}
	}

	// The key that made the token is revoked: the next request is refused.
	if _, err := e.master.RevokeKey(e.ctx, idOf(reader), time.Now(), master.AuditEntry{ID: randid.ID(), Time: time.Now(), Method: "test", Outcome: master.OutcomeDone}, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if status, _, _ := rawGet(t, hc, e.netURL, "GET", path(good), ""); status != http.StatusUnauthorized {
		t.Errorf("after the key is revoked: %d", status)
	}

	if err := e.access.FlushAudit(e.ctx); err != nil {
		t.Fatal(err)
	}
	entries, _, err := e.master.ListAudit(e.ctx, master.AuditFilter{}, master.Page{Limit: master.MaxPageLimit})
	if err != nil {
		t.Fatal(err)
	}
	var underPattern int
	for _, en := range entries {
		if en.Method == tokenPattern {
			underPattern++
		}
		for _, tok := range []string{good, grantless, bad} {
			if strings.Contains(en.Method+en.Object+en.Reason+en.RemoteAddress+en.RequestID, tok) || strings.Contains(strings.Join(mapValues(en.Details), " "), tok) {
				t.Errorf("an audit entry holds a token: %+v", en)
			}
		}
	}
	if underPattern == 0 {
		t.Error("no audit entry names the route's pattern")
	}
	logs := e.log.String()
	for _, tok := range []string{good, grantless, bad} {
		if strings.Contains(logs, tok) {
			t.Errorf("the log holds the token %s", tok)
		}
	}
}

// TestALinkNeverBlocksItsKey guards the key a link acts for: once the key has
// lost its grant, a holder who goes on asking is counted as an address, and
// never as the key, whose own holder goes on using it for what it may still
// do.
func TestALinkNeverBlocksItsKey(t *testing.T) {
	var owner string
	e := newEnv(t, options{
		patterns: []server.PatternRoute{{
			Pattern: tokenPattern,
			Need: func(r *http.Request) (access.Requirement, access.Request) {
				return access.OnTenant(r.PathValue("tenant"), master.RoleReader), access.Request{}
			},
			Handler: func(context.Context, http.ResponseWriter, *http.Request) error { return nil },
			Token: func(context.Context, *http.Request) (access.Credential, bool, error) {
				return access.ForKey(owner), true, nil
			},
			Shaped: func(string) bool { return true },
		}},
		accessRules: rulesOf(func(r *server.AccessRules) {
			r.FailureLimit, r.FailureWindow, r.BlockTime = 2, time.Minute, time.Hour
		}),
		beforeRun: func(s *server.Server) { s.SetGuardClock(time.Now, 0) },
	})
	e.makeTenants("lab")
	key := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	owner, _, _ = secret.ParseAPIKey(key)
	c := e.tlsClient(false)
	for range 10 {
		if status, _, _ := rawGet(t, c, e.netURL, "GET", "/packages/lab/TOKEN/1", ""); status != http.StatusForbidden {
			t.Fatalf("a link whose key has no grant: %d, want 403", status)
		}
	}
	if got := e.post(c, whoAmIPath, key, nil); got != http.StatusOK {
		t.Errorf("the key itself after them: %d, want 200", got)
	}
	if n := len(withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked))); n == 0 {
		t.Error("the address was not counted, so a holder goes on without a bound")
	}
}

// mapValues returns the values of m.
func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// TestAMalformedPathUnderARouteNamesNoTokenInTheMethod guards the method a
// request is audited and logged under: a path under a pattern route's first
// segment that no route serves (the tenant and part missing, so the token
// sits where a method's name would) is recorded as no method at all, never
// with the token in it.
func TestAMalformedPathUnderARouteNamesNoTokenInTheMethod(t *testing.T) {
	const tok = "TOKENSHAPEDTOKENSHAPEDTOKENSHAPEDTOKENSHAP"
	e := newEnv(t, options{patterns: []server.PatternRoute{{
		Pattern: tokenPattern,
		Need: func(r *http.Request) (access.Requirement, access.Request) {
			return access.OnTenant(r.PathValue("tenant"), master.RoleReader), access.Request{}
		},
		Handler: func(_ context.Context, _ http.ResponseWriter, _ *http.Request) error { return nil },
		Token: func(context.Context, *http.Request) (access.Credential, bool, error) {
			return access.Credential{}, false, nil
		},
	}}, level: slog.LevelDebug})
	e.makeTenants("lab")
	reader := e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	hc := e.tlsClient(false)
	for _, auth := range []string{"", "Bearer " + reader} {
		rawGet(t, hc, e.netURL, "GET", "/packages/"+tok, auth)
	}
	if err := e.access.FlushAudit(e.ctx); err != nil {
		t.Fatal(err)
	}
	entries, _, err := e.master.ListAudit(e.ctx, master.AuditFilter{}, master.Page{Limit: master.MaxPageLimit})
	if err != nil {
		t.Fatal(err)
	}
	var seen int
	for _, en := range entries {
		if strings.Contains(en.Method, "packages") || strings.Contains(en.Method, tok) || strings.Contains(fmtEntry(en), tok) {
			t.Errorf("an audit entry names the path: %+v", en)
		}
		if en.Method == "/" {
			seen++
		}
	}
	if seen == 0 {
		t.Error("no audit entry was written for the requests, so the check proves nothing")
	}
	if strings.Contains(e.log.String(), tok) {
		t.Error("the log holds the token-shaped path")
	}
}

// fmtEntry is an audit entry as text, for a search of every field.
func fmtEntry(en master.AuditEntry) string {
	return en.Method + " " + en.Object + " " + en.Reason + " " + en.RemoteAddress + " " + en.RequestID + " " + strings.Join(mapValues(en.Details), " ")
}

// TestAnErrorAnswerAHandlerWritesIsLoggedWithItsStatus guards the request log
// of a route whose handler answers an error itself and returns none (a link
// whose package was revoked answers 410): the line's code is the status
// written, never "ok", as the audit entry already says failed.
func TestAnErrorAnswerAHandlerWritesIsLoggedWithItsStatus(t *testing.T) {
	const tok = "GOODTOKENGOODTOKENGOODTOKENGOODTOKENGOODTOKEN"
	var owner string
	e := newEnv(t, options{patterns: []server.PatternRoute{{
		Pattern: tokenPattern,
		Need: func(r *http.Request) (access.Requirement, access.Request) {
			return access.OnTenant(r.PathValue("tenant"), master.RoleReader), access.Request{}
		},
		Handler: func(_ context.Context, w http.ResponseWriter, r *http.Request) error {
			status := http.StatusGone
			if r.PathValue("part") == "2" {
				status = http.StatusServiceUnavailable
			}
			w.WriteHeader(status)
			_, _ = w.Write([]byte("this link was revoked\n"))
			return nil
		},
		Token: func(context.Context, *http.Request) (access.Credential, bool, error) {
			return access.ForKey(owner), true, nil
		},
	}}, level: slog.LevelDebug})
	e.makeTenants("lab")
	reader := e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	owner, _, _ = secret.ParseAPIKey(reader)
	hc := e.tlsClient(false)
	for part, want := range map[string]int{"1": http.StatusGone, "2": http.StatusServiceUnavailable} {
		if status, _, _ := rawGet(t, hc, e.netURL, "GET", "/packages/lab/"+tok+"/"+part, ""); status != want {
			t.Fatalf("part %s: %d, want %d", part, status, want)
		}
	}
	logs := e.log.String()
	for _, code := range []string{`"code":"http_410"`, `"code":"http_503"`} {
		if !strings.Contains(logs, code) {
			t.Errorf("the log holds no line with %s: %s", code, logs)
		}
	}
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, tokenPattern) && strings.Contains(line, `"code":"ok"`) {
			t.Errorf("a failed answer is logged as ok: %s", line)
		}
	}
}
