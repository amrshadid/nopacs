// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/server"
)

// requestLevel returns the level of the "request" log line of the request
// with this id, "" when there is none yet.
func requestLevel(e *env, id string) string {
	for line := range strings.SplitSeq(e.log.String(), "\n") {
		var rec struct {
			Msg       string `json:"msg"`
			Level     string `json:"level"`
			RequestID string `json:"request_id"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg == "request" && rec.RequestID == id && id != "" {
			return rec.Level
		}
	}
	return ""
}

// markedCall calls a procedure with the header that marks it repeated, and
// returns the level of its log line.
func markedCall(t *testing.T, e *env, c *http.Client, path, body, key string) string {
	t.Helper()
	req, err := http.NewRequestWithContext(e.ctx, http.MethodPost, e.netURL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set(server.RefreshHeader, "1")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	// The line is written after the answer.
	var level string
	waitFor(t, func() bool {
		level = requestLevel(e, resp.Header.Get(server.RequestIDHeader))
		return level != ""
	})
	return level
}

// TestARepeatedReadIsLoggedOnce guards the server's log against a screen left
// open: a marked read has its line at info the first time and at debug while
// the audit log only counts it. Nothing else is said so low, whatever the
// caller marks: a refusal, a failure, and a method that changes something,
// whose audit entries are all written too.
func TestARepeatedReadIsLoggedOnce(t *testing.T) {
	e := newEnv(t, options{level: slog.LevelDebug})
	c := e.tlsClient(false)
	admin := e.makeKey(nopacsv1.Role_ROLE_ADMIN, installation())
	weak := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	for _, call := range []struct {
		what, path, body, key string
		want                  []string
	}{
		{"a read", whoAmIPath, "{}", admin, []string{"INFO", "DEBUG", "DEBUG"}},
		{"another caller's read", whoAmIPath, "{}", weak, []string{"INFO", "DEBUG"}},
		{"a refused read", listKeysPath, "{}", weak, []string{"INFO", "INFO"}},
		{"a read whose message is not valid", whoAmIPath, "{", admin, []string{"INFO", "INFO"}},
		{"a change", nopacsv1connect.TenantServiceCreateTenantProcedure, `{"name":"lab"}`, admin, []string{"INFO", "INFO", "INFO"}},
	} {
		for i, want := range call.want {
			if got := markedCall(t, e, c, call.path, call.body, call.key); got != want {
				t.Errorf("%s, call %d: logged at %s, want %s", call.what, i+1, got, want)
			}
		}
	}
	if err := e.access.FlushAudit(e.ctx); err != nil {
		t.Fatal(err)
	}
	entries, _, err := e.master.ListAudit(e.ctx, master.AuditFilter{}, master.Page{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, en := range entries {
		count[en.Method+" "+string(en.Outcome)]++
	}
	for what, want := range map[string]int{
		whoAmIPath + " " + string(master.OutcomeDone):                                         2,
		listKeysPath + " " + string(master.OutcomeRefused):                                    2,
		whoAmIPath + " " + string(master.OutcomeFailed):                                       2,
		nopacsv1connect.TenantServiceCreateTenantProcedure + " " + string(master.OutcomeDone): 3,
	} {
		if count[what] != want {
			t.Errorf("%d audit entries of %s, want %d: %v", count[what], what, want, count)
		}
	}
}

// TestOnlyTheSameRequestIsFolded guards the whole way of a marked request: two
// that differ in a value no entry holds (a page's token) each have their
// entry, and the second of the same one is counted; the values are in neither
// log.
func TestOnlyTheSameRequestIsFolded(t *testing.T) {
	e := newEnv(t, options{level: slog.LevelDebug})
	c := e.tlsClient(false)
	key := e.makeKey(nopacsv1.Role_ROLE_ADMIN, installation())
	tenants := nopacsv1connect.TenantServiceListTenantsProcedure
	for _, call := range []struct{ token, want string }{
		{"tokenone", "INFO"}, {"tokentwo", "INFO"}, {"tokenthree", "INFO"}, {"tokenone", "DEBUG"}, {"tokentwo", "DEBUG"},
	} {
		if got := markedCall(t, e, c, tenants, `{"pageToken":"`+call.token+`"}`, key); got != call.want {
			t.Errorf("the page %s: logged at %s, want %s", call.token, got, call.want)
		}
	}
	if err := e.access.FlushAudit(e.ctx); err != nil {
		t.Fatal(err)
	}
	entries, _, err := e.master.ListAudit(e.ctx, master.AuditFilter{}, master.Page{Limit: 200})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, en := range entries {
		if en.Method == tenants {
			n++
		}
	}
	if n != 3 {
		t.Errorf("%d entries for three pages, want 3", n)
	}
	if said := fmt.Sprintf("%+v", entries) + e.log.String(); strings.Contains(said, "tokenone") {
		t.Error("a request's value is in a log")
	}
}

// TestASlowRepeatedReadIsLogged guards that a repeated read that takes long
// keeps its line at info, though the audit log only counts it: how long the
// server takes is what its log is read for.
func TestASlowRepeatedReadIsLogged(t *testing.T) {
	e := newEnv(t, options{level: slog.LevelDebug, delay: 1100 * time.Millisecond})
	c := e.tlsClient(false)
	key := e.makeKey(nopacsv1.Role_ROLE_ADMIN, installation())
	for i := range 2 {
		if got := markedCall(t, e, c, nopacsv1connect.TenantServiceListTenantsProcedure, `{"pageToken":"wait"}`, key); got != "INFO" {
			t.Errorf("call %d of a slow read: logged at %s, want INFO", i+1, got)
		}
	}
}
