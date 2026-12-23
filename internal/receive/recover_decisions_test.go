// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/blob"
	"github.com/amrshadid/nopacs/internal/core/importpath"
	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// addDeidReceiver adds a receiver that de-identifies, "deidb", beside the
// env's, which archives as received (deidOptions.asReceived).
func (e *env) addDeidReceiver() {
	e.t.Helper()
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{
		Name: "deidb", Type: tenant.ReceiverDIMSE, Enabled: true, Storage: "main", Profile: testProfile,
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30,
		DIMSE: tenant.DIMSEReceiver{Port: 11113, AETitle: "DEIDB", AnyCaller: true},
	}, t0, e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
}

// missingLabel is a naming rule that names an attribute the corpus files
// lack, so the identify step holds every file.
func missingLabel() *naming.Spec {
	return &naming.Spec{Patient: "{(0010,4000)}", Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}
}

// fixNaming gives the env's receiver a rule every file has the parts of.
func (e *env) fixNaming() {
	e.t.Helper()
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse",
		Naming: &naming.Spec{Patient: "{PatientID}", Study: "stu-{#StudyInstanceUID}", Series: "ser-{#SeriesInstanceUID}"}},
		[]tenant.ReceiverField{tenant.FieldNaming}, e.p.now(), e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
}

// oneHeld returns the one record still held.
func (e *env) oneHeld() tenant.QuarantinedFile {
	e.t.Helper()
	var out []tenant.QuarantinedFile
	for _, q := range e.held() {
		if q.State == tenant.QuarantineHeld {
			out = append(out, q)
		}
	}
	if len(out) != 1 {
		e.t.Fatalf("%d records held, want 1", len(out))
	}
	return out[0]
}

// releasedViaDeid records the release of a held file through deidb in the
// database alone, the pipeline stopped: what is left when the file's new
// row is lost, or was never written. The release joins no reception, since
// a record made as received is never one of a receiver that de-identifies.
func (e *env) releasedViaDeid(id string) {
	e.t.Helper()
	out, err := e.store.ReleaseFile(e.ctx, tenant.Release{ID: id, Mode: tenant.ReleaseAsIs, Receiver: "deidb",
		ReceptionID: newID(), Now: e.p.now()}, e.audit(), nil)
	if err != nil || out.ReleaseReception != "" || out.ReleaseReceiver != "deidb" {
		e.t.Fatalf("the release joined %q through %q: %v", out.ReleaseReception, out.ReleaseReceiver, err)
	}
}

// archivedOnlyByDeid waits for a reception of deidb that archived the one
// file, and fails when the file is gone, or when anything archived holds a
// value of the original.
func (e *env) archivedOnlyByDeid(t *testing.T, path string) {
	t.Helper()
	var r tenant.Reception
	e.waitFor("every reception to end", 3*time.Second, func() bool {
		ended, found := true, false
		for _, x := range e.receptions() {
			ended = ended && x.State.Ended()
			if x.Receiver == "deidb" {
				r, found = x, true
			}
		}
		if there, err := e.p.area.Exists(path); ended && !found && (err != nil || !there || e.incomingFiles() == 0) {
			t.Fatalf("the released file left the incoming area without deidb (%v); archived as received: %v", err, e.dataKeys("main"))
		}
		return ended && found
	})
	if !done(r) || r.Counts.FilesArchived != 1 {
		t.Fatalf("the reception of deidb: %s %+v, want the file archived", r.State, r.Counts)
	}
	noOriginal(t, e, r)
	if keys := e.dataKeys("main"); len(keys) != 1 {
		t.Errorf("the storage holds %d files, want the de-identified one alone", len(keys))
	}
}

