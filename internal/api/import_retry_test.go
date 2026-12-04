// SPDX-License-Identifier: Apache-2.0

package api_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/master"
)

// waitImportEnded waits for the import job id of lab1 to end with no file
// still processing, and returns it as an operator reads it.
func waitImportEnded(t *testing.T, f *importFixture, id string) *v1.Job {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		j := mustCall[*v1.GetJobResponse](t, "wait for the import", call(f.as(f.lab1Operator).jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: id})).GetJob()
		if j.GetEndTime() != nil && j.GetImportJob().GetCounts().GetProcessing() == 0 {
			return j
		}
		if time.Now().After(deadline) {
			t.Fatalf("the import %s did not end: %v", id, j)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// skippedAs returns how many files the import job j skipped for code.
func skippedAs(j *v1.Job, code v1.ImportSkipCode) int64 {
	for _, s := range j.GetImportJob().GetCounts().GetSkipped() {
		if s.GetCode() == code {
			return s.GetCount()
		}
	}
	return 0
}

// smallReceiver is an import receiver of the fixture's tree that refuses a
// file past 1 KiB, so a bigger file is skipped as too large: a cause that
// passes once the receiver's bound is raised, which a retry then mends.
func smallReceiver(name string) *v1.Receiver {
	r := importReceiverMsg(name)
	r.MaxFileBytes = 1024
	return r
}

// TestRetryImportJob guards RetryJob of an import job: a job with a file
// skipped as too large is retried by an operator (a reader is refused)
// into a new job of the same receiver and path, queued with retry_of set
// and its unit walked again by the worker, which counts the file again;
// a repeated call is answered with the job made then; a job with nothing
// to walk again, one not ended, one whose receiver was removed, one whose
// receiver's layout changed since and one whose path is no longer a
// directory are refused as failed preconditions; the entry names the ended
// job and the new one.
func TestRetryImportJob(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	f.runImports(t)
	if err := os.WriteFile(filepath.Join(f.root, "proj1", "sess1", "big.bin"), make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	op := f.as(f.lab1Operator)
	ends := map[string]string{}
	for _, name := range []string{"small", "small-layout", "small-gone", "small-path"} {
		mustCall[*v1.CreateReceiverResponse](t, "add "+name, createReceiver("lab1", smallReceiver(name))(f.as(local)))
		made := mustCall[*v1.CreateJobResponse](t, "import through "+name, call(op.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1",
			Kind: &v1.CreateJobRequest_ImportJob{ImportJob: &v1.ImportJob{Receiver: name, Path: "proj1"}}}))
		ends[name] = made.GetJob().GetId()
	}
	for name, id := range ends {
		j := waitImportEnded(t, f, id)
		if j.GetState() != v1.JobState_JOB_STATE_PARTIAL || skippedAs(j, v1.ImportSkipCode_IMPORT_SKIP_CODE_TOO_LARGE) != 1 {
			t.Fatalf("the import through %s is %v, want partial with a file skipped as too large", name, j)
		}
	}
	id := ends["small"]
	retry := func(id string) func(clients) outcome {
		return func(c clients) outcome { return call(c.jobs.RetryJob, &v1.RetryJobRequest{Tenant: "lab1", Id: id}) }
	}
	var retryID string
	f.run(t, []tcase{
		{name: "a reader", as: f.lab1Reader, call: retry(id), code: connect.CodePermissionDenied},
		{name: "no such job", as: f.lab1Operator, call: retry("nosuchjob"), code: connect.CodeNotFound, msg: "no job with this id"},
		{name: "the retry", as: f.lab1Operator, call: retry(id),
			audit: &wantAudit{log: "lab1", outcome: master.OutcomeDone, object: id, details: map[string]string{"retry_job": "*"}},
			check: func(t *testing.T, o outcome) {
				res := o.res.(*v1.RetryJobResponse)
				ended, made := res.GetJob(), res.GetRetry()
				retryID = made.GetId()
				if ended.GetId() != id || ended.GetRetryJob() != retryID || made.GetRetryOf() != id || made.GetImportJob().GetReceiver() != "small" ||
					made.GetImportJob().GetPath() != "proj1" || made.GetState() != v1.JobState_JOB_STATE_QUEUED {
					t.Errorf("the retry of %s answered %v and %v, want the ended job naming a queued import job of small over proj1 retrying it", id, ended, made)
				}
			}},
		{name: "the retry asked again", as: f.lab1Operator, call: retry(id),
			check: func(t *testing.T, o outcome) {
				if got := o.res.(*v1.RetryJobResponse).GetRetry().GetId(); got != retryID {
					t.Errorf("a second retry answered job %q, want the one made then, %q", got, retryID)
				}
			}},
	})
	done := waitImportEnded(t, f, retryID)
	c := done.GetImportJob().GetCounts()
	if done.GetState() != v1.JobState_JOB_STATE_PARTIAL || c.GetFound() != 3 || skippedAs(done, v1.ImportSkipCode_IMPORT_SKIP_CODE_TOO_LARGE) != 1 || done.GetRetryOf() != id {
		t.Errorf("the retry ended %v, want partial, retrying %s, with the tree's three entries found again and the big file skipped again", done, id)
	}
	files := mustCall[*v1.ListImportFilesResponse](t, "the retry's files", call(op.jobs.ListImportFiles, &v1.ListImportFilesRequest{Tenant: "lab1", Id: retryID,
		Kinds: []v1.ImportFileKind{v1.ImportFileKind_IMPORT_FILE_KIND_SKIPPED}}))
	found := false
	for _, fl := range files.GetFiles() {
		found = found || fl.GetPath() == "proj1/sess1/big.bin" && fl.GetSkipCode() == v1.ImportSkipCode_IMPORT_SKIP_CODE_TOO_LARGE
	}
	if !found {
		t.Errorf("the retry lists %v, want proj1/sess1/big.bin skipped as too large", files.GetFiles())
	}

	// The tree and the receivers change, then each retry meets its change.
	mustCall[*v1.UpdateReceiverResponse](t, "change the pattern", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{
		Tenant: "lab1", Receiver: &v1.Receiver{Name: "small-layout", Type: &v1.Receiver_Importer{Importer: &v1.ImportReceiver{
			PathPattern: `^(?P<project>[^/]+)/(?P<study>[^/]+)/.+$`}}}, UpdateMask: mask("importer.path_pattern")}))
	mustCall[*v1.DeleteReceiverResponse](t, "remove small-gone", call(f.as(local).receivers.DeleteReceiver,
		&v1.DeleteReceiverRequest{Tenant: "lab1", Name: "small-gone"}))
	f.run(t, []tcase{
		{name: "the layout changed", as: f.lab1Operator, call: retry(ends["small-layout"]), code: connect.CodeFailedPrecondition, msg: "changed since the job was made"},
		{name: "the receiver removed", as: f.lab1Operator, call: retry(ends["small-gone"]), code: connect.CodeFailedPrecondition, msg: "no receiver"},
	})
	if err := os.Rename(filepath.Join(f.root, "proj1"), filepath.Join(f.root, "proj1-moved")); err != nil {
		t.Fatal(err)
	}
	f.run(t, []tcase{
		{name: "the path no longer a directory", as: f.lab1Operator, call: retry(ends["small-path"]), code: connect.CodeFailedPrecondition, msg: "import_job.path"},
	})
}

