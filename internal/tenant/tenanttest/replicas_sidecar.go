// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"time"

	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/layout"
	"github.com/amrshadid/nopacs/internal/core/record"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sidecarOfSeries returns the catalog's digest of the metadata file of the
// series at p.
func (e *renv) sidecarOfSeries(p label.Path) tenant.SHA256 {
	e.Helper()
	sc, err := e.p.CatalogSeries(e.ctx, p)
	e.ok("CatalogSeries", err)
	return sc.SidecarSHA256
}

// testForgetSidecar guards ForgetSidecar, which a writer calls before it
// puts a new metadata file: it drops the digest of a series on the storage
// named and answers that there was one; on another storage, for a series
// the catalog does not hold, or once dropped, it drops nothing.
func testForgetSidecar(e *renv) {
	e.replicaSetup()
	seriesUID := uidOf(2, 910)
	a := e.arrive(seriesUID, 20, 30)
	a.c.SidecarSHA256 = sum(500)
	e.ok("commit with a metadata digest", a.commit(31))
	p := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + seriesUID}
	if dropped, err := e.p.ForgetSidecar(e.ctx, seriesUID, "copy"); err != nil || dropped {
		e.Errorf("ForgetSidecar on another storage = %v, %v; want nothing dropped", dropped, err)
	}
	if got := e.sidecarOfSeries(p); got != sum(500) {
		e.Errorf("after a forget on another storage the digest reads %v; want it kept", got)
	}
	if dropped, err := e.p.ForgetSidecar(e.ctx, seriesUID, "store"); err != nil || !dropped {
		e.Errorf("ForgetSidecar = %v, %v; want the digest dropped", dropped, err)
	}
	if got := e.sidecarOfSeries(p); !got.IsZero() {
		e.Errorf("after the forget the digest reads %v; want none", got)
	}
	if dropped, err := e.p.ForgetSidecar(e.ctx, seriesUID, "store"); err != nil || dropped {
		e.Errorf("ForgetSidecar again = %v, %v; want nothing dropped", dropped, err)
	}
	if dropped, err := e.p.ForgetSidecar(e.ctx, uidOf(2, 999), "store"); err != nil || dropped {
		e.Errorf("ForgetSidecar of a series the catalog does not hold = %v, %v", dropped, err)
	}
	_, err := e.p.ForgetSidecar(e.ctx, "not a uid", "store")
	e.wantKind("ForgetSidecar of a series that is not a UID", err, fault.Invalid)
}

// verifyOneSeries records, under a scrub unit's fence, the first series the
// unit reads as read whole on storage at second s, and returns its series.
func (e *renv) verifyOneSeries(id, storage string, s int) string {
	e.Helper()
	e.createScrub(id, "", at(s))
	e.listScrub(at(s + 10))
	w, series, _ := e.scrubSeries(at(s + 20))
	e.ok("RecordSeriesVerified", e.p.RecordSeriesVerified(e.ctx, tenant.SeriesVerified{Fence: w.Fence(), Storage: storage, Path: series.Path,
		At: at(s + 30)}))
	_, err := e.p.CancelJob(e.ctx, id, at(s+40), e.audit(), nil)
	e.ok("CancelJob of the scrub", err)
	_, err = e.p.EndJobSeries(e.ctx, tenant.JobProgress{Fence: w.Fence(), FailuresKept: tenant.DefaultFailuresKept, Now: at(s + 41)})
	e.ok("EndJobSeries of the canceled scrub's unit", err)
	return e.seriesOf(series.Path)
}

// verifiedCount counts the series of storage answered read whole.
func (e *renv) verifiedCount(storage string) int {
	e.Helper()
	page, _, err := e.p.SeriesVerifications(e.ctx, storage, "", 100)
	e.ok("SeriesVerifications", err)
	n := 0
	for _, v := range page {
		if !v.Verified.IsZero() {
			n++
		}
	}
	return n
}

