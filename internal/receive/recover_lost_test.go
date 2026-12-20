// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// recorded waits until every file sent has its row and its recorded name,
// then stops the pipeline before any step runs.
func (e *env) recorded() {
	e.t.Helper()
	e.waitFor("the rows", 0, func() bool { return e.p.batch.idle() })
	if err := e.p.Stop(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

// TestAnAcknowledgedFileOutlivesItsLostRow guards a file whose sender was
// answered and whose row was then lost with the commits a database lost (a
// failover to a replica that was behind, a restore to an earlier time):
// the incoming area holds its only copy, under the name of a recorded file
// that no row keeps. The next start takes it in again and it is archived
// byte for byte, once: the start after finds nothing to do.
func TestAnAcknowledgedFileOutlivesItsLostRow(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		putBack := e.rememberDatabase(address)
		e.send(studyFiles[0])
		e.recorded()
		putBack()
		e.start()
		if len(e.receptions()) == 0 && e.incomingFiles() == 0 {
			t.Fatal("the acknowledged file is gone: no row names it and its bytes were removed at the start")
		}
		rs := e.settle(1)
		if !done(rs[0]) || rs[0].Counts.FilesReceived != 1 || rs[0].Counts.FilesArchived != 1 {
			t.Fatalf("reception %+v, want the file archived", rs[0])
		}
		checkArchive(t, e, rs[0], sentMap(t, studyFiles[0]))
		e.waitFor("the copy to go", time.Second, func() bool { return e.incomingFiles() == 0 })
		if err := e.p.Stop(e.ctx); err != nil {
			t.Fatal(err)
		}
		e.start()
		if rs := e.receptions(); len(rs) != 1 || len(e.held()) != 0 {
			t.Fatalf("after another start: %d receptions, %d held, want the one that archived it", len(rs), len(e.held()))
		}
	})
}

// only returns the one path in the incoming area.
func (e *env) only() string {
	e.t.Helper()
	var paths []string
	if _, err := e.p.area.Scan(func(en incoming.Entry) error { paths = append(paths, en.Path); return nil }); err != nil {
		e.t.Fatal(err)
	}
	if len(paths) != 1 {
		e.t.Fatalf("the incoming area holds %d files, want 1", len(paths))
	}
	return paths[0]
}

// stop stops the pipeline.
func (e *env) stop() {
	e.t.Helper()
	if err := e.p.Stop(e.ctx); err != nil {
		e.t.Fatal(err)
	}
}

// putBackCopy writes b at an incoming path under its recorded name, as a
// crash that undid the file's removal leaves it: a removal is not synced.
func (e *env) putBackCopy(path string, b []byte) {
	e.t.Helper()
	name := filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(name, b, 0o600); err != nil {
		e.t.Fatal(err)
	}
}

// recordedWithNoRow lands b at a receiver under the recorded name, with no
// row: what a database that lost the row leaves. The pipeline is the env's
// manual one; start runs the next.
func (e *env) recordedWithNoRow(receiver string, b []byte) incoming.File {
	e.t.Helper()
	f, err := e.p.area.Land(e.ctx, receiver, bytesReader(b), 1<<30)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.p.area.Commit(f.Path); err != nil {
		e.t.Fatal(err)
	}
	return f
}

// restart starts a pipeline in place of the env's manual one.
func (e *env) restart() {
	e.t.Helper()
	_ = e.p.area.Close()
	e.manual = false
	e.start()
}

// TestAHeldFileOutlivesItsLostRecord guards a file held when it arrived
// whose record the database then lost: it is held again, its bytes kept,
// under one record.
func TestAHeldFileOutlivesItsLostRecord(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		putBack := e.rememberDatabase(address)
		e.sendBytes([]byte("not a DICOM file at all"), Received)
		e.recorded()
		putBack()
		for range 2 {
			e.start()
			held := e.held()
			if len(held) != 1 || held[0].Reason != tenant.QuarantineNotDICOM || !held[0].ContentKept {
				t.Fatalf("held %+v, want the file once, its bytes kept", held)
			}
			if b, err := e.readIncoming(held[0].Incoming); err != nil || string(b) != "not a DICOM file at all" {
				t.Fatalf("the held bytes: %q %v", b, err)
			}
			e.stop()
		}
	})
}

