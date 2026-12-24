// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/fileerr"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/settingvalue"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// ImportMethod is the method of the audit entries an import writes.
const ImportMethod = "nopacs tenant import"

// importUser is the local user of an import's audit entries.
const importUser = "import"

// ImportConfig is what ImportTenant needs.
type ImportConfig struct {
	// File is the export's path. It is read twice: once whole to check it,
	// then to load it.
	File string
	// TransferKey is the export's transfer key, 32 bytes.
	TransferKey []byte
	// Keys is this installation's key file: every sealed value is sealed
	// again with it, and the owner and correction records are
	// authenticated with it.
	Keys *secret.Keys
	// Installation is this installation's id.
	Installation string
	// Master is this installation's master database, open and migrated.
	Master master.Store
	// DataDir is this installation's data directory, where a tenant on
	// SQLite gets its file.
	DataDir string
	// Driver is the database type the tenant is loaded into, SQLite unless
	// it is master.PostgresDriver; Address is the address of an empty
	// Postgres schema for it.
	Driver, Address string
	// Areas, when not nil, returns the directories the server keeps for a
	// tenant by its name (its incoming area, its TLS files): the import is
	// refused while one of them holds a file, as a creation is
	// (registry.CheckUnused).
	Areas func(name string) []registry.Area
	// Scratch is the Postgres schema the catalog of a tenant on Postgres is
	// rebuilt in.
	Scratch string
	// TakeOver lets the import write a storage's owner record over one that
	// names another installation than the exporting one, or a later
	// generation than the export holds.
	TakeOver bool
	// Now is the clock; nil is time.Now.
	Now func() time.Time
	// Log takes the rebuild's lines; nil discards them.
	Log *slog.Logger
	// RebuildTimeout bounds the rebuild; 0 is DefaultRebuildTimeout.
	RebuildTimeout time.Duration
	// SourceAuditKey is the fingerprint of the exporting installation's
	// audit public key (auditseal.KeyFingerprint) as that installation
	// shows it, learned from it by a way of the operator's own, not from
	// the file. The export's signature over its contents and its audit
	// log's checkpoints are checked under the key the file carries; this
	// fingerprint is what makes that key the exporting installation's:
	// an export whose key has another is refused before anything is
	// written. It is required unless UnverifiedSource is set.
	SourceAuditKey string
	// UnverifiedSource lets an import go on without SourceAuditKey: the
	// file is then checked only against itself (its signature under the
	// key it carries), which anyone who holds the transfer key and a key
	// of their own can make agree; the import's audit entry records that
	// its source was not verified.
	UnverifiedSource bool
	// DropUnopened lets an import go on without the sealed values the
	// transfer key does not open, which earlier versions left in an export
	// under the exporting installation's key file. Each is left out, what
	// held it is turned off or ended, and the report and the audit log name
	// it. A value the tenant cannot be without (its own secrets, a
	// storage's credential) refuses the import all the same.
	DropUnopened bool
}

// ImportReport is what an import did.
type ImportReport struct {
	// Tenant and TenantID name the tenant loaded.
	Tenant, TenantID string
	// From is the exporting installation's id; Exported when it exported.
	From     string
	Exported time.Time
	// Section is the tenant's section, with its recovery point.
	Section Section
	// Result is the reconcile with the storages: the owner generations
	// taken, the correction records written again under this
	// installation's key, the catalog rebuilt.
	Result TenantResult
	// Rewritten counts the correction records written again under this
	// installation's key.
	Rewritten int
	// Audit is what the import did with the tenant's audit log.
	Audit AuditResealed
	// SourceVerified reports that the export's signing key was checked
	// against the fingerprint given (ImportConfig.SourceAuditKey); false
	// for an import with UnverifiedSource, whose file was checked only
	// against itself.
	SourceVerified bool
	// DroppedSettings names, in order, the tenant's overrides of settings
	// this installation decides (receiver.ports among them) that the export
	// held and the import removed: each was the exporting installation's
	// allotment, which this installation's admin gives anew.
	DroppedSettings []string
	// DroppedValues are the sealed values the import left out
	// (ImportConfig.DropUnopened).
	DroppedValues []DroppedValue
}

