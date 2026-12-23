// SPDX-License-Identifier: Apache-2.0

package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/correct"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/receive"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// fakeTarget is the tenant a job copies into, as far as the runner sees it:
// a receiver of type job that reads each body whole and answers Received
// only when it did, and a catalog that holds what it received. It maps UIDs
// and checksums as a receiver that de-identifies does, with a fixed rule a
// test can compute, so the runner is shown to use the target's mapping.
type fakeTarget struct {
	mu   sync.Mutex
	rcv  tenant.Receiver
	deid bool
	// accepted counts the files taken, by the SOP Instance UID they carry.
	accepted map[string]int
	// held is the catalog: the target's UID to what it holds.
	held map[string]tenant.TransferFound
	prov map[string]tenant.TransferProvenance
	// bodies are the files taken, by the target's UID.
	bodies map[string][]byte
	// hold makes the catalog show a file only after that many lookups of it.
	finds map[string]int
	delay int
	// wrongSum makes the catalog hold another checksum for the UIDs listed.
	wrongSum map[string]bool
	// refuse answers Failed to every file; busy answers Refused.
	refuse, busy atomic.Bool
	// afterAccept, when set, is called after each file taken with how many
	// have been taken.
	afterAccept func(n int)
	taken       int
	// afterProvenance, when set, is called with the lock held after
	// provenance rows are recorded.
	afterProvenance func()
	// profiles are what the catalog records of the profile versions
	// (topics_test.go); topics are the rows' topics it was given.
	profiles profileRig
	topics   map[label.Path][]string
	// gone are the rows a correction moved after the copy was found.
	gone map[label.Path]bool
}

// newFakeTarget returns a target with an enabled receiver of type job.
func newFakeTarget(deid bool) *fakeTarget {
	rcv := tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true}
	if deid {
		rcv.Profile = tenant.ProfileRef{Name: "target", Version: 1}
	}
	return &fakeTarget{rcv: rcv, deid: deid, accepted: map[string]int{}, held: map[string]tenant.TransferFound{}, prov: map[string]tenant.TransferProvenance{},
		bodies: map[string][]byte{}, finds: map[string]int{}, wrongSum: map[string]bool{}, topics: map[label.Path][]string{}}
}

// Receiver answers the receiver.
func (t *fakeTarget) Receiver(_ context.Context, name string) (tenant.Receiver, error) {
	if name != t.rcv.Name {
		return tenant.Receiver{}, fault.New(fault.NotFound, "no such receiver")
	}
	return t.rcv, nil
}

// TransferRow is the target's mapping: a receiver that de-identifies gives an
// instance another UID and a keyed checksum.
func (t *fakeTarget) TransferRow(_ context.Context, receiver, uid string, sum tenant.SHA256) (receive.TransferRow, error) {
	if receiver != t.rcv.Name {
		return receive.TransferRow{}, fault.New(fault.NotFound, "no such receiver")
	}
	if !t.deid {
		return receive.TransferRow{SOPInstanceUID: uid, SHA256: sum}, nil
	}
	return receive.TransferRow{SOPInstanceUID: "2.25.7." + strconv.FormatUint(uint64(sum[0])<<8|uint64(sum[1]), 10) + "." + uid[len(uid)-6:],
		SHA256: tenant.SHA256(sha256.Sum256(append([]byte("keyed"), sum[:]...)))}, nil
}

// AcceptTransfer reads the body whole, as the pipeline's landing does, and
// takes it only when it was read to its end without an error.
func (t *fakeTarget) AcceptTransfer(ctx context.Context, a receive.Arrival) receive.Outcome {
	if a.Receiver != t.rcv.Name {
		return receive.Outcome{Status: receive.Failed, Reason: "the receiver does not exist or does not take files"}
	}
	t.mu.Lock()
	notDeid := a.RequireDeidentified && !t.rcv.Deidentifies()
	t.mu.Unlock()
	if notDeid {
		// What the pipeline's Accept does before it lands a byte.
		return receive.Outcome{Status: receive.Failed, Reason: receive.ReasonNotDeidentified}
	}
	b, err := io.ReadAll(a.Body)
	switch {
	case err != nil:
		return receive.Outcome{Status: receive.Refused, Reason: "the file could not be kept"}
	case t.refuse.Load():
		return receive.Outcome{Status: receive.Failed, Reason: "the file is larger than the receiver's largest file"}
	case t.busy.Load():
		return receive.Outcome{Status: receive.Refused, Reason: "the archive is stopping"}
	}
	src := tenant.SHA256(sha256.Sum256(b))
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return receive.Outcome{Status: receive.Failed, Reason: "the file is not DICOM"}
	}
	uid, _ := h.UID(header.SOPInstanceUID)
	row, _ := t.TransferRow(ctx, a.Receiver, uid, src)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.accepted[uid]++
	f := tenant.TransferFound{SHA256: row.SHA256, Path: label.Path{Patient: "t-sub", Study: "t-ses", Series: "t-series"}}
	f.Profile, f.Chosen, f.Receiver = t.profiles.recorded(t.rcv)
	if t.wrongSum[uid] {
		f.SHA256[0] ^= 0xff
	}
	t.held[row.SOPInstanceUID] = f
	t.bodies[row.SOPInstanceUID] = b
	t.taken++
	if t.afterAccept != nil {
		t.afterAccept(t.taken)
	}
	return receive.Outcome{Status: receive.Received}
}