// TestACopyOfAnArchivedFileIsRemovedAtStart guards a copy whose removal a
// crash undid after its file was archived, as received and de-identified:
// the catalog holds its bytes, so the next start removes it and archives
// nothing again.
func TestACopyOfAnArchivedFileIsRemovedAtStart(t *testing.T) {
	for name, deid := range map[string]*deidOptions{"as received": nil, "de-identified": {}} {
		t.Run(name, func(t *testing.T) {
			onEachDatabase(t, func(t *testing.T, address string) {
				e := newEnv(t, envOptions{postgres: address, deid: deid})
				e.send("MR_small.dcm")
				if rs := e.settle(1); !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
					t.Fatalf("reception %+v", rs[0])
				}
				e.stop()
				path := incoming.PathOf("dimse", incoming.NewID())
				e.putBackCopy(path, corpus(t, "MR_small.dcm"))
				e.start()
				if n := e.incomingFiles(); n != 0 {
					t.Errorf("%d files stay in the incoming area, want the copy removed", n)
				}
				if rs := e.receptions(); len(rs) != 1 {
					t.Errorf("%d receptions, want the copy not taken in again", len(rs))
				}
			})
		})
	}
}

// TestACopyThatCanRepairIsKeptAtStart guards a copy of an archived file
// whose instance a scrub marked damaged: the catalog's word that it holds
// these bytes is the very thing in doubt, so the copy is not removed, and is
// held as one that repairs the instance.
func TestACopyThatCanRepairIsKeptAtStart(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.send("MR_small.dcm")
	e.settle(1)
	e.markDamaged()
	e.stop()
	e.putBackCopy(incoming.PathOf("dimse", incoming.NewID()), corpus(t, "MR_small.dcm"))
	e.start()
	e.settle(2)
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineRepairsDamaged || !held[0].ContentKept {
		t.Fatalf("held %+v, want the copy held as a repair", held)
	}
}

// TestARejectedFileIsNotTakenInAtStart guards a held file a person rejected
// whose bytes were not removed before the process stopped: its record says
// it was let go, so the next start removes it and holds nothing again.
func TestARejectedFileIsNotTakenInAtStart(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		q := e.heldRecord("a stray text file")
		e.stop()
		if _, err := e.store.RejectQuarantined(e.ctx, q.ID, "a stray text file", e.p.now(), e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		e.start()
		if n := e.incomingFiles(); n != 0 || len(e.held()) != 1 || e.held()[0].State != tenant.QuarantineRejected {
			t.Fatalf("%d files, records %+v; want the rejected record alone", n, e.held())
		}
	})
}

// TestADiscardedFileIsNotTakenInAtStart guards a failed reception a person
// discarded whose files were not removed before the process stopped: the
// next start removes them, and archives nothing. Before the discard they are
// owed, and a start keeps them.
func TestADiscardedFileIsNotTakenInAtStart(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		e.send(studyFiles[0])
		e.recorded()
		r := e.receptions()[0]
		if _, err := e.store.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Fail, At: e.p.now(),
			Failure: "the storage did not answer"}, nil); err != nil {
			t.Fatal(err)
		}
		e.start()
		path := e.only()
		e.stop()
		if _, err := e.store.DiscardReception(e.ctx, r.ID, "not wanted", e.p.now(), e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		e.start()
		if ok, err := e.p.area.Exists(path); ok || err != nil {
			t.Errorf("the discarded file is still there (%v)", err)
		}
		if rs := e.receptions(); len(rs) != 1 || rs[0].Counts.FilesArchived != 0 {
			t.Errorf("receptions %+v, want the discarded one alone", rs)
		}
	})
}

// deletedInstance is a database in which a delete names one SOP Instance
// UID.
type deletedInstance struct {
	tenant.Pipeline
	uid string
}

func (d deletedInstance) DeletedMatches(_ context.Context, p tenant.DeletedProbe) (tenant.DeletedMatch, error) {
	m := tenant.DeletedMatch{Series: map[string]string{}, Instances: map[string]string{}, Rejected: map[string]bool{}}
	for _, u := range p.Instances {
		if u == d.uid {
			m.Instances[u] = corrDelete
		}
	}
	return m, nil
}

// TestADeletedFileIsNotBroughtBackAtStart guards a file with no row of data
// a delete removed since: taken in again, it is held as was_deleted with
// nothing of it kept, and never archived; the start after does nothing.
func TestADeletedFileIsNotBroughtBackAtStart(t *testing.T) {
	b := corpus(t, studyFiles[0])
	e := newEnv(t, envOptions{manual: true, db: func(p tenant.Pipeline) tenant.Pipeline { return deletedInstance{p, uidOf(t, b)} }})
	f := e.recordedWithNoRow("dimse", b)
	e.restart()
	rs := e.settle(1)
	if rs[0].State != reception.Quarantined || rs[0].Counts.FilesArchived != 0 {
		t.Errorf("reception %+v, want every file held", rs[0])
	}
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineWasDeleted || held[0].ContentKept {
		t.Errorf("held %+v, want was_deleted with no bytes kept", held)
	}
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files stay in the incoming area", n)
	}
	e.stop()
	e.start()
	if len(e.receptions()) != 1 || len(e.held()) != 1 {
		t.Error("another start took the deleted file in again")
	}
	// A crash that undid the removal: the copy goes again the same way.
	e.stop()
	e.putBackCopy(f.Path, b)
	e.start()
	for _, r := range e.settle(2) {
		if r.State != reception.Quarantined || r.Counts.FilesArchived != 0 {
			t.Errorf("reception %+v, want every file held", r)
		}
	}
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files stay in the incoming area after the removal was undone", n)
	}
}

