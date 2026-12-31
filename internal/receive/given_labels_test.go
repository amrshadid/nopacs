// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"bytes"
	"context"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/go-dicom/dataelem"
	"github.com/amrshadid/go-dicom/dataset"
	"github.com/amrshadid/go-dicom/tag"

	"github.com/amrshadid/nopacs/internal/core/naming"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/receive/header"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// newGivenEnv returns an env whose receiver de-identifies, shifting the Study
// Date by the patient, and accepts given labels.
func newGivenEnv(t *testing.T, opts envOptions) *env {
	t.Helper()
	opts.deid = &deidOptions{doc: shiftingProfile()}
	e := newEnv(t, opts)
	e.acceptGivenLabels("dimse", true)
	return e
}

// otherPersonHeld requires n files held as another person's, their details
// saying that alone, and their bytes kept.
func (e *env) otherPersonHeld(n int) []tenant.QuarantinedFile {
	e.t.Helper()
	var held []tenant.QuarantinedFile
	for _, q := range e.held() {
		if q.State == tenant.QuarantineHeld {
			held = append(held, q)
		}
	}
	if len(held) != n {
		e.t.Fatalf("%d files held, want %d: %+v", len(held), n, held)
	}
	for _, q := range held {
		if q.Reason != tenant.QuarantineDeidFailed || len(q.Details) != 1 || q.Details["cause"] != patientMismatch || !q.ContentKept {
			e.t.Fatalf("held as %s %v, want deid_failed for %s alone, its bytes kept", q.Reason, q.Details, patientMismatch)
		}
	}
	return held
}

// patientDigest returns the identity the prepared patient's record keeps.
func (e *env) patientDigest(id string) string {
	e.t.Helper()
	d, found, err := e.store.PreparedPatientIdentity(e.ctx, id)
	if err != nil || !found {
		e.t.Fatalf("the prepared patient's identity: found %v, %v", found, err)
	}
	return d
}

// datesOf returns the Study Date of each archived instance, by its original UID.
func datesOf(t *testing.T, e *env, uids ...string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, r := range e.receptions() {
		for _, u := range uids {
			if d, ok := archivedDate(t, e, r, u); ok {
				out[u] = d
			}
		}
	}
	return out
}

