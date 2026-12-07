// SPDX-License-Identifier: Apache-2.0

package server_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nopacsv1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/server"
	"github.com/amrshadid/nopacs/internal/testkit"
	"github.com/amrshadid/nopacs/internal/testkit/servertest"
)

// keyless holds the stand-in handlers of the two keyless calls: what they
// were asked and answered, and how often they ran.
type keyless struct {
	env *env
	ask access.KeyAsk
	// secret is the key whose hash ask carries; its secret part is the
	// asker's.
	secret secret.NewAPIKey
	runs   atomic.Int64
	mu     sync.Mutex
	made   access.AskedKey
	last   access.KeyAskStatus
}

// handlers are the stand-ins of the keyless procedures. Each calls the
// access package as the API's handlers do, with the Call's facts and
// credential; the stand-in service answers an empty message.
func (k *keyless) handlers() *servertest.KeylessHandlers {
	return &servertest.KeylessHandlers{
		RequestKey: func(ctx context.Context, call *server.Call) error {
			k.runs.Add(1)
			got, err := k.env.access.RequestKey(ctx, call.Facts, k.ask)
			k.mu.Lock()
			k.made = got
			k.mu.Unlock()
			return err
		},
		KeyRequestStatus: func(ctx context.Context, call *server.Call) error {
			k.runs.Add(1)
			got, err := k.env.access.KeyRequestStatus(ctx, call.Credential, call.Facts)
			if err == nil {
				k.mu.Lock()
				k.last = got
				k.mu.Unlock()
			}
			return err
		},
	}
}