// TestAReleasedFileWithNoCheckIsKeptAtStart guards a record released into
// no reception whose file has its recorded name: nothing says the file was
// checked again, so the next start checks it as that release and holds it
// under a record of its own.
func TestAReleasedFileWithNoCheckIsKeptAtStart(t *testing.T) {
	e := newEnv(t, envOptions{})
	q := e.heldRecord("not a DICOM file at all")
	e.stop()
	if _, err := e.store.ReleaseFile(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs, ReceptionID: newID(), Now: e.p.now()}, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.start()
	again := 0
	for _, r := range e.held() {
		if r.ReleasedFrom == q.ID && r.State == tenant.QuarantineHeld && r.ContentKept && r.Incoming == q.Incoming {
			again++
		}
	}
	if ok, err := e.p.area.Exists(q.Incoming); !ok || err != nil || again != 1 {
		t.Fatalf("the released file is there: %v (%v), held again by %d records, want 1", ok, err, again)
	}
}

// TestADuplicateByContentLeavesNoCopy guards a file that is the instance
// held under another File Meta Information: its checksum is not the
// catalog's and no record names it, so once its reception ended nothing
// would tell its copy from one whose row was lost. The verify step removes
// it, and the next start finds nothing to take in.
func TestADuplicateByContentLeavesNoCopy(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		b := corpus(t, "MR_small.dcm")
		e.sendBytes(b, Received)
		e.settle(1)
		e.clock.Advance(time.Minute)
		e.sendBytes(withFileMeta(t, b, "OTHER"), Received)
		rs := byArrival(e.settle(2))
		if rs[1].Counts.FilesDuplicate != 1 {
			t.Fatalf("the second arrival's counts %+v, want a duplicate", rs[1].Counts)
		}
		if n := e.incomingFiles(); n != 0 {
			t.Fatalf("%d files stay in the incoming area after the duplicate's reception ended", n)
		}
		e.stop()
		e.start()
		if rs := e.receptions(); len(rs) != 2 {
			t.Fatalf("%d receptions after another start, want 2", len(rs))
		}
	})
}

// TestADifferentFileKeepsItsCopy guards the copy of a file held as another
// file under an instance's UID through the verify step of a reception that
// counted a duplicate too: a record names it, so it stays for a person.
func TestADifferentFileKeepsItsCopy(t *testing.T) {
	e := newEnv(t, envOptions{})
	b := corpus(t, "MR_small.dcm")
	e.sendBytes(b, Received)
	e.settle(1)
	e.clock.Advance(time.Minute)
	e.sendBytes(withFileMeta(t, b, "OTHER"), Received)
	e.sendBytes(corpus(t, "MR_small_changed.dcm"), Received)
	e.settle(2)
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineDifferentFile {
		t.Fatalf("held %+v, want the changed file", held)
	}
	if got := e.only(); got != held[0].Incoming {
		t.Errorf("the incoming area keeps %q, want the held file %q", got, held[0].Incoming)
	}
}