// TestRetryImportJobRefusals guards the refusals of RetryJob for an import
// job that need no change of the tree: a job whose units have nothing to
// walk again, and one still queued.
func TestRetryImportJobRefusals(t *testing.T) {
	t.Parallel()
	f, id, _ := endedImport(t)
	mustCall[*v1.CreateReceiverResponse](t, "add a disabled receiver", createReceiver("lab1", func() *v1.Receiver {
		r := importReceiverMsg("off")
		r.Enabled = false
		return r
	}())(f.as(local)))
	queued := mustCall[*v1.CreateJobResponse](t, "a job that waits", call(f.as(f.lab1Operator).jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1",
		Kind: &v1.CreateJobRequest_ImportJob{ImportJob: &v1.ImportJob{Receiver: "off", Path: "proj1"}}})).GetJob().GetId()
	retry := func(id string) func(clients) outcome {
		return func(c clients) outcome { return call(c.jobs.RetryJob, &v1.RetryJobRequest{Tenant: "lab1", Id: id}) }
	}
	f.run(t, []tcase{
		{name: "nothing to walk again", as: f.lab1Operator, call: retry(id), code: connect.CodeFailedPrecondition, msg: "anything to walk again"},
		{name: "a job not ended", as: f.lab1Operator, call: retry(queued), code: connect.CodeFailedPrecondition, msg: "only an ended job"},
	})
}

