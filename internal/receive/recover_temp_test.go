// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/incoming"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// beingWritten writes b at a receiver as a file still being written: its
// first name, the one a power loss that undid its rename leaves where the
// rename is not known durable (Windows). It returns the name's full path.
func (e *env) beingWritten(receiver string, b []byte) string {
	e.t.Helper()
	id := incoming.NewID()
	dir := filepath.Join(e.cfg.IncomingRoot, "lab", receiver, id[:2])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		e.t.Fatal(err)
	}
	name := filepath.Join(dir, id+".tmp")
	if err := os.WriteFile(name, b, 0o600); err != nil {
		e.t.Fatal(err)
	}
	return name
}

// TestAFileWhoseRenameMayHaveBeenUndoneIsHeldAtStart guards a start on a
// system where a power loss can undo the rename an acknowledged file was
// given before its sender was answered (Windows): a file found under its
// first name is neither removed nor archived. Removing it would lose a file
// whose sender was told it was kept; archiving it would put an image in the
// archive that may be cut short, since a file cut between two elements
// (here just before its Pixel Data) reads as whole DICOM. Each is held as
// landing_unfinished with its bytes, whole, cut in half or cut at an
// element, and a second start holds nothing twice.
func TestAFileWhoseRenameMayHaveBeenUndoneIsHeldAtStart(t *testing.T) {
	onEachDatabase(t, func(t *testing.T, address string) {
		e := newEnv(t, envOptions{postgres: address, manual: true, keepTemps: true})
		unfinished := unfinishedFiles(t)
		names := map[string][]byte{}
		for _, b := range unfinished {
			names[e.beingWritten("dimse", b)] = b
		}
		e.restart()
		held := e.held()
		if len(held) != 3 {
			t.Fatalf("held %+v, want the three files", held)
		}
		for _, q := range held {
			b, err := e.readIncoming(q.Incoming)
			if q.Reason != tenant.QuarantineLandingUnfinished || !q.ContentKept || err != nil || !bytes.Equal(b, names[e.tempPath(q.Incoming)]) {
				t.Errorf("held %s, kept %v, %d bytes (%v); want landing_unfinished with the bytes found", q.Reason, q.ContentKept, len(b), err)
			}
		}
		for name := range names {
			if _, err := os.Stat(name); !os.IsNotExist(err) {
				t.Errorf("%s keeps its first name: %v", filepath.Base(name), err)
			}
		}
		if rs := e.receptions(); len(rs) != 0 {
			t.Errorf("receptions %+v, want nothing archived", rs)
		}
		rep, err := e.p.Recover(e.ctx)
		if err != nil || rep.TempHeld != 0 || rep.Temp != 0 || rep.Rechecked != 0 || rep.TakenIn != 0 {
			t.Errorf("a second start: %+v, %v; want nothing found again", rep, err)
		}
		if again := e.held(); len(again) != 3 {
			t.Errorf("held %d after a second start, want the same 3", len(again))
		}
		// A crash after the record and before the rename: the file is under
		// its first name again, and the record that names it gives it its
		// recorded name, with no second hold and nothing counted missing.
		recorded := filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(held[0].Incoming))
		if err := os.Rename(recorded, e.tempPath(held[0].Incoming)); err != nil {
			t.Fatal(err)
		}
		rep, err = e.p.Recover(e.ctx)
		if err != nil || rep.TempHeld != 0 || rep.Renamed != 1 || rep.Missing != 0 {
			t.Errorf("a start after a rename undone: %+v, %v; want the file renamed by its record", rep, err)
		}
		if again := e.held(); len(again) != 3 {
			t.Errorf("held %d after a rename undone, want the same 3", len(again))
		}
		if _, err := os.Stat(recorded); err != nil {
			t.Errorf("the file is not under its recorded name again: %v", err)
		}
	})
}