// testVerifiedFollowsTheSeries guards what is recorded of a series' reads: a
// commit that gives the series more instances drops it (no read covered
// them); a series that leaves the catalog for good, its delete purged, takes
// it along, so a series of the same series received again starts unread;
// and a storage removed takes its records along, so a storage added again
// under its name starts unread.
func testVerifiedFollowsTheSeries(e *renv) {
	e.replicaSetup()
	const b = 1000 // after the setup's archive
	seriesUID := e.verifyOneSeries("v1", "store", b+100)
	if n := e.verifiedCount("store"); n != 1 {
		e.Fatalf("%d series read whole after the record; want 1", n)
	}
	_, err := e.commitInto(seriesUID, 30, b+160)
	e.ok("commit of one more instance", err)
	if n := e.verifiedCount("store"); n != 0 {
		e.Errorf("after a commit gave the series more instances %d series read whole; want none", n)
	}

	seriesUID = e.verifyOneSeries("v2", "store", b+200)
	id := e.commitDeleteOf(seriesUID, b+260)
	e.startPurge(id, b+270)
	_, err = e.p.FinishPurge(e.ctx, tenant.PurgeFinish{ID: id, Now: at(b + 280)})
	e.ok("FinishPurge", err)
	a := e.arrive(seriesUID, 40, b+290)
	e.ok("commit of the series received again", a.commit(b+295))
	if n := e.verifiedCount("store"); n != 0 {
		e.Errorf("after the series was purged and received again %d series read whole; want none", n)
	}

	e.attach("copy", "store", b+400)
	e.copyAll(b + 401)
	e.verifyOneSeries("v3", "copy", b+410)
	if n := e.verifiedCount("copy"); n != 1 {
		e.Fatalf("%d series of the replica read whole after the record; want 1", n)
	}
	_, _, err = e.p.DetachReplica(e.ctx, tenant.ReplicaDetach{Replica: "copy", Now: at(b + 460)}, e.audit(), nil)
	e.ok("DetachReplica", err)
	_, err = e.p.DeleteStorage(e.ctx, "copy", e.audit(), nil)
	e.ok("DeleteStorage", err)
	r := dirStorage("copy", "copy")
	r.ReplicaOf = "store"
	_, err = e.p.CreateStorage(e.ctx, r, at(b+480), e.audit(), nil)
	e.ok("CreateStorage of the replica again", err)
	if n := e.verifiedCount("copy"); n != 0 {
		e.Errorf("a storage added again under a removed one's name answers %d series read whole; want none", n)
	}
}

// testReplicaSeriesDamageKeepsBothFindings guards the replica's damage of a
// series' own files, its manifest and its metadata file, which share the
// series' damage row: each keeps its finding, and the copy that mends the
// series clears both.
func testReplicaSeriesDamageKeepsBothFindings(e *renv) {
	e.replicaSetup()
	e.attach("copy", "store", 10)
	e.copyAll(20)
	e.createScrub("d1", "", at(1000))
	e.listScrub(at(1010))
	w, series, _ := e.scrubSeries(at(1020))
	fence := w.Fence()
	seriesUID := e.seriesOf(series.Path)
	mk, err := layout.ManifestKey(series.Path)
	e.ok("ManifestKey", err)
	sk, err := layout.MetadataKey(series.Path)
	e.ok("MetadataKey", err)
	for i, f := range []tenant.ReplicaFinding{{Kind: tenant.FindingManifestDamaged, Key: mk, Path: series.Path, ExpectedSHA256: sum(1)},
		{Kind: tenant.FindingDisagreeing, Key: sk, Path: series.Path, ExpectedSHA256: sum(2)}} {
		f := f
		_, err := e.p.RecordReplicaDamage(e.ctx, tenant.ReplicaDamageRecord{Fence: &fence, Replica: "copy", SeriesUID: seriesUID,
			Damage: tenant.ReplicaDamage{Found: at(1030 + i)}, Finding: &f})
		e.ok("RecordReplicaDamage of the series' "+string(f.Kind), err)
	}
	open := 0
	for _, f := range e.scrubFindingsOf(tenant.ScrubFindingFilter{Storage: "copy"}) {
		if f.Holds() {
			open++
		}
	}
	if open != 2 {
		e.Fatalf("%d findings hold on the replica; want the manifest's and the metadata file's", open)
	}
	e.copyAll(1100)
	for _, f := range e.scrubFindingsOf(tenant.ScrubFindingFilter{Storage: "copy"}) {
		if f.Holds() {
			e.Errorf("after the copy that mended the series a finding holds: %s of %s", f.Kind, f.Key)
		}
	}
}

