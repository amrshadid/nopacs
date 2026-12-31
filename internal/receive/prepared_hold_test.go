// SPDX-License-Identifier: Apache-2.0

package receive

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// corrector makes corrections straight in the env's store, as the correction
// runner publishes them, with none of their objects.
type corrector interface {
	tenant.Corrections
	tenant.Moves
}

// corrections returns the store's corrections.
func (e *env) corrections() corrector {
	e.t.Helper()
	c, ok := e.store.(corrector)
	if !ok {
		e.t.Fatal("the store takes no corrections")
	}
	return c
}

// correct prepares and commits a correction of the patient: a relabel to the
// label to, a merge into the patient to, or a delete.
func (e *env) correct(kind record.Kind, patient, to string) string {
	e.t.Helper()
	c, now := e.corrections(), e.clock.Now()
	id, err := tenant.NewCorrectionID(now)
	if err != nil {
		e.t.Fatal(err)
	}
	prep := tenant.CorrectionPrepare{ID: id, Kind: kind, Target: tenant.CorrectionTarget{Patient: patient}, ToLabel: to, Reason: "a test's correction", Now: now}
	switch kind {
	case record.KindMove:
		p, err := c.PreviewMove(e.ctx, prep.Target, to, now)
		if err != nil {
			e.t.Fatal(err)
		}
		prep.Confirm = p.Confirm
	case record.KindDelete:
		p, err := c.PreviewDelete(e.ctx, prep.Target, now)
		if err != nil {
			e.t.Fatal(err)
		}
		prep.Confirm = p.Confirm
	}
	if _, _, err := c.PrepareCorrection(e.ctx, prep, e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
	seriesList, err := c.CorrectionSeries(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	commit := tenant.CorrectionCommit{ID: id, Now: now, Grace: time.Hour}
	if kind != record.KindDelete {
		commit.Manifests, commit.Snapshots = map[string]tenant.SHA256{}, map[string]tenant.SeriesSnapshot{}
		for _, s := range seriesList {
			commit.Manifests[s.SeriesUID] = tenant.SHA256{1}
			commit.Snapshots[s.SeriesUID] = tenant.SeriesSnapshot{Manifest: tenant.SHA256{2}, ManifestSize: 100, Metadata: tenant.SHA256{3}, MetadataSize: 50}
		}
		if kind == record.KindRelabel {
			commit.Snapshots = nil
		}
	}
	if _, err := c.CommitCorrection(e.ctx, commit); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// purge ends a correction for good.
func (e *env) purge(id string) {
	e.t.Helper()
	c, audit := e.corrections(), e.audit()
	if _, err := c.StartPurge(e.ctx, id, e.clock.Now(), &audit, nil); err != nil {
		e.t.Fatal(err)
	}
	if _, err := c.FinishPurge(e.ctx, tenant.PurgeFinish{ID: id, Now: e.clock.Now()}); err != nil {
		e.t.Fatal(err)
	}
}

// undo undoes a correction.
func (e *env) undo(id string) {
	e.t.Helper()
	if _, err := e.corrections().UndoCorrection(e.ctx, id, "by mistake", e.clock.Now(), e.audit(), nil); err != nil {
		e.t.Fatal(err)
	}
}

// releaseAll releases each file as it is.
func (e *env) releaseAll(held []tenant.QuarantinedFile) {
	e.t.Helper()
	for _, q := range held {
		if _, err := e.p.Release(e.ctx, tenant.Release{ID: q.ID, Mode: tenant.ReleaseAsIs}, e.audit(), nil); err != nil {
			e.t.Fatal(err)
		}
	}
}

// heldNowAs requires exactly one file still held, for the reason with the
// details given and its bytes kept, and returns it.
func (e *env) heldNowAs(reason tenant.QuarantineReason, details map[string]string) []tenant.QuarantinedFile {
	e.t.Helper()
	var held []tenant.QuarantinedFile
	for _, q := range e.held() {
		if q.State == tenant.QuarantineHeld {
			held = append(held, q)
		}
	}
	if len(held) != 1 || held[0].Reason != reason || !held[0].ContentKept || len(held[0].Details) != len(details) {
		e.t.Fatalf("held %+v, want one file as %s %v with its bytes", held, reason, details)
	}
	for k, v := range details {
		if held[0].Details[k] != v {
			e.t.Fatalf("held with %v, want %v", held[0].Details, details)
		}
	}
	return held
}

// archivePatient archives a patient of the label by a study prepared for it,
// the UIDs made of n, and returns its record.
func (e *env) archivePatient(t *testing.T, patient, n string, settled int) tenant.PreparedStudy {
	e.t.Helper()
	s := e.prepare(patient, "visit-"+n, "2.25.1"+n)
	e.sendBytes(withUIDs(t, "2.25.1"+n, "2.25.2"+n, "2.25.3"+n, "20250101"), Received)
	e.settle(settled)
	e.archivedAt(patient, "visit-"+n, "2.25.1"+n, s.PatientID, s.ID)
	return s
}

// TestFilesOfAMergedPatientsPreparedStudy guards files that arrive for a study
// prepared under a patient merged into another. While the merge can be undone
// they are held for it, naming it, with their bytes: archived under the other
// patient they would stay there when the undo brings their own back. Released
// after the undo they are archived under their own patient; once the merge is
// purged, under the one that absorbed it.
func TestFilesOfAMergedPatientsPreparedStudy(t *testing.T) {
	for _, undone := range []bool{true, false} {
		e := newPreparedEnv(t, true, envOptions{})
		own, other := e.archivePatient(t, "cohort-7", "71", 1), e.archivePatient(t, "cohort-8", "81", 2)
		s := e.prepare("cohort-7", "visit-1", "2.25.10")
		merge := e.correct(record.KindMove, "cohort-7", "cohort-8")
		e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
		e.settle(3)
		held := e.heldNowAs(tenant.QuarantineLabelConflict, map[string]string{"label": "patient", "fault": tenant.FaultHeldByCorrection, "correction": merge})
		if got := e.stateOfPrepared(s.ID); got != tenant.PreparedWaiting {
			t.Errorf("the record is %s, want it waiting", got)
		}
		patient, id := "cohort-8", other.PatientID
		if undone {
			e.undo(merge)
			patient, id = "cohort-7", own.PatientID
		} else {
			e.purge(merge)
		}
		e.releaseAll(held)
		e.settle(4)
		e.archivedAt(patient, "visit-1", "2.25.10", id, s.ID)
	}
}

// TestAPatientRelabeledAsItsFilesAreIdentified guards the moment between the
// read of a prepared study's patient and the identify step: the patient is
// relabeled there, and the relabel's old label is free again before the files
// are archived. They are held, not archived as a second patient under the old
// label; released, they join the patient under its new one.
func TestAPatientRelabeledAsItsFilesAreIdentified(t *testing.T) {
	var e *env
	var armed atomic.Bool
	e = newPreparedEnv(t, true, envOptions{hook: func(point string) {
		if point == "identify.before-step" && armed.CompareAndSwap(true, false) {
			e.purge(e.correct(record.KindRelabel, "cohort-7", "cohort-9"))
		}
	}})
	own := e.archivePatient(t, "cohort-7", "71", 1)
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	armed.Store(true)
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	e.settle(2)
	held := e.heldNowAs(tenant.QuarantineLabelConflict, map[string]string{"label": "patient", "fault": tenant.FaultPatientRelabeled})
	if p, err := e.store.CatalogPatient(e.ctx, "cohort-7"); err == nil {
		t.Errorf("a second patient was made under the old label: %+v", p)
	}
	e.releaseAll(held)
	e.settle(3)
	e.archivedAt("cohort-9", "visit-1", "2.25.10", own.PatientID, s.ID)
}

// TestFilesOfADeletedPatientsPreparedStudy guards a study prepared under a
// patient deleted since. The label is one a person gave, so it does not prove
// the files are of the deleted patient: they are held as was_deleted with
// their bytes, not dropped, whether the delete can still be undone or not, and
// archived only once the label is allowed again, under a patient with an id of
// its own.
func TestFilesOfADeletedPatientsPreparedStudy(t *testing.T) {
	for _, purged := range []bool{false, true} {
		e := newPreparedEnv(t, true, envOptions{})
		own := e.archivePatient(t, "cohort-7", "71", 1)
		s := e.prepare("cohort-7", "visit-1", "2.25.10")
		del := e.correct(record.KindDelete, "cohort-7", "")
		if purged {
			e.purge(del)
		}
		e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
		e.settle(2)
		held := e.heldNowAs(tenant.QuarantineWasDeleted, map[string]string{"correction": del})
		if !purged {
			e.undo(del)
			e.releaseAll(held)
			e.settle(3)
			e.archivedAt("cohort-7", "visit-1", "2.25.10", own.PatientID, s.ID)
			continue
		}
		e.releaseAll(held)
		e.settle(3)
		held = e.heldNowAs(tenant.QuarantineWasDeleted, map[string]string{"correction": del})
		if _, err := e.corrections().AllowArrivals(e.ctx, del, tenant.HeldValue{Kind: "patient", Value: "cohort-7"}, "consent given again",
			e.clock.Now(), e.audit(), nil); err != nil {
			t.Fatal(err)
		}
		e.releaseAll(held)
		e.settle(4)
		if got := e.archivedAt("cohort-7", "visit-1", "2.25.10", "", s.ID); got.PatientID == own.PatientID {
			t.Error("the patient archived since has the id of the one deleted")
		}
	}
}

// recordGone is the tenant's database once its prepared records have ended:
// none waits.
type recordGone struct {
	tenant.Pipeline
	gone atomic.Bool
}

func (d *recordGone) OldestWaitingPreparedStudy(ctx context.Context) (time.Time, bool, error) {
	if d.gone.Load() {
		return time.Time{}, false, nil
	}
	return d.Pipeline.OldestWaitingPreparedStudy(ctx)
}

// gate stops the pipeline at a point the first two times it is reached, each
// until it is opened.
type gate struct {
	point   string
	hits    atomic.Int32
	reached [2]chan struct{}
	opened  [2]chan struct{}
	open    [2]func()
}

func newGate(t *testing.T, point string) *gate {
	g := &gate{point: point}
	for i := range g.opened {
		g.reached[i], g.opened[i] = make(chan struct{}), make(chan struct{})
		g.open[i] = sync.OnceFunc(func() { close(g.opened[i]) })
		t.Cleanup(g.open[i])
	}
	return g
}

func (g *gate) hook(point string) {
	if point != g.point {
		return
	}
	if i := int(g.hits.Add(1)) - 1; i < len(g.opened) {
		close(g.reached[i])
		<-g.opened[i]
	}
}

// wait waits until the pipeline has stopped at the gate for the time i.
func (g *gate) wait(e *env, i int) {
	e.t.Helper()
	e.waitReal("the pipeline to reach "+g.point, time.Second, func() bool {
		select {
		case <-g.reached[i]:
			return true
		default:
			return false
		}
	})
}

// TestTheRestOfAPreparedStudyIsNamedAsTheFirstWas guards a study that arrives
// in two receptions while its record ends between them: the second takes the
// labels and the ids the first was given, not the naming rule's, so the study
// has one name.
func TestTheRestOfAPreparedStudyIsNamedAsTheFirstWas(t *testing.T) {
	g := newGate(t, "archive.before-commit")
	db := &recordGone{}
	e := newPreparedEnv(t, true, envOptions{hook: g.hook, db: func(p tenant.Pipeline) tenant.Pipeline { db.Pipeline = p; return db }})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
	g.wait(e, 0)
	db.gone.Store(true)
	e.sendBytes(withUIDs(t, "2.25.10", "2.25.12", "2.25.121", "20250101"), Received)
	g.wait(e, 1)
	g.open[0]()
	g.open[1]()
	for _, r := range e.settle(2) {
		if r.PatientLabel != "cohort-7" || r.StudyLabel != "visit-1" || r.Prepared != (tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}) {
			t.Errorf("reception %d was given %s/%s and %+v, want the prepared study's", r.Arrival, r.PatientLabel, r.StudyLabel, r.Prepared)
		}
	}
	if got := e.archivedAt("cohort-7", "visit-1", "2.25.10", s.PatientID, s.ID); got.Series != 2 {
		t.Errorf("%d series, want both; held %+v", got.Series, e.held())
	}
}

// TestTheRestOfAPreparedStudyIsJudgedByItsReceiver guards the second reception
// of a study the first was given prepared labels for: a receiver that does not
// accept given labels, or whose files are de-identified, takes them from the
// first reception no more than from the record. That a file was recorded at a
// receiver that de-identified, and has been changed since, is enough.
func TestTheRestOfAPreparedStudyIsJudgedByItsReceiver(t *testing.T) {
	e := newPreparedEnv(t, true, envOptions{manual: true})
	s := e.prepare("cohort-7", "visit-1", "2.25.10")
	first := tenant.Reception{PatientLabel: "cohort-7", StudyLabel: "visit-1", Prepared: tenant.PreparedIDs{Patient: s.PatientID, Study: s.ID}}
	plain := []seriesUID{{uid: "2.25.11", files: []tenant.ReceivedFile{{SOPInstanceUID: "2.25.111"}}}}
	deidentified := []seriesUID{{uid: "2.25.11", files: []tenant.ReceivedFile{{SOPInstanceUID: "2.25.111", Deidentified: true}}}}
	for _, sibling := range []tenant.Reception{first, {}} {
		for _, c := range []struct {
			what    string
			accepts bool
			groups  []seriesUID
			fault   string
		}{
			{"files as received", true, plain, ""},
			{"a receiver that does not accept given labels", false, plain, tenant.FaultGivenLabelsNotAccepted},
			{"a file recorded de-identified", true, deidentified, tenant.FaultGivenLabelsDeidentified},
		} {
			prep, err := e.p.preparationOf(e.ctx, tenant.Reception{StudyUID: "2.25.10"}, tenant.Receiver{AcceptGivenLabels: c.accepts}, c.groups, sibling)
			if err != nil {
				t.Fatal(err)
			}
			if c.fault != "" {
				if prep.hold == nil || prep.hold.Fault != c.fault || prep.ids != (tenant.PreparedIDs{}) {
					t.Errorf("%s: %+v, want it held for %s", c.what, prep, c.fault)
				}
				continue
			}
			if prep.hold != nil || prep.ids != first.Prepared || prep.under != (label.Path{Patient: "cohort-7", Study: "visit-1"}) {
				t.Errorf("%s: %+v, want the prepared labels and ids", c.what, prep)
			}
		}
	}
}

// TestTwoReceptionsOfOnePreparedPatient guards the first files of a prepared
// patient that come in two receptions at once, each having read a catalog
// without it: both are archived under the one patient, with the prepared id, a
// second one never made and neither held; and the metadata of every series
// names the ids the catalog has. Two prepared studies meet between the
// catalog's read and the choice of the ids; two series of one study the rule
// named meet at the commit, which refuses the second for its study's id, and
// has it written again.
func TestTwoReceptionsOfOnePreparedPatient(t *testing.T) {
	for _, c := range []struct{ what, point, patient, second string }{
		{"two prepared studies", "archive.before-sidecar", "cohort-7", "2.25.20"},
		{"two series of one study", "archive.before-commit", "Pat-4MR1", "2.25.10"},
	} {
		t.Run(c.what, func(t *testing.T) {
			g := newGate(t, c.point)
			e := newPreparedEnv(t, true, envOptions{hook: g.hook})
			var p string
			if c.second == "2.25.10" {
				p = e.prepare(c.patient, "visit-9", "2.25.99").PatientID
			} else {
				p = e.prepare(c.patient, "visit-1", "2.25.10").PatientID
				e.prepare(c.patient, "visit-2", c.second)
			}
			e.sendBytes(withUIDs(t, "2.25.10", "2.25.11", "2.25.111", "20250101"), Received)
			g.wait(e, 0)
			e.sendBytes(withUIDs(t, c.second, "2.25.12", "2.25.121", "20250101"), Received)
			g.wait(e, 1)
			archived := func() []tenant.CatalogSeries {
				page, err := e.store.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderNewest}, master.Page{Limit: 10})
				if err != nil {
					t.Fatal(err)
				}
				return page.Items
			}
			g.open[0]()
			e.waitReal("the first commit", time.Second, func() bool { return len(archived()) == 1 })
			g.open[1]()
			e.settle(2)
			got := archived()
			if len(got) != 2 {
				t.Fatalf("%d series archived, want both; held %+v", len(got), e.held())
			}
			for _, sc := range got {
				if sc.PatientID != p || sc.PatientLabel != c.patient {
					t.Errorf("series %s is of %s (%s), want %s (%s)", sc.Label, sc.PatientLabel, sc.PatientID, c.patient, p)
				}
				ids := headerIDs(t, e.storeOf("main"), label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label})
				if want := (tenant.CatalogIDs{Patient: sc.PatientID, Study: sc.StudyID, Series: sc.ID}); ids != want {
					t.Errorf("the metadata names the ids %+v, the catalog %+v", ids, want)
				}
			}
			if n := g.hits.Load(); c.point == "archive.before-commit" && n != 3 {
				t.Errorf("%d commits tried, want 3: the second one again, once, with the ids the catalog has", n)
			}
			if rec, err := e.store.PreparedPatient(e.ctx, p); err != nil || rec.State != tenant.PreparedFilled {
				t.Errorf("the patient's record is %s (%v), want filled", rec.State, err)
			}
		})
	}
}
