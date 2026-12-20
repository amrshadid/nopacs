// SPDX-License-Identifier: Apache-2.0

package backup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/driver/sqlkit"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/sealedplace"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// sealEveryKind keeps in the rig's tenant, through its ports, a value of
// every kind a tenant's database holds, but for an S3 storage's secret: the
// hand-off reaches every storage, and there is no S3 server here
// (TestResealerTakesEverySealedColumn has it).
func (r *rig) sealEveryKind() {
	r.t.Helper()
	ok := func(what string, err error) {
		r.t.Helper()
		if err != nil {
			r.t.Fatalf("%s: %v", what, err)
		}
	}
	seal := func(kind master.SealedKind, row ...string) []byte {
		r.t.Helper()
		under, err := sealedplace.Context(tenantID, kind, row)
		ok("a context", err)
		b, err := r.keys.Seal(under, []byte("plain of "+sealedplace.Name(kind, row)))
		ok("sealing", err)
		return b
	}
	st := r.st.(interface {
		tenant.Pipeline
		tenant.Webhooks
		tenant.Events
		tenant.Secrets
	})
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, name := range []tenant.SecretName{tenant.SecretNaming, tenant.SecretDate} {
		_, err := st.KeepTenantSecret(r.ctx, name, seal(master.SealedTenantSecret, string(name)), now)
		ok("a tenant's secret", err)
	}
	_, err := st.CreateSender(r.ctx, tenant.Sender{Name: "web", Type: tenant.SenderSTOW, STOW: tenant.STOWSender{URL: "https://pacs.example/dicom-web",
		Authentication: tenant.StowAuthBearer, SealedCredential: seal(master.SealedSenderCredential, "web")}}, now, r.audit(), nil)
	ok("a sender", err)
	_, err = st.CreateReceiver(r.ctx, tenant.Receiver{Name: "pulled", Type: tenant.ReceiverJob, Storage: "main", Enabled: true,
		QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}, now, r.audit(), nil)
	ok("a receiver of jobs", err)
	_, err = st.AddNode(r.ctx, tenant.Node{Name: "cloud", Type: tenant.NodeDICOMweb, Receiver: "pulled", AllowIdentified: true,
		Web: tenant.WebNode{URL: "https://dicom.example/dicom-web", Authentication: tenant.StowAuthBearer,
			SealedCredential: seal(master.SealedNodeCredential, "cloud")}}, now, r.audit(), nil)
	ok("a node", err)
	_, err = st.QueueRetrieve(r.ctx, tenant.RetrieveQueue{ID: "job-1", Node: "cloud", Receiver: "pulled", Method: tenant.NodeWADO, Reason: "a test",
		KeyID: "k-op", Selection: seal(master.SealedRetrieveSelection, "job-1"), Expected: []int64{1}, StudyKeys: []string{strings.Repeat("a", 64)}, Now: now},
		r.audit(), nil)
	ok("a retrieve", err)
	cursor, err := st.EventCursor(r.ctx)
	ok("the tenant's cursor", err)
	_, err = st.AddWebhook(r.ctx, tenant.NewWebhook{Name: "fhir", URL: "https://fhir.example/base", Format: tenant.WebhookFormatFHIRImagingStudy,
		Mode: tenant.WebhookModeFHIRServer, SealedCredential: seal(master.SealedWebhookCredential, "fhir"), Cursor: cursor,
		Sealed: seal(master.SealedWebhookSecret, "fhir", "1"), Now: now}, r.audit(), nil)
	ok("a webhook", err)
	_, err = st.StartCommitment(r.ctx, tenant.CommitmentStart{ID: "c1", Receiver: "dimse", TransactionKey: strings.Repeat("c", 64), CallingAE: "MODALITY",
		Address: "192.0.2.7:4100", Instances: []string{"2.25.1"}, Request: seal(master.SealedCommitmentRequest, "dimse", "c1"), Now: now,
		Deadline: now.Add(time.Hour)}, r.audit())
	ok("a commitment request", err)
	_, err = st.CreateWorklistStep(r.ctx, tenant.WorklistStep{ID: "st1", Status: tenant.WorklistScheduled, Modality: "MR", StartDate: "20261201",
		StartTime: "093000", JoinKey: strings.Repeat("1", 64), JoinKeyAsReceived: strings.Repeat("2", 64), Sealed: seal(master.SealedWorklistStep, "st1"),
		Created: now, RemoveAt: now.Add(time.Hour)}, r.audit(), nil)
	ok("a worklist step", err)
}

