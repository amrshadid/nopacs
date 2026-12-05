// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"crypto/sha256"
	"io"
	"slices"
	"time"

	"github.com/amrshadid/nopacs/internal/auditseal"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// A tenant's export is the plaintext of a backup (doc.go) with
// "format":"nopacs-tenant-export" in its header and one section, the
// tenant's, encrypted with the backup cipher under a transfer key made for
// the export (secret.NewTransferKey) rather than one derived from the key
// file. Every sealed value in it is opened with the exporting
// installation's key file and sealed again under the transfer key, with
// the same context, so the two key files never meet on one machine: the
// import opens each with the transfer key and seals it with its own. The
// tenant keeps its id across the move, so each value's context, and the
// correction records' and owner records' binding to the tenant, stay
// what they were.

// sealedColumn is a column of a tenant's database that holds a value
// sealed with the installation key: the column of the row's name, the
// sealed column, and the context the value is sealed under.
type sealedColumn struct {
	name, sealed string
	context      func(tenantID, name string) string
}

// sealedColumns are, by table, the sealed values a tenant's database holds:
// its own secrets (the naming, UID and date-shift keys), an S3 storage's
// secret access key, and a stow sender's credential.
var sealedColumns = map[string]sealedColumn{
	"tenant_secrets": {name: "name", sealed: "sealed", context: func(id, name string) string {
		return registry.SecretContext(id, tenant.SecretName(name))
	}},
	"storages": {name: "name", sealed: "s3_secret", context: place.SecretContext},
	"senders":  {name: "name", sealed: "credential", context: place.CredentialContext},
}

// resealer opens each sealed value of a table as it passes, with from, and
// seals it again under to, with the same context. A value that does not
// open fails it: a value nobody can open on the other side is not carried
// as if it were whole.
type resealer struct {
	tenantID string
	from, to *secret.Keys
	// table is the current table's name; nameAt and sealedAt the positions
	// of its sealed column's two columns, -1 for a table with none.
	table            string
	nameAt, sealedAt int
	// clear is a column to empty on its way, -1 for none (records_state,
	// on an import: correctionsReset).
	clearAt int
	// clearColumns are, by table, the column an import empties.
	clearColumns map[string]string
	// zeroAt are the columns to set to 0 on their way; zeroColumns are, by
	// table, the columns an import sets to 0 (a hold record's written
	// count and seal version, on an import: holdRecordsOwed).
	zeroAt      []int
	zeroColumns map[string][]string
	// nullAt is a column to set to NULL on its way, -1 for none; nullColumns
	// are, by table, the column an import sets to NULL (the audit log's seq,
	// on an import: auditResealed).
	nullAt      int
	nullColumns map[string]string
	// skip reports that the current table's rows are dropped on their way;
	// skipTables are the tables an import drops the rows of.
	skip       bool
	skipTables map[string]bool
	// audit, on an import, takes the rows of the audit log and its
	// checkpoints as they come, before their seqs and checkpoints are
	// dropped, to check them against what the export says; nil on an
	// export.
	audit *auditRows
}

// The audit log of an imported tenant is sealed again under the importing
// installation's key (auditseal.SealWhole): its entries come without the
// seq the exporting installation's chain gave them, and the exporting
// installation's checkpoints and the anchor of its master's log, which
// nothing here could check or extend, are dropped.
var (
	auditResealedNull = map[string]string{"audit": "seq"}
	auditResealedSkip = map[string]bool{"audit_checkpoints": true, "audit_anchors": true}
)

// begin takes the next table's columns.
func (r *resealer) begin(t snapshot.Table) {
	r.table, r.nameAt, r.sealedAt, r.clearAt, r.nullAt, r.zeroAt = t.Name, -1, -1, -1, -1, nil
	r.skip = r.skipTables[t.Name]
	if r.audit != nil {
		r.audit.begin(t)
	}
	sc, ok := sealedColumns[t.Name]
	clearCol, nullCol := r.clearColumns[t.Name], r.nullColumns[t.Name]
	for i, c := range t.Columns {
		if slices.Contains(r.zeroColumns[t.Name], c.Name) {
			r.zeroAt = append(r.zeroAt, i)
			continue
		}
		switch {
		case ok && c.Name == sc.name:
			r.nameAt = i
		case ok && c.Name == sc.sealed:
			r.sealedAt = i
		case clearCol != "" && c.Name == clearCol:
			r.clearAt = i
		case nullCol != "" && c.Name == nullCol:
			r.nullAt = i
		}
	}
	if r.nameAt < 0 {
		r.sealedAt = -1
	}
}

