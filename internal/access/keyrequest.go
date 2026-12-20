// SPDX-License-Identifier: Apache-2.0

package access

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	hexenc "encoding/hex"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/settingvalue"
)

// Key requests: a person who holds no key asks for one on a tenant the
// installation lists in key.request.tenants, and an installation's admin
// approves or refuses it (keyrequest_admin.go). The asker makes the key's
// secret and sends only its SHA-256, so no secret ever reaches the server;
// the server answers the request's id, which the key will have, and a code
// the asker reads out to the admin, who types it to approve.
//
// The two calls the asker makes carry no key the check could judge: they
// are judged here, after the server's own rules on where a request comes
// from and before any key is read. Every answer that would tell an
// installation without the feature, a tenant not listed, a tenant that does
// not exist, a full tenant or an address outside the tenant's networks
// apart is the one a request without a key gets (MessageUnauthenticated).

// The times and bounds of key requests.
const (
	// DefaultKeyRequestInterval is how often the requests no one decided in
	// time are marked expired, and those decided or expired an hour ago
	// removed: a minute, so a request ends within a minute of its expiry.
	DefaultKeyRequestInterval = time.Minute
	// KeyRequestPollInterval is the shortest time between two answered
	// polls of one request's status; a poll sooner is answered slow_down
	// (RFC 8628 3.5).
	KeyRequestPollInterval = 5 * time.Second
	// MaxWrongRequestCodes is how many wrong codes refuse a request: a
	// guard against an admin mistyping, since only admins enter codes.
	MaxWrongRequestCodes = 5
	// MaxRequestCodeInput bounds the code an admin types, before its
	// dashes and spaces are dropped.
	MaxRequestCodeInput = 64
	// keyRequestKeep is how long a decided or expired request stays before
	// it is removed: its making and deciding stay in the audit log.
	keyRequestKeep = time.Hour
	// keyRequestWindow is the time over which an address's requests are
	// counted against key.request.per-address.
	keyRequestWindow = time.Hour
	// askSettingsFor is how long the settings of key requests are kept
	// before they are read again, so a change applies within it.
	askSettingsFor = 5 * time.Second
	// maxAskers bounds the addresses counted and the requests whose last
	// poll is remembered, so a flood from many addresses cannot make the
	// server hold unbounded memory; past it the one counted longest ago is
	// forgotten, as the server's tables of failed calls forget.
	maxAskers = 1 << 16
)

// The messages a caller of the two keyless calls is shown, besides
// MessageUnauthenticated.
const (
	// MessageSlowDown answers a status asked again sooner than
	// KeyRequestPollInterval after the last one answered; it begins with
	// RFC 8628 3.5's error code, which a client looks for.
	MessageSlowDown = "slow_down: ask for a key request's status at most every 5 seconds"
	// MessageTooManyRequests answers an address past key.request.per-address.
	MessageTooManyRequests = "this address has asked for as many keys as allowed this hour; ask again later"
	// MessageHashTaken answers a hash another pending request holds: the
	// asker makes a new secret, and is told nothing of that request.
	MessageHashTaken = "another key request holds this hash; make a new secret and ask again"
	// MessageAskAgain answers a request whose drawn id a key or another
	// request already holds, which 70 random bits make all but impossible.
	MessageAskAgain = "the request could not be made; ask again"
	// MessageCodeKeyGone answers an approval of a request whose code was
	// made before the installation key file was given its newest version: a
	// code under an older one may be anyone's who saw the old file, so none
	// is compared and the asker asks again.
	MessageCodeKeyGone = "the request's code was made before the installation key file was rotated; the asker asks again"
)

// The reasons the entries of key requests record, for the admin who reads
// the log; none reaches the asker.
const (
	reasonRequestsOff     = "key requests are off: key.request.tenants lists no tenant"
	reasonNotListed       = master.ReasonTenantNotListed
	reasonRequestsFull    = "as many key requests as allowed are pending"
	reasonTooManyAsks     = "the address made more key requests than key.request.per-address allows"
	reasonBadAsk          = "the key request is not valid: "
	reasonHashTaken       = "another key request holds this hash"
	reasonAskIDTaken      = "the drawn id is held by a key or another request"
	reasonUnknownRequest  = "unknown key request"
	reasonPolledTooSoon   = "the status was asked sooner than every 5 seconds"
	reasonRequestTenant   = "the tenant was removed while the request was made"
	reasonNoInstallKey    = "key requests need the installation key, which the server was not given"
	methodKeyRequestSweep = "access.ExpireKeyRequests"
)

