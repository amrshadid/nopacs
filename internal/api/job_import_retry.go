// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/access"
	"github.com/amrshadid/nopacs/internal/dirimport"
	"github.com/amrshadid/nopacs/internal/fault"
	"github.com/amrshadid/nopacs/internal/master"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// retryImportJob makes the new import job RetryJob answers for the ended
// import job id (job.proto, RetryJob): the same receiver, path, map as kept
// and map configuration, its units those that failed, were canceled, lost a
// file or skipped one that may be DICOM the archive lacks. Before the store
// makes it, the receiver, its root, the path and the kept map pass every
// check CreateJob makes of an import job, against the receiver as it is
// now, outside the lock of the installation's places as CreateJob does, and
// the receiver and its root are read again under the lock so a change
// between the two refuses the retry. A job not ended, and one retried
// already, go to the store as they are: it answers the first with its
// refusal and the second with the retry made then, with no file system
// read.
func (s jobService) retryImportJob(ctx context.Context, d access.Decision, p tenant.Pipeline, st tenant.Store, req *v1.RetryJobRequest) (*v1.RetryJobResponse, error) {
	c := s.c
	newID := c.newID()
	if master.ValidateID("job id", newID) != nil {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: the id source made a job id that is not valid"))
	}
	full, err := p.ImportJob(ctx, req.GetId())
	if err != nil {
		return nil, c.failIn(d, st, jobError(err))
	}
	spec := full.Import
	if spec == nil {
		return nil, c.failIn(d, st, fault.New(fault.Internal, "api: an import job has no import"))
	}
	checks := full.RetryJob == "" && full.State.Ended()
	var rcv tenant.Receiver
	var rootPath string
	if checks {
		rcv, rootPath, err = c.importJobPlace(ctx, p, spec.Receiver)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		// A receiver changed in what its folders, map or naming depend on is
		// refused first, in its own words, rather than by whichever check of
		// the new rules fails first.
		if spec.Shape != tenant.ImportShape(rcv) {
			return nil, c.failIn(d, st, tenant.Precondition(tenant.ImportShapeChanged))
		}
		// The retry reads the map the job kept, never the receiver's file: a
		// job that kept none made no map, so none is read for it now.
		kept := rcv
		kept.Import.MapFile = ""
		checkCtx, cancel := context.WithTimeout(ctx, c.importCheckBound())
		_, err = dirimport.CheckJob(checkCtx, c.jobRoots(), req.GetTenant(), st, kept,
			tenant.ImportJob{Receiver: spec.Receiver, Path: spec.Path, MapFile: spec.MapFile, MapCSV: spec.MapCSV, Map: spec.Map})
		cancel()
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
	}
	// Under the lock a change or removal of an import receiver, and a
	// change of import.roots, takes.
	c.places.RLock()
	defer c.places.RUnlock()
	if checks {
		now, nowPath, err := c.importJobPlace(ctx, p, spec.Receiver)
		if err != nil {
			return nil, c.failIn(d, st, err)
		}
		if !now.Updated.Equal(rcv.Updated) || nowPath != rootPath {
			return nil, c.failIn(d, st, fault.New(fault.Unavailable, "import job: the receiver "+spec.Receiver+
				" or its root changed while the retry was checked; ask for the retry again"))
		}
	}
	// A job retried already is answered as it stands whatever the receiver
	// is now, so the shape is read only when there is a retry to make; the
	// store compares it with the job's.
	shape := ""
	if checks {
		shape = tenant.ImportShape(rcv)
	}
	ended, retry, err := p.RetryImportJob(ctx, req.GetId(), newID, shape, c.now(), changeEntry(d, access.Facts{}), c.roleGuard(d, master.RoleOperator))
	if err != nil {
		return nil, c.failIn(d, st, jobError(err))
	}
	c.sendersChanged(req.GetTenant())
	views := c.newJobViews(d, p, req.GetTenant())
	return &v1.RetryJobResponse{Job: views.message(ctx, ended), Retry: views.message(ctx, retry)}, nil
}

// jobError returns err, a not found failure worded as the contract's "the
// tenant has no job with that id".
func jobError(err error) error {
	if fault.KindOf(err) == fault.NotFound {
		return fault.Wrap(fault.NotFound, err, messageNoJob)
	}
	return err
}
