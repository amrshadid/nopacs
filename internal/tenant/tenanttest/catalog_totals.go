// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"github.com/amrshadid/nopacs/internal/core/label"
	"github.com/amrshadid/nopacs/internal/core/reception"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// wantTotalsRecounted fails unless every running total of the catalog
// equals a count of what it totals, read through the port: each series'
// instances and bytes the instances it lists, each study's series,
// instances and bytes its series, each patient's studies, instances and
// bytes its studies, the tenant's totals the patients, studies, series and
// instances listed, and the count a list answers the rows it lists. Every
// row's update time is at or after its creation.
func (e *penv) wantTotalsRecounted(when string) {
	e.Helper()
	totals, err := e.p.CatalogTotals(e.ctx)
	e.ok("CatalogTotals", err)
	patients, total := catalogPages(e, 1000, func(p master.Page) (tenant.CatalogPage[tenant.CatalogPatient], error) {
		return e.p.ListPatients(e.ctx, tenant.PatientFilter{Order: tenant.OrderLabel}, p)
	})
	e.wantTotal(when+": the patients' count", total, int64(len(patients)))
	var studies, seriesCount, instances int64
	for _, sub := range patients {
		list, total := catalogPages(e, 1000, func(p master.Page) (tenant.CatalogPage[tenant.CatalogStudy], error) {
			return e.p.ListStudies(e.ctx, tenant.StudyFilter{PatientLabel: sub.Label}, p)
		})
		e.wantTotal(when+": the count of "+sub.Label+"'s studies", total, int64(len(list)))
		var subInstances, subBytes int64
		for _, ses := range list {
			seriesList, total := catalogPages(e, 1000, func(p master.Page) (tenant.CatalogPage[tenant.CatalogSeries], error) {
				return e.p.ListSeries(e.ctx, tenant.SeriesFilter{Order: tenant.OrderLabel, PatientLabel: sub.Label, StudyLabel: ses.Label}, p)
			})
			e.wantTotal(when+": the count of "+ses.Label+"'s series", total, int64(len(seriesList)))
			var sesInstances, sesBytes int64
			for _, sc := range seriesList {
				held := allPages(e, 1000, func(p master.Page) ([]tenant.SeriesInstance, string, error) {
					return e.p.ListHeldInstances(e.ctx, label.Path{Patient: sub.Label, Study: ses.Label, Series: sc.Label}, p)
				})
				var bytes int64
				for _, in := range held {
					bytes += in.Size
				}
				if sc.Instances != int64(len(held)) || sc.Bytes != bytes {
					e.Errorf("%s: series %s/%s/%s totals %d instances, %d bytes; it holds %d, %d", when, sub.Label, ses.Label, sc.Label,
						sc.Instances, sc.Bytes, len(held), bytes)
				}
				if sc.Updated.Before(sc.Created) {
					e.Errorf("%s: series %s was updated before it was made", when, sc.Label)
				}
				sesInstances, sesBytes = sesInstances+sc.Instances, sesBytes+sc.Bytes
			}
			if ses.Series != int64(len(seriesList)) || ses.Instances != sesInstances || ses.Bytes != sesBytes {
				e.Errorf("%s: study %s/%s totals %d series, %d instances, %d bytes; its series count %d, %d, %d", when, sub.Label, ses.Label,
					ses.Series, ses.Instances, ses.Bytes, len(seriesList), sesInstances, sesBytes)
			}
			if ses.Updated.Before(ses.Created) {
				e.Errorf("%s: study %s was updated before it was made", when, ses.Label)
			}
			seriesCount += int64(len(seriesList))
			subInstances, subBytes = subInstances+sesInstances, subBytes+sesBytes
		}
		if sub.Studies != int64(len(list)) || sub.Instances != subInstances || sub.Bytes != subBytes {
			e.Errorf("%s: patient %s totals %d studies, %d instances, %d bytes; its studies count %d, %d, %d", when, sub.Label,
				sub.Studies, sub.Instances, sub.Bytes, len(list), subInstances, subBytes)
		}
		if sub.Updated.Before(sub.Created) {
			e.Errorf("%s: patient %s was updated before it was made", when, sub.Label)
		}
		studies += int64(len(list))
		instances += subInstances
	}
	want := tenant.CatalogCounts{Patients: int64(len(patients)), Studies: studies, Series: seriesCount, Instances: instances}
	if totals != want {
		e.Errorf("%s: the catalog's totals %+v; a count gives %+v", when, totals, want)
	}
}

