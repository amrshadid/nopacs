// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/cli/output"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fileerr"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// RestoreConfig is what Restore needs.
type RestoreConfig struct {
	// File is the backup's path. It is read twice: once whole to check it,
	// then to load it.
	File string
	// Keys is the installation key file the backup was made with.
	Keys *secret.Keys
	// KeyFile is that key file's path: copied into the data directory when
	// it is not there already.
	KeyFile string
	// DataDir is the data directory to restore into: absent, empty, or
	// holding only the key file.
	DataDir string
	// MasterAddress is the master database's address: SQLite in DataDir, or
	// an empty Postgres schema.
	MasterAddress string
	// Scratch is the Postgres schema the catalog of a tenant on Postgres is
	// rebuilt in (tenant.RebuildJob); required when a tenant is on
	// Postgres.
	Scratch string
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Log takes the rebuilds' lines; nil discards them.
	Log *slog.Logger
	// RebuildTimeout bounds each tenant's rebuild; 0 is DefaultRebuildTimeout.
	RebuildTimeout time.Duration
	// TakeOver lets the restore write a storage's owner record over one
	// that names another installation or tenant, or a generation past the
	// backup's; without it a storage another installation's record names
	// leaves its tenant fenced, and any other such storage fails the
	// restore, since someone took it over after the backup.
	TakeOver bool
	// Relocation points the restore at copies of the storages in place of
	// those the backup's installation names (Relocation): checked against
	// the backup before anything is written, applied to the restored
	// databases before any owner record or storage is read.
	Relocation Relocation
	// SkipObjectCheck leaves out the check that every object the rebuilt
	// catalog names is on its storage at its recorded size (checkObjects),
	// for an operator who will run a scrub.
	SkipObjectCheck bool

	// method and localUser name the audit entries the reconcile writes:
	// an import's; "" for a restore's.
	method, localUser string
	// catalogFirst are the deletes whose data the rebuild catalogs, for
	// the reconcile to hide after it (tenant.Restoring.HideDeletes).
	catalogFirst []string
	// reconcileOnly says the databases were not loaded from a backup but
	// restored by the site's own point-in-time recovery (ReconcileOnly):
	// it names the audit entries and the refusals the reconcile writes.
	reconcileOnly bool
	// incoming is the root of the incoming areas of a reconcile in place,
	// whose quarantined files' bytes are there (keptQuarantine).
	incoming string
	// seams are the test's.
	seams restoreSeams
}

// restoreSeams are what a test of the package changes in a restore.
type restoreSeams struct {
	// checkNow, when set, is the time the check of the objects makes its
	// scrub job at, in place of Now: a test's instances are held on a clock
	// that runs ahead of the machine's.
	checkNow func() time.Time
	// beforeCheck, when set, runs right before the check of each tenant's
	// objects, after its rebuild: a test changes the storage there.
	beforeCheck func()
	// aliveWait, when set, is the wait before a liveness record is
	// read again (watchAlive), in place of a sleep: a test renews the
	// record there, or not.
	aliveWait func(ctx context.Context, d time.Duration) error
	// afterRelocate, when set, runs once a reconcile has written its
	// relocation, and an error it returns stops the reconcile there: a
	// test fails the step after the marker.
	afterRelocate func() error
}

// DefaultRebuildTimeout bounds one tenant's rebuild at restore.
const DefaultRebuildTimeout = 24 * time.Hour

// keyFileName is the key file's name in a data directory, as init writes it.
const keyFileName = "key"

