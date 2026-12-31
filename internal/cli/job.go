// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// jobStatePrefix is what every name of a job state starts with.
const jobStatePrefix = "JOB_STATE_"

// newJob builds the job noun.
func (a *app) newJob() *cobra.Command {
	return group("job", "Create, list, show, watch, cancel and retry a tenant's jobs",
		`A job is a piece of work a person or a rule asks for, kept until it ends, so it
survives a restart of the server midway. A send job sends the archived instances
of a patient, a study or a series to one of the tenant's senders; a receiver that
lists a sender in its forward-to makes one for each reception it completes. A
deid job judges archived instances against a de-identification profile version
and changes nothing ("deid check", "deid dry-run"). An import job hands the
files of a directory under an import root to an import receiver ("job import";
its files and units are listed by "job files" and "job units"). A scrub job
reads every stored object again and compares it with the catalog ("job scrub";
what it found is listed by "job findings" and "job finding"). A rebuild job makes
the catalog again from the storages, to compare it with the one in use or to
replace it ("job rebuild"). A
job ends done (every instance sent), partial (some refused, the others sent),
failed (some not sent because the attempts ran out) or canceled.
Every command takes the tenant first. Creating, canceling, pausing and
retrying, and listing an import's files and units, need the operator role on
the tenant; resuming a batch delete ("correction delete-batch") needs admin; the
others need the reader role. A send job and a batch delete pause and resume.`,
		a.newJobCreate(), a.newJobImport(), a.newJobScrub(), a.newJobRebuild(), a.newJobGet(), a.newJobList(), a.newJobWatch(), a.newJobCancel(), a.newJobPause(), a.newJobResume(), a.newJobRetry(), a.newJobFailures(),
		a.newJobFiles(), a.newJobUnits(), a.newJobFindings(), a.newJobFinding(), a.newJobReport())
}