// testCatalogTotals guards the running totals of patients and studies
// (and the series' and the tenant's) against a recount after each path that
// adds held instances or could seem to: a reception's commits, a commit
// written again after a crash (which moves neither the patient's nor the
// series' update time), a file sent again (a duplicate, which adds
// nothing), claims released when a reception fails, a quarantined file
// released into a new reception and archived, and a failed reception
// retried after part of it was archived (what it held counted once).
func testCatalogTotals(e *penv) {
	e.catalogTenant()
	e.wantTotalsRecounted("after the receptions")

	// A commit written again: its instances are counted once.
	r1, _, err := e.p.Reception(e.ctx, e.receptionOf(uidOf(1, 1)))
	e.ok("Reception", err)
	path := label.Path{Patient: "pat-a", Study: "stu-1", Series: "ser-t1"}
	held := allPages(e, 1000, func(p master.Page) ([]tenant.SeriesInstance, string, error) {
		return e.p.ListHeldInstances(e.ctx, path, p)
	})
	again := tenant.SeriesCommit{ReceptionID: r1.ID, StudyUID: r1.StudyUID, SeriesUID: seriesOf(1, 0), PatientLabel: path.Patient,
		StudyLabel: path.Study, SeriesLabel: path.Series, Storage: "store", At: at(150), Values: tenant.SeriesValuesOf("", "MR", "", "")}
	for _, in := range held {
		again.Instances = append(again.Instances, tenant.ConfirmedInstance{SOPInstanceUID: in.SOPInstanceUID, Key: in.Key,
			Length: in.Length, Size: in.Size, ArchivedSHA256: in.ArchivedSHA256})
	}
	seriesBefore, err := e.p.CatalogSeries(e.ctx, path)
	e.ok("CatalogSeries", err)
	_, err = e.p.CommitSeries(e.ctx, again)
	e.ok("CommitSeries written again", err)
	e.wantTotalsRecounted("after a commit written again")
	sub, err := e.p.CatalogPatient(e.ctx, "pat-a")
	e.ok("CatalogPatient", err)
	if !sub.Updated.Equal(at(20)) {
		e.Errorf("a commit that added nothing moved the patient's update time to %v", sub.Updated)
	}
	seriesAfter, err := e.p.CatalogSeries(e.ctx, path)
	e.ok("CatalogSeries", err)
	if !seriesAfter.Updated.Equal(seriesBefore.Updated) {
		e.Errorf("a commit that added nothing moved the series' update time from %v to %v", seriesBefore.Updated, seriesAfter.Updated)
	}

	// The same files sent again: duplicates, and a claim of a new file that
	// its reception's failure releases.
	r, _, err := e.p.OpenReception(e.ctx, "recv-a", uidOf(1, 1), e.id("rc"), at(160))
	e.ok("OpenReception", err)
	var files []tenant.ReceivedFile
	for _, in := range held {
		files = append(files, tenant.ReceivedFile{ReceptionID: r.ID, SOPInstanceUID: in.SOPInstanceUID, SeriesUID: seriesOf(1, 0),
			StudyUID: r.StudyUID, SOPClassUID: "1.2.840.10008.5.1.4.1.1.4", TransferSyntaxUID: "1.2.840.10008.1.2.1", Size: in.Size,
			SHA256: in.SHA256, Incoming: r.ID + "/" + in.SOPInstanceUID, Association: "assoc9"})
	}
	extra := files[0]
	extra.SOPInstanceUID, extra.SHA256, extra.Incoming = instanceOf(1, 0, 50), sum(4242), r.ID+"/extra"
	_, err = e.p.AddReceivedFiles(e.ctx, append(append([]tenant.ReceivedFile{}, files...), extra), at(161), nil)
	e.ok("AddReceivedFiles", err)
	r = e.stepTo(r, reception.Identified, "store")
	claims := []tenant.InstanceClaim{claimOf(extra)}
	for _, f := range files {
		claims = append(claims, claimOf(f))
	}
	answers := e.claim(r, claims...)
	for i, a := range answers[1:] {
		e.wantDup("a file sent again", a, tenant.SameFile, files[i].SHA256, "")
	}
	e.wantTotalsRecounted("with an instance claimed and not confirmed")
	e.failReception(r)
	e.wantTotalsRecounted("after the claims of a failed reception are released")

	// A quarantined file released into a new reception and archived.
	q := e.releasedFile()
	rel, err := e.p.ReleaseQuarantined(e.ctx, q.ID, tenant.ReleaseAsIs, "", e.id("rc"), at(220), e.audit(), nil)
	e.ok("ReleaseQuarantined", err)
	joined, _, err := e.p.Reception(e.ctx, rel.ReleaseReception)
	e.ok("Reception", err)
	joined = e.stepTo(joined, reception.Identified, "store")
	got := allPages(e, 1000, func(p master.Page) ([]tenant.ReceivedFile, string, error) {
		return e.p.ReceivedFiles(e.ctx, joined.ID, p)
	})
	e.commitValues(joined, label.Path{Patient: "pat-r", Study: "stu-r", Series: "ser-r"}, 230, tenant.SeriesValuesOf("20240101", "US", "", ""), got)
	e.wantTotalsRecounted("after a released file is archived")
	if s, err := e.p.CatalogPatient(e.ctx, "pat-r"); err != nil || s.Instances != 1 {
		e.Errorf("the patient of a released file: %+v, %v", s, err)
	}

	// A failed reception that archived part of its files, retried.
	r = e.openReception("recv-b", 99, at(300))
	var parts []tenant.ReceivedFile
	for k := range 3 {
		f := file(r, 99, 10000+k)
		parts = append(parts, f)
	}
	_, err = e.p.AddReceivedFiles(e.ctx, parts, at(301), nil)
	e.ok("AddReceivedFiles", err)
	r = e.stepTo(r, reception.Identified, "store")
	retryPath := label.Path{Patient: "pat-01", Study: "stu-" + r.ID, Series: "ser-retry"}
	e.commitValues(r, retryPath, 310, tenant.SeriesValuesOf("", "MR", "", ""), parts[:1])
	e.wantTotalsRecounted("after part of a reception is archived")
	e.failReception(r)
	_, retry, err := e.p.RetryReception(e.ctx, r.ID, e.id("rr"), "", at(320), e.audit(), nil)
	e.ok("RetryReception", err)
	retry = e.stepTo(retry, reception.Identified, "store")
	again2 := allPages(e, 1000, func(p master.Page) ([]tenant.ReceivedFile, string, error) {
		return e.p.ReceivedFiles(e.ctx, retry.ID, p)
	})
	e.commitValues(retry, retryPath, 330, tenant.SeriesValuesOf("", "MR", "", ""), again2)
	e.wantTotalsRecounted("after a retry")
	ses, err := e.p.CatalogStudy(e.ctx, "pat-01", "stu-"+r.ID)
	e.ok("CatalogStudy", err)
	if ses.Instances != 3 || ses.Series != 1 || !ses.Updated.Equal(at(330)) || ses.Receiver != "recv-b" {
		e.Errorf("the study of a retried reception: %+v, want its 3 instances counted once", ses)
	}
}

