// SPDX-License-Identifier: Apache-2.0

package api

import (
	"strings"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/tenant"
)

// The phrases of a job held back, from the fixed set the contract has
// (job.proto, Job.reason); the store writes those of a job that ended.
const (
	reasonSenderDisabled = "sender disabled"
	reasonSenderDown     = "sender down"
)

// jobCountsMessage returns a job's counts as the contract writes them.
func jobCountsMessage(c tenant.JobCounts) *v1.JobCounts {
	return &v1.JobCounts{
		Instances: c.Instances, Bytes: c.Bytes, InstancesSent: c.InstancesSent, BytesSent: c.BytesSent,
		InstancesWarned: c.InstancesWarned, BytesWarned: c.BytesWarned, InstancesRefused: c.InstancesRefused,
		BytesRefused: c.BytesRefused, InstancesRemaining: c.InstancesRemaining(), BytesRemaining: c.BytesRemaining(),
		Series: c.Series, SeriesDone: c.SeriesDone, Listed: c.Listed,
	}
}

// jobMessage returns a job as the contract writes it. held is the phrase of
// why a job in progress is not moving, which the server knows from its view
// of the sender, empty for none; it is used only when the store wrote no
// reason of its own.
func jobMessage(j tenant.Job, held string) *v1.Job {
	m := &v1.Job{
		Id:     j.ID,
		State:  enumOf[v1.JobState](v1.JobState_value, "JOB_STATE_", string(j.State)),
		Counts: jobCountsMessage(j.Counts), Reason: j.Reason, CreatedByKeyId: j.CreatedByKeyID,
		CreateTime: timestamp(j.Created), StartTime: timestamp(j.Started), StateTime: timestamp(j.StateTime),
		EndTime: timestamp(j.Ended), RetryOf: j.RetryOf, RetryJob: j.RetryJob, FailuresNotListed: j.FailuresNotListed,
		Paused: j.Paused && !j.State.Ended(),
	}
	if m.Paused && m.Reason == "" {
		// A paused job waits for its resume before any sender's state.
		m.Reason = tenant.ReasonPaused
	}
	if m.Reason == "" && !j.State.Ended() {
		m.Reason = held
	}
	switch j.Kind {
	case tenant.JobSend:
		m.Kind = &v1.Job_Send{Send: &v1.SendJob{
			Sender: j.Sender, PatientLabel: j.Target.PatientLabel, StudyLabel: j.Target.StudyLabel,
			SeriesLabel: j.Target.SeriesLabel, Reception: j.ReceptionID, Receiver: j.Receiver,
		}}
	case tenant.JobDeid:
		m.Kind = &v1.Job_Deid{Deid: &v1.DeidJob{
			Mode:    enumOf[v1.DeidJobMode](v1.DeidJobMode_value, "DEID_JOB_MODE_", string(j.Mode)),
			Profile: j.Profile.Name, ProfileVersion: j.Profile.Version, PatientLabel: j.Target.PatientLabel,
			StudyLabel: j.Target.StudyLabel, SeriesLabel: j.Target.SeriesLabel,
		}}
	case tenant.JobScrub:
		m.Kind = &v1.Job_Scrub{Scrub: &v1.ScrubJob{Storage: j.Storage, Scheduled: j.Scheduled}}
	case tenant.JobRebuild:
		m.Kind = &v1.Job_Rebuild{Rebuild: rebuildMessage(j.Rebuild)}
	case tenant.JobImport:
		// Its paths are answered here; GetJob and ListJobs take them out
		// for a reader (hideImportPaths).
		m.Kind = &v1.Job_ImportJob{ImportJob: importJobMessage(j)}
	case tenant.JobRepair:
		r := &v1.RepairJob{}
		if j.Repair != nil {
			r = &v1.RepairJob{Storage: j.Repair.Storage, From: j.Repair.From, Findings: j.Repair.Findings, All: j.Repair.All, Automatic: j.Repair.Automatic}
		}
		m.Kind = &v1.Job_Repair{Repair: r}
	case tenant.JobReplicate:
		r := &v1.ReplicateJob{Mode: v1.ReplicateJobMode_REPLICATE_JOB_MODE_BACKFILL}
		if j.Replicate != nil {
			r.Replica, r.Primary, r.Scheduled = j.Replicate.Replica, j.Replicate.Primary, j.Replicate.Scheduled
		}
		m.Kind = &v1.Job_Replicate{Replicate: r}
	case tenant.JobDispose:
		// Its rule and reason are the dispose job's own rows
		// (disposeJobMessage), which a view reads.
		m.Kind = &v1.Job_Dispose{Dispose: &v1.DisposeJob{}}
	case tenant.JobDeleteBatch:
		// Its reason and whether it is paused are the batch job's own rows,
		// which a view reads.
		m.Kind = &v1.Job_DeleteBatch{DeleteBatch: &v1.DeleteBatchJob{}}
	case tenant.JobSearchBackfill:
		// Its attributes are the job's own row, which a view reads.
		m.Kind = &v1.Job_SearchBackfill{SearchBackfill: &v1.SearchBackfillJob{}}
	case tenant.JobTopicsBatch:
		// Its search and names are the job's own row, which a view reads
		// (topicsBatchJobMessage).
		m.Kind = &v1.Job_TopicsBatch{TopicsBatch: &v1.TopicsBatchJob{}}
	case tenant.JobRejection:
		// A rejection's job takes the rejection's id; its title is the
		// rejection's own row, which RejectionService answers.
		m.Kind = &v1.Job_Rejection{Rejection: &v1.RejectionJob{RejectionId: j.ID}}
	case tenant.JobTransfer:
		// What goes where is the transfer's own, which TransferService
		// answers.
		m.Kind = &v1.Job_Transfer{Transfer: &v1.TransferJob{}}
	case tenant.JobDeidCoverage:
		// Its counts are the job's own row, which a view reads.
		m.Kind = &v1.Job_DeidCoverage{DeidCoverage: &v1.DeidCoverageJob{}}
	case tenant.JobQRMove:
		// Its requestor and destination are the job's own row, which a view
		// reads.
		m.Kind = &v1.Job_QrMove{QrMove: &v1.QueryRetrieveJob{Receiver: j.Receiver}}
	case tenant.JobQRGet:
		m.Kind = &v1.Job_QrGet{QrGet: &v1.QueryRetrieveJob{Receiver: j.Receiver}}
	case tenant.JobRetrieve:
		// Its node, method and studies are the job's own row, which a view
		// reads.
		m.Kind = &v1.Job_Retrieve{Retrieve: &v1.RetrieveJob{Receiver: j.Receiver}}
	}
	return m
}