// AuditResealed is the tenant's audit log as an import sealed it again
// under this installation's key: what the exporting installation found of
// it and the import recomputed, and this installation's last checkpoint,
// which now covers every entry.
type AuditResealed struct {
	// Source is what the export says of the log (auditseal.HandOffCheck),
	// with the exporting installation's last checkpoint signed.
	Source auditseal.HandOff
	// Checked is what the import found when it recomputed the log from the
	// file, with the fingerprint of the exporting installation's key.
	Checked auditseal.SourceResult
	// Last is this installation's last checkpoint of the log; Sealed is
	// false for a log with no entry.
	Last   master.AuditCheckpoint
	Sealed bool
}

// resealAudit writes the import's marker at the end of the imported
// tenant's log and seals the whole log under this installation's key
// (auditseal.SealWhole): the load dropped the exporting installation's
// checkpoints and seqs, after checking them (checked). verified says
// whether the export's key matched the fingerprint the import was given;
// the marker records it.
func resealAudit(ctx context.Context, cfg ImportConfig, row master.Tenant, st tenant.Store, source auditseal.HandOff,
	checked auditseal.SourceResult, verified bool) (AuditResealed, error) {
	out := AuditResealed{Source: source, Checked: checked}
	signer, err := auditseal.Signer(cfg.Keys)
	if err != nil {
		return out, err
	}
	now := func() time.Time { return cfg.Now().UTC() }
	if err := st.AppendAudit(ctx, auditseal.HandOffMarker(randid.ID(), now().Truncate(time.Microsecond), row.Name, source,
		verified, checked.Fingerprint)); err != nil {
		return out, err
	}
	out.Last, out.Sealed, err = auditseal.SealWhole(ctx, st, cfg.Installation, row.ID, signer, now)
	return out, err
}

// sealRest seals what was written to the log after resealAudit, moving
// a's last checkpoint to the new end.
func sealRest(ctx context.Context, cfg ImportConfig, row master.Tenant, st tenant.Store, a *AuditResealed) error {
	signer, err := auditseal.Signer(cfg.Keys)
	if err != nil {
		return err
	}
	last, ok, err := auditseal.SealWhole(ctx, st, cfg.Installation, row.ID, signer, func() time.Time { return cfg.Now().UTC() })
	if err != nil {
		return err
	}
	if ok {
		a.Last, a.Sealed = last, true
	}
	return nil
}

// ImportTenant loads a tenant's export into this installation, with the
// server stopped (the caller holds the data directory's lock): it checks the
// whole file under the transfer key before writing anything (the transfer
// key is symmetric and says nothing of who made the file); loads the
// tenant's database, each sealed value sealed again with this
// installation's key file, recomputing on the way the exporting
// installation's audit log from the file's rows against the header's
// signed account of it; seals that log whole under this installation's key
// (resealAudit); takes each storage over with an owner record one
// generation past the export's, before the tenant opens, so the exporting
// installation, started again against the storages, fences the tenant;
// writes every correction record again under this installation's key, as
// its row says (each row came in the file, and nothing was written after
// the export's snapshot); rebuilds the catalog from the storages, which
// begins a new event history; and registers the tenant, ready, last, with
// its audit entry and the master's anchor of its log. A tenant of the same
// name or id refuses the import. Before the catalog is rebuilt, the
// tenant's overrides of settings this installation decides are dropped
// (dropInstallationSettings).
//
// Its refusals say "tenant import:", never "backup:", which the backup and
// restore share with it (importError).
func ImportTenant(ctx context.Context, cfg ImportConfig) (ImportReport, error) {
	rep, err := importTenant(ctx, cfg)
	return rep, importError(err)
}

// importPrefix starts an import's refusal, in place of backupPrefix, which
// starts the backup's.
const (
	importPrefix = "tenant import: "
	backupPrefix = "backup: "
)

// secretPrefix starts a refusal of the encrypted file's reader (package
// secret), which names the file a backup.
const secretPrefix = "secret: "

// exportWords puts, in a refusal of the encrypted file's reader, the export
// and its transfer key where the reader names a backup and a key file.
var exportWords = strings.NewReplacer("the backup", "the export", "a nopacs backup file", "a nopacs export file",
	"another key file", "another transfer key")