// receptionOf returns the id of the first arrival of the study.
func (e *penv) receptionOf(studyUID string) string {
	e.Helper()
	list, _, err := e.p.ListReceptions(e.ctx, tenant.ReceptionFilter{StudyUID: studyUID}, master.Page{Limit: 1000})
	e.ok("ListReceptions", err)
	if len(list) == 0 {
		e.Fatalf("no reception of study %s", studyUID)
	}
	return list[len(list)-1].ID
}

// releasedFile receives one file of a new study at recv-a, holds it in
// quarantine as a label the rule could not make, and ends its reception,
// so a release of the record opens a new reception; it returns the record.
func (e *penv) releasedFile() tenant.QuarantinedFile {
	e.Helper()
	r := e.openReception("recv-a", 9, at(200))
	f := file(r, 9, 9001)
	_, err := e.p.AddReceivedFiles(e.ctx, []tenant.ReceivedFile{f}, at(201), nil)
	e.ok("AddReceivedFiles", err)
	q := tenant.QuarantinedFile{ID: e.id("q"), Reason: tenant.QuarantineBadLabel,
		Details: map[string]string{"label": "patient", "fault": tenant.FaultEmpty}, Receiver: "recv-a", ReceptionID: r.ID,
		SOPInstanceUID: f.SOPInstanceUID, StudyUID: f.StudyUID, SeriesUID: f.SeriesUID, SOPClassUID: f.SOPClassUID,
		TransferSyntaxUID: f.TransferSyntaxUID, SHA256: f.SHA256, Size: f.Size, Incoming: f.Incoming, ContentKept: true, Quarantined: at(202)}
	_, err = e.p.HoldFiles(e.ctx, []tenant.QuarantinedFile{q}, nil)
	e.ok("HoldFiles", err)
	e.stepTo(r, reception.Done, "store")
	return q
}