// Restore restores the backup in cfg.File into an empty data directory, with
// no server running (package doc): it checks the whole file first, then
// loads every database, reads every storage's owner record, suspends every
// key, turns the scheduled backups off, reconciles each tenant with its
// storages but one another installation writes, which it leaves fenced, and
// writes the installation's id file last.
func Restore(ctx context.Context, cfg RestoreConfig) (Report, error) {
	if cfg.Keys == nil || cfg.File == "" || cfg.DataDir == "" || cfg.MasterAddress == "" {
		return Report{}, fault.New(fault.Internal, "backup: a restore needs the file, the key file, the data directory and the master's address")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.RebuildTimeout <= 0 {
		cfg.RebuildTimeout = DefaultRebuildTimeout
	}
	if err := checkEmptyDir(cfg.DataDir, cfg.KeyFile); err != nil {
		return Report{}, err
	}
	// The file stays open from the check to the load: the load reads the
	// same open file again, not whatever the path names by then.
	f, err := os.Open(cfg.File) // #nosec G304 -- the file a person named on the command line.
	if err != nil {
		return Report{}, fault.Wrap(fault.Invalid, err, "backup: the backup "+cfg.File+" cannot be opened"+fileerr.Why(err))
	}
	defer func() { _ = f.Close() }()
	v, err := Verify(f, cfg.Keys)
	if err != nil {
		return Report{}, err
	}
	if v.Header.Format != Format {
		return Report{}, fault.New(fault.Invalid, "backup: "+cfg.File+" is a tenant's export, not a backup; load it with nopacs-server tenant import")
	}
	if err := v.CheckVersions(); err != nil {
		return Report{}, err
	}
	// A root, an endpoint or a storage the backup does not hold is refused
	// here, before the data directory is touched.
	if _, _, err := cfg.Relocation.check(v.places); err != nil {
		return Report{}, err
	}
	// Nothing was written before this point.
	rep := Report{Installation: v.Header.Installation, BackupTime: v.Header.Time}
	for i, s := range v.Sums {
		rep.Sections = append(rep.Sections, Section{Tenant: s.Tenant, Tables: s.Tables, Rows: s.Rows, SHA256: s.SHA256, Point: v.Ends[i].Point})
	}
	lock, err := lockDir(cfg.DataDir, cfg.KeyFile)
	if err != nil {
		return rep, err
	}
	defer func() { _ = lock.Release() }()
	if err := prepareDir(cfg.DataDir, cfg.KeyFile); err != nil {
		return rep, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return rep, fault.Wrap(fault.Invalid, err, "backup: the backup cannot be read again")
	}
	l, err := load(ctx, cfg, f, v)
	if l != nil {
		defer l.close()
	}
	if err != nil {
		return rep, err
	}
	now := cfg.Now().UTC().Truncate(time.Microsecond)
	// Before any owner record or storage is read: a storage read where the
	// backup names it, on a machine that still reaches the original, would
	// have its owner record taken from the live installation.
	if rep.Relocated, err = relocate(ctx, cfg, l.master, cfg.Relocation, v.places, now); err != nil {
		return rep, err
	}
	// Every owner record is judged before any is written: a storage refused
	// after others were taken over would leave those taken from whoever
	// writes them now. A tenant a storage of which another installation's
	// record names (handed off by an export, imported there) is left to
	// it, fenced, as a reconcile in place leaves it: a backup the source
	// made between the hand-off and the tenant's removal must still restore
	// the other tenants, and refusing it would leave only --take-over,
	// which takes every storage and fences the new owner's live tenant. A
	// fenced tenant serves no data, so its catalog the backup does not hold
	// is never read.
	others, err := claimsOf(ctx, cfg, settingvalue.Reader{Master: l.master}, nil, v.Header.Installation, l.tenants)
	if err != nil {
		return rep, err
	}
	if rep.KeysSuspended, err = suspendKeys(ctx, l.master, restoreMethod, restoreUser, now); err != nil {
		return rep, err
	}
	if rep.BackupsStopped, err = stopBackups(ctx, l.master, restoreMethod, restoreUser, now); err != nil {
		return rep, err
	}
	lost := map[string]TenantLoss{}
	for _, x := range v.Lost {
		lost[x.Tenant] = x
	}
	for i, t := range l.tenants {
		res := TenantResult{Tenant: t.row.Name}
		err := reconcileOrFence(ctx, cfg, l.master, v.Header.Installation, t, others[i], now, &res)
		res.Loss = lost[t.row.Name]
		rep.Tenants = append(rep.Tenants, res)
		if err != nil {
			return rep, err
		}
	}
	if err := appendRestoreAudit(ctx, l.master, rep, now); err != nil {
		return rep, err
	}
	l.close()
	// Last: the server starts only on a data directory with its id, so a
	// restore stopped before here leaves one the server refuses, and the
	// marker, removed only once the id is written, says why.
	if err := installation.WriteInstallationID(cfg.DataDir, v.Header.Installation); err != nil {
		return rep, err
	}
	if err := os.Remove(MarkerPath(cfg.DataDir)); err != nil {
		return rep, fault.Wrap(fault.Internal, err, "backup: the restore's marker cannot be removed; remove "+MarkerPath(cfg.DataDir)+
			" before the server is started")
	}
	// Last, once the installation is whole on disk: the objects the check
	// found wrong are recorded and named, and the run ends in an error so
	// a script that reads only the exit status does not take it for whole.
	return rep, objectsError(rep)
}

// reconcileOrFence leaves the tenant t fenced when other, the refusal of a
// storage's owner record naming another installation, is set, and
// otherwise reconciles it with its storages (reconcile) and checks its
// objects (checkObjects), unless the run was told not to. It fills res; on
// an error res is marked Stopped and holds what had been done, and the
// error, prefixed with the tenant's name, says why.
func reconcileOrFence(ctx context.Context, cfg RestoreConfig, m master.Store, installation string, t openedTenant, other string, now time.Time,
	res *TenantResult) error {
	if other != "" {
		res.Fenced = other
		if err := fenceTenant(ctx, cfg, m, t.row, other, now); err != nil {
			res.Stopped = true
			return prefixed(err, "backup: the tenant "+t.row.Name+" cannot be left fenced: ")
		}
		return nil
	}
	got, err := reconcile(ctx, cfg, m, installation, t, now)
	*res = got
	res.Tenant = t.row.Name
	if err != nil {
		res.Stopped = true
		return prefixed(err, "backup: the tenant "+t.row.Name+" cannot be reconciled with its storages: ")
	}
	if cfg.SkipObjectCheck {
		res.Objects.Skipped = true
		return nil
	}
	if cfg.seams.beforeCheck != nil {
		cfg.seams.beforeCheck()
	}
	if res.Objects, err = checkObjects(ctx, cfg, m, t); err != nil {
		res.Stopped = true
		again := InterruptedAdvice
		if cfg.reconcileOnly {
			again = "run the reconcile again"
		}
		return prefixed(err, "backup: the check of the objects of the tenant "+t.row.Name+" failed, and the run stopped before it ended ("+again+
			"; give --skip-object-check to leave the check out, then run nopacs job scrub "+t.row.Name+" once the server runs): ")
	}
	return nil
}

// MarkerName is the file a restore writes in the data directory's run
// directory before it writes anything else, and removes only once it has
// written the installation's id: a data directory that holds it is one a
// restore was interrupted in.
const MarkerName = "restoring"

// MarkerPath returns the path of the restore's marker in dataDir.
func MarkerPath(dataDir string) string {
	return filepath.Join(installation.RunDir(dataDir), MarkerName)
}

// Interrupted reports whether a restore was interrupted in dataDir: its
// marker is there.
func Interrupted(dataDir string) bool {
	_, err := os.Lstat(MarkerPath(dataDir))
	return err == nil
}

// InterruptedAdvice is what to do with a data directory a restore was
// interrupted in.
const InterruptedAdvice = "a restore was interrupted: remove the data directory's contents except the key file (and empty the Postgres " +
	"schemas it filled, the master's and the tenants'), then run restore again"

// checkEmptyDir refuses a data directory that holds anything but the key
// file a restore is given, and a run directory holding only the lock file
// (which a refused start, or this restore's own lock, leaves). A directory
// a restore was interrupted in is refused with what to do.
func checkEmptyDir(dir, keyFile string) error {
	if Interrupted(dir) {
		return fault.New(fault.Conflict, "backup: in the data directory "+dir+", "+InterruptedAdvice)
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "backup: the data directory "+dir+" cannot be read"+fileerr.Why(err))
	}
	inside := keyFile != "" && filepath.Clean(keyFile) == filepath.Join(dir, keyFileName)
	for _, e := range entries {
		if inside && e.Name() == keyFileName {
			continue
		}
		if e.Name() == filepath.Base(installation.RunDir(dir)) && onlyLock(installation.RunDir(dir)) {
			continue
		}
		return fault.New(fault.Conflict, "backup: the data directory "+dir+" is not empty ("+e.Name()+" is there); a restore writes only into an empty one")
	}
	return nil
}

