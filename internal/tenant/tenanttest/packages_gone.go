// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// testPackagesGoneOnDelete guards that a delete ends the packages that hold
// what it hides, whole and in its own transaction: an instance's delete, a
// series' and a study's each end a package holding an instance of theirs
// with the reason, and leave a package holding none of them ready; a
// package of an instance deleted is refused; and an undo shows the instance
// again without reviving the package.
func testPackagesGoneOnDelete(e *cenv) {
	a, b := e.setupTwo()
	series0 := "ser-" + uidOf(2, 100)
	series1 := "ser-" + uidOf(2, 101)
	e.makePackage("keeps-series0", 1, a.files[0])
	e.makePackage("holds-instance", 2, a.files[1])
	e.makePackage("holds-series1", 3, a.files[3], a.files[4])
	e.makePackage("holds-study2", 4, b.files[0])
	e.makePackage("holds-both", 5, a.files[2], b.files[1])

	// An instance's delete.
	c := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: series0, Instance: a.files[1].SOPInstanceUID}, 500)
	e.wantPackage("holds-instance", tenant.PackageReady, "")
	e.commit(c.ID, 600, nil)
	e.wantPackage("holds-instance", tenant.PackageGone, tenant.PackageGoneDeleted)
	// The package's end is on the feed, written with the delete.
	e.wantDownloadEvents(tenant.EventDownloadGone, "holds-instance")
	for _, id := range []string{"keeps-series0", "holds-series1", "holds-study2", "holds-both"} {
		e.wantPackage(id, tenant.PackageReady, "")
	}
	_, err := e.p.CreatePackage(e.ctx, newPackage("after-delete", 6), e.membersOf(a.files[0]), nil, at(610), e.audit())
	e.ok("CreatePackage of an instance still held", err)
	e.wantKind("a package of the instance deleted", func() error {
		p := newPackage("of-deleted", 7)
		m := []tenant.PackageMember{{Ord: 0, SOPInstanceUID: a.files[1].SOPInstanceUID, Path: "x.dcm", Size: 1, SHA256: sum(1)}}
		_, err := e.p.CreatePackage(e.ctx, p, m, nil, at(610), e.audit())
		return err
	}(), fault.Precondition)
	_, err = e.p.UndoCorrection(e.ctx, c.ID, "deleted by mistake", at(620), e.audit(), nil)
	e.ok("UndoCorrection", err)
	e.wantPackage("holds-instance", tenant.PackageGone, tenant.PackageGoneDeleted)

	// A series' delete.
	d := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: series1}, 700)
	e.commit(d.ID, 800, nil)
	e.wantPackage("holds-series1", tenant.PackageGone, tenant.PackageGoneDeleted)
	e.wantPackage("keeps-series0", tenant.PackageReady, "")
	e.wantPackage("holds-study2", tenant.PackageReady, "")

	// A study's delete: a package with an instance of it ends, whichever
	// other study its other instances are from.
	f := e.prepareDelete(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-2"}, 900)
	e.commit(f.ID, 1000, nil)
	e.wantPackage("holds-study2", tenant.PackageGone, tenant.PackageGoneDeleted)
	e.wantPackage("holds-both", tenant.PackageGone, tenant.PackageGoneDeleted)
	e.wantPackage("keeps-series0", tenant.PackageReady, "")
	e.wantPackage("after-delete", tenant.PackageReady, "")
}

// testPackagesGoneOnReplace guards that a replace ends the packages that
// hold the instance whose bytes it replaces, and only those.
func testPackagesGoneOnReplace(e *cenv) {
	a, _ := e.setupTwo()
	in := a.files[0]
	e.makePackage("holds-replaced", 1, in, a.files[1])
	e.makePackage("holds-other", 2, a.files[1])
	q := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineDifferentFile, Receiver: "recv", ReceptionID: a.r.ID,
		Size: 777, SHA256: sum(4242), KeptSHA256: sum(4243), SOPClassUID: in.SOPClassUID, SOPInstanceUID: in.SOPInstanceUID,
		StudyUID: in.StudyUID, SeriesUID: in.SeriesUID, TransferSyntaxUID: in.TransferSyntaxUID, Incoming: "quarantine/q1",
		ContentKept: true, Quarantined: at(400)}
	_, err := e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
	e.ok("HoldFiles", err)
	c, _, err := e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: e.newID(500), Kind: record.KindReplace, Quarantine: q.ID,
		NewSHA256: sum(5000), NewSize: 780, RestoreLine: []byte(`{"line":1}`), Reason: "corrected re-send", Now: at(500)}, e.audit(), nil)
	e.ok("PrepareCorrection of a replace", err)
	e.wantPackage("holds-replaced", tenant.PackageReady, "")
	_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: c.ID, Now: at(600), Grace: grace,
		Manifests: map[string]tenant.SHA256{in.SeriesUID: sum(6000)}, Replaced: &tenant.InstanceProvenance{}})
	e.ok("CommitCorrection of a replace", err)
	e.wantPackage("holds-replaced", tenant.PackageGone, tenant.PackageGoneReplaced)
	e.wantPackage("holds-other", tenant.PackageReady, "")
}

