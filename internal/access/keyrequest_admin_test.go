// SPDX-License-Identifier: Apache-2.0

package access_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// audit flushes the audit writer and returns every entry the master holds.
func (e *askEnv) audit() []master.AuditEntry {
	e.t.Helper()
	e.flush()
	var all []master.AuditEntry
	cursor := ""
	for {
		page, next, err := e.master.ListAudit(e.ctx, master.AuditFilter{}, master.Page{Cursor: cursor, Limit: master.MaxPageLimit})
		if err != nil {
			e.t.Fatal(err)
		}
		all = append(all, page...)
		if next == "" {
			return all
		}
		cursor = next
	}
}

// pending makes a request on lab and returns its asker and answer.
func (e *askEnv) pending(remote string) (asker, access.AskedKey) {
	e.t.Helper()
	a := newAsker(e.t)
	got, err, _ := e.requestKey(remote, a.ask("lab"))
	if err != nil {
		e.t.Fatal(err)
	}
	return a, got
}

// maskedAdmin stores a masked key holding admin on the installation and
// returns its whole key.
func (e *askEnv) maskedAdmin() string {
	e.t.Helper()
	made, err := secret.MakeAPIKey()
	if err != nil {
		e.t.Fatal(err)
	}
	k := master.Key{ID: made.ID, Hash: made.Hash[:], Holder: "agent", Created: t0.Add(-time.Hour), Masked: true}
	if err := e.master.CreateKey(e.ctx, k, e.setupEntry(), master.LocalOperator()); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.master.SetGrant(e.ctx, master.Grant{KeyID: made.ID, Scope: master.Installation, Role: master.RoleAdmin}, e.setupEntry(), master.LocalOperator()); err != nil {
		e.t.Fatal(err)
	}
	return made.Key()
}

// TestApproveKeyRequest guards an approval: the code is taken whatever its
// case and dashes, the key made has the request's id and works with the
// asker's whole key, the asker sees it approved, and a second approval is
// refused as a decision already made.
func TestApproveKeyRequest(t *testing.T) {
	e := newAskEnv(t)
	a, got := e.pending("192.0.2.7:51000")
	d := e.admin("ApproveKeyRequest")
	typed := strings.ToLower(strings.ReplaceAll(got.Code, "-", " "))
	k, err := e.access.ApproveKeyRequest(e.ctx, d, access.RequestApproval{ID: got.ID, Code: typed, ExpireAfter: 24 * time.Hour})
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if k.ID != got.ID || k.Hash != nil || !k.Expires.Equal(e.clock.Now().Add(24*time.Hour)) {
		t.Fatalf("key %+v", k)
	}
	if _, err := e.access.Check(e.ctx, access.APIKey(a.key(got.ID)), access.OnTenant("lab", master.RoleReader), facts("GetTenant")); err != nil {
		t.Fatalf("the approved key on lab: %v", err)
	}
	if st, err, _ := e.status(a.key(got.ID)); err != nil || st.State != master.RequestApproved || st.Code != "" {
		t.Fatalf("status after approval: %+v, %v", st, err)
	}
	_, err = e.access.ApproveKeyRequest(e.ctx, e.admin("ApproveKeyRequest"), access.RequestApproval{ID: got.ID, Code: got.Code})
	wantErr(t, "second approval", err, fault.Precondition, "")
}

// TestApproveDefaultLifetime guards that an approval naming no lifetime
// gives the installation's key.default-lifetime, held to key.max-lifetime,
// and that one past key.max-lifetime is Invalid.
func TestApproveDefaultLifetime(t *testing.T) {
	e := newAskEnv(t)
	e.set(settings.KeyMaxLifetime, "30d")
	_, got := e.pending("192.0.2.7:1")
	_, err := e.access.ApproveKeyRequest(e.ctx, e.admin("ApproveKeyRequest"), access.RequestApproval{ID: got.ID, Code: got.Code, ExpireAfter: 31 * 24 * time.Hour})
	wantErr(t, "past key.max-lifetime", err, fault.Invalid, "")
	k, err := e.access.ApproveKeyRequest(e.ctx, e.admin("ApproveKeyRequest"), access.RequestApproval{ID: got.ID, Code: got.Code})
	if err != nil {
		t.Fatal(err)
	}
	if want := e.clock.Now().Add(30 * 24 * time.Hour); !k.Expires.Equal(want) {
		t.Fatalf("expires %v, want %v: key.default-lifetime 90d held to key.max-lifetime 30d", k.Expires, want)
	}
}

