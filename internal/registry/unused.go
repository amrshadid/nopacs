// SPDX-License-Identifier: Apache-2.0

package registry

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"

	"github.com/amrshadid/nopacs/internal/fault"
)

// CheckUnused refuses, as Precondition with the reason
// fault.ReasonTenantDataLeft, a tenant about to be made (created, or loaded
// from an export) whose database location already holds a tenant's
// database (Driver.Occupied), or one of whose areas holds a file. Removing a
// tenant unregisters it and leaves its data where it is, so a mistaken
// removal loses nothing; a tenant made later under the same name would
// otherwise open that database and serve the removed tenant's catalog,
// storages, settings and keys' data as its own, its reception would take
// up, or clear away, the files left in the removed tenant's incoming area,
// and its senders would present the removed tenant's TLS credentials. The
// refusal names the place and how to go on; nothing there is read, reused
// or changed. It returns what the driver found, for the undoing of a
// creation that fails after it (Driver.Discard). The caller bounds ctx.
func CheckUnused(ctx context.Context, drv Driver, name, address string, areas []Area) (Found, error) {
	loc, err := drv.Location(name, address)
	if err != nil {
		return Found{}, fault.New(fault.KindOf(err), "the database address is not one this database type takes")
	}
	var found Found
	found.Occupied, found.Where, found.Before, err = drv.Occupied(ctx, name, address)
	if err != nil {
		// The driver's message only: whatever its error holds, it was
		// handed the address.
		return Found{}, fault.New(fault.KindOf(err), "the database location of the tenant "+name+" cannot be checked: "+fault.Message(err))
	}
	if found.Occupied {
		place := loc
		if found.Where != "" {
			place += ", " + found.Where
		}
		return found, fault.New(fault.Precondition, fault.ReasonTenantDataLeft+": the tenant "+name+" is not made: "+place+
			" already holds a tenant's database, and a new tenant never takes one over. "+
			"If a removed tenant of that name left it, keep it by moving it aside (for SQLite the file with its -wal and -shm files; "+
			"for Postgres its tables, or give this tenant another schema), then try again; the removed tenant itself comes back with "+
			"nopacs tenant restore "+name+", or, when that finds no record of it, by restoring the installation's backup. If another tenant or the master uses it, leave it as it is and give this tenant "+
			"a database or schema of its own")
	}
	for _, a := range areas {
		held, err := holdsFile(a.Dir)
		if err != nil {
			return found, err
		}
		if held {
			msg := fault.ReasonTenantDataLeft + ": the tenant " + name + " is not made: " + a.Dir + " holds " + a.Holds +
				", and a new tenant never takes them over. Move them aside, then try again"
			if a.Note != "" {
				msg += "; " + a.Note
			}
			return found, fault.New(fault.Precondition, msg)
		}
	}
	return found, nil
}

// holdsFile reports whether the directory dir, or one below it, holds
// anything but directories. A directory that does not exist holds nothing;
// empty directories a removed tenant left are harmless. It stops at the
// first file, so a full area is not walked whole.
func holdsFile(dir string) (bool, error) {
	held := false
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			held = true
			return fs.SkipAll
		}
		return nil
	})
	switch {
	case err == nil:
		return held, nil
	case errors.Is(err, fs.ErrNotExist) && !held:
		return false, nil
	}
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		return false, fault.Wrap(fault.Unavailable, err, dir+" cannot be looked at: "+pathErr.Err.Error())
	}
	return false, fault.Wrap(fault.Unavailable, err, dir+" cannot be looked at")
}
