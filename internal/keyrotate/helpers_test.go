// SPDX-License-Identifier: Apache-2.0

package keyrotate

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/driver"
	"github.com/amrshadid/nopacs/internal/installation"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/randid"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/secret"
	"github.com/amrshadid/nopacs/internal/snapshot"
	"github.com/amrshadid/nopacs/internal/tenant"
	"github.com/amrshadid/nopacs/internal/testkit"
)

// marker starts every secret the tests seal, so a message, an audit entry
// or a report that holds one is found by it.
const marker = "PLAIN-"

// instant is when the tests' rows are made.
var instant = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

// addressFile holds the master's address in the rig's directory, so a
// process started on it opens the same one.
const addressFile = "master-address"

// tenantStore is what the tests use of a tenant's database.
type tenantStore interface {
	tenant.Store
	tenant.Pipeline
	tenant.Secrets
	tenant.Webhooks
	tenant.Events
}

// rig is an installation with one value of every kind in its master and in
// each of its tenants.
type rig struct {
	t   testing.TB
	ctx context.Context
	cfg Config
	// tenants are the tenants' rows as they were made, by name.
	tenants map[string]master.Tenant
}

// backends runs fn on SQLite, and on Postgres where there is one.
func backends(t *testing.T, fn func(t *testing.T, postgres bool)) {
	t.Run("sqlite", func(t *testing.T) { fn(t, false) })
	t.Run("postgres", func(t *testing.T) { fn(t, true) })
}

// newRig makes an installation in a directory of the test's own with the
// tenants named, every kind of value sealed in each of its databases.
func newRig(t testing.TB, postgres bool, names ...string) *rig {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "data")
	if err := installation.EnsurePrivateDir(dir); err != nil {
		t.Fatal(err)
	}
	if err := installation.EnsurePrivateDir(filepath.Join(dir, driver.TenantsDir)); err != nil {
		t.Fatal(err)
	}
	address := driver.SQLiteScheme + filepath.Join(dir, "master.db")
	if postgres {
		var ok bool
		if address, ok = testkit.PostgresSchema(t); !ok {
			t.Skip("no Postgres to rotate a key on")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, addressFile), []byte(address), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := secret.CreateKeyFile(filepath.Join(dir, "key")); err != nil {
		t.Fatal(err)
	}
	if err := installation.WriteInstallationID(dir, randid.ID()); err != nil {
		t.Fatal(err)
	}
	r := openRig(t, dir)
	r.ok("migrating the master", r.cfg.Master.Migrate(r.ctx))
	keys := r.keys()
	check, err := installation.SealKeyCheck(keys, r.cfg.InstallationID)
	r.ok("sealing the key check", err)
	r.ok("keeping the key check", r.cfg.Master.SetSetting(r.ctx, installation.KeyCheckSetting, check, r.audit(), master.Server()))
	feed := r.cfg.Master.(tenant.InstallationFeed)
	cursor, err := feed.EventCursor(r.ctx)
	r.ok("the installation's cursor", err)
	_, err = feed.AddInstallationWebhook(r.ctx, tenant.NewWebhook{Name: "ops", URL: "https://hooks.example/ops", Cursor: cursor,
		Sealed: r.webhookSecret(keys, "", "ops", 1), Now: instant}, r.audit(), master.LocalOperator())
	r.ok("the installation's webhook", err)
	sealed, err := place.SealBackupSecret(keys, marker+"backup")
	r.ok("sealing the backup bucket's secret", err)
	r.ok("the backup bucket", r.cfg.Master.SetBackupBucket(r.ctx, master.BackupBucket{Endpoint: "https://s3.example", Region: "eu-central-1", Bucket: "backups",
		AccessKeyID: "AKIDEXAMPLE", SealedSecret: sealed, Updated: instant}, r.audit(), master.LocalOperator()))
	for i, name := range names {
		row := master.Tenant{ID: fmt.Sprintf("T%013d", i+1), Name: name, Driver: master.SQLiteDriver, State: master.StateReady, Created: instant}
		plain := ""
		if postgres {
			row.Driver = master.PostgresDriver
			plain, _ = testkit.PostgresSchema(t)
		}
		row.SealedAddress, err = keys.Seal(registry.AddressContext(row.ID), []byte(plain))
		r.ok("sealing an address", err)
		r.ok("making a tenant", r.cfg.Master.CreateTenant(r.ctx, row, r.audit(), master.Server()))
		r.tenants[name] = row
		r.fill(keys, row)
	}
	return r
}

