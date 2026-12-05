// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"fmt"
	"slices"
	"sync"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testVisitNumbers guards the visit numbers (NamingCounters.ReserveVisit)
// and the visit order: a patient's studies take 1, 2, ... in the order they
// reach the archive, a study received late though performed earlier takes
// the next number and the first place in visit order (VisitIndex); a study
// the catalog holds or one reserved before answers its own number again;
// the counter is the patient's by folded label, of no other patient; and a
// list in visit order pages the patient's studies earliest first, while
// one without a patient is Invalid.
func testVisitNumbers(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-v", study: "stu-march", studyUID: 61, at: 300, date: "20240301",
		seriesList: []seriesSpec{{label: "ser-1", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-v", study: "stu-undated", studyUID: 62, at: 310,
		seriesList: []seriesSpec{{label: "ser-1", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-v", study: "stu-jan", studyUID: 63, at: 320, date: "20240101",
		seriesList: []seriesSpec{{label: "ser-1", instances: 1}}})
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-w", study: "stu-w", studyUID: 64, at: 330, date: "20230101",
		seriesList: []seriesSpec{{label: "ser-1", instances: 1}}})
	for _, c := range []struct {
		patient, study string
		number, index  int64
	}{{"pat-v", "stu-march", 1, 3}, {"pat-v", "stu-undated", 2, 1}, {"pat-v", "stu-jan", 3, 2}, {"pat-w", "stu-w", 1, 1}} {
		se, err := e.p.CatalogStudy(e.ctx, c.patient, c.study)
		e.ok("CatalogStudy", err)
		if se.VisitNumber != c.number || se.VisitIndex != c.index {
			e.Errorf("%s/%s holds visit %d at place %d, want %d at %d", c.patient, c.study, se.VisitNumber, se.VisitIndex, c.number, c.index)
		}
	}
	for _, limit := range []int{1, 2, 10} {
		got, _ := catalogPages(e, limit, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
			return e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: "pat-v", Order: tenant.OrderVisit}, p)
		})
		e.wantList(fmt.Sprintf("the patient's studies in visit order, %d a page", limit), studyPaths(got),
			[]string{"pat-v/stu-undated", "pat-v/stu-jan", "pat-v/stu-march"})
		for i, se := range got {
			if se.VisitIndex != int64(i+1) {
				e.Errorf("the study at place %d of the list reads place %d", i+1, se.VisitIndex)
			}
		}
	}
	_, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{Order: tenant.OrderVisit}, master.Page{Limit: 10})
	e.wantKind("visit order of no patient", err, fault.Invalid)

	reserve := func(patient string, study int) int64 {
		e.Helper()
		n, err := e.p.ReserveVisit(e.ctx, patient, uidOf(1, study))
		e.ok("ReserveVisit", err)
		return n
	}
	if n := reserve("pat-v", 61); n != 1 {
		e.Errorf("a study in the catalog reserved %d, want its own 1", n)
	}
	if a, b := reserve("pat-v", 65), reserve("PAT-V", 65); a != 4 || b != 4 {
		e.Errorf("a new study reserved %d, then %d under the label's other case, want 4 both times", a, b)
	}
	if n := reserve("Pat-V", 66); n != 5 {
		e.Errorf("the next study of the folded label reserved %d, want 5", n)
	}
	if n := reserve("pat-new", 67); n != 1 {
		e.Errorf("a new patient's first study reserved %d, want 1", n)
	}
	// The commit of a study reserved before takes the reserved number.
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-v", study: "stu-reserved", studyUID: 66, at: 340, date: "20200101",
		seriesList: []seriesSpec{{label: "ser-1", instances: 1}}})
	se, err := e.p.CatalogStudy(e.ctx, "pat-v", "stu-reserved")
	e.ok("CatalogStudy", err)
	if se.VisitNumber != 5 || se.VisitIndex != 2 {
		e.Errorf("the reserved study committed with visit %d at place %d, want 5 at 2", se.VisitNumber, se.VisitIndex)
	}
	_, err = e.p.ReserveVisit(e.ctx, "pat-v", "not-a-uid")
	e.wantKind("a study that is no UID", err, fault.Invalid)
	_, err = e.p.ReserveVisit(e.ctx, "bad label", uidOf(1, 68))
	e.wantKind("a patient label that is none", err, fault.Invalid)
}

