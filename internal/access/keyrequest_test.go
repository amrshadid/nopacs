// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"context"
	"net/netip"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// The methods the keyless calls are audited under in these tests.
const (
	methodAsk    = "/nopacs.v1.AccessService/RequestKey"
	methodStatus = "/nopacs.v1.AccessService/KeyRequestStatus"
)

// captured wraps the store the access package is given and keeps every key
// request handed to CreateKeyRequest, as the master receives it.
type captured struct {
	access.Store
	mu   sync.Mutex
	reqs []master.KeyRequest
}

// CreateKeyRequest keeps r and creates it.
func (c *captured) CreateKeyRequest(ctx context.Context, r master.KeyRequest, b master.KeyRequestBounds, e master.AuditEntry) error {
	c.mu.Lock()
	c.reqs = append(c.reqs, r)
	c.mu.Unlock()
	return c.Store.CreateKeyRequest(ctx, r, b, e)
}

// askEnv is an env with the installation key, key requests on for the
// tenant "lab", the events raised and the requests the master was handed.
type askEnv struct {
	*env
	keys   *secret.Keys
	stored *captured
	mu     sync.Mutex
	events []access.Event
}

// newAskEnv makes an askEnv; each option changes the Config as newEnv's do.
func newAskEnv(t *testing.T, options ...func(*access.Config)) *askEnv {
	t.Helper()
	ae := &askEnv{keys: testkit.InstallationKeys(t)}
	opts := append([]func(*access.Config){func(c *access.Config) {
		ae.stored = &captured{Store: c.Store}
		c.Store, c.Keys = ae.stored, ae.keys
		c.Events = func(e access.Event) {
			ae.mu.Lock()
			defer ae.mu.Unlock()
			ae.events = append(ae.events, e)
		}
	}}, options...)
	ae.env = newEnv(t, opts...)
	ae.set(settings.KeyRequestTenants, "lab")
	return ae
}

// set stores an installation setting and moves the clock past the time the
// access package keeps the settings of key requests.
func (e *askEnv) set(name, value string) {
	e.t.Helper()
	if err := e.master.SetSetting(e.ctx, name, value, e.setupEntry(), master.LocalOperator()); err != nil {
		e.t.Fatal(err)
	}
	e.clock.Set(e.clock.Now().Add(6 * time.Second))
}

// raised returns the events raised so far.
func (e *askEnv) raised() []access.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]access.Event(nil), e.events...)
}

// asker is a person asking for a key: the secret made, its hash, and the
// whole key once the request's id is known.
type asker struct {
	secret string
	hash   []byte
}

// newAsker makes a secret as a client makes one (secret.MakeAPIKey).
func newAsker(t testing.TB) asker {
	t.Helper()
	made, err := secret.MakeAPIKey()
	if err != nil {
		t.Fatal(err)
	}
	_, sec, err := secret.ParseAPIKey(made.Key())
	if err != nil {
		t.Fatal(err)
	}
	return asker{secret: sec, hash: made.Hash[:]}
}

// key is the whole key the asker builds from the request's id.
func (a asker) key(id string) string { return secret.APIKeyPrefix + id + "_" + a.secret }

// ask is a valid request of a reader key on lab by a with this holder.
func (a asker) ask(tenant string) access.KeyAsk {
	return access.KeyAsk{Tenant: tenant, Role: master.RoleReader, Holder: "Dr. Ada Example", Justification: "reading the lab's studies", Hash: a.hash}
}

// askFacts are the facts of a keyless call from remote.
func askFacts(method, remote string) access.Request {
	return access.Request{Method: method, RemoteAddress: remote, RequestID: "req-ask"}
}

// requestKey makes a request in a keyless context and returns its answer
// and how the call noted its end.
func (e *askEnv) requestKey(remote string, ask access.KeyAsk) (access.AskedKey, error, bool) {
	ctx := access.KeylessCall(e.ctx, access.APIKey(""), askFacts(methodAsk, remote))
	got, err := e.access.RequestKey(ctx, askFacts(methodAsk, remote), ask)
	recorded, failed := access.KeylessOutcome(ctx)
	if !recorded {
		e.t.Fatalf("RequestKey ended without noting its entry (err %v)", err)
	}
	return got, err, failed
}

