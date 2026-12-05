// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strconv"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// asReceivedFlags reads every series and study of the catalog, fails the
// test unless each row's AsReceived is what its instances say (a series: one
// of them records no profile version; a study: one of its series is so),
// and returns the flags by series label and by study label, so a caller can
// also name the answer it expects.
func (e *cenv) asReceivedFlags(when string) map[string]bool {
	e.Helper()
	out := map[string]bool{}
	studies := map[string]bool{}
	seriesList := allPages(e.penv, 100, func(pg master.Page) ([]tenant.CatalogSeries, string, error) {
		got, err := e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel}, pg)
		return got.Items, got.Next, err
	})
	for _, sc := range seriesList {
		path := label.Path{Patient: sc.PatientLabel, Study: sc.StudyLabel, Series: sc.Label}
		held := allPages(e.penv, 100, func(pg master.Page) ([]tenant.SeriesInstance, string, error) {
			return e.p.ListHeldInstances(e.ctx, path, pg)
		})
		want := false
		for _, in := range held {
			want = want || in.Profile.IsZero()
		}
		if sc.AsReceived != want {
			e.Errorf("%s: series %s says as received %v, its %d instances say %v", when, sc.Label, sc.AsReceived, len(held), want)
		}
		got, err := e.p.CatalogSeries(e.ctx, path)
		e.ok("CatalogSeries", err)
		if got.AsReceived != sc.AsReceived {
			e.Errorf("%s: series %s read by its labels says %v, in a list %v", when, sc.Label, got.AsReceived, sc.AsReceived)
		}
		out[sc.Label] = want
		studies[sc.StudyLabel] = studies[sc.StudyLabel] || want
	}
	all := allPages(e.penv, 100, func(pg master.Page) ([]tenant.CatalogStudy, string, error) {
		got, err := e.p.ListStudies(e.ctx, tenant.StudyFilter{Order: tenant.OrderLabel}, pg)
		return got.Items, got.Next, err
	})
	for _, se := range all {
		if se.AsReceived != studies[se.Label] {
			e.Errorf("%s: study %s says as received %v, its series say %v", when, se.Label, se.AsReceived, studies[se.Label])
		}
		got, err := e.p.CatalogStudy(e.ctx, se.PatientLabel, se.Label)
		e.ok("CatalogStudy", err)
		if got.AsReceived != se.AsReceived {
			e.Errorf("%s: study %s read by its labels says %v, in a list %v", when, se.Label, got.AsReceived, se.AsReceived)
		}
		out[se.Label] = se.AsReceived
	}
	return out
}

// wantFlags fails unless the flags by label are the ones given.
func (e *cenv) wantFlags(when string, got map[string]bool, want map[string]bool) {
	e.Helper()
	for k, w := range want {
		if got[k] != w {
			e.Errorf("%s: %s is as received %v, want %v", when, k, got[k], w)
		}
	}
}

