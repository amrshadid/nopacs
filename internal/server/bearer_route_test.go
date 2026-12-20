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
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/server"
)

// The stand-ins of the two routes a link's token opens, and of one on the
// same paths that takes keys alone.
const (
	bearerPattern     = "GET /tenants/{tenant}/web/{rest...}" //nolint:gosec // G101: the pattern of a route, not a credential.
	keysOnlyPattern   = "POST /tenants/{tenant}/web/{rest...}"
	pathTokenPattern  = "GET /links/{tenant}/{token}/web/{rest...}" //nolint:gosec // G101: the pattern of a route, not a credential.
	linkTokenPrefix   = "testlink_"                                 //nolint:gosec // G101: the prefix of a test token, not a credential.
	linkTokenTail     = 43
	goodLinkFill      = "G"
	forgedLinkFill    = "F"
	grantlessLinkFill = "N"
)

// linkToken returns a token of the routes' form filled with one letter.
func linkToken(fill string) string { return linkTokenPrefix + strings.Repeat(fill, linkTokenTail) }

// linkRoutes returns the three routes over the links of known, by token, and
// counts the lookups and the requests the handler served.
func linkRoutes(known map[string]string, looked, ran *atomic.Int64) []server.PatternRoute {
	need := func(r *http.Request) (access.Requirement, access.Request) {
		return access.OnTenant(r.PathValue("tenant"), master.RoleReader), access.Request{}
	}
	handler := func(_ context.Context, w http.ResponseWriter, _ *http.Request) error {
		ran.Add(1)
		w.WriteHeader(http.StatusOK)
		return nil
	}
	shaped := func(s string) bool {
		return strings.HasPrefix(s, linkTokenPrefix) && len(s) == len(linkTokenPrefix)+linkTokenTail
	}
	look := func(tenant, token, method string) access.Credential {
		looked.Add(1)
		l := access.StudyLink{Tenant: tenant, Method: method}
		if owner, ok := known[token]; ok {
			l.ID, l.KeyID, l.StudyID, l.StudyUID, l.State = "lnk", owner, "stu_abcdefghijklmnop", "1.2.3", access.StudyLinkOpen
		}
		return access.ForStudyLink(l)
	}
	return []server.PatternRoute{
		{Pattern: bearerPattern, Need: need, Handler: handler, Shaped: shaped,
			Bearer: func(_ context.Context, r *http.Request, token string) (access.Credential, error) {
				return look(r.PathValue("tenant"), token, bearerPattern), nil
			}},
		{Pattern: keysOnlyPattern, Need: need, Handler: handler},
		{Pattern: pathTokenPattern, Need: need, Handler: handler, Shaped: shaped,
			Token: func(_ context.Context, r *http.Request) (access.Credential, bool, error) {
				return look(r.PathValue("tenant"), r.PathValue("token"), pathTokenPattern), true, nil
			}},
	}
}