// The details the entries of key requests carry.
const (
	detailRole                = "role"
	detailJustificationLength = "justification_length"
	detailJustificationSHA    = "justification_sha256"
)

// codeLetters are the letters a request's code is written with: RFC 8628
// 6.1's 20 consonants, which no reader mistakes for a digit or reads as a
// word.
const codeLetters = "BCDFGHJKLMNPQRSTVWXZ"

// codeLength is how many letters a code has: 20^8, about 34.5 bits.
const codeLength = 8

// KeyAsk is what a person with no key asks for. Everything in it is the
// asker's claim, which no one has checked.
type KeyAsk struct {
	// Tenant is the name of the tenant the key is asked on.
	Tenant string
	// Role is the role asked there: reader, writer or operator.
	Role master.Role
	// Masked asks a masked key.
	Masked bool
	// Holder is who the asker says will hold the key, 1 to 256 bytes.
	Holder string
	// Justification is why, at most 500 bytes.
	Justification string
	// Hash is the SHA-256 of the key's secret, which the asker made
	// (secret.HashAPISecret).
	Hash []byte
}

// AskedKey is what the asker is answered: the id the key will have, the
// code to read out to the admin, and when the request ends if no one
// decides it.
type AskedKey struct {
	ID      string
	Code    string
	Expires time.Time
}

// askSettings are the installation's settings of key requests as last read.
type askSettings struct {
	tenants       []string
	perAddress    int
	openPerTenant int
	open          int
	lifetime      time.Duration
}

// on reports whether key requests are on: a tenant is listed.
func (s askSettings) on() bool { return len(s.tenants) > 0 }

// askCount is one address's requests in its current window.
type askCount struct {
	start time.Time
	n     int
}

// askState is what this package keeps in memory of key requests: the
// settings as last read, the requests each address made this hour, and the
// last answered poll of each request. Like the counts of failed calls it is
// per process: a restart forgets it, which costs an address a fresh hour.
type askState struct {
	mu       sync.Mutex
	read     askSettings
	readAt   time.Time
	haveRead bool
	asked    capped[askCount]
	polled   capped[time.Time]
}

// newAskState returns an empty askState.
func newAskState() askState {
	return askState{asked: capped[askCount]{max: maxAskers}, polled: capped[time.Time]{max: maxAskers}}
}

// capped is a map of at most max entries; a new entry past it forgets the
// one added longest ago, in constant time. Its ring is made at the first
// entry, so an installation without key requests holds none.
type capped[V any] struct {
	max        int
	m          map[string]V
	ring       []string
	head, size int
}

// get returns the value of k.
func (c *capped[V]) get(k string) (V, bool) {
	v, ok := c.m[k]
	return v, ok
}

// put sets the value of k.
func (c *capped[V]) put(k string, v V) {
	if c.m == nil {
		c.m, c.ring = make(map[string]V), make([]string, c.max)
	}
	if _, ok := c.m[k]; !ok {
		if c.size == c.max {
			delete(c.m, c.ring[c.head])
			c.ring[c.head] = ""
			c.head = (c.head + 1) % c.max
			c.size--
		}
		c.ring[(c.head+c.size)%c.max] = k
		c.size++
	}
	c.m[k] = v
}

// AddressKey returns the key an address is counted under: an IPv4 address
// alone, an IPv6 address by its /64, the smallest network a site is given
// (RFC 6177), so a caller holding a /64 cannot make 2^64 callers of itself.
// The server's limits on failed calls count by it too.
func AddressKey(a netip.Addr) string {
	if a.Is6() && !a.Is4In6() {
		p, _ := a.Prefix(64)
		return p.String()
	}
	return a.Unmap().String()
}

// keylessKey is the context key of a keyless call's note.
type keylessKey struct{}

// keylessNote is what the server tells the two keyless calls of their
// caller, and what they tell the server of how they ended: whether the
// call's entry was written, and whether it counts as a failed call against
// the caller's address.
type keylessNote struct {
	cred     Credential
	facts    Request
	recorded atomic.Bool
	failed   atomic.Bool
}

