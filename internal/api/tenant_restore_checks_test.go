// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/backup"
	"github.com/amrshadid/nopacs/internal/core/settings"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/place"
	"github.com/amrshadid/nopacs/internal/registry"
	"github.com/amrshadid/nopacs/internal/settingvalue"
)

// copyTenantFile copies a removed SQLite tenant's file, with its -wal and
// -shm files, from one path to another, removing a -wal or -shm at the
// destination that the source does not have.
func copyTenantFile(t *testing.T, from, to string) {
	t.Helper()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		in, err := os.Open(from + suffix)
		if os.IsNotExist(err) && suffix != "" {
			_ = os.Remove(to + suffix)
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		out, err := os.Create(to + suffix)
		if err != nil {
			t.Fatal(err)
		}
		_, err = io.Copy(out, in)
		_ = in.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// restoreFixture is a fixture with tenant lab2 made, and helpers to set
// its retention, read it back and remove the tenant.
type restoreFixture struct {
	*fixture
	file string
}

// newRestoreFixture returns a restoreFixture.
func newRestoreFixture(t *testing.T) restoreFixture {
	f := newFixture(t)
	f.tenant("lab2")
	return restoreFixture{fixture: f, file: filepath.Join(f.data, "tenants", "lab2.db")}
}

// set sets lab2's retention to v.
func (f restoreFixture) set(t *testing.T, v string) {
	t.Helper()
	if o := call(f.as(local).settings.SetSetting, &v1.SetSettingRequest{Setting: &v1.Setting{Name: testRetention, Scope: tenantScope("lab2"), Value: v}}); o.err != nil {
		t.Fatal(o.err)
	}
}

// retention reads lab2's retention back.
func (f restoreFixture) retention(t *testing.T) string {
	t.Helper()
	o := call(f.as(local).settings.GetSetting, &v1.GetSettingRequest{Name: testRetention, Scope: tenantScope("lab2")})
	if o.err != nil {
		t.Fatal(o.err)
	}
	return o.res.(*v1.GetSettingResponse).GetSetting().GetValue()
}

// remove removes lab2.
func (f restoreFixture) remove(t *testing.T) {
	t.Helper()
	if o := call(f.as(local).tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: "lab2", ConfirmName: "lab2"}); o.err != nil {
		t.Fatal(o.err)
	}
}

// restore restores lab2 with r's fields as the installation's admin.
func (f restoreFixture) restore(r *v1.RestoreTenantRequest) outcome {
	r.Name = "lab2"
	return restoreTenant(r)(f.as(f.instAdmin))
}

// TestRestoreRefusesAnOlderCopy guards the removal's record of where the
// tenant's own audit log stood: a copy of the tenant's database taken at an
// earlier removal holds the naming key a restore proves, yet taking it back
// would undo the change made since and the entries that recorded it. It is
// refused as an older copy, nothing is registered, and the database the
// last removal left is then taken back with the change.
func TestRestoreRefusesAnOlderCopy(t *testing.T) {
	f := newRestoreFixture(t)
	f.set(t, "40d")
	f.remove(t)
	copyTenantFile(t, f.file, f.file+".old")
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatal(o.err)
	}
	f.set(t, "90d")
	f.remove(t)
	copyTenantFile(t, f.file, f.file+".last")
	copyTenantFile(t, f.file+".old", f.file)

	o := f.restore(&v1.RestoreTenantRequest{ValidateOnly: true})
	if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "older copy") {
		t.Fatalf("the preview of an older copy: %v, want FAILED_PRECONDITION saying it is an older copy", o.err)
	}
	o = f.restore(&v1.RestoreTenantRequest{})
	if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "older copy") {
		t.Fatalf("the restore of an older copy: %v, want FAILED_PRECONDITION saying it is an older copy", o.err)
	}
	if _, err := f.master.TenantByName(ctx, "lab2"); err == nil {
		t.Fatal("an older copy was registered")
	}
	copyTenantFile(t, f.file+".last", f.file)
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatalf("the database the removal left: %v", o.err)
	}
	if got := f.retention(t); got != "90d" {
		t.Errorf("the restored retention is %q, want the change made before the removal, 90d", got)
	}
}

