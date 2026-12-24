// SPDX-License-Identifier: Apache-2.0

package keyrotate

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// openTimeout bounds how long a tenant's database is waited for, so one
// that never answers is left rather than holding the server stopped.
const openTimeout = 20 * time.Second

// Config is the installation a command works on, its server stopped and its
// data directory's lock held by the caller.
type Config struct {
	// DataDir is the data directory, where tenants on SQLite are.
	DataDir string
	// KeyFile is the path of the installation's key file.
	KeyFile string
	// InstallationID is the installation's id, which its key check seals.
	InstallationID string
	// Master is the master database, already known to be the
	// installation's.
	Master master.Store

	seams seams
}

// seams are what a test stands in for.
type seams struct {
	// syncKeyFile is secret.SyncKeyFile when nil.
	syncKeyFile func(path string) error
	// sealed takes what sealing a value again made and returns what is
	// taken for it; nil returns it as it is.
	sealed func(keys *secret.Keys, under string, plain, again []byte) []byte
}

// Database is what one database's sealed values are sealed under.
type Database struct {
	// Tenant is the tenant's name, empty for the master.
	Tenant string
	// Values counts the sealed values by the key version that seals them.
	Values map[uint32]int64
	// Left says why the database could not be read whole; empty when it
	// was. Values are then not its counts.
	Left string
}

// Report is what every sealed value of an installation is sealed under.
type Report struct {
	// Versions are the key file's versions, lowest first; the last one
	// seals.
	Versions []uint32
	// Databases are the master first, then each tenant by name.
	Databases []Database
	// Unopened names each value the key file does not open, by its place
	// and row, with its tenant.
	Unopened []string
	// Remedies say what a person does about them, one line a kind.
	Remedies []string
	// ReadOnly names the tenants of them that take no change as they are:
	// moved to, or fenced by, another installation.
	ReadOnly []string
}

// SealVersion returns the version new values are sealed under.
func (r Report) SealVersion() uint32 {
	if len(r.Versions) == 0 {
		return 0
	}
	return r.Versions[len(r.Versions)-1]
}

// Older returns how many values of the databases read are still sealed
// under a version older than the one that seals.
func (r Report) Older() int64 {
	var n int64
	for _, d := range r.Databases {
		for v, c := range d.Values {
			if v != r.SealVersion() {
				n += c
			}
		}
	}
	return n
}

// Left returns the names of the tenants whose database could not be read.
func (r Report) Left() []string {
	var names []string
	for _, d := range r.Databases {
		if d.Left != "" {
			names = append(names, d.Tenant)
		}
	}
	return names
}

// Status opens every sealed value of the installation and reports which key
// version seals it. It changes nothing.
func Status(ctx context.Context, cfg Config) (Report, error) {
	keys, err := secret.LoadKeyFile(cfg.KeyFile)
	if err != nil {
		return Report{}, err
	}
	return survey(ctx, cfg, keys)
}

