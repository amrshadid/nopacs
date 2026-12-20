// SPDX-License-Identifier: Apache-2.0

package master

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// AuditEntry records one request, or one change, made to the installation. It
// never holds a key's secret or a database password; the caller that builds
// it is responsible for that, and the bounds below keep an entry small.
type AuditEntry struct {
	// ID is the entry's opaque id, given by the caller, unique among entries.
	ID string
	// Time is when the request was made.
	Time time.Time
	// KeyID is the id of the key that made the request; empty when it was
	// made on the local socket or with no key at all.
	KeyID string
	// LocalUser is the operating system user that made the request on the
	// local socket; empty otherwise. At most one of KeyID and LocalUser is
	// set.
	LocalUser string
	// RemoteAddress is where the request came from.
	RemoteAddress string
	// Method is the API method or command that was called.
	Method string
	// TenantName is the tenant the request named, as it named it: not a
	// tenant id, so the entry still reads right after the tenant is removed,
	// and can record a request for a tenant that never existed.
	TenantName string
	// Object is what inside the tenant or installation the request was about.
	Object string
	// Outcome is how the request ended.
	Outcome Outcome
	// Reason is the real cause of a refusal or a failure, which the caller
	// may not have been told; it may be empty.
	Reason string
	// Details holds what else the entry needs to be read: a database type, a
	// scope, an old and a new role, a setting's name, the filters of a list.
	// Never a secret.
	Details map[string]string
	// RequestID is the request's id, which also appears in the log.
	RequestID string
	// Seq is the entry's place in its log's hash chain, 0 while the chain
	// has not yet taken it in. Read by ListAudit; never written by a caller.
	Seq int64
	// Sealed reports that a signed checkpoint covers the entry, so changing
	// it would be found by a verify. Read by ListAudit; never written by a
	// caller.
	Sealed bool
	// ClaimFingerprint is the fingerprint of the request whose idempotency
	// key the entry carries (DetailClientRequestID): a keyed digest of the
	// request without its key. A store keeps it with the claim, so the key
	// sent again with another request is told apart, and never writes it
	// into the log, which leaves the server in an export; empty for none.
	ClaimFingerprint string
}

// Validate returns an Invalid error when e cannot be stored.
func (e AuditEntry) Validate() error {
	if err := ValidateID("audit entry id", e.ID); err != nil {
		return err
	}
	if err := ValidateTime("audit time", e.Time); err != nil {
		return err
	}
	if e.KeyID != "" && e.LocalUser != "" {
		return invalid("an audit entry names a key or a local user, not both")
	}
	if e.KeyID != "" {
		if err := ValidateID("key id", e.KeyID); err != nil {
			return err
		}
	}
	for _, f := range []struct{ name, value string }{
		{"local user", e.LocalUser},
		{"remote address", e.RemoteAddress},
		{"tenant name", e.TenantName},
		{"object", e.Object},
		{"request id", e.RequestID},
	} {
		if err := validateText(f.name, f.value, 0, MaxAuditFieldLength); err != nil {
			return err
		}
	}
	if err := validateText("method", e.Method, 1, MaxAuditFieldLength); err != nil {
		return err
	}
	if !e.Outcome.Valid() {
		return invalid("an outcome is done, refused or failed")
	}
	if err := validateText("reason", e.Reason, 0, MaxAuditReasonLength); err != nil {
		return err
	}
	if len(e.Details) > MaxAuditDetails {
		return invalid("an audit entry has at most " + strconv.Itoa(MaxAuditDetails) + " details")
	}
	for k, v := range e.Details {
		if err := validateText("detail key", k, 1, MaxAuditDetailKeyLength); err != nil {
			return err
		}
		if err := validateText("detail value", v, 0, MaxAuditDetailValueLength); err != nil {
			return err
		}
	}
	return nil
}

// DetailMaskedCaller is the detail every audit entry of a masked key's
// request carries, set to "true" by the access check on each, so the log
// shows what an outside service did, and a store keeping what such a
// change made can tell a masked key's work from a person's.
const DetailMaskedCaller = "masked"

// MaskedCaller reports whether e is the entry of a masked key's request
// (DetailMaskedCaller).
func (e AuditEntry) MaskedCaller() bool { return e.Details[DetailMaskedCaller] == "true" }

// WithRoleChange returns a copy of e whose details also say the role a grant
// had before a change and the role it has after, "none" for no grant. A
// driver calls it inside the change, where the old role is known, so the
// entry it writes is exact even when two changes race. The copy has its own
// map, so the caller's entry is not changed.
func (e AuditEntry) WithRoleChange(old, next Role) AuditEntry {
	return e.WithDetails(DetailOldRole, old.detail(), DetailNewRole, next.detail())
}