// onlyLock reports whether the run directory holds the lock file and
// nothing else.
func onlyLock(run string) bool {
	entries, err := os.ReadDir(run)
	return err == nil && len(entries) == 1 && entries[0].Name() == installation.LockName
}

// CheckVersions refuses a backup with a section made from another baseline
// schema than this binary's, or of a schema version this binary does not
// migrate to; a restore and an import ask it before anything is written,
// so such a file is refused whole rather than after its master is loaded.
// The baseline is compared first: a schema version counts migrations after
// one baseline, so the same number after another baseline names another
// schema, and a file written before sections recorded their baseline
// (Schema empty) was made by an earlier development build.
func (v Verified) CheckVersions() error {
	masterVersion, tenantVersion, err := driver.SchemaVersions()
	if err != nil {
		return err
	}
	masterSchema, tenantSchema, err := driver.SchemaFingerprints()
	if err != nil {
		return err
	}
	for i, s := range v.Starts {
		known, schema := tenantVersion, tenantSchema
		name := "the section of tenant " + output.Clean(s.Tenant)
		if s.Database == DatabaseMaster {
			known, schema, name = masterVersion, masterSchema, "the master's section"
		}
		p := v.Ends[i].Point
		if p.Schema != schema {
			return fault.New(fault.Invalid, "backup: "+name+" was made by an earlier development build of nopacs, from another baseline "+
				"schema than this version's; it cannot be restored or imported here: restore it with the build that made it, or make it again")
		}
		if got := p.SchemaVersion; got < 1 || got > known {
			return fault.New(fault.Invalid, "backup: "+name+" is of schema version "+strconv.Itoa(got)+", and this version of nopacs knows "+
				"versions 1 to "+strconv.Itoa(known)+"; restore it with the version of nopacs that made it, or a later one")
		}
	}
	return nil
}