// TestApproveWrongCode guards that a wrong code is answered as the
// master's Precondition with ErrWrongCode and leaves the master's one entry
// for the call, never a second one here, and that the fifth wrong code
// refuses the request.
func TestApproveWrongCode(t *testing.T) {
	e := newAskEnv(t)
	_, got := e.pending("192.0.2.7:1")
	wrong := "BBBB-BBBB"
	if wrong == got.Code {
		wrong = "CCCC-CCCC"
	}
	for i := 1; i <= access.MaxWrongRequestCodes; i++ {
		e.reset()
		before := len(e.audit())
		d := e.admin("ApproveKeyRequest")
		_, err := e.access.ApproveKeyRequest(e.ctx, d, access.RequestApproval{ID: got.ID, Code: wrong})
		if !errors.Is(err, master.ErrWrongCode) || fault.KindOf(err) != fault.Precondition {
			t.Fatalf("wrong code %d: %v", i, err)
		}
		if n := len(e.audit()) - before; n != 1 {
			t.Fatalf("wrong code %d wrote %d entries; want the master's one", i, n)
		}
	}
	r, err := e.master.KeyRequest(e.ctx, got.ID)
	if err != nil || r.State != master.RequestRefused || r.Reason != master.ReasonTooManyWrongCodes {
		t.Fatalf("after %d wrong codes: %+v, %v", access.MaxWrongRequestCodes, r, err)
	}
}

// TestApproveTenantNoLongerListed guards that a request whose tenant was
// taken out of key.request.tenants since it was made is not approved, even
// at once, while the settings of key requests this package keeps for a few
// seconds still list it: the approval's own transaction reads the list.
func TestApproveTenantNoLongerListed(t *testing.T) {
	e := newAskEnv(t)
	_, got := e.pending("192.0.2.7:1")
	// The clock is not moved: the list read for the request above is still
	// the one this package keeps.
	if err := e.master.SetSetting(e.ctx, settings.KeyRequestTenants, "clinic", e.setupEntry(), master.LocalOperator()); err != nil {
		t.Fatal(err)
	}
	_, err := e.access.ApproveKeyRequest(e.ctx, e.admin("ApproveKeyRequest"), access.RequestApproval{ID: got.ID, Code: got.Code})
	wantErr(t, "tenant no longer listed", err, fault.Precondition, master.ReasonTenantNotListed)
	if r, _ := e.master.KeyRequest(e.ctx, got.ID); r.State != master.RequestPending {
		t.Fatalf("state %s, want pending", r.State)
	}
	if _, err := e.master.Key(e.ctx, got.ID); fault.KindOf(err) != fault.NotFound {
		t.Fatalf("a key exists for the request whose tenant is no longer listed (%v)", err)
	}
}

// TestDecidersAreInstallationAdminsNotMasked guards that a tenant's admin
// and a masked admin of the installation are refused listing, approving,
// refusing and refusing every request, the masked one with its own
// message, recorded as refused, and nothing changes.
func TestDecidersAreInstallationAdminsNotMasked(t *testing.T) {
	e := newAskEnv(t)
	_, got := e.pending("192.0.2.7:1")
	tenantAdmin := e.key(time.Time{}, on(master.TenantScope(e.lab.ID), master.RoleAdmin))
	masked := e.maskedAdmin()
	callers := []struct {
		name    string
		d       access.Decision
		message string
	}{
		{"tenant admin", e.decide(access.APIKey(tenantAdmin.full), access.Authenticated(), "KeyRequests"), access.MessageDenied},
		{"masked admin", e.decide(access.APIKey(masked), access.OnInstallation(master.RoleAdmin), "KeyRequests"), access.MessageMaskedDecision},
	}
	for _, c := range callers {
		_, _, err := e.access.ListKeyRequests(e.ctx, c.d, access.RequestFilter{}, master.Page{})
		wantErr(t, c.name+" list", err, fault.Denied, c.message)
		_, err = e.access.ApproveKeyRequest(e.ctx, c.d, access.RequestApproval{ID: got.ID, Code: got.Code})
		wantErr(t, c.name+" approve", err, fault.Denied, c.message)
		err = e.access.RefuseKeyRequest(e.ctx, c.d, got.ID, "no")
		wantErr(t, c.name+" refuse", err, fault.Denied, c.message)
		_, err = e.access.RefusePendingKeyRequests(e.ctx, c.d, "", "no")
		wantErr(t, c.name+" refuse all", err, fault.Denied, c.message)
	}
	if r, _ := e.master.KeyRequest(e.ctx, got.ID); r.State != master.RequestPending {
		t.Fatalf("state %s, want pending", r.State)
	}
	refused := 0
	for _, en := range e.audit() {
		if en.Outcome == master.OutcomeRefused && (en.KeyID == tenantAdmin.id || en.Details[access.DetailMasked] == "true") {
			refused++
		}
	}
	if refused != 8 {
		t.Fatalf("refused entries: %d, want 8", refused)
	}
}