// row reseals the current table's sealed value in values, and empties the
// column to clear.
func (r *resealer) row(values []any) error {
	if r.audit != nil {
		if err := r.audit.row(values); err != nil {
			return err
		}
	}
	if r.clearAt >= 0 {
		values[r.clearAt] = ""
	}
	if r.nullAt >= 0 {
		values[r.nullAt] = nil
	}
	for _, i := range r.zeroAt {
		values[i] = int64(0)
	}
	if r.sealedAt < 0 || values[r.sealedAt] == nil {
		return nil
	}
	sealed, ok := values[r.sealedAt].([]byte)
	name, ok2 := values[r.nameAt].(string)
	if !ok || !ok2 {
		return fault.New(fault.Invalid, "backup: a sealed value of "+r.table+" is not of its column's kind")
	}
	context := sealedColumns[r.table].context(r.tenantID, name)
	plain, err := r.from.Open(context, sealed)
	if err != nil {
		return fault.Wrap(fault.Invalid, err, "backup: a sealed value of "+r.table+" ("+name+") does not open; it cannot be carried")
	}
	again, err := r.to.Seal(context, plain)
	clear(plain)
	if err != nil {
		return err
	}
	values[r.sealedAt] = again
	return nil
}

// resealSink is the snapshot.Sink of an export: each row resealed on its
// way to the file.
type resealSink struct {
	snapshot.Sink
	r *resealer
}

// Table implements snapshot.Sink.
func (s resealSink) Table(t snapshot.Table) error {
	s.r.begin(t)
	return s.Sink.Table(t)
}

// Row implements snapshot.Sink.
func (s resealSink) Row(values []any) error {
	if err := s.r.row(values); err != nil {
		return err
	}
	return s.Sink.Row(values)
}

// resealSource is the snapshot.Source of an import: each row resealed on
// its way to the database.
type resealSource struct {
	snapshot.Source
	r *resealer
}

// NextTable implements snapshot.Source.
func (s resealSource) NextTable() (snapshot.Table, bool, error) {
	t, ok, err := s.Source.NextTable()
	if ok && err == nil {
		s.r.begin(t)
	}
	return t, ok, err
}

// NextRow implements snapshot.Source. The rows of a table dropped are read,
// so the section's digest still covers them, and not handed on.
func (s resealSource) NextRow(values []any) (bool, error) {
	for {
		ok, err := s.Source.NextRow(values)
		if !ok || err != nil {
			return ok, err
		}
		if !s.r.skip {
			return true, s.r.row(values)
		}
		if s.r.audit != nil {
			if err := s.r.audit.row(values); err != nil {
				return false, err
			}
		}
	}
}