// testPurgeKeepsNoMetadataDigest guards the digest of a metadata file an
// instance delete's purge rewrites: the purge puts the new file on every
// copy before its end, so from its start the series keeps no digest (a read
// turning to a replica, or a scrub, then checks nothing against the file
// replaced), a pass's record of the file records nothing while it runs, a
// pass's rewrite of it is refused before it starts (ForgetSidecar), and a
// commit into the series meanwhile records nothing; another series keeps
// its digest.
func testPurgeKeepsNoMetadataDigest(e *renv) {
	e.replicaSetup()
	seriesUID, other := uidOf(2, 920), uidOf(2, 921)
	a := e.arrive(seriesUID, 20, 30)
	a.c.SidecarSHA256 = sum(500)
	e.ok("commit with a metadata digest", a.commit(31))
	b := e.arrive(seriesUID, 21, 40)
	b.c.SidecarSHA256 = sum(501)
	e.ok("second commit with a metadata digest", b.commit(41))
	o := e.arrive(other, 22, 42)
	o.c.SidecarSHA256 = sum(600)
	e.ok("commit of another series with a metadata digest", o.commit(43))
	p := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + seriesUID}
	po := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + other}
	held, _, err := e.p.ListHeldInstances(e.ctx, p, master.Page{Limit: 10})
	e.ok("ListHeldInstances", err)
	if len(held) != 2 {
		e.Fatalf("the series holds %d instances; want 2", len(held))
	}
	target := tenant.CorrectionTarget{Patient: p.Patient, Study: p.Study, Series: p.Series, Instance: held[0].SOPInstanceUID}
	pv, err := e.p.PreviewDelete(e.ctx, target, at(50))
	e.ok("PreviewDelete", err)
	id, err := tenant.NewCorrectionID(at(50))
	e.ok("NewCorrectionID", err)
	_, _, err = e.p.PrepareCorrection(e.ctx, tenant.CorrectionPrepare{ID: id, Kind: record.KindDelete, Target: target,
		Reason: "consent withdrawn", Confirm: pv.Confirm, Now: at(51)}, e.audit(), nil)
	e.ok("PrepareCorrection", err)
	_, err = e.p.CommitCorrection(e.ctx, tenant.CorrectionCommit{ID: id, Now: at(52), Grace: time.Hour})
	e.ok("CommitCorrection", err)
	if got := e.sidecarOfSeries(p); got != sum(501) {
		e.Fatalf("after the delete's publish the digest reads %v; want the last commit's", got)
	}
	e.startPurge(id, 60)
	if got := e.sidecarOfSeries(p); !got.IsZero() {
		e.Errorf("while the purge runs the digest reads %v; want none", got)
	}
	if got := e.sidecarOfSeries(po); got != sum(600) {
		e.Errorf("the purge dropped another series' digest: %v", got)
	}
	if recorded, err := e.p.RecordSidecarRewritten(e.ctx, seriesUID, "store", sum(502), at(61)); err != nil || recorded {
		e.Errorf("RecordSidecarRewritten while the purge runs = %v, %v; want nothing recorded", recorded, err)
	}
	// A pass's rewrite does not start while the purge rewrites the files:
	// the purge puts its own metadata file on every copy next.
	_, err = e.p.ForgetSidecar(e.ctx, seriesUID, "store")
	e.wantKind("ForgetSidecar while the purge runs", err, fault.Unavailable)
	c := e.arrive(seriesUID, 23, 70)
	c.c.SidecarSHA256 = sum(503)
	e.ok("commit into the series while the purge runs", c.commit(71))
	if got := e.sidecarOfSeries(p); !got.IsZero() {
		e.Errorf("after a commit while the purge runs the digest reads %v; want none", got)
	}
	// Started again after a stop, it drops a digest kept since once more.
	if recorded, err := e.p.RecordSidecarRewritten(e.ctx, other, "store", sum(601), at(72)); err != nil || !recorded {
		e.Errorf("RecordSidecarRewritten of a series the purge does not touch = %v, %v; want it recorded", recorded, err)
	}
	e.startPurge(id, 73)
	if got := e.sidecarOfSeries(po); got != sum(601) {
		e.Errorf("the purge started again dropped another series' digest: %v", got)
	}
}