// TestRestoreKeepsTheAnchor guards the master's anchor of the tenant's
// log: the removal's entry keeps it with the log's newest entry and latest
// checkpoint, the removal removes the anchor, and the restore writes it
// again as it was.
func TestRestoreKeepsTheAnchor(t *testing.T) {
	f := newRestoreFixture(t)
	f.set(t, "40d")
	cp := f.seal("lab2")
	row, err := f.master.TenantByName(ctx, "lab2")
	if err != nil {
		t.Fatal(err)
	}
	anchor := master.AuditAnchor{Log: row.ID, To: cp.To, Digest: cp.Digest}
	if err := f.master.SetAuditAnchor(ctx, anchor); err != nil {
		t.Fatal(err)
	}
	f.remove(t)
	entries, _, err := f.master.ListAudit(ctx, master.AuditFilter{TenantName: "lab2", Method: "/nopacs.v1.TenantService/DeleteTenant"}, master.Page{Limit: 1})
	if err != nil || len(entries) != 1 {
		t.Fatalf("the removal's entry: %v %v", entries, err)
	}
	head, err := registry.LogHeadOf(row.ID, entries[0].Details)
	if err != nil || head.Entry == "" || head.Checkpoint.To != cp.To || head.Checkpoint.Digest != cp.Digest || head.Anchor != anchor {
		t.Fatalf("the removal kept %+v (%v), want its newest entry, the checkpoint at %d and the anchor", head, err, cp.To)
	}
	if held := anchorOf(t, f.master, row.ID); held != nil {
		t.Fatalf("the removal left the anchor %+v", held)
	}
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatal(o.err)
	}
	if held := anchorOf(t, f.master, row.ID); held == nil || *held != anchor {
		t.Errorf("the anchor after the restore is %+v, want %+v", held, anchor)
	}
}

// anchorOf returns the master's anchor of the log id, nil when it holds
// none.
func anchorOf(t *testing.T, m master.Store, id string) *master.AuditAnchor {
	t.Helper()
	anchors, err := m.(master.AuditSealReads).AuditAnchors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range anchors {
		if a.Log == id {
			return &a
		}
	}
	return nil
}

// TestRestoreAnOlderRemovalByID guards tenant_id: a name removed twice is
// taken back from its newest removal by default, and from the older one
// when tenant_id names it; an id no removal of the name recorded is not
// found, and one that is not an id is invalid.
func TestRestoreAnOlderRemovalByID(t *testing.T) {
	f := newRestoreFixture(t)
	first, err := f.master.TenantByName(ctx, "lab2")
	if err != nil {
		t.Fatal(err)
	}
	f.set(t, "40d")
	f.remove(t)
	moveTenantFile(t, f.file, f.file+".first")
	f.tenant("lab2")
	f.remove(t)
	moveTenantFile(t, f.file, f.file+".second")
	moveTenantFile(t, f.file+".first", f.file)

	if o := f.restore(&v1.RestoreTenantRequest{}); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "another tenant") {
		t.Errorf("the newest removal with the first tenant's database: %v, want FAILED_PRECONDITION naming another tenant", o.err)
	}
	if o := f.restore(&v1.RestoreTenantRequest{TenantId: "nosuchtenantid0000000000"}); connect.CodeOf(o.err) != connect.CodeNotFound {
		t.Errorf("an id no removal recorded: %v, want NOT_FOUND", o.err)
	}
	if o := f.restore(&v1.RestoreTenantRequest{TenantId: "not an id"}); connect.CodeOf(o.err) != connect.CodeInvalidArgument || !strings.Contains(o.message(), "tenant_id") {
		t.Errorf("a tenant_id that is not an id: %v, want INVALID_ARGUMENT naming tenant_id", o.err)
	}
	o := f.restore(&v1.RestoreTenantRequest{TenantId: first.ID})
	if o.err != nil {
		t.Fatalf("the older removal by its id: %v", o.err)
	}
	if got := o.res.(*v1.RestoreTenantResponse).GetFound().GetTenantId(); got != first.ID {
		t.Errorf("found the id %s, want %s", got, first.ID)
	}
	if got := f.retention(t); got != "40d" {
		t.Errorf("the first tenant's retention is %q, want 40d", got)
	}
}

