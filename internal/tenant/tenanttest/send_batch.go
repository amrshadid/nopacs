// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"strings"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// sendBatches returns the store's batch sends, failing the test when the
// store has none.
func (e *senv) sendBatches() tenant.SendBatches {
	e.Helper()
	sb, ok := e.p.(tenant.SendBatches)
	if !ok {
		e.Fatalf("the store does not implement tenant.SendBatches")
	}
	return sb
}

// testCreateSendJobs guards a batch send: every job is made in one
// transaction, each a queued send job with its own listing unit and event,
// under one audit entry; a target the catalog does not hold refuses the
// whole batch, naming its place, and makes none; jobs of two senders, an
// empty batch and an id given twice are Invalid; a sender not there is a
// precondition failure.
func testCreateSendJobs(e *senv) {
	e.setup("orthanc", 2, 1)
	e.createSender("pacs")
	sb := e.sendBatches()
	// Two targets the catalog holds, the patient and its study, and one
	// it does not.
	series := func(s string) tenant.JobTarget {
		switch s {
		case "ser-1":
			return tenant.JobTarget{PatientLabel: "pat-01"}
		case "ser-2":
			return tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-1"}
		}
		return tenant.JobTarget{PatientLabel: "pat-01", StudyLabel: "stu-9"}
	}
	j := func(id, sender string, t tenant.JobTarget) tenant.NewJob {
		return tenant.NewJob{ID: id, Sender: sender, Target: t, Created: at(100)}
	}
	_, err := sb.CreateSendJobs(e.ctx, nil, e.audit(), nil)
	e.wantKind("CreateSendJobs of no job", err, fault.Invalid)
	_, err = sb.CreateSendJobs(e.ctx, []tenant.NewJob{j("b-1", "orthanc", series("ser-1")), j("b-2", "pacs", series("ser-2"))}, e.audit(), nil)
	e.wantKind("CreateSendJobs to two senders", err, fault.Invalid)
	_, err = sb.CreateSendJobs(e.ctx, []tenant.NewJob{j("b-1", "orthanc", series("ser-1")), j("b-1", "orthanc", series("ser-2"))}, e.audit(), nil)
	e.wantKind("CreateSendJobs repeating an id", err, fault.Invalid)
	_, err = sb.CreateSendJobs(e.ctx, []tenant.NewJob{j("b-1", "missing", series("ser-1"))}, e.audit(), nil)
	e.wantPrecondition("CreateSendJobs to a sender not there", err)
	_, err = sb.CreateSendJobs(e.ctx, []tenant.NewJob{j("b-1", "orthanc", series("ser-1")), j("b-2", "orthanc", series("ser-9"))}, e.audit(), nil)
	e.wantKind("CreateSendJobs with a target not there", err, fault.NotFound)
	if err == nil || !strings.Contains(fault.Message(err), "target 2") {
		e.Errorf("a batch's missing target is told as %v, want its place", err)
	}
	if _, err := e.p.Job(e.ctx, "b-1"); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a batch refused made its first job (%v)", err)
	}
	start := e.now()
	jobs, err := sb.CreateSendJobs(e.ctx, []tenant.NewJob{j("b-1", "orthanc", series("ser-1")), j("b-2", "orthanc", series("ser-2"))}, e.audit(), nil)
	e.ok("CreateSendJobs", err)
	if len(jobs) != 2 || jobs[0].ID != "b-1" || jobs[1].ID != "b-2" || jobs[1].Target != series("ser-2") ||
		jobs[0].State != tenant.JobQueued || jobs[0].Kind != tenant.JobSend || jobs[0].CreatedByKeyID != "K1234567890a" {
		e.Fatalf("a batch made %+v", jobs)
	}
	if ev := e.jobEvents(start); len(ev) != 2 {
		e.Errorf("a batch of two wrote %d job events, want 2", len(ev))
	}
	for range 2 {
		if w := e.claim("orthanc", "w", at(100)); w.MaxAttempts != tenant.JobUnitAttempts {
			e.Errorf("a batch job's listing unit reads %+v", w)
		}
	}
}

