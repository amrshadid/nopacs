// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/server"
)

// queryPattern is a route whose request names what it reads in its query,
// as the URI service of DICOMweb does (PS3.18 9.1.2).
const queryPattern = "GET /tenants/{tenant}/wado"

// TestARouteQueryStaysOutOfTheLogAndHoldsNoKey guards a pattern route whose
// query names what it reads: the request log, for an answer, a refusal and
// a failure, holds the route's pattern and never the query's values; and a
// key sent in the query (RFC 6750 2.3 advises against it) is no credential:
// the request is refused 401 and the handler never runs.
func TestARouteQueryStaysOutOfTheLogAndHoldsNoKey(t *testing.T) {
	var ran atomic.Int64
	h := func(_ context.Context, w http.ResponseWriter, r *http.Request) error {
		ran.Add(1)
		if r.URL.Query().Get("fail") != "" {
			return fault.New(fault.Unavailable, "the storage does not answer")
		}
		w.WriteHeader(http.StatusOK)
		return nil
	}
	e := newEnv(t, options{patterns: []server.PatternRoute{
		{Pattern: downloadPattern, Need: readerOnPathTenant, Handler: server.NotImplemented},
		{Pattern: queryPattern, Need: readerOnPathTenant, Handler: h},
	}})
	e.makeTenants("lab")
	key := e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	hc := e.tlsClient(false)
	const study, object = "1.2.826.0.1.3680043.2.1125.4242", "1.2.826.0.1.3680043.2.1125.4343"
	query := "requestType=WADO&studyUID=" + study + "&seriesUID=1.2.3&objectUID=" + object
	get := func(rawQuery, authorization string) int {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, e.netURL+"/tenants/lab/wado?"+rawQuery, nil)
		if err != nil {
			t.Fatal(err)
		}
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if got := get(query, "Bearer "+key); got != http.StatusOK {
		t.Fatalf("a reader: %d", got)
	}
	if got := get(query+"&fail=1", "Bearer "+key); got < 500 {
		t.Fatalf("a failure: %d", got)
	}
	before := ran.Load()
	for _, name := range []string{"access_token", "key", "api_key", "token"} {
		if got := get(query+"&"+name+"="+key, ""); got != http.StatusUnauthorized {
			t.Errorf("a key as %s in the query: %d, want 401", name, got)
		}
	}
	if ran.Load() != before {
		t.Error("a key in the query reached the handler")
	}
	var lines []string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		lines = nil
		for _, line := range strings.Split(e.log.String(), "\n") {
			if strings.Contains(line, `"msg":"request"`) && strings.Contains(line, queryPattern) {
				lines = append(lines, line)
			}
		}
		if len(lines) >= 6 {
			break
		}
	}
	if len(lines) < 6 {
		t.Fatalf("%d request lines of the route, want 6: %s", len(lines), e.log.String())
	}
	for _, line := range strings.Split(e.log.String(), "\n") {
		for _, secret := range []string{study, object, "requestType", key} {
			if strings.Contains(line, secret) {
				t.Errorf("a log line holds %q: %s", secret, line)
			}
		}
	}
}