// openRig opens the installation in dir.
func openRig(t testing.TB, dir string) *rig {
	t.Helper()
	r := &rig{t: t, ctx: context.Background(), tenants: map[string]master.Tenant{}}
	address, err := os.ReadFile(filepath.Join(dir, addressFile)) //nolint:gosec // G304: the test's own directory.
	r.ok("the master's address", err)
	id, err := installation.ReadInstallationID(dir)
	r.ok("the installation's id", err)
	m, err := driver.OpenMaster(r.ctx, string(address))
	r.ok("opening the master", err)
	t.Cleanup(func() { _ = m.Close() })
	r.cfg = Config{DataDir: dir, KeyFile: filepath.Join(dir, "key"), InstallationID: id, Master: m}
	return r
}

// snapshotOf is the master as a backup reads it.
func snapshotOf(m master.Store) snapshot.Database { return m.(snapshot.Database) }

// ok fails the test when a step of it failed.
func (r *rig) ok(what string, err error) {
	r.t.Helper()
	if err != nil {
		r.t.Fatalf("%s: %v", what, err)
	}
}

// keys loads the key file as it is now.
func (r *rig) keys() *secret.Keys {
	r.t.Helper()
	keys, err := secret.LoadKeyFile(r.cfg.KeyFile)
	r.ok("loading the key file", err)
	return keys
}

// audit returns an audit entry of the test's.
func (r *rig) audit() master.AuditEntry {
	return master.AuditEntry{ID: randid.ID(), Time: time.Now().UTC(), LocalUser: "tester", Method: "Test", Outcome: master.OutcomeDone}
}

// webhookBytes is the plaintext of a webhook's secret.
func webhookBytes(webhook string, version int) []byte {
	return []byte((marker + fmt.Sprintf("hook-%s-%d-", webhook, version) + strings.Repeat("w", 32))[:32])
}

// webhookSecret seals version of a webhook's secret for its row.
func (r *rig) webhookSecret(keys *secret.Keys, tenantID, webhook string, version int) []byte {
	r.t.Helper()
	s, err := secret.WebhookSecretFromBytes(webhookBytes(webhook, version))
	r.ok("a webhook's secret", err)
	sealed, err := place.SealWebhookSecret(keys, tenantID, webhook, version, s)
	r.ok("sealing a webhook's secret", err)
	return sealed
}

// withStore opens the tenant's database, by its row in the master now.
func (r *rig) withStore(keys *secret.Keys, id string, fn func(st tenantStore)) {
	r.t.Helper()
	row, err := r.cfg.Master.Tenant(r.ctx, id)
	r.ok("reading the tenant's row", err)
	st, err := backup.OpenTenant(r.ctx, keys, r.cfg.DataDir, row)
	r.ok("opening the tenant", err)
	defer func() { _ = st.Close() }()
	fn(st.(tenantStore))
}