// TestAPreparedStudyIsDeidentifiedAsAnyOther guards a prepared study at a
// receiver that de-identifies and accepts given labels: it is archived under
// the labels and ids it was prepared with, found by the digest of its original
// UID, and the profile did to it what it does to a study nobody prepared. Two
// studies of one person under one given label, and a third the rule names, have
// one date shift. Nothing original is left in the tenant's database, storage,
// working files or log, not the UIDs nor the Patient IDs, a file held for being
// another person's included, but for that file's own bytes.
func TestAPreparedStudyIsDeidentifiedAsAnyOther(t *testing.T) {
	dir := t.TempDir()
	e := newEnvAt(t, dir, t0, envOptions{manual: true, deid: &deidOptions{doc: shiftingProfile()}})
	e.acceptGivenLabels("dimse", true)
	var logged logLines
	e.cfg.Logger = slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.restart()
	const one, two, three = "2.25.7700110", "2.25.7700120", "2.25.7700130"
	s1, s2 := e.prepare("cohort-7", "visit-1", one), e.prepare("cohort-7", "", two)
	for i, u := range []string{one, two, three} {
		e.sendBytes(identifiedAs(t, u, u+"1", u+"2", "PID-77001-X", ""), Received)
		e.settle(i + 1)
	}
	e.archivedAt("cohort-7", "visit-1", remapped(one), s1.PatientID, s1.ID)
	if got, err := e.store.CatalogLabels(e.ctx, remapped(two), nil); err != nil || got.Study == nil || got.Study.PatientLabel != "cohort-7" ||
		got.Study.StudyLabel == "" {
		t.Errorf("the study given its patient's label alone: %+v, %v", got.Study, err)
	}
	if s, err := e.store.PreparedStudy(e.ctx, s2.ID); err != nil || s.State != tenant.PreparedFilled || s.PatientID != s1.PatientID {
		t.Errorf("the second study's record is %+v, %v", s, err)
	}
	if got, err := e.store.CatalogLabels(e.ctx, remapped(three), nil); err != nil || got.Study == nil || got.Study.PatientLabel == "cohort-7" {
		t.Errorf("the study nobody prepared: %+v, %v; want the rule's labels", got.Study, err)
	}
	dates := datesOf(t, e, one+"2", two+"2", three+"2")
	b := identifiedAs(t, one, one+"1", one+"2", "PID-77001-X", "")
	h, err := header.Read(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	original, _ := h.Lookup(0x00080020)
	if len(dates) != 3 || dates[one+"2"] != dates[two+"2"] || dates[one+"2"] != dates[three+"2"] || dates[one+"2"] == original || dates[one+"2"] == "" {
		t.Errorf("the study dates are %v of %s, want one shift of all three", dates, original)
	}
	originals := []string{one, two, three, "PID-77001-X", "PID-88002-Y"}
	holdsNone(t, dir, false, originals)
	e.sendBytes(identifiedAs(t, one, one+"3", one+"4", "PID-88002-Y", ""), Received)
	e.settle(4)
	e.otherPersonHeld(1)
	// The held file keeps its original bytes; everything around it does not.
	holdsNone(t, dir, true, originals)
	for _, v := range originals {
		if bytes.Contains(logged.bytes(), []byte(v)) {
			t.Errorf("the log holds %s", v)
		}
	}
}

// logLines collects what the pipeline logs, from any goroutine.
type logLines struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logLines) bytes() []byte {
	l.mu.Lock()
	defer l.mu.Unlock()
	return bytes.Clone(l.buf.Bytes())
}