// keyIDOf returns the id of a key.
func keyIDOf(t *testing.T, key string) string {
	t.Helper()
	id, _, err := secret.ParseAPIKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// TestALinksTokenOpensItsRoutesAlone guards a link's token on the routes that
// take one, as a bearer token and in the path: it opens them and nothing else
// (the same path by another method, an RPC, another route); a key still opens
// the bearer route; a token beside a key or twice is refused unread; every
// refusal is the one answer, byte for byte; and neither the log nor an audit
// entry holds the token.
func TestALinksTokenOpensItsRoutesAlone(t *testing.T) {
	var looked, ran atomic.Int64
	known := map[string]string{}
	e := newEnv(t, options{patterns: linkRoutes(known, &looked, &ran), level: slog.LevelDebug})
	e.makeTenants("lab")
	reader := e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	known[linkToken(goodLinkFill)] = keyIDOf(t, reader)
	good, forged := linkToken(goodLinkFill), linkToken(forgedLinkFill)
	c := e.tlsClient(false)
	var refusal string
	for _, x := range []struct {
		name, method, path, auth string
		want                     int
	}{
		{"the link as a bearer token", "GET", "/tenants/lab/web/studies", "Bearer " + good, 200},
		{"the scheme in another case", "HEAD", "/tenants/lab/web/studies", "bearer " + good, 200},
		{"the link in the path", "GET", "/links/lab/" + good + "/web/studies", "", 200},
		{"a key on the bearer route", "GET", "/tenants/lab/web/studies", "Bearer " + reader, 200},
		{"a path that names nothing, by a good link", "GET", "/links/lab/" + good + "/web/studies/", "", 404},
		{"a forged bearer token", "GET", "/tenants/lab/web/studies", "Bearer " + forged, 401},
		{"a forged token in the path", "GET", "/links/lab/" + forged + "/web/studies", "", 401},
		{"a token not of the form in the path", "GET", "/links/lab/" + good + "x/web/studies", "", 401},
		{"the link by another method", "POST", "/tenants/lab/web/studies", "Bearer " + good, 401},
		{"the link to an RPC", "POST", whoAmIPath, "Bearer " + good, 401},
		{"the link to the metrics", "GET", "/metrics", "Bearer " + good, 401},
		{"the link in the path and a key", "GET", "/links/lab/" + good + "/web/studies", "Bearer " + reader, 401},
		{"the link in the path and as a bearer token", "GET", "/links/lab/" + good + "/web/studies", "Bearer " + good, 401},
		{"the link in the query", "GET", "/tenants/lab/web/studies?link=" + good, "", 401},
	} {
		before := ran.Load()
		status, body, h := rawGet(t, c, e.netURL, x.method, x.path, x.auth)
		if status != x.want || (ran.Load() != before) != (x.want == 200) {
			t.Errorf("%s: %d, handler ran %v; want %d", x.name, status, ran.Load() != before, x.want)
		}
		if status != 401 || x.method != "GET" {
			continue
		}
		got := body + h.Get("Www-Authenticate") + h.Get("Content-Type")
		if refusal == "" {
			refusal = got
		}
		if got != refusal {
			t.Errorf("%s is refused with %q, another refusal with %q", x.name, got, refusal)
		}
	}
	for _, en := range append(e.entries(master.OutcomeRefused), append(e.entries(master.OutcomeFailed), e.entries(master.OutcomeDone)...)...) {
		if strings.Contains(fmtEntry(en), linkTokenPrefix) {
			t.Errorf("an audit entry holds a token: %+v", en)
		}
	}
	if strings.Contains(e.log.String(), linkTokenPrefix) {
		t.Error("the log holds a token")
	}
}

// TestLinksFromABlockedAddress guards what a block of an address for failed
// calls leaves open: a good link in both forms is served from it, as a good
// key is; a value not of a token's form is refused without a lookup; and
// forged tokens are looked up, refused and counted, so a run of them alone
// ends in a block as a run of forged keys does. A link whose key lost its
// grant counts against the address and never against the key, which its own
// holder goes on using.
func TestLinksFromABlockedAddress(t *testing.T) {
	var looked, ran atomic.Int64
	known := map[string]string{}
	e := newEnv(t, options{
		patterns: linkRoutes(known, &looked, &ran),
		accessRules: rulesOf(func(r *server.AccessRules) {
			r.FailureLimit, r.FailureWindow, r.BlockTime = 2, time.Minute, time.Hour
		}),
		beforeRun: func(s *server.Server) { s.SetGuardClock(time.Now, 0) },
	})
	e.makeTenants("lab")
	reader := e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	bare := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	known[linkToken(goodLinkFill)], known[linkToken(grantlessLinkFill)] = keyIDOf(t, reader), keyIDOf(t, bare)
	c := e.tlsClient(false)
	get := func(path, auth string) int {
		t.Helper()
		status, _, _ := rawGet(t, c, e.netURL, "GET", path, auth)
		return status
	}
	inPath := func(token string) string { return "/links/lab/" + token + "/web/studies" }
	// Links of a key with no grant, past the limit that would block a key,
	// and forged ones: enough of both to block the address.
	for range 2 {
		if got := get(inPath(linkToken(grantlessLinkFill)), ""); got != 401 {
			t.Errorf("a link whose key has no grant: %d, want 401", got)
		}
	}
	if blocked := withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked)); len(blocked) != 0 {
		t.Fatalf("the address was blocked before the forged tokens: %+v", blocked)
	}
	for _, p := range []struct{ path, auth string }{{inPath(linkToken(forgedLinkFill)), ""}, {"/tenants/lab/web/studies", "Bearer " + linkToken(forgedLinkFill)}} {
		if got := get(p.path, p.auth); got != 401 {
			t.Errorf("a forged token: %d, want 401", got)
		}
	}
	if blocked := withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked)); len(blocked) != 1 {
		t.Fatalf("forged tokens ended in %d blocks of the address, want 1", len(blocked))
	}
	before := looked.Load()
	if got := get(inPath("junk"), ""); got != 401 || looked.Load() != before {
		t.Errorf("a junk token from a blocked address: %d after %d lookups, want 401 and none", got, looked.Load()-before)
	}
	if got := get(inPath(linkToken(goodLinkFill)), ""); got != 200 {
		t.Errorf("a good link in the path, from a blocked address: %d, want 200", got)
	}
	if got := get("/tenants/lab/web/studies", "Bearer "+linkToken(goodLinkFill)); got != 200 {
		t.Errorf("a good link as a bearer token, from a blocked address: %d, want 200", got)
	}
	if got := get(inPath(linkToken(forgedLinkFill)), ""); got != 401 {
		t.Errorf("a forged token from a blocked address: %d, want 401", got)
	}
	for range 6 {
		get(inPath(linkToken(grantlessLinkFill)), "")
	}
	if got := e.post(c, whoAmIPath, bare, nil); got != 200 {
		t.Errorf("the key of a link refused again and again: %d, want 200: the link's holder must not block it", got)
	}
}
