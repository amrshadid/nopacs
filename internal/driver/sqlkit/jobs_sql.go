// SPDX-License-Identifier: Apache-2.0

package sqlkit

import (
	"time"

	"github.com/amrshadid/nopacs/internal/tenant"
)

// The statements of jobs' work that read tables which grow, named so the
// plan tests of both drivers read the very text that runs (Plans). Each is a
// range or a lookup of the index named beside it.
const (
	// jobSeriesByWorkSQL reads the series a unit sends: job_series_by_work,
	// then the series' key. The series is joined outer, so a series a delete
	// hid whole is still found its unit's (jobSeriesOf).
	jobSeriesByWorkSQL = `SELECT ` + jobSeriesColumns + ` FROM job_series AS js LEFT JOIN series AS s ON s.id = js.series_id
		WHERE js.work_id = ?`
	// hiddenSeriesSQL reads the labels, storage and Series Instance UID of a series a
	// delete hid whole, by its id, from the correction that hid it last:
	// a read of hidden_series, which holds only the series of deletes not
	// yet purged.
	hiddenSeriesSQL = `SELECT patient_label, study_label, label, storage, series_uid FROM hidden_series WHERE id = ?
		ORDER BY correction_id DESC LIMIT 1`
	// purgedSeriesSQL reads the labels, storage and Series Instance UID of a
	// series whose delete was purged, by its id: purged_instances_by_series,
	// then the correction's own row of the series.
	purgedSeriesSQL = `SELECT c.patient_label, c.study_label, c.series_label, c.storage, c.series_uid FROM correction_series AS c
		WHERE (c.correction_id, c.series_uid) IN (SELECT r.correction_id, r.series_uid FROM purged_instances AS r
			WHERE r.series_id = ? AND r.series_uid <> '' ORDER BY r.sop_instance_uid LIMIT 1)`
	// revisedStreamSQL reads a page of the instances of a series' stream a
	// purged delete removed, before its condition (SendingDialect.RevisedPage):
	// purged_instances_by_series; an instance the catalog holds again is
	// left out.
	revisedStreamSQL = `SELECT r.sop_instance_uid, r.reception_id, r.size, r.held_at FROM purged_instances AS r
		WHERE NOT EXISTS (SELECT 1 FROM instances AS i WHERE i.sop_instance_uid = r.sop_instance_uid) AND `
	// deletedStreamSQL reads a page of the instances of a series' stream a
	// committed delete hid, before its condition (SendingDialect.deleted):
	// the corrections of the series by correction_series_by_patient, then
	// hidden_instances' key of each.
	deletedStreamSQL = `SELECT h.sop_instance_uid, h.reception_id, h.size, h.held_at FROM hidden_instances AS h
		WHERE h.correction_id IN (SELECT c.correction_id FROM correction_series AS c WHERE lower(c.patient_label) = ?
			AND c.series_uid = ?) AND `
	// forwardSeriesSQL lists a reception's series after one: reception_series'
	// key.
	forwardSeriesSQL = `SELECT series_id, instances, bytes FROM reception_series WHERE reception_id = ? AND series_id > ?
		ORDER BY series_id LIMIT ?`
	// forwardOneSeriesSQL lists the one series of a reception a forward rule's
	// series filter chose, by its labels, after one.
	forwardOneSeriesSQL = `SELECT r.series_id, r.instances, r.bytes FROM reception_series AS r JOIN series AS s ON s.id = r.series_id
		WHERE r.reception_id = ? AND s.patient_folded = ? AND s.study_folded = ? AND s.folded = ? AND r.series_id > ?
		ORDER BY r.series_id LIMIT ?`
	// targetSeriesColumns are what a listing reads of a series of the catalog.
	targetSeriesColumns = `SELECT id, instances, bytes, study_folded, folded, updated FROM series WHERE `
	// tenantSeriesSQL lists the tenant's series after one, for a deid job of
	// the whole tenant: a range of the series' key.
	tenantSeriesSQL = targetSeriesColumns + `id > ? ORDER BY id LIMIT ?`
	// storageSeriesSQL lists one storage's series after one, for a scrub of
	// that storage: a range of the series' index on (storage, id), which
	// SQLite's series_by_storage is with its row id.
	storageSeriesSQL = targetSeriesColumns + `storage = ? AND id > ? ORDER BY id LIMIT ?`
	// targetSeriesSQL reads one series by its labels: series_by_label.
	targetSeriesSQL = targetSeriesColumns + `patient_folded = ? AND study_folded = ? AND folded = ? AND patient_label = ?
		AND study_label = ? AND label = ?`
	// studySeriesSQL lists a study's series after one: a range of
	// series_by_label.
	studySeriesSQL = targetSeriesColumns + `patient_folded = ? AND study_folded = ? AND patient_label = ? AND study_label = ?
		AND folded > ? ORDER BY folded LIMIT ?`
	// patientSeriesSQL lists a patient's series after one: a range of
	// series_by_label.
	patientSeriesSQL = targetSeriesColumns + `patient_folded = ? AND patient_label = ? AND (study_folded, folded) > (?, ?)
		ORDER BY study_folded, folded LIMIT ?`
	// heldByCountSQL counts a series' instances held by a time: a range of
	// the instances' key.
	heldByCountSQL = `SELECT count(*), CAST(coalesce(sum(size), 0) AS BIGINT) FROM instances WHERE series_id = ? AND held_at <= ?`
	// retriedSeriesSQL lists the ended job's series a retry reads, after
	// one: job_series' key.
	retriedSeriesSQL = `SELECT ` + jobSeriesColumns + ` FROM job_series AS js JOIN series AS s ON s.id = js.series_id
		WHERE js.job_id = ? AND js.series_id > ? ORDER BY js.series_id LIMIT ?`
	// streamCountSQL and streamPageSQL count and read a series' stream,
	// before its condition (SendingDialect.stream): the instances' key.
	streamCountSQL = `SELECT count(*), CAST(coalesce(sum(i.size), 0) AS BIGINT) FROM instances AS i WHERE `
	// The profile version an instance records is read by its key, and its
	// scrub's mark by instance_damage's (damageColumn); whether a pixel risk
	// was accepted is the row's own, which every send asks of each instance
	// (tenant.SendRefusal).
	streamPageSQL = `SELECT i.sop_instance_uid, i.reception_id, i.storage_key, i.byte_offset, i.byte_length, i.size,
		i.sha256, coalesce(i.archived_sha256, i.sha256), i.held_at, coalesce(pv.name, ''), coalesce(pv.version, 0),
		coalesce((SELECT d.finding_id FROM instance_damage AS d WHERE d.sop_instance_uid = i.sop_instance_uid), ''),
		i.pixel_risk_accepted
		FROM instances AS i LEFT JOIN profile_versions AS pv ON pv.id = i.profile_version_id WHERE `
	// seriesRefusedSQL reads the instances an ended job's series refused, by
	// the series' key: job_failures_by_series.
	seriesRefusedSQL = `SELECT series_id, sop_instance_uid FROM job_failures WHERE job_id = ? AND series_id = ? AND warning = ?`
	// owedCountSQL counts the instances a series' unit owes: job_owed's key.
	owedCountSQL = `SELECT count(*) FROM job_owed WHERE job_id = ? AND series_id = ?`
	// owedInstancesSQL reads the instances a series' unit owes, as a page of
	// its stream: job_owed's key, then the instances' key.
	owedInstancesSQL = streamPageSQL + `i.sop_instance_uid IN (SELECT sop_instance_uid FROM job_owed WHERE job_id = ?
		AND series_id = ?) AND i.series_id = ? ORDER BY i.sop_instance_uid LIMIT ?`
	// receptionArchivedSQL asks whether a reception archived an instance:
	// reception_series' key.
	receptionArchivedSQL = `SELECT 1 FROM reception_series WHERE reception_id = ? AND instances > 0 LIMIT 1`
	// queuedUnitsSQL reads a job's units that are queued: the work's key,
	// for its listing and each series of job_series' key.
	queuedUnitsSQL = `SELECT id FROM work WHERE state = 'queued' AND (id = ? OR id IN (SELECT work_id FROM job_series
		WHERE job_id = ?))`
)