// status asks a request's status with key and returns its answer and
// whether the call counts as failed.
func (e *askEnv) status(key string) (access.KeyAskStatus, error, bool) {
	ctx := access.KeylessCall(e.ctx, access.APIKey(key), askFacts(methodStatus, "192.0.2.7:51000"))
	got, err := e.access.KeyRequestStatus(ctx, access.APIKey(key), askFacts(methodStatus, "192.0.2.7:51000"))
	recorded, failed := access.KeylessOutcome(ctx)
	if !recorded {
		e.t.Fatalf("KeyRequestStatus ended without noting its entry (err %v)", err)
	}
	return got, err, failed
}

// codeForm is the form of a request's code: XXXX-XXXX of RFC 8628 6.1's
// consonants.
var codeForm = regexp.MustCompile(`^[BCDFGHJKLMNPQRSTVWXZ]{4}-[BCDFGHJKLMNPQRSTVWXZ]{4}$`)

// TestKeyRequestsOffAnswerAsNoKey guards that with no tenant listed, or no
// installation key, both keyless calls answer exactly what a call without
// a key gets, counted as failed, and KeyRequestsOpen says off.
func TestKeyRequestsOffAnswerAsNoKey(t *testing.T) {
	e := newAskEnv(t)
	e.set(settings.KeyRequestTenants, "")
	if e.access.KeyRequestsOpen(e.ctx) {
		t.Fatal("KeyRequestsOpen with no tenant listed")
	}
	a := newAsker(t)
	_, err, failed := e.requestKey("192.0.2.7:51000", a.ask("lab"))
	wantErr(t, "request while off", err, fault.Unauthenticated, access.MessageUnauthenticated)
	if !failed {
		t.Fatal("a request while off was not counted as failed")
	}
	_, err, failed = e.status(a.key("AAAAAAAAAAAA"))
	wantErr(t, "status while off", err, fault.Unauthenticated, access.MessageUnauthenticated)
	if !failed {
		t.Fatal("a status while off was not counted as failed")
	}

	noKeys := newEnv(t)
	if err := noKeys.master.SetSetting(noKeys.ctx, settings.KeyRequestTenants, "lab", noKeys.setupEntry(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	if noKeys.access.KeyRequestsOpen(noKeys.ctx) {
		t.Fatal("KeyRequestsOpen without the installation key")
	}
	_, err = noKeys.access.RequestKey(access.KeylessCall(noKeys.ctx, access.APIKey(""), askFacts(methodAsk, "192.0.2.7:1")), askFacts(methodAsk, "192.0.2.7:1"), a.ask("lab"))
	wantErr(t, "request without the installation key", err, fault.Unauthenticated, access.MessageUnauthenticated)
}

// TestRequestKeyRefusalsAreUniform guards that a tenant not listed, a
// listed tenant that does not exist, a full tenant and an address outside
// the tenant's networks get one answer, the one a call without a key gets,
// each counted as failed and recorded with its real reason.
func TestRequestKeyRefusalsAreUniform(t *testing.T) {
	e := newAskEnv(t, func(c *access.Config) {
		c.TenantNetworks = func(_ context.Context, tr access.TenantRef) (settings.Networks, error) {
			if tr.Name == "clinic" {
				return settings.Networks{netip.MustParsePrefix("10.0.0.0/8")}, nil
			}
			return nil, nil
		}
	})
	e.set(settings.KeyRequestTenants, "lab,ghost,clinic")
	e.set(settings.KeyRequestOpenPerTenant, "1")
	if _, err, _ := e.requestKey("192.0.2.1:1", newAsker(t).ask("lab")); err != nil {
		t.Fatalf("first request on lab: %v", err)
	}
	e.reset()
	cases := []struct {
		name, tenant, reason string
	}{
		{"not listed", "other", "the tenant is not listed in key.request.tenants"},
		{"no such tenant", "ghost", "no such tenant"},
		{"full", "lab", "as many key requests as allowed are pending"},
		{"outside the tenant's networks", "clinic", access.RuleReason(access.RuleTenantNetworks)},
	}
	for i, c := range cases {
		remote := "192.0.2." + string(rune('2'+i)) + ":1"
		_, err, failed := e.requestKey(remote, newAsker(t).ask(c.tenant))
		wantErr(t, c.name, err, fault.Unauthenticated, access.MessageUnauthenticated)
		if !failed {
			t.Errorf("%s: not counted as failed", c.name)
		}
		_, entries := e.recorded()
		if len(entries) != 1 || entries[0].Outcome != master.OutcomeRefused || entries[0].Reason != c.reason {
			t.Fatalf("%s: entries %+v, want one refused with %q", c.name, entries, c.reason)
		}
		e.store.reset()
	}
}

// TestRequestKeyMakesARequest guards what a request made answers, stores,
// records and raises: the id and a code of the right form, a pending
// request on the tenant's id, one entry with the asked role and the
// justification's length and digest but not its text, an event with no
// holder, and no failed call.
func TestRequestKeyMakesARequest(t *testing.T) {
	e := newAskEnv(t)
	a := newAsker(t)
	ask := a.ask("lab")
	ask.Masked = true
	got, err, failed := e.requestKey("192.0.2.7:51000", ask)
	if err != nil || failed {
		t.Fatalf("request: %v (failed %v)", err, failed)
	}
	if master.ValidateKeyRef("id", got.ID) != nil || !codeForm.MatchString(got.Code) {
		t.Fatalf("answer %+v: an id and a code XXXX-XXXX of RFC 8628's consonants", got)
	}
	if want := e.clock.Now().Add(8 * time.Hour); !got.Expires.Equal(want) {
		t.Fatalf("expires %v, want %v (key.request.lifetime 8h)", got.Expires, want)
	}
	r, err := e.master.KeyRequest(e.ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.State != master.RequestPending || r.TenantID != e.lab.ID || !r.Masked || r.Role != master.RoleReader || r.Address != "192.0.2.7:51000" {
		t.Fatalf("stored %+v", r)
	}
	var made []master.AuditEntry
	for _, en := range e.audit() {
		if en.Object == got.ID {
			made = append(made, en)
		}
	}
	if len(made) != 1 {
		t.Fatalf("entries of the request: %+v", made)
	}
	d := made[0].Details
	if made[0].Outcome != master.OutcomeDone || made[0].TenantName != "lab" || d["role"] != "reader" || d["key_masked"] != "true" ||
		d["justification_length"] != "25" || len(d["justification_sha256"]) != 64 || d["holder"] != ask.Holder {
		t.Fatalf("entry %+v", made[0])
	}
	for k, v := range d {
		if strings.Contains(v, ask.Justification) {
			t.Fatalf("detail %s holds the justification's text", k)
		}
	}
	ev := e.raised()
	if len(ev) != 1 || ev[0].Kind != access.EventKeyRequested || ev[0].KeyID != got.ID || ev[0].Tenant != "lab" ||
		ev[0].Role != master.RoleReader || !ev[0].Masked || ev[0].AuditEntry != made[0].ID {
		t.Fatalf("events %+v", ev)
	}
}

// TestRequestKeyPerAddress guards key.request.per-address: requests are
// counted per address whatever their outcome, an IPv6 address by its /64,
// the one past the bound refused as Exhausted and counted as failed, and
// the local socket never counted.
func TestRequestKeyPerAddress(t *testing.T) {
	e := newAskEnv(t)
	e.set(settings.KeyRequestPerAddress, "2")
	for i, remote := range []string{"[2001:db8:1:2::1]:1", "[2001:db8:1:2::ffff]:2"} {
		if _, err, _ := e.requestKey(remote, newAsker(t).ask("lab")); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	_, err, failed := e.requestKey("[2001:db8:1:2:aaaa::1]:3", newAsker(t).ask("lab"))
	wantErr(t, "third from the same /64", err, fault.Exhausted, access.MessageTooManyRequests)
	if !failed {
		t.Fatal("a request past the bound was not counted as failed")
	}
	if _, err, _ := e.requestKey("[2001:db8:1:3::1]:1", newAsker(t).ask("lab")); err != nil {
		t.Fatalf("another /64: %v", err)
	}
	e.clock.Set(e.clock.Now().Add(time.Hour))
	if _, err, _ := e.requestKey("[2001:db8:1:2::1]:1", newAsker(t).ask("lab")); err != nil {
		t.Fatalf("the same /64 an hour later: %v", err)
	}
	local := askFacts(methodAsk, "")
	local.Local = true
	for i := range 4 {
		if _, err := e.access.RequestKey(access.KeylessCall(e.ctx, access.LocalOperator("501"), local), local, newAsker(t).ask("lab")); err != nil {
			t.Fatalf("local request %d: %v", i, err)
		}
	}
}

// TestRequestKeyInvalid guards that a request the master's rule refuses
// (an admin role, a hash that is not 32 bytes or is the empty secret's, a
// holder missing) is Invalid, counted as failed, and makes nothing.
func TestRequestKeyInvalid(t *testing.T) {
	e := newAskEnv(t)
	a := newAsker(t)
	empty := secret.HashAPISecret("")
	for name, change := range map[string]func(*access.KeyAsk){
		"admin":       func(k *access.KeyAsk) { k.Role = master.RoleAdmin },
		"short hash":  func(k *access.KeyAsk) { k.Hash = k.Hash[:31] },
		"empty hash":  func(k *access.KeyAsk) { k.Hash = empty[:] },
		"no holder":   func(k *access.KeyAsk) { k.Holder = "" },
		"long reason": func(k *access.KeyAsk) { k.Justification = strings.Repeat("x", 501) },
	} {
		ask := a.ask("other")
		change(&ask)
		_, err, failed := e.requestKey("192.0.2.9:1", ask)
		wantErr(t, name, err, fault.Invalid, "")
		if !failed {
			t.Errorf("%s: not counted as failed", name)
		}
	}
	if len(e.stored.reqs) != 0 {
		t.Fatalf("requests handed to the master: %d", len(e.stored.reqs))
	}
}

// TestKeyRequestStatus guards the status call: a correct poll answers the
// state and the asked code and is never counted; one sooner than five
// seconds is slow_down, not counted; an unknown id and a wrong secret get
// the same answer, expired, each counted and each costing one comparison
// of a secret with a hash; a value not of a key's form is refused as no
// key.
func TestKeyRequestStatus(t *testing.T) {
	e := newAskEnv(t)
	verified := access.CountVerifications(e.access)
	a := newAsker(t)
	got, err, _ := e.requestKey("192.0.2.7:51000", a.ask("lab"))
	if err != nil {
		t.Fatal(err)
	}
	st, err, failed := e.status(a.key(got.ID))
	if err != nil || failed || st.State != master.RequestPending || st.Code != got.Code || st.Tenant != "lab" || st.Role != master.RoleReader {
		t.Fatalf("correct poll: %+v, %v, failed %v", st, err, failed)
	}
	_, err, failed = e.status(a.key(got.ID))
	wantErr(t, "poll within 5 seconds", err, fault.Exhausted, access.MessageSlowDown)
	if failed {
		t.Fatal("slow_down was counted as failed")
	}
	e.clock.Set(e.clock.Now().Add(access.KeyRequestPollInterval))
	if st, err, failed = e.status(a.key(got.ID)); err != nil || failed || st.State != master.RequestPending {
		t.Fatalf("poll after 5 seconds: %+v, %v, failed %v", st, err, failed)
	}

	before := verified()
	unknown, err, failedUnknown := e.status(a.key("ZZZZZZZZZZZZ"))
	if err != nil {
		t.Fatal(err)
	}
	afterUnknown := verified()
	wrong, err, failedWrong := e.status(newAsker(t).key(got.ID))
	if err != nil {
		t.Fatal(err)
	}
	if unknown != wrong || unknown.State != master.RequestExpired || unknown.Code != "" {
		t.Fatalf("unknown %+v and wrong secret %+v: want one answer, expired", unknown, wrong)
	}
	if !failedUnknown || !failedWrong {
		t.Fatalf("counted: unknown %v, wrong secret %v; want both", failedUnknown, failedWrong)
	}
	if afterUnknown-before != 1 || verified()-afterUnknown != 1 {
		t.Fatalf("comparisons: unknown %d, wrong secret %d; want one each", afterUnknown-before, verified()-afterUnknown)
	}
	for _, bad := range []string{"", "not-a-key", got.ID} {
		_, err, failed := e.status(bad)
		wantErr(t, "status with "+bad, err, fault.Unauthenticated, access.MessageUnauthenticated)
		if !failed {
			t.Errorf("status with %q not counted as failed", bad)
		}
	}
}

// TestKeyRequestStatusPollsFolded guards that a waiting asker's polls,
// answered the same every five seconds, write one entry a minute, with the
// count of those folded, rather than one each.
func TestKeyRequestStatusPollsFolded(t *testing.T) {
	e := newAskEnv(t)
	a := newAsker(t)
	got, err, _ := e.requestKey("192.0.2.7:51000", a.ask("lab"))
	if err != nil {
		t.Fatal(err)
	}
	e.reset()
	for range 13 {
		if _, err, _ := e.status(a.key(got.ID)); err != nil {
			t.Fatal(err)
		}
		e.clock.Set(e.clock.Now().Add(access.KeyRequestPollInterval))
	}
	_, entries := e.recorded()
	if len(entries) != 2 || entries[1].Details[access.DetailRepeated] != "11" {
		t.Fatalf("entries of 13 polls over 65 seconds: %+v; want two, the second folding 11", entries)
	}
}
