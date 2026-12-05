// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// OpenRemoved opens, without migrating it and without registering
// anything, the database a removed tenant left at its location, for the
// checks a restore makes before it writes (ProveRemoved, the schema, the
// storages' owner records), and says where it is. nt names the tenant as
// Create with Restore would: the id it had, its name, database type and
// address. It is refused as Conflict while a tenant has that name or that
// id, as NotFound when the location holds no tenant's database, and as the
// driver refuses an address or a database. The caller closes the store
// before it calls Create, so the tenant's database is open once.
func (r *Registry) OpenRemoved(ctx context.Context, nt NewTenant) (tenant.Store, string, error) {
	if err := r.enter(); err != nil {
		return nil, "", err
	}
	defer r.wg.Done()
	if err := master.ValidateID("tenant id", nt.ID); err != nil {
		return nil, "", err
	}
	if err := master.ValidateTenantName(nt.Name); err != nil {
		return nil, "", err
	}
	drv, ok := r.cfg.Drivers[nt.Driver]
	if !ok {
		return nil, "", fault.New(fault.Invalid, "this server has no driver for the database type "+nt.Driver)
	}
	loc, err := drv.Location(nt.Name, nt.Address)
	if err != nil {
		return nil, "", fault.New(fault.KindOf(err), "the database address is not one the database type "+nt.Driver+" takes")
	}
	if _, err := r.cfg.Master.TenantByName(ctx, nt.Name); err == nil {
		return nil, "", fault.New(fault.Conflict, "a tenant named "+nt.Name+" exists")
	} else if fault.KindOf(err) != fault.NotFound {
		return nil, "", err
	}
	if t, err := r.cfg.Master.Tenant(ctx, nt.ID); err == nil {
		return nil, "", fault.New(fault.Conflict, "the tenant "+t.Name+" has the id "+nt.ID+" now")
	} else if fault.KindOf(err) != fault.NotFound {
		return nil, "", err
	}
	if _, err := r.removedAt(ctx, drv, nt); err != nil {
		return nil, "", err
	}
	octx, cancel := context.WithTimeout(ctx, r.cfg.OpenTimeout)
	defer cancel()
	st, err := drv.Open(octx, nt.ID, nt.Name, nt.Address)
	if err != nil {
		// The driver's message only: it was handed the address.
		return nil, "", fault.New(fault.KindOf(err), "the tenant's database cannot be opened: "+fault.Message(err))
	}
	return st, loc, nil
}

// removedAt returns what the driver finds at nt's location, which must hold
// a tenant's database: a restore takes back the database a removal left,
// and an empty location holds nothing to take back (NotFound, naming the
// place).
func (r *Registry) removedAt(ctx context.Context, drv Driver, nt NewTenant) (Found, error) {
	loc, err := drv.Location(nt.Name, nt.Address)
	if err != nil {
		return Found{}, fault.New(fault.KindOf(err), "the database address is not one the database type "+nt.Driver+" takes")
	}
	cctx, cancel := context.WithTimeout(ctx, r.cfg.OpenTimeout)
	defer cancel()
	var found Found
	found.Occupied, found.Where, found.Before, err = drv.Occupied(cctx, nt.Name, nt.Address)
	if err != nil {
		return Found{}, fault.New(fault.KindOf(err), "the database location of the tenant "+nt.Name+" cannot be checked: "+fault.Message(err))
	}
	if !found.Occupied {
		place := loc
		if found.Where != "" {
			place += ", " + found.Where
		}
		return Found{}, fault.New(fault.NotFound, place+" holds no tenant database: there is nothing of the tenant "+nt.Name+" to take back")
	}
	return found, nil
}

// ProveRemoved returns nil when st, opened by OpenRemoved, is the database
// of the tenant whose id is id in this installation: its naming key, kept
// sealed in its database, opens under this installation's key file for
// that id. The seal binds the key file and the id together (SecretContext),
// so a database of another installation, or of another tenant of this one,
// fails here: Precondition, saying so. A database that keeps no naming key
// was never opened as a tenant by a server, and is refused the same way.
func (r *Registry) ProveRemoved(ctx context.Context, id string, st tenant.Store) error {
	ks, ok := st.(tenant.Secrets)
	if !ok {
		return errNoSecrets
	}
	sealed, err := ks.TenantSecret(ctx, tenant.SecretNaming)
	if fault.KindOf(err) == fault.NotFound {
		return fault.New(fault.Precondition, "the database keeps no naming key: it is not the database of a tenant this installation opened")
	}
	if err != nil {
		return err
	}
	key, err := r.cfg.Keys.Open(SecretContext(id, tenant.SecretNaming), sealed)
	if err != nil {
		return fault.New(fault.Precondition, "the database's keys do not open under this installation's key file as the tenant "+id+
			": it is the database of another installation, or of another tenant")
	}
	clear(key)
	return nil
}

// SchemaKnower is a Driver that says the newest schema version of a tenant
// database it migrates to.
type SchemaKnower interface {
	// TenantSchemaVersion returns that version.
	TenantSchemaVersion() (int, error)
}

// KnownSchema returns the newest schema version of a tenant database the
// driver of that database type migrates to; 0 when the server has no such
// driver or it does not say.
func (r *Registry) KnownSchema(driver string) int {
	k, ok := r.cfg.Drivers[driver].(SchemaKnower)
	if !ok {
		return 0
	}
	v, err := k.TenantSchemaVersion()
	if err != nil {
		return 0
	}
	return v
}
