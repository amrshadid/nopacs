// SPDX-License-Identifier: Apache-2.0

package tenant

import (
	"context"
	"strconv"
	"time"

	"github.com/amrshadid/nopacs/internal/master"
)

// The kinds of a retrieve a DIMSE receiver answers for the tenant (PS3.4
// C.4.2, C.4.3): synchronous on the requestor's association, as the
// standard makes them, so a job of these kinds has no units of work. It is
// made running when its first instance is about to go, records what it
// sent as it goes, and is ended by the receiver that runs it; one a server
// stopped in is failed when its receiver next starts, or, for a receiver
// removed or disabled since, when the server next starts (FailQRJobs).
const (
	// JobQRMove is a C-MOVE: the archived instances sent to one of the
	// tenant's DIMSE senders on an association of their own.
	JobQRMove JobKind = "qr_move"
	// JobQRGet is a C-GET: the archived instances sent back to the
	// requestor on its own association.
	JobQRGet JobKind = "qr_get"
)

// IsQR reports whether k is a retrieve a DIMSE receiver answers.
func (k JobKind) IsQR() bool { return k == JobQRMove || k == JobQRGet }

// The reasons a retrieve's job ends with, beside JobReasonCanceled (the
// requestor's C-CANCEL, PS3.4 C.4.2.3.1).
const (
	// JobReasonQRStopped is a retrieve whose receiver stopped, or whose
	// server stopped, before it ended.
	JobReasonQRStopped = "its receiver stopped before it ended"
	// JobReasonQRLost is a retrieve whose association ended before it did.
	JobReasonQRLost = "the association ended before it did"
	// JobReasonQRNotSent is a retrieve some of whose instances were never
	// sent: the destination could not be reached, or the requestor of a
	// C-GET accepted no context for them.
	JobReasonQRNotSent = "some instances were not sent"
)

// maxQRLevelLength bounds the level a retrieve's job records.
const maxQRLevelLength = 16