// TestRestoreChecksEachStorage guards what the owner check's survey does to
// a restore: the preview lists every storage with whether it answers, its
// generation and its problem; a storage that does not answer stops the
// restore as UNAVAILABLE and one whose owner record names another
// installation as FAILED_PRECONDITION, both before any owner record is
// taken further; with no problem the records are taken further, then the
// tenant is registered.
func TestRestoreChecksEachStorage(t *testing.T) {
	f := newRestoreFixture(t)
	f.remove(t)
	setSurvey := func(s ...backup.StorageSurvey) {
		f.handoffs.mu.Lock()
		f.handoffs.survey = s
		f.handoffs.mu.Unlock()
	}
	reclaimed := func() []string {
		f.handoffs.mu.Lock()
		defer f.handoffs.mu.Unlock()
		return append([]string(nil), f.handoffs.reclaimed...)
	}
	main := backup.StorageSurvey{Storage: "main", Answers: true, Generation: 3}
	setSurvey(main, backup.StorageSurvey{Storage: "cold", Problem: "the storage cold does not answer"})
	o := f.restore(&v1.RestoreTenantRequest{ValidateOnly: true})
	if o.err != nil {
		t.Fatal(o.err)
	}
	got := o.res.(*v1.RestoreTenantResponse).GetFound().GetStorages()
	if len(got) != 2 || got[0].GetName() != "main" || !got[0].GetAnswers() || got[0].GetOwnerGeneration() != 3 || got[0].GetProblem() != "" ||
		got[1].GetName() != "cold" || got[1].GetAnswers() || got[1].GetProblem() == "" {
		t.Errorf("the preview's storages: %v", got)
	}
	if o := f.restore(&v1.RestoreTenantRequest{}); connect.CodeOf(o.err) != connect.CodeUnavailable || !strings.Contains(o.message(), "cold does not answer") {
		t.Errorf("a storage that does not answer: %v, want UNAVAILABLE naming it", o.err)
	}
	setSurvey(main, backup.StorageSurvey{Storage: "cold", Answers: true, Problem: "its owner record names the installation inst-B"})
	if o := f.restore(&v1.RestoreTenantRequest{}); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "inst-B") {
		t.Errorf("an owner record of another installation: %v, want FAILED_PRECONDITION naming it", o.err)
	}
	if r := reclaimed(); len(r) != 0 {
		t.Fatalf("a refused restore took the owner records further: %v", r)
	}
	setSurvey(main)
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatal(o.err)
	}
	if r := reclaimed(); len(r) != 1 || r[0] != "lab2" {
		t.Errorf("the restore took the owner records of %v further, want [lab2]", r)
	}
}

// TestRestoreRefusals guards three refusals of RestoreTenant: a masked key,
// however high its role, since bringing a tenant back is a person's
// decision; the idempotency key sent again with another address, refused
// IDEMPOTENCY_KEY_REUSED; and a database whose schema this binary does not
// know, refused before anything is written.
func TestRestoreRefusals(t *testing.T) {
	f := newRestoreFixture(t)
	f.remove(t)
	masked, _ := f.maskedKey(onInstallation(master.RoleAdmin))
	if o := restoreTenant(&v1.RestoreTenantRequest{Name: "lab2"})(f.as(masked)); connect.CodeOf(o.err) != connect.CodePermissionDenied {
		t.Errorf("a masked admin key: %v, want PERMISSION_DENIED", o.err)
	}

	// A schema this binary does not know: the baseline's checksum is not
	// this binary's.
	db := openSQLite(t, f.file)
	if _, err := db.Exec(`UPDATE schema_migrations SET checksum = x'00' WHERE version = 1`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if o := f.restore(&v1.RestoreTenantRequest{}); connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "schema") {
		t.Errorf("an unknown schema: %v, want FAILED_PRECONDITION naming the schema", o.err)
	}
	if _, err := f.master.TenantByName(ctx, "lab2"); err == nil {
		t.Fatal("a database of an unknown schema was registered")
	}
	f2 := newRestoreFixture(t)
	f2.remove(t)
	if o := f2.restore(&v1.RestoreTenantRequest{IdempotencyKey: "restore-1"}); o.err != nil {
		t.Fatal(o.err)
	}
	o := f2.restore(&v1.RestoreTenantRequest{IdempotencyKey: "restore-1", DatabaseAddress: "postgres://db.example.org/lab2?sslmode=require"})
	if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "IDEMPOTENCY_KEY_REUSED") {
		t.Errorf("the key again with another address: %v, want FAILED_PRECONDITION with IDEMPOTENCY_KEY_REUSED", o.err)
	}
}