// ValidateRoleChange returns an Invalid error when e would be past its bounds
// once WithRoleChange has added its two details, so a driver can refuse it
// before it changes anything.
func (e AuditEntry) ValidateRoleChange() error {
	return e.WithRoleChange(RoleAdmin, RoleAdmin).Validate()
}

// WithStateChange returns a copy of e whose details also say a tenant's
// state before and after SetTenantState, read inside the change.
func (e AuditEntry) WithStateChange(old, next TenantState) AuditEntry {
	return e.WithDetails(DetailOldState, string(old), DetailNewState, string(next))
}

// WithRevocation returns a copy of e whose details also say whether the key
// was already revoked before RevokeKey, read inside the change.
func (e AuditEntry) WithRevocation(alreadyRevoked bool) AuditEntry {
	return e.WithDetails(DetailAlreadyRevoked, strconv.FormatBool(alreadyRevoked))
}

// WithDetails returns a copy of e with the key and value pairs added to its
// details, replacing a key the caller set. The copy has its own map, so the
// caller's entry is not changed. An odd last key is ignored.
func (e AuditEntry) WithDetails(pairs ...string) AuditEntry {
	details := make(map[string]string, len(e.Details)+len(pairs)/2)
	for k, v := range e.Details {
		details[k] = v
	}
	for i := 0; i+1 < len(pairs); i += 2 {
		details[pairs[i]] = pairs[i+1]
	}
	e.Details = details
	return e
}

// ValidateWith returns an Invalid error when e would be past its bounds once
// the detail keys named have been added (with values of the longest a store
// writes, "unreachable"), so a driver can refuse it before it changes
// anything.
func (e AuditEntry) ValidateWith(keys ...string) error {
	pairs := make([]string, 0, 2*len(keys))
	for _, k := range keys {
		pairs = append(pairs, k, string(StateUnreachable))
	}
	return e.WithDetails(pairs...).Validate()
}

// DetailClientRequestID is the detail that holds the id a caller gave a
// request it may send again (a create's request_id). The change whose
// entry carries it is taken once: a store writes the entry with a claim of
// (caller, method, id), and a second change of the same claim within
// RequestRepeatWindow is refused with a RequestRepeated naming what the
// first one made, so a retry after a lost answer makes nothing twice.
const DetailClientRequestID = "client_request_id"

// RequestRepeatWindow is how long a claimed request id answers its first
// result; past it the id may be used again.
const RequestRepeatWindow = 24 * time.Hour

// MaxClientRequestIDLength bounds a request id a caller gives.
const MaxClientRequestIDLength = 64

// ValidateClientRequestID returns an Invalid error unless id is a request
// id a caller may give: 1 to MaxClientRequestIDLength of A-Z, a-z, 0-9,
// ".", "_", ":" and "-", so it is written into an entry as it is.
func ValidateClientRequestID(id string) error {
	if id == "" || len(id) > MaxClientRequestIDLength {
		return invalid("a request id is 1 to " + strconv.Itoa(MaxClientRequestIDLength) + " characters")
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != ':' && c != '-' {
			return invalid("a request id is A-Z, a-z, 0-9, '.', '_', ':' and '-'")
		}
	}
	return nil
}

// RequestRepeated is the cause of the Conflict a store answers for a change
// whose request id (DetailClientRequestID) the same caller and method
// claimed within RequestRepeatWindow. Result is the object of the first
// change's entry: what it made.
type RequestRepeated struct {
	// Result is what the first change made, its entry's object.
	Result string
	// Fingerprint is the first request's (AuditEntry.ClaimFingerprint).
	Fingerprint string
}

// Error says the request was made before.
func (e *RequestRepeated) Error() string { return "this request id was used for " + e.Result }

// RequestClaims reads the request ids a log's changes claimed. Every
// database driver's master and tenant stores implement it, so a handler
// answers a repeat without making the change; the claim itself, in the
// change's transaction, holds when two retries race.
type RequestClaims interface {
	// RequestClaim returns the claim a change of caller (RequestCaller),
	// method and id made at or after since; NotFound when none did.
	RequestClaim(ctx context.Context, caller, method, id string, since time.Time) (Claim, error)
}

// Claim is what a claim of a request id keeps.
type Claim struct {
	// Result is what the first change made, its entry's object.
	Result string
	// Fingerprint is the first request's (AuditEntry.ClaimFingerprint);
	// empty when it carried none.
	Fingerprint string
}

// RequestCaller is who claims a request id: the key, or the local user.
func RequestCaller(e AuditEntry) string {
	if e.KeyID != "" {
		return "key:" + e.KeyID
	}
	return "local:" + e.LocalUser
}