// testPackagesGoneOnEdit guards that an edit ends the packages that hold an
// instance it rewrites, that the undo of an edit ends the packages made from
// the rewritten bytes (the undo puts the old bytes back), and that neither
// touches a package of an instance the edit leaves alone.
func testPackagesGoneOnEdit(e *cenv) {
	a, b := e.setupTwo()
	series0 := "ser-" + uidOf(2, 100)
	target := tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: series0}
	e.makePackage("holds-edited", 1, a.files[0], b.files[0])
	e.makePackage("holds-other-series", 2, a.files[3])
	c, targets, err := e.prepareEdit(target, 500)
	e.ok("PrepareCorrection of an edit", err)
	e.wantPackage("holds-edited", tenant.PackageReady, "")
	e.commitEdit(c, targets, 600)
	e.wantPackage("holds-edited", tenant.PackageGone, tenant.PackageGoneEdited)
	e.wantPackage("holds-other-series", tenant.PackageReady, "")

	// A package made from the edited bytes is ended by the undo, which puts
	// the earlier bytes back.
	e.makePackage("from-edited", 3, a.files[1])
	e.makePackage("other-after", 4, a.files[4])
	ed := e.editsOf()
	_, err = ed.BeginEditUndo(e.ctx, c.ID, "the description was right", at(700), e.audit(), nil)
	e.ok("BeginEditUndo", err)
	e.wantPackage("from-edited", tenant.PackageReady, "")
	_, err = ed.UndoEdit(e.ctx, tenant.EditUndo{ID: c.ID, Now: at(710), Manifests: map[string]tenant.SHA256{a.files[0].SeriesUID: sum(9710)}})
	e.ok("UndoEdit", err)
	e.wantPackage("from-edited", tenant.PackageGone, tenant.PackageGoneEditUndone)
	e.wantPackage("holds-edited", tenant.PackageGone, tenant.PackageGoneEdited)
	e.wantPackage("holds-other-series", tenant.PackageReady, "")
	e.wantPackage("other-after", tenant.PackageReady, "")
}

// testPackagesGoneOnRelabel guards that a relabel, which changes the labels
// a package's paths and manifest were made from, ends the packages that hold
// an instance of what it relabels, with the reason, and leaves a package of
// another series ready; a package of the same instances made afterwards is
// served under the new labels.
func testPackagesGoneOnRelabel(e *cenv) {
	a, _ := e.setupTwo()
	series0 := "ser-" + uidOf(2, 100)
	e.makePackage("holds-relabeled", 1, a.files[0], a.files[3])
	e.makePackage("other-series", 2, a.files[4])
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: "pat-01", Study: "stu-1", Series: series0}, "ser-renamed", 500)
	e.ok("PrepareCorrection of a relabel", err)
	e.wantPackage("holds-relabeled", tenant.PackageReady, "")
	seriesList, err := e.p.CorrectionSeries(e.ctx, c.ID)
	e.ok("CorrectionSeries", err)
	manifests := map[string]tenant.SHA256{}
	for i, s := range seriesList {
		manifests[s.SeriesUID] = sum(900 + i)
	}
	e.commit(c.ID, 600, manifests)
	e.wantPackage("holds-relabeled", tenant.PackageGone, tenant.PackageGoneRelabeled)
	e.wantPackage("other-series", tenant.PackageReady, "")
	// Its members are still held as archived: a package of them is made.
	if _, err := e.p.CreatePackage(e.ctx, newPackage("after-relabel", 3), e.membersOf(a.files[0]), nil, at(610), e.audit()); err != nil {
		e.Errorf("a package of an instance after a relabel: %v", err)
	}
	e.wantPackage("after-relabel", tenant.PackageReady, "")
}