// FindTransferred answers what the catalog holds, a file showing only after
// delay lookups of it.
func (t *fakeTarget) FindTransferred(_ context.Context, uids []string) (map[string]tenant.TransferFound, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]tenant.TransferFound{}
	for _, u := range uids {
		f, ok := t.held[u]
		if !ok {
			continue
		}
		t.finds[u]++
		if t.finds[u] > t.delay {
			out[u] = f
		}
	}
	return out, nil
}

// RecordTransferProvenance records the rows.
func (t *fakeTarget) RecordTransferProvenance(_ context.Context, rows []tenant.TransferProvenance) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, r := range rows {
		if _, held := t.prov[r.SOPInstanceUID]; !held {
			t.prov[r.SOPInstanceUID] = r
		}
	}
	if t.afterProvenance != nil {
		t.afterProvenance()
	}
	return nil
}

// TransferProvenanceOf answers a row.
func (t *fakeTarget) TransferProvenanceOf(_ context.Context, uid string) (tenant.TransferProvenance, bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	p, ok := t.prov[uid]
	return p, ok, nil
}

// ReadTransferProvenance answers the rows held for the UIDs.
func (t *fakeTarget) ReadTransferProvenance(_ context.Context, uids []string) (map[string]tenant.TransferProvenance, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]tenant.TransferProvenance{}
	for _, u := range uids {
		if p, ok := t.prov[u]; ok {
			out[u] = p
		}
	}
	return out, nil
}

// ListTransferProvenance is not used by the runner.
func (t *fakeTarget) ListTransferProvenance(context.Context, string, master.Page) ([]tenant.TransferProvenance, string, error) {
	return nil, "", nil
}

// timesAccepted returns how many files the target took in all.
func (t *fakeTarget) timesAccepted() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := 0
	for _, c := range t.accepted {
		n += c
	}
	return n
}

// fakeDeleter is the source's corrections engine as a move uses it: it
// records each call and, when a delete is made, checks that the job's items
// are all confirmed at that moment.
type fakeDeleter struct {
	t       testing.TB
	src     *source
	job     string
	holds   []string
	minimum int64
	// failOnce makes the first Delete answer an error that passes by itself.
	failOnce atomic.Bool
	previews atomic.Int64
	deletes  atomic.Int64
	reasons  []string
	// beforePreview, when set, runs once before the first preview answers.
	beforePreview func()
}

// Preview answers a delete's preview.
func (d *fakeDeleter) Preview(ctx context.Context, t tenant.CorrectionTarget) (correct.Preview, error) {
	d.previews.Add(1)
	if d.beforePreview != nil {
		f := d.beforePreview
		d.beforePreview = nil
		f()
	}
	// What the catalog holds now, as the real preview counts it.
	pv, err := PreviewOf(ctx, d.src, tenant.JobTarget{PatientLabel: t.Patient, StudyLabel: t.Study}, false)
	if err != nil {
		return correct.Preview{}, err
	}
	return correct.Preview{DeletePreview: tenant.DeletePreview{Holds: d.holds, StudiesUnderMinimum: d.minimum, Confirm: "token",
		Counts: tenant.CorrectionCounts{Series: pv.Series, Instances: pv.Instances}}}, nil
}

