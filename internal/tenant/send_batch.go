// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// SendBatches makes many send jobs at once and pauses and resumes a send
// job. A store that keeps jobs implements it; the API reaches it by a type
// assertion, as it reaches DeleteBatches.
type SendBatches interface {
	// CreateSendJobs makes every job of jobs, each a send job to the same
	// sender with its own target, and its listing unit, in one transaction
	// with one audit entry: all are made or none. A sender the tenant does
	// not have is a precondition failure; a target the catalog does not
	// hold is NotFound naming its place in the list ("target 3"); an empty
	// list, jobs of more than one sender or of another kind, and an id
	// taken twice, are Invalid. Each job is a masked key's when the audit
	// entry is (MaskedJob, Job.Masked).
	CreateSendJobs(ctx context.Context, jobs []NewJob, audit master.AuditEntry, guard Guard) ([]Job, error)
	// PauseSendJob pauses a send job not ended (paused true) or lets it go
	// on, with its audit entry in the same transaction, and returns it. A
	// paused job's units not leased wait with no attempt spent until it is
	// resumed; a unit sending stops at its next record of progress
	// (JobPaused, read with the job). A job already in the state asked is
	// answered as it stands; an ended job, or one of another kind, is a
	// precondition failure; a job not there is NotFound. A job a masked key
	// lets go on (MaskedJob) is that key's from then on (Job.Masked), as a
	// retry it makes is, whoever made the job.
	PauseSendJob(ctx context.Context, id string, paused bool, now time.Time, audit master.AuditEntry, guard Guard) (Job, error)
}

// MaxSendBatch is the most jobs one CreateSendJobs makes, the bound of the
// setting job.send-batch-max.
const MaxSendBatch = 100000

// PausedUntil is the time a paused send job's units wait until: far enough
// that no claim reaches them, until a resume makes them due now.
var PausedUntil = time.Date(9000, 1, 1, 0, 0, 0, 0, time.UTC)

// ReasonPaused is the reason a paused job's unit is given back with.
const ReasonPaused = "paused"
