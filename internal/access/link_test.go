// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// linkRoute is the route the tests' links name.
const linkRoute = "GET /tenants/{tenant}/instances/{patient}/{study}/{series}/{instance}"

// linkTarget is the target the tests' links name, in the tenant "lab".
var linkTarget = access.LinkTarget{Tenant: "lab", Path: "S1/E1/C1", Instance: "1.2.3", SHA256: strings.Repeat("ab", 32), Method: linkRoute}

// linkEnv is an env whose Access signs links with a new installation key.
func linkEnv(t *testing.T) *env {
	t.Helper()
	keys := testkit.InstallationKeys(t)
	return newEnv(t, func(c *access.Config) { c.Keys = keys })
}

// mint makes a link to target, ending in ttl, by the key k as a reader of
// lab.
func (e *env) mint(k testKey, target access.LinkTarget, ttl time.Duration) string {
	e.t.Helper()
	d := e.decide(access.APIKey(k.full), access.OnTenant("lab", master.RoleReader), "/nopacs.v1.DataService/MakeLinks")
	tok, err := e.access.MintLink(d, target, e.clock.Now().Add(ttl))
	if err != nil {
		e.t.Fatal(err)
	}
	return tok
}

// fetch checks a request for the link's route with token, as the server
// checks a fetch: Authenticate first, then Check with the path given as
// the request's target and its audit object.
func (e *env) fetch(token, tenantName, path string) (access.Decision, error) {
	f := facts(linkRoute)
	f.Object, f.Target = path, path
	cred, err := e.access.Authenticate(e.ctx, access.LinkToken(token), f)
	if err != nil {
		return access.Decision{}, err
	}
	return e.access.Check(e.ctx, cred, access.OnTenant(tenantName, master.RoleReader), f)
}

// lastReason returns the reason of the last audit entry recorded.
func (e *env) lastReason() string {
	e.t.Helper()
	_, entries := e.recorded()
	if len(entries) == 0 {
		e.t.Fatal("no audit entry recorded")
	}
	return entries[len(entries)-1].Reason
}

// TestLinkFetchIsTheKeysAsReader guards that a link's fetch is checked as
// the key that made it, holding at most reader whatever the key holds, and
// that the handler is told what the link names.
func TestLinkFetchIsTheKeysAsReader(t *testing.T) {
	e := linkEnv(t)
	k := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleAdmin))
	tok := e.mint(k, linkTarget, 10*time.Minute)
	d, err := e.fetch(tok, "lab", linkTarget.Path)
	if err != nil {
		t.Fatal(err)
	}
	l, ok := d.Principal().Link()
	if !ok || l.Target != linkTarget || l.KeyID != k.id {
		t.Fatalf("link = %+v, %v; want the target and key %s", l, ok, k.id)
	}
	if got := d.Principal().Role(master.TenantScope(e.lab.ID)); got != master.RoleReader {
		t.Errorf("an admin key's link holds %q, want reader", got)
	}
	if !strings.Contains(access.LinkToken(tok).String(), "link") || strings.Contains(access.LinkToken(tok).String(), tok) {
		t.Errorf("a link credential prints %q: it must say what it is and never hold the token", access.LinkToken(tok).String())
	}
}

// TestLinkRefusals guards each refusal of a link at its fetch: one past its
// end, one altered, one whose key was revoked or whose grant was removed,
// and one used for another tenant, object or route; each with its reason in
// the audit log.
func TestLinkRefusals(t *testing.T) {
	e := linkEnv(t)
	k := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleReader))
	tok := e.mint(k, linkTarget, 5*time.Minute)

	// Another tenant, object or route than the link names.
	e.reset()
	_, err := e.fetch(tok, "clinic", linkTarget.Path)
	wantErr(t, "another tenant", err, fault.Denied, access.MessageDenied)
	if got := e.lastReason(); got != "download link used for something it does not name" {
		t.Errorf("another tenant: reason %q", got)
	}
	_, err = e.fetch(tok, "lab", "S1/E1/C2")
	wantErr(t, "another series", err, fault.Denied, access.MessageDenied)
	// The audit object the link's series would have, but another path: an
	// object is cut and its invalid labels replaced, so two paths can share
	// one; the target never does.
	same := facts(linkRoute)
	same.Object, same.Target = linkTarget.Path, "S1/E1/C1x"
	cred, err := e.access.Authenticate(e.ctx, access.LinkToken(tok), same)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.access.Check(e.ctx, cred, access.OnTenant("lab", master.RoleReader), same)
	wantErr(t, "another path of the same object", err, fault.Denied, access.MessageDenied)
	f := facts("/nopacs.v1.DataService/ReadFiles")
	f.Object, f.Target = linkTarget.Path, linkTarget.Path
	cred, err = e.access.Authenticate(e.ctx, access.LinkToken(tok), f)
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.access.Check(e.ctx, cred, access.OnTenant("lab", master.RoleReader), f)
	wantErr(t, "another route", err, fault.Denied, access.MessageDenied)

	// An altered token: one byte of its signed part changed.
	b := []byte(tok)
	b[10] ^= 1
	if b[10] == '-' || b[10] == '_' {
		b[10] = 'A'
	}
	e.reset()
	_, err = e.fetch(string(b), "lab", linkTarget.Path)
	wantErr(t, "altered", err, fault.Unauthenticated, access.MessageUnauthenticated)
	if got := e.lastReason(); got != "download link not made by this server" {
		t.Errorf("altered: reason %q", got)
	}

	// The grant removed: the link fetches nothing.
	if _, err := e.master.UnsetGrant(e.ctx, k.id, master.TenantScope(e.lab.ID), e.setupEntry(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	_, err = e.fetch(tok, "lab", linkTarget.Path)
	wantErr(t, "grant removed", err, fault.Denied, access.MessageDenied)

	// The key revoked.
	k2 := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleReader))
	tok2 := e.mint(k2, linkTarget, 5*time.Minute)
	if _, err := e.fetch(tok2, "lab", linkTarget.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := e.master.RevokeKey(e.ctx, k2.id, t0, e.setupEntry(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	e.reset()
	_, err = e.fetch(tok2, "lab", linkTarget.Path)
	wantErr(t, "revoked", err, fault.Unauthenticated, access.MessageUnauthenticated)
	if got := e.lastReason(); got != "key revoked" {
		t.Errorf("revoked: reason %q", got)
	}

	// Past its end.
	k3 := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleReader))
	tok3 := e.mint(k3, linkTarget, time.Minute)
	e.clock.Set(t0.Add(time.Minute))
	e.reset()
	_, err = e.fetch(tok3, "lab", linkTarget.Path)
	wantErr(t, "expired", err, fault.Unauthenticated, access.MessageUnauthenticated)
	if got := e.lastReason(); got != "download link expired" {
		t.Errorf("expired: reason %q", got)
	}
}