// TestRestoreOneAtATime guards takeRestore: while a restore of a name is
// checking, another of the same name is refused as CONFLICT at once,
// rather than checking alongside it, and the first then goes on and
// restores the tenant.
func TestRestoreOneAtATime(t *testing.T) {
	f := newRestoreFixture(t)
	f.remove(t)
	entered, release := make(chan struct{}, 2), make(chan struct{})
	f.handoffs.mu.Lock()
	f.handoffs.surveyEntered, f.handoffs.surveyRelease = entered, release
	f.handoffs.mu.Unlock()
	var wg sync.WaitGroup
	var first outcome
	wg.Add(1)
	go func() {
		defer wg.Done()
		first = f.restore(&v1.RestoreTenantRequest{})
	}()
	<-entered
	// The second call has a deadline, so a restore that waits instead of
	// being refused ends the test rather than holding it.
	cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	secondDone := make(chan error, 1)
	go func() {
		_, err := f.as(f.instAdmin).tenants.RestoreTenant(cctx, &v1.RestoreTenantRequest{Name: "lab2"})
		secondDone <- err
	}()
	select {
	case err := <-secondDone:
		if connect.CodeOf(err) != connect.CodeAlreadyExists || !strings.Contains(err.Error(), "running already") {
			t.Errorf("a second restore while one runs: %v, want CONFLICT saying one runs", err)
		}
	case <-entered:
		t.Error("a second restore reached the storages' check while one runs")
	case <-cctx.Done():
		t.Error("a second restore while one runs was not refused: it waited")
	}
	close(release)
	wg.Wait()
	cancel()
	if first.err != nil && !t.Failed() {
		t.Errorf("the first restore: %v", first.err)
	}
}

// TestRestoreOwnerGenerationsFit guards the owner_generations detail of a
// restore's entry when the storages' names do not fit in one detail: it
// keeps whole storage=generation pairs and ends with "... N more", never
// cut inside a name.
func TestRestoreOwnerGenerationsFit(t *testing.T) {
	f := newPlaceFixture(t)
	f.handoffs.mu.Lock()
	f.handoffs.owners = &backup.OwnerCheck{Installation: testInstallation, Keys: f.keys,
		Opener: place.Opener{Values: settingvalue.Reader{Master: f.master}, Keys: f.keys, StaleUploadAge: -1}}
	f.handoffs.mu.Unlock()
	for i := range 5 {
		name := fmt.Sprintf("s%d", i) + strings.Repeat("a", 60)
		if o := createStorage("lab2", dirStorage(name, "fast", name))(f.as(local)); o.err != nil {
			t.Fatalf("storage %d: %v", i, o.err)
		}
	}
	if o := call(f.as(local).tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: "lab2", ConfirmName: "lab2"}); o.err != nil {
		t.Fatal(o.err)
	}
	if o := call(f.as(f.instAdmin).tenants.RestoreTenant, &v1.RestoreTenantRequest{Name: "lab2"}); o.err != nil {
		t.Fatal(o.err)
	}
	es, _, err := f.master.ListAudit(ctx, master.AuditFilter{Method: "/nopacs.v1.TenantService/RestoreTenant", Outcome: master.OutcomeDone}, master.Page{Limit: 1})
	if err != nil || len(es) != 1 {
		t.Fatalf("the restore's entry: %v %v", es, err)
	}
	got := es[0].Details["owner_generations"]
	if len(got) > master.MaxAuditDetailValueLength || !strings.HasSuffix(got, " more") || !strings.Contains(got, "...") {
		t.Fatalf("owner_generations is %q, want whole pairs then \"... N more\"", got)
	}
	parts := strings.Split(got, ",")
	for _, p := range parts[:len(parts)-1] {
		if name, gen, ok := strings.Cut(p, "="); !ok || len(name) != 62 || gen == "" {
			t.Errorf("a pair cut short: %q", p)
		}
	}
	if want := fmt.Sprintf("... %d more", 5-(len(parts)-1)); parts[len(parts)-1] != want {
		t.Errorf("the marker is %q, want %q", parts[len(parts)-1], want)
	}
}