// importError returns err with its message, as a person reads it, naming the
// tenant import rather than a backup: the checks of the file, the tenant's
// load and its reconcile are the backup's own and say "backup:" there (or
// "secret: the backup ..." for a file the transfer key does not open),
// which an operator who ran nopacs-server tenant import would take for
// another command. The kind and the cause are kept.
func importError(err error) error {
	if err == nil {
		return nil
	}
	msg := fault.Message(err)
	switch {
	case strings.HasPrefix(msg, backupPrefix):
		msg = strings.TrimPrefix(msg, backupPrefix)
	case strings.HasPrefix(msg, secretPrefix) && strings.Contains(msg, "backup"):
		msg = strings.TrimPrefix(msg, secretPrefix)
	default:
		return err
	}
	msg = strings.ReplaceAll(msg, ": "+backupPrefix, ": ")
	msg = strings.ReplaceAll(msg, ": "+secretPrefix, ": ")
	return fault.Wrap(fault.KindOf(err), err, importPrefix+exportWords.Replace(msg))
}

// importTenant is ImportTenant, its refusals as the backup words them.
func importTenant(ctx context.Context, cfg ImportConfig) (ImportReport, error) {
	var rep ImportReport
	if cfg.Keys == nil || cfg.Master == nil || cfg.File == "" || cfg.DataDir == "" || cfg.Installation == "" {
		return rep, fault.New(fault.Internal, "backup: an import needs the file, the key file, the master, the data directory and the installation's id")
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
	// The caller holds the lock, so no restore or reconcile can begin now.
	if err := CheckNotInterrupted(cfg.DataDir); err != nil {
		return rep, err
	}
	if strings.TrimSpace(cfg.SourceAuditKey) == "" && !cfg.UnverifiedSource {
		return rep, fault.New(fault.Precondition, "backup: an import needs the fingerprint of the exporting installation's audit key "+
			"(--source-audit-key), learned from that installation, not from the file: without it nothing shows who made the file, "+
			"since the transfer key is shared; --unverified-source imports it without that proof, and the import's audit entry says so")
	}
	rep.SourceVerified = strings.TrimSpace(cfg.SourceAuditKey) != ""
	tk, err := secret.TransferKeys(cfg.TransferKey)
	if err != nil {
		return rep, err
	}
	f, err := os.Open(cfg.File) // #nosec G304 -- the file a person named on the command line.
	if err != nil {
		return rep, fault.Wrap(fault.Invalid, err, "backup: the export "+cfg.File+" cannot be opened"+fileerr.Why(err))
	}
	defer func() { _ = f.Close() }()
	v, err := Verify(f, tk)
	if err != nil {
		return rep, err
	}
	if v.Header.Format != ExportFormat || len(v.Starts) != 1 {
		return rep, fault.New(fault.Invalid, "backup: "+cfg.File+" is not a tenant's export; a backup is restored with nopacs-server backup restore")
	}
	// The exporting installation's id goes into audit entries and the
	// output: one that is not an id this server makes (randid, at most
	// master.MaxIDLength of A-Z, a-z, 0-9, _ and -) is refused before
	// anything is written, rather than stopping the import half way at an
	// entry it does not fit.
	if err := master.ValidateID("source installation id", v.Header.Installation); err != nil {
		return rep, fault.New(fault.Invalid, "backup: the export names its source installation by something that is not an installation id: "+fault.Message(err))
	}
	start, end := v.Starts[0], v.Ends[0]
	rep.Tenant, rep.TenantID, rep.From, rep.Exported = start.Tenant, start.TenantID, v.Header.Installation, v.Header.Time
	rep.Section = Section{Tenant: start.Tenant, Tables: v.Sums[0].Tables, Rows: v.Sums[0].Rows, SHA256: v.Sums[0].SHA256, Point: end.Point}
	if err := v.CheckVersions(); err != nil {
		return rep, err
	}
	if v.Header.Installation == cfg.Installation {
		return rep, fault.New(fault.Invalid, "backup: the export was made by this installation; a tenant handed off is taken back with nopacs tenant reclaim")
	}
	if err := checkSourceKey(*v.Header.Audit, v.Header.Installation, cfg.SourceAuditKey); err != nil {
		return rep, err
	}
	if err := checkStatement(v); err != nil {
		return rep, err
	}
	if err := checkNoTenant(ctx, cfg.Master, start); err != nil {
		return rep, err
	}
	if err := v.unopened.refuse(start.Tenant, cfg.DropUnopened); err != nil {
		return rep, err
	}
	// Nothing was written before this point.
	row := master.Tenant{ID: start.TenantID, Name: start.Tenant, Driver: master.SQLiteDriver, State: master.StateReady}
	if cfg.Driver == master.PostgresDriver {
		row.Driver = master.PostgresDriver
	}
	st, err := createTenantDB(ctx, cfg, row)
	if err != nil {
		return rep, err
	}
	defer func() { _ = st.Close() }()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return rep, fault.Wrap(fault.Invalid, err, "backup: the export cannot be read again")
	}
	var drop *unopenedDrop
	if cfg.DropUnopened {
		drop = &unopenedDrop{}
	}
	source, err := loadExport(ctx, f, tk, cfg.Keys, st, v, cfg.DataDir, drop)
	if err != nil {
		return rep, fault.Wrap(fault.KindOf(err), err, "backup: the tenant "+row.Name+"'s database cannot be loaded: "+fault.Message(err)+
			"; remove what the import made of it before running it again"+leftAt(cfg, row))
	}
	// The log is sealed under this installation's key before any owner
	// record is taken: a log that cannot be sealed leaves the storages to
	// the exporting installation.
	if rep.Audit, err = resealAudit(ctx, cfg, row, st, *v.Header.Audit, source, rep.SourceVerified); err != nil {
		return rep, fault.Wrap(fault.KindOf(err), err, "backup: the tenant "+row.Name+"'s audit log cannot be sealed under this installation's key: "+
			fault.Message(err)+"; remove what the import made of it before running it again"+leftAt(cfg, row))
	}
	now := cfg.Now().UTC().Truncate(time.Microsecond)
	if rep.DroppedSettings, err = dropInstallationSettings(ctx, st, row.Name, v.Header.Installation, now); err != nil {
		return rep, fault.Wrap(fault.KindOf(err), err, "backup: the tenant "+row.Name+"'s settings this installation decides cannot be dropped: "+
			fault.Message(err)+"; remove what the import made of it before running it again"+leftAt(cfg, row))
	}
	res, rewritten, err := reconcileImport(ctx, cfg, row, st, v.Header.Installation, now)
	rep.Result, rep.Rewritten = res, rewritten
	if err != nil {
		return rep, fault.Wrap(fault.KindOf(err), err, "backup: the tenant "+row.Name+" cannot be reconciled with its storages: "+fault.Message(err)+
			"; remove what the import made of it before running it again"+leftAt(cfg, row))
	}
	if drop != nil {
		// After the reconcile, whose rebuild made the catalog a commitment
		// request is decided against; nothing of the tenant runs before it
		// is registered.
		if rep.DroppedValues, err = drop.end(ctx, st, cfg.Keys, row, v.Header.Installation, now); err != nil {
			return rep, fault.Wrap(fault.KindOf(err), err, "backup: the tenant "+row.Name+" cannot be left without the values that do not open: "+
				fault.Message(err)+"; remove what the import made of it before running it again"+leftAt(cfg, row))
		}
	}
	// What the reconcile wrote to the log (its own entries) is sealed too,
	// so the master's anchor, set with the registration, is at the log's
	// end. Every entry the file brought is already sealed above; a failure
	// here leaves only server-made entries for the running sealer.
	if err := sealRest(ctx, cfg, row, st, &rep.Audit); err != nil {
		return rep, fault.Wrap(fault.KindOf(err), err, "backup: the tenant "+row.Name+"'s audit log cannot be sealed after its storages were taken over: "+
			fault.Message(err)+"; remove what the import made of it before running it again"+leftAt(cfg, row))
	}
	if err := register(ctx, cfg, row, rep, now); err != nil {
		return rep, err
	}
	return rep, nil
}

