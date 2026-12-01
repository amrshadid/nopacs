package api

import (
	"context"

	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// detailRepeated is the detail of the entry of a request answered with what
// an earlier request of the same id made: "true".
const detailRepeated = "repeated"

// withRequestID returns d carrying the request id a create was given
// (access.Decision.WithClientRequestID), or an Invalid error naming field
// for one that is not valid; empty carries nothing.
func withRequestID(d access.Decision, field, id string) (access.Decision, error) {
	if id == "" {
		return d, nil
	}
	if err := master.ValidateClientRequestID(id); err != nil {
		return d, invalid(field, "is 1 to 64 of A-Z, a-z, 0-9, '.', '_', ':' and '-'")
	}
	return d.WithClientRequestID(id), nil
}

// repeatOf returns what an earlier request of d's caller, method and
// request id made within master.RequestRepeatWindow, read from the log the
// change was written in (st, or the master's when nil); "" when none did or
// d carries no id. A retry so found is answered without a second change;
// two retries at once are held apart by the claim in the change's
// transaction, which refuses the second as a Conflict.
func (c *core) repeatOf(ctx context.Context, d access.Decision, st tenant.Store) (string, error) {
	id := d.ClientRequestID()
	if id == "" {
		return "", nil
	}
	var rc master.RequestClaims = c.master
	if st != nil {
		rc = st
	}
	caller := "local:" + d.Principal().LocalUser()
	if k := d.Principal().KeyID(); k != "" {
		caller = "key:" + k
	}
	r, err := rc.RequestClaim(ctx, caller, d.Method(), id, c.now().Add(-master.RequestRepeatWindow))
	if fault.KindOf(err) == fault.NotFound {
		return "", nil
	}
	return r, err
}

// repeatFacts are the facts of the entry of a request answered with what
// an earlier one made, result.
func repeatFacts(result string) access.Facts {
	return access.Facts{Object: result, Details: map[string]string{detailRepeated: "true"}}
}
