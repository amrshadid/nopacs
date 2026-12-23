// SPDX-License-Identifier: Apache-2.0

package access

import (
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/secret"
)

// The limits of the keys this package makes (access.proto, CreateKeyRequest).
const (
	// DefaultKeyLifetime is how long a key lives when its maker names no
	// expiry: a key nobody remembers still stops working on its own.
	DefaultKeyLifetime = 90 * 24 * time.Hour
	// MaxKeyLifetime is the longest expiry a key may be given, ten years. A
	// key meant to outlive that is made with NeverExpire, in so many words.
	MaxKeyLifetime = 3650 * 24 * time.Hour
	// DefaultPageSize is the size of a page when the request asks for none.
	DefaultPageSize = 100
	// MaxPageTokenLength bounds a page token, as the contract states.
	MaxPageTokenLength = 1 << 10
)

// The keys of the details this package writes in audit entries.
const (
	detailHolder  = "holder"
	detailExpires = "expires"
	detailScope   = "scope"
	detailFilter  = "filter"
	// detailKeyMasked is on the entry that makes a masked key: the key
	// made is masked, whoever made it (DetailMasked says the caller is).
	detailKeyMasked = "key_masked"
)

// reasonMaskedMakesPlain is the audit reason of a masked caller refused a
// key without the flag.
const reasonMaskedMakesPlain = "a masked key may make only masked keys"

// Expiry is when a new key stops working. The zero Expiry is the default,
// DefaultKeyLifetime after the key is made.
type Expiry struct {
	after time.Duration
	never bool
	set   bool
}

// ExpireAfter is an expiry d after the key is made. d must be positive and
// at most MaxKeyLifetime, or CreateKey refuses it as Invalid.
func ExpireAfter(d time.Duration) Expiry { return Expiry{after: d, set: true} }

// NeverExpire is a key that never expires. It is its own constructor, so a
// key without an expiry is always asked for in so many words.
func NeverExpire() Expiry { return Expiry{never: true, set: true} }

// MayNeverExpire reports whether a key may be made, or rotated, to never
// expire under maxLifetime, the installation's key.max-lifetime: only at its
// built-in MaxKeyLifetime. An installation that lowered it asked that no key
// live longer, and a key without an end would.
func MayNeverExpire(maxLifetime time.Duration) bool { return maxLifetime >= MaxKeyLifetime }

// expires returns the expiry time of a key made at now, the zero time for
// never, or an Invalid error.
func (e Expiry) expires(now time.Time) (time.Time, error) {
	switch {
	case !e.set:
		return now.Add(DefaultKeyLifetime), nil
	case e.never:
		return time.Time{}, nil
	case e.after <= 0 || e.after > MaxKeyLifetime:
		return time.Time{}, fault.New(fault.Invalid, "a key's expiry is positive and at most 10 years (3650 days)")
	}
	return now.Add(e.after), nil
}

// Scope is a scope as a request names it: one tenant by its name, or the
// installation. The zero Scope is the installation.
type Scope struct {
	// Tenant is the tenant's name, or empty for the installation.
	Tenant string
}

// InstallationScope is the installation.
var InstallationScope = Scope{}

// TenantNamed returns the scope of the tenant with this name.
func TenantNamed(name string) Scope { return Scope{Tenant: name} }

// IsInstallation reports whether s is the installation.
func (s Scope) IsInstallation() bool { return s.Tenant == "" }

// String returns "installation" or "tenant/<name>", as the scope is written
// in an audit entry's details. A name that could not be a tenant's is quoted.
func (s Scope) String() string {
	if s.IsInstallation() {
		return "installation"
	}
	return "tenant/" + clipTenantName(s.Tenant)
}

// Grant is a grant as a request reads it: its scope by tenant name.
type Grant struct {
	KeyID string
	Scope Scope
	Role  master.Role
}

// CreatedKey is a key just made. Secret holds the whole key, to be shown to
// its holder once; it prints as its id only, and Secret.Key() is the one
// call that reads it. Key has no hash.
type CreatedKey struct {
	Key    master.Key
	Secret secret.NewAPIKey
}

// GrantFilter says whose grants ListGrants lists: one key's, or those on one
// scope. The zero GrantFilter is refused as Invalid: there is no listing of
// every grant at once.
type GrantFilter struct {
	keyID   string
	scope   Scope
	byKey   bool
	byScope bool
}

// GrantsOfKey lists the grants of one key, on every scope.
func GrantsOfKey(keyID string) GrantFilter { return GrantFilter{keyID: keyID, byKey: true} }

// GrantsOnScope lists the grants on one scope, of every key.
func GrantsOnScope(s Scope) GrantFilter { return GrantFilter{scope: s, byScope: true} }

// The audit reasons of a management call refused for the Decision it was
// given, or for its key at the change. A zero Decision is refused without an
// entry: it carries none.
const (
	reasonNotAdmin = "the decision does not carry admin on the installation"
	sinceCheck     = " since the check"
)