// TestRestoreOfATenantRemovedByAnEarlierVersion guards a restore of a tenant
// whose database an earlier version left, before it kept the time of the
// record an owner write replaces: the preview reads the owner rows as they
// are and leaves the schema alone, and the restore upgrades it, takes the
// owner records further and registers the tenant.
func TestRestoreOfATenantRemovedByAnEarlierVersion(t *testing.T) {
	f := newPlaceFixture(t)
	f.handoffs.mu.Lock()
	f.handoffs.owners = &backup.OwnerCheck{Installation: testInstallation, Keys: f.keys,
		Opener: place.Opener{Values: settingvalue.Reader{Master: f.master}, Keys: f.keys, StaleUploadAge: -1}}
	f.handoffs.mu.Unlock()
	if o := createStorage("lab2", dirStorage("main", "fast", "main"))(f.as(local)); o.err != nil {
		t.Fatal(o.err)
	}
	if o := call(f.as(local).tenants.DeleteTenant, &v1.DeleteTenantRequest{Name: "lab2", ConfirmName: "lab2"}); o.err != nil {
		t.Fatal(o.err)
	}
	db := openSQLite(t, filepath.Join(f.data, "tenants", "lab2.db"))
	// What every migration from 16 on added is taken away, so the file is
	// one a version at schema 15 left: the prepared patients and studies, the
	// record of the instances ever corrected, the time a transfer began to wait,
	// the indexes of the rows archived as received, the columns of a
	// rejection caller's certificate, the order of the traces' writes (the
	// trigger first, which names its columns), the owner rows' previous and
	// tried columns, the datasets' tables, and a reception's counts of the
	// files joined to their archived study; the audit's index by tenant, which a
	// migration drops, is made again. A table left behind would meet
	// its own migration again at the upgrade, which no real file of that
	// version does.
	for _, q := range []string{`CREATE INDEX audit_by_tenant ON audit (tenant_name, at, id)`, `DROP TABLE search_owed`, `DROP TABLE hidden_search_owed`, `DROP TABLE discard_counts`, `DROP TABLE discard_places`, `DROP TABLE discard_traces`, `ALTER TABLE retrieve_studies DROP COLUMN dropped_before`, `ALTER TABLE retrieve_studies DROP COLUMN dropped`,
		`DROP TABLE node_pulls`, `DROP TABLE prepared_studies`, `DROP TABLE prepared_patients`,
		`DROP INDEX receptions_arriving_labels`, `DROP INDEX receptions_of_prepared_study`, `DROP INDEX receptions_of_prepared_patient`,
		`ALTER TABLE receptions DROP COLUMN prepared_patient_id`, `ALTER TABLE receptions DROP COLUMN prepared_study_id`,
		`DROP TABLE corrected_instances`, `ALTER TABLE transfer_jobs DROP COLUMN waiting_since`,
		`ALTER TABLE receptions DROP COLUMN files_joined`, `ALTER TABLE receptions DROP COLUMN uids_kept`,
		`DROP INDEX series_by_as_received`, `DROP INDEX studies_by_as_received`,
		`ALTER TABLE received_files DROP COLUMN caller_certificate`,
		`ALTER TABLE rejections DROP COLUMN caller_certificate`, `ALTER TABLE quarantine DROP COLUMN caller_certificate`,
		`DROP TRIGGER quarantine_decided_order`, `ALTER TABLE quarantine DROP COLUMN trace_order`,
		`ALTER TABLE quarantine DROP COLUMN decided_order`, `ALTER TABLE received_files DROP COLUMN trace_order`,
		`DROP TABLE trace_order_counter`,
		`ALTER TABLE storage_owners DROP COLUMN previous`, `ALTER TABLE storage_owners DROP COLUMN tried`,
		`DROP TABLE dataset_members`, `DROP TABLE datasets`,
		`DELETE FROM schema_migrations WHERE version >= 16`} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	o := call(f.as(f.instAdmin).tenants.RestoreTenant, &v1.RestoreTenantRequest{Name: "lab2", ValidateOnly: true})
	if o.err != nil {
		t.Fatalf("the preview: %v", o.err)
	}
	if found := o.res.(*v1.RestoreTenantResponse).GetFound(); found.GetSchemaVersion() != 15 || len(found.GetStorages()) != 1 || found.GetStorages()[0].GetProblem() != "" {
		t.Errorf("the preview answered %v, want schema 15 and one storage with no problem", found)
	}
	o = call(f.as(f.instAdmin).tenants.RestoreTenant, &v1.RestoreTenantRequest{Name: "lab2"})
	if o.err != nil {
		t.Fatalf("the restore: %v", o.err)
	}
	if v := o.res.(*v1.RestoreTenantResponse).GetFound().GetSchemaVersion(); v != 15 {
		t.Errorf("the restore found schema %d, want the 15 the preview left", v)
	}
}