// leftAt names where the import left the tenant's database, for a person to
// remove before an import is run again.
func leftAt(cfg ImportConfig, row master.Tenant) string {
	if row.Driver == master.SQLiteDriver {
		if p, err := (driver.SQLiteTenants{DataDir: cfg.DataDir}).Path(row.Name); err == nil {
			return " (" + p + ")"
		}
	}
	return " (the Postgres schema given)"
}

// checkNoTenant refuses an import whose tenant's name or id this
// installation already holds.
func checkNoTenant(ctx context.Context, m master.Store, s SectionStart) error {
	if _, err := m.TenantByName(ctx, s.Tenant); err == nil {
		return fault.New(fault.Conflict, "backup: this installation already has a tenant named "+s.Tenant)
	} else if fault.KindOf(err) != fault.NotFound {
		return err
	}
	if _, err := m.Tenant(ctx, s.TenantID); err == nil {
		return fault.New(fault.Conflict, "backup: this installation already has the tenant "+s.TenantID+" under another name")
	} else if fault.KindOf(err) != fault.NotFound {
		return err
	}
	return nil
}

// createTenantDB opens the new tenant's database, which must not exist yet
// (SQLite) or be empty (Postgres). Before anything is made, the location and
// the tenant's areas are checked as a creation checks them
// (registry.CheckUnused), so an import never takes over what a removed
// tenant of the same name left: its database, its incoming area's files,
// its TLS credentials.
func createTenantDB(ctx context.Context, cfg ImportConfig, row master.Tenant) (tenant.Store, error) {
	var areas []registry.Area
	if cfg.Areas != nil {
		areas = cfg.Areas(row.Name)
	}
	if row.Driver == master.PostgresDriver {
		if cfg.Address == "" {
			return nil, fault.New(fault.Invalid, "backup: a tenant imported into Postgres needs the address of an empty schema")
		}
		if _, err := registry.CheckUnused(ctx, driver.PostgresTenants{}, row.Name, cfg.Address, areas); err != nil {
			return nil, err
		}
		return driver.PostgresTenants{}.Open(ctx, row.ID, row.Name, cfg.Address)
	}
	if cfg.Address != "" {
		return nil, fault.New(fault.Invalid, "backup: a tenant on SQLite takes no database address; its file is made in the data directory")
	}
	d := driver.SQLiteTenants{DataDir: cfg.DataDir}
	if _, err := registry.CheckUnused(ctx, d, row.Name, "", areas); err != nil {
		return nil, err
	}
	path, err := d.Path(row.Name)
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(path); err == nil {
		return nil, fault.New(fault.Conflict, "backup: "+path+" exists: an import was interrupted, or a tenant of that name was removed and its file left; "+
			"move it away before importing")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fault.Wrap(fault.Internal, err, "backup: "+path+" cannot be checked"+fileerr.Why(err))
	}
	if err := installation.EnsurePrivateDir(cfg.DataDir + string(os.PathSeparator) + driver.TenantsDir); err != nil {
		return nil, err
	}
	return d.Open(ctx, row.ID, row.Name, "")
}