// Delete records the call and checks every item was confirmed when it came.
func (d *fakeDeleter) Delete(ctx context.Context, r correct.DeleteRequest) (tenant.Correction, error) {
	d.t.Helper()
	tj, err := d.src.TransferJob(ctx, d.job)
	if err != nil {
		d.t.Errorf("TransferJob: %v", err)
	} else if tj.Items.Confirmed != tj.Items.Total() || tj.Items.Total() == 0 || tj.Step != tenant.TransferDeleting {
		d.t.Errorf("the source's delete came with the items %+v at the step %q, want every item confirmed at the step deleting", tj.Items, tj.Step)
	}
	if d.failOnce.CompareAndSwap(true, false) {
		return tenant.Correction{}, fault.New(fault.Unavailable, "the storage does not answer")
	}
	d.deletes.Add(1)
	d.reasons = append(d.reasons, r.Reason)
	id, err := tenant.NewCorrectionID(time.Now())
	if err != nil {
		return tenant.Correction{}, err
	}
	d.src.mu.Lock()
	d.src.corrections[id] = record.StateCommitted
	d.src.made = append(d.src.made, tenant.Correction{ID: id, Kind: record.KindDelete, State: record.StateCommitted, Reason: r.Reason, Target: r.Target})
	d.src.mu.Unlock()
	d.src.gone.Store(true)
	return tenant.Correction{ID: id, State: record.StateCommitted}, nil
}

// rig is a source, a target and a runner over them.
type rig struct {
	t       testing.TB
	src     *source
	tgt     *fakeTarget
	stores  *storages
	deleter *fakeDeleter
	cfg     Config
}

// newRig archives two series of one study of pat-01 (three instances), and
// a second study of one, and returns the rig.
func newRig(t testing.TB, deid bool) *rig {
	t.Helper()
	f := newFixture(t)
	files := generated(t, 4)
	f.archive("stu-1", false, seriesFiles{label: "ser-a", files: files[:2]}, seriesFiles{label: "ser-b", files: files[2:3]})
	f.archive("stu-2", false, seriesFiles{label: "ser-a", files: files[3:]})
	r := &rig{t: t, src: &source{Pipeline: f.p, fixture: f, corrections: map[string]record.State{}}, tgt: newFakeTarget(deid), stores: &storages{s: f.store}}
	r.deleter = &fakeDeleter{t: t, src: r.src}
	r.cfg = Config{Source: r.src, SourceID: "T0000000000001",
		Storages: func(context.Context) (Storages, func(), error) { return r.stores, func() {}, nil },
		Target: func(_ context.Context, name string) (Target, error) {
			if name != "other" {
				return nil, fault.New(fault.NotFound, "no such tenant")
			}
			return r.tgt, nil
		},
		Deleter:     func(context.Context) (Deleter, func(), error) { return r.deleter, func() {}, nil },
		ConfirmWait: time.Hour, Now: f.clock, Workers: 2}
	return r
}

// queue queues a transfer of the study (or the patient, for an empty
// study) to the tenant "other", at the rig's receiver.
func (r *rig) queue(study string, move bool) string {
	r.t.Helper()
	id := r.src.id("job")
	_, err := r.src.QueueTransfer(r.src.ctx, tenant.TransferQueue{ID: id, Target: tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: study},
		TargetTenant: "other", TargetTenantID: "T0000000000002", Receiver: "xfer", SourceTenant: "lab", Move: move, Reason: "moving a study",
		KeyID: "k-admin", Now: r.src.clock()}, r.src.audit(), nil)
	if err != nil {
		r.t.Fatalf("QueueTransfer: %v", err)
	}
	r.deleter.job = id
	return id
}

// runner returns a new runner over the rig's config, as a restarted server
// makes one.
func (r *rig) runner() *Runner {
	r.t.Helper()
	run, err := New(r.cfg)
	if err != nil {
		r.t.Fatal(err)
	}
	return run
}

// runUntilEnded runs passes until the job ends, failing after many.
func (r *rig) runUntilEnded(id string) tenant.TransferJob {
	r.t.Helper()
	run := r.runner()
	for range 50 {
		res, err := run.Run(r.src.ctx, id)
		if err != nil {
			r.t.Fatalf("Run: %v", err)
		}
		if res.Ended {
			break
		}
	}
	tj, err := r.src.TransferJob(r.src.ctx, id)
	if err != nil {
		r.t.Fatal(err)
	}
	if !tj.Job.State.Ended() {
		r.t.Fatalf("the job did not end: %+v", tj)
	}
	return tj
}