// ExportConfig is what ExportTenant needs.
type ExportConfig struct {
	// Installation is the exporting installation's id.
	Installation string
	// Keys is its key file, which opens the tenant's sealed values.
	Keys *secret.Keys
	// Tenant, TenantID and Driver name the tenant and its database type.
	Tenant, TenantID, Driver string
	// DB reads the tenant's database.
	DB snapshot.Database
	// Store is the same database as the tenant's port, whose owner
	// generations Owners takes further.
	Store tenant.Store
	// Owners takes every storage's owner record one generation further
	// before the snapshot (OwnerCheck.Advance).
	Owners OwnerAdvancer
	// Out receives the encrypted file.
	Out io.Writer
	// Anchors, when not nil, reads the anchors the master keeps of every
	// tenant's audit log (master.AuditSealReads.AuditAnchors): the
	// tenant's own is checked with its log before the export, so a log
	// taken back past what the master saw of it is not handed over. Nil
	// checks the log against its own checkpoints alone.
	Anchors AnchorReader
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// AnchorReader reads the anchors the master keeps of the tenants' audit
// logs.
type AnchorReader interface {
	// AuditAnchors returns every anchor the master keeps.
	AuditAnchors(ctx context.Context) ([]master.AuditAnchor, error)
}

// auditHandOff verifies the tenant's audit log whole, with the key file's
// public keys and the anchor the master keeps of it (auditseal.HandOffCheck).
func auditHandOff(ctx context.Context, cfg ExportConfig) (auditseal.HandOff, error) {
	var anchors []master.AuditAnchor
	if cfg.Anchors != nil {
		held, err := cfg.Anchors.AuditAnchors(ctx)
		if err != nil {
			return auditseal.HandOff{}, err
		}
		for _, a := range held {
			if a.Log == cfg.TenantID {
				anchors = append(anchors, a)
			}
		}
	}
	return auditseal.HandOffCheck(ctx, cfg.Store, cfg.Keys, cfg.Installation, cfg.TenantID, anchors)
}

// OwnerAdvancer takes every storage's owner record of a tenant one
// generation further (OwnerCheck.Advance).
type OwnerAdvancer interface {
	// Advance writes each storage's owner record, and the generation the
	// tenant's database holds for it, one generation further, and returns
	// the generations written.
	Advance(ctx context.Context, id, name string, st tenant.Store) ([]Owner, error)
}

// ExportTenant writes the tenant's export to cfg.Out, its database read in
// one read transaction without the catalog, every sealed value sealed again
// under a new transfer key and the whole encrypted under it, and returns
// what it holds with the transfer key, which the caller hands on once and
// clears. What it wrote before a failure is no export and opens to
// nothing: the cipher's last chunk is written only by a whole one.
//
// First the tenant's audit log is verified whole with the key file's
// public keys and the master's anchor of it (auditseal.HandOffCheck): a log
// that does not verify is refused before anything moves, and what the
// check found goes into the export's header for the import to keep.
//
// Before the snapshot every storage's owner record is taken one generation
// further (cfg.Owners), so the export holds the newest generation of each:
// a reclaim takes them further again, and an import of this export after
// it meets a later generation than the export holds and is refused, rather
// than bring back on the other installation what the source changed since.
func ExportTenant(ctx context.Context, cfg ExportConfig) (Summary, []byte, error) {
	if cfg.Keys == nil || cfg.DB == nil || cfg.Store == nil || cfg.Owners == nil || cfg.Out == nil || cfg.Installation == "" || cfg.Tenant == "" || cfg.TenantID == "" {
		return Summary{}, nil, fault.New(fault.Internal, "backup: an export needs the key file, the tenant's database and owner records, its name and id, "+
			"the installation's id and a place to write")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	// The export is stamped with this binary's baseline: a tenant database
	// made by another build is refused before its owner records move or a
	// byte is written.
	if err := checkSchemas(ctx, []Database{{Tenant: cfg.Tenant, DB: cfg.DB}}); err != nil {
		return Summary{}, nil, err
	}
	// The log is checked here, where the key that signed its checkpoints
	// is, before anything moves: the importing installation seals it again
	// under its own key, which would vouch for whatever it was given.
	audit, err := auditHandOff(ctx, cfg)
	if err != nil {
		return Summary{}, nil, err
	}
	if _, err := cfg.Owners.Advance(ctx, cfg.TenantID, cfg.Tenant, cfg.Store); err != nil {
		return Summary{}, nil, fault.Wrap(fault.KindOf(err), err, "the owner records of the tenant "+cfg.Tenant+" cannot be taken further: "+fault.Message(err))
	}
	key, tk, err := secret.NewTransferKey()
	if err != nil {
		return Summary{}, nil, err
	}
	sum, err := exportUnder(ctx, cfg, tk, audit)
	if err != nil {
		clear(key)
		return Summary{}, nil, err
	}
	return sum, key, nil
}

// exportUnder writes the export under the transfer key tk, with what the
// verification of the tenant's audit log found in its header.
func exportUnder(ctx context.Context, cfg ExportConfig, tk *secret.Keys, audit auditseal.HandOff) (Summary, error) {
	now := cfg.Now().UTC().Truncate(time.Microsecond)
	_, tenantSchema, err := driver.SchemaFingerprints()
	if err != nil {
		return Summary{}, err
	}
	out := &countingWriter{w: cfg.Out, h: sha256.New()}
	bw, err := secret.NewBackupWriter(out, tk)
	if err != nil {
		return Summary{}, err
	}
	pw := newWriter(bw)
	sum := Summary{Installation: cfg.Installation, Time: now}
	head := Header{Format: ExportFormat, Installation: cfg.Installation, Time: now, Sections: 1, Audit: &audit}
	if err := pw.header(head); err != nil {
		return Summary{}, err
	}
	start := SectionStart{Index: 0, Database: DatabaseTenant, Tenant: cfg.Tenant, TenantID: cfg.TenantID, Driver: cfg.Driver}
	if err := pw.begin(start); err != nil {
		return Summary{}, err
	}
	p, err := cfg.DB.Snapshot(ctx, resealSink{Sink: pw, r: &resealer{tenantID: cfg.TenantID, from: cfg.Keys, to: tk}})
	if err != nil {
		return Summary{}, fault.Wrap(fault.KindOf(err), err, "backup: the tenant "+cfg.Tenant+"'s database cannot be read: "+fault.Message(err))
	}
	point := pointOf(p, tenantSchema, int64(cfg.Keys.SealVersion()))
	f, err := pw.end(point)
	if err != nil {
		return Summary{}, err
	}
	sum.Sections = append(sum.Sections, Section{Tenant: cfg.Tenant, Tables: f.Tables, Rows: f.Rows, SHA256: f.SHA256, Point: point})
	// The whole export is signed with the installation's newest audit key,
	// the one `nopacs audit public-key` writes: the importing installation
	// verifies it under the key whose fingerprint it checks before it
	// writes anything.
	text, err := exportStatement(head, start, f, point)
	if err != nil {
		return Summary{}, err
	}
	sig, err := auditseal.SignStatement(cfg.Keys, audit, text)
	if err != nil {
		return Summary{}, err
	}
	if err := pw.footer(&sig); err != nil {
		return Summary{}, err
	}
	if err := bw.Close(); err != nil {
		return Summary{}, err
	}
	sum.Size, sum.SHA256 = out.n, out.h.Sum(nil)
	sum.Audit = &audit
	return sum, nil
}
