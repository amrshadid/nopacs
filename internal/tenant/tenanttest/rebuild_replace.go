// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The tests of rebuild jobs made at once, and of the activation's harder
// cases: a job that still names a series, labels traded between rows, and
// the receiver of a study several receptions made.

// testRebuildMadeOnce guards that two rebuilds of one tenant made at the
// same moment, each in a scratch schema of its own, are never both made:
// the condition that no other rebuild is queued or running is on rows that
// do not exist yet, so the store serializes the making of rebuilds and the
// second is refused as a precondition.
func testRebuildMadeOnce(e *renv) {
	scratch := [2]string{e.scratch, e.scratch}
	if e.another != nil {
		scratch[1] = e.another()
	}
	for round := range 20 {
		var wg sync.WaitGroup
		var errs [2]error
		ids := [2]string{}
		for i := range 2 {
			ids[i] = "rb-" + string(rune('a'+round)) + string(rune('0'+i))
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, errs[i] = e.p.CreateJob(e.ctx, tenant.NewJob{ID: ids[i], Kind: tenant.JobRebuild,
					Rebuild: &tenant.RebuildJob{Mode: tenant.RebuildCompare, Scratch: scratch[i]}, Created: at(round)}, e.audit(), nil)
			}(i)
		}
		wg.Wait()
		made := 0
		for i, err := range errs {
			switch {
			case err == nil:
				made++
				_, cerr := e.p.CancelJob(e.ctx, ids[i], at(round), e.audit(), nil)
				e.ok("CancelJob", cerr)
				e.ok("DropShadow", e.p.DropShadow(e.ctx, ids[i]))
			case fault.KindOf(err) != fault.Precondition:
				e.Errorf("round %d: a rebuild made beside another: %v, want a precondition failure", round, err)
			}
		}
		if made != 1 {
			e.Fatalf("round %d: %d rebuilds of one tenant were made at once, want 1 (%v)", round, made, errs)
		}
	}
}

// testRebuildActivationRefused guards that a replace is not activated
// while a job not ended names a series the shadow lacks: the job sends by
// the series' integer id, so the activation would leave it sending what the
// catalog no longer holds. The refusal changes nothing and holds
// ErrRebuildRefused, FailRebuild ends the rebuild with it as its reason,
// and once the send job has ended the same shadow is activated.
func testRebuildActivationRefused(e *renv) {
	e.rebuildSetup()
	e.createSender("pacs")
	e.createJob("send-1", "pacs", tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1"}, at(1))
	e.list("pacs", at(2))
	var shadow []liveSeries
	for _, s := range e.liveSeries() {
		if s.series.SeriesUID != uidOf(2, 101) {
			shadow = append(shadow, s)
		}
	}
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, shadow, 1000)
	before := e.catalogText()
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.wantIs("ActivateCatalog while a send job names a series the shadow lacks", err, tenant.ErrRebuildRefused, fault.Precondition)
	if got := e.catalogText(); got != before {
		e.Errorf("a refused activation changed the catalog in use")
	}
	reason := fault.Message(err)
	j, err := e.p.FailRebuild(e.ctx, w.Fence(), reason, at(31))
	e.ok("FailRebuild", err)
	if j.State != tenant.JobFailed || j.Reason != reason {
		e.Fatalf("the rebuild refused ended %s (%q), want failed with %q", j.State, j.Reason, reason)
	}
	again, err := e.p.FailRebuild(e.ctx, w.Fence(), "another reason", at(32))
	e.ok("FailRebuild again", err)
	if again.Reason != reason || !again.Ended.Equal(j.Ended) {
		e.Errorf("FailRebuild of a job ended changed it: %+v", again)
	}
	e.ok("DropShadow", e.p.DropShadow(e.ctx, "rb-1"))
	e.ok("CompleteWork", e.p.CompleteWork(e.ctx, w.Fence(), at(33), nil))
	_, err = e.p.CancelJob(e.ctx, "send-1", at(34), e.audit(), nil)
	e.ok("CancelJob of the send job", err)
	e.createRebuild("rb-2", tenant.RebuildReplace)
	w = e.claimRebuild(at(40))
	e.build(w, shadow, 1000)
	j, err = e.p.ActivateCatalog(e.ctx, w.Fence(), at(50))
	e.ok("ActivateCatalog once the send job ended", err)
	if j.State != tenant.JobDone || !j.Rebuild.Activated {
		e.Errorf("the replace after the send job ended is %+v", j)
	}
}

// relabeled returns s with its labels at path p: its manifest's key and
// its instances' keys follow.
func (e *renv) relabeled(s liveSeries, p label.Path) liveSeries {
	e.Helper()
	s.series.Path = p
	var err error
	s.key, err = layout.ManifestKey(p)
	e.ok("ManifestKey", err)
	s.instances = append([]tenant.RebuiltInstance(nil), s.instances...)
	for i := range s.instances {
		s.instances[i].Key, err = layout.InstanceKey(p, s.instances[i].SOPInstanceUID)
		e.ok("InstanceKey", err)
	}
	return s
}