// lockDir makes the data directory, private, takes its lock (the one a
// server takes, so no server and no second restore runs on it), checks
// again that it is empty, now that no other restore can be writing it, and
// writes the restore's marker before anything else.
func lockDir(dir, keyFile string) (*installation.Lock, error) {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil { //nolint:gosec // G301: the parent of the data directory is the operator's; the data directory itself is private.
		return nil, fault.Wrap(fault.Internal, err, "backup: the parent of "+dir+" cannot be made"+fileerr.Why(err))
	}
	if err := installation.EnsurePrivateDir(dir); err != nil {
		return nil, err
	}
	lock, err := installation.TakeLock(dir)
	if fault.KindOf(err) == fault.Conflict {
		return nil, prefixed(err, "backup: the data directory "+dir+" is locked by another process, a server or another restore: ")
	}
	if err != nil {
		return nil, err
	}
	if err := checkEmptyDir(dir, keyFile); err != nil {
		_ = lock.Release()
		return nil, err
	}
	if err := os.WriteFile(MarkerPath(dir), []byte("a restore writes this data directory\n"), 0o600); err != nil {
		_ = lock.Release()
		return nil, fault.Wrap(fault.Internal, err, "backup: the restore's marker cannot be written in "+dir+fileerr.Why(err))
	}
	return lock, nil
}