// AuditFilter narrows ListAudit. A zero field matches every entry.
type AuditFilter struct {
	// TenantName keeps entries that named this tenant.
	TenantName string
	// KeyID keeps entries made with this key.
	KeyID string
	// Outcome keeps entries with this outcome.
	Outcome Outcome
	// Since keeps entries at or after this time.
	Since time.Time
	// Until keeps entries before this time.
	Until time.Time
	// RequestID keeps the entries of the request with this id.
	RequestID string
	// ObjectPrefix keeps the entries whose object is this path or lies
	// under it, by whole segments split at "/": "pat-1" keeps "pat-1" and
	// "pat-1/st-1/se-2", never "pat-10". Its segments are not empty, so it
	// neither begins nor ends with "/" (ValidateObjectPrefix). A driver
	// reads it through ObjectRange.
	ObjectPrefix string
	// Method keeps the entries of this method, as AuditEntry.Method writes
	// it, compared exactly.
	Method string
	// ExcludeDoneMethods leaves out the entries, done, of these methods: a
	// caller names the methods that change nothing, so a listing shows the
	// changes and every refusal and failure without the reads. At most
	// MaxAuditExcludedMethods.
	ExcludeDoneMethods []string
}

// MaxAuditExcludedMethods bounds AuditFilter.ExcludeDoneMethods: the API's
// methods that change nothing are fewer than half of its about two hundred.
const MaxAuditExcludedMethods = 256

// Validate returns an Invalid error when f cannot be applied.
func (f AuditFilter) Validate() error {
	if err := validateText("tenant name", f.TenantName, 0, MaxAuditFieldLength); err != nil {
		return err
	}
	if f.KeyID != "" {
		if err := ValidateID("key id", f.KeyID); err != nil {
			return err
		}
	}
	if f.Outcome != "" && !f.Outcome.Valid() {
		return invalid("an outcome is done, refused or failed")
	}
	if err := validateText("request id", f.RequestID, 0, MaxAuditFieldLength); err != nil {
		return err
	}
	if f.ObjectPrefix != "" {
		if err := ValidateObjectPrefix(f.ObjectPrefix); err != nil {
			return err
		}
	}
	if err := validateText("method", f.Method, 0, MaxAuditFieldLength); err != nil {
		return err
	}
	if len(f.ExcludeDoneMethods) > MaxAuditExcludedMethods {
		return invalid("an audit filter leaves out at most " + strconv.Itoa(MaxAuditExcludedMethods) + " methods")
	}
	for _, m := range f.ExcludeDoneMethods {
		if err := validateText("method", m, 1, MaxAuditFieldLength); err != nil {
			return err
		}
	}
	for _, t := range []struct {
		name string
		t    time.Time
	}{{"start time", f.Since}, {"end time", f.Until}} {
		if !t.t.IsZero() {
			if err := ValidateTime(t.name, t.t); err != nil {
				return err
			}
		}
	}
	if !f.Since.IsZero() && !f.Until.IsZero() && !f.Until.After(f.Since) {
		return invalid("an end time is after the start time")
	}
	return nil
}

// ValidateObjectPrefix returns an Invalid error unless p can be an
// AuditFilter's ObjectPrefix: 1 to MaxAuditFieldLength bytes of text, no
// segment empty, so it neither begins nor ends with "/" and holds no "//".
// An empty segment could never match a whole segment of an object, and a
// trailing "/" would turn the prefix into a different range.
func ValidateObjectPrefix(p string) error {
	if err := validateText("object prefix", p, 1, MaxAuditFieldLength); err != nil {
		return err
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" {
			return invalid("an object prefix has no empty segment: it neither begins nor ends with \"/\" and holds no \"//\"")
		}
	}
	return nil
}

// ObjectRange returns the bounds by which a driver keeps the entries under
// f.ObjectPrefix, for a query an index on the object answers: an object o is
// kept when lo <= o < hi and (o == lo or o >= under), every comparison by
// byte order. lo is the prefix itself, under the prefix and "/", and hi the
// prefix and "0", the byte after "/": the range [lo, hi) holds the prefix,
// every path under it, and the objects that only begin with it and go on
// with a byte below "0" (such as "pat-1-b" for "pat-1"), which the second
// condition leaves out. ok is false when f has no ObjectPrefix.
func (f AuditFilter) ObjectRange() (lo, under, hi string, ok bool) {
	if f.ObjectPrefix == "" {
		return "", "", "", false
	}
	return f.ObjectPrefix, f.ObjectPrefix + "/", f.ObjectPrefix + "0", true
}
