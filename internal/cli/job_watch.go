// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// watchPause is how long "job watch" waits before it follows the feed again
// after a stream the server ended without the job ending: a second, so a
// server that ends streams at once is not asked in a tight loop.
func (a *app) watchPause() time.Duration {
	if a.env.WatchPause > 0 {
		return a.env.WatchPause
	}
	return time.Second
}

// newJobWatch builds "job watch".
func (a *app) newJobWatch() *cobra.Command {
	return &cobra.Command{
		Use:   "watch <tenant> <id>",
		Short: "Follow a job's events until it ends",
		Long: `Follow a job until it ends: the command shows the job as it stands, then a
line for each change of state and each report of progress the tenant's event feed
carries for it (at most one every 10 seconds while it runs), and ends with the job
as it finally stands. It reads the feed from the position the job was read at, so
no change between the two is missed. The server ends a stream at the latest when
its deadline passes (30 seconds), and the connection may drop: the command then
reads the job again and follows on from where the stream was, for as long as
the job runs.

With --json each line is replaced by one JSON document of the job as the event
reports it (state and counts), the last being the job as read at the end.

Exit codes: 0 when the job ended done, 11 when it ended partial (some was done
and the rest refused or failed: read "job failures"), 1 when it ended failed or
canceled (so a script sees that something was not sent), and the codes of any
call for a job or tenant that is not there. Interrupting the command stops only
the watching, never the job.`,
		Example: `  nopacs job create lab1 --sender pacs pat-0017
  nopacs job watch lab1 job_8Qm2`,
		Args: exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			// The cursor first, then the job: an event that happened between
			// them is read again, never missed.
			cursor, err := a.feedCursor(ctx, c, cmd, args[0])
			if err != nil {
				return err
			}
			return a.followJob(ctx, c, cmd, args[0], args[1], cursor)
		}),
	}
}

// jobOfEvent returns the job an event of the feed reports, with the state and
// counts it carries, when the event is about the job with this id; ok is false
// for another job's event. prev is the job as last seen, whose kind the event
// does not repeat.
func jobOfEvent(e *v1.Event, id string, prev *v1.Job) (*v1.Job, bool) {
	var j *v1.Job
	switch p := e.GetPayload().(type) {
	case *v1.Event_JobStep:
		if p.JobStep.GetJob() != id {
			return nil, false
		}
		j = &v1.Job{Id: id, State: p.JobStep.GetState(), Counts: p.JobStep.GetCounts(), Reason: p.JobStep.GetReason()}
	case *v1.Event_JobProgress:
		if p.JobProgress.GetJob() != id {
			return nil, false
		}
		j = &v1.Job{Id: id, State: prev.GetState(), Counts: p.JobProgress.GetCounts()}
	default:
		return nil, false
	}
	j.Kind = prev.GetKind()
	return j, true
}

// watchLine writes one update of a watched job: a line, or with --json one
// document.
func (a *app) watchLine(j *v1.Job, when string) error {
	if a.opts.json {
		return a.write(func(w io.Writer) error { return output.JSONMessage(w, j) })
	}
	return a.write(func(w io.Writer) error {
		line := fmt.Sprintf("%s  %s  %s %s", when, padState(output.JobState(j.GetState())), output.JobBar(j.GetCounts(), 22), output.JobProgressOf(j))
		if j.GetReason() != "" {
			line += " (" + output.Clean(j.GetReason()) + ")"
		}
		_, err := fmt.Fprintln(w, line)
		return err
	})
}

// padState pads a state's word to the longest one, so the bars line up.
func padState(s string) string { return fmt.Sprintf("%-8s", s) }