// holdsNone requires that no file under dir holds one of values, but for DICOM
// files when they are left out. It fails when it read no database.
func holdsNone(t *testing.T, dir string, noDICOM bool, values []string) {
	t.Helper()
	databases := 0
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if runtime.GOOS == "windows" && strings.HasSuffix(path, "-shm") {
			// SQLite's index of the write-ahead log, locked while the database is
			// open there; it holds page numbers, and the log itself is read.
			return nil
		}
		b, err := os.ReadFile(path) // #nosec G304 G122 -- a file of the test's own directory.
		if err != nil {
			return err
		}
		if bytes.HasPrefix(b, []byte("SQLite format 3")) {
			databases++
		}
		if noDICOM && len(b) > 132 && string(b[128:132]) == "DICM" {
			return nil
		}
		for _, v := range values {
			if bytes.Contains(b, []byte(v)) {
				t.Errorf("%s holds %s", path, v)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if databases == 0 {
		t.Fatalf("no database under %s", dir)
	}
}

// TestFilesOfAnotherPersonAreHeld guards a prepared patient against files of
// another person, compared by identity and never by label: a file of the same
// study, in the reception that fills it or in a later one, and another study
// prepared under the patient. Another issuer of the same Patient ID, and none
// where the first files named one, are another identity. What was archived
// stays, a release holds the file again, and the patient keeps its identity.
func TestFilesOfAnotherPersonAreHeld(t *testing.T) {
	const pid = "PID-77001-X"
	mine := func(study, series, inst string) []byte { return identifiedAs(t, study, series, inst, pid, "HOSP_A") }
	for _, c := range []struct {
		what  string
		later bool
		file  []byte
	}{
		{"another Patient ID in one series", false, identifiedAs(t, "2.25.10", "2.25.11", "2.25.112", "PID-99", "HOSP_A")},
		{"another Patient ID in another series", false, identifiedAs(t, "2.25.10", "2.25.12", "2.25.121", "PID-99", "HOSP_A")},
		{"another Patient ID later in the study", true, identifiedAs(t, "2.25.10", "2.25.12", "2.25.121", "PID-99", "HOSP_A")},
		{"another Patient ID in another study", true, identifiedAs(t, "2.25.20", "2.25.21", "2.25.211", "PID-99", "HOSP_A")},
		{"another issuer in another study", true, identifiedAs(t, "2.25.20", "2.25.21", "2.25.211", pid, "HOSP_B")},
		{"no issuer in another study", true, identifiedAs(t, "2.25.20", "2.25.21", "2.25.211", pid, "")},
		{"no issuer later in the study", true, identifiedAs(t, "2.25.10", "2.25.12", "2.25.121", pid, "")},
	} {
		t.Run(c.what, func(t *testing.T) {
			e := newGivenEnv(t, envOptions{})
			s := e.prepare("cohort-7", "visit-1", "2.25.10")
			e.prepare("cohort-7", "visit-2", "2.25.20")
			e.sendBytes(mine("2.25.10", "2.25.11", "2.25.111"), Received)
			settled := 1
			if c.later {
				e.settle(settled)
				settled++
			}
			e.sendBytes(c.file, Received)
			e.settle(settled)
			held := e.otherPersonHeld(1)
			if got := e.archivedAt("cohort-7", "visit-1", remapped("2.25.10"), s.PatientID, s.ID); got.Instances != 1 {
				t.Errorf("%d instances archived, want the first person's one", got.Instances)
			}
			digest := e.patientDigest(s.PatientID)
			e.releaseAll(held)
			e.settle(settled + 1)
			e.otherPersonHeld(1)
			if got := e.patientDigest(s.PatientID); got != digest || digest == "" {
				t.Errorf("the patient's identity went from %q to %q", digest, got)
			}
		})
	}
}

// TestTwoStudiesOfANewPreparedPatientAtOnce guards two receptions that both
// found a prepared patient with no files and no identity, and stand at their
// commits: of one person, both are archived under the one patient; of two, the
// first to commit makes the patient its own and the other's files are held.
func TestTwoStudiesOfANewPreparedPatientAtOnce(t *testing.T) {
	for _, c := range []struct {
		what, second string
		archived     int
	}{{"one person", "PID-1", 2}, {"two people", "PID-2", 1}} {
		t.Run(c.what, func(t *testing.T) {
			g := newGate(t, "archive.before-commit")
			e := newGivenEnv(t, envOptions{hook: g.hook})
			s := e.prepare("cohort-7", "visit-1", "2.25.10")
			e.prepare("cohort-7", "visit-2", "2.25.20")
			e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
			g.wait(e, 0)
			e.sendBytes(identifiedAs(t, "2.25.20", "2.25.21", "2.25.211", c.second, ""), Received)
			g.wait(e, 1)
			g.open[0]()
			e.waitReal("the first commit", time.Second, func() bool {
				_, err := e.store.CatalogStudy(e.ctx, "cohort-7", "visit-1")
				return err == nil
			})
			digest := e.patientDigest(s.PatientID)
			g.open[1]()
			e.settle(2)
			e.archivedAt("cohort-7", "visit-1", remapped("2.25.10"), s.PatientID, s.ID)
			e.otherPersonHeld(2 - c.archived)
			if c.archived == 2 {
				e.archivedAt("cohort-7", "visit-2", remapped("2.25.20"), s.PatientID, "")
				if d := datesOf(t, e, "2.25.111", "2.25.211"); d["2.25.111"] == "" || d["2.25.111"] != d["2.25.211"] {
					t.Errorf("one person's dates are %v, want one shift", d)
				}
			}
			if got := e.patientDigest(s.PatientID); got != digest || digest == "" {
				t.Errorf("the patient's identity went from %q to %q", digest, got)
			}
		})
	}
}

// TestAPatientTakenIsSeenBeforeThePut guards the look before anything is put
// on the storage: once another reception made the prepared patient another
// person's, the files that were judged before it leave no object there.
func TestAPatientTakenIsSeenBeforeThePut(t *testing.T) {
	g := newGate(t, "archive.before-deid")
	var puts atomic.Int32
	e := newGivenEnv(t, envOptions{hook: func(p string) {
		if p == "archive.before-put" {
			puts.Add(1)
		}
		g.hook(p)
	}})
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.prepare("cohort-7", "visit-2", "2.25.20")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	g.wait(e, 0)
	e.sendBytes(identifiedAs(t, "2.25.20", "2.25.21", "2.25.211", "PID-2", ""), Received)
	g.wait(e, 1)
	g.open[0]()
	e.waitReal("the first commit", time.Second, func() bool {
		_, err := e.store.CatalogStudy(e.ctx, "cohort-7", "visit-1")
		return err == nil
	})
	g.open[1]()
	e.settle(2)
	e.otherPersonHeld(1)
	if got := puts.Load(); got != 1 {
		t.Errorf("%d files put, want the first person's alone", got)
	}
}

// TestTheFirstCommitKeepsTheIdentities guards what a crash can leave: at the
// moment the commit that archives a study's first files is done, before the
// reception does anything more, the study's identity is sealed and the
// prepared patient's is kept; and a commit that failed left neither.
func TestTheFirstCommitKeepsTheIdentities(t *testing.T) {
	var e *env
	var s tenant.PreparedStudy
	var seen atomic.Int32
	look := func(want bool, when string) {
		_, state, err := e.p.studySeal(e.ctx, remapped("2.25.10"), tenant.StudyIdentityNamed)
		digest, _, err2 := e.store.PreparedPatientIdentity(e.ctx, s.PatientID)
		if err != nil || err2 != nil || (state == sealOpened) != want || (digest != "") != want {
			t.Errorf("%s: the study's seal is %v (%v), the patient's identity %q (%v); want them kept %v", when, state, err, digest, err2, want)
		}
		seen.Add(1)
	}
	e = newGivenEnv(t, envOptions{hook: func(p string) {
		switch p {
		case "archive.before-commit":
			look(false, "before the commit")
		case "archive.after-commit":
			look(true, "after the commit")
		}
	}})
	s = e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	e.archivedAt("cohort-7", "visit-1", remapped("2.25.10"), s.PatientID, s.ID)
	if seen.Load() != 2 {
		t.Errorf("looked %d times, want before and after one commit", seen.Load())
	}
}

// TestACommitTriedAgainKeepsTheIdentity guards a retry: the commit fails, the
// step runs again, and the patient has the identity of the files archived.
func TestACommitTriedAgainKeepsTheIdentity(t *testing.T) {
	db := &faultyDB{}
	e := newGivenEnv(t, envOptions{db: func(p tenant.Pipeline) tenant.Pipeline { db.Pipeline = p; return db }})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	db.commitFails.Store(1)
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	e.archivedAt("cohort-7", "visit-1", remapped("2.25.10"), s.PatientID, s.ID)
	want, err := identityDigest(testDeidKeys.UID, s.PatientID, naming.PatientIdentity{PatientID: "PID-1"})
	if got := e.patientDigest(s.PatientID); err != nil || got != want {
		t.Errorf("the patient's identity is %q, want %q (%v)", got, want, err)
	}
}

// TestAPreparedPatientsLaterFiles guards files that come once the study is
// archived: more of the same person's are archived under the patient, though it
// was relabeled since; and a study prepared under a patient whose files the
// naming rule put there is taken only when the rule's label is the patient's.
func TestAPreparedPatientsLaterFiles(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	e.correct(record.KindRelabel, "cohort-7", "cohort-8")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.12", "2.25.121", "PID-1", ""), Received)
	e.settle(2)
	if got := e.archivedAt("cohort-8", "visit-1", remapped("2.25.10"), s.PatientID, s.ID); got.Instances != 2 {
		t.Errorf("%d instances, want both; held %+v", got.Instances, e.held())
	}
	e.sendBytes(identifiedAs(t, "2.25.30", "2.25.31", "2.25.311", "PID-3", ""), Received)
	e.settle(3)
	got, err := e.store.CatalogLabels(e.ctx, remapped("2.25.30"), nil)
	if err != nil || got.Study == nil {
		t.Fatalf("the rule's study: %+v, %v", got, err)
	}
	made := got.Study.PatientLabel
	e.prepare(made, "visit-3", "2.25.40")
	e.prepare(made, "visit-4", "2.25.50")
	e.sendBytes(identifiedAs(t, "2.25.40", "2.25.41", "2.25.411", "PID-3", ""), Received)
	e.settle(4)
	e.archivedAt(made, "visit-3", remapped("2.25.40"), "", "")
	e.sendBytes(identifiedAs(t, "2.25.50", "2.25.51", "2.25.511", "PID-4", ""), Received)
	e.settle(5)
	e.otherPersonHeld(1)
}

// TestAMergedStudysLaterFiles guards a study whose given patient was merged
// into another for good: its later files are the study's by the identity it was
// sealed with, though the patient it is under has another person's; and a file
// of that other person is not the study's.
func TestAMergedStudysLaterFiles(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	e.prepare("cohort-7", "visit-1", "2.25.10")
	b := e.prepare("cohort-8", "visit-2", "2.25.20")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	e.sendBytes(identifiedAs(t, "2.25.20", "2.25.21", "2.25.211", "PID-2", ""), Received)
	e.settle(2)
	e.purge(e.correct(record.KindMove, "cohort-7", "cohort-8"))
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.12", "2.25.121", "PID-1", ""), Received)
	e.settle(3)
	if got := e.archivedAt("cohort-8", "visit-1", remapped("2.25.10"), b.PatientID, ""); got.Instances != 2 {
		t.Errorf("%d instances, want the later file with them; held %+v", got.Instances, e.held())
	}
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.13", "2.25.131", "PID-2", ""), Received)
	e.settle(4)
	e.otherPersonHeld(1)
}

// TestAPatientArchivedAsReceivedTakesNoDeidentifiedFile guards a prepared
// patient whose first files were archived as received: whose they were was not
// kept, so a file de-identified is not put with them on a label's word.
func TestAPatientArchivedAsReceivedTakesNoDeidentifiedFile(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{})
	e.prepare("cohort-7", "visit-1", "2.25.10")
	e.prepare("cohort-7", "visit-2", "2.25.20")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(1)
	e.archivedAt("cohort-7", "visit-1", "2.25.10", "", "")
	if _, err := e.store.UpdateReceiver(e.ctx, tenant.Receiver{Name: "dimse", Profile: testProfile, AcceptGivenLabels: true},
		[]tenant.ReceiverField{tenant.FieldNaming, tenant.FieldDeidentification, tenant.FieldAcceptGivenLabels}, t0, e.audit(), nil); err != nil {
		t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
	e.sendBytes(withUIDs(t, "2.25.20", "2.25.21", "2.25.211", "20250101"), Received)
	e.settle(2)
	e.otherPersonHeld(1)
}

// recordsLost is the tenant's database once its prepared records, and the
// identities its studies were sealed with, are gone: as one rebuilt from the
// storages alone, which hold neither.
type recordsLost struct {
	tenant.Pipeline
	lost atomic.Bool
}

func (d *recordsLost) PreparedStudy(ctx context.Context, id string) (tenant.PreparedStudy, error) {
	if d.lost.Load() {
		return tenant.PreparedStudy{}, fault.New(fault.NotFound, "no such prepared study")
	}
	return d.Pipeline.PreparedStudy(ctx, id)
}

func (d *recordsLost) PreparedPatientIdentity(ctx context.Context, id string) (string, bool, error) {
	if d.lost.Load() {
		return "", false, nil
	}
	return d.Pipeline.PreparedPatientIdentity(ctx, id)
}

// TestALaterFileWithoutTheRecordsIsHeld guards a study archived under given
// labels whose records are lost: nothing then says whose it is, so a later
// file, of the same patient even, is held and not put under the label on the
// label's word.
func TestALaterFileWithoutTheRecordsIsHeld(t *testing.T) {
	db := &recordsLost{}
	e := newGivenEnv(t, envOptions{db: func(p tenant.Pipeline) tenant.Pipeline { db.Pipeline = p; return db }})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	db.lost.Store(true)
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.12", "2.25.121", "PID-1", ""), Received)
	e.settle(2)
	e.otherPersonHeld(1)
	if got := e.archivedAt("cohort-7", "visit-1", remapped("2.25.10"), s.PatientID, s.ID); got.Instances != 1 {
		t.Errorf("%d instances, want the first alone", got.Instances)
	}
}

// TestAGivenLabelThatNamesThePatientIsHeld guards the labels a person typed:
// one that holds a value the profile removed from the file holds the file, as a
// removed value found again does, its record saying the level and the kind and
// never the value; nothing is archived and the patient takes no identity. Once
// the prepared study is removed, a release archives it under the rule's labels.
func TestAGivenLabelThatNamesThePatientIsHeld(t *testing.T) {
	for _, c := range []struct{ what, patient, study, level, kind string }{
		{"the family name", "compressedsamples-7", "visit-1", "patient", "name"},
		{"the Patient ID", "cohort-7", "v-88775566", "study", "identifier"},
		{"the study date, with separators", "cohort-7", "2025-01-01", "study", "date"},
	} {
		t.Run(c.what, func(t *testing.T) {
			e := newGivenEnv(t, envOptions{})
			s := e.prepare(c.patient, c.study, "2.25.10")
			e.sendBytes(rewrite(t, withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), "", func(ds *dataset.Dataset) {
				ds.Remove(tag.New(0x0010, 0x0020))
				if err := ds.Add(dataelem.NewDataElement(tag.New(0x0010, 0x0020), dataelem.VR("LO"), []byte("88775566"))); err != nil {
					t.Fatal(err)
				}
			}), Received)
			e.settle(1)
			held := e.heldNowAs(tenant.QuarantineResidualValue, map[string]string{"path": c.level, "kind": c.kind})
			if got := e.patientDigest(s.PatientID); got != "" || e.stateOfPrepared(s.ID) != tenant.PreparedWaiting {
				t.Errorf("the patient has the identity %q and the study is %s, want none and it waiting", got, e.stateOfPrepared(s.ID))
			}
			if _, err := e.store.RemovePreparedStudy(e.ctx, s.ID, e.audit(), nil); err != nil {
				t.Fatal(err)
			}
			e.releaseAll(held)
			e.settle(2)
			if got, err := e.store.CatalogLabels(e.ctx, remapped("2.25.10"), nil); err != nil || got.Study == nil || got.Study.PatientLabel == c.patient {
				t.Errorf("released: %+v, %v; want the rule's labels", got.Study, err)
			}
		})
	}
}

// TestAFileThatNamesNoPatientIsHeldUnderAGivenLabel guards a file with no
// Patient ID: it cannot be compared with anyone, so it neither makes a prepared
// patient nor joins one.
func TestAFileThatNamesNoPatientIsHeldUnderAGivenLabel(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(rewrite(t, withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), "", func(ds *dataset.Dataset) {
		ds.Remove(tag.New(0x0010, 0x0020))
	}), Received)
	e.settle(1)
	e.otherPersonHeld(1)
	if got := e.patientDigest(s.PatientID); got != "" {
		t.Errorf("the patient has the identity %q", got)
	}
}

