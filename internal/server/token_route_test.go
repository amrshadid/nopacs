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

// mapValues returns the values of m.
func mapValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