// testRebuildTradesLabels guards an activation over rows that trade
// labels: two series of one study whose labels the storages hold the
// other way round, and two studies of one patient likewise. Each row is
// named by its UID and keeps its id, so its label changes in place, and
// the unique indexes of labels are met by no row between the activation's
// writes: it activates, and the catalog says what the shadow says.
func testRebuildTradesLabels(e *renv) {
	e.rebuildSetup()
	first, second := "ser-"+uidOf(2, 100), "ser-"+uidOf(2, 101)
	var shadow []liveSeries
	studyUIDs := map[string]string{}
	for _, s := range e.liveSeries() {
		p := s.series.Path
		studyUIDs[p.Study] = s.series.StudyUID
		switch p.Study {
		case "stu-1":
			p.Study = "stu-2"
		case "stu-2":
			p.Study = "stu-1"
		}
		switch p.Series {
		case first:
			p.Series = second
		case second:
			p.Series = first
		}
		shadow = append(shadow, e.relabeled(s, p))
	}
	sort.Slice(shadow, func(i, j int) bool { return shadow[i].key < shadow[j].key })
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, shadow, 1000)
	j, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog over labels traded", err)
	if j.State != tenant.JobDone {
		e.Fatalf("the replace ended %+v", j)
	}
	sc, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-01", Study: "stu-2", Series: second})
	e.ok("CatalogSeries of a series relabeled", err)
	if sc.SeriesUID != uidOf(2, 100) || sc.Instances != 3 {
		e.Errorf("the series at its new labels is %+v, want the series %s", sc, uidOf(2, 100))
	}
	for label, studyUID := range map[string]string{"stu-1": studyUIDs["stu-2"], "stu-2": studyUIDs["stu-1"]} {
		se, err := e.p.CatalogStudy(e.ctx, "pat-01", label)
		e.ok("CatalogStudy", err)
		if se.StudyUID != studyUID {
			e.Errorf("the study %s is of the study %s, want %s", label, se.StudyUID, studyUID)
		}
	}
	if got := e.liveSeries(); len(got) != len(shadow) {
		e.Errorf("the catalog after the activation holds %d series, the shadow %d", len(got), len(shadow))
	}
}

// testRebuildStudyReceiver guards the receiver a rebuilt study takes
// when its series' metadata say other things of it, as two receptions into
// one new study at once may leave them: the study's receiver and route
// are those of the series created first, the reception that made the study
// in the catalog in use, not those of the series the build met first.
func testRebuildStudyReceiver(e *renv) {
	e.rebuildSetup()
	var shadow []liveSeries
	for _, s := range e.liveSeries() {
		if s.series.SeriesUID == uidOf(2, 100) {
			// Met first (its key sorts first), created after the other.
			s.series.StudyReceiver = "later"
			s.series.Route = tenant.ReceptionRoute{Route: "other-route"}
			s.series.Created = s.series.Created.Add(time.Hour)
		}
		shadow = append(shadow, s)
	}
	if shadow[0].series.SeriesUID != uidOf(2, 100) {
		e.Fatalf("the series of the later receiver is not met first: %s", shadow[0].series.SeriesUID)
	}
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, shadow, 1000)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	se, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-1")
	e.ok("CatalogStudy", err)
	if se.Receiver != "recv" {
		e.Errorf("the rebuilt study's receiver is %q, want recv, that of its series created first", se.Receiver)
	}
	labels, err := e.p.CatalogLabels(e.ctx, se.StudyUID, nil)
	e.ok("CatalogLabels", err)
	if labels.Study.Route.Route != "" {
		e.Errorf("the rebuilt study's route is %+v, want that of its series created first", labels.Study.Route)
	}
}