// testRunNumbers guards the run numbers (NamingCounters.ReserveRun): the
// series of one study and one base take 1, 2, ..., a series reserved
// before answers its own, another base or another study counts apart; a
// commit writes the run reserved for a series whose label is of it and
// forgets the reservation, and none for a label that is not; the next run
// counts past the catalog's; and a base without the mark is Invalid.
func testRunNumbers(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	study := uidOf(1, 71)
	const base = "ser_{@run}"
	run := func(b string, series int) int64 {
		e.Helper()
		n, err := e.p.ReserveRun(e.ctx, study, b, seriesOf(71, series))
		e.ok("ReserveRun", err)
		return n
	}
	if a, b, c := run(base, 0), run(base, 1), run(base, 0); a != 1 || b != 2 || c != 1 {
		e.Errorf("runs reserved %d, %d, then %d again, want 1, 2, 1", a, b, c)
	}
	if n := run("other_{@run}", 2); n != 1 {
		e.Errorf("another base's first run is %d, want 1", n)
	}
	if n, err := e.p.ReserveRun(e.ctx, uidOf(1, 72), base, seriesOf(72, 0)); err != nil || n != 1 {
		e.Errorf("another study's first run is %d, %v; want 1", n, err)
	}
	// Series 0 is committed with the label of its run, series 1 with a label
	// that is not of its base.
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-r", study: "stu-r", studyUID: 71, at: 400,
		seriesList: []seriesSpec{{label: "ser_01", instances: 1}, {label: "plain", instances: 1}}})
	got, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-r", Study: "stu-r", Series: "ser_01"})
	e.ok("CatalogSeries", err)
	if got.Run != (tenant.SeriesRun{Base: base, Number: 1}) {
		e.Errorf("the series committed with run %+v, want %s 1", got.Run, base)
	}
	plain, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-r", Study: "stu-r", Series: "plain"})
	e.ok("CatalogSeries", err)
	if !plain.Run.IsZero() {
		e.Errorf("a series whose label is not of its reservation committed with run %+v", plain.Run)
	}
	for i := range 2 {
		if r, err := e.p.ReservedRun(e.ctx, seriesOf(71, i)); err != nil || !r.IsZero() {
			e.Errorf("series %d's reservation after its commit: %+v, %v", i, r, err)
		}
	}
	if n := run(base, 3); n != 3 {
		e.Errorf("the next run after the commits is %d, want 3", n)
	}
	_, err = e.p.ReserveRun(e.ctx, study, "ser_", seriesOf(71, 4))
	e.wantKind("a base without the mark", err, fault.Invalid)
	_, err = e.p.ReserveRun(e.ctx, study, "a{@run}b{@run}", seriesOf(71, 4))
	e.wantKind("a base with the mark twice", err, fault.Invalid)
}

// testVisitNumbersAtOnce guards that reservations of one patient made at
// once never give two studies one number: each of the studies takes one
// of 1 to n, every number once.
func testVisitNumbersAtOnce(e *penv) {
	const n = 16
	got := make([]int64, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = e.p.ReserveVisit(e.ctx, "pat-busy", uidOf(1, 800+i))
		}()
	}
	wg.Wait()
	for i, err := range errs {
		e.ok(fmt.Sprintf("ReserveVisit %d", i), err)
	}
	slices.Sort(got)
	for i, v := range got {
		if v != int64(i+1) {
			e.Fatalf("reservations at once gave %v, want 1 to %d each once", got, n)
		}
	}
}

// testRunOfASeriesHeld guards that a series the catalog holds keeps its run
// number when another reception of it reserves again (its reservation went
// with its commit): a new number would name its files under another label
// than the catalog's and fail its commit. And that runs are counted by the
// base's folded case, as labels are unique by it: a series of T1_{@run}
// and one of t1_{@run} never take one number, so never one label in two
// cases.
func testRunOfASeriesHeld(e *penv) {
	e.createReceiver("recv-a", "store", 11112)
	study := uidOf(1, 74)
	const base = "T1_{@run}"
	n, err := e.p.ReserveRun(e.ctx, study, base, seriesOf(74, 0))
	e.ok("ReserveRun", err)
	if n != 1 {
		e.Fatalf("the first run reserved %d, want 1", n)
	}
	e.archiveStudy(studySpec{receiver: "recv-a", patient: "pat-h", study: "stu-h", studyUID: 74, at: 500,
		seriesList: []seriesSpec{{label: "T1_1", instances: 1}}})
	if again, err := e.p.ReserveRun(e.ctx, study, base, seriesOf(74, 0)); err != nil || again != 1 {
		e.Errorf("another reception of the series held reserved %d, %v; want the catalog's 1", again, err)
	}
	if other, err := e.p.ReserveRun(e.ctx, study, "t1_{@run}", seriesOf(74, 1)); err != nil || other != 2 {
		e.Errorf("a series of the base in the other case reserved %d, %v; want 2, past T1_1", other, err)
	}
	if third, err := e.p.ReserveRun(e.ctx, study, base, seriesOf(74, 2)); err != nil || third != 3 {
		e.Errorf("the next series of the base reserved %d, %v; want 3", third, err)
	}
}