// TestALostRowAtAReceiverOfAnotherType guards a file with no row whose row
// alone said how it was to be judged: at an import receiver whose naming
// rule uses its path, it is held for the part that is missing, never named
// without it; at a receiver of type job that archives as received, it is
// held as one that must be de-identified, since its transfer may have
// required that; and at a receiver that is not there, it is held under no
// UID of the original. Each keeps its bytes.
func TestALostRowAtAReceiverOfAnotherType(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, deid: &deidOptions{asReceived: true}})
	for _, rcv := range []tenant.Receiver{
		{Name: "folder", Type: tenant.ReceiverImport, Import: tenant.ImportReceiver{Root: "r", Layout: importpath.Pattern,
			Pattern: "^(?P<subject>[^/]+)/", UnitDepth: 1},
			Naming: &naming.Spec{Patient: "{subject}", Study: "{StudyInstanceUID}", Series: "{SeriesInstanceUID}"}},
		{Name: "xfer", Type: tenant.ReceiverJob},
	} {
		rcv.Enabled, rcv.Storage, rcv.QuietPeriod, rcv.MaxOpenTime, rcv.MaxFileBytes = true, "main", 5*time.Second, time.Minute, 1<<30
		if _, err := e.store.CreateReceiver(e.ctx, rcv, t0, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
	}
	b := corpus(t, "MR_small.dcm")
	at := map[string]string{}
	for _, name := range []string{"folder", "xfer", "gone"} {
		at[e.recordedWithNoRow(name, b).Path] = name
	}
	e.restart()
	e.settle(1)
	want := map[string]tenant.QuarantineReason{"folder": tenant.QuarantineBadLabel, "xfer": tenant.QuarantineDeidFailed, "gone": tenant.QuarantineUnrouted}
	held := e.held()
	if len(held) != len(want) {
		t.Fatalf("held %+v, want the three files", held)
	}
	for _, q := range held {
		name := at[q.Incoming]
		if q.Receiver != name || q.Reason != want[name] || !q.ContentKept {
			t.Errorf("the file of %q is held as %s, kept %v; want %s, kept", name, q.Reason, q.ContentKept, want[name])
		}
		if protected := name != "folder"; q.Deidentified != protected || (q.SOPInstanceUID == uidOf(t, b)) == protected {
			t.Errorf("the record of the file of %q: de-identified %v, SOP Instance UID %q", name, q.Deidentified, q.SOPInstanceUID)
		}
	}
	if n := e.incomingFiles(); n != 3 {
		t.Errorf("%d files in the incoming area, want 3", n)
	}
}

// refusing is the tenant's database refusing one of the reads a file with
// no row is judged by, and counting the pages asked about such files.
type refusing struct {
	tenant.Pipeline
	traces, duplicates, damaged bool
	pages                       *atomic.Int64
}

var errRefusing = fault.New(fault.Unavailable, "the test database refuses to read")

func (r refusing) IncomingTraces(ctx context.Context, paths []string) ([]tenant.IncomingTrace, error) {
	r.pages.Add(1)
	if r.traces {
		return nil, errRefusing
	}
	return r.Pipeline.IncomingTraces(ctx, paths)
}

func (r refusing) CheckDuplicates(ctx context.Context, files []tenant.DuplicateQuery) ([]tenant.Duplicate, error) {
	if r.duplicates {
		return nil, errRefusing
	}
	return r.Pipeline.CheckDuplicates(ctx, files)
}

func (r refusing) DamagedInstances(ctx context.Context, uids []string) (map[string]string, error) {
	if r.damaged {
		return nil, errRefusing
	}
	return r.Pipeline.DamagedInstances(ctx, uids)
}

// TestAFileWithNoRowIsKeptWhileTheDatabaseRefuses guards a start that cannot
// read whether a file with no row was let go: it fails, and the file stays
// for the next start, even one the catalog would show was archived.
func TestAFileWithNoRowIsKeptWhileTheDatabaseRefuses(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.send("MR_small.dcm")
	e.settle(1)
	e.stop()
	path := incoming.PathOf("dimse", incoming.NewID())
	e.putBackCopy(path, corpus(t, "MR_small.dcm"))
	for name, db := range map[string]refusing{"the traces": {traces: true}, "the catalog": {duplicates: true}, "the damage": {damaged: true}} {
		db.Pipeline, db.pages = e.store, &atomic.Int64{}
		cfg := e.cfg
		cfg.Store = db
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Start(e.ctx); fault.KindOf(err) != fault.Unavailable {
			t.Errorf("%s refused: the start answered %v, want the refusal", name, err)
		}
		_ = p.Stop(e.ctx)
		if _, err := os.Stat(filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path))); err != nil {
			t.Fatalf("%s refused: the file is gone: %v", name, err)
		}
	}
}

// TestOnlyFilesWithNoRowAreLookedUp guards the cost of a start: files the
// database names ask nothing more of it, and those it does not are asked
// about together.
func TestOnlyFilesWithNoRowAreLookedUp(t *testing.T) {
	var pages atomic.Int64
	e := newEnv(t, envOptions{db: func(p tenant.Pipeline) tenant.Pipeline { return refusing{Pipeline: p, pages: &pages} }})
	e.send(studyFiles[:3]...)
	e.recorded()
	e.start()
	if n := pages.Load(); n != 0 {
		t.Errorf("%d lookups for files the database names, want none", n)
	}
	e.stop()
	for _, n := range studyFiles[3:] {
		e.putBackCopy(incoming.PathOf("dimse", incoming.NewID()), corpus(t, n))
	}
	e.start()
	if n := pages.Load(); n != 1 {
		t.Errorf("%d lookups for four files with no row, want one", n)
	}
	if rs := e.settle(1); rs[0].Counts.FilesArchived != int64(len(studyFiles)) {
		t.Errorf("reception %+v, want the whole study archived", rs[0].Counts)
	}
}