// TestAReleaseOfAnUnfinishedFileChecksItAsReceived guards a release of a file
// held as landing_unfinished: it is checked as a file just received, so the
// whole one is archived and one cut inside an element is held again; one
// cut just before its Pixel Data, which reads as whole DICOM, is an image
// whose pixels never arrived and is held again too, landing_unfinished,
// no_pixel_data. Neither cut file is archived, and each keeps its bytes.
func TestAReleaseOfAnUnfinishedFileChecksItAsReceived(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, keepTemps: true})
	unfinished := unfinishedFiles(t)
	whole, half, atElement := e.beingWritten("dimse", unfinished[0]), e.beingWritten("dimse", unfinished[1]), e.beingWritten("dimse", unfinished[2])
	e.restart()
	byName := map[string]tenant.QuarantinedFile{}
	for _, q := range e.held() {
		byName[e.tempPath(q.Incoming)] = q
	}
	if len(byName) != 3 {
		t.Fatalf("held %+v, want the three files", byName)
	}
	if _, err := e.p.Release(e.ctx, tenant.Release{ID: byName[whole].ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	rs := e.settle(1)
	if !done(rs[0]) || rs[0].Counts.FilesArchived != 1 || rs[0].Counts.FilesReleased != 1 {
		t.Fatalf("the whole file's release: reception %+v, want it archived", rs[0])
	}
	for _, c := range []struct {
		name   string
		path   string
		reason tenant.QuarantineReason
		cause  string
		bytes  []byte
	}{
		{"cut inside an element", half, tenant.QuarantineNotDICOM, "", unfinished[1]},
		{"cut before its Pixel Data", atElement, tenant.QuarantineLandingUnfinished, tenant.LandingCauseNoPixelData, unfinished[2]},
	} {
		released := byName[c.path]
		if _, err := e.p.Release(e.ctx, tenant.Release{ID: released.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		var again tenant.QuarantinedFile
		e.waitFor("the "+c.name+" file to be held again or archived", 3*time.Second, func() bool {
			for _, q := range e.held() {
				if q.ReleasedFrom == released.ID {
					again = q
				}
			}
			return (again.ID != "" || len(e.receptions()) > 1) && e.p.batch.idle()
		})
		b, err := e.readIncoming(again.Incoming)
		if again.Reason != c.reason || again.Details["cause"] != c.cause || !again.ContentKept || err != nil || !bytes.Equal(b, c.bytes) {
			t.Errorf("the file %s is held again as %s %v, kept %v, %d bytes (%v); want %s %q with its %d bytes",
				c.name, again.Reason, again.Details, again.ContentKept, len(b), err, c.reason, c.cause, len(c.bytes))
		}
	}
	if rs := e.receptions(); len(rs) != 1 {
		t.Errorf("receptions %+v, want only the whole file's", rs)
	}
}

// unfinishedFiles are the files a start finds under their first name: one
// whole, one cut in half, and one cut just before its Pixel Data (the last
// element), which reads as whole DICOM.
func unfinishedFiles(t *testing.T) [][]byte {
	t.Helper()
	whole := corpus(t, studyFiles[0])
	half := corpus(t, studyFiles[1])
	half = half[:len(half)/2]
	atElement := corpus(t, studyFiles[1])
	pixels := bytes.LastIndex(atElement, []byte{0xE0, 0x7F, 0x10, 0x00})
	if pixels < 0 {
		t.Fatal("the corpus file has no Pixel Data")
	}
	return [][]byte{whole, half, atElement[:pixels]}
}

// tempPath is the full path of the first name of the file at a recorded
// incoming path.
func (e *env) tempPath(path string) string {
	return filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(path)) + ".tmp"
}

// TestAnUnfinishedFileAtAReceiverThatDeidentifiesIsHeldProtected guards the
// hold of a file found being written at a receiver that de-identifies: its
// record is protected as every hold there is, so released through a
// receiver that archives as received it is refused, and nothing holding
// the patient's name or identifier reaches the archive.
func TestAnUnfinishedFileAtAReceiverThatDeidentifiesIsHeldProtected(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, keepTemps: true, deid: &deidOptions{}})
	e.addRawReceiver()
	b := corpus(t, studyFiles[0])
	e.beingWritten("dimse", b)
	e.restart()
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineLandingUnfinished || !held[0].Deidentified ||
		held[0].SHA256 == tenant.SHA256(sha256.Sum256(b)) {
		t.Errorf("held %+v, want one landing_unfinished record made de-identified, its checksum keyed", held)
	}
	if len(held) != 1 {
		t.FailNow()
	}
	_, err := e.p.Release(e.ctx, tenant.Release{ID: held[0].ID, Mode: tenant.ReleaseAsIs, Receiver: "raw"}, e.audit(), nil)
	if fault.KindOf(err) != fault.Precondition {
		t.Errorf("a release through a receiver that archives as received answered %v, want a precondition failure", err)
	}
	time.Sleep(50 * time.Millisecond)
	e.waitFor("the pipeline to be idle", time.Second, func() bool { return e.p.batch.idle() })
	if rs := e.receptions(); len(rs) != 0 {
		t.Errorf("receptions %+v, want nothing archived", rs)
	}
	noIdentifiedObject(t, e)
}