// survey opens every sealed value with keys. A tenant whose database does
// not answer is in the report as left; a value that does not open, as
// unopened.
func survey(ctx context.Context, cfg Config, keys *secret.Keys) (Report, error) {
	rep := Report{Versions: keys.VersionNumbers()}
	sealed, err := sealedStore(ctx, cfg.Master)
	if err != nil {
		return Report{}, err
	}
	db := Database{Values: map[uint32]int64{}}
	if db.Values, err = surveyDatabase(ctx, keys, master.Tenant{}, sealed, &rep); err != nil {
		return Report{}, err
	}
	check, err := keyCheckVersion(ctx, cfg, keys)
	if err != nil {
		return Report{}, err
	}
	db.Values[check]++
	rep.Databases = append(rep.Databases, db)
	err = eachTenant(ctx, cfg.Master, func(row master.Tenant) error {
		db := Database{Tenant: row.Name, Values: map[uint32]int64{}}
		err := withTenant(ctx, cfg, keys, row, func(st master.SealedStore) (err error) {
			db.Values, err = surveyDatabase(ctx, keys, row, st, &rep)
			return err
		})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			db.Left = fault.Message(err)
		}
		rep.Databases = append(rep.Databases, db)
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	return rep, nil
}

// surveyDatabase opens every sealed value of st, the database of the tenant
// with this row, or the master's for a row of none, and counts them by
// version.
func surveyDatabase(ctx context.Context, keys *secret.Keys, row master.Tenant, st master.SealedStore, rep *Report) (map[uint32]int64, error) {
	counts := map[uint32]int64{}
	var bad []master.SealedValue
	err := st.SealedValues(ctx, func(v master.SealedValue) error {
		version, ok := secret.SealedVersion(v.Sealed)
		plain, err := open(keys, row.ID, v)
		clear(plain)
		if !ok || err != nil {
			bad = append(bad, master.SealedValue{Kind: v.Kind, Row: v.Row})
			return nil
		}
		counts[version]++
		return nil
	})
	if err != nil {
		return map[uint32]int64{}, err
	}
	where := "the installation's "
	if row.Name != "" {
		where = "tenant " + row.Name + ": "
	}
	for _, v := range bad {
		rep.note(where+sealedplace.Name(v.Kind, v.Row), v.Kind, row)
	}
	return counts, nil
}

// open opens v, of the database of the tenant with this id.
func open(keys *secret.Keys, tenantID string, v master.SealedValue) ([]byte, error) {
	sealedUnder, err := sealedplace.Context(tenantID, v.Kind, v.Row)
	if err != nil {
		return nil, err
	}
	return keys.Open(sealedUnder, v.Sealed)
}

// keyCheckVersion checks the installation's key check with keys and returns
// the version that seals it.
func keyCheckVersion(ctx context.Context, cfg Config, keys *secret.Keys) (uint32, error) {
	check, err := cfg.Master.Setting(ctx, installation.KeyCheckSetting)
	if err != nil {
		return 0, err
	}
	if err := installation.CheckKeyFile(keys, cfg.InstallationID, check); err != nil {
		return 0, err
	}
	b, err := base64.StdEncoding.DecodeString(check)
	version, ok := secret.SealedVersion(b)
	if err != nil || !ok {
		return 0, fault.New(fault.Internal, "keyrotate: the key check is not a sealed value")
	}
	return version, nil
}

// eachTenant calls fn with every tenant of the master, in order of name.
func eachTenant(ctx context.Context, m master.Store, fn func(master.Tenant) error) error {
	cursor := ""
	for {
		rows, next, err := m.ListTenants(ctx, master.Page{Limit: master.MaxPageLimit, Cursor: cursor})
		if err != nil {
			return err
		}
		for _, row := range rows {
			if err := fn(row); err != nil {
				return err
			}
		}
		if next == "" {
			return nil
		}
		cursor = next
	}
}

// withTenant opens the tenant's database, whatever state the master holds
// for it, and calls fn with its sealed values. A SQLite file that is not
// there is an error: opening it would make an empty one in its place.
func withTenant(ctx context.Context, cfg Config, keys *secret.Keys, row master.Tenant, fn func(master.SealedStore) error) error {
	if row.Driver == master.SQLiteDriver {
		path, err := driver.SQLiteTenants{DataDir: cfg.DataDir}.Path(row.Name)
		if err != nil {
			return err
		}
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return fault.New(fault.Unavailable, "its database file is not in the data directory")
		} else if err != nil {
			return fault.Wrap(fault.Unavailable, err, "its database file cannot be read")
		}
	}
	octx, cancel := context.WithTimeout(ctx, openTimeout)
	defer cancel()
	st, err := backup.OpenTenant(octx, keys, cfg.DataDir, row)
	if err != nil {
		return err
	}
	defer func(st tenant.Store) { _ = st.Close() }(st)
	sealed, err := sealedStore(octx, st)
	if err != nil {
		return err
	}
	return fn(sealed)
}

// sealedStore returns a store's sealed values, once its schema is this
// version's: an earlier or later one may hold them elsewhere.
func sealedStore(ctx context.Context, st any) (master.SealedStore, error) {
	sealed, ok := st.(master.SealedStore)
	db, isDB := st.(snapshot.Database)
	if !ok || !isDB {
		return nil, fault.New(fault.Internal, "keyrotate: this database type cannot list its sealed values")
	}
	if err := db.CheckSchema(ctx); err != nil {
		return nil, err
	}
	return sealed, nil
}
