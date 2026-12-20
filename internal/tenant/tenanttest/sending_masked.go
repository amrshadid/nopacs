// SPDX-License-Identifier: Apache-2.0

package tenanttest

import (
	"errors"
	"fmt"
	"time"

	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// maskedAudit returns a new audit entry of a masked key's change, marked as
// the access check marks each.
func (e *senv) maskedAudit() master.AuditEntry {
	a := e.audit()
	a.Details = map[string]string{master.DetailMaskedCaller: "true"}
	return a
}

// testMaskedJobs guards whose a job is: a job, and each job of a batch
// send, made under a masked key's audit entry reads masked, in what the
// change answers and in every later read, and one made under a person's
// does not; a retry of a masked key's job is masked whoever retries it,
// and a masked key's retry of a person's job is masked too, while a
// person's retry of a person's job is not. A person's job a masked key lets go
// on after a pause is masked from then on, in the answer and in every later
// read, and a person's pause and resume after it leave it so; a masked key's
// pause of one, and its resume of one not paused, do not.
func testMaskedJobs(e *senv) {
	_, target := e.setup("orthanc", 1, 1)
	made, err := e.p.CreateJob(e.ctx, tenant.NewJob{ID: "m1", Sender: "orthanc", Target: target, Created: at(3600)}, e.maskedAudit(), nil)
	e.ok("CreateJob by a masked key", err)
	plain := e.createJob("p1", "orthanc", target, at(3600))
	batch, err := e.sendBatches().CreateSendJobs(e.ctx, []tenant.NewJob{{ID: "b-1", Sender: "orthanc", Target: target, Created: at(3600)}},
		e.maskedAudit(), nil)
	e.ok("CreateSendJobs by a masked key", err)
	if !made.Masked || plain.Masked || len(batch) != 1 || !batch[0].Masked {
		e.Errorf("the jobs made read masked %v, %v and %v; want the masked key's alone", made.Masked, plain.Masked, batch)
	}
	read := map[string]bool{}
	jobs, _, err := e.p.ListJobs(e.ctx, tenant.JobFilter{}, master.Page{Limit: 10})
	e.ok("ListJobs", err)
	for _, j := range jobs {
		read[j.ID] = j.Masked
	}
	for _, id := range []string{"m1", "b-1"} {
		j, err := e.p.Job(e.ctx, id)
		e.ok("Job", err)
		if !j.Masked || !read[id] {
			e.Errorf("the masked key's job %s reads masked %v, listed %v", id, j.Masked, read[id])
		}
	}
	if read["p1"] {
		e.Error("a person's job is listed as masked")
	}
	for i, id := range []string{"m1", "p1", "b-1"} {
		_, err := e.p.CancelJob(e.ctx, id, at(3700+i), e.audit(), nil)
		e.ok("CancelJob", err)
	}
	cases := []struct {
		of, retry string
		by        master.AuditEntry
		want      bool
	}{
		{"m1", "m1-r", e.audit(), true},
		{"p1", "p1-r", e.maskedAudit(), true},
		{"b-1", "b-1-r", e.audit(), true},
	}
	for _, c := range cases {
		_, r, err := e.p.RetryJob(e.ctx, c.of, c.retry, at(3800), c.by, nil)
		e.ok("RetryJob", err)
		if r.Masked != c.want {
			e.Errorf("the retry of %s reads masked %v, want %v", c.of, r.Masked, c.want)
		}
	}
	plain2 := e.createJob("p2", "orthanc", target, at(3900))
	_, err = e.p.CancelJob(e.ctx, plain2.ID, at(3910), e.audit(), nil)
	e.ok("CancelJob", err)
	_, r, err := e.p.RetryJob(e.ctx, "p2", "p2-r", at(3920), e.audit(), nil)
	e.ok("RetryJob", err)
	if r.Masked {
		e.Error("a person's retry of a person's job reads masked")
	}

	for i, c := range []struct {
		what   string
		paused bool
		by     master.AuditEntry
		want   bool
	}{
		{"a masked key's resume of a job not paused", false, e.maskedAudit(), false},
		{"a masked key's pause", true, e.maskedAudit(), false},
		{"a person's resume", false, e.audit(), false},
		{"a person's pause", true, e.audit(), false},
		{"a masked key's resume", false, e.maskedAudit(), true},
		{"a person's pause after it", true, e.audit(), true},
		{"a person's resume after it", false, e.audit(), true},
	} {
		j, err := e.sendBatches().PauseSendJob(e.ctx, "p2-r", c.paused, at(3930+i), c.by, nil)
		e.ok(c.what, err)
		got, err := e.p.Job(e.ctx, "p2-r")
		e.ok("Job", err)
		if j.Masked != c.want || got.Masked != c.want {
			e.Errorf("after %s the job answers masked %v and reads %v, want %v", c.what, j.Masked, got.Masked, c.want)
		}
	}
}

// testStopJobUnit guards the server's stop of a job by its unit: the job
// ends canceled with the reason given, its queued units with it, its event
// written and the server's audit entry kept, while the unit held stays its
// worker's to end, with what it records meanwhile counted; a stop of an
// ended job answers it as it stands and writes nothing; a lease lost is
// ErrLeaseLost, and a reason that is no text, Invalid.
func testStopJobUnit(e *senv) {
	_, target := e.setup("orthanc", 3, 2)
	e.createJob("j1", "orthanc", target, at(3600))
	e.list("orthanc", at(3600))
	w := e.claim("orthanc", "w", at(3700))
	_, err := e.p.StartJobUnit(e.ctx, w.Fence(), at(3700))
	e.ok("StartJobUnit", err)
	_, err = e.p.StopJobUnit(e.ctx, w.Fence(), "", at(3705), e.audit())
	e.wantKind("StopJobUnit with no reason", err, fault.Invalid)
	start := e.now()
	stop := e.audit()
	j, err := e.p.StopJobUnit(e.ctx, w.Fence(), tenant.JobReasonMaskedSender, at(3710), stop)
	e.ok("StopJobUnit", err)
	if j.State != tenant.JobCanceled || j.Reason != tenant.JobReasonMaskedSender || !j.Ended.Equal(at(3710)) || j.Counts.SeriesDone != 2 {
		e.Errorf("a job stopped reads %+v, want canceled with its reason and its two queued series ended", j)
	}
	if _, err := e.p.ClaimWork(e.ctx, tenant.SendKind("orthanc"), "w2", at(3720), time.Minute); fault.KindOf(err) != fault.NotFound {
		e.Errorf("a queued unit of a stopped job is still claimed (%v)", err)
	}
	if s := steps(e.jobEvents(start), "j1"); fmt.Sprint(s) != "[canceled]" {
		e.Errorf("the stop's events: %v, want one", s)
	}
	ins := e.instances(w, "")
	end, err := e.p.EndJobSeries(e.ctx, progress(w, "", ins[:1], 0, allSent, at(3730)))
	e.ok("EndJobSeries after a stop", err)
	if end.State != tenant.JobCanceled || end.Counts.InstancesSent != 1 || end.Counts.SeriesDone != 3 {
		e.Errorf("the unit's end after a stop leaves %+v, want its instance counted and every series done", end)
	}
	if n := e.auditCount(stop.ID); n != 1 {
		e.Errorf("the stop's audit entry was written %d times, want once", n)
	}
	// The unit's lease has ended with it: a stop by it now is refused.
	_, err = e.p.StopJobUnit(e.ctx, w.Fence(), tenant.JobReasonMaskedSender, at(3740), e.audit())
	if !errors.Is(err, tenant.ErrLeaseLost) {
		e.Errorf("StopJobUnit of a unit ended = %v, want ErrLeaseLost", err)
	}

	// A job canceled by a person while its unit is held: the stop answers
	// it as it stands and writes no entry.
	e.createJob("j2", "orthanc", target, at(4000))
	w = e.claim("orthanc", "w", at(4000))
	_, err = e.p.StartJobUnit(e.ctx, w.Fence(), at(4000))
	e.ok("StartJobUnit", err)
	_, err = e.p.CancelJob(e.ctx, "j2", at(4010), e.audit(), nil)
	e.ok("CancelJob", err)
	late := e.audit()
	j, err = e.p.StopJobUnit(e.ctx, w.Fence(), tenant.JobReasonMaskedSender, at(4020), late)
	if err != nil || j.Reason != tenant.JobReasonCanceled || !j.Ended.Equal(at(4010)) {
		e.Errorf("StopJobUnit of a job canceled = %+v, %v; want it as it stands", j, err)
	}
	if n := e.auditCount(late.ID); n != 0 {
		e.Errorf("a stop of an ended job wrote %d audit entries", n)
	}
}

// auditCount returns how many entries of the tenant's log have the id.
func (e *senv) auditCount(id string) int {
	e.Helper()
	n := 0
	page := master.Page{Limit: master.MaxPageLimit}
	for {
		entries, next, err := e.s.ListAudit(e.ctx, master.AuditFilter{}, page)
		e.ok("ListAudit", err)
		for _, a := range entries {
			if a.ID == id {
				n++
			}
		}
		if next == "" {
			return n
		}
		page.Cursor = next
	}
}