// TestLinkMinting guards who may make a link and for how long: a key, for
// up to fifteen minutes; never the local operator, which has no key to
// revoke, nor a caller that presented a link; and no link is accepted by an
// installation without a key to check it.
func TestLinkMinting(t *testing.T) {
	e := linkEnv(t)
	k := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleReader))
	d := e.decide(access.APIKey(k.full), access.OnTenant("lab", master.RoleReader), "/nopacs.v1.DataService/MakeLinks")
	if _, err := e.access.MintLink(d, linkTarget, t0.Add(access.MaxLinkLifetime+time.Second)); fault.KindOf(err) != fault.Invalid {
		t.Errorf("past fifteen minutes: err = %v, want Invalid", err)
	}
	if _, err := e.access.MintLink(d, linkTarget, t0); fault.KindOf(err) != fault.Invalid {
		t.Errorf("ending now: err = %v, want Invalid", err)
	}
	if _, err := e.access.MintLink(e.admin("/nopacs.v1.DataService/MakeLinks"), linkTarget, t0.Add(time.Minute)); fault.KindOf(err) != fault.Precondition {
		t.Errorf("local operator: err = %v, want Precondition", err)
	}
	tok := e.mint(k, linkTarget, time.Minute)
	ld, err := e.fetch(tok, "lab", linkTarget.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.access.MintLink(ld, linkTarget, t0.Add(time.Minute)); fault.KindOf(err) != fault.Denied {
		t.Errorf("a link's caller: err = %v, want Denied", err)
	}

	// Another installation's key, or none, accepts no link of this one.
	other := linkEnv(t)
	other.key(time.Time{})
	if _, err := other.fetch(tok, "lab", linkTarget.Path); fault.KindOf(err) != fault.Unauthenticated {
		t.Errorf("another installation: err = %v, want Unauthenticated", err)
	}
	none := newEnv(t)
	if _, err := none.fetch(tok, "lab", linkTarget.Path); fault.KindOf(err) != fault.Unauthenticated {
		t.Errorf("no installation key: err = %v, want Unauthenticated", err)
	}
}

// TestLinkEndsWithItsKeyVersion guards a link over a rotation: one signed
// under the key file's version 1 opens while that is the newest, and is
// refused once version 2 exists, though it has time left and the file still
// holds version 1. Whoever saw the old file can sign one like it in the name
// of any key.
func TestLinkEndsWithItsKeyVersion(t *testing.T) {
	lines := map[uint32]string{}
	before := keyFileOf(t, lines, 1)
	e := newEnv(t, func(c *access.Config) { c.Keys = before })
	k := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleReader))
	tok := e.mint(k, linkTarget, 10*time.Minute)
	if _, err := e.fetch(tok, "lab", linkTarget.Path); err != nil {
		t.Fatalf("before the rotation: %v", err)
	}

	after := keyFileOf(t, lines, 1, 2)
	restarted, err := access.New(access.Config{Store: e.store, Keys: after, Clock: e.clock.Now, NewID: ids("restarted"),
		Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restarted.Close(context.Background()) })
	e.access = restarted
	_, err = e.fetch(tok, "lab", linkTarget.Path)
	if fault.KindOf(err) != fault.Unauthenticated {
		t.Errorf("a link signed under version 1, once version 2 exists: %v, want it refused", err)
	}
	if _, err := e.fetch(e.mint(k, linkTarget, 10*time.Minute), "lab", linkTarget.Path); err != nil {
		t.Errorf("a link made after the rotation: %v", err)
	}
}