// KeylessCall returns ctx marked as one of the two keyless calls, carrying
// what the request presented (cred) and its facts as the server knows them;
// RequestKey and KeyRequestStatus note how they ended in it
// (KeylessOutcome). The server marks the context before it runs the call's
// handler, which reads the caller back with KeylessCaller.
func KeylessCall(ctx context.Context, cred Credential, facts Request) context.Context {
	return context.WithValue(ctx, keylessKey{}, &keylessNote{cred: cred, facts: facts})
}

// KeylessCaller returns the credential and the facts KeylessCall marked ctx
// with, and false for a context it did not mark: a handler of a keyless
// call reached without the server's mark refuses the call.
func KeylessCaller(ctx context.Context) (Credential, Request, bool) {
	n, ok := ctx.Value(keylessKey{}).(*keylessNote)
	if !ok {
		return Credential{}, Request{}, false
	}
	return n.cred, n.facts, true
}

// KeylessOutcome reports how the keyless call ctx was marked for ended:
// whether its audit entry was written, and whether it counts as a failed
// call against the caller's address (a request not valid, refused, an
// unknown request or a wrong secret; never a correct poll nor a request
// made). A call that wrote nothing (its message could not be read, its
// handler failed before it called this package) leaves its entry, and its
// counting, to the server.
func KeylessOutcome(ctx context.Context) (recorded, failed bool) {
	n, ok := ctx.Value(keylessKey{}).(*keylessNote)
	if !ok {
		return false, false
	}
	return n.recorded.Load(), n.failed.Load()
}

// noteKeyless notes in ctx that the call's entry was written, and whether
// it counts as a failed call.
func noteKeyless(ctx context.Context, failed bool) {
	if n, ok := ctx.Value(keylessKey{}).(*keylessNote); ok {
		n.recorded.Store(true)
		if failed {
			n.failed.Store(true)
		}
	}
}

// askSettingsNow returns the settings of key requests, read from the master
// at most every askSettingsFor. A read that fails is not kept, and the
// caller takes it as the feature off: a rule that cannot be read lets no
// one in.
func (a *Access) askSettingsNow(ctx context.Context) (askSettings, error) {
	now := a.clock()
	a.asks.mu.Lock()
	if a.asks.haveRead && now.Sub(a.asks.readAt) < askSettingsFor && !now.Before(a.asks.readAt) {
		s := a.asks.read
		a.asks.mu.Unlock()
		return s, nil
	}
	a.asks.mu.Unlock()
	s, err := a.readAskSettings(ctx)
	if err != nil {
		return askSettings{}, err
	}
	a.asks.mu.Lock()
	a.asks.read, a.asks.readAt, a.asks.haveRead = s, now, true
	a.asks.mu.Unlock()
	return s, nil
}

// readAskSettings reads the five settings of key requests from the master.
func (a *Access) readAskSettings(ctx context.Context) (askSettings, error) {
	r := settingvalue.Reader{Master: a.store}
	read := func(name string) (string, error) { return r.Installation(ctx, name) }
	var s askSettings
	v, err := read(settings.KeyRequestTenants)
	if err == nil {
		s.tenants, err = settings.ParseKeyRequestTenants(v)
	}
	if err == nil {
		v, err = read(settings.KeyRequestPerAddress)
	}
	if err == nil {
		s.perAddress, err = settings.ParseKeyRequestPerAddress(v)
	}
	if err == nil {
		v, err = read(settings.KeyRequestOpenPerTenant)
	}
	if err == nil {
		s.openPerTenant, err = settings.ParseKeyRequestOpen(v)
	}
	if err == nil {
		v, err = read(settings.KeyRequestOpen)
	}
	if err == nil {
		s.open, err = settings.ParseKeyRequestOpen(v)
	}
	if err == nil {
		v, err = read(settings.KeyRequestLifetime)
	}
	if err == nil {
		s.lifetime, err = settings.ParseKeyRequestLifetime(v)
	}
	if err != nil {
		if fault.KindOf(err) == fault.Unavailable {
			return askSettings{}, err
		}
		return askSettings{}, fault.Wrap(fault.Internal, err, "access: the settings of key requests do not read")
	}
	return s, nil
}