// TestAnOlderReleaseLeavesALaterOneStanding guards a file held twice under
// one place: released into a reception that held it again and ended, then
// released from the second record through a receiver that de-identifies,
// which joins nothing, and its new row lost. The first release's reception
// ended, which says nothing of the second: the file is checked as its
// latest release, and archived de-identified.
func TestAnOlderReleaseLeavesALaterOneStanding(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address, naming: missingLabel(), deid: &deidOptions{asReceived: true}})
		e.addDeidReceiver()
		e.send(studyFiles[0])
		e.settle(1)
		first := e.oneHeld()
		e.clock.Advance(time.Minute)
		if out, err := e.p.Release(e.ctx, tenant.Release{ID: first.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil); err != nil || out.ReleaseReception == "" {
			t.Fatalf("the first release joined %q: %v", out.ReleaseReception, err)
		}
		e.settle(2)
		second := e.oneHeld()
		if second.ID == first.ID || second.Incoming != first.Incoming {
			t.Fatalf("held again as %s at %q, want another record at %q", second.ID, second.Incoming, first.Incoming)
		}
		e.clock.Advance(time.Minute)
		e.stop()
		e.releasedViaDeid(second.ID)
		e.fixNaming()
		e.start()
		e.archivedOnlyByDeid(t, first.Incoming)
	})
}

// TestADiscardLeavesALaterReleaseStanding guards a file held out of a
// reception that failed and was discarded, then released through a
// receiver that de-identifies, its new row lost: the discard kept the held
// file, so it does not let go of it at the next start either. Nor when the
// server's clock was set back between, which dates the file as it first
// came after its release.
func TestADiscardLeavesALaterReleaseStanding(t *testing.T) {
	for name, then := range map[string]time.Duration{"later": time.Minute, "the clock set back": -time.Hour} {
		t.Run(name, func(t *testing.T) { discardThenRelease(t, then) })
	}
}

// discardThenRelease is TestADiscardLeavesALaterReleaseStanding, the clock
// moved by then between the discard and the release.
func discardThenRelease(t *testing.T, then time.Duration) {
	t.Helper()
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address, deid: &deidOptions{asReceived: true}})
		e.addDeidReceiver()
		e.send(studyFiles[0])
		e.recorded()
		r := e.receptions()[0]
		f := e.received(r.ID)
		q := tenant.QuarantinedFile{ID: newID(), Reason: tenant.QuarantineBadLabel,
			Details:  map[string]string{"label": "patient", "fault": tenant.FaultMissing, "attribute": "(0010,4000)"},
			Receiver: r.Receiver, ReceptionID: r.ID, Caller: f.Caller, Size: f.Size, SHA256: f.SHA256, Incoming: f.Incoming, ContentKept: true,
			SOPInstanceUID: f.SOPInstanceUID, SOPClassUID: f.SOPClassUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID,
			TransferSyntaxUID: f.TransferSyntaxUID, Quarantined: e.p.now()}
		if _, err := e.store.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Second)
		if _, err := e.store.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: r.State, Event: reception.Fail, At: e.p.now(),
			Failure: "the storage did not answer"}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := e.store.DiscardReception(e.ctx, r.ID, "not wanted", e.p.now(), e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(then)
		e.releasedViaDeid(q.ID)
		e.start()
		e.archivedOnlyByDeid(t, f.Incoming)
	})
}

// received returns the one received file of a reception.
func (e *env) received(id string) tenant.ReceivedFile {
	e.t.Helper()
	var out []tenant.ReceivedFile
	if err := e.p.eachReceived(e.ctx, id, func(f tenant.ReceivedFile) error { out = append(out, f); return nil }); err != nil {
		e.t.Fatal(err)
	}
	if len(out) != 1 {
		e.t.Fatalf("%d received files, want 1", len(out))
	}
	return out[0]
}

// TestAReleaseOfAFileHeldLaterIsFoundAtStart guards a file held by a step
// of its reception, not when it arrived, and released through another
// receiver, one that de-identifies, with no new row: stopped before its
// check (a landed name), or its row lost (a recorded one). The next start
// checks it by the receiver its release named, never by the one it first
// came to, which would archive it with its identifiers now that its naming
// rule was mended.
func TestAReleaseOfAFileHeldLaterIsFoundAtStart(t *testing.T) {
	for name, landedName := range map[string]bool{"stopped before its check": true, "its row lost": false} {
		t.Run(name, func(t *testing.T) {
			onEachDatabase(t, func(t *testing.T, address string) {
				e := newEnv(t, envOptions{postgres: address, naming: missingLabel(), deid: &deidOptions{asReceived: true}})
				e.addDeidReceiver()
				e.send(studyFiles[0])
				e.settle(1)
				q := e.oneHeld()
				e.clock.Advance(time.Minute)
				e.stop()
				e.releasedViaDeid(q.ID)
				if landedName {
					e.landedAgain(q.Incoming)
				}
				e.fixNaming()
				e.start()
				e.archivedOnlyByDeid(t, q.Incoming)
			})
		})
	}
}