// jobDetails lists one job as labeled values.
func (a *app) jobDetails(j *v1.Job) []output.Pair {
	cn := output.JobCountsOf(j)
	pairs := []output.Pair{
		{Label: "ID", Value: j.GetId()},
		{Label: "State", Value: output.JobState(j.GetState())},
	}
	if d := j.GetDeid(); d != nil {
		pairs = append(pairs,
			output.Pair{Label: "Judges", Value: deidTarget(d)},
			output.Pair{Label: "Mode", Value: deidMode(d.GetMode())},
			output.Pair{Label: "Version", Value: deidVersion(d)})
	}
	if s := j.GetSend(); s != nil {
		pairs = append(pairs,
			output.Pair{Label: "Sends", Value: output.JobTarget(s)},
			output.Pair{Label: "Sender", Value: s.GetSender()})
		if s.GetReception() != "" {
			pairs = append(pairs,
				output.Pair{Label: "Forwarded from", Value: "receiver " + s.GetReceiver() + ", reception " + s.GetReception()})
		}
	}
	if ij := j.GetImportJob(); ij != nil {
		pairs = append(pairs, a.importJobDetails(ij)...)
	}
	if sj := j.GetScrub(); sj != nil {
		pairs = append(pairs, scrubJobDetails(sj)...)
	}
	if rj := j.GetRebuild(); rj != nil {
		pairs = append(pairs, rebuildJobDetails(rj)...)
	}
	if sb := j.GetSearchBackfill(); sb != nil {
		pairs = append(pairs, searchBackfillDetails(sb)...)
	}
	if tb := j.GetTopicsBatch(); tb != nil {
		pairs = append(pairs, topicsBatchDetails(tb)...)
	}
	if dc := j.GetDeidCoverage(); dc != nil {
		pairs = append(pairs, deidCoverageDetails(dc)...)
	}
	for _, q := range []*v1.QueryRetrieveJob{j.GetQrMove(), j.GetQrGet()} {
		if q == nil {
			continue
		}
		pairs = append(pairs, output.Pair{Label: "Answered by", Value: "receiver " + q.GetReceiver()},
			output.Pair{Label: "Requestor", Value: output.Dash(q.GetCallingAeTitle()) + " at " + output.Dash(q.GetAddress())},
			output.Pair{Label: "Level", Value: output.Dash(q.GetLevel())})
		if q.GetDestination() != "" {
			pairs = append(pairs, output.Pair{Label: "Destination", Value: "sender " + q.GetDestination()})
		}
	}
	if r := j.GetRetrieve(); r != nil {
		pairs = append(pairs, a.retrieveJobPairs(r)...)
	}
	pairs = append(pairs, output.ReplicationJobPairs(j)...)
	sentLabel, refusedLabel := countLabels(j)
	unit, sized := output.JobUnit(j)
	totalLabel, warnedLabel := output.UpperFirst(unit), "Warned"
	if unit != "instances" {
		warnedLabel = "Unchanged"
	}
	if j.GetReason() != "" {
		pairs = append(pairs, output.Pair{Label: "Reason", Value: j.GetReason()})
	}
	// A change of topics counts rows and a search backfill series, which
	// have no size: their lines carry the number alone.
	count := func(n, bytes int64) string {
		if cn.GetCountsWithheld() {
			// Cleared counts read 0: said withheld, never as none.
			return output.Withheld
		}
		if !sized {
			return strconv.FormatInt(n, 10)
		}
		return fmt.Sprintf("%d, %s", n, output.Human(bytes))
	}
	pairs = append(pairs,
		output.Pair{Label: "Progress", Value: output.JobBar(cn, 22) + " " + output.JobProgressOf(j)},
		output.Pair{Label: totalLabel, Value: count(cn.GetInstances(), cn.GetBytes())},
		output.Pair{Label: sentLabel, Value: count(cn.GetInstancesSent(), cn.GetBytesSent())},
		output.Pair{Label: warnedLabel, Value: count(cn.GetInstancesWarned(), cn.GetBytesWarned())},
		output.Pair{Label: refusedLabel, Value: count(cn.GetInstancesRefused(), cn.GetBytesRefused())},
		output.Pair{Label: "Remaining", Value: count(cn.GetInstancesRemaining(), cn.GetBytesRemaining())},
		output.Pair{Label: "Created by", Value: output.MakerOr(j.GetCreatedByKeyId(), output.ForwardMaker(j.GetSend()))},
		output.Pair{Label: "Created", Value: a.when(j.GetCreateTime())},
		output.Pair{Label: "Started", Value: a.whenOr(j.GetStartTime(), "-")},
		output.Pair{Label: "State since", Value: a.whenOr(j.GetStateTime(), "-")},
		output.Pair{Label: "Ended", Value: a.whenOr(j.GetEndTime(), "-")})
	if j.GetRetryOf() != "" {
		pairs = append(pairs, output.Pair{Label: "Retry of", Value: j.GetRetryOf()})
	}
	if j.GetRetryJob() != "" {
		pairs = append(pairs, output.Pair{Label: "Retried as", Value: j.GetRetryJob()})
	}
	if j.GetFailuresNotListed() > 0 {
		pairs = append(pairs, output.Pair{Label: "Failures not listed", Value: strconv.FormatInt(j.GetFailuresNotListed(), 10)})
	}
	return pairs
}