// loadExport reads the export a second time from f, at its start, and loads
// its section into st, each sealed value sealed again from the transfer key
// to the key file and every correction marked as having no records written
// under this installation's key yet; then migrates it. On the way the
// exporting installation's audit log is recomputed from the file's rows
// (auditseal.SourceChain, its file in dir) and checked against the
// header's signed account of it (drop, when not nil, takes out the sealed
// values that do not open): the transfer key, which anyone holding it
// can encrypt an edited file under, vouches for nothing of the log.
func loadExport(ctx context.Context, f io.Reader, tk, keys *secret.Keys, st tenant.Store, v Verified, dir string,
	drop *unopenedDrop) (auditseal.SourceResult, error) {
	br, err := secret.NewBackupReader(f, tk)
	if err != nil {
		return auditseal.SourceResult{}, err
	}
	rd := newReader(br)
	if _, err := rd.readHeader(); err != nil {
		return auditseal.SourceResult{}, err
	}
	chain, err := auditseal.NewSourceChain(dir)
	if err != nil {
		return auditseal.SourceResult{}, err
	}
	defer func() { _ = chain.Close() }()
	r := &resealer{tenantID: v.Starts[0].TenantID, from: tk, to: keys, clearColumns: map[string]string{"corrections": "records_state"},
		zeroColumns: holdRecordsOwed, nullColumns: auditResealedNull, skipTables: auditResealedSkip, audit: &auditRows{chain: chain}, drop: drop}
	if err := loadSectionVia(ctx, rd, st, v, 0, func(src snapshot.Source) snapshot.Source { return resealSource{Source: src, r: r} }); err != nil {
		return auditseal.SourceResult{}, err
	}
	if _, more, err := rd.nextSection(); err != nil || more {
		if err == nil {
			err = badLayout("it holds more sections than it did")
		}
		return auditseal.SourceResult{}, err
	}
	res, err := chain.Check(*v.Header.Audit, v.Starts[0].TenantID)
	if err != nil {
		return res, err
	}
	return res, st.Migrate(ctx)
}