// landedAgain gives a recorded file its landed name, as a release does
// before it is recorded; the pipeline is stopped.
func (e *env) landedAgain(path string) {
	e.t.Helper()
	name := filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path))
	if err := os.Rename(name, name+".new"); err != nil {
		e.t.Fatal(err)
	}
}

// TestAReleasedFileOfAJobIsNotLetGoAtStart guards the same release of a
// file an import or a transfer handed in, stopped before its check: the
// job was told the file was received and does not hand it in again, so the
// landed file is its only copy, checked as its release.
func TestAReleasedFileOfAJobIsNotLetGoAtStart(t *testing.T) {
	for _, rcv := range []tenant.Receiver{
		{Name: "folder", Type: tenant.ReceiverImport, Import: tenant.ImportReceiver{Root: "r", Layout: importpath.Pattern,
			Pattern: "^(?P<subject>[^/]+)/", UnitDepth: 1},
			Naming: &naming.Spec{Patient: "{subject}", Study: "{StudyInstanceUID}", Series: "{SeriesInstanceUID}"}},
		{Name: "xfer", Type: tenant.ReceiverJob},
	} {
		t.Run(rcv.Name, func(t *testing.T) {
			onEachDatabase(t, func(t *testing.T, address string) {
				e := newEnv(t, envOptions{postgres: address, manual: true, deid: &deidOptions{asReceived: true}})
				e.addDeidReceiver()
				rcv.Enabled, rcv.Storage, rcv.QuietPeriod, rcv.MaxOpenTime, rcv.MaxFileBytes = true, "main", 5*time.Second, time.Minute, 1<<30
				if _, err := e.store.CreateReceiver(e.ctx, rcv, t0, e.audit(), nil); err != nil {
					t.Fatal(err)
				}
				b := corpus(t, studyFiles[0])
				f := e.recordedWithNoRow(rcv.Name, b)
				study, series, inst := fileUIDs(t, b)
				q := tenant.QuarantinedFile{ID: newID(), Reason: tenant.QuarantineBadLabel,
					Details:  map[string]string{"label": "patient", "fault": tenant.FaultMissing, "attribute": "(0010,4000)"},
					Receiver: rcv.Name, Size: f.Size, SHA256: f.SHA256, Incoming: f.Path, ContentKept: true,
					SOPInstanceUID: inst, StudyUID: study, SeriesUID: series, Quarantined: e.p.now()}
				if _, err := e.store.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil); err != nil {
					t.Fatal(err)
				}
				e.clock.Advance(time.Minute)
				e.releasedViaDeid(q.ID)
				e.landedAgain(f.Path)
				e.restart()
				e.archivedOnlyByDeid(t, f.Path)
			})
		})
	}
}