// testAsReceivedFlag guards the as-received flag of the catalog's series and
// study rows (CatalogSeries.AsReceived, CatalogStudy.AsReceived), which a
// list for a key that may not learn original values reads in place of the
// instances: after each write that changes an instance row the flag is
// what the instances say, in the same transaction. The writes are an
// archive of a new series and of an instance added to a series, the delete of
// an instance, of a series and of a study and their undo, a replace giving
// an instance the provenance of a de-identified revision and of an
// as-received one, and an edit that gives an instance its profile version.
func testAsReceivedFlag(e *cenv) {
	e.createReceiver("recv", "store", 11112)
	v1, _, err := e.p.CreateProfileVersion(e.ctx, newVersion("research", "one"), at(0), e.audit(), nil)
	e.ok("CreateProfileVersion 1", err)
	v2, _, err := e.p.CreateProfileVersion(e.ctx, newVersion("research", "two"), at(0), e.audit(), nil)
	e.ok("CreateProfileVersion 2", err)
	seriesOf := func(studyUID, i int) string { return "ser-" + uidOf(2, studyUID*100+i) }

	// A new series' flag is set by the commit that makes it: study 1 holds
	// two series de-identified.
	e.profile = v1.Ref()
	e.finish(e.archive("recv", 1, 2, 2, 0, at(0), "stu-1"))
	flags := e.asReceivedFlags("two series archived de-identified")
	e.wantFlags("two series archived de-identified", flags, map[string]bool{seriesOf(1, 0): false, seriesOf(1, 1): false, "stu-1": false})

	// An instance archived as received, added to a series that holds
	// de-identified ones, turns the series' and its study's flags on.
	e.profile = tenant.ProfileRef{}
	plain := e.archive("recv", 1, 1, 1, 5000, at(10), "stu-1")
	e.finish(plain)
	flags = e.asReceivedFlags("an instance as received added")
	e.wantFlags("an instance as received added", flags, map[string]bool{seriesOf(1, 0): true, seriesOf(1, 1): false, "stu-1": true})

	// A second study archived as received entire, and a third de-identified.
	studyTwo := e.archive("recv", 2, 2, 1, 10000, at(100), "stu-2")
	e.finish(studyTwo)
	e.profile = v1.Ref()
	studyThree := e.archive("recv", 3, 2, 1, 20000, at(200), "stu-3")
	e.finish(studyThree)
	flags = e.asReceivedFlags("three studies archived")
	e.wantFlags("three studies archived", flags, map[string]bool{seriesOf(2, 0): true, seriesOf(2, 1): true, "stu-2": true,
		seriesOf(3, 0): false, "stu-3": false})

	// The delete of the one instance archived as received turns the flags
	// of its series and its study off, and its undo turns them on again.
	uid := plain.files[0].SOPInstanceUID
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: seriesOf(1, 0), Instance: uid}, 300)
	c = e.commit(c.ID, 310, map[string]tenant.SHA256{plain.files[0].SeriesUID: sum(1)})
	flags = e.asReceivedFlags("the instance as received deleted")
	e.wantFlags("the instance as received deleted", flags, map[string]bool{seriesOf(1, 0): false, "stu-1": false})
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "the wrong instance", at(320), e.audit(), nil)
	e.ok("UndoCorrection of an instance's delete", err)
	flags = e.asReceivedFlags("the delete of the instance undone")
	e.wantFlags("the delete of the instance undone", flags, map[string]bool{seriesOf(1, 0): true, "stu-1": true})

	// The delete of a series: the study keeps the flag of the series that
	// stay, and the undo puts the series back with its own flag.
	c = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: seriesOf(1, 0)}, 400)
	c = e.commit(c.ID, 410, nil)
	flags = e.asReceivedFlags("the series as received deleted")
	e.wantFlags("the series as received deleted", flags, map[string]bool{seriesOf(1, 1): false, "stu-1": false})
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "the wrong series", at(420), e.audit(), nil)
	e.ok("UndoCorrection of a series' delete", err)
	flags = e.asReceivedFlags("the delete of the series undone")
	e.wantFlags("the delete of the series undone", flags, map[string]bool{seriesOf(1, 0): true, seriesOf(1, 1): false, "stu-1": true})
	c = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: seriesOf(1, 1)}, 500)
	c = e.commit(c.ID, 510, nil)
	flags = e.asReceivedFlags("the series de-identified deleted")
	e.wantFlags("the series de-identified deleted", flags, map[string]bool{seriesOf(1, 0): true, "stu-1": true})
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "the wrong series", at(520), e.audit(), nil)
	e.ok("UndoCorrection of a second series' delete", err)
	e.asReceivedFlags("the second delete of a series undone")

	// The delete of a whole study and its undo.
	c = e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 600)
	c = e.commit(c.ID, 610, nil)
	flags = e.asReceivedFlags("a study deleted")
	if _, there := flags["stu-2"]; there {
		e.Errorf("a deleted study is still listed")
	}
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "the wrong study", at(620), e.audit(), nil)
	e.ok("UndoCorrection of a study's delete", err)
	flags = e.asReceivedFlags("the delete of the study undone")
	e.wantFlags("the delete of the study undone", flags, map[string]bool{seriesOf(2, 0): true, "stu-2": true})

	// A replace gives the instance the provenance of its new revision: an
	// instance archived as received replaced by a de-identified revision
	// turns its series' flag off (its study's stays while another series of
	// it is as received), and a de-identified one replaced by a revision
	// archived as received turns it on.
	holds := 0
	replace := func(studyUID, i, s int, a archived, p *tenant.InstanceProvenance) {
		e.Helper()
		in := a.files[i]
		holds++
		q := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineDifferentFile, Receiver: "recv", ReceptionID: a.r.ID,
			Size: 777, SHA256: sum(4242 + holds), KeptSHA256: sum(4300 + holds), SOPClassUID: in.SOPClassUID, SOPInstanceUID: in.SOPInstanceUID,
			StudyUID: in.StudyUID, SeriesUID: in.SeriesUID, TransferSyntaxUID: in.TransferSyntaxUID, Incoming: "quarantine/q" + in.SOPInstanceUID,
			ContentKept: true, Quarantined: at(s - 10)}
		_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
		e.ok("HoldFiles", err)
		c, made, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(s), Kind: record.KindReplace, Quarantine: q.ID,
			NewSHA256: sum(5000 + holds), NewSize: 780, RestoreLine: []byte(`{"line":1}`), Reason: "corrected re-send", Now: at(s)}, e.audit(), nil)
		e.ok("PrepareCorrection of a replace", err)
		if !made {
			e.Fatal("the replace was not made")
		}
		_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: c.ID, Now: at(s + 5), Grace: grace,
			Manifests: map[string]tenant.SHA256{in.SeriesUID: sum(6000 + holds)}, Replaced: p})
		e.ok("CommitCorrection of a replace", err)
	}
	replace(2, 0, 700, studyTwo, &tenant.InstanceProvenance{Profile: v2.Ref()})
	flags = e.asReceivedFlags("an instance as received replaced by a de-identified revision")
	e.wantFlags("an instance as received replaced by a de-identified revision", flags, map[string]bool{seriesOf(2, 0): false, seriesOf(2, 1): true, "stu-2": true})
	replace(2, 1, 800, studyTwo, &tenant.InstanceProvenance{Profile: v2.Ref()})
	flags = e.asReceivedFlags("the other instance replaced too")
	e.wantFlags("the other instance replaced too", flags, map[string]bool{seriesOf(2, 1): false, "stu-2": false})
	replace(3, 0, 900, studyThree, &tenant.InstanceProvenance{})
	flags = e.asReceivedFlags("a de-identified instance replaced by a revision as received")
	e.wantFlags("a de-identified instance replaced by a revision as received", flags, map[string]bool{seriesOf(3, 0): true, seriesOf(3, 1): false, "stu-3": true})

	// An edit that gives an instance its profile version (a profile re-run
	// is one) turns the flag off: study 4 is archived as received, one series
	// of two instances, and the edit's new revisions name research@1.
	e.profile = tenant.ProfileRef{}
	e.finish(e.archive("recv", 4, 1, 2, 30000, at(1000), "stu-4"))
	flags = e.asReceivedFlags("a fourth study archived as received")
	e.wantFlags("a fourth study archived as received", flags, map[string]bool{seriesOf(4, 0): true, "stu-4": true})
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-4", Series: seriesOf(4, 0)}
	ec, targets, err := e.prepareEdit(target, 1100)
	e.ok("PrepareCorrection of an edit", err)
	cc := tenant.CorrectionCommit{ID: ec.ID, Now: at(1110), Grace: grace, Manifests: map[string]tenant.SHA256{}}
	for i, t := range targets {
		cc.Edits = append(cc.Edits, tenant.EditWritten{UID: t.UID, SHA256: sum(8000 + i), Size: 900,
			Line: []byte(`{"profile":"` + v1.Ref().Name + "@" + strconv.Itoa(int(v1.Ref().Version)) + `"}`)})
		cc.Manifests[t.SeriesUID] = sum(9000)
	}
	_, err = e.p.CommitCorrection(e.ctx, cc)
	e.ok("CommitCorrection of an edit", err)
	flags = e.asReceivedFlags("an edit gave the instances a profile version")
	e.wantFlags("an edit gave the instances a profile version", flags, map[string]bool{seriesOf(4, 0): false, "stu-4": false})

	// A relabel changes no instance and leaves the flags where they are.
	before := e.asReceivedFlags("before the relabel")
	rl, made, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1"}, "stu-1b", 1200)
	e.ok("PrepareCorrection of a relabel", err)
	if !made {
		e.Fatal("the relabel was not made")
	}
	seriesList, err := e.p.CorrectionSeries(e.ctx, rl.ID)
	e.ok("CorrectionSeries", err)
	manifests := map[string]tenant.SHA256{}
	for i, sc := range seriesList {
		manifests[sc.SeriesUID] = sum(900 + i)
	}
	e.commit(rl.ID, 1210, manifests)
	after := e.asReceivedFlags("after the relabel")
	for k, w := range before {
		if k == "stu-1" {
			k = "stu-1b"
		}
		if after[k] != w {
			e.Errorf("after a relabel %s is as received %v, was %v", k, after[k], w)
		}
	}
}