// checkSourceKey refuses an export whose audit account names another
// installation than its header, or, when want is given, whose signing key's
// fingerprint is not want. A match proves the file was signed by the
// holder of the key want names (its statement over every row and its log's
// checkpoints are then checked under that key, checkStatement and
// auditseal.SourceChain.Check); it says nothing of a file without want,
// whose key is whatever the file carries.
func checkSourceKey(h auditseal.HandOff, installation, want string) error {
	if h.Installation != installation {
		return fault.New(fault.Invalid, "backup: the export's audit log is of installation "+h.Installation+", not of the installation that made it")
	}
	got, err := h.Fingerprint()
	if err != nil {
		return err
	}
	if want != "" && !strings.EqualFold(strings.TrimSpace(want), got) {
		return fault.New(fault.Precondition, "backup: the export is signed by the audit key of fingerprint "+got+", not "+want+
			"; it was not signed by the installation whose key was given, and is not imported")
	}
	return nil
}

// checkStatement verifies the export's signature over its statement
// (exportStatement) under the key checkSourceKey checked: any row, count or
// header field changed after the export, under the transfer key, refuses
// the file before anything is written.
func checkStatement(v Verified) error {
	text, err := exportStatement(v.Header, v.Starts[0], v.Sums[0], v.Ends[0].Point)
	if err != nil {
		return err
	}
	return v.Header.Audit.VerifyStatement(v.Footer.Signature, text)
}

// reconcileImport takes the tenant's storages over from the exporting
// installation, writes every correction record again under this
// installation's key, and rebuilds the catalog, as a restore's reconcile
// does (reconcile).
func reconcileImport(ctx context.Context, cfg ImportConfig, row master.Tenant, st tenant.Store, from string, now time.Time) (TenantResult, int, error) {
	res := TenantResult{Tenant: row.Name}
	p, ok := st.(tenant.Pipeline)
	rs, ok2 := st.(tenant.Restoring)
	cs, ok3 := st.(tenant.Corrections)
	if !ok || !ok2 || !ok3 {
		return res, 0, fault.New(fault.Internal, "backup: this database type cannot be reconciled")
	}
	var err error
	if res.Credentials, err = missingCredentials(ctx, p, cfg.DataDir, row.Name); err != nil {
		return res, 0, err
	}
	if res.QuarantineMarked, err = rs.MarkQuarantineLost(ctx, nil); err != nil {
		return res, 0, err
	}
	// The keys that made its links stay with the other installation, which
	// may have revoked one since the export.
	if res.StudyLinksEnded, res.PackageLinksEnded, err = rs.EndOpenLinks(ctx, now); err != nil {
		return res, 0, err
	}
	opener := place.Opener{Values: settingvalue.Reader{Master: cfg.Master}, Keys: cfg.Keys, StaleUploadAge: -1}
	pt := place.TenantOf(row.ID, row.Name, st)
	held, err := heldOwners(ctx, rs)
	if err != nil {
		return res, 0, err
	}
	storages, err := listStorages(ctx, p)
	if err != nil {
		return res, 0, err
	}
	open := map[string]blob.Store{}
	defer func() {
		for _, s := range open {
			_ = s.Close()
		}
	}()
	claim := func(s tenant.Storage) ownerClaim {
		return ownerClaim{installation: cfg.Installation, tenantID: row.ID, storage: s.Name, row: held[s.Name],
			takeOver: cfg.TakeOver, keys: cfg.Keys, from: from, what: "the export",
			again: "run the import again with --take-over, so this installation owns it"}
	}
	// Every storage is opened and its record judged before the first is
	// taken: one refused after another was taken would leave the exporting
	// installation's tenant fenced and no tenant here.
	for _, s := range storages {
		bs, err := opener.Open(ctx, pt, s)
		if err != nil {
			return res, 0, fault.Wrap(fault.KindOf(err), err, "the storage "+s.Name+" cannot be opened (this installation must list its root or endpoint): "+
				fault.Message(err))
		}
		open[s.Name] = bs
		r, err := readOwner(ctx, bs, s.Name)
		if err != nil {
			return res, 0, err
		}
		if _, _, err := claim(s).judge(r); err != nil {
			return res, 0, err
		}
	}
	for _, s := range storages {
		gen, err := takeOwner(ctx, open[s.Name], claim(s), now)
		if err != nil {
			return res, 0, err
		}
		if err := rs.SetStorageOwner(ctx, s.Name, gen, now); err != nil {
			return res, 0, err
		}
		res.Owners = append(res.Owners, Owner{Storage: s.Name, Generation: gen})
	}
	// The export's database may hold a rebuild its server was working, which
	// would refuse the import's own (endRebuilds).
	if err := endRebuilds(ctx, rs, p, now); err != nil {
		return res, 0, err
	}
	rewritten, err := rewriteRecords(ctx, cfg, row, cs, open)
	if err != nil {
		return res, rewritten, err
	}
	if res.HoldsRewritten, err = rewriteHolds(ctx, cfg, row, st, open); err != nil {
		return res, rewritten, err
	}
	// As a restore's reconcile does: the export's rows were written by the
	// exporting installation, which may itself have made a delete from its
	// record.
	if _, err := rs.HoldEarlierPatientLabels(ctx); err != nil {
		return res, rewritten, err
	}
	rcfg := RestoreConfig{Keys: cfg.Keys, Scratch: cfg.Scratch, Log: cfg.Log, RebuildTimeout: cfg.RebuildTimeout, method: ImportMethod, localUser: importUser}
	job, tallies, err := rebuildCatalog(ctx, rcfg, cfg.Master, openedTenant{row: row, store: st}, p, opener, now)
	res.Rebuild, res.Tallies = job, tallies
	if err != nil {
		return res, rewritten, err
	}
	res.Relinked, err = rs.RelinkHidden(ctx)
	return res, rewritten, err
}