// testStudyOriginAgreesWithRebuild guards that the receiver and route a study
// keeps in the catalog in use are the ones a rebuild derives from the
// series' metadata, when two receptions of one new study commit in the
// opposite order from the one their series were held in. The reception held
// later (through b) commits first and makes the study; the one held earlier
// (through a) wrote its metadata before the study existed, so its commit,
// naming ids of its own, is refused as ErrCatalogIDsMoved; its caller writes
// the metadata again from the catalog (the study's receiver and route are
// the catalog's, b's) and commits with the catalog's ids. The study keeps
// b, the first commit's, and its created time follows down to the earlier
// series; a shadow built from both series' metadata as written then compares
// equal to the catalog. Were the study to take the earlier series'
// receiver at its commit, the catalog would say a while every metadata file
// says b.
func testStudyOriginAgreesWithRebuild(e *renv) {
	e.createReceiver("a", "store", 11112)
	e.createReceiver("b", "store", 11113)
	type arrival struct {
		r      tenant.Reception
		commit tenant.SeriesCommit
	}
	arrive := func(receiver string, n int, held time.Time) arrival {
		e.Helper()
		seriesUID := uidOf(2, 40+n)
		r, f := e.identifiedWith(receiver, 1, func(r tenant.Reception) []tenant.ReceivedFile {
			return []tenant.ReceivedFile{variant(file(r, 1, n), n, seriesUID)}
		})
		e.penv.claim(r, claimOf(f[0]))
		p := labelPath("pat-01", "stu-"+r.StudyUID, "ser-"+seriesUID)
		key, err := layout.InstanceKey(p, f[0].SOPInstanceUID)
		e.ok("InstanceKey", err)
		return arrival{r: r, commit: tenant.SeriesCommit{ReceptionID: r.ID, StudyUID: r.StudyUID, SeriesUID: seriesUID,
			PatientLabel: p.Patient, StudyLabel: p.Study, SeriesLabel: p.Series, Storage: "store", At: held,
			IDs:    tenant.CatalogIDs{Patient: tenant.NewPatientID(), Study: tenant.NewStudyID(), Series: tenant.NewSeriesID()},
			Values: tenant.SeriesValues{Modality: "MR"}, Instances: []tenant.ConfirmedInstance{{SOPInstanceUID: f[0].SOPInstanceUID,
				Key: key, Length: f[0].Size, Size: f[0].Size, ArchivedSHA256: f[0].SHA256}}}}
	}
	early, late := arrive("a", 1, at(100)), arrive("b", 2, at(200))
	// The metadata each series' file says of its study, as its commit's
	// caller wrote it: a new study is its own reception's.
	meta := map[string]tenant.RebuiltSeries{}
	note := func(x arrival, studyReceiver string, route tenant.ReceptionRoute, ids tenant.CatalogIDs) {
		c := x.commit
		meta[c.SeriesUID] = tenant.RebuiltSeries{StudyReceiver: studyReceiver, Receiver: x.r.Receiver, Route: route, IDs: ids, Created: c.At}
	}
	note(late, "b", late.r.Route, late.commit.IDs)
	_, err := e.p.CommitSeries(e.ctx, late.commit)
	e.ok("CommitSeries of the reception held later", err)
	_, err = e.p.CommitSeries(e.ctx, early.commit)
	if !errors.Is(err, tenant.ErrCatalogIDsMoved) {
		e.Fatalf("the commit of a study another commit made first answers %v, want ErrCatalogIDsMoved", err)
	}
	// The caller reads the catalog and writes the metadata again from it.
	held, err := e.p.CatalogStudy(e.ctx, "pat-01", early.commit.StudyLabel)
	e.ok("CatalogStudy", err)
	labels, err := e.p.CatalogLabels(e.ctx, early.commit.StudyUID, nil)
	e.ok("CatalogLabels", err)
	if labels.Study == nil {
		e.Fatal("the catalog holds no study after the first commit")
	}
	early.commit.IDs = tenant.CatalogIDs{Patient: held.PatientID, Study: held.ID, Series: early.commit.IDs.Series}
	note(early, held.Receiver, labels.Study.Route, early.commit.IDs)
	_, err = e.p.CommitSeries(e.ctx, early.commit)
	e.ok("CommitSeries with the catalog's ids", err)
	ses, err := e.p.CatalogStudy(e.ctx, "pat-01", early.commit.StudyLabel)
	e.ok("CatalogStudy", err)
	if ses.Receiver != "b" || !ses.Created.Equal(at(100)) {
		e.Errorf("the study's receiver is %q created %v, want b, the first commit's, created %v, its earliest series'",
			ses.Receiver, ses.Created, at(100))
	}
	var shadow []liveSeries
	for _, s := range e.liveSeries() {
		m, ok := meta[s.series.SeriesUID]
		if !ok {
			e.Fatalf("the catalog holds a series %s no commit made", s.series.SeriesUID)
		}
		if !s.series.Created.Equal(m.Created) {
			e.Fatalf("the series %s is created %v, want %v", s.series.SeriesUID, s.series.Created, m.Created)
		}
		s.series.StudyReceiver, s.series.Receiver, s.series.Route, s.series.IDs = m.StudyReceiver, m.Receiver, m.Route, m.IDs
		shadow = append(shadow, s)
	}
	e.createRebuild("rb-1", tenant.RebuildCompare)
	w := e.claimRebuild(at(300))
	e.build(w, shadow, 1000)
	cmp, err := e.p.CompareCatalog(e.ctx, w.Fence())
	e.ok("CompareCatalog", err)
	if !cmp.Equal() {
		e.Errorf("a shadow built from the series' metadata differs from the catalog in use: %+v %+v", cmp.Tables, cmp.Differences)
	}
}