// testPackageRefusedWhenRelabeledWhilePlanned guards the labels a package's
// paths were made from: a package that names them is stored while they are
// the catalog's, and refused as Aborted, storing nothing, when a relabel
// committed between its plan and its storing (a relabel ends only the
// packages already stored); planned again on the new labels, it is stored.
func testPackageRefusedWhenRelabeledWhilePlanned(e *cenv) {
	a, _ := e.setupTwo()
	files := []tenant.ReceivedFile{a.files[0], a.files[3]}
	labels := func() []label.Path {
		e.Helper()
		got, err := e.p.InstanceSeriesPaths(e.ctx, []string{files[0].SOPInstanceUID, files[1].SOPInstanceUID})
		e.ok("InstanceSeriesPaths", err)
		return []label.Path{got[files[0].SOPInstanceUID], got[files[1].SOPInstanceUID]}
	}
	planned := func(id string, n int, series []label.Path) tenant.NewPackage {
		np := newPackage(id, n)
		np.Series = series
		return np
	}
	beforeLabels := labels()
	if _, err := e.p.CreatePackage(e.ctx, planned("on-current", 1, beforeLabels), e.membersOf(files...), nil, at(50), e.audit()); err != nil {
		e.Fatalf("a package on the catalog's labels: %v", err)
	}
	before := beforeLabels[0]
	c, _, err := e.prepareRelabel(tenant.CorrectionTarget{Patient: before.Patient, Study: before.Study, Series: before.Series}, "ser-renamed", 500)
	e.ok("PrepareCorrection of a relabel", err)
	seriesList, err := e.p.CorrectionSeries(e.ctx, c.ID)
	e.ok("CorrectionSeries", err)
	manifests := map[string]tenant.SHA256{}
	for i, s := range seriesList {
		manifests[s.SeriesUID] = sum(900 + i)
	}
	e.commit(c.ID, 600, manifests)
	_, err = e.p.CreatePackage(e.ctx, planned("on-old", 2, beforeLabels), e.membersOf(files...), nil, at(610), e.audit())
	e.wantKind("a package planned on the labels before a relabel", err, fault.Aborted)
	if err != nil && !strings.Contains(fault.Message(err), "ask again") {
		e.Errorf("the refusal %q does not say to ask again", fault.Message(err))
	}
	if _, err := e.p.Package(e.ctx, "on-old"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("the refused package was stored: %v", err)
	}
	afterLabels := labels()
	if afterLabels[0].Series != "ser-renamed" {
		e.Fatalf("the relabeled series is %+v", afterLabels[0])
	}
	if _, err := e.p.CreatePackage(e.ctx, planned("on-new", 3, afterLabels), e.membersOf(files...), nil, at(620), e.audit()); err != nil {
		e.Errorf("a package planned again on the new labels: %v", err)
	}
	// The series of every member or of none: a list of another length is
	// not a plan.
	_, err = e.p.CreatePackage(e.ctx, planned("short", 4, afterLabels[:1]), e.membersOf(files...), nil, at(630), e.audit())
	e.wantInvalid("a package naming the series of some members", err, "every member")
}

// testRebuildEndsPackages guards a rebuild's activation: a package whose
// instance the new catalog does not hold (its files were not found) ends
// with the reason, and a package of instances it holds stays ready.
func testRebuildEndsPackages(e *renv) {
	e.rebuildSetup()
	s2 := uidOf(1, 2)
	var found []liveSeries
	var kept, lost string
	for _, s := range e.liveSeries() {
		if s.series.StudyUID == s2 {
			lost = s.instances[0].SOPInstanceUID
			continue
		}
		kept = s.instances[0].SOPInstanceUID
		found = append(found, s)
	}
	for i, uid := range []string{kept, lost} {
		held, err := e.p.InstanceChecksums(e.ctx, []string{uid})
		e.ok("InstanceChecksums", err)
		m := []tenant.PackageMember{{Ord: 0, SOPInstanceUID: uid, Path: "a.dcm", Size: 1, SHA256: held[uid].ArchivedSHA256}}
		id := []string{"kept", "lost"}[i]
		_, err = e.p.CreatePackage(e.ctx, newPackage(id, i+1), m, nil, at(50), e.audit())
		e.ok("CreatePackage "+id, err)
	}
	e.createRebuild("rb-1", tenant.RebuildReplace)
	w := e.claimRebuild(at(10))
	e.build(w, found, 1000)
	_, err := e.p.ActivateCatalog(e.ctx, w.Fence(), at(30))
	e.ok("ActivateCatalog", err)
	for id, want := range map[string]tenant.PackageState{"kept": tenant.PackageReady, "lost": tenant.PackageGone} {
		p, err := e.p.Package(e.ctx, id)
		e.ok("Package "+id, err)
		reason := ""
		if want == tenant.PackageGone {
			reason = tenant.PackageGoneRebuilt
		}
		if p.State != want || p.GoneReason != reason {
			e.Errorf("after the activation package %s is %s (%q), want %s (%q)", id, p.State, p.GoneReason, want, reason)
		}
	}
}