// rewriteRecords writes every correction's records again, as its row says,
// under this installation's key: the exporting installation's MACs do not
// verify here, and a rebuild applies no record that does not. The engine's
// own start does it (correct.Engine.Recover rewrites each correction whose
// records lag its row, which the load made every one), so a record is
// written by the one code that writes them.
func rewriteRecords(ctx context.Context, cfg ImportConfig, row master.Tenant, cs tenant.Corrections, open map[string]blob.Store) (int, error) {
	pending, err := countPending(ctx, cs)
	if err != nil || pending == 0 {
		return 0, err
	}
	e, err := correct.New(correct.Config{Tenant: row.Name, TenantID: row.ID, Keys: cfg.Keys, Store: cs, Now: cfg.Now, Log: cfg.Log,
		OpenStorage: func(_ context.Context, name string) (blob.Store, error) {
			if s, ok := open[name]; ok {
				return s, nil
			}
			return nil, fault.New(fault.NotFound, "the tenant has no storage "+name)
		}})
	if err != nil {
		return 0, err
	}
	if err := e.Recover(ctx); err != nil {
		return 0, fault.Wrap(fault.KindOf(err), err, "the correction records cannot be written again: "+fault.Message(err))
	}
	left, err := countPending(ctx, cs)
	if err != nil {
		return 0, err
	}
	if left != 0 {
		return pending - left, fault.New(fault.Unavailable, strconv.Itoa(left)+" corrections' records could not be written again")
	}
	return pending, nil
}

// countPending counts the corrections whose records lag their rows.
func countPending(ctx context.Context, cs tenant.Corrections) (int, error) {
	n, after := 0, ""
	for {
		page, err := cs.PendingCorrections(ctx, after, 1000)
		if err != nil {
			return 0, err
		}
		for _, c := range page {
			if c.RecordsState != c.State {
				n++
			}
			after = c.ID
		}
		if len(page) < 1000 {
			return n, nil
		}
	}
}