// newJobCreate builds "job create".
func (a *app) newJobCreate() *cobra.Command {
	var sender, idempotencyKey, file, search, level string
	var wait bool
	cmd := &cobra.Command{
		Use:   "create <tenant> --sender NAME (<patient>[/<study>[/<series>]] | --file LIST | --from-search CONDITION [--level LEVEL]) [--wait] [--idempotency-key KEY]",
		Short: "Send a patient, a study or a series, or many of them, to a sender",
		Long: `Make a send job and queue its work. Name what to send by labels: a patient, a
study of it (<patient>/<study>) or a series of that
(<patient>/<study>/<series>). The job sends the instances the catalog holds for
the target now; what is archived into it later is sent by a new job, or by a
receiver's forward-to. The sender may be stopped: its jobs wait until it is
enabled. A sender the tenant does not have, or a target the catalog does not
hold, is refused.

The answer is the job as queued. "job watch" follows it to its end; with --wait
this command follows it itself, writing what "job watch" writes, and its exit
code is that of "job watch": 0 when the job ended done, 11 when it ended partial,
1 when it ended failed or canceled. Interrupting the wait stops only the watching, never the
job.

Many targets at once: --file names a file of targets, one
<patient>[/<study>[/<series>]] per line (blank lines and lines starting with #
ignored; - reads standard input); --from-search names a search condition, as
"search" takes it, whose rows at --level (patient, study or series; series by
default) are the targets, matched by the server when it makes the jobs. The
server makes one send job per target, all or none, at most the tenant's
job.send-batch-max (10000 by default), the same target named twice once; the
answer lists every job. --wait follows one job only, so it is refused with a
batch.`,
		Example: `  nopacs job create lab1 --sender pacs pat-0017
  nopacs job create lab1 --sender archive2 pat-0017/stu-2026-03-02 --wait
  nopacs job create lab1 --sender pacs pat-0017/stu-2026-03-02/ser-0004 --json
  nopacs job create lab1 --sender pacs --file cohort.txt
  nopacs job create lab1 --sender pacs --from-search 'has series (Modality == "MR")' --level study`,
		Args: rangeArgs(1, 2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			level = renamedLevel(level)
			if file != "" || search != "" || level != "" || len(args) == 1 {
				return a.createSendBatch(ctx, cmd, args, sender, idempotencyKey, file, search, level, wait)
			}
			parts := []string{""}
			var id string
			if id = refID(args[1], "patient", "study", "series"); id == "" {
				var err error
				if parts, err = splitRef(args[1], 1, 3, "<patient>, <patient>/<study> or <patient>/<study>/<series>, or an id"); err != nil {
					return err
				}
			}
			job := &v1.SendJob{Sender: sender, PatientLabel: parts[0], Id: id}
			if len(parts) > 1 {
				job.StudyLabel = parts[1]
			}
			if len(parts) > 2 {
				job.SeriesLabel = parts[2]
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			// With --wait the feed's position is read before the job is
			// made, so none of its events can come before it.
			cursor := ""
			if wait {
				if cursor, err = a.feedCursor(ctx, c, cmd, args[0]); err != nil {
					return err
				}
			}
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CreateJobResponse, error) {
				return c.Jobs.CreateJob(ctx, &v1.CreateJobRequest{Tenant: args[0], Kind: &v1.CreateJobRequest_Send{Send: job}, IdempotencyKey: idempotencyKey})
			})
			if err != nil {
				return err
			}
			if wait {
				return a.followJob(ctx, c, cmd, args[0], res.GetJob().GetId(), cursor)
			}
			if err := messageOut(a, res, func(w io.Writer) error { return a.jobOut(w, res.GetJob()) }); err != nil {
				return err
			}
			a.next(nextAfterJob(args[0], res.GetJob().GetId()))
			return nil
		}),
	}
	cmd.Flags().BoolVar(&wait, "wait", false, `follow the job until it ends, as "job watch" does, with its exit codes`)
	cmd.Flags().StringVar(&sender, "sender", "", "the name of the tenant's sender to send to (required)")
	cmd.Flags().StringVar(&file, "file", "", "send many targets: a file of them, one <patient>[/<study>[/<series>]] per line; - reads standard input")
	cmd.Flags().StringVar(&search, "from-search", "", `send many targets: the rows a search condition matches, as "search" takes it`)
	cmd.Flags().StringVar(&level, "level", "", "with --from-search, the level whose rows are the targets: patient, study or series (the default)")
	addIdempotencyKeyFlagWithAlias(cmd, &idempotencyKey)
	_ = cmd.MarkFlagRequired("sender")
	return cmd
}

// newJobGet builds "job show", which "job get" also names, as every other
// noun's command that shows one item is named show.
func (a *app) newJobGet() *cobra.Command {
	return &cobra.Command{
		Use:     "show <tenant> <id>",
		Aliases: []string{"get"},
		Short:   "Show one job with its progress now",
		Long: `Show one job: what it sends and to which sender, its state and why, how many
instances have been sent, sent with a warning or refused, how many remain, and
its times. For a job a receiver's forward made it also says which reception.
"job get" is the same command.`,
		Example: `  nopacs job show lab1 job_8Qm2`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.GetJobResponse, error) {
				return c.Jobs.GetJob(ctx, &v1.GetJobRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			if err := messageOut(a, res, func(w io.Writer) error { return a.jobOut(w, res.GetJob()) }); err != nil {
				return err
			}
			if j := res.GetJob(); (j.GetSend() != nil || j.GetDeid() != nil) && (j.GetCounts().GetInstancesRefused() > 0 || j.GetCounts().GetInstancesWarned() > 0) {
				a.next("nopacs job failures " + word(args[0]) + " " + word(j.GetId()) + " lists each instance that was refused" +
					" (add --warnings for those sent with a warning).")
			}
			return nil
		}),
	}
}