// testReservationsEndWithTheReception guards that the numbers reserved for
// a study no commit archived go when its reception ends without archiving
// it, so its UID does not stay in the database: a reservation asked again
// after the end is a new number (the counter keeps the one given), while
// a reservation another reception of the study still open may use stays.
func testReservationsEndWithTheReception(e *penv) {
	e.createReceiver("a", "store", 11112)
	e.createReceiver("b", "store", 11113)
	const base = "ser_{@run}"
	reserve := func(study int) (int64, int64) {
		e.Helper()
		v, err := e.p.ReserveVisit(e.ctx, "pat-end", uidOf(1, study))
		e.ok("ReserveVisit", err)
		r, err := e.p.ReserveRun(e.ctx, uidOf(1, study), base, seriesOf(study, 0))
		e.ok("ReserveRun", err)
		return v, r
	}
	quarantine := func(r tenant.Reception, when int) {
		e.Helper()
		f := e.heldFile(r.Receiver, 5, when)
		f.ReceptionID = r.ID
		_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{f}, nil)
		e.ok("HoldFiles", err)
		_, err = e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: r.ID, From: reception.Receiving, Event: reception.Quarantine,
			At: at(when + 1)}, nil)
		e.ok("StepReception quarantine", err)
	}
	held := e.openReception("a", 81, at(600))
	if v, r := reserve(81); v != 1 || r != 1 {
		e.Fatalf("the held study reserved visit %d and run %d, want 1 and 1", v, r)
	}
	quarantine(held, 601)
	if v, r := reserve(81); v != 2 || r != 2 {
		e.Errorf("after its reception ended the study reserved visit %d and run %d, want new numbers 2 and 2", v, r)
	}
	// Two receptions of one study: the end of one leaves the other's.
	first := e.openReception("a", 82, at(610))
	e.openReception("b", 82, at(611))
	v, r := reserve(82)
	quarantine(first, 612)
	if v2, r2 := reserve(82); v2 != v || r2 != r {
		e.Errorf("with another reception of the study open, its numbers became %d and %d, want %d and %d kept", v2, r2, v, r)
	}
}

// testCountersGoWithThePurge guards that a purged delete of a patient
// leaves no counter or reservation naming the patient's label or its
// studies' and series' UIDs (they are not catalog rows, and would outlive
// the data in the database and its backups): after the purge the label's
// visits, a study's runs, and a study reserved but never archived all
// count from 1 again.
func testCountersGoWithThePurge(e *cenv) {
	e.setupTwo()
	const base = "ser_{@run}"
	if n, err := e.p.ReserveRun(e.ctx, uidOf(1, 1), base, uidOf(2, 190)); err != nil || n != 1 {
		e.Fatalf("a run of the study reserved %d, %v; want 1", n, err)
	}
	if n, err := e.p.ReserveVisit(e.ctx, "pat-01", uidOf(1, 40)); err != nil || n != 3 {
		e.Fatalf("a study held and never archived reserved visit %d, %v; want 3", n, err)
	}
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01"}, 500)
	e.commit(c.ID, 501, nil)
	e.purgeNow(c.ID, 502)
	if n, err := e.p.ReserveVisit(e.ctx, "PAT-01", uidOf(1, 40)); err != nil || n != 1 {
		e.Errorf("after the purge the held study reserved visit %d, %v; want 1, nothing of the label left", n, err)
	}
	if n, err := e.p.ReserveVisit(e.ctx, "pat-01", uidOf(1, 41)); err != nil || n != 2 {
		e.Errorf("after the purge a new study of the label reserved visit %d, %v; want 2", n, err)
	}
	if n, err := e.p.ReserveRun(e.ctx, uidOf(1, 1), base, uidOf(2, 191)); err != nil || n != 1 {
		e.Errorf("after the purge a run of the purged study reserved %d, %v; want 1", n, err)
	}
}

// testRelabelDropsAStaleRun guards a series' run through a relabel of the
// series: a new label its run's base still makes (the number written with
// another width) keeps the run; one it does not drops it, so the catalog
// never answers a run number the label no longer holds.
func testRelabelDropsAStaleRun(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	const base = "ser_{@run}"
	for i := range 2 {
		if n, err := e.p.ReserveRun(e.ctx, uidOf(1, 75), base, seriesOf(75, i)); err != nil || n != int64(i+1) {
			e.Fatalf("series %d reserved run %d, %v", i, n, err)
		}
	}
	rc := e.archiveStudy(studySpec{receiver: "recv", patient: "pat-r", study: "stu-r", studyUID: 75, at: 400,
		seriesList: []seriesSpec{{label: "ser_1", instances: 1}, {label: "ser_2", instances: 1}}})
	rc, err := e.p.StepReception(e.ctx, tenant.ReceptionStep{ID: rc.ID, From: rc.State, Event: reception.Archive, At: at(410)}, nil)
	e.ok("StepReception archive", err)
	e.finish(archived{r: rc})
	for i, c := range []struct {
		from, to string
		want     tenant.SeriesRun
	}{
		{"ser_1", "ser_01", tenant.SeriesRun{Base: base, Number: 1}},
		{"ser_2", "localizer", tenant.SeriesRun{}},
	} {
		r, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-r", Study: "stu-r", Series: c.from}, c.to, 500+10*i)
		e.ok("PrepareCorrection of a series' relabel", err)
		e.commit(r.ID, 501+10*i, nil)
		got, err := e.p.CatalogSeries(e.ctx, label.Path{Patient: "pat-r", Study: "stu-r", Series: c.to})
		e.ok("CatalogSeries", err)
		if got.Run != c.want {
			e.Errorf("%s relabeled %s holds run %+v, want %+v", c.from, c.to, got.Run, c.want)
		}
		e.purgeNow(r.ID, 502+10*i)
	}
}