// testSidecarResealed guards the record of a series' metadata file
// rewritten with its manifest sealed again beside it: the catalog takes the
// new file's digest and the new manifest's digest together and queues the
// series' replicas; it records nothing when the manifest it held is not the
// one the writer read (another writer replaced it since), and refuses a
// record with no manifest digest, either one.
func testSidecarResealed(e *renv) {
	e.replicaSetup()
	seriesUID := uidOf(2, 910)
	a := e.arrive(seriesUID, 20, 30)
	a.c.SidecarSHA256 = sum(500)
	e.ok("commit with a metadata digest", a.commit(31))
	p := label.Path{Patient: "pat-01", Study: "stu-1", Series: "ser-" + seriesUID}
	e.attach("copy", "store", 40)
	for _, c := range e.claimAll(50) {
		if _, err := e.p.EndReplicaSeries(e.ctx, c.Fence, c.ManifestSHA256, at(51)); err != nil {
			e.Fatal(err)
		}
	}
	if st := e.rowState("copy", seriesUID); st != tenant.ReplicaInStep {
		e.Fatalf("before the rewrite the replica's row of the series is %s; want in step", st)
	}
	recorded, err := e.p.RecordSidecarResealed(e.ctx, seriesUID, "store", sum(501), sum(99), sum(21), at(60))
	e.ok("RecordSidecarResealed from another manifest", err)
	if sc, _ := e.p.CatalogSeries(e.ctx, p); recorded || sc.SidecarSHA256 != sum(500) || sc.ManifestSHA256 != sum(20) {
		e.Errorf("a reseal from a manifest the catalog does not hold (%v) left metadata %v beside manifest %v; want nothing recorded",
			recorded, sc.SidecarSHA256, sc.ManifestSHA256)
	}
	if st := e.rowState("copy", seriesUID); st != tenant.ReplicaInStep {
		e.Errorf("a reseal that recorded nothing moved the replica's row to %s", st)
	}
	recorded, err = e.p.RecordSidecarResealed(e.ctx, seriesUID, "store", sum(501), sum(20), sum(21), at(61))
	e.ok("RecordSidecarResealed", err)
	if sc, _ := e.p.CatalogSeries(e.ctx, p); !recorded || sc.SidecarSHA256 != sum(501) || sc.ManifestSHA256 != sum(21) {
		e.Errorf("after the reseal (%v) the series reads metadata %v beside manifest %v; want both new", recorded, sc.SidecarSHA256, sc.ManifestSHA256)
	}
	if st := e.rowState("copy", seriesUID); st != tenant.ReplicaPending {
		e.Errorf("after the reseal the replica's row of the series is %s; want pending", st)
	}
	if st := e.rowState("copy", seriesA); st != tenant.ReplicaInStep {
		e.Errorf("the reseal of one series moved another's row to %s", st)
	}
	if recorded, err := e.p.RecordSidecarResealed(e.ctx, seriesUID, "copy", sum(502), sum(21), sum(22), at(62)); err != nil || recorded {
		e.Errorf("RecordSidecarResealed on another storage = %v, %v; want nothing recorded", recorded, err)
	}
	for name, d := range map[string][3]tenant.SHA256{
		"no metadata digest":  {{}, sum(21), sum(22)},
		"no manifest read":    {sum(502), {}, sum(22)},
		"no manifest written": {sum(502), sum(21), {}},
	} {
		_, err := e.p.RecordSidecarResealed(e.ctx, seriesUID, "store", d[0], d[1], d[2], at(63))
		e.wantKind("RecordSidecarResealed with "+name, err, fault.Invalid)
	}
}