// KeyRequestsOpen reports whether the two keyless calls are served: the
// installation lists a tenant in key.request.tenants and the server holds
// the installation key the codes are made with. Settings that cannot be
// read are taken as off. The server asks it before it lets such a call past
// the check of its key; when it is off, the call is judged as any call
// without a key is, and answered the same.
func (a *Access) KeyRequestsOpen(ctx context.Context) bool {
	if a.keys == nil {
		return false
	}
	s, err := a.askSettingsNow(ctx)
	if err != nil {
		a.log.Warn("access: the settings of key requests were not read; key requests are refused", "kind", fault.KindOf(err).String())
		return false
	}
	return s.on()
}

// RecordKeyless hands the entry of a keyless call that wrote none to the
// audit writer, as failed with reason: a call whose message could not be
// read, or that the RPC library answered before its handler ran. It goes
// through the refusals' queue, as every entry of a caller without a key
// does, and never blocks or fails.
func (a *Access) RecordKeyless(facts Request, reason string) {
	e := a.newEntry(facts)
	e.ID = a.newID()
	if e.Method == "" {
		e.Method = "unknown"
	}
	a.record(e, master.OutcomeFailed, reason)
}

// uniform records e as refused for reason and returns the answer a call
// without a key gets, noting the call as failed.
func (a *Access) uniform(ctx context.Context, e master.AuditEntry, reason string) error {
	a.record(e, master.OutcomeRefused, reason)
	noteKeyless(ctx, true)
	return fault.New(fault.Unauthenticated, MessageUnauthenticated)
}

// RequestKey makes a key request for a person who holds no key, with facts
// the server gave, and returns the request's id, code and expiry. It needs
// no Decision: the server lets the call through only while KeyRequestsOpen,
// past its rules on where a request comes from. In order:
//
//  1. The feature off, or its settings not read: MessageUnauthenticated.
//  2. The address's requests this hour, counted whatever their outcome,
//     past key.request.per-address: Exhausted (MessageTooManyRequests).
//     The local socket is not counted.
//  3. The request's shape, as the master's rule for a request judges it
//     (master.KeyRequest.Validate; admin is never asked): Invalid.
//  4. A tenant name not valid, not listed in key.request.tenants, no
//     tenant of that name, an address outside the tenant's
//     access.tenant-networks, or a tenant (or the installation) that holds
//     as many pending requests as allowed: MessageUnauthenticated, the same
//     answer whichever it is.
//  5. A hash another pending request holds: Conflict (MessageHashTaken).
//
// The request's entry is written with the request, in one transaction; it
// names the tenant, the role, whether the key is masked, the holder (by the
// long-list rule) and the justification's length and SHA-256, never its
// text, the hash or the code. A refusal's entry goes through the refusals'
// queue. EventKeyRequested is raised for a request made.
//
// Every answer but those of steps 2 and 3, which are the same whatever
// tenant the request names, is given no sooner than RequestKeyFloor after
// the call began (holdAnswer), so the time of an answer does not tell
// which of the refusals of step 4 it was, nor a refusal from a request
// made.
func (a *Access) RequestKey(ctx context.Context, facts Request, ask KeyAsk) (AskedKey, error) {
	start := time.Now()
	atOnce := false
	got, err := a.requestKey(ctx, facts, ask, &atOnce)
	if !atOnce {
		a.holdAnswer(ctx, start)
	}
	return got, err
}