// QRJobStart is a retrieve's job to make, running.
type QRJobStart struct {
	// ID is the job's id, given by the caller.
	ID string
	// Kind is JobQRMove or JobQRGet.
	Kind JobKind
	// Receiver names the DIMSE receiver that answers it.
	Receiver string
	// CallingAE and Address are the requestor's Calling AE Title and
	// network address, as the association gave them; kept on the job, the
	// archive's own record of who took data, never in a log line.
	CallingAE, Address string
	// Destination names the sender a C-MOVE sends to; empty for a C-GET.
	Destination string
	// Level is the Query/Retrieve Level (0008,0052) of the request.
	Level string
	// Instances and Bytes are what the retrieve will send.
	Instances, Bytes int64
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless s can be made.
func (s QRJobStart) Validate() error {
	if err := master.ValidateID("job id", s.ID); err != nil {
		return err
	}
	if !s.Kind.IsQR() {
		return invalid("a retrieve's job is of kind qr_move or qr_get")
	}
	if err := ValidateName("receiver", s.Receiver); err != nil {
		return err
	}
	if s.CallingAE != "" {
		if err := ValidateAETitle(s.CallingAE); err != nil {
			return err
		}
	}
	if err := validateText("caller address", s.Address, 0, MaxAddressRange); err != nil {
		return err
	}
	switch {
	case s.Kind == JobQRMove:
		if err := ValidateSenderName(s.Destination); err != nil {
			return err
		}
	case s.Destination != "":
		return invalid("only a C-MOVE's job names a destination")
	}
	if err := validateText("level", s.Level, 1, maxQRLevelLength); err != nil {
		return err
	}
	if s.Instances < 0 || s.Bytes < 0 {
		return invalid("a retrieve's counts are not negative")
	}
	return master.ValidateTime("time", s.Now)
}

// QRJobProgress is what a running retrieve sent since its last write: the
// instances its destination took whole, those it could not send, and why.
type QRJobProgress struct {
	// ID is the job.
	ID string
	// Sent and SentBytes are the instances the peer accepted, its C-STORE
	// status Success.
	Sent, SentBytes int64
	// Warned and WarnedBytes are those it accepted with a warning (0001 or
	// Bxxx, PS3.4 B.2.3), each listed in Failures as a warning.
	Warned, WarnedBytes int64
	// Refused and RefusedBytes are those that failed, each listed in
	// Failures while the job lists fewer than Kept.
	Refused, RefusedBytes int64
	// Failures name the instances refused, each with its series' labels in
	// Path (which a retrieve's write reads, where a unit's ignores it), at
	// most MaxJobFailureBatch.
	Failures []JobFailure
	// Kept is the setting job.failures-kept as it applies on the tenant.
	Kept int
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless p can be written.
func (p QRJobProgress) Validate() error {
	if err := master.ValidateID("job id", p.ID); err != nil {
		return err
	}
	if p.Sent < 0 || p.SentBytes < 0 || p.Warned < 0 || p.WarnedBytes < 0 || p.Refused < 0 || p.RefusedBytes < 0 {
		return invalid("a retrieve's counts are not negative")
	}
	if len(p.Failures) > MaxJobFailureBatch {
		return invalid("a write records at most " + strconv.Itoa(MaxJobFailureBatch) + " failures")
	}
	for _, f := range p.Failures {
		if err := f.Validate(); err != nil {
			return err
		}
		if err := f.Path.Check(); err != nil {
			return invalid("a retrieve's failure names its series by labels")
		}
	}
	if p.Kept < 0 {
		return invalid("job.failures-kept is not negative")
	}
	return master.ValidateTime("time", p.Now)
}

// QRJobEnd ends a retrieve's job.
type QRJobEnd struct {
	// ID is the job.
	ID string
	// State is done, partial, failed or canceled.
	State JobState
	// Reason is why, one of the reasons of a retrieve, empty for done.
	Reason string
	// Now is when.
	Now time.Time
}

// Validate returns an Invalid error unless e can be written.
func (e QRJobEnd) Validate() error {
	if err := master.ValidateID("job id", e.ID); err != nil {
		return err
	}
	if !e.State.Ended() {
		return invalid("a retrieve's job ends done, partial, failed or canceled")
	}
	if err := validateText("job reason", e.Reason, 0, MaxFailureLength); err != nil {
		return err
	}
	return master.ValidateTime("time", e.Now)
}

// QRJob is a retrieve's job with what its own row keeps.
type QRJob struct {
	// Job is the job: its Receiver is the receiver that answered it.
	Job Job
	// CallingAE and Address are the requestor's.
	CallingAE, Address string
	// Destination names a C-MOVE's sender; empty for a C-GET.
	Destination string
	// Level is the Query/Retrieve Level of the request.
	Level string
}

// QueryRetrieveJobs is what the tenant's database keeps of the retrieves
// its DIMSE receivers answer (PS3.4 C.4.2, C.4.3): a row of jobs of kind
// JobQRMove or JobQRGet with its own row beside it. It has no units: the
// receiver runs it while the requestor waits. A person neither cancels nor
// retries one through the jobs (CancelJob and RetryJob refuse it): a
// retrieve is canceled by its requestor's C-CANCEL, and asked again by the
// requestor.
type QueryRetrieveJobs interface {
	// StartQRJob makes the job, running, with its event, and answers it.
	// An id taken is a conflict.
	StartQRJob(ctx context.Context, s QRJobStart) (Job, error)
	// RecordQRJob adds what the retrieve sent and refused since its last
	// write, lists the failures while the job lists fewer than p.Kept, and
	// writes a progress event at most every ProgressEventInterval. A job
	// ended refuses it.
	RecordQRJob(ctx context.Context, p QRJobProgress) (Job, error)
	// EndQRJob ends the job in e.State with its event, writing audit, the
	// retrieve's audit entry, in the same transaction: a retrieve sent data
	// out of the archive, and its entry is kept with the job's end or not at
	// all. One ended already (failed by FailQRJobs while it ran) is answered
	// as it is, its state unchanged, and audit is still written: the
	// retrieve ran and sent what it sent, whoever ended its job.
	EndQRJob(ctx context.Context, e QRJobEnd, audit master.AuditEntry) (Job, error)
	// FailQRJobs fails every running retrieve of the receiver with reason,
	// with their events and, in the same transaction, the audit entry entry
	// makes of each, and answers how many: a receiver that starts runs
	// none, so one still running was cut short by a stop, and its entry,
	// which its run never wrote, is written here.
	FailQRJobs(ctx context.Context, receiver, reason string, now time.Time, entry func(QRJob) master.AuditEntry) (int64, error)
	// QRJobReceivers answers the names of the receivers that have a
	// retrieve running, in order: those a server start must look at, since
	// a receiver removed or disabled while one ran never starts again to
	// fail it.
	QRJobReceivers(ctx context.Context) ([]string, error)
	// QRJob answers the retrieve's job of that id; NotFound for none, or
	// for a job of another kind.
	QRJob(ctx context.Context, id string) (QRJob, error)
}