// receiveAs has the receiver archive as received, or de-identify again, still
// accepting given labels.
func (e *env) receiveAs(deidentify bool) {
	e.t.Helper()
	rcv := tenant.Receiver{Name: "dimse", AcceptGivenLabels: true}
	if deidentify {
		rcv.Profile = testProfile
	} else {
		rcv.Naming = preparedNaming
	}
	if _, err := e.store.UpdateReceiver(e.ctx, rcv, []tenant.ReceiverField{tenant.FieldNaming, tenant.FieldDeidentification, tenant.FieldAcceptGivenLabels},
		t0, e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
	e.clock.Advance(2 * time.Second)
}

// TestADeidentifiedPatientTakesNoFileAsReceived guards a prepared patient whose
// first files were de-identified against files archived as they came, which
// would put the name and the dates back beside them: another study prepared
// under the patient, and one the naming rule gives the patient's label, are
// held with a fault of their own before anything is put on the storage. Files
// of a patient with no identity are archived as received as before.
func TestADeidentifiedPatientTakesNoFileAsReceived(t *testing.T) {
	var puts atomic.Int32
	e := newGivenEnv(t, envOptions{hook: func(p string) {
		if p == "archive.before-put" {
			puts.Add(1)
		}
	}})
	s := e.prepare("Pat-4MR1", "visit-1", "2.25.10")
	e.prepare("Pat-4MR1", "visit-2", "2.25.20")
	e.prepare("cohort-9", "visit-1", "2.25.40")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	e.archivedAt("Pat-4MR1", "visit-1", remapped("2.25.10"), s.PatientID, s.ID)
	digest := e.patientDigest(s.PatientID)
	e.receiveAs(false)
	for i, study := range []string{"2.25.20", "2.25.30"} {
		e.sendBytes(withUIDs(t, study, study+"1", study+"2", "20250101"), Received)
		e.settle(i + 2)
	}
	held := e.held()
	if len(held) != 2 {
		t.Fatalf("held %+v, want the prepared study's file and the rule's", held)
	}
	for _, q := range held {
		if q.Reason != tenant.QuarantineLabelConflict || q.Details["fault"] != tenant.FaultPatientDeidentified || q.Details["label"] != "patient" || !q.ContentKept {
			t.Errorf("held as %s %v, want label_conflict for %s, its bytes kept", q.Reason, q.Details, tenant.FaultPatientDeidentified)
		}
	}
	if got := puts.Load(); got != 1 {
		t.Errorf("%d files put, want the de-identified one alone", got)
	}
	if got := e.patientDigest(s.PatientID); got != digest || digest == "" {
		t.Errorf("the patient's identity went from %q to %q", digest, got)
	}
	e.sendBytes(withUIDs(t, "2.25.40", "2.25.41", "2.25.411", "20250101"), Received)
	e.settle(4)
	e.archivedAt("cohort-9", "visit-1", "2.25.40", "", "")
}

// TestStudiesWaitingUnderAPurgedPatientArrive guards the studies still waiting
// under a prepared patient whose archived studies were deleted for good: their
// files are archived under the patient, by its id, and make it the patient of
// their person, whoever the ones deleted were of.
func TestStudiesWaitingUnderAPurgedPatientArrive(t *testing.T) {
	e := newGivenEnv(t, envOptions{})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	second, third := e.prepare("cohort-7", "visit-2", "2.25.20"), e.prepare("cohort-7", "visit-3", "2.25.30")
	e.sendBytes(identifiedAs(t, "2.25.10", "2.25.11", "2.25.111", "PID-1", ""), Received)
	e.settle(1)
	e.purge(e.correct(record.KindDelete, "cohort-7/visit-1", ""))
	if got := e.patientDigest(s.PatientID); got != "" {
		t.Errorf("the patient left with no file keeps the identity %q", got)
	}
	e.sendBytes(identifiedAs(t, "2.25.20", "2.25.21", "2.25.211", "PID-2", ""), Received)
	e.settle(2)
	e.archivedAt("cohort-7", "visit-2", remapped("2.25.20"), s.PatientID, second.ID)
	e.sendBytes(identifiedAs(t, "2.25.30", "2.25.31", "2.25.311", "PID-1", ""), Received)
	e.settle(3)
	e.otherPersonHeld(1)
	if got := e.stateOfPrepared(third.ID); got != tenant.PreparedWaiting {
		t.Errorf("the study of another person's file is %s, want it waiting", got)
	}
}