// fill migrates the tenant's database and seals one value of every kind a
// tenant holds in it, through its port.
func (r *rig) fill(keys *secret.Keys, row master.Tenant) {
	r.t.Helper()
	r.withStore(keys, row.ID, func(st tenantStore) {
		r.ok("migrating the tenant", st.Migrate(r.ctx))
		id := row.ID
		for _, name := range []tenant.SecretName{tenant.SecretNaming, tenant.SecretUID, tenant.SecretDate} {
			sealed, err := keys.Seal(registry.SecretContext(id, name), []byte(marker+string(name)))
			r.ok("sealing a tenant's secret", err)
			_, err = st.KeepTenantSecret(r.ctx, name, sealed, instant)
			r.ok("keeping a tenant's secret", err)
		}
		sealed, err := place.SealSecret(keys, id, "bucket", marker+"s3")
		r.ok("sealing a storage's secret", err)
		_, err = st.CreateStorage(r.ctx, tenant.Storage{Name: "bucket", Type: tenant.StorageS3, Tier: tenant.TierOnline, S3: tenant.S3Storage{
			Endpoint: "https://s3.example.org", Region: "us-east-1", Bucket: "lab-archive", Prefix: "x/", PathStyle: true,
			AccessKeyID: "AKIDEXAMPLE", SealedSecret: sealed}}, instant, r.audit(), nil)
		r.ok("making a storage", err)
		sealed, err = place.SealCredential(keys, id, "web", marker+"sender")
		r.ok("sealing a sender's credential", err)
		_, err = st.CreateSender(r.ctx, tenant.Sender{Name: "web", Type: tenant.SenderSTOW, STOW: tenant.STOWSender{
			URL: "https://pacs.example/dicom-web", Authentication: tenant.StowAuthBearer, SealedCredential: sealed}}, instant, r.audit(), nil)
		r.ok("making a sender", err)
		_, err = st.CreateReceiver(r.ctx, tenant.Receiver{Name: "scanner", Type: tenant.ReceiverDIMSE, Storage: "bucket", Enabled: true,
			DIMSE:       tenant.DIMSEReceiver{Port: 11199, AETitle: "ARCHIVE", Commitment: &tenant.Commitment{Wait: 5 * time.Second}},
			QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}, instant, r.audit(), nil)
		r.ok("making a receiver", err)
		_, err = st.CreateReceiver(r.ctx, tenant.Receiver{Name: "pulled", Type: tenant.ReceiverJob, Storage: "bucket", Enabled: true,
			QuietPeriod: tenant.DefaultQuietPeriod, MaxOpenTime: tenant.DefaultMaxOpenTime, MaxFileBytes: tenant.DefaultMaxFileBytes}, instant, r.audit(), nil)
		r.ok("making a receiver of jobs", err)
		sealed, err = place.SealNodeCredential(keys, id, "cloud", marker+"node")
		r.ok("sealing a node's credential", err)
		_, err = st.AddNode(r.ctx, tenant.Node{Name: "cloud", Type: tenant.NodeDICOMweb, Receiver: "pulled", AllowIdentified: true,
			Web: tenant.WebNode{URL: "https://dicom.example/dicom-web", Authentication: tenant.StowAuthBearer, SealedCredential: sealed}}, instant, r.audit(), nil)
		r.ok("making a node", err)
		sealed, err = place.SealRetrieveSelection(keys, id, "job-1", []string{marker + "study"})
		r.ok("sealing a selection", err)
		_, err = st.QueueRetrieve(r.ctx, tenant.RetrieveQueue{ID: "job-1", Node: "cloud", Receiver: "pulled", Method: tenant.NodeWADO,
			Reason: "a test", KeyID: "k-op", Selection: sealed, Expected: []int64{1}, StudyKeys: []string{strings.Repeat("a", 64)}, Now: instant}, r.audit(), nil)
		r.ok("queueing a retrieve", err)
		cursor, err := st.EventCursor(r.ctx)
		r.ok("the tenant's cursor", err)
		sealed, err = place.SealWebhookCredential(keys, id, "fhir", marker+"fhir")
		r.ok("sealing a webhook's credential", err)
		_, err = st.AddWebhook(r.ctx, tenant.NewWebhook{Name: "fhir", URL: "https://fhir.example/base", Format: tenant.WebhookFormatFHIRImagingStudy,
			Mode: tenant.WebhookModeFHIRServer, SealedCredential: sealed, Cursor: cursor, Sealed: r.webhookSecret(keys, id, "fhir", 1), Now: instant}, r.audit(), nil)
		r.ok("making a webhook", err)
		sealed, err = place.SealCommitmentRequest(keys, id, "scanner", "c1", []byte(marker+"commitment"))
		r.ok("sealing a commitment request", err)
		_, err = st.StartCommitment(r.ctx, tenant.CommitmentStart{ID: "c1", Receiver: "scanner", TransactionKey: strings.Repeat("c", 64),
			CallingAE: "MODALITY", Address: "192.0.2.7:4100", Instances: []string{"2.25.1"}, Request: sealed, Now: instant, Deadline: instant.Add(time.Hour)}, r.audit())
		r.ok("starting a commitment", err)
		r.addSteps(keys, st, id, 0, 2)
	})
}

