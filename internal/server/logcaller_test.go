// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/server"
)

// loggedCaller returns the caller of the "request" log line of the request
// with this id, and whether there is such a line.
func loggedCaller(t *testing.T, e *env, id string) (string, bool) {
	t.Helper()
	for line := range strings.SplitSeq(e.log.String(), "\n") {
		var rec struct {
			Msg       string `json:"msg"`
			RequestID string `json:"request_id"`
			Caller    string `json:"caller"`
		}
		if json.Unmarshal([]byte(line), &rec) == nil && rec.Msg == "request" && rec.RequestID == id && id != "" {
			return rec.Caller, true
		}
	}
	return "", false
}

// TestLogNamesARefusedCaller guards that the log line of a refused request
// names its caller whenever the caller's key was good: refused for its
// grants, blocked for its refused calls, asking for a method nothing serves
// or in a form nothing reads. A key that was not accepted is not named: its id is only what the
// caller claims.
func TestLogNamesARefusedCaller(t *testing.T) {
	e, _ := guarded(t, 2, 0)
	c := e.tlsClient(false)
	contentType := "application/json"
	call := func(what, path, key string, status int, caller string) {
		t.Helper()
		req, err := http.NewRequestWithContext(e.ctx, http.MethodPost, e.netURL+path, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("%s: status %d, want %d", what, resp.StatusCode, status)
		}
		// The line is written after the answer.
		var got string
		waitFor(t, func() bool {
			var ok bool
			got, ok = loggedCaller(t, e, resp.Header.Get(server.RequestIDHeader))
			return ok
		})
		if got != caller {
			t.Errorf("%s: the log names the caller %q, want %q", what, got, caller)
		}
	}
	name := func(key string) string { return "key:" + strings.Split(key, "_")[1] }

	good := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	call("an allowed call", whoAmIPath, good, http.StatusOK, name(good))
	call("a method nothing serves", "/nopacs.v1.NoSuchService/Nothing", good, http.StatusNotImplemented, name(good))

	contentType = "text/plain"
	call("a call of a form nothing reads", whoAmIPath, good, http.StatusUnsupportedMediaType, name(good))
	contentType = "application/json"

	weak := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	for range 4 {
		call("a key without the grant", listKeysPath, weak, http.StatusForbidden, name(weak))
	}
	call("a blocked key", whoAmIPath, weak, http.StatusUnauthorized, name(weak))

	revoked := e.makeKey(nopacsv1.Role_ROLE_UNSPECIFIED, nil)
	if _, err := e.master.RevokeKey(e.ctx, strings.Split(revoked, "_")[1], time.Now(),
		master.AuditEntry{ID: randid.ID(), Time: time.Now(), Method: "test", Outcome: master.OutcomeDone}, master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	call("a revoked key", whoAmIPath, revoked, http.StatusUnauthorized, "")
	call("an unknown key", whoAmIPath, unknownKey, http.StatusUnauthorized, "")
	// A real key's id with another secret: naming it would blame its holder.
	forged := good[:len(good)-4] + strings.Map(func(r rune) rune {
		if r == '2' {
			return '3'
		}
		return '2'
	}, good[len(good)-4:])
	call("a good id with a wrong secret", whoAmIPath, forged, http.StatusUnauthorized, "")
}
