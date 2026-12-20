// SPDX-License-Identifier: Apache-2.0

package mastertest

import (
	"crypto/sha256"
	"errors"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// requestBounds are the limits of pending requests the tests make requests
// under, unless a test names its own.
var requestBounds = master.KeyRequestBounds{PerTenant: 20, Total: 100}

// requestLife is how long a test's request waits for a decision.
const requestLife = 8 * time.Hour

// digest returns the SHA-256 of text, as a key's or a code's hash.
func digest(text string) []byte {
	h := sha256.Sum256([]byte(text))
	return h[:]
}

// keyRequest returns a new valid request on the tenant tenantID, made at T0:
// its hash is the digest of its id and "secret", its code's digest the
// digest of its id, so each test can give the right code and a wrong one.
func (e *env) keyRequest(tenantID string) master.KeyRequest {
	id := e.id("q")
	return master.KeyRequest{
		ID: id, Hash: digest(id + " secret"), Holder: "asker " + id, TenantID: tenantID, Role: master.RoleOperator,
		Justification: "to read the lab's studies", CodeHash: digest(id), CodeVersion: 1, Address: "198.51.100.7",
		Created: T0, Expires: T0.Add(requestLife),
	}
}

// mustRequest makes a request on tenantID and returns it.
func (e *env) mustRequest(tenantID string) master.KeyRequest {
	e.Helper()
	r := e.keyRequest(tenantID)
	e.ok("CreateKeyRequest", e.s.CreateKeyRequest(e.ctx, r, requestBounds, e.audit()))
	return r
}

// approval returns the approval of r with its right code, a minute after it
// was made, the key ending in thirty days.
func approval(r master.KeyRequest) master.KeyApproval {
	return master.KeyApproval{ID: r.ID, CodeHash: digest(r.ID), Expires: T0.Add(30 * 24 * time.Hour), Now: T0.Add(time.Minute), MaxWrongCodes: 5}
}

// listRequestTenants sets the installation's key.request.tenants to names,
// the tenants requests may be approved on.
func (e *env) listRequestTenants(names ...string) {
	e.Helper()
	e.ok("SetSetting "+master.RequestTenantSetting, e.s.SetSetting(e.ctx, master.RequestTenantSetting, strings.Join(names, ","), e.audit(), master.LocalOperator()))
}

// request reads the request id, failing the test when it cannot.
func (e *env) request(id string) master.KeyRequest {
	e.Helper()
	r, err := e.s.KeyRequest(e.ctx, id)
	e.ok("KeyRequest "+id, err)
	return r
}

// wantState fails unless the request id is in state.
func (e *env) wantState(what, id string, state master.KeyRequestState) {
	e.Helper()
	if got := e.request(id).State; got != state {
		e.Errorf("%s: the request is %s, want %s", what, got, state)
	}
}

// noKey fails when a key with the id exists.
func (e *env) noKey(what, id string) {
	e.Helper()
	if _, err := e.s.Key(e.ctx, id); fault.KindOf(err) != fault.NotFound {
		e.Errorf("%s: a key %s exists (%v), want none", what, id, err)
	}
}

// testKeyRequests guards a request read back exactly, with its tenant's
// name and never its code's digest; the list by state and tenant, in order
// of creation, with cursors bound to the filter; and the refusals of an
// unknown id and of a whole key given as an id, which is never repeated.
func testKeyRequests(e *env) {
	lab, clinic := e.mustTenant("lab"), e.mustTenant("clinic")
	r := e.keyRequest(lab.ID)
	r.Masked, r.Holder, r.Justification = true, "Zoë 山田", strings.Repeat("ß", master.MaxJustificationLength/2)
	// The highest version a code may be made with, so a driver that stored
	// it in fewer bits, or signed where it must not, reads it back wrong.
	r.CodeVersion = master.MaxCodeVersion
	audit := e.audit()
	e.ok("CreateKeyRequest", e.s.CreateKeyRequest(e.ctx, r, requestBounds, audit))
	if !e.auditIDs()[audit.ID] {
		e.Error("CreateKeyRequest wrote no audit entry")
	}
	got := e.request(r.ID)
	if got.ID != r.ID || string(got.Hash) != string(r.Hash) || got.Holder != r.Holder || got.TenantID != lab.ID || got.TenantName != "lab" ||
		got.Role != r.Role || !got.Masked || got.Justification != r.Justification || got.Address != r.Address || got.State != master.RequestPending ||
		got.WrongCodes != 0 || got.DecidedBy != "" || !got.DecidedAt.IsZero() || got.Reason != "" || got.CodeVersion != r.CodeVersion {
		e.Errorf("KeyRequest = %+v, want %+v pending", got, r)
	}
	if !SameTime(got.Created, r.Created) || !SameTime(got.Expires, r.Expires) {
		e.Errorf("times %v %v, want %v %v", got.Created, got.Expires, r.Created, r.Expires)
	}
	if got.CodeHash != nil {
		e.Error("KeyRequest returned the code's digest; no read returns it")
	}

	others := []master.KeyRequest{e.mustRequest(clinic.ID), e.mustRequest(lab.ID), e.mustRequest(lab.ID)}
	e.ok("RefuseKeyRequest", e.s.RefuseKeyRequest(e.ctx, others[2].ID, "not known here", T0.Add(time.Minute), e.audit(), master.LocalOperator()))
	for _, c := range []struct {
		name   string
		filter master.KeyRequestFilter
		want   []string
	}{
		{"every request", master.KeyRequestFilter{}, []string{r.ID, others[0].ID, others[1].ID, others[2].ID}},
		{"pending", master.KeyRequestFilter{State: master.RequestPending}, []string{r.ID, others[0].ID, others[1].ID}},
		{"on lab", master.KeyRequestFilter{TenantID: lab.ID}, []string{r.ID, others[1].ID, others[2].ID}},
		{"refused on lab", master.KeyRequestFilter{State: master.RequestRefused, TenantID: lab.ID}, []string{others[2].ID}},
		{"approved", master.KeyRequestFilter{State: master.RequestApproved}, nil},
	} {
		var ids []string
		page := master.Page{Limit: 1}
		for range 10 {
			list, next, err := e.s.ListKeyRequests(e.ctx, c.filter, page)
			e.ok("ListKeyRequests "+c.name, err)
			for _, x := range list {
				ids = append(ids, x.ID)
				if x.CodeHash != nil {
					e.Errorf("ListKeyRequests %s returned a code's digest", c.name)
				}
			}
			if next == "" {
				break
			}
			page.Cursor = next
		}
		if strings.Join(ids, ",") != strings.Join(c.want, ",") {
			e.Errorf("ListKeyRequests %s = %v, want %v", c.name, ids, c.want)
		}
	}
	_, cursor, err := e.s.ListKeyRequests(e.ctx, master.KeyRequestFilter{}, master.Page{Limit: 1})
	e.ok("ListKeyRequests", err)
	_, _, err = e.s.ListKeyRequests(e.ctx, master.KeyRequestFilter{State: master.RequestPending}, master.Page{Limit: 1, Cursor: cursor})
	e.wantKind("a cursor used with another filter", err, fault.Invalid)
	_, _, err = e.s.ListKeyRequests(e.ctx, master.KeyRequestFilter{State: "waiting"}, master.Page{Limit: 1})
	e.wantKind("a state that is not one of the four", err, fault.Invalid)

	_, err = e.s.KeyRequest(e.ctx, "nope")
	e.wantKind("KeyRequest, unknown", err, fault.NotFound)
	whole := "nopacs_" + r.ID + "_" + strings.Repeat("x", 44)
	_, err = e.s.KeyRequest(e.ctx, whole)
	e.wantKind("KeyRequest of a whole key", err, fault.Invalid)
	if err != nil && strings.Contains(err.Error(), whole) {
		e.Error("the refusal of a whole key given as an id repeats it")
	}
}

// testKeyRequestBounds guards what a request may hold and the store's
// limits: each bound at its edge and past it, the hash of an empty secret,
// admin asked, an id a key or another request holds, an unknown tenant, a
// hash another request holds, and the counts of pending requests on a
// tenant and in all, past which a request is Exhausted; a request past its
// expiry is no longer counted, and a refused request writes no entry.
func testKeyRequestBounds(e *env) {
	lab, clinic := e.mustTenant("lab"), e.mustTenant("clinic")
	edges := []struct {
		name string
		edit func(*master.KeyRequest)
		kind fault.Kind // fault.Internal stands for no error
	}{
		{"a holder of 256 bytes", func(r *master.KeyRequest) { r.Holder = strings.Repeat("ß", 128) }, fault.Internal},
		{"a holder of 257 bytes", func(r *master.KeyRequest) { r.Holder = strings.Repeat("ß", 128) + "x" }, fault.Invalid},
		{"no holder", func(r *master.KeyRequest) { r.Holder = "" }, fault.Invalid},
		{"a justification of 500 bytes", func(r *master.KeyRequest) { r.Justification = strings.Repeat("j", 500) }, fault.Internal},
		{"a justification of 501 bytes", func(r *master.KeyRequest) { r.Justification = strings.Repeat("j", 501) }, fault.Invalid},
		{"a hash of 31 bytes", func(r *master.KeyRequest) { r.Hash = r.Hash[:31] }, fault.Invalid},
		{"the hash of an empty secret", func(r *master.KeyRequest) { r.Hash = digest("") }, fault.Invalid},
		{"a code digest of 31 bytes", func(r *master.KeyRequest) { r.CodeHash = r.CodeHash[:31] }, fault.Invalid},
		{"admin asked", func(r *master.KeyRequest) { r.Role = master.RoleAdmin }, fault.Invalid},
		{"no role", func(r *master.KeyRequest) { r.Role = "" }, fault.Invalid},
		{"an id of 13 characters", func(r *master.KeyRequest) { r.ID = "q123456789012" }, fault.Invalid},
		{"an expiry at its creation", func(r *master.KeyRequest) { r.Expires = r.Created }, fault.Invalid},
		{"a request already decided", func(r *master.KeyRequest) { r.State = master.RequestApproved }, fault.Invalid},
		{"an unknown tenant", func(r *master.KeyRequest) { r.TenantID = "no-such-tenant" }, fault.NotFound},
	}
	for _, c := range edges {
		r := e.keyRequest(lab.ID)
		c.edit(&r)
		audit := e.audit()
		err := e.s.CreateKeyRequest(e.ctx, r, requestBounds, audit)
		if c.kind == fault.Internal {
			e.ok(c.name, err)
			continue
		}
		e.wantKind(c.name, err, c.kind)
		if e.auditIDs()[audit.ID] {
			e.Errorf("%s: the refused request wrote its entry", c.name)
		}
	}

	held := e.mustRequest(lab.ID)
	again := e.keyRequest(lab.ID)
	again.Hash = held.Hash
	err := e.s.CreateKeyRequest(e.ctx, again, requestBounds, e.audit())
	e.wantKind("a hash another request holds", err, fault.Conflict)
	if !errors.Is(err, master.ErrKeyRequestHashTaken) {
		e.Errorf("a hash another request holds: %v, want ErrKeyRequestHashTaken in its chain", err)
	}
	if err != nil && strings.Contains(err.Error(), held.ID) {
		e.Error("the refusal of a taken hash names the request that holds it")
	}
	sameID := e.keyRequest(lab.ID)
	sameID.ID = held.ID
	e.wantKind("an id another request holds", e.s.CreateKeyRequest(e.ctx, sameID, requestBounds, e.audit()), fault.Conflict)
	k := e.mustKey()
	keyID := e.keyRequest(lab.ID)
	keyID.ID = k.ID
	e.wantKind("an id a key holds", e.s.CreateKeyRequest(e.ctx, keyID, requestBounds, e.audit()), fault.Conflict)

	// The bounds: two pending on a tenant, three in all, from none pending.
	_, err = e.s.RefusePendingKeyRequests(e.ctx, "", "a clean start", T0.Add(time.Minute), e.audit(), master.LocalOperator())
	e.ok("RefusePendingKeyRequests", err)
	tight := master.KeyRequestBounds{PerTenant: 2, Total: 3}
	first := e.keyRequest(lab.ID)
	for _, r := range []master.KeyRequest{first, e.keyRequest(lab.ID)} {
		e.ok("a request within the bounds", e.s.CreateKeyRequest(e.ctx, r, tight, e.audit()))
	}
	full := func(what, tenantID string) {
		e.Helper()
		audit := e.audit()
		err := e.s.CreateKeyRequest(e.ctx, e.keyRequest(tenantID), tight, audit)
		e.wantKind(what, err, fault.Exhausted)
		if !errors.Is(err, master.ErrKeyRequestsFull) {
			e.Errorf("%s: %v, want ErrKeyRequestsFull in its chain", what, err)
		}
		if e.auditIDs()[audit.ID] {
			e.Errorf("%s: the refused request wrote its entry", what)
		}
	}
	full("a third pending request on a tenant", lab.ID)
	e.ok("a first on another tenant", e.s.CreateKeyRequest(e.ctx, e.keyRequest(clinic.ID), tight, e.audit()))
	full("a fourth pending request in all", clinic.ID)
	e.ok("RefuseKeyRequest", e.s.RefuseKeyRequest(e.ctx, first.ID, "no", T0.Add(time.Minute), e.audit(), master.LocalOperator()))
	e.ok("a request once one is decided", e.s.CreateKeyRequest(e.ctx, e.keyRequest(lab.ID), tight, e.audit()))
	full("past the limit again", lab.ID)
	late := e.keyRequest(lab.ID)
	late.Created, late.Expires = T0.Add(requestLife), T0.Add(2*requestLife)
	e.ok("a request once the others' expiry passed", e.s.CreateKeyRequest(e.ctx, late, tight, e.audit()))
	e.wantKind("bounds of 0", e.s.CreateKeyRequest(e.ctx, e.keyRequest(lab.ID), master.KeyRequestBounds{}, e.audit()), fault.Invalid)
}

// testApproveKeyRequest guards an approval: the key made has the request's
// id and hash, the holder, role, expiry and masking the approval gives
// within what was asked, the one grant the key check reads, and its entry
// says the code matched; the request reads approved, decided by the key
// that approved it.
func testApproveKeyRequest(e *env) {
	lab := e.mustTenant("lab")
	e.listRequestTenants("lab")
	admin, by := e.adminKey()
	r := e.keyRequest(lab.ID)
	r.Masked = true
	e.ok("CreateKeyRequest", e.s.CreateKeyRequest(e.ctx, r, requestBounds, e.audit()))
	a := approval(r)
	a.Role, a.Holder = master.RoleReader, "the lab's reader"
	audit := e.audit()
	k, err := e.s.ApproveKeyRequest(e.ctx, a, audit, by)
	e.ok("ApproveKeyRequest", err)
	if k.ID != r.ID || k.Hash != nil || k.Holder != "the lab's reader" || !k.Masked || !SameTime(k.Expires, a.Expires) || !SameTime(k.Created, a.Now) {
		e.Errorf("ApproveKeyRequest = %+v, want the key %s without its hash, masked, held by the approval's holder", k, r.ID)
	}
	stored, err := e.s.Key(e.ctx, r.ID)
	e.ok("Key", err)
	if d := diffKey(stored, master.Key{ID: r.ID, Hash: r.Hash, Holder: a.Holder, Created: a.Now, Expires: a.Expires, Masked: true}); d != "" {
		e.Errorf("the approved key: %s", d)
	}
	roles, err := e.s.RolesFor(e.ctx, r.ID, "lab")
	e.ok("RolesFor", err)
	if roles.Tenant != master.RoleReader || roles.Installation != "" {
		e.Errorf("the approved key's roles %+v, want reader on lab and nothing on the installation", roles)
	}
	got := e.request(r.ID)
	if got.State != master.RequestApproved || got.DecidedBy != admin.ID || !SameTime(got.DecidedAt, a.Now) {
		e.Errorf("the approved request reads %+v, want approved by %s at %v", got, admin.ID, a.Now)
	}
	d := e.detailsOf(audit.ID)
	if d[master.DetailCode] != "matched" || d[master.DetailNewRole] != "reader" || d[master.DetailRequestScope] != "tenant/"+lab.ID || d[master.DetailMasked] != "true" {
		e.Errorf("the approval's entry details %v, want the code matched, reader on tenant/%s, masked", d, lab.ID)
	}

	// An approval never raises the role past what was asked.
	up := e.mustRequest(lab.ID)
	high := approval(up)
	high.Role = master.RoleAdmin
	_, err = e.s.ApproveKeyRequest(e.ctx, high, e.audit(), by)
	e.wantKind("an approval giving admin", err, fault.Invalid)
	low := e.keyRequest(lab.ID)
	low.Role = master.RoleReader
	e.ok("CreateKeyRequest", e.s.CreateKeyRequest(e.ctx, low, requestBounds, e.audit()))
	raise := approval(low)
	raise.Role = master.RoleOperator
	_, err = e.s.ApproveKeyRequest(e.ctx, raise, e.audit(), by)
	e.wantKind("an approval raising reader to operator", err, fault.Invalid)
	e.wantState("an approval raising the role", low.ID, master.RequestPending)
	e.noKey("an approval raising the role", low.ID)
}

// testApproveRefusals guards every way an approval is refused and what it
// leaves: past the request's expiry, refused, approved already, its tenant
// removed, an unknown request (NotFound), a key holding its id (the request
// refused, the approval Precondition), and a decider who is not an
// installation's admin or the local operator (Denied); none of them makes a
// key, and only the refusal for a taken id writes its entry.
func testApproveRefusals(e *env) {
	lab := e.mustTenant("lab")
	e.listRequestTenants("lab", "gone")
	_, by := e.adminKey()
	precondition := func(what string, r master.KeyRequest, a master.KeyApproval) {
		e.Helper()
		audit := e.audit()
		_, err := e.s.ApproveKeyRequest(e.ctx, a, audit, by)
		e.wantKind(what, err, fault.Precondition)
		if errors.Is(err, master.ErrWrongCode) {
			e.Errorf("%s: refused as a wrong code", what)
		}
		e.noKey(what, r.ID)
		if e.auditIDs()[audit.ID] {
			e.Errorf("%s: the refused approval wrote its entry", what)
		}
	}

	expired := e.mustRequest(lab.ID)
	late := approval(expired)
	late.Now, late.Expires = expired.Expires, expired.Expires.Add(time.Hour)
	precondition("an approval at the request's expiry", expired, late)
	e.wantState("an approval at the expiry", expired.ID, master.RequestPending)

	refused := e.mustRequest(lab.ID)
	e.ok("RefuseKeyRequest", e.s.RefuseKeyRequest(e.ctx, refused.ID, "unknown asker", T0.Add(time.Minute), e.audit(), master.LocalOperator()))
	precondition("an approval of a refused request", refused, approval(refused))

	twice := e.mustRequest(lab.ID)
	_, err := e.s.ApproveKeyRequest(e.ctx, approval(twice), e.audit(), by)
	e.ok("ApproveKeyRequest", err)
	audit := e.audit()
	_, err = e.s.ApproveKeyRequest(e.ctx, approval(twice), audit, by)
	e.wantKind("a second approval", err, fault.Precondition)
	if e.auditIDs()[audit.ID] {
		e.Error("a second approval wrote its entry")
	}

	gone := e.mustTenant("gone")
	orphan := e.mustRequest(gone.ID)
	e.ok("DeleteTenant", e.s.DeleteTenant(e.ctx, gone.ID, e.audit(), master.LocalOperator()))
	precondition("an approval on a removed tenant", orphan, approval(orphan))
	again := e.mustTenant("gone")
	if again.ID == gone.ID {
		e.Fatal("the tenant made again has the removed one's id")
	}
	precondition("an approval once a tenant of the same name is made again", orphan, approval(orphan))

	unknown := e.keyRequest(lab.ID)
	_, err = e.s.ApproveKeyRequest(e.ctx, approval(unknown), e.audit(), by)
	e.wantKind("an approval of an unknown request", err, fault.NotFound)

	taken := e.mustRequest(lab.ID)
	k := e.key()
	k.ID = taken.ID
	e.ok("CreateKey with the request's id", e.s.CreateKey(e.ctx, k, e.audit(), master.LocalOperator()))
	audit = e.audit()
	_, err = e.s.ApproveKeyRequest(e.ctx, approval(taken), audit, by)
	e.wantKind("an approval whose id a key holds", err, fault.Precondition)
	got := e.request(taken.ID)
	if got.State != master.RequestRefused || got.Reason != master.ReasonKeyIDTaken {
		e.Errorf("the request whose id a key holds reads %s %q, want refused %q", got.State, got.Reason, master.ReasonKeyIDTaken)
	}
	if !e.auditIDs()[audit.ID] {
		e.Error("the approval that refused a request whose id a key holds wrote no entry")
	}
	if stored, err := e.s.Key(e.ctx, taken.ID); err != nil || string(stored.Hash) == string(taken.Hash) {
		e.Errorf("the key that held the id was replaced by the request's (%v)", err)
	}

	tenantAdmin := e.mustKey()
	e.mustGrant(tenantAdmin.ID, master.TenantScope(lab.ID), master.RoleAdmin)
	r := e.mustRequest(lab.ID)
	for name, decider := range map[string]master.Actor{
		"a tenant's admin":   master.ActingKey(tenantAdmin.ID, master.TenantScope(lab.ID), master.RoleAdmin, at(T0)),
		"an operator's role": master.ActingKey(tenantAdmin.ID, master.Installation, master.RoleOperator, at(T0)),
		"the server":         master.Server(),
	} {
		_, err := e.s.ApproveKeyRequest(e.ctx, approval(r), e.audit(), decider)
		e.wantKind("an approval by "+name, err, fault.Denied)
		e.wantKind("a refusal by "+name, e.s.RefuseKeyRequest(e.ctx, r.ID, "no", T0.Add(time.Minute), e.audit(), decider), fault.Denied)
	}
	e.wantState("decisions by who may not decide", r.ID, master.RequestPending)
	_, err = e.s.ApproveKeyRequest(e.ctx, approval(r), e.audit(), master.LocalOperator())
	e.ok("an approval by the local operator", err)
	if got := e.request(r.ID); got.DecidedBy != "" {
		e.Errorf("a request the local operator approved reads decided by %q, want none", got.DecidedBy)
	}

	// The acting key is checked inside the change, as every change's is.
	for _, l := range lapses() {
		k, by := e.adminKey()
		r := e.mustRequest(lab.ID)
		by = l.apply(e, k, by)
		audit := e.audit()
		_, err := e.s.ApproveKeyRequest(e.ctx, approval(r), audit, by)
		e.wantRefused("an approval by a key "+l.name, err, l.kind, l.reason, func() bool {
			_, err := e.s.Key(e.ctx, r.ID)
			return err == nil
		}, audit)
		e.wantState("an approval by a key "+l.name, r.ID, master.RequestPending)
	}
}

// testWrongCodes guards the count of wrong codes: a wrong code given to an
// approval is counted, its entry written, and the approval is Precondition
// with ErrWrongCode; RecordWrongCode counts the same; the fifth refuses the
// request, after which the right code makes no key; a decided request
// counts nothing.
func testWrongCodes(e *env) {
	lab := e.mustTenant("lab")
	e.listRequestTenants("lab")
	_, by := e.adminKey()
	r := e.mustRequest(lab.ID)
	wrong := approval(r)
	wrong.CodeHash = digest("not the code")
	for i := 1; i <= 4; i++ {
		var err error
		audit := e.audit()
		if i%2 == 1 {
			_, err = e.s.ApproveKeyRequest(e.ctx, wrong, audit, by)
			e.wantKind("an approval with a wrong code", err, fault.Precondition)
			if !errors.Is(err, master.ErrWrongCode) {
				e.Errorf("an approval with a wrong code: %v, want ErrWrongCode in its chain", err)
			}
		} else {
			got, err := e.s.RecordWrongCode(e.ctx, r.ID, T0.Add(time.Minute), 5, audit, by)
			e.ok("RecordWrongCode", err)
			if got.WrongCodes != i || got.State != master.RequestPending {
				e.Errorf("RecordWrongCode answered %d wrong, %s; want %d, pending", got.WrongCodes, got.State, i)
			}
		}
		d := e.detailsOf(audit.ID)
		if d[master.DetailCode] != "wrong" || d[master.DetailWrongCodes] != string(rune('0'+i)) || d[master.DetailRequestState] != "pending" {
			e.Errorf("wrong code %d: entry details %v", i, d)
		}
		if got := e.request(r.ID); got.WrongCodes != i {
			e.Errorf("after wrong code %d the request counts %d", i, got.WrongCodes)
		}
	}
	e.noKey("wrong codes", r.ID)
	audit := e.audit()
	_, err := e.s.ApproveKeyRequest(e.ctx, wrong, audit, by)
	e.wantKind("the fifth wrong code", err, fault.Precondition)
	got := e.request(r.ID)
	if got.State != master.RequestRefused || got.WrongCodes != 5 || got.Reason != master.ReasonTooManyWrongCodes {
		e.Errorf("after the fifth wrong code the request reads %s, %d wrong, %q; want refused, 5, %q", got.State, got.WrongCodes, got.Reason, master.ReasonTooManyWrongCodes)
	}
	if e.detailsOf(audit.ID)[master.DetailRequestState] != "refused" {
		e.Error("the fifth wrong code's entry does not say the request is refused")
	}
	_, err = e.s.ApproveKeyRequest(e.ctx, approval(r), e.audit(), by)
	e.wantKind("the right code after the fifth wrong one", err, fault.Precondition)
	e.noKey("the right code after the fifth wrong one", r.ID)
	_, err = e.s.RecordWrongCode(e.ctx, r.ID, T0.Add(time.Minute), 5, e.audit(), by)
	e.wantKind("RecordWrongCode on a refused request", err, fault.Precondition)
	if got := e.request(r.ID); got.WrongCodes != 5 {
		e.Errorf("a refused request counted a wrong code: %d", got.WrongCodes)
	}
	_, err = e.s.RecordWrongCode(e.ctx, r.ID, T0.Add(time.Minute), 0, e.audit(), by)
	e.wantKind("RecordWrongCode allowing none", err, fault.Invalid)
}

// testRefuseKeyRequests guards refusals: one request refused with the
// reason the asker sees; every pending request, or a tenant's, refused at
// once with one entry each, numbered in order of id; and a refusal of all
// that finds none still writes the request's entry.
func testRefuseKeyRequests(e *env) {
	lab, clinic := e.mustTenant("lab"), e.mustTenant("clinic")
	_, by := e.adminKey()
	one := e.mustRequest(lab.ID)
	e.ok("RefuseKeyRequest", e.s.RefuseKeyRequest(e.ctx, one.ID, "ask your lab's admin", T0.Add(time.Minute), e.audit(), by))
	got := e.request(one.ID)
	if got.State != master.RequestRefused || got.Reason != "ask your lab's admin" || !SameTime(got.DecidedAt, T0.Add(time.Minute)) {
		e.Errorf("the refused request reads %+v", got)
	}
	e.wantKind("a second refusal", e.s.RefuseKeyRequest(e.ctx, one.ID, "again", T0.Add(time.Minute), e.audit(), by), fault.Precondition)
	e.wantKind("a refusal with no reason", e.s.RefuseKeyRequest(e.ctx, e.mustRequest(lab.ID).ID, "", T0.Add(time.Minute), e.audit(), by), fault.Invalid)
	e.wantKind("a reason of 501 bytes", e.s.RefuseKeyRequest(e.ctx, e.mustRequest(lab.ID).ID, strings.Repeat("r", 501), T0.Add(time.Minute), e.audit(), by), fault.Invalid)
	e.ok("a reason of 500 bytes", e.s.RefuseKeyRequest(e.ctx, e.mustRequest(lab.ID).ID, strings.Repeat("r", 500), T0.Add(time.Minute), e.audit(), by))
	e.wantKind("a refusal of an unknown request", e.s.RefuseKeyRequest(e.ctx, "nope", "no", T0.Add(time.Minute), e.audit(), by), fault.NotFound)

	onClinic := []master.KeyRequest{e.mustRequest(clinic.ID), e.mustRequest(clinic.ID)}
	audit := e.audit()
	n, err := e.s.RefusePendingKeyRequests(e.ctx, clinic.ID, "a flood", T0.Add(time.Minute), audit, by)
	e.ok("RefusePendingKeyRequests on a tenant", err)
	if n != 2 {
		e.Errorf("RefusePendingKeyRequests on clinic refused %d, want 2", n)
	}
	e.wantEntries("refusing a tenant's requests", audit, onClinic[0].ID, onClinic[1].ID)
	pending, _, err := e.s.ListKeyRequests(e.ctx, master.KeyRequestFilter{State: master.RequestPending}, master.Page{Limit: 100})
	e.ok("ListKeyRequests", err)
	audit = e.audit()
	n, err = e.s.RefusePendingKeyRequests(e.ctx, "", "a flood", T0.Add(time.Minute), audit, by)
	e.ok("RefusePendingKeyRequests", err)
	if n != int64(len(pending)) || n == 0 {
		e.Errorf("RefusePendingKeyRequests refused %d, want the %d pending", n, len(pending))
	}
	audit = e.audit()
	n, err = e.s.RefusePendingKeyRequests(e.ctx, "", "a flood", T0.Add(time.Minute), audit, by)
	e.ok("RefusePendingKeyRequests with none pending", err)
	if n != 0 {
		e.Errorf("RefusePendingKeyRequests with none pending refused %d", n)
	}
	if d := e.detailsOf(audit.ID); d[master.DetailRefused] != "0" {
		e.Errorf("a refusal of all that found none wrote %v, want its own entry with %s 0", d, master.DetailRefused)
	}
}

// testExpireAndPruneKeyRequests guards the server's upkeep: requests at or
// past their expiry are expired, one entry each, and those not yet are
// kept; a call that expires none writes nothing; pruning removes only what
// was decided or expired before its time, never a pending request.
func testExpireAndPruneKeyRequests(e *env) {
	lab := e.mustTenant("lab")
	early := e.mustRequest(lab.ID)
	later := e.keyRequest(lab.ID)
	later.Expires = T0.Add(2 * requestLife)
	e.ok("CreateKeyRequest", e.s.CreateKeyRequest(e.ctx, later, requestBounds, e.audit()))
	decided := e.mustRequest(lab.ID)
	e.ok("RefuseKeyRequest", e.s.RefuseKeyRequest(e.ctx, decided.ID, "no", T0.Add(time.Minute), e.audit(), master.LocalOperator()))

	before := len(e.auditIDs())
	n, err := e.s.ExpireKeyRequests(e.ctx, early.Expires.Add(-time.Microsecond), e.audit())
	e.ok("ExpireKeyRequests before any expiry", err)
	if n != 0 || len(e.auditIDs()) != before {
		e.Errorf("ExpireKeyRequests before any expiry expired %d and wrote %d entries", n, len(e.auditIDs())-before)
	}
	audit := e.audit()
	n, err = e.s.ExpireKeyRequests(e.ctx, early.Expires, audit)
	e.ok("ExpireKeyRequests", err)
	if n != 1 {
		e.Errorf("ExpireKeyRequests at the first expiry expired %d, want 1", n)
	}
	e.wantEntries("expiring", audit, early.ID)
	e.wantState("expired", early.ID, master.RequestExpired)
	e.wantState("not yet expired", later.ID, master.RequestPending)
	e.wantState("decided before", decided.ID, master.RequestRefused)

	n, err = e.s.PruneKeyRequests(e.ctx, T0.Add(time.Minute))
	e.ok("PruneKeyRequests", err)
	if n != 0 {
		e.Errorf("PruneKeyRequests at the refusal's own time removed %d", n)
	}
	n, err = e.s.PruneKeyRequests(e.ctx, early.Expires.Add(time.Hour))
	e.ok("PruneKeyRequests", err)
	if n != 2 {
		e.Errorf("PruneKeyRequests removed %d, want the refused and the expired", n)
	}
	for _, id := range []string{early.ID, decided.ID} {
		if _, err := e.s.KeyRequest(e.ctx, id); fault.KindOf(err) != fault.NotFound {
			e.Errorf("the pruned request %s is still there (%v)", id, err)
		}
	}
	e.wantState("a pending request after pruning", later.ID, master.RequestPending)
}

// testRestoreExpiresKeyRequests guards that the suspension a restore makes
// also expires every pending request, whose code may have been read out
// since the backup, and leaves decided ones as they are.
func testRestoreExpiresKeyRequests(e *env) {
	lab := e.mustTenant("lab")
	e.listRequestTenants("lab")
	pending := []master.KeyRequest{e.mustRequest(lab.ID), e.mustRequest(lab.ID)}
	refused := e.mustRequest(lab.ID)
	e.ok("RefuseKeyRequest", e.s.RefuseKeyRequest(e.ctx, refused.ID, "no", T0.Add(time.Minute), e.audit(), master.LocalOperator()))
	ks, ok := e.s.(master.KeySuspension)
	if !ok {
		e.Fatal("the store cannot suspend keys (master.KeySuspension)")
	}
	audit := e.audit()
	_, err := ks.SuspendKeys(e.ctx, T0.Add(time.Hour), audit)
	e.ok("SuspendKeys", err)
	for _, r := range pending {
		got := e.request(r.ID)
		if got.State != master.RequestExpired || !SameTime(got.DecidedAt, T0.Add(time.Hour)) {
			e.Errorf("a pending request after a restore reads %s at %v, want expired at the restore", got.State, got.DecidedAt)
		}
		_, err := e.s.ApproveKeyRequest(e.ctx, approval(r), e.audit(), master.LocalOperator())
		e.wantKind("an approval after a restore", err, fault.Precondition)
	}
	got := e.request(refused.ID)
	if got.State != master.RequestRefused || got.Reason != "no" {
		e.Errorf("a refused request after a restore reads %s %q", got.State, got.Reason)
	}
	if d := e.detailsOf(audit.ID); d[master.DetailRequestsExpired] != "2" {
		e.Errorf("the restore's entry details %v, want %s 2", d, master.DetailRequestsExpired)
	}
}