// TestRestoreRefusesAnOlderCopyAfterAReception guards the removal's change
// mark: a DIMSE reception writes no audit entry, so a copy taken before it
// holds the same audit log as the database the removal left, and only the
// mark tells them apart. Restoring that copy would drop the reception; it
// is refused as an older copy, and the database the removal left is then
// taken back with the reception.
func TestRestoreRefusesAnOlderCopyAfterAReception(t *testing.T) {
	f := newRestoreFixture(t)
	root := filepath.Join(f.dir, "roots", "fast")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	f.setSetting(installation(), settings.StorageDirectoryRoots, "fast="+root)
	f.setSetting(tenantScope("lab2"), settings.ReceiverPorts, "11112")
	f.setSetting(tenantScope("lab2"), settings.ReceiverAllowAsReceived, "true")
	mustCall[*v1.CreateStorageResponse](t, "add main", createStorage("lab2", dirStorage("main", "fast", "mri"))(f.as(local)))
	mustCall[*v1.CreateReceiverResponse](t, "add scanner1", createReceiver("lab2", dimseReceiver("scanner1", "main", 11112))(f.as(local)))
	f.remove(t)
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatal(o.err)
	}
	f.remove(t)
	copyTenantFile(t, f.file, f.file+".old")
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatal(o.err)
	}
	id := f.newID()
	if _, _, err := f.pipelineOf("lab2").OpenReception(ctx, "scanner1", "2.25.31", id, f.now()); err != nil {
		t.Fatal(err)
	}
	f.remove(t)
	copyTenantFile(t, f.file, f.file+".last")
	copyTenantFile(t, f.file+".old", f.file)

	o := f.restore(&v1.RestoreTenantRequest{})
	if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "change mark") {
		t.Fatalf("the restore of a copy taken before a reception: %v, want FAILED_PRECONDITION naming the change mark", o.err)
	}
	copyTenantFile(t, f.file+".last", f.file)
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatalf("the database the removal left: %v", o.err)
	}
	if _, _, err := f.pipelineOf("lab2").Reception(ctx, id); err != nil {
		t.Errorf("the reception after the restore: %v", err)
	}
}