// requestKey is RequestKey without its floor; it sets *atOnce for an answer
// that is the same whatever the tenant named, which is given at once.
func (a *Access) requestKey(ctx context.Context, facts Request, ask KeyAsk, atOnce *bool) (AskedKey, error) {
	entry := a.newEntry(facts)
	entry.ID = a.newID()
	if entry.Method == "" {
		entry.Method = "unknown"
	}
	if master.ValidateID("audit entry id", entry.ID) != nil {
		return AskedKey{}, fault.New(fault.Internal, "internal error")
	}
	entry.TenantName = clipTenantName(ask.Tenant)
	if a.keys == nil {
		return AskedKey{}, a.uniform(ctx, entry, reasonNoInstallKey)
	}
	s, err := a.askSettingsNow(ctx)
	if err != nil || !s.on() {
		return AskedKey{}, a.uniform(ctx, entry, reasonRequestsOff)
	}
	if !facts.Local && a.askedTooOften(facts.RemoteAddress, entry.Time, s.perAddress) {
		a.record(entry, master.OutcomeRefused, reasonTooManyAsks)
		noteKeyless(ctx, true)
		*atOnce = true
		return AskedKey{}, fault.New(fault.Exhausted, MessageTooManyRequests)
	}
	made, err := secret.MakeAPIKey()
	if err != nil {
		a.record(entry, master.OutcomeFailed, "the request's id could not be drawn")
		noteKeyless(ctx, false)
		return AskedKey{}, fault.New(fault.Internal, "internal error")
	}
	expires := entry.Time.Add(s.lifetime)
	r := master.KeyRequest{
		ID: made.ID, Hash: ask.Hash, Holder: ask.Holder, TenantID: "shape", Role: ask.Role, Masked: ask.Masked,
		Justification: ask.Justification, CodeHash: make([]byte, master.RequestCodeHashLength), CodeVersion: 1,
		Address: clipAddress(entry.RemoteAddress), Created: entry.Time, Expires: expires,
	}
	// The shape is judged before the tenant is looked up, with a tenant id
	// that only stands in, so the answer to a request not valid is the same
	// whatever tenant it names.
	if err := r.Validate(); err != nil {
		a.record(entry, master.OutcomeRefused, reasonBadAsk+fault.Message(err))
		noteKeyless(ctx, true)
		*atOnce = true
		return AskedKey{}, fault.New(fault.Invalid, fault.Message(err))
	}
	if master.ValidateTenantName(ask.Tenant) != nil || !slices.Contains(s.tenants, ask.Tenant) {
		return AskedKey{}, a.uniform(ctx, entry, reasonNotListed)
	}
	t, err := a.store.TenantByName(ctx, ask.Tenant)
	if fault.KindOf(err) == fault.NotFound {
		return AskedKey{}, a.uniform(ctx, entry, reasonNoTenant)
	}
	if err != nil {
		noteKeyless(ctx, false)
		return AskedKey{}, a.fail(ctx, entry, err)
	}
	refused, err := a.tenantRuleRefusal(ctx, TenantRef{ID: t.ID, Name: t.Name}, facts)
	if err != nil {
		noteKeyless(ctx, false)
		return AskedKey{}, a.failTenantRule(ctx, entry, err)
	}
	if refused {
		noteKeyless(ctx, true)
		return AskedKey{}, a.refuseByRule(entry, RuleTenantNetworks, ask.Tenant)
	}
	// The code is made with the key file's version of now, which the request
	// keeps: the status call and the approval make it again with that one,
	// while it is still the newest. A newer version ends the code, since
	// whoever saw the old key file could tell it (MessageCodeKeyGone).
	r.CodeVersion = a.keys.SealVersion()
	code, err := a.requestCode(made.ID, r.CodeVersion)
	if err == nil {
		r.CodeHash, err = a.codeDigest(code, r.CodeVersion)
	}
	if err != nil {
		a.record(entry, master.OutcomeFailed, "the request's code could not be made: "+fault.KindOf(err).String())
		noteKeyless(ctx, false)
		return AskedKey{}, fault.New(fault.Internal, "internal error")
	}
	r.TenantID = t.ID
	entry.Object = made.ID
	entry.Outcome = master.OutcomeDone
	entry.Details = askDetails(ask, expires)
	err = a.store.CreateKeyRequest(ctx, r, master.KeyRequestBounds{PerTenant: s.openPerTenant, Total: s.open}, entry)
	switch {
	case err == nil:
	case errors.Is(err, master.ErrKeyRequestsFull):
		return AskedKey{}, a.uniform(ctx, entry, reasonRequestsFull)
	case fault.KindOf(err) == fault.NotFound:
		return AskedKey{}, a.uniform(ctx, entry, reasonRequestTenant)
	case errors.Is(err, master.ErrKeyRequestHashTaken):
		a.record(entry, master.OutcomeRefused, reasonHashTaken)
		noteKeyless(ctx, false)
		return AskedKey{}, fault.New(fault.Conflict, MessageHashTaken)
	case fault.KindOf(err) == fault.Conflict:
		a.record(entry, master.OutcomeFailed, reasonAskIDTaken)
		noteKeyless(ctx, false)
		return AskedKey{}, fault.New(fault.Conflict, MessageAskAgain)
	default:
		noteKeyless(ctx, false)
		return AskedKey{}, a.fail(ctx, entry, err)
	}
	noteKeyless(ctx, false)
	a.raise(Event{Kind: EventKeyRequested, Time: entry.Time, KeyID: made.ID, Tenant: t.Name, Role: ask.Role, Masked: ask.Masked,
		AuditEntry: entry.ID})
	return AskedKey{ID: made.ID, Code: code, Expires: expires}, nil
}