// TestListAndRefuseKeyRequests guards the admin's list (no hash, no code
// digest; a tenant by name) and the two refusals: the asker sees the
// reason, and refusing every pending request on a tenant leaves the other
// tenants' requests.
func TestListAndRefuseKeyRequests(t *testing.T) {
	e := newAskEnv(t)
	e.set(settings.KeyRequestTenants, "lab,clinic")
	a, one := e.pending("192.0.2.1:1")
	_, two := e.pending("192.0.2.2:1")
	other, err, _ := e.requestKey("192.0.2.3:1", newAsker(t).ask("clinic"))
	if err != nil {
		t.Fatal(err)
	}
	reqs, _, err := e.access.ListKeyRequests(e.ctx, e.admin("ListKeyRequests"), access.RequestFilter{Tenant: "lab"}, master.Page{})
	if err != nil || len(reqs) != 2 {
		t.Fatalf("list on lab: %d, %v", len(reqs), err)
	}
	for _, r := range reqs {
		if r.Hash != nil || r.CodeHash != nil {
			t.Fatalf("a listed request carries a hash: %+v", r)
		}
	}
	_, _, err = e.access.ListKeyRequests(e.ctx, e.admin("ListKeyRequests"), access.RequestFilter{Tenant: "nowhere"}, master.Page{})
	wantErr(t, "list on an unknown tenant", err, fault.NotFound, access.MessageNoTenant)
	if err := e.access.RefuseKeyRequest(e.ctx, e.admin("RefuseKeyRequest"), one.ID, "ask your lab lead"); err != nil {
		t.Fatal(err)
	}
	if st, _, _ := e.status(a.key(one.ID)); st.State != master.RequestRefused || st.Reason != "ask your lab lead" {
		t.Fatalf("status after refusal: %+v", st)
	}
	n, err := e.access.RefusePendingKeyRequests(e.ctx, e.admin("RefusePendingKeyRequests"), "lab", "flood")
	if err != nil || n != 1 {
		t.Fatalf("refuse all on lab: %d, %v", n, err)
	}
	for id, want := range map[string]master.KeyRequestState{two.ID: master.RequestRefused, other.ID: master.RequestPending} {
		if r, _ := e.master.KeyRequest(e.ctx, id); r.State != want {
			t.Fatalf("request %s: %s, want %s", id, r.State, want)
		}
	}
}

// TestSweepKeyRequests guards the sweep: a request past its expiry is
// marked expired, and an hour after it ended it is removed, its asker then
// answered expired as for any unknown request.
func TestSweepKeyRequests(t *testing.T) {
	e := newAskEnv(t)
	a, got := e.pending("192.0.2.7:1")
	e.clock.Set(got.Expires)
	access.SweepKeyRequests(e.access)
	if r, err := e.master.KeyRequest(e.ctx, got.ID); err != nil || r.State != master.RequestExpired {
		t.Fatalf("after its expiry: %+v, %v", r, err)
	}
	e.clock.Set(got.Expires.Add(time.Hour + time.Second))
	access.SweepKeyRequests(e.access)
	if _, err := e.master.KeyRequest(e.ctx, got.ID); fault.KindOf(err) != fault.NotFound {
		t.Fatalf("an hour after: %v, want NotFound", err)
	}
	if st, err, failed := e.status(a.key(got.ID)); err != nil || st.State != master.RequestExpired || !failed {
		t.Fatalf("status of a removed request: %+v, %v, failed %v", st, err, failed)
	}
}