// register writes the tenant's row in the master, ready, with the import's
// audit entry: last, so a tenant the server opens was taken over whole.
func register(ctx context.Context, cfg ImportConfig, row master.Tenant, rep ImportReport, now time.Time) error {
	sealed, err := cfg.Keys.Seal(registry.AddressContext(row.ID), []byte(cfg.Address))
	if err != nil {
		return fault.Wrap(fault.Internal, err, "backup: the tenant's database address cannot be sealed")
	}
	row.SealedAddress, row.Created = sealed, now
	var owners []string
	for _, o := range rep.Result.Owners {
		owners = append(owners, o.Storage+"="+strconv.FormatInt(o.Generation, 10))
	}
	e := master.AuditEntry{ID: randid.ID(), Time: now, LocalUser: importUser, Method: ImportMethod, TenantName: row.Name,
		Object: "tenant/" + row.Name, Outcome: master.OutcomeDone,
		Reason: "the tenant imported from installation " + rep.From + ", exported at " + rep.Exported.Format(time.RFC3339) + sourceNote(rep.SourceVerified) + droppedNote(rep.DroppedValues)}
	e = e.WithDetails("from_installation", rep.From, "exported", rep.Exported.Format(time.RFC3339Nano), "section_sha256", rep.Section.SHA256,
		"owner_generations", strings.Join(owners, ","), "records_rewritten", strconv.Itoa(rep.Rewritten),
		// The two chains of the tenant's audit log, tied: the exporting
		// installation's last checkpoint, signed, with its key's
		// fingerprint, recomputed here from the file, and this
		// installation's, which seals every entry again.
		"audit_source_key", rep.Audit.Checked.Fingerprint, "audit_source_verified", strconv.FormatBool(rep.SourceVerified),
		"audit_source_to_seq", strconv.FormatInt(rep.Audit.Source.To, 10), "audit_source_digest", rep.Audit.Source.Digest,
		"audit_source_checkpoint", sourceCheckpointDetail(rep.Audit.Source.Last), "audit_source_signature", sourceSignature(rep.Audit.Source.Last),
		"audit_source_entries", strconv.FormatInt(rep.Audit.Checked.Entries, 10),
		"audit_source_unsealed", strconv.FormatInt(rep.Audit.Checked.Unsealed, 10),
		"audit_to_seq", strconv.FormatInt(rep.Audit.Last.To, 10), "audit_digest", auditDigest(rep.Audit),
		"settings_dropped", droppedDetail(rep.DroppedSettings))
	if err := cfg.Master.CreateTenant(ctx, row, e, master.LocalOperator()); err != nil {
		return err
	}
	// The master's anchor of the log is the new chain's last checkpoint: a
	// creation drops any anchor a tenant of this id left (the tenant held
	// here before, and handed back), which names the old chain.
	if !rep.Audit.Sealed {
		return nil
	}
	if err := cfg.Master.SetAuditAnchor(ctx, master.AuditAnchor{Log: row.ID, To: rep.Audit.Last.To, Digest: rep.Audit.Last.Digest}); err != nil {
		return fault.Wrap(fault.KindOf(err), err, "backup: the tenant is imported, but the master's anchor of its audit log could not be kept; "+
			"the sealing pass keeps it: "+fault.Message(err))
	}
	return nil
}

// sourceNote is what an import's audit entry adds to its reason when the
// export's signing key was not checked against a fingerprint given.
func sourceNote(verified bool) string {
	if verified {
		return ""
	}
	return "; its source was not verified: no fingerprint of the exporting installation's audit key was given (--unverified-source)"
}

// auditDigest returns the digest of the import's last checkpoint, hex, or
// empty for a log with none.
func auditDigest(a AuditResealed) string {
	if !a.Sealed {
		return ""
	}
	return hex.EncodeToString(a.Last.Digest[:])
}

// sourceCheckpointDetail returns the fields of the exporting
// installation's signed last checkpoint but its signature, in one detail:
// from, to, key version, time in microseconds, head and previous digest,
// comma separated, from which its signed text is rebuilt with the
// exporting installation's id and the tenant's. Empty for none.
func sourceCheckpointDetail(c *auditseal.HandOffCheckpoint) string {
	if c == nil {
		return ""
	}
	return strings.Join([]string{strconv.FormatInt(c.From, 10), strconv.FormatInt(c.To, 10), strconv.FormatUint(uint64(c.KeyVersion), 10),
		strconv.FormatInt(c.Time.UnixMicro(), 10), c.Head, c.Previous}, ",")
}

// sourceSignature returns the signature of the exporting installation's
// last checkpoint, hex, or empty for none.
func sourceSignature(c *auditseal.HandOffCheckpoint) string {
	if c == nil {
		return ""
	}
	return c.Signature
}