// stripHead removes from lab2's newest removal entry, in the master's
// database, the details that record where the tenant's database stood, as
// a removal whose database did not answer leaves it.
func (f restoreFixture) stripHead(t *testing.T) {
	t.Helper()
	db := openSQLite(t, filepath.Join(f.data, "master.db"))
	args := []any{}
	for _, k := range []string{registry.DetailChangeMark, registry.DetailAuditEntry, registry.DetailAuditEntryTime, registry.DetailAuditSeq,
		registry.DetailAuditDigest, registry.DetailAnchorSeq, registry.DetailAnchorDigest} {
		args = append(args, "$."+k)
	}
	args = append(args, "/nopacs.v1.TenantService/DeleteTenant")
	res, err := db.ExecContext(ctx, `UPDATE audit SET details = json_remove(details, ?, ?, ?, ?, ?, ?, ?)
		WHERE id = (SELECT id FROM audit WHERE tenant_name = 'lab2' AND method = ? ORDER BY at DESC, id DESC LIMIT 1)`, args...)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("stripped %d entries (%v), want 1", n, err)
	}
}

// TestRestoreSaysWhatItChecked guards the preview's copy_checked and
// copy_check: a removal that recorded where the database stood is checked
// against it; one that did not falls back to the newest earlier removal of
// the same tenant that did, and says so; with none, the preview says the
// copy is not checked, so an operator knows an older copy would pass.
func TestRestoreSaysWhatItChecked(t *testing.T) {
	f := newRestoreFixture(t)
	f.remove(t)
	found := func(what string) *v1.TenantRestoreFound {
		t.Helper()
		o := f.restore(&v1.RestoreTenantRequest{ValidateOnly: true})
		if o.err != nil {
			t.Fatalf("the preview %s: %v", what, o.err)
		}
		return o.res.(*v1.RestoreTenantResponse).GetFound()
	}
	if got := found("of a removal with its head"); !got.GetCopyChecked() || !strings.HasPrefix(got.GetCopyCheck(), "checked: ") {
		t.Errorf("a removal with its head: %v %q, want checked", got.GetCopyChecked(), got.GetCopyCheck())
	}
	if o := f.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Fatal(o.err)
	}
	f.remove(t)
	f.stripHead(t)
	if got := found("falling back"); !got.GetCopyChecked() || !strings.Contains(got.GetCopyCheck(), "earlier removal") {
		t.Errorf("a removal without its head after one with it: %v %q, want checked against the earlier removal", got.GetCopyChecked(), got.GetCopyCheck())
	}
	f2 := newRestoreFixture(t)
	f2.remove(t)
	f2.stripHead(t)
	o := f2.restore(&v1.RestoreTenantRequest{ValidateOnly: true})
	if o.err != nil {
		t.Fatal(o.err)
	}
	got := o.res.(*v1.RestoreTenantResponse).GetFound()
	if got.GetCopyChecked() || !strings.HasPrefix(got.GetCopyCheck(), "not checked: ") {
		t.Errorf("no removal with a head: %v %q, want not checked", got.GetCopyChecked(), got.GetCopyCheck())
	}
	if o := f2.restore(&v1.RestoreTenantRequest{}); o.err != nil {
		t.Errorf("a removal without a head is still restored: %v", o.err)
	}
}

// TestRestoreChecksTheCheckpointSignature guards the check of the
// checkpoint a removal found against the installation's seal: a database
// whose checkpoint row was changed by hand (here its signature) matches the
// seq and digest the removal kept, yet it is refused, since its signature
// does not check under this installation's key.
func TestRestoreChecksTheCheckpointSignature(t *testing.T) {
	f := newRestoreFixture(t)
	f.set(t, "40d")
	cp := f.seal("lab2")
	f.remove(t)
	db := openSQLite(t, f.file)
	res, err := db.ExecContext(ctx, `UPDATE audit_checkpoints SET signature = zeroblob(64) WHERE to_seq = ?`, cp.To)
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		t.Fatalf("changed %d checkpoints (%v), want 1", n, err)
	}
	o := f.restore(&v1.RestoreTenantRequest{})
	if connect.CodeOf(o.err) != connect.CodeFailedPrecondition || !strings.Contains(o.message(), "does not verify") {
		t.Fatalf("a checkpoint whose signature was changed: %v, want FAILED_PRECONDITION saying it does not verify", o.err)
	}
	if _, err := f.master.TenantByName(ctx, "lab2"); err == nil {
		t.Fatal("a database with a forged checkpoint was registered")
	}
}