// TestRequestCodeIsKeyed guards the code's secrecy at rest: what the
// master is handed is neither the code nor its plain SHA-256 in any
// spelling, an installation with another key file makes another digest of
// the same code, so a copy of the database without the key file cannot
// confirm a guess, and the digest of the code as typed matches.
func TestRequestCodeIsKeyed(t *testing.T) {
	e := newAskEnv(t)
	_, got := e.pending("192.0.2.7:1")
	stored := e.stored.reqs[0].CodeHash
	plain := strings.ReplaceAll(got.Code, "-", "")
	for _, guess := range []string{got.Code, plain, strings.ToLower(plain)} {
		sum := sha256.Sum256([]byte(guess))
		if bytes.Equal(stored, sum[:]) || bytes.Contains(stored, []byte(guess)) {
			t.Fatalf("the stored digest is the code %q or its SHA-256", guess)
		}
	}
	elsewhere := newEnv(t, func(c *access.Config) { c.Keys = testkit.InstallationKeys(t) })
	theirs, err := access.CodeDigest(elsewhere.access, got.Code)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(theirs, stored) {
		t.Fatal("another key file confirms the code")
	}
	ours, err := access.CodeDigest(e.access, strings.ToLower(got.Code))
	if err != nil || !bytes.Equal(ours, stored) {
		t.Fatalf("the code as typed does not match its digest: %v", err)
	}
}

// TestKeyRequestsLeakNothing guards that a whole run (requests, polls,
// wrong secrets, wrong codes, an approval, a refusal, a sweep) leaves no
// secret, no hash of one in hexadecimal or base64, and no code with or
// without its dash, in any log line, event or audit entry.
func TestKeyRequestsLeakNothing(t *testing.T) {
	e := newAskEnv(t)
	a, got := e.pending("192.0.2.7:1")
	b, refused := e.pending("192.0.2.8:1")
	_, _, _ = e.status(a.key(got.ID))
	_, _, _ = e.status(a.key(got.ID))
	_, _, _ = e.status(newAsker(t).key(got.ID))
	_, _ = e.access.ApproveKeyRequest(e.ctx, e.admin("ApproveKeyRequest"), access.RequestApproval{ID: got.ID, Code: "BBBB-CCCC"})
	if _, err := e.access.ApproveKeyRequest(e.ctx, e.admin("ApproveKeyRequest"), access.RequestApproval{ID: got.ID, Code: got.Code}); err != nil {
		t.Fatal(err)
	}
	if err := e.access.RefuseKeyRequest(e.ctx, e.admin("RefuseKeyRequest"), refused.ID, "no"); err != nil {
		t.Fatal(err)
	}
	e.clock.Set(e.clock.Now().Add(10 * time.Hour))
	access.SweepKeyRequests(e.access)

	var words []string
	for _, s := range []asker{a, b} {
		words = append(words, s.secret, hex.EncodeToString(s.hash), base64.StdEncoding.EncodeToString(s.hash),
			base64.RawURLEncoding.EncodeToString(s.hash))
	}
	for _, code := range []string{got.Code, refused.Code} {
		words = append(words, code, strings.ReplaceAll(code, "-", ""))
	}
	var seen strings.Builder
	for _, en := range e.audit() {
		fmt.Fprintf(&seen, "%+v\n", en)
	}
	for _, ev := range e.raised() {
		fmt.Fprintf(&seen, "%+v\n", ev)
	}
	e.logMu.Lock()
	seen.WriteString(e.log.String())
	e.logMu.Unlock()
	all := seen.String()
	if !strings.Contains(all, got.ID) {
		t.Fatal("the run left no trace of the request at all; the search proves nothing")
	}
	for _, w := range words {
		if strings.Contains(all, w) {
			t.Fatalf("%q found in the logs, events or audit", w)
		}
	}
}