// askDetails are the details of a request's entry: what was asked, the
// holder by the long-list rule, and the justification by its length and
// SHA-256, so the entry proves what was written without holding a caller's
// free text.
func askDetails(ask KeyAsk, expires time.Time) map[string]string {
	sum := sha256.Sum256([]byte(ask.Justification))
	d := map[string]string{
		detailRole:                string(ask.Role),
		detailKeyMasked:           strconv.FormatBool(ask.Masked),
		detailJustificationLength: strconv.Itoa(len(ask.Justification)),
		detailJustificationSHA:    hexenc.EncodeToString(sum[:]),
		master.DetailRequestState: string(master.RequestPending),
		detailExpires:             expires.UTC().Format(time.RFC3339),
	}
	return WithLists(d, DetailList{Key: detailHolder, Items: []string{ask.Holder}})
}

// clipAddress cuts an address an entry already holds to the bound of a
// request's address.
func clipAddress(s string) string {
	if len(s) > master.MaxAddressLength {
		return s[:master.MaxAddressLength]
	}
	return s
}

// askedTooOften counts one request from remote at now and reports whether
// it is past perAddress within keyRequestWindow.
func (a *Access) askedTooOften(remote string, now time.Time, perAddress int) bool {
	who := "unknown"
	if addr := addressOf(remote); addr.IsValid() {
		who = AddressKey(addr)
	}
	a.asks.mu.Lock()
	defer a.asks.mu.Unlock()
	c, ok := a.asks.asked.get(who)
	if !ok || now.Sub(c.start) >= keyRequestWindow || now.Before(c.start) {
		c = askCount{start: now}
	}
	c.n++
	a.asks.asked.put(who, c)
	return c.n > perAddress
}

// requestCode returns the code of the request id: HMAC-SHA-256 under the
// key derived for it from the installation key's version (the one the
// request keeps, secret.KeyRequestCode) over the id, written as codeLength
// of codeLetters, XXXX-XXXX. It depends
// on the server's secret and the id the server drew, never on the asker's
// hash, so no asker can grind hashes until one's code matches another's;
// and it can be made again for the status call, while a copy of the
// database without the key file tells nothing of it. The first 64 bits of
// the HMAC are read in base 20: 2^64 is some 7*10^8 times 20^8, so no code
// is likelier than another by more than one part in 10^8.
func (a *Access) requestCode(id string, version uint32) (string, error) {
	mac, err := a.keys.RequestCodeMAC(version, []byte(id))
	if err != nil {
		return "", err
	}
	v := binary.BigEndian.Uint64(mac[:8])
	var b [codeLength]byte
	for i := codeLength - 1; i >= 0; i-- {
		b[i] = codeLetters[v%uint64(len(codeLetters))]
		v /= uint64(len(codeLetters))
	}
	return string(b[:codeLength/2]) + "-" + string(b[codeLength/2:]), nil
}

// codeDigest returns the digest the master keeps of a code and compares in
// constant time (master.CodeMatches): HMAC-SHA-256 under a key of its own
// (secret.KeyRequestDigest), derived from the installation key's version
// the request keeps, over the code as normalizeCode writes it, so 34.5 bits
// cannot be tried one by one against a copy of the database.
func (a *Access) codeDigest(code string, version uint32) ([]byte, error) {
	return a.keys.RequestDigestMAC(version, []byte(normalizeCode(code)))
}

// normalizeCode returns a code as typed, upper-cased with its dashes and
// spaces dropped, so "bcdf-ghjk" and "BCDF GHJK" are the code BCDFGHJK.
func normalizeCode(code string) string {
	code = strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, code)
	return strings.ToUpper(code)
}