// qrJobMessage returns a retrieve's own part as the contract writes it.
func qrJobMessage(qj tenant.QRJob) *v1.QueryRetrieveJob {
	return &v1.QueryRetrieveJob{Receiver: qj.Job.Receiver, CallingAeTitle: qj.CallingAE, Address: qj.Address,
		Destination: qj.Destination, Level: qj.Level}
}

// topicsBatchJobMessage returns a change of topics by search's own part as
// the contract writes it: its level as the store keeps it ("patient",
// "study" or "series"), its search as query.Print wrote it, its names and
// whether a masked key made it.
func topicsBatchJobMessage(tj tenant.TopicsBatchJob) *v1.TopicsBatchJob {
	return &v1.TopicsBatchJob{Level: tj.Level, Query: tj.Condition, Add: tj.Add, Remove: tj.Remove, Masked: tj.Masked}
}

// disposeJobMessage returns a dispose job's own part as the contract writes
// it.
func disposeJobMessage(dj tenant.DisposeJob) *v1.DisposeJob {
	return &v1.DisposeJob{Rule: dj.Rule, Reason: dj.Reason, Studies: int64(len(dj.Studies)), Scheduled: dj.Scheduled}
}

// jobFailureMessage returns a failure of a job as the contract writes it.
func jobFailureMessage(f tenant.JobFailure) *v1.JobFailure {
	return &v1.JobFailure{
		InstanceId: f.SOPInstanceUID, PatientLabel: f.Path.Patient, StudyLabel: f.Path.Study, SeriesLabel: f.Path.Series,
		Code:       enumOf[v1.JobFailureCode](v1.JobFailureCode_value, "JOB_FAILURE_CODE_", string(f.Code)),
		PeerStatus: f.PeerStatus, PeerStatusHttp: f.HTTPStatus(), SopClassUid: f.SOPClassUID, TransferSyntaxUid: f.TransferSyntaxUID,
		Detail: f.Detail, Time: timestamp(f.Time),
	}
}

// jobStateOf returns the state a request's filter names, and false for
// UNSPECIFIED or a number the contract does not define.
func jobStateOf(s v1.JobState) (tenant.JobState, bool) {
	name, ok := strings.CutPrefix(s.String(), "JOB_STATE_")
	if !ok || s == v1.JobState_JOB_STATE_UNSPECIFIED {
		return "", false
	}
	return tenant.JobState(strings.ToLower(name)), true
}