// prepareDir makes the data directory's tenants and run directories,
// private, and copies the key file into it when it is elsewhere.
func prepareDir(dir, keyFile string) error {
	for _, sub := range []string{driver.TenantsDir, "run"} {
		if err := installation.EnsurePrivateDir(filepath.Join(dir, sub)); err != nil {
			return err
		}
	}
	dst := filepath.Join(dir, keyFileName)
	if keyFile == "" || filepath.Clean(keyFile) == dst {
		return nil
	}
	f, err := secret.OpenPrivate(keyFile)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	var b bytes.Buffer
	if _, err := b.ReadFrom(f); err != nil {
		return fault.Wrap(fault.Invalid, err, "backup: the key file "+keyFile+" cannot be read"+fileerr.Why(err))
	}
	if err := os.WriteFile(dst, b.Bytes(), 0o600); err != nil {
		return fault.Wrap(fault.Internal, err, "backup: the key file cannot be copied into the data directory "+dir+fileerr.Why(err))
	}
	return nil
}

// openedTenant is a tenant's database the restore loaded.
type openedTenant struct {
	row   master.Tenant
	store tenant.Store
}

// loaded is what the second pass opened.
type loaded struct {
	master  master.Store
	tenants []openedTenant
}

// close closes every database opened, once.
func (l *loaded) close() {
	for _, t := range l.tenants {
		_ = t.store.Close()
	}
	l.tenants = nil
	if l.master != nil {
		_ = l.master.Close()
		l.master = nil
	}
}

// load reads the backup a second time from f, at its start, and loads each
// section into its database, each at its own schema version, then migrates
// it. Each section read must have the digest the first pass found before
// its load commits, so a file changed between the two passes stops the
// restore before a changed section is written.
func load(ctx context.Context, cfg RestoreConfig, f io.Reader, v Verified) (*loaded, error) {
	br, err := secret.NewBackupReader(f, cfg.Keys)
	if err != nil {
		return nil, err
	}
	rd := newReader(br)
	if _, err := rd.readHeader(); err != nil {
		return nil, err
	}
	l := &loaded{}
	m, err := driver.OpenMaster(ctx, cfg.MasterAddress)
	if err != nil {
		return l, err
	}
	l.master = m
	if err := loadSection(ctx, rd, m, v, 0); err != nil {
		return l, err
	}
	if err := m.Migrate(ctx); err != nil {
		return l, err
	}
	if err := checkIdentity(ctx, m, cfg.Keys, v.Header.Installation); err != nil {
		return l, err
	}
	for i := 1; i < len(v.Starts); i++ {
		s := v.Starts[i]
		row, err := m.Tenant(ctx, s.TenantID)
		if err != nil {
			return l, fault.Wrap(fault.Invalid, err, "backup: the master holds no tenant "+s.Tenant+" for its section")
		}
		if row.Name != s.Tenant {
			return l, fault.New(fault.Invalid, "backup: the section of "+s.Tenant+" names a tenant the master calls "+row.Name)
		}
		st, err := OpenTenant(ctx, cfg.Keys, cfg.DataDir, row)
		if err != nil {
			return l, err
		}
		l.tenants = append(l.tenants, openedTenant{row: row, store: st})
		// Its S3 storages are moved to the copies given as its rows load.
		if err := loadSectionVia(ctx, rd, st, v, i, cfg.Relocation.relocating(v.places, s.Tenant)); err != nil {
			return l, prefixed(err, "backup: the tenant "+s.Tenant+"'s database cannot be loaded: ")
		}
		if err := st.Migrate(ctx); err != nil {
			return l, err
		}
	}
	if _, more, err := rd.nextSection(); err != nil || more {
		if err == nil {
			err = badLayout("it holds more sections than it did")
		}
		return l, err
	}
	return l, nil
}

// versioned is a database that reports its schema version.
type versioned interface {
	Version(ctx context.Context) (int, error)
}

// loadSection loads section i from rd into db, which must be empty.
func loadSection(ctx context.Context, rd *reader, db versioned, v Verified, i int) error {
	return loadSectionVia(ctx, rd, db, v, i, nil)
}

