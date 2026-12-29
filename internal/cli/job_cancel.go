// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	v1 "github.com/amrshadid/nopacs/gen/nopacs/v1"
	"github.com/amrshadid/nopacs/internal/cli/output"
)

// newJobCancel builds "job cancel".
func (a *app) newJobCancel() *cobra.Command {
	return &cobra.Command{
		Use:   "cancel <tenant> <id>",
		Short: "End a queued or running job as canceled",
		Long: `End a queued or running job as canceled. Units that have not started end at
once; one that is sending ends within one batch (at most 64 instances or one
second), and what the peer answered for that batch still counts, since the peer
holds it. A job already canceled is answered as it stands. A job that has ended
otherwise cannot be canceled (exit 5). What was not sent can be sent later with
"job retry".`,
		Example: `  nopacs job cancel lab1 job_8Qm2`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.CancelJobResponse, error) {
				return c.Jobs.CancelJob(ctx, &v1.CancelJobRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "job %s is %s\n\n", output.Clean(res.GetJob().GetId()), output.JobState(res.GetJob().GetState())); err != nil {
					return err
				}
				return output.Details(w, a.style(), a.jobDetails(res.GetJob()))
			})
		}),
	}
}

// newJobRetry builds "job retry".
func (a *app) newJobRetry() *cobra.Command {
	return &cobra.Command{
		Use:   "retry <tenant> <id>",
		Short: "Send what an ended job did not send, as a new job",
		Long: `Make a new job that sends the instances an ended job did not send (refused,
never sent, or left when it was canceled), to the same sender. The ended job
stays as it is and names the new one. A job already retried is answered as it
stands, so a repeated command starts nothing more. A job that has not ended, or
sent everything, cannot be retried (exit 5). It may send again at most one batch
of each unit that was still sending when the job ended.

An import job is retried the same way: the new job has the same receiver, path,
map (the one kept with the ended job, checked again), map configuration and
retention start, and as its units those of the ended job that failed or were
canceled, that lost a file, or that skipped a file as unreadable, too large or
in a directory too wide. Each walks its folder again from the start, so what the
tenant holds counts as already held. A file quarantined, failed or discarded is
not retried here: release it ("quarantine release"), retry it ("reception
retry") or send it again from the source. It is refused (exit 5) when no unit
has anything to walk again, when its receiver was removed, or when the
receiver's root, layout, path pattern or unit depth changed since the job was
made; the checks of "job import" apply again.`,
		Example: `  nopacs job retry lab1 job_8Qm2`,
		Args:    exactArgs(2),
		RunE: a.run(func(ctx context.Context, cmd *cobra.Command, args []string) error {
			c, closeClient, err := a.open(cmd)
			if err != nil {
				return err
			}
			defer closeClient()
			res, err := call(ctx, c, cmd, func(ctx context.Context) (*v1.RetryJobResponse, error) {
				return c.Jobs.RetryJob(ctx, &v1.RetryJobRequest{Tenant: args[0], Id: args[1]})
			})
			if err != nil {
				return err
			}
			return messageOut(a, res, func(w io.Writer) error {
				if _, err := fmt.Fprintf(w, "job %s retried as %s\n\n", output.Clean(res.GetJob().GetId()), output.Clean(res.GetRetry().GetId())); err != nil {
					return err
				}
				return output.Details(w, a.style(), a.jobDetails(res.GetRetry()))
			})
		}),
	}
}