// TestRetryImportJobReceiverGainsMap guards the retry of an import job whose
// receiver gained a map file and a map configuration after the job was made
// without any map: the retry is refused as a failed precondition naming the
// change, and no retry job is made, rather than passing the check against the
// receiver's file and then failing every retried unit because the job kept no
// map (a job reads the map it kept, never the receiver's file).
func TestRetryImportJobReceiverGainsMap(t *testing.T) {
	t.Parallel()
	f := newImportFixture(t)
	f.runImports(t)
	if err := os.WriteFile(filepath.Join(f.root, "proj1", "sess1", "big.bin"), make([]byte, 2048), 0o600); err != nil {
		t.Fatal(err)
	}
	op := f.as(f.lab1Operator)
	plain := &v1.Receiver{Name: "plain", Storage: "main", Enabled: true, MaxFileBytes: 1024,
		Type: &v1.Receiver_Importer{Importer: &v1.ImportReceiver{Root: "src", Layout: v1.ImportLayout_IMPORT_LAYOUT_PATTERN,
			PathPattern: `^(?P<project>[^/]+)/(?P<study>[^/]+)/[^/]+$`, UnitDepth: 1}},
		Deidentification: &v1.Receiver_AsReceived{AsReceived: &v1.AsReceived{}}}
	mustCall[*v1.CreateReceiverResponse](t, "add plain", createReceiver("lab1", plain)(f.as(local)))
	made := mustCall[*v1.CreateJobResponse](t, "import with no map", call(op.jobs.CreateJob, &v1.CreateJobRequest{Tenant: "lab1",
		Kind: &v1.CreateJobRequest_ImportJob{ImportJob: &v1.ImportJob{Receiver: "plain", Path: "proj1"}}})).GetJob().GetId()
	if j := waitImportEnded(t, f, made); skippedAs(j, v1.ImportSkipCode_IMPORT_SKIP_CODE_TOO_LARGE) != 1 {
		t.Fatalf("the import is %v, want a file skipped as too large", j)
	}
	mustCall[*v1.UpdateReceiverResponse](t, "the receiver gains a map", call(f.as(local).receivers.UpdateReceiver, &v1.UpdateReceiverRequest{
		Tenant: "lab1", Receiver: &v1.Receiver{Name: "plain", Type: &v1.Receiver_Importer{Importer: &v1.ImportReceiver{
			MapFile: "proj1/map.csv", MapKeyColumns: []string{"project", "label"}, MapKeyParts: []string{"project", "study"},
			MapValueColumn: "subject_label", MapGives: "patient"}}},
		UpdateMask: mask("importer.map_file", "importer.map_key_columns", "importer.map_key_parts", "importer.map_value_column", "importer.map_gives")}))
	wantCode(t, "a retry after the receiver gained a map", call(op.jobs.RetryJob, &v1.RetryJobRequest{Tenant: "lab1", Id: made}),
		connect.CodeFailedPrecondition, "changed since the job was made")
	got := mustCall[*v1.GetJobResponse](t, "the job", call(op.jobs.GetJob, &v1.GetJobRequest{Tenant: "lab1", Id: made})).GetJob()
	if got.GetRetryJob() != "" {
		t.Errorf("the refused retry left job %q retrying it", got.GetRetryJob())
	}
}