// loadSectionVia is loadSection with each row passing through wrap on its
// way to the load (an import's resealing), unless wrap is nil.
func loadSectionVia(ctx context.Context, rd *reader, db versioned, v Verified, i int, wrap func(snapshot.Source) snapshot.Source) error {
	sdb, ok := db.(snapshot.Database)
	if !ok {
		return fault.New(fault.Internal, "backup: this database type cannot be restored into")
	}
	got, err := db.Version(ctx)
	if err != nil {
		return err
	}
	if got != 0 {
		return fault.New(fault.Conflict, "backup: the database to restore into is not empty (it is at schema version "+strconv.Itoa(got)+
			"); a restore writes only into an empty one")
	}
	start, ok, err := rd.nextSection()
	if err != nil {
		return err
	}
	if !ok || start != v.Starts[i] {
		return fault.New(fault.Invalid, "backup: the file changed between its check and its load")
	}
	version := v.Ends[i].Point.SchemaVersion
	if err := sdb.MigrateTo(ctx, version); err != nil {
		return err
	}
	src := &checkedSection{reader: rd, want: v.Sums[i]}
	var load snapshot.Source = src
	if wrap != nil {
		load = wrap(src)
	}
	if err := sdb.Load(ctx, version, load); err != nil {
		return err
	}
	if !src.checked {
		return fault.New(fault.Internal, "backup: a section was loaded without its digest checked")
	}
	return nil
}

// checkedSection is the snapshot.Source of one section that, when the load
// asks for the sequences (the last thing it reads before it commits), reads
// the section's end and compares its digest with the first pass's: a
// section that differs fails the load, which then commits nothing.
type checkedSection struct {
	*reader
	want    FooterSection
	checked bool
}

// Sequences implements snapshot.Source.
func (c *checkedSection) Sequences() (map[string]int64, error) {
	seqs, err := c.reader.Sequences()
	if err != nil {
		return nil, err
	}
	_, sum, err := c.endSection()
	if err != nil {
		return nil, err
	}
	if sum != c.want {
		return nil, fault.New(fault.Invalid, "backup: the file changed between its check and its load")
	}
	c.checked = true
	return seqs, nil
}

// checkIdentity refuses a master that is not the installation the header
// names, or whose key check the key file does not open.
func checkIdentity(ctx context.Context, m master.Store, keys *secret.Keys, installationID string) error {
	id, err := m.Setting(ctx, installation.InstallationIDSetting)
	if err != nil || id != installationID {
		return fault.New(fault.Invalid, "backup: the master database in the backup is not the installation its header names")
	}
	check, err := m.Setting(ctx, installation.KeyCheckSetting)
	if err != nil {
		return fault.New(fault.Invalid, "backup: the master database in the backup has no key check")
	}
	return installation.CheckKeyFile(keys, id, check)
}

// OpenTenant opens a tenant's database, of the type and at the address its
// row in the master holds (a SQLite file in dataDir's tenants directory),
// with no registry: for a backup made with the server stopped, and a
// restore. It does not migrate.
func OpenTenant(ctx context.Context, keys *secret.Keys, dataDir string, row master.Tenant) (tenant.Store, error) {
	plain, err := keys.Open(registry.AddressContext(row.ID), row.SealedAddress)
	if err != nil {
		return nil, fault.Wrap(fault.Invalid, err, "backup: the tenant "+row.Name+"'s database address does not open with this key file")
	}
	address := string(plain)
	clear(plain)
	switch row.Driver {
	case master.SQLiteDriver:
		return driver.SQLiteTenants{DataDir: dataDir}.Open(ctx, row.ID, row.Name, address)
	case master.PostgresDriver:
		return driver.PostgresTenants{}.Open(ctx, row.ID, row.Name, address)
	}
	return nil, fault.New(fault.Invalid, "backup: the tenant "+row.Name+" is on a database type this server does not know")
}