// keylessEnv starts a server with the stand-ins, the installation key, the
// tenant "lab" and key.request.tenants set to tenants, and limits on failed
// calls of limit (zero keeps the defaults).
func keylessEnv(t *testing.T, tenants string, limit int) (*env, *keyless) {
	t.Helper()
	k := &keyless{}
	o := options{keys: testkit.InstallationKeys(t)}
	if limit > 0 {
		o.accessRules = rulesOf(func(r *server.AccessRules) {
			r.FailureLimit, r.FailureWindow, r.BlockTime = limit, time.Minute, time.Hour
		})
		o.beforeRun = func(s *server.Server) { s.SetGuardClock(time.Now, time.Millisecond) }
	}
	e := newEnv(t, o)
	k.env = e
	e.standins.Keyless.Store(k.handlers())
	setup := func() master.AuditEntry {
		return master.AuditEntry{ID: "setup-" + randID(), Time: time.Now(), LocalUser: "0", Method: "Setup", Outcome: master.OutcomeDone}
	}
	tn := master.Tenant{ID: "t-lab", Name: "lab", Driver: "sqlite", SealedAddress: []byte{1}, State: master.StateReady, Created: time.Now()}
	if err := e.master.CreateTenant(e.ctx, tn, setup(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if err := e.master.SetSetting(e.ctx, settings.KeyRequestTenants, tenants, setup(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	made, err := secret.MakeAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	k.ask = access.KeyAsk{Tenant: "lab", Role: master.RoleReader, Holder: "asker", Hash: made.Hash[:]}
	k.secret = made
	return e, k
}

// randID is a fresh id for a setup entry.
func randID() string {
	made, _ := secret.MakeAPIKey()
	return made.ID
}

// postBody posts body to path over c with authorization (a whole key, or
// none) and returns the status and the answer's body.
func (e *env) postBody(c *http.Client, path, authorization, body string) (int, string) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.ctx, http.MethodPost, e.netURL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if authorization != "" {
		req.Header.Set("Authorization", "Bearer "+authorization)
	}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	return res.StatusCode, string(b)
}

// TestKeylessOffAnswersAsNoKey guards that while key requests are off both
// keyless calls answer a caller without a key exactly as any method does,
// without running their handlers, and a caller with a good key as a method
// nothing serves.
func TestKeylessOffAnswersAsNoKey(t *testing.T) {
	e, k := keylessEnv(t, "", 0)
	c := e.tlsClient(false)
	wantCode, wantBody := e.postBody(c, whoAmIPath, "", "{}")
	if wantCode != http.StatusUnauthorized {
		t.Fatalf("WhoAmI without a key: %d", wantCode)
	}
	for _, p := range []string{server.AccessServiceRequestKeyProcedure, server.AccessServiceKeyRequestStatusProcedure} {
		if code, body := e.postBody(c, p, "", "{}"); code != wantCode || body != wantBody {
			t.Fatalf("%s while off: %d %s; want %d %s", p, code, body, wantCode, wantBody)
		}
	}
	key := e.makeKey(nopacsv1.Role_ROLE_ADMIN, installation())
	unservedCode, _ := e.postBody(c, "/nopacs.v1.AccessService/NoSuchMethod", key, "{}")
	if code, body := e.postBody(c, server.AccessServiceRequestKeyProcedure, key, "{}"); code != unservedCode || !strings.Contains(body, `"message":"no such method"`) {
		t.Fatalf("RequestKey with a key while off: %d %s; want %d, no such method", code, body, unservedCode)
	}
	if n := k.runs.Load(); n != 0 {
		t.Fatalf("the handlers ran %d times while off", n)
	}
}

// TestKeylessPollsAreNotCountedWrongSecretsAre guards the counting of
// keyless calls: a request is made without a key; a waiting asker's correct
// polls, answered or slowed down, never count against its address however
// many; its pending key is refused on any other method; and wrong secrets
// count, so the address is blocked at twice the limit and its next keyless
// call without a key-shaped value is refused there.
func TestKeylessPollsAreNotCountedWrongSecretsAre(t *testing.T) {
	e, k := keylessEnv(t, "lab", 2)
	c := e.tlsClient(false)
	if code, body := e.postBody(c, server.AccessServiceRequestKeyProcedure, "", "{}"); code != http.StatusOK {
		t.Fatalf("RequestKey: %d %s", code, body)
	}
	k.mu.Lock()
	id := k.made.ID
	k.mu.Unlock()
	_, sec, err := secret.ParseAPIKey(k.secret.Key())
	if err != nil {
		t.Fatal(err)
	}
	pending := secret.APIKeyPrefix + id + "_" + sec
	slowed := 0
	for range 10 {
		code, _ := e.postBody(c, server.AccessServiceKeyRequestStatusProcedure, pending, "{}")
		switch code {
		case http.StatusOK:
		case http.StatusTooManyRequests:
			slowed++
		default:
			t.Fatalf("correct poll: %d", code)
		}
	}
	k.mu.Lock()
	last := k.last
	k.mu.Unlock()
	if last.State != master.RequestPending || last.Code == "" {
		t.Fatalf("the status answered: %+v; want pending, with the code", last)
	}
	if slowed == 0 {
		t.Fatal("ten polls in a row were never slowed down")
	}
	if code, _ := e.postBody(c, whoAmIPath, pending, "{}"); code != http.StatusUnauthorized {
		t.Fatalf("the pending key on WhoAmI: %d, want 401", code)
	}
	if got := withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked)); len(got) != 0 {
		t.Fatalf("the address was blocked by correct polls: %+v", got)
	}
	wrong := secret.APIKeyPrefix + id + "_" + strings.Repeat("1", len(sec))
	for range 3 {
		if code, _ := e.postBody(c, server.AccessServiceKeyRequestStatusProcedure, wrong, "{}"); code != http.StatusOK {
			t.Fatalf("wrong secret: %d, want 200 with the state expired", code)
		}
	}
	if code, _ := e.postBody(c, server.AccessServiceRequestKeyProcedure, "", "{}"); code != http.StatusUnauthorized {
		t.Fatalf("RequestKey from the blocked address: %d, want 401", code)
	}
	if got := withReason(e.entries(master.OutcomeRefused), access.RuleReason(access.RuleAddressBlocked)); len(got) == 0 {
		t.Fatal("wrong secrets did not block the address")
	}
}

// TestKeylessBodyBound guards the keyless calls' own body bound: a message
// within 4 KiB is read, one past it is refused before its handler judges
// anything, recorded as failed, and counted against the address.
func TestKeylessBodyBound(t *testing.T) {
	e, k := keylessEnv(t, "lab", 0)
	c := e.tlsClient(false)
	if code, body := e.postBody(c, server.AccessServiceRequestKeyProcedure, "", "{"+strings.Repeat(" ", 3000)+"}"); code != http.StatusOK {
		t.Fatalf("a 3 KB message: %d %s", code, body)
	}
	k.mu.Lock()
	made := k.made.ID
	k.mu.Unlock()
	code, _ := e.postBody(c, server.AccessServiceRequestKeyProcedure, "", "{"+strings.Repeat(" ", server.KeylessBodyBytes)+"}")
	if code == http.StatusOK {
		t.Fatal("a message past 4 KiB was taken")
	}
	k.mu.Lock()
	if k.made.ID != made {
		t.Fatal("a message past 4 KiB made a request")
	}
	k.mu.Unlock()
	got := withReason(e.entries(master.OutcomeFailed), "the request's message could not be read")
	if len(got) != 1 || got[0].Method != server.AccessServiceRequestKeyProcedure {
		t.Fatalf("entries of the message past the bound: %+v", got)
	}
}

// postFull posts body of the content type ctype to path over c with
// authorization (a whole key, or none) and returns the answer's status, its
// headers but those that differ on every answer (Date, the request id), and
// its body.
func (e *env) postFull(c *http.Client, path, ctype, authorization, body string) (int, http.Header, string) {
	e.t.Helper()
	req, err := http.NewRequestWithContext(e.ctx, http.MethodPost, e.netURL+path, strings.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	req.Header.Set("Content-Type", ctype)
	if authorization != "" {
		req.Header.Set("Authorization", "Bearer "+authorization)
	}
	res, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		e.t.Fatal(err)
	}
	h := res.Header.Clone()
	h.Del("Date")
	h.Del(server.RequestIDHeader)
	return res.StatusCode, h, string(b)
}

// TestKeylessRefusalIsTheUniformOne guards that while key requests are on,
// a keyless call its handler refuses as a call without a key (no key, a
// value not of a key's form, a tenant not listed) is answered the very
// bytes a call of any other method without a key is: status, headers and
// body, in Connect's JSON and its binary form alike, so the refusal tells a
// caller nothing beyond the server's one answer to a caller without a key.
func TestKeylessRefusalIsTheUniformOne(t *testing.T) {
	e, k := keylessEnv(t, "lab", 0)
	k.ask.Tenant = "other"
	c := e.tlsClient(false)
	for _, form := range []struct{ ctype, body string }{{"application/json", "{}"}, {"application/proto", ""}} {
		wantCode, wantHeader, wantBody := e.postFull(c, whoAmIPath, form.ctype, "", form.body)
		if wantCode != http.StatusUnauthorized {
			t.Fatalf("WhoAmI without a key: %d", wantCode)
		}
		for _, tc := range []struct{ name, path, key string }{
			{"a status without a key", server.AccessServiceKeyRequestStatusProcedure, ""},
			{"a status with a value not of a key's form", server.AccessServiceKeyRequestStatusProcedure, "not-a-key"},
			{"a request for a tenant not listed", server.AccessServiceRequestKeyProcedure, ""},
		} {
			code, header, body := e.postFull(c, tc.path, form.ctype, tc.key, form.body)
			if code != wantCode || body != wantBody {
				t.Errorf("%s, %s: %d %s; want %d %s", form.ctype, tc.name, code, body, wantCode, wantBody)
			}
			for name := range wantHeader {
				if strings.Join(header.Values(name), ",") != strings.Join(wantHeader.Values(name), ",") {
					t.Errorf("%s, %s: header %s is %q, want %q", form.ctype, tc.name, name, header.Values(name), wantHeader.Values(name))
				}
			}
			for name := range header {
				if _, ok := wantHeader[name]; !ok {
					t.Errorf("%s, %s: header %s %q, which the uniform refusal does not carry", form.ctype, tc.name, name, header.Values(name))
				}
			}
		}
	}
	if n := k.runs.Load(); n != 6 {
		t.Errorf("the handlers ran %d times; want 6: the refusals are theirs", n)
	}
}