// newJobList builds "job list".
func (a *app) newJobList() *cobra.Command {
	var sender, since, until string
	var states []string
	var inProgress bool
	var l listFlags
	cmd := &cobra.Command{
		Use:   "list <tenant> [--state STATE]... [--in-progress] [--sender NAME] [--since TIME] [--until TIME]",
		Short: "List a tenant's jobs, newest first",
		Long: `List a tenant's jobs, newest first by the time they were made, optionally only
those in one or more states, still in progress, sent to one sender, or made in a
span of time. Every filter given must hold.

A STATE is one of: ` + strings.Join(enumNames(v1.JobState_name, jobStatePrefix), ", ") + `.
A TIME is a date (2026-11-17, midnight in your zone), a time with its offset
(2026-11-17T09:30:00+03:00) or an age (24h, 7d: that long before now). --since
is inclusive and --until is exclusive.`,
		Example: `  nopacs job list lab1
  nopacs job list lab1 --in-progress --sender pacs
  nopacs job list lab1 --state partial --state failed --since 7d --json`,
		Args: exactArgs(1),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			if err := l.check(); err != nil {
				return err
			}
			req := &v1.ListJobsRequest{Tenant: args[0], Sender: sender, InProgress: inProgress}
			for _, s := range states {
				st, err := parseEnum[v1.JobState]("state", s, v1.JobState_name, jobStatePrefix)
				if err != nil {
					return err
				}
				req.States = append(req.States, st)
			}
			var err error
			if req.StartTime, req.EndTime, err = a.timeRange(since, until); err != nil {
				return err
			}
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			jobs, more, err := fetchPages(ctx, l, func(ctx context.Context, size int32, token string) ([]*v1.Job, string, error) {
				page := &v1.ListJobsRequest{
					Tenant: req.GetTenant(), States: req.GetStates(), InProgress: req.GetInProgress(), Sender: req.GetSender(),
					StartTime: req.GetStartTime(), EndTime: req.GetEndTime(), PageSize: size, PageToken: token,
				}
				res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.ListJobsResponse, error) {
					return c.Jobs.ListJobs(ctx, page)
				})
				if err != nil {
					return nil, "", err
				}
				return res.GetJobs(), res.GetNextPageToken(), nil
			})
			if err != nil {
				return err
			}
			return listOut(a, "jobs", jobs, more, func() error {
				rows := make([][]string, 0, len(jobs))
				for _, j := range jobs {
					rows = append(rows, a.jobListRow(j))
				}
				return a.write(func(w io.Writer) error {
					return output.Table(w, a.style(), []string{"ID", "KIND", "ON", "STATE", "DONE", "OK", "NOT OK", "REMAINING", "CREATED"}, rows)
				})
			})
		}),
	}
	cmd.Flags().StringVar(&sender, "sender", "", "only the jobs that send to the sender of this name")
	cmd.Flags().StringArrayVar(&states, "state", nil, "only the jobs in this state; repeat to include more states")
	cmd.Flags().BoolVar(&inProgress, "in-progress", false, "only the jobs that have not ended (queued or running)")
	cmd.Flags().StringVar(&since, "since", "", "only jobs made at or after this time: a date, a time with its offset, or an age (a number and s, m, h, d or w) such as 24h")
	cmd.Flags().StringVar(&until, "until", "", "only jobs made before this time, written like --since")
	enumCompletion(cmd, "state", v1.JobState_name, jobStatePrefix)
	l.add(cmd)
	return cmd
}

// jobPercentText writes a job's progress for a list: a percent, or a dash for
// a job that ended with no instance to count (a scrub of an empty storage), so
// "done, 0%" never reads as work left undone.
func jobPercentText(j *v1.Job) string {
	cn := output.JobCountsOf(j)
	if cn.GetCountsWithheld() {
		return output.Withheld
	}
	if cn.GetInstances() <= 0 && j.GetState() == v1.JobState_JOB_STATE_DONE {
		return "-"
	}
	return strconv.Itoa(output.JobPercent(cn)) + "%"
}

// jobListRow is the row of j in "job list": counts the server withheld
// (counts_withheld) read "withheld", never 0.
func (a *app) jobListRow(j *v1.Job) []string {
	cn := output.JobCountsOf(j)
	by, what := jobKindText(j)
	return []string{
		j.GetId(), by, what, output.JobState(j.GetState()),
		jobPercentText(j),
		output.Count(cn.GetInstancesSent()+cn.GetInstancesWarned(), cn.GetCountsWithheld()), output.Count(cn.GetInstancesRefused(), cn.GetCountsWithheld()),
		output.Count(cn.GetInstancesRemaining(), cn.GetCountsWithheld()),
		a.when(j.GetCreateTime()),
	}
}
