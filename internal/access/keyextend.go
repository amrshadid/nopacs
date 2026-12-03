package access

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
)

// The audit details an extension writes: the new end of the key and the end it
// replaces.
const detailPreviousExpires = "previous_expires"

// MaxKeyGrants is the most grants GrantsOfKeys answers for one key.
const MaxKeyGrants = 100

// ExtendKey moves the end of the key id to expires and returns the key with
// it. The key keeps its id, secret, grants and rules, so its holder changes
// nothing. It needs the installation's admin. The new end must be later than
// the key's present one and no later than maxLifetime from now (the
// installation's key.max-lifetime), or it is Invalid. A key that never
// expires, has expired, was revoked or was already rotated has nothing to
// extend and is Precondition: an extension must not bring a key back that
// stopped. An unknown id is NotFound. The audit entry names the key, the new
// end and the one replaced.
func (a *Access) ExtendKey(ctx context.Context, d Decision, id string, expires time.Time, maxLifetime time.Duration) (master.Key, error) {
	details := map[string]string{}
	if !expires.IsZero() {
		details[detailExpires] = expires.UTC().Format(time.RFC3339)
	}
	entry, by, err := a.change(ctx, d, master.KeyObject(id), details)
	if err != nil {
		return master.Key{}, err
	}
	if err := master.ValidateKeyRef("key id", id); err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	if maxLifetime <= 0 {
		return master.Key{}, a.failAfter(entry, fault.New(fault.Internal, "access: an extension needs the installation's maximum key lifetime"))
	}
	if expires.IsZero() {
		return master.Key{}, a.failAfter(entry, fault.New(fault.Invalid, "expire_time is required"))
	}
	if err := a.refuseMaskedOverKey(ctx, d, entry, id, false); err != nil {
		return master.Key{}, err
	}
	k, err := a.store.Key(ctx, id)
	if err != nil {
		if fault.KindOf(err) == fault.NotFound {
			err = fault.New(fault.NotFound, "no key has this id")
		}
		return master.Key{}, a.failAfter(entry, err)
	}
	now := entry.Time
	switch {
	case !k.Revoked.IsZero():
		err = fault.New(fault.Precondition, "the key is revoked")
	case k.Successor != "":
		err = fault.New(fault.Precondition, "the key was rotated: extend its successor")
	case k.Expires.IsZero():
		err = fault.New(fault.Precondition, "the key never expires, so it has no end to extend")
	case !k.Expires.After(now):
		err = fault.New(fault.Precondition, "the key has expired: renew it with a rotation instead")
	case !expires.After(k.Expires):
		err = fault.New(fault.Invalid, "expire_time must be later than the key's present end, "+k.Expires.UTC().Format(time.RFC3339))
	case expires.After(now.Add(maxLifetime)):
		err = fault.New(fault.Invalid, "expire_time is further away than the installation's key.max-lifetime, "+maxLifetime.String())
	}
	if err != nil {
		return master.Key{}, a.failAfter(entry, err)
	}
	entry = entry.WithDetails(detailPreviousExpires, k.Expires.UTC().Format(time.RFC3339))
	if err := a.store.ExtendKey(ctx, id, expires, k.Expires, entry, by); err != nil {
		if fault.KindOf(err) == fault.NotFound {
			err = fault.New(fault.NotFound, "no key has this id")
		}
		return master.Key{}, a.failAfter(entry, err)
	}
	k.Expires = expires
	return publicKey(k), nil
}

// GrantsOfKeys returns the grants each of keys holds, by key id, at most
// MaxKeyGrants for each, the installation's first. A key with more is cut
// without a word here: a caller that shows the list uses KeyGrants, which says
// which were cut. It needs no Decision: the handler that lists the keys has
// checked that its caller is the installation's admin, and the grants are those
// ListGrants would answer it.
func (a *Access) GrantsOfKeys(ctx context.Context, keys []master.Key) (map[string][]Grant, error) {
	out, _, err := a.KeyGrants(ctx, keys)
	return out, err
}

// KeyGrants is GrantsOfKeys that also says which keys hold more grants than
// MaxKeyGrants, by key id, so a list shows "and more" instead of a short list
// that looks whole. It reads each key's grants with one query, a page of
// MaxKeyGrants and one more to know whether the page was the end; one query
// for all the keys would need the master port to answer the grants of many keys
// at once, which it does not.
func (a *Access) KeyGrants(ctx context.Context, keys []master.Key) (grants map[string][]Grant, cut map[string]bool, err error) {
	grants = make(map[string][]Grant, len(keys))
	cut = map[string]bool{}
	for _, k := range keys {
		page, next, err := a.store.GrantsByKey(ctx, k.ID, master.Page{Limit: MaxKeyGrants})
		if err != nil {
			return nil, nil, err
		}
		grants[k.ID] = named(page)
		if next != "" {
			cut[k.ID] = true
		}
	}
	return grants, cut, nil
}