// addSteps adds n worklist steps, from the first number given.
func (r *rig) addSteps(keys *secret.Keys, st tenantStore, id string, first, n int) {
	r.t.Helper()
	for i := first; i < first+n; i++ {
		step := fmt.Sprintf("st%05d", i)
		sealed, err := place.SealWorklistStep(keys, id, step, []byte(marker+step))
		r.ok("sealing a worklist step", err)
		_, err = st.CreateWorklistStep(r.ctx, tenant.WorklistStep{ID: step, Status: tenant.WorklistScheduled, Modality: "MR",
			StartDate: "20261201", StartTime: "093000", JoinKey: fmt.Sprintf("%064x", i), JoinKeyAsReceived: fmt.Sprintf("%064x", i+1<<20), Sealed: sealed,
			Created: instant, RemoveAt: instant.Add(time.Hour)}, r.audit(), nil)
		r.ok("making a worklist step", err)
	}
}

// opensAll reads every kind of value of the installation through the ports
// with the key file as it is now, as the server's parts read them, and
// fails unless each is what was sealed. A tenant in skip is left out.
func (r *rig) opensAll(skip ...string) {
	r.t.Helper()
	keys := r.keys()
	check, err := r.cfg.Master.Setting(r.ctx, installation.KeyCheckSetting)
	r.ok("reading the key check", err)
	r.ok("the key check", installation.CheckKeyFile(keys, r.cfg.InstallationID, check))
	same := func(what string, got []byte, err error, want string) {
		r.t.Helper()
		if err != nil || string(got) != want {
			r.t.Errorf("%s does not open as it was sealed (%v)", what, err)
		}
	}
	hook := func(hooks interface {
		WebhookSecrets(context.Context, string, time.Time) ([]tenant.WebhookSecret, error)
	}, id, name string) {
		r.t.Helper()
		list, err := hooks.WebhookSecrets(r.ctx, name, instant)
		if err != nil || len(list) != 1 {
			r.t.Fatalf("webhook %s: %d secrets, %v", name, len(list), err)
		}
		s, err := place.OpenWebhookSecret(keys, id, name, list[0].Version, list[0].Sealed)
		same("webhook "+name+"'s secret", s.Bytes(), err, string(webhookBytes(name, 1)))
	}
	hook(r.cfg.Master.(tenant.InstallationFeed), "", "ops")
	sealed, err := place.BackupOwner(r.cfg.Master).Secrets.StorageSecret(r.ctx, master.BackupBucketName)
	r.ok("reading the backup bucket's secret", err)
	plain, err := keys.Open(place.SecretContext("", master.BackupBucketName), sealed)
	same("the backup bucket's secret", plain, err, marker+"backup")
	for name, row := range r.tenants {
		if len(skip) > 0 && skip[0] == name {
			continue
		}
		id := row.ID
		r.withStore(keys, id, func(st tenantStore) {
			for _, n := range []tenant.SecretName{tenant.SecretNaming, tenant.SecretUID, tenant.SecretDate} {
				sealed, err := st.TenantSecret(r.ctx, n)
				r.ok("reading a tenant's secret", err)
				plain, err := keys.Open(registry.SecretContext(id, n), sealed)
				same("secret "+string(n), plain, err, marker+string(n))
			}
			for _, v := range []struct {
				name, context, want string
				read                func() ([]byte, error)
			}{
				{"the storage's secret", place.SecretContext(id, "bucket"), marker + "s3", func() ([]byte, error) { return st.StorageSecret(r.ctx, "bucket") }},
				{"the sender's credential", place.CredentialContext(id, "web"), marker + "sender", func() ([]byte, error) { return st.SenderCredential(r.ctx, "web") }},
				{"the node's credential", place.NodeCredentialContext(id, "cloud"), marker + "node", func() ([]byte, error) { return st.NodeCredential(r.ctx, "cloud") }},
			} {
				sealed, err := v.read()
				r.ok("reading "+v.name, err)
				plain, err := keys.Open(v.context, sealed)
				same(v.name, plain, err, v.want)
			}
			sealed, err := st.RetrieveSelection(r.ctx, "job-1")
			r.ok("reading the selection", err)
			studies, err := place.OpenRetrieveSelection(keys, id, "job-1", sealed)
			same("the selection", []byte(strings.Join(studies, ",")), err, marker+"study")
			w, err := st.Webhook(r.ctx, "fhir")
			r.ok("reading the webhook", err)
			credential, err := place.OpenWebhookCredential(keys, id, "fhir", w.SealedCredential)
			same("the webhook's credential", []byte(credential), err, marker+"fhir")
			hook(st, id, "fhir")
			step, err := st.WorklistStep(r.ctx, "st00001")
			r.ok("reading the step", err)
			plain, err := place.OpenWorklistStep(keys, id, "st00001", step.Sealed)
			same("the worklist step", plain, err, marker+"st00001")
			commitment := r.value(st, master.SealedCommitmentRequest)
			plain, err = place.OpenCommitmentRequest(keys, id, commitment.Row[0], commitment.Row[1], commitment.Sealed)
			same("the commitment request", plain, err, marker+"commitment")
		})
	}
}

