// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/server"
)

const (
	// unreadPattern and unreadPathPattern are the stand-ins of the two routes
	// a link's token opens, on tenants whose database may be away.
	unreadPattern     = "GET /tenants/{tenant}/web/{rest...}"
	unreadPathPattern = "GET /links/{tenant}/{token}/web/{rest...}" //nolint:gosec // G101: the pattern of a route, not a credential.
	// retriedPattern is the stand-in of a route whose client asks again
	// later (PatternRoute.RetryLookup).
	retriedPattern = "GET /packages/{tenant}/{token}/{part}" //nolint:gosec // G101: the pattern of a route, not a credential.
	// awayTenant is the tenant of the stand-ins whose database is away, and
	// awayReason what the lookup says of it.
	awayTenant = "away"
	awayReason = "the database of away does not answer"
)

// unreadRoutes returns routes that know no link and whose lookup fails for
// awayTenant.
func unreadRoutes() []server.PatternRoute {
	need := func(r *http.Request) (access.Requirement, access.Request) {
		return access.OnTenant(r.PathValue("tenant"), master.RoleReader), access.Request{}
	}
	handler := func(_ context.Context, w http.ResponseWriter, _ *http.Request) error {
		w.WriteHeader(http.StatusOK)
		return nil
	}
	shaped := func(s string) bool { return strings.HasPrefix(s, linkTokenPrefix) }
	look := func(r *http.Request) (access.Credential, error) {
		if r.PathValue("tenant") == awayTenant {
			return access.Credential{}, fault.New(fault.Unavailable, awayReason)
		}
		return access.ForStudyLink(access.StudyLink{Tenant: r.PathValue("tenant")}), nil
	}
	return []server.PatternRoute{
		{Pattern: unreadPattern, Need: need, Handler: handler, Shaped: shaped, Bearer: func(_ context.Context, r *http.Request, _ string) (access.Credential, error) { return look(r) }},
		{Pattern: unreadPathPattern, Need: need, Handler: handler, Shaped: shaped, Token: func(_ context.Context, r *http.Request) (access.Credential, bool, error) {
			c, err := look(r)
			return c, true, err
		}},
		{Pattern: retriedPattern, Need: need, Handler: handler, Shaped: shaped, RetryLookup: true, Token: func(_ context.Context, r *http.Request) (access.Credential, bool, error) {
			c, err := look(r)
			return c, false, err
		}},
	}
}

// TestATokenThatCannotBeLookedUpIsRefusedAsForged guards what a stranger learns
// from a token sent to a tenant whose database is away: the answer, its
// headers and its audit entry are those of a forged token on a tenant that is
// there or is not, so nothing says the tenant exists; the operational log
// alone holds the cause. However many such tokens an address sends, it is not
// blocked for them, since they may be a good viewer's; forged ones still
// block it. A route whose client asks again later is told to, and its
// requests are audited and block no one either.
func TestATokenThatCannotBeLookedUpIsRefusedAsForged(t *testing.T) {
	e := newEnv(t, options{
		patterns: unreadRoutes(), level: slog.LevelDebug,
		accessRules: rulesOf(func(r *server.AccessRules) {
			r.FailureLimit, r.FailureWindow, r.BlockTime = 2, time.Minute, time.Hour
		}),
		beforeRun: func(s *server.Server) { s.SetGuardClock(time.Now, 0) },
	})
	e.makeTenants("lab")
	c := e.tlsClient(false)
	tok := linkToken(forgedLinkFill)
	ask := func(form int, tenant string) (int, string) {
		t.Helper()
		path, auth := "/tenants/"+tenant+"/web/studies", "Bearer "+tok
		if form == 1 {
			path, auth = "/links/"+tenant+"/"+tok+"/web/studies", ""
		}
		status, body, h := rawGet(t, c, e.netURL, "GET", path, auth)
		return status, body + h.Get("Www-Authenticate") + h.Get("Content-Type") + h.Get("Content-Length")
	}
	blocks := func() int {
		return len(withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked)))
	}
	forgedStatus, forged := ask(1, "lab")
	for i := range 12 {
		if status, answer := ask(i%2, awayTenant); status != forgedStatus || answer != forged || status != http.StatusUnauthorized {
			t.Errorf("request %d: %d %q, want what a forged token gets: %d %q", i, status, answer, forgedStatus, forged)
		}
	}
	for range 6 {
		if status, _, _ := rawGet(t, c, e.netURL, "GET", "/packages/"+awayTenant+"/"+tok+"/1", ""); status != http.StatusServiceUnavailable {
			t.Errorf("a route that is asked again later: %d, want 503", status)
		}
	}
	unread := 0
	for _, en := range e.entries(master.OutcomeRefused) {
		if strings.Contains(en.Reason, "could not be looked up") {
			unread++
		}
		if strings.Contains(fmtEntry(en), awayReason) || strings.Contains(fmtEntry(en), linkTokenPrefix) {
			t.Errorf("an entry holds the cause or the token: %+v", en)
		}
	}
	if unread != 18 || blocks() != 0 {
		t.Errorf("18 tokens that could not be looked up: %d entries and %d blocks, want 18 and none", unread, blocks())
	}
	log := e.log.String()
	if strings.Count(log, "could not be looked up") != 18 || !strings.Contains(log, awayReason) || strings.Contains(log, linkTokenPrefix) {
		t.Errorf("the operational log does not say why, or holds the token:\n%.2000s", log)
	}
	// One forged token was counted above; three more are twice the limit.
	for range 3 {
		ask(0, "lab")
	}
	if n := blocks(); n != 1 {
		t.Errorf("forged tokens after them ended in %d blocks, want 1", n)
	}
}