// TestAnUnfinishedFileOfAGoneReceiverIsReleasedOnlyDeidentified guards a
// file found being written for a receiver since removed, in a tenant with
// no keys of de-identification: the receiver may have been one that
// de-identified, and the record cannot be protected, so it is marked
// de-identified and a release through a receiver that archives as received
// is refused, leaving nothing of the patient in the archive.
func TestAnUnfinishedFileOfAGoneReceiverIsReleasedOnlyDeidentified(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, keepTemps: true})
	e.beingWritten("gone", corpus(t, studyFiles[0]))
	e.restart()
	held := e.held()
	if len(held) != 1 || held[0].Reason != tenant.QuarantineLandingUnfinished || !held[0].Deidentified {
		t.Fatalf("held %+v, want one landing_unfinished record marked de-identified", held)
	}
	_, err := e.p.Release(e.ctx, tenant.Release{ID: held[0].ID, Mode: tenant.ReleaseAsIs, Receiver: "dimse"}, e.audit(), nil)
	if fault.KindOf(err) != fault.Precondition {
		t.Errorf("a release through a receiver that archives as received answered %v, want a precondition failure", err)
	}
	time.Sleep(50 * time.Millisecond)
	e.waitFor("the pipeline to be idle", time.Second, func() bool { return e.p.batch.idle() })
	if rs := e.receptions(); len(rs) != 0 {
		t.Errorf("receptions %+v, want nothing archived", rs)
	}
}

// TestAnUnfinishedFileAtAJobReceiverIsLetGo guards a file a transfer was
// handing in when the server stopped: its row is written before its job is
// answered, so the job was never told it was received and hands it in
// again, and the copy is let go rather than held.
func TestAnUnfinishedFileAtAJobReceiverIsLetGo(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, keepTemps: true})
	if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true, Storage: "main",
		QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	name := e.beingWritten("xfer", corpus(t, studyFiles[0]))
	e.restart()
	if held := e.held(); len(held) != 0 {
		t.Errorf("held %+v, want the transfer's file let go", held)
	}
	if _, err := os.Stat(name); !os.IsNotExist(err) {
		t.Errorf("the transfer's file is still under its first name: %v", err)
	}
	if n := e.incomingFiles(); n != 0 {
		t.Errorf("%d files in the incoming area, want none", n)
	}
}

// TestAWholeFileWhoseRenamesWereUndoneIsRecorded guards a file whose row
// was written, after its sync and rename, and whose renames a power loss
// then undid, leaving it under its first name: a row comes only after the
// rename, so the file is whole. It is given its recorded name and archived
// in its reception, never held beside it nor counted missing.
func TestAWholeFileWhoseRenamesWereUndoneIsRecorded(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, keepTemps: true})
	f, err := e.p.area.Land(e.ctx, "dimse", bytesReader(corpus(t, studyFiles[0])), 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.p.check(e.ctx, landed{file: f, receiver: "dimse"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.store.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{*d.received}, e.p.now(), nil); err != nil {
		t.Fatal(err)
	}
	landedName := filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(f.Path)) + ".new"
	if err := os.Rename(landedName, e.tempPath(f.Path)); err != nil {
		t.Fatal(err)
	}
	e.restart()
	if held := e.held(); len(held) != 0 {
		t.Fatalf("held %+v, want the file recorded, not held", held)
	}
	if got := e.p.Stats().MissingFiles.Load(); got != 0 {
		t.Errorf("%d files counted missing, want none", got)
	}
	rs := e.settle(1)
	if !done(rs[0]) || rs[0].Counts.FilesArchived != 1 {
		t.Errorf("reception %+v, want the file archived", rs[0])
	}
}