// TestACopyArchivedInTheOtherFormIsHeld guards a file with no row whose
// instance the archive holds in the other form than the file's receiver
// archives: as received where the receiver de-identifies, de-identified
// where it archives as received. What the archive holds is not what the
// sender was promised, so the file is not removed, and archiving it beside
// the other would link the two, so it is held, its bytes kept and its
// record protected, once however many starts follow.
func TestACopyArchivedInTheOtherFormIsHeld(t *testing.T) {
	for _, c := range []struct{ name, first, then, cause string }{
		{"archived de-identified, sent as received", "deidb", "dimse", "no_profile"},
		{"archived as received, sent to be de-identified", "dimse", "deidb", "recorded_as_received"},
	} {
		t.Run(c.name, func(t *testing.T) {
			onEachDatabase(t, func(t *testing.T, address string) {
				e := newEnv(t, envOptions{postgres: address, deid: &deidOptions{asReceived: true}})
				e.addDeidReceiver()
				b := corpus(t, studyFiles[0])
				e.sendTo(c.first, "SCANNER", b)
				if rs := e.settle(1); !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
					t.Fatalf("reception %+v", rs[0])
				}
				e.waitFor("the copy to go", time.Second, func() bool { return e.incomingFiles() == 0 })
				e.stop()
				path := incoming.PathOf(c.then, incoming.NewID())
				e.putBackCopy(path, b)
				for range 2 {
					e.start()
					if got, err := e.readIncoming(path); err != nil || string(got) != string(b) {
						t.Fatalf("the file sent to %s is gone, though the archive holds its other form only: %v", c.then, err)
					}
					q := e.oneHeld()
					if q.Reason != tenant.QuarantineDeidFailed || q.Details["cause"] != c.cause || !q.ContentKept || !q.Deidentified ||
						q.Receiver != c.then || q.SOPInstanceUID == uidOf(t, b) {
						t.Fatalf("held %+v, want deid_failed, %s, protected, its bytes kept", q, c.cause)
					}
					if rs := e.receptions(); len(rs) != 1 {
						t.Fatalf("%d receptions, want the first alone", len(rs))
					}
					e.stop()
				}
			})
		})
	}
}

// TestASecondCopyServesARowWhoseFileIsGone guards a reception whose row
// names a place with no file, a second copy of the same file having come
// since: a database put back to when the row was new, after the file was
// removed and sent again. Recorded already, the copy has no row of its own,
// and it is the only one there is: it serves the row, and is archived.
func TestASecondCopyServesARowWhoseFileIsGone(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		e.send(studyFiles[0])
		e.recorded()
		f := e.received(e.receptions()[0].ID)
		e.dropIncoming(f.Incoming)
		e.putBackCopy(incoming.PathOf("dimse", incoming.NewID()), corpus(t, studyFiles[0]))
		e.start()
		e.settle(1)
		e.servedAndArchived(t, sentMap(t, studyFiles[0]))
	})
}

// TestAFileAJobHandsInAgainServesARowWhoseFileIsGone guards the same of a
// file a job hands in again, whose row is written before it is answered.
func TestAFileAJobHandsInAgainServesARowWhoseFileIsGone(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address})
		if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true, Storage: "main",
			QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(2 * time.Second)
		b := corpus(t, studyFiles[0])
		e.transfer(b)
		f := e.received(e.receptions()[0].ID)
		e.dropIncoming(f.Incoming)
		e.transfer(b)
		if n := e.incomingFiles(); n != 1 {
			t.Errorf("%d files in the incoming area, want the copy handed in again", n)
		}
		// A third copy, the row's own file there now, is let go.
		e.transfer(b)
		if n := e.incomingFiles(); n != 1 {
			t.Errorf("%d files in the incoming area after a third copy, want 1", n)
		}
		e.settle(1)
		e.servedAndArchived(t, sentMap(t, studyFiles[0]))
	})
}

// transfer hands b to the receiver of type job "xfer", as a transfer does.
func (e *env) transfer(b []byte) {
	e.t.Helper()
	if out := e.p.AcceptTransfer(e.ctx, Arrival{Receiver: "xfer", Body: bytesReader(b)}); out.Status != Received {
		e.t.Fatalf("outcome %v (%s)", out.Status, out.Reason)
	}
}

// dropIncoming removes a recorded file from the disk alone.
func (e *env) dropIncoming(path string) {
	e.t.Helper()
	if err := os.Remove(filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path))); err != nil {
		e.t.Fatal(err)
	}
}

// servedAndArchived requires the one reception to have archived the file
// sent, with nothing held and no copy left.
func (e *env) servedAndArchived(t *testing.T, want map[string][]byte) {
	t.Helper()
	rs := e.receptions()
	if len(rs) != 1 || !done(rs[0]) || rs[0].Counts.FilesArchived != 1 || len(e.held()) != 0 {
		t.Fatalf("receptions %+v, held %+v; want the file archived by the one reception", rs, e.held())
	}
	checkArchive(t, e, rs[0], want)
	e.waitFor("the copy and any mark to go", time.Second, func() bool { return e.incomingFiles() == 0 && e.incomingMarks() == 0 })
}