// TestAPathThatHoldsATokenIsKeptByNoCacheAndNoReferrer guards the headers of
// every answer under the root of a link's path, not only the served ones: a
// refusal, a path no route serves, another method, a blocked address and a
// preflight; and that another route's answers are left as they are.
func TestAPathThatHoldsATokenIsKeptByNoCacheAndNoReferrer(t *testing.T) {
	e := newEnv(t, options{patterns: unreadRoutes(), corsOrigins: originsOf(t, listedOrigin)})
	e.makeTenants("lab")
	c := e.tlsClient(false)
	tok := linkToken(forgedLinkFill)
	kept := func(h http.Header) bool {
		return strings.Contains(h.Get("Cache-Control"), "no-store") && h.Get("Referrer-Policy") == "no-referrer"
	}
	for _, r := range []struct{ name, method, path, auth string }{
		{"a forged token", "GET", "/links/lab/" + tok + "/web/studies", ""},
		{"a token that cannot be looked up", "GET", "/links/away/" + tok + "/web/studies", ""},
		{"a token and a key", "GET", "/links/lab/" + tok + "/web/studies", "Bearer nopacs_a_b"},
		{"a path no route serves", "GET", "/links/lab/" + tok + "/other", ""},
		{"a tenant left out", "GET", "/links/" + tok, ""},
		{"another method", "POST", "/links/lab/" + tok + "/web/studies", ""},
		{"a package's", "GET", "/packages/lab/" + tok + "/1", ""},
	} {
		if status, _, h := rawGet(t, c, e.netURL, r.method, r.path, r.auth); status < 400 || !kept(h) {
			t.Errorf("%s: %d with Cache-Control %q and Referrer-Policy %q", r.name, status, h.Get("Cache-Control"), h.Get("Referrer-Policy"))
		}
	}
	status, h := corsRequest(t, e, "OPTIONS", "/links/lab/"+tok+"/web/studies", listedOrigin, "Access-Control-Request-Method", "GET")
	if status != http.StatusNoContent || !kept(h) {
		t.Errorf("a preflight: %d with %v", status, h)
	}
	if status, _, h := rawGet(t, c, e.netURL, "GET", "/tenants/lab/web/studies", ""); status != http.StatusUnauthorized || h.Get("Referrer-Policy") != "" {
		t.Errorf("a route whose path holds no token: %d with Referrer-Policy %q", status, h.Get("Referrer-Policy"))
	}
}

// TestAMistypedPackageLinkIsWrittenNowhere guards a package's token under a
// path nothing serves, of both its forms: neither the log, with the preflight
// a listed origin's page sends, nor an entry of the audit log names it, in
// the method or anywhere else.
func TestAMistypedPackageLinkIsWrittenNowhere(t *testing.T) {
	e := newEnv(t, options{patterns: unreadRoutes(), corsOrigins: originsOf(t, listedOrigin), level: slog.LevelDebug})
	e.makeTenants("lab")
	reader := e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	c := e.tlsClient(false)
	// The last characters of each token are searched for.
	const tail = "Xq7Zk4Wm9Rt2Yb6"
	old := strings.Repeat("M", 43-len(tail)) + tail
	asked := 0
	for _, tok := range []string{old, "nopacspkg_" + old} {
		for _, path := range []string{"/a.b/" + tok, "/package/lab/" + tok, "/x/" + tok + "/1"} {
			for _, auth := range []string{"", "Bearer " + reader} {
				rawGet(t, c, e.netURL, "GET", path, auth)
				asked++
			}
			corsRequest(t, e, "OPTIONS", path, listedOrigin, "Access-Control-Request-Method", "GET")
		}
	}
	seen := 0
	for _, o := range []master.Outcome{master.OutcomeRefused, master.OutcomeFailed, master.OutcomeDone} {
		for _, en := range e.entries(o) {
			if en.Method == "/" {
				seen++
			}
			if strings.Contains(fmtEntry(en), tail) {
				t.Errorf("an audit entry holds the token: %+v", en)
			}
		}
	}
	if seen < asked {
		t.Errorf("%d entries for %d requests, so the check proves nothing", seen, asked)
	}
	if strings.Contains(e.log.String(), tail) {
		t.Error("the log holds the token")
	}
}
