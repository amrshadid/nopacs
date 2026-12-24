// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"strconv"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// Taking back a tenant handed off: whether its storages' owner records
// still let this installation write, and what they say, read without
// writing.

// Reclaimable returns nil when a hand-off of the tenant may be undone: every
// storage's owner record still names this installation, this tenant and
// the generation its database holds, and verifies (or, for a storage this
// tenant never wrote a record on, there is still none). A record one
// generation behind the database is accepted too while the database holds
// its generation marked pending: it is what an Advance that recorded the
// next generation in the database and then failed to write the record
// leaves. Without the mark the database recorded that write done, so a
// record behind it is another place's, such as the original storage a
// restored installation reaches, which another copy of this installation
// may still write. No record is accepted while the database holds its
// generation marked pending, which such an Advance leaves on a storage that
// had none. Any other is a Precondition error naming the
// storage: an import, or a restore, has taken it over. A storage that
// cannot be read is Unavailable.
func (c OwnerCheck) Reclaimable(ctx context.Context, id, name string, st tenant.Store) error {
	found, held, err := c.inspect(ctx, id, name, st)
	if err != nil {
		return err
	}
	return reclaimable(found, held)
}

// reclaimable is Reclaimable's judgment of what inspect found.
func reclaimable(found []ownerFinding, held map[string]int64) error {
	for _, f := range found {
		if why := notReclaimable(f, held[f.storage]); why != "" {
			return fault.New(fault.Precondition, why+"; the tenant is not taken back")
		}
	}
	return nil
}

// notReclaimable says why one storage's owner record, as inspect found it,
// does not let the tenant be taken back at the generation gen its database
// holds, or "" when it does.
func notReclaimable(f ownerFinding, gen int64) string {
	switch {
	case f.foreign != "":
		return f.why()
	case !f.found && gen > 0 && !f.pending:
		return "the storage " + f.storage + " holds no owner record, and this tenant wrote one at generation " +
			strconv.FormatInt(gen, 10) + ": someone removed it"
	case f.found && f.record.Generation != gen && f.record.Generation != gen-1:
		return "the storage " + f.storage + "'s owner record is at generation " + strconv.FormatInt(f.record.Generation, 10) +
			", not the " + strconv.FormatInt(gen, 10) + " this tenant holds"
	}
	return ""
}

// StorageSurvey is what Survey found on one storage of a tenant.
type StorageSurvey struct {
	// Storage is the storage's name.
	Storage string
	// Answers is whether the storage opened and its owner record could be
	// read.
	Answers bool
	// Problem is why the storage stops the tenant from being taken back
	// (Reclaim's rule): it does not answer, or its owner record names
	// another installation, tenant or generation. "" when it does not.
	Problem string
	// Generation is the generation of the owner record found; 0 for none.
	Generation int64
}

// Survey reads the owner record of each of the tenant's storages, as
// Reclaim does, and says of each whether it answered and what, by
// Reclaim's rule, would stop the tenant being taken back, without
// stopping at the first: a person deciding a restore sees every storage.
// It writes nothing. Its passes are made again as inspect's are (settled),
// so an export or a reclaim landing beside it does not show a storage as
// stopping the tenant. An error is the tenant's database not answering.
func (c OwnerCheck) Survey(ctx context.Context, id, name string, st tenant.Store) ([]StorageSurvey, error) {
	ps, err := c.settled(ctx, id, name, st)
	if err != nil {
		return nil, err
	}
	out := make([]StorageSurvey, len(ps.storages))
	for i, s := range ps.storages {
		out[i].Storage = s.Name
		if ps.errs[i] != nil {
			out[i].Problem = fault.Message(ps.errs[i])
			continue
		}
		f := ps.findings[i]
		out[i].Answers = true
		if f.found {
			out[i].Generation = f.record.Generation
		}
		f.retake = false // The tenant is a removed one (takeBack).
		out[i].Problem = notReclaimable(f, ps.held[s.Name].Generation)
	}
	return out, nil
}

// Reclaim is Reclaimable, then Advance on what it read: the owner records
// a hand-off no import followed left, taken one generation further before
// the tenant is writable again.
func (c OwnerCheck) Reclaim(ctx context.Context, id, name string, st tenant.Store) ([]Owner, error) {
	found, held, err := c.inspect(ctx, id, name, st)
	if err != nil {
		return nil, err
	}
	if err := reclaimable(found, held); err != nil {
		return nil, err
	}
	return c.advance(ctx, id, name, st, found, held)
}