// testPauseSendJob guards pausing a send job: its queued units are claimed
// by nobody until the resume, which makes them due at once; a unit given
// back while its job is paused waits for the resume whatever its reason,
// and one given back as paused after the resume is due at once; a paused
// job's unit does not make it running; an ended job is a precondition
// failure and a job not there NotFound.
func testPauseSendJob(e *senv) {
	_, target := e.setup("orthanc", 2, 1)
	sb := e.sendBatches()
	// Made an hour after the archive, as every job here, so its series are
	// the job's.
	e.createJob("j1", "orthanc", target, at(3600))
	j, err := sb.PauseSendJob(e.ctx, "j1", true, at(110), e.audit(), nil)
	e.ok("PauseSendJob", err)
	if !j.Paused || j.State != tenant.JobQueued {
		e.Errorf("a job paused reads %+v", j)
	}
	if again, err := sb.PauseSendJob(e.ctx, "j1", true, at(111), e.audit(), nil); err != nil || !again.Paused {
		e.Errorf("a job paused again = %+v, %v; want it as it stands", again, err)
	}
	if got, err := e.p.Job(e.ctx, "j1"); err != nil || !got.Paused {
		e.Errorf("Job of a paused job = %+v, %v", got, err)
	}
	if _, err := e.p.ClaimWork(e.ctx, tenant.SendKind("orthanc"), "w", at(5000), time.Minute); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a paused job's unit was claimed (%v)", err)
	}
	j, err = sb.PauseSendJob(e.ctx, "j1", false, at(200), e.audit(), nil)
	e.ok("PauseSendJob resume", err)
	if j.Paused {
		e.Errorf("a job resumed reads %+v", j)
	}
	j = e.list("orthanc", at(210))
	if j.Counts.Series != 2 {
		e.Fatalf("the job listed %d series, want 2: %+v", j.Counts.Series, j)
	}
	w := e.claim("orthanc", "w", at(220))
	_, err = sb.PauseSendJob(e.ctx, "j1", true, at(230), e.audit(), nil)
	e.ok("PauseSendJob", err)
	e.ok("ReleaseJobUnit", e.p.ReleaseJobUnit(e.ctx, w.Fence(), at(240), "sender down", at(240)))
	if _, err := e.p.ClaimWork(e.ctx, tenant.SendKind("orthanc"), "w", at(9000), time.Minute); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a unit of a paused job was claimed after it was given back (%v)", err)
	}
	_, err = sb.PauseSendJob(e.ctx, "j1", false, at(300), e.audit(), nil)
	e.ok("PauseSendJob resume", err)
	w = e.claim("orthanc", "w", at(300))
	e.ok("ReleaseJobUnit", e.p.ReleaseJobUnit(e.ctx, w.Fence(), tenant.PausedUntil, tenant.ReasonPaused, at(310)))
	e.claim("orthanc", "w", at(310))
	e.claim("orthanc", "w", at(310))
	_, err = e.p.CancelJob(e.ctx, "j1", at(320), e.audit(), nil)
	e.ok("CancelJob", err)

	// Another sender, so no unit of j1 left leased is claimed here.
	e.createSender("pacs")
	e.createJob("j2", "pacs", target, at(3600))
	_, err = sb.PauseSendJob(e.ctx, "j2", true, at(400), e.audit(), nil)
	e.ok("PauseSendJob", err)
	_, err = sb.PauseSendJob(e.ctx, "j2", false, at(401), e.audit(), nil)
	e.ok("PauseSendJob resume", err)
	w = e.claim("pacs", "w", at(402))
	_, err = sb.PauseSendJob(e.ctx, "j2", true, at(403), e.audit(), nil)
	e.ok("PauseSendJob", err)
	u, err := e.p.StartJobUnit(e.ctx, w.Fence(), at(404))
	e.ok("StartJobUnit", err)
	if !u.Job.Paused || u.Job.State != tenant.JobQueued {
		e.Errorf("a paused job's unit started it: %+v", u.Job)
	}
	_, err = e.p.CancelJob(e.ctx, "j2", at(500), e.audit(), nil)
	e.ok("CancelJob", err)
	if got, err := e.p.Job(e.ctx, "j2"); err != nil || got.Paused {
		e.Errorf("a canceled job reads paused: %+v, %v", got, err)
	}
	_, err = sb.PauseSendJob(e.ctx, "j2", false, at(501), e.audit(), nil)
	e.wantPrecondition("PauseSendJob of an ended job", err)
	_, err = sb.PauseSendJob(e.ctx, "missing", true, at(501), e.audit(), nil)
	e.wantKind("PauseSendJob of a job not there", err, fault.NotFound)
}