// openedValues returns what every sealed value of st opens to with keys, by
// its place and row: an empty text for one that does not open.
func openedValues(ctx context.Context, t testing.TB, st any, keys *secret.Keys) (map[string]string, map[master.SealedKind]bool) {
	t.Helper()
	out, kinds := map[string]string{}, map[master.SealedKind]bool{}
	if err := st.(master.SealedStore).SealedValues(ctx, func(v master.SealedValue) error {
		under, err := sealedplace.Context(tenantID, v.Kind, v.Row)
		if err != nil {
			return err
		}
		plain, _ := keys.Open(under, v.Sealed)
		out[sealedplace.Name(v.Kind, v.Row)] = string(plain)
		kinds[v.Kind] = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out, kinds
}

// config is an import of path into tg, on the rig's kind of database.
func (tg *target) config(r *rig, path string, key []byte) ImportConfig {
	r.t.Helper()
	cfg := ImportConfig{File: path, TransferKey: key, Keys: tg.keys, Installation: tg.id, Master: tg.m, DataDir: tg.dataDir,
		RebuildTimeout: time.Minute, SourceAuditKey: auditKeyOf(r.t, r.keys, r.id)}
	if r.postgres {
		cfg.Driver = master.PostgresDriver
		cfg.Address, _ = testkit.PostgresSchema(r.t)
		cfg.Scratch, _ = testkit.PostgresScratch(r.t)
	}
	return cfg
}

// importOn is importInto on the rig's kind of database.
func (tg *target) importOn(r *rig, path string, key []byte) error {
	_, err := ImportTenant(r.ctx, tg.config(r, path, key))
	return err
}

// TestImportCarriesEverySealedValue guards a hand-off against a place of
// sealed values left behind: a tenant holding one of every kind is exported
// and imported into an installation with another key file, and each opens
// there to what it was. A value carried as it was would open nowhere, seen
// only when it is first used.
func TestImportCarriesEverySealedValue(t *testing.T) {
	for _, postgres := range []bool{false, true} {
		t.Run(map[bool]string{false: "sqlite", true: "postgres"}[postgres], func(t *testing.T) {
			r := newRig(t, postgres)
			r.sealEveryKind()
			want, kinds := openedValues(r.ctx, t, r.st, r.keys)
			for _, c := range sqlkit.TenantSealed {
				if !kinds[c.Kind] && c.Kind != master.SealedStorageSecret {
					t.Errorf("the tenant holds no value of the kind %s: add one, so the hand-off is seen to carry it", c.Kind)
				}
			}
			path, _, key := r.export()
			tg := newTarget(t, r)
			if err := tg.importOn(r, path, key); err != nil {
				t.Fatal(err)
			}
			row, err := tg.m.Tenant(r.ctx, tenantID)
			if err != nil {
				t.Fatal(err)
			}
			st, err := OpenTenant(r.ctx, tg.keys, tg.dataDir, row)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = st.Close() }()
			got, _ := openedValues(r.ctx, t, st, tg.keys)
			if len(got) != len(want) {
				t.Errorf("%d sealed values came over, want %d", len(got), len(want))
			}
			for name, plain := range want {
				if plain == "" || got[name] != plain {
					t.Errorf("%s does not open on the importing installation", name)
				}
			}
		})
	}
}

// TestResealerTakesEverySealedColumn guards the hand-off's places against the
// list of them, with no database: a value in each column of the list, an S3
// storage's secret among them, leaves the resealer opening under the other
// key file and no longer under its own, an empty one stays as it is, and a
// table whose row cannot be named fails rather than passing its value on.
func TestResealerTakesEverySealedColumn(t *testing.T) {
	_, from, err := secret.NewTransferKey()
	if err != nil {
		t.Fatal(err)
	}
	_, to, err := secret.NewTransferKey()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range sqlkit.TenantSealed {
		table := snapshot.Table{Name: c.Table}
		var values []any
		var row []string
		for _, name := range c.Row {
			table.Columns = append(table.Columns, snapshot.Column{Name: name})
			if name == c.Number {
				values, row = append(values, int64(3)), append(row, "3")
			} else {
				values, row = append(values, "one"), append(row, "one")
			}
		}
		table.Columns = append(table.Columns, snapshot.Column{Name: c.Column})
		under, err := sealedplace.Context(tenantID, c.Kind, row)
		if err != nil {
			t.Fatal(err)
		}
		sealed, err := from.Seal(under, []byte("plain"))
		if err != nil {
			t.Fatal(err)
		}
		values = append(values, sealed)
		r := &resealer{tenantID: tenantID, from: from, to: to}
		r.begin(table)
		if _, err := r.row(values); err != nil {
			t.Fatalf("%s.%s: %v", c.Table, c.Column, err)
		}
		got, _ := values[len(values)-1].([]byte)
		if plain, err := to.Open(under, got); err != nil || string(plain) != "plain" {
			t.Errorf("%s.%s does not open under the other key file (%v)", c.Table, c.Column, err)
		}
		values[len(values)-1] = nil
		if _, err := r.row(values); err != nil || values[len(values)-1] != nil {
			t.Errorf("%s.%s: a row with no value became %v (%v)", c.Table, c.Column, values[len(values)-1], err)
		}
		r.begin(snapshot.Table{Name: c.Table, Columns: table.Columns[len(table.Columns)-1:]})
		if _, err := r.row([]any{sealed}); err == nil {
			t.Errorf("%s.%s: a value whose row has no name was passed on", c.Table, c.Column)
		}
	}
}

// leavingDB reads a tenant's database into an export that leaves the values
// of some kinds as they are, under the exporting installation's key.
type leavingDB struct {
	snapshot.Database
	leave func(master.SealedKind) bool
}

// Snapshot implements snapshot.Database.
func (d leavingDB) Snapshot(ctx context.Context, sink snapshot.Sink) (snapshot.Point, error) {
	return d.Database.Snapshot(ctx, leavingSink{sink.(resealSink), d.leave})
}

type leavingSink struct {
	resealSink
	leave func(master.SealedKind) bool
}

// Table implements snapshot.Sink.
func (s leavingSink) Table(t snapshot.Table) error {
	err := s.resealSink.Table(t)
	var carried []sealedAt
	for _, at := range s.r.sealed {
		if !s.leave(at.kind) {
			carried = append(carried, at)
		}
	}
	s.r.sealed = carried
	return err
}

// earlierExport exports the rig's tenant as an earlier version did and
// returns the file's path and its transfer key.
func (r *rig) earlierExport(wrap func(snapshot.Database) snapshot.Database) (string, []byte) {
	r.t.Helper()
	path := filepath.Join(r.t.TempDir(), "earlier.export")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- the test's own directory.
	if err != nil {
		r.t.Fatal(err)
	}
	typ := master.SQLiteDriver
	if r.postgres {
		typ = master.PostgresDriver
	}
	_, key, err := ExportTenant(r.ctx, ExportConfig{Installation: r.id, Keys: r.keys, Tenant: "lab", TenantID: tenantID, Driver: typ,
		DB: wrap(r.st.(snapshot.Database)), Store: r.st, Owners: r.ownerCheck(), Out: f})
	if err != nil {
		r.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		r.t.Fatal(err)
	}
	return path, key
}

// earlier is how versions before this one read a tenant into an export.
// Those sealed again three tables' values only.
func earlier(db snapshot.Database) snapshot.Database {
	return leavingDB{db, func(k master.SealedKind) bool {
		return k != master.SealedTenantSecret && k != master.SealedStorageSecret && k != master.SealedSenderCredential
	}}
}

// nothingImported fails when a refused import left the tenant or its
// database.
func (tg *target) nothingImported(r *rig) {
	r.t.Helper()
	if _, err := tg.m.Tenant(r.ctx, tenantID); fault.KindOf(err) != fault.NotFound {
		r.t.Errorf("the tenant was registered (%v)", err)
	}
	if left, err := filepath.Glob(filepath.Join(tg.dataDir, driver.TenantsDir, "*")); err != nil || len(left) != 0 {
		r.t.Errorf("a refused import left %v (%v)", left, err)
	}
}

// TestImportRefusesValuesAnEarlierExportLeft guards an export made by a
// version that carried some sealed values as they were: the import names each
// by its place and says what to do, the flag that leaves them out among it,
// and writes nothing, rather than storing what nothing here opens.
func TestImportRefusesValuesAnEarlierExportLeft(t *testing.T) {
	r := newRig(t, false)
	r.sealEveryKind()
	path, key := r.earlierExport(earlier)
	tg := newTarget(t, r)
	err := tg.importOn(r, path, key)
	if fault.KindOf(err) != fault.Precondition {
		t.Fatalf("importing it: %v, want it refused", err)
	}
	for _, want := range []string{"tenant import: the export holds 6 sealed value(s)", "webhook credential fhir", "webhook secret fhir 1", "node credential cloud",
		"retrieve selection job-1", "commitment request dimse c1", "worklist step st1", "nopacs tenant reclaim lab", "--drop-unopened-values"} {
		if !strings.Contains(fault.Message(err), want) {
			t.Errorf("the refusal does not say %q: %s", want, fault.Message(err))
		}
	}
	tg.nothingImported(r)
}
