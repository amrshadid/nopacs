// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/server"
)

// TestAStreamsNormalEndIsNoError guards the level of a request whose caller
// went away from a stream that has no end of its own, as every "--wait" does
// when its job is done: it was once logged as an error, so an alert on errors
// fired for each. A failure stays an error, also when its caller gave up
// waiting for it.
func TestAStreamsNormalEndIsNoError(t *testing.T) {
	entered := make(chan struct{}, 1)
	h := func(ctx context.Context, _ http.ResponseWriter, r *http.Request) error {
		entered <- struct{}{}
		<-ctx.Done()
		if r.PathValue("patient") == "waits" {
			return fault.New(fault.Unavailable, "the storage does not answer")
		}
		return fault.Wrap(fault.Unavailable, fault.ErrStreamEnd, "the stream ended")
	}
	e := newEnv(t, options{patterns: []server.PatternRoute{
		{Pattern: downloadPattern, Need: readerOnPathTenant, Handler: h},
		{Pattern: subtreePattern, Need: readerOnPathTenant, Handler: server.NotImplemented},
	}})
	e.makeTenants("lab")
	reader := "Bearer " + e.makeKey(nopacsv1.Role_ROLE_READER, &nopacsv1.Scope{Kind: &nopacsv1.Scope_Tenant{Tenant: "lab"}})
	hc := e.tlsClient(false)
	get := func(ctx context.Context, patient string) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.netURL+"/tenants/lab/instances/"+patient+"/E01/T1/1.2.3", nil)
		if err != nil {
			t.Error(err)
			return
		}
		req.Header.Set("Authorization", reader)
		if resp, err := hc.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}
	for _, patient := range []string{"watches", "waits"} {
		ctx, leave := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); get(ctx, patient) }()
		<-entered
		leave()
		<-done
	}

	levelOf := func(words string) string {
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			for _, line := range strings.Split(e.log.String(), "\n") {
				if strings.Contains(line, `"msg":"request"`) && strings.Contains(line, words) {
					_, rest, _ := strings.Cut(line, `"level":"`)
					level, _, _ := strings.Cut(rest, `"`)
					return level
				}
			}
		}
		return "no line"
	}
	if got := levelOf("the stream ended"); got != "INFO" {
		t.Errorf("a caller who left is logged at %s, want INFO", got)
	}
	if got := levelOf("the storage does not answer"); got != "ERROR" {
		t.Errorf("a storage that does not answer is logged at %s, want ERROR", got)
	}
}