// TestAFileUnderItsFirstNameOfADifferentSizeIsHeldNotRecorded guards a start
// that finds a file under its first name and a row naming it with another
// size than the one recorded (a write a power loss cut short): the bytes are
// not the ones the row describes, so they are held under a path of their own
// and never archived under that row, the row's path is given to no one, the
// row is not counted as a lost file, and at a receiver of type job too the
// bytes are held, not removed.
func TestAFileUnderItsFirstNameOfADifferentSizeIsHeldNotRecorded(t *testing.T) {
	for _, receiver := range []string{"dimse", "xfer"} {
		t.Run(receiver, func(t *testing.T) {
			e := newEnv(t, envOptions{manual: true, keepTemps: true})
			if receiver == "xfer" {
				if _, err := e.store.CreateReceiver(e.ctx, tenant.Receiver{Name: "xfer", Type: tenant.ReceiverJob, Enabled: true, Storage: "main",
					QuietPeriod: 5 * time.Second, MaxOpenTime: time.Minute, MaxFileBytes: 1 << 30}, t0, e.audit(), nil); err != nil {
					t.Fatal(err)
				}
			}
			b := corpus(t, studyFiles[0])
			f, err := e.p.area.Land(e.ctx, receiver, bytesReader(b), 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			d, err := e.p.check(e.ctx, landed{file: f, receiver: receiver})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.store.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{*d.received}, e.p.now(), nil); err != nil {
				t.Fatal(err)
			}
			landedName := filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(f.Path)) + ".new"
			if err := os.Remove(landedName); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(e.tempPath(f.Path), b[:len(b)/2], 0o600); err != nil {
				t.Fatal(err)
			}
			e.restart()
			held := e.held()
			if len(held) != 1 || held[0].Reason != tenant.QuarantineLandingUnfinished || !held[0].ContentKept || held[0].Size != int64(len(b)/2) {
				t.Fatalf("held %+v, want the cut file held as landing_unfinished with its bytes", held)
			}
			if held[0].Incoming == f.Path {
				t.Errorf("the cut file is held at the path %s the row names", f.Path)
			}
			if got, err := e.readIncoming(held[0].Incoming); err != nil || len(got) != len(b)/2 {
				t.Errorf("the held bytes: %d, %v; want the cut file", len(got), err)
			}
			if _, err := os.Stat(filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(f.Path))); !os.IsNotExist(err) {
				t.Errorf("the row's path holds a file: %v", err)
			}
			if got := e.p.Stats().MissingFiles.Load(); got != 0 {
				t.Errorf("%d files counted missing, want none: the file is held, not lost", got)
			}
			for _, r := range e.receptions() {
				if r.Counts.FilesArchived != 0 {
					t.Errorf("reception %+v, want nothing archived from a file of another size", r)
				}
			}
		})
	}
}

// TestAHeldFileUnderItsFirstNameOfADifferentSizeIsNotRenamed guards a start
// after a crash between a quarantine record and the rename it names, where
// the file under its first name is not the size the record holds: it is not
// given the record's name as the file the record describes. It stays under
// its first name with its bytes, for a person, and nothing is held twice.
func TestAHeldFileUnderItsFirstNameOfADifferentSizeIsNotRenamed(t *testing.T) {
	e := newEnv(t, envOptions{manual: true, keepTemps: true})
	e.beingWritten("dimse", unfinishedFiles(t)[0])
	e.restart()
	held := e.held()
	if len(held) != 1 {
		t.Fatalf("held %+v, want the one file", held)
	}
	recorded := filepath.Join(e.cfg.IncomingRoot, "lab", filepath.FromSlash(held[0].Incoming))
	b, err := os.ReadFile(recorded)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(recorded); err != nil {
		t.Fatal(err)
	}
	temp := e.tempPath(held[0].Incoming)
	if err := os.WriteFile(temp, b[:len(b)/2], 0o600); err != nil { // #nosec G703 -- a path under the test's own directory.
		t.Fatal(err)
	}
	rep, err := e.p.Recover(e.ctx)
	if err != nil || rep.Renamed != 0 || rep.TempHeld != 0 {
		t.Fatalf("a start with a cut file under its first name: %+v, %v; want it left, not renamed", rep, err)
	}
	if _, err := os.Stat(recorded); !os.IsNotExist(err) {
		t.Errorf("the cut file was given the record's name: %v", err)
	}
	if got, err := os.ReadFile(temp); err != nil || len(got) != len(b)/2 {
		t.Errorf("the cut file under its first name: %d bytes, %v; want it kept as found", len(got), err)
	}
	if again := e.held(); len(again) != 1 {
		t.Errorf("held %d records, want the one", len(again))
	}
}