// SenderJobsInProgressSQL reads a sender's jobs not ended:
// jobs_of_sender_in_progress.
func (d SendingDialect) SenderJobsInProgressSQL() string {
	return `SELECT id FROM jobs WHERE sender = ? AND ` + d.NotEnded + ` ORDER BY created, id`
}

// SendingPlan is one statement of senders' and jobs' work with arguments a
// plan test runs it with, and the index it must be answered from.
type SendingPlan struct {
	// Name names the read.
	Name string
	// Index is the index the plan must use, or a part of its name; empty
	// for the table's primary key, whose name each database gives its own
	// way.
	Index string
	// SQL is the statement, with "?" for each parameter.
	SQL string
	// Args are its parameters' values.
	Args []any
	// Ordered says the plan must read the rows in the statement's order
	// from its index, sorting none: a queue whose backlog may be long, read
	// a few rows at a time.
	Ordered bool
}

// Plans returns every statement of senders' and jobs' work that reads a
// table that grows, with arguments a plan test fills the tables to match:
// jobs "j<n>" made at n seconds, few of them of sender "s1" or failed;
// job_series of job "j1" keyed by series; failures of job "j1"; owed
// instances of job "j1"; repair jobs of the storages "cold<n>".
func (d SendingDialect) Plans() []SendingPlan {
	at := time.Unix(5000, 0).UTC()
	after := &TimePosition{At: at, ID: "j5000"}
	jobs := func(f tenant.JobFilter) (string, []any) { return d.JobsQuery(f, after, 101) }
	q := func(name, index string, sql string, args []any) SendingPlan {
		return SendingPlan{Name: name, Index: index, SQL: sql, Args: args}
	}
	var out []SendingPlan
	add := func(name, index string, f tenant.JobFilter) {
		sql, args := jobs(f)
		out = append(out, q(name, index, sql, args))
	}
	add("ListJobs", "jobs_by_created", tenant.JobFilter{})
	add("ListJobs of a state", "jobs_by_state", tenant.JobFilter{States: []tenant.JobState{tenant.JobFailed}})
	add("ListJobs of states", "jobs_by_state", tenant.JobFilter{States: []tenant.JobState{tenant.JobFailed, tenant.JobQueued}})
	add("ListJobs of a sender", "jobs_by_sender", tenant.JobFilter{Sender: "s1"})
	add("ListJobs without unmasked topics changes", "jobs_by_created", tenant.JobFilter{HideUnmaskedTopicsBatch: true})
	add("ListJobs in progress", "jobs_in_progress", tenant.JobFilter{InProgress: true})
	add("ListJobs of a kind in progress", "jobs_in_progress",
		tenant.JobFilter{InProgress: true, Kinds: []tenant.JobKind{tenant.JobDeid}})
	csql, cargs := d.CountJobsQuery(tenant.JobFilter{InProgress: true, HideUnmaskedTopicsBatch: true})
	out = append(out, q("the jobs in progress a masked key may read, by state", "_in_progress", csql, cargs))
	// The repair jobs of storages "cold<n>", a few each.
	out = append(out, q("whether a storage's repair runs", "repair_jobs_by_storage", d.repairRunningSQL(), []any{"cold7"}),
		q("a storage's newest automatic repair", "repair_jobs_by_storage", lastAutomaticRepairSQL, []any{"cold7", d.Bool(true)}))
	fsql, fargs := d.FailuresQuery("j1", false, []string{"pat-1", "stu-1", "ser-1", "2.25.3.5"}, 101)
	// The refused alone: job_failures_by_kind, or the key with the warnings
	// filtered out where most of a job's failures are refusals; both are a
	// range of the one job's.
	out = append(out, q("ListJobFailures refused", "job_failures_", fsql, fargs))
	fsql, fargs = d.FailuresQuery("j1", true, []string{"pat-1", "stu-1", "ser-1", "2.25.3.5"}, 101)
	out = append(out, q("ListJobFailures", "", fsql, fargs))
	j := tenant.Job{ID: "j1"}
	ssql, sargs := d.StreamPage(j, at, 77, "", "2.25.3.1", 64)
	out = append(out, q("a series' stream", "", ssql, sargs))
	dsql, dargs := d.DeletedPage(j, at, 77, "pat-1", "2.25.2.77", "", "2.25.3.1", 64)
	out = append(out, q("a series' deleted instances", "correction_series_by_patient", dsql, dargs))
	// Most of the fill's purged instances are not held again, so the check
	// that the catalog does not hold one is a probe of the instances' key
	// that finds nothing, row by row.
	rsql, rargs := d.RevisedPage(j, at, 77, "", "2.25.3.1", 64)
	out = append(out, q("a series' purged instances", "purged_instances_by_series", rsql, rargs))
	return append(out,
		q("a purged series' labels", "purged_instances_by_series", purgedSeriesSQL, []any{int64(77)}),
		q("the series a unit sends", "job_series_by_work", jobSeriesByWorkSQL, []any{"u77"}),
		q("a forward's series", "", forwardSeriesSQL, []any{"rc5", int64(0), tenant.JobListPage}),
		q("the tenant's series", "", tenantSeriesSQL, []any{int64(0), tenant.JobListPage}),
		// A storage that holds a few series of many: every series of the fill
		// is on "store".
		q("a storage's series", "series_by_storage", storageSeriesSQL, []any{"cold", int64(0), tenant.JobListPage}),
		q("a check's series", "", seenSeriesSQL+"?)", []any{"2.25.2.7"}),
		q("a check's studies", "series_by_study", seenStudySQL+"?)", []any{"2.25.1.7"}),
		q("a check's instances", "instances_", seenInstanceSQL+"?)", []any{"2.25.3.7"}),
		q("a check's instances as received", "instances_", plainInstanceSQL+"?)", []any{"2.25.3.7"}),
		q("a check's series as received", "", plainSeriesSQL+"?)", []any{"2.25.2.7"}),
		q("a check's studies as received", "series_by_study", plainStudySQL+"?)", []any{"2.25.1.7"}),
		q("a check's instances de-identified", "instances_", deidInstanceSQL+"?)", []any{"2.25.3.7"}),
		q("a check's series de-identified", "", deidSeriesSQL+"?)", []any{"2.25.2.7"}),
		q("a check's studies de-identified", "series_by_study", deidStudySQL+"?)", []any{"2.25.1.7"}),
		q("a job's tallies", "", jobTalliesSQL, []any{"j1", tenant.MaxJobTallies + 1}),
		q("a study's series", "series_by_label", studySeriesSQL, []any{"pat-1", "stu-1", "pat-1", "stu-1", "", tenant.JobListPage}),
		q("a patient's series", "series_by_label", patientSeriesSQL, []any{"pat-1", "pat-1", "", "", tenant.JobListPage}),
		q("a series' instances by a time", "", heldByCountSQL, []any{int64(77), d.Time(at)}),
		q("a retry's series", "", retriedSeriesSQL, []any{"j1", int64(0), tenant.JobListPage}),
		q("a job's queued units", "", queuedUnitsSQL, []any{"u1", "j1"}),
		q("a retried series' refused", "job_failures_by_series", seriesRefusedSQL, []any{"j1", int64(7), d.Bool(false)}),
		q("a job's revisions", "", jobRevisionsPageSQL, []any{"j1", int64(0), "", tenant.MinReplacedRevision, 101}),
		q("a unit's owed count", "", owedCountSQL, []any{"j1", int64(7)}),
		q("a unit's owed instances", "", owedInstancesSQL, []any{"j1", int64(7), int64(7), tenant.MaxJobOwed}),
		q("whether a reception archived", "", receptionArchivedSQL, []any{"rc5"}),
		q("a sender's jobs in progress", "jobs_of_sender_in_progress", d.SenderJobsInProgressSQL(), []any{"s1"}),
		// Either partial index of the jobs not ended bounds the count.
		q("the jobs in progress by state", "_in_progress", d.JobsInProgressSQL(), nil),
		// The replicas' queue: rows of replica "copy" for series
		// "2.25.2.<n>", due at n seconds, a few pending, most in step,
		// some copying with their leases ended.
		SendingPlan{Name: "the replicas' rows due", Index: "replica_series_due", SQL: replicaDueSQL + d.SkipLocked,
			Args: []any{d.Time(at), tenant.MaxReplicaClaim}, Ordered: true},
		SendingPlan{Name: "the replicas' leases ended", Index: "replica_series_leased", SQL: replicaLeaseEndedSQL + d.SkipLocked,
			Args: []any{d.Time(at), tenant.MaxReplicaClaim}, Ordered: true},
		// The studies due: rows of study "2.25.1.<n>" under rule
		// "r<n % 4>", due at n % 1000 seconds, one in ten due under none;
		// a page after a position.
		SendingPlan{Name: "the studies due under a rule", Index: "retention_studies_due", SQL: dueByRuleSQL,
			Args: []any{"r3", d.Time(at), d.Time(dueBefore), "", tenant.MaxDisposeStudies}, Ordered: true},
		SendingPlan{Name: "the studies due under any rule", Index: "retention_studies_next", SQL: dueAllSQL,
			Args: []any{d.Time(at), d.Time(dueBefore), "", tenant.MaxDisposeStudies}, Ordered: true},
		SendingPlan{Name: "the studies due and not noted", Index: "retention_studies_unnoted", SQL: unnotedDueSQL,
			Args: []any{d.Time(at), tenant.MaxRetentionDueNotes}, Ordered: true},
		// The series whose search values are owed: series n, due at n
		// seconds; a page after a position.
		SendingPlan{Name: "the series whose search values are due", Index: "search_owed_due", SQL: searchOwedDueSQL,
			Args: []any{d.Time(at), d.Time(time.Unix(100, 0).UTC()), int64(100), tenant.MaxSearchOwedPage}, Ordered: true},
	)
}
