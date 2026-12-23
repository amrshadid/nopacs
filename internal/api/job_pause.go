// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/gen/nopacs/v1/nopacsv1connect"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// PauseJob pauses a send job or a batch delete job: it stays in its state
// and starts no more work until it is resumed.
func (s jobService) PauseJob(ctx context.Context, req *v1.PauseJobRequest) (*v1.PauseJobResponse, error) {
	j, err := s.pause(ctx, nopacsv1connect.JobServicePauseJobProcedure, req.GetTenant(), req.GetId(), true)
	if err != nil {
		return nil, err
	}
	return &v1.PauseJobResponse{Job: j}, nil
}

// ResumeJob lets a paused send job or batch delete job go on.
func (s jobService) ResumeJob(ctx context.Context, req *v1.ResumeJobRequest) (*v1.ResumeJobResponse, error) {
	j, err := s.pause(ctx, nopacsv1connect.JobServiceResumeJobProcedure, req.GetTenant(), req.GetId(), false)
	if err != nil {
		return nil, err
	}
	return &v1.ResumeJobResponse{Job: j}, nil
}

// pause pauses (paused true) or resumes the job of id, checking in the
// change's transaction that the caller still holds the role it needs on
// the tenant: operator, but admin to resume a batch delete, which deletes
// again, as the batch needed. A masked key's resume is judged by the job's
// kind, which only the job tells: a send job's as a new send job to its
// sender is, and a batch delete's is refused, as its making is. A kind that
// does not pause is a precondition failure.
func (s jobService) pause(ctx context.Context, procedure, tenantName, id string, paused bool) (*v1.Job, error) {
	c := s.c
	d, err := c.changing(ctx, procedure)
	if err != nil {
		return nil, err
	}
	p, st, err := c.inTenant(ctx, d, tenantName, nil)
	if err != nil {
		return nil, err
	}
	if err := serverID("id", id); err != nil {
		return nil, c.failIn(d, st, err)
	}
	if err := noJobFor(ctx, d, p, id); err != nil {
		return nil, c.failIn(d, st, err)
	}
	j, err := p.Job(ctx, id)
	switch {
	case fault.KindOf(err) == fault.NotFound:
		return nil, c.failIn(d, st, fault.Wrap(fault.NotFound, err, messageNoJob))
	case err != nil:
		return nil, c.failIn(d, st, err)
	case j.Kind == tenant.JobSend:
		if !paused {
			// A resume lets data go again, so a masked key's is judged as a
			// new send job to the job's sender is.
			if err := c.refuseMaskedSendOf(ctx, d, p, st, tenantName, j); err != nil {
				return nil, err
			}
		}
		sb, ok := st.(tenant.SendBatches)
		if !ok {
			return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the tenant's store does not pause send jobs"))
		}
		out, err := sb.PauseSendJob(ctx, id, paused, c.now(), changeEntry(d, access.Facts{}), c.roleGuard(d, master.RoleOperator))
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		// The send workers look again at once, so a resumed job's units
		// are claimed without waiting for the next round.
		c.sendersChanged(tenantName)
		return c.newJobViews(d, p, tenantName).message(ctx, out), nil
	case j.Kind != tenant.JobDeleteBatch:
		return nil, c.failIn(d, st, precondition("only a send job or a batch delete job pauses in this version; this job is of kind "+string(j.Kind)))
	}
	role := master.RoleOperator
	if !paused {
		if d.Masked() {
			// A resume deletes in bulk again, which the access check
			// refuses a masked key where the request alone says so
			// (access.Requirement.DeletesInBulk); answered as it answers,
			// before the role, so a masked admin is told why too.
			return nil, c.failWith(d, nil, access.Facts{TenantName: tenantName, Object: id}, fault.New(fault.Denied, access.MessageMaskedBulk))
		}
		// Checked first, so an operator is told the role it lacks
		// whatever the store would say of the job, and again in the
		// change's transaction, as every role is.
		role = master.RoleAdmin
		if err := c.roleGuard(d, role)(ctx); err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	db, err := deleteBatches(st)
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	bj, err := db.PauseDeleteBatch(ctx, id, paused, c.now(), changeEntry(d, access.Facts{}), c.roleGuard(d, role))
	if err != nil {
		return nil, c.failIn(d, st, err)
	}
	return c.newJobViews(d, p, tenantName).message(ctx, bj.Job), nil
}