// value returns the one value of the kind st holds.
func (r *rig) value(st any, kind master.SealedKind) master.SealedValue {
	r.t.Helper()
	var found []master.SealedValue
	r.ok("reading the sealed values", st.(master.SealedStore).SealedValues(r.ctx, func(v master.SealedValue) error {
		if v.Kind == kind {
			found = append(found, v)
		}
		return nil
	}))
	if len(found) != 1 {
		r.t.Fatalf("%d values of the kind %s, want 1", len(found), kind)
	}
	return found[0]
}

// snapshot returns every sealed value of the installation as stored, by its
// database, kind and row, with the key check and the key file, so a test
// sees that a refusal changed nothing.
func (r *rig) snapshot() map[string]string {
	r.t.Helper()
	keys, out := r.keys(), map[string]string{}
	collect := func(name string, st any) {
		r.ok("reading the sealed values", st.(master.SealedStore).SealedValues(r.ctx, func(v master.SealedValue) error {
			out[name+"/"+string(v.Kind)+"/"+strings.Join(v.Row, "/")] = base64.StdEncoding.EncodeToString(v.Sealed)
			return nil
		}))
	}
	collect("", r.cfg.Master)
	for name, row := range r.tenants {
		r.withStore(keys, row.ID, func(st tenantStore) { collect(name, st) })
	}
	var err error
	out["key-check"], err = r.cfg.Master.Setting(r.ctx, installation.KeyCheckSetting)
	r.ok("reading the key check", err)
	b, err := os.ReadFile(r.cfg.KeyFile)
	r.ok("reading the key file", err)
	out["key-file"] = string(b)
	return out
}

// entries returns the rotation's entries of a log, oldest first.
func (r *rig) entries(st interface {
	ListAudit(context.Context, master.AuditFilter, master.Page) ([]master.AuditEntry, string, error)
}) []master.AuditEntry {
	r.t.Helper()
	list, _, err := st.ListAudit(r.ctx, master.AuditFilter{Method: Method}, master.Page{Limit: 1000})
	r.ok("reading the audit log", err)
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list
}

// noSecret fails when text holds a plaintext of the tests or a key of the
// key file.
func (r *rig) noSecret(what, text string) {
	r.t.Helper()
	if strings.Contains(text, marker) {
		r.t.Errorf("%s holds a secret", what)
	}
	b, err := os.ReadFile(r.cfg.KeyFile)
	r.ok("reading the key file", err)
	for _, field := range bytes.Fields(b) {
		if len(field) > 20 && strings.Contains(text, string(field)) {
			r.t.Errorf("%s holds a key of the key file", what)
		}
	}
}