// shortStorage is a storage that lost its objects, or does not answer, as
// Stat sees it.
type shortStorage struct {
	blob.Store
	err error
}

func (s shortStorage) Stat(context.Context, string) (blob.Info, error) { return blob.Info{}, s.err }

// TestACopyIsKeptWhileTheStorageDoesNotShowItsObject guards the last thing
// asked before a copy of an archived file is removed: that the object is on
// the storage. While it is missing, or the storage does not answer, the
// copy stays as it is and the start goes on; once the object is there, the
// next start removes the copy.
func TestACopyIsKeptWhileTheStorageDoesNotShowItsObject(t *testing.T) {
	e := newEnv(t, envOptions{})
	e.send("MR_small.dcm")
	e.settle(1)
	e.stop()
	path := incoming.PathOf("dimse", incoming.NewID())
	b := corpus(t, "MR_small.dcm")
	e.putBackCopy(path, b)
	for name, err := range map[string]error{
		"missing":   fault.New(fault.NotFound, "no object"),
		"no answer": fault.New(fault.Unavailable, "no answer"),
	} {
		e.wrap = func(s blob.Store) blob.Store { return shortStorage{s, err} }
		e.start()
		if got, err := e.readIncoming(path); err != nil || string(got) != string(b) {
			t.Fatalf("%s: the copy is gone: %v", name, err)
		}
		if len(e.receptions()) != 1 || len(e.held()) != 0 {
			t.Errorf("%s: %d receptions, %d held, want the copy left as it is", name, len(e.receptions()), len(e.held()))
		}
		e.stop()
	}
	e.wrap = nil
	e.start()
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files stay in the incoming area once the object is there", n)
	}
}

// TestADeletedOriginalIsNotKeptForItsOtherForm guards a file with no row
// that a delete removed as received, its de-identified form left: it is
// held as was_deleted with nothing of it kept, not for a person with its
// bytes because the archive holds the other form.
func TestADeletedOriginalIsNotKeptForItsOtherForm(t *testing.T) {
	b := corpus(t, studyFiles[0])
	e := newEnv(t, envOptions{deid: &deidOptions{asReceived: true}, db: func(p tenant.Pipeline) tenant.Pipeline { return deletedInstance{p, uidOf(t, b)} }})
	e.addDeidReceiver()
	e.sendTo("deidb", "SCANNER", b)
	if rs := e.settle(1); !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
		t.Fatalf("reception %+v", rs[0])
	}
	e.waitFor("the copy to go", time.Second, func() bool { return e.incomingFiles() == 0 })
	e.stop()
	e.putBackCopy(incoming.PathOf("dimse", incoming.NewID()), b)
	e.start()
	e.settle(2)
	if q := e.oneHeld(); q.Reason != tenant.QuarantineWasDeleted || q.ContentKept {
		t.Errorf("held %+v, want was_deleted with no bytes kept", q)
	}
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files stay in the incoming area", n)
	}
}

// TestALandedFileThatCannotBeReadDoesNotStopTheStart guards the tenant
// against one file the disk does not give: it is kept, and the start goes
// on; once it can be read, the next start archives it.
func TestALandedFileThatCannotBeReadDoesNotStopTheStart(t *testing.T) {
	if os.Getuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("file modes do not keep this user from reading")
	}
	e := newEnv(t, envOptions{manual: true})
	f := e.recordedWithNoRow("dimse", corpus(t, "MR_small.dcm"))
	e.landedAgain(f.Path)
	name := filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(f.Path)) + ".new"
	if err := os.Chmod(name, 0); err != nil {
		t.Fatal(err)
	}
	e.restart()
	if len(e.receptions()) != 0 || e.incomingFiles() != 1 {
		t.Fatalf("%d receptions, %d files, want the unreadable file kept alone", len(e.receptions()), e.incomingFiles())
	}
	if err := os.Chmod(name, 0o600); err != nil {
		t.Fatal(err)
	}
	e.stop()
	e.start()
	if rs := e.settle(1); rs[0].Counts.FilesArchived != 1 {
		t.Errorf("reception %+v, want the file archived once it can be read", rs[0])
	}
}
